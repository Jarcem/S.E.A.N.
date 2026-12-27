package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/llm"
	"github.com/Jarcem/S.E.A.N/internal/scheduler"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type recoveryClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *recoveryClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *recoveryClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

// registerDistillHandler wires ProcessDistillationTask the same way cmd/sean
// does for the real scheduler executor.
func registerDistillHandler(ex *scheduler.Executor, s *Service) {
	ex.Register("distillation", func(ctx context.Context, payload json.RawMessage) error {
		var p DistillTaskPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return s.ProcessDistillationTask(ctx, p.TaskID)
	})
}

func enqueueDistillJob(t *testing.T, ctx context.Context, jobs *scheduler.Store, taskID string, nextRunAt time.Time) scheduler.Job {
	t.Helper()
	payload, err := json.Marshal(DistillTaskPayload{TaskID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	j := scheduler.Job{Type: "distillation", Payload: payload, Status: scheduler.StatusPending, NextRunAt: nextRunAt, CreatedAt: nextRunAt, UpdatedAt: nextRunAt}
	if err := jobs.Enqueue(ctx, &j); err != nil {
		t.Fatal(err)
	}
	return j
}

func newDistillExecutor(jobs *scheduler.Store, cfg scheduler.Config) *scheduler.Executor {
	if cfg.BaseBackoff == 0 {
		cfg.BaseBackoff = time.Millisecond
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = 2 * time.Millisecond
	}
	if cfg.ScanInterval == 0 {
		cfg.ScanInterval = time.Millisecond
	}
	return scheduler.NewExecutor(jobs, cfg)
}

// flakySearchBackend fails Index calls while failIndex is set, then records
// successfully indexed chunks and deletes.
type flakySearchBackend struct {
	mu            sync.Mutex
	failIndex     bool
	indexAttempts int
	indexed       []backend.IndexChunk
	deleted       []string
}

func (f *flakySearchBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.indexAttempts++
	if f.failIndex {
		return errors.New("search index unavailable")
	}
	f.indexed = append(f.indexed, chunks...)
	return nil
}

func (f *flakySearchBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (f *flakySearchBackend) DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, knowledgeIDs...)
	return nil
}

func (f *flakySearchBackend) Health(ctx context.Context) error { return nil }

func (f *flakySearchBackend) setFailIndex(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failIndex = fail
}

func (f *flakySearchBackend) indexedKnowledgeIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for _, c := range f.indexed {
		if !seen[c.KnowledgeID] {
			seen[c.KnowledgeID] = true
			out = append(out, c.KnowledgeID)
		}
	}
	return out
}

func (f *flakySearchBackend) stats() (attempts int, indexed []backend.IndexChunk, deleted []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	indexed = append(indexed, f.indexed...)
	deleted = append(deleted, f.deleted...)
	return f.indexAttempts, indexed, deleted
}

func newReusableLLMServer(t *testing.T) *httptest.Server {
	t.Helper()
	reply := `{"reusable":true,"reusable_confidence":0.95,"reason":"reusable convention","title":"Weekly deployment checklist","summary":"The weekly deployment checklist prevents rollbacks after a failed release.","confidence":0.9}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
			"usage":   map[string]int{"total_tokens": 12},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newDistillWikiService mirrors testService but also returns the data dir so
// tests can break and restore the git-backed wiki store.
func newDistillWikiService(t *testing.T) (*Service, *store.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 424242, EmbeddingDim: 32, SearchBackend: "embedded"}
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s, err := New(context.Background(), st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.MVP.ObservationHours = 0
	s.MVP.MergeWindowSec = 0
	s.MVP.ReusableMinConfidence = 0.7
	acl, err := st.EnsureDefaultACL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s, st, acl.ID, dir
}

func waitDistillDone(t *testing.T, ctx context.Context, ex *scheduler.Executor, st *store.Store, taskID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := ex.ProcessOnce(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetDistillationTask(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == "done" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s did not reach done: %+v", taskID, got)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestDistillLeaseBusyBeyondSchedulerMaxAttempts(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_lease_sched", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 2, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	task := insertDistillTaskForTest(t, st, "sess-lease-sched", 1, "key_lease_sched", acl, "pending")
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())
	if !s.sessLease.acquire("sess-lease-sched", time.Minute) {
		t.Fatal("could not acquire test session lease")
	}
	// Run the executor far more times than MaxAttempts=2 while another task
	// holds the session lease. Soft retries must not fail the job or charge
	// either the scheduler or task attempt budget.
	for i := 0; i < 5; i++ {
		if _, err := ex.ProcessOnce(ctx); err != nil {
			t.Fatal(err)
		}
		gotJob, err := jobs.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotJob.Status != scheduler.StatusPending || gotJob.Attempt != 0 {
			t.Fatalf("iteration %d: job=%+v, want pending/attempt 0", i, gotJob)
		}
		gotTask, err := st.GetDistillationTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotTask.Status != "pending" || gotTask.Attempt != 0 {
			t.Fatalf("iteration %d: task=%+v, want pending/attempt 0", i, gotTask)
		}
		time.Sleep(2 * time.Millisecond)
	}

	s.sessLease.release("sess-lease-sched")
	waitDistillDone(t, ctx, ex, st, task.ID, 2*time.Second)

	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "done" || gotTask.Attempt != 1 {
		t.Fatalf("after lease release: task=%+v, want done/attempt 1", gotTask)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 1 {
		t.Fatalf("after lease release: job=%+v, want done/attempt 1", gotJob)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("lease retry should create one knowledge item: rows=%d err=%v", len(all), err)
	}
	state, ok, err := st.GetSessionState(ctx, "sess-lease-sched")
	if err != nil || !ok || state.LastDistilledTurn != 1 {
		t.Fatalf("watermark = %+v ok=%v err=%v, want 1", state, ok, err)
	}
}

func TestDistillSchedulerRecoversFreshRunningTaskAfterRestart(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_restart", acl)
	if _, err := s.SaveDistillConsistencyConfig(ctx, DistillConsistencyConfig{
		GapPolicy:           "skip",
		GapWaitTimeoutSec:   300,
		SessionLeaseMinutes: 1,
		DistillMaxRetries:   3,
	}, "test"); err != nil {
		t.Fatal(err)
	}
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	clock := &recoveryClock{t: time.Now().UTC()}
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 2, StaleRunningAfter: 30 * time.Second, Now: clock.Now})
	registerDistillHandler(ex, s)

	// Simulate a worker that claimed the task (attempt 1) and then crashed while
	// its 1-minute task lease was still fresh. The scheduler job it was running
	// is stale after 30s and must be requeued on restart.
	task := insertDistillTaskForTest(t, st, "sess-restart", 1, "key_restart", acl, "running")
	task.Attempt = 1
	task.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.UpdateDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	job := enqueueDistillJob(t, ctx, jobs, task.ID, clock.Now())
	claimed, ok, err := jobs.Claim(ctx, job.ID, clock.Now().Add(-time.Minute))
	if err != nil || !ok || claimed.Attempt != 1 {
		t.Fatalf("seed stale running job: ok=%v err=%v job=%+v", ok, err, claimed)
	}
	if n, err := jobs.RequeueStaleRunning(ctx, 30*time.Second, clock.Now()); err != nil || n != 1 {
		t.Fatalf("requeue stale running: n=%d err=%v", n, err)
	}

	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first post-restart run: n=%d err=%v", n, err)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusPending || gotJob.Attempt != 1 {
		t.Fatalf("fresh running task must defer without charging the job: %+v", gotJob)
	}
	if !gotJob.NextRunAt.After(clock.Now()) || gotJob.NextRunAt.Sub(clock.Now()) < 30*time.Second {
		t.Fatalf("deferred next_run_at=%v, want a delay near the remaining lease", gotJob.NextRunAt)
	}
	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "running" || gotTask.Attempt != 1 {
		t.Fatalf("fresh running task changed early: %+v", gotTask)
	}
	// Not yet eligible: the job must wait instead of repeated immediate runs.
	if n, _ := ex.ProcessOnce(ctx); n != 0 {
		t.Fatalf("job ran before its lease-aware delay, ran=%d", n)
	}

	// Simulate the lease expiring and the delayed retry becoming due.
	task.UpdatedAt = time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)
	if err := st.UpdateDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	clock.Advance(gotJob.NextRunAt.Sub(clock.Now()) + 10*time.Millisecond)
	waitDistillDone(t, ctx, ex, st, task.ID, 2*time.Second)

	gotTask, _ = st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "done" || gotTask.Attempt != 2 {
		t.Fatalf("after lease expiry: task=%+v, want done/attempt 2", gotTask)
	}
	gotJob, _ = jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 2 {
		t.Fatalf("after lease expiry: job=%+v, want done/attempt 2", gotJob)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("reclaimed task should create one knowledge item: rows=%d err=%v", len(all), err)
	}
	state, ok, err := st.GetSessionState(ctx, "sess-restart")
	if err != nil || !ok || state.LastDistilledTurn != 1 {
		t.Fatalf("watermark = %+v ok=%v err=%v, want 1", state, ok, err)
	}
}

func TestDistillStaleRunningAtAttemptCapFailsTerminal(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_cap_stale", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 5, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	task := insertDistillTaskForTest(t, st, "sess-cap-stale", 1, "key_cap_stale", acl, "running")
	task.Attempt = 4 // 1 initial + default distill_max_retries=3
	task.UpdatedAt = time.Now().UTC().Add(-11 * time.Minute).Format(time.RFC3339Nano)
	if err := st.UpdateDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("run stale capped task: n=%d err=%v", n, err)
	}
	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "failed" || gotTask.Attempt != 4 {
		t.Fatalf("stale capped task = %+v, want failed/attempt 4", gotTask)
	}
	if !strings.Contains(gotTask.ErrorMessage, "budget exhausted") {
		t.Fatalf("stale capped task error = %q, want budget-exhausted explanation", gotTask.ErrorMessage)
	}
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-cap-stale", 1)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != "failed" {
		t.Fatalf("turn status = %q, want failed", turn.Status)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 1 {
		t.Fatalf("stale capped job = %+v, want done/attempt 1", gotJob)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("stale capped task must not create knowledge: rows=%d err=%v", len(all), err)
	}
	// Re-running the terminal task is a no-op and must not resurrect it.
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("re-running terminal stale task: %v", err)
	}
	gotTask, _ = st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "failed" || gotTask.Attempt != 4 {
		t.Fatalf("terminal stale task changed: %+v", gotTask)
	}
}

func TestDistillRetryAfterIndexFailureFinalizes(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.LLM = llm.NewClient(llm.Config{APIBase: newReusableLLMServer(t).URL})
	fake := &flakySearchBackend{failIndex: true}
	s.Search = fake
	insertTestAPIKey(t, st, "key_idx_fail", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 5, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	task := insertDistillTaskForTest(t, st, "sess-index-fail", 1, "key_idx_fail", acl, "pending")
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())

	// First attempt saves the deterministic knowledge row, then fails in index.
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first attempt: n=%d err=%v", n, err)
	}
	firstTask, _ := st.GetDistillationTask(ctx, task.ID)
	if firstTask.Status != "failed" || firstTask.Attempt != 1 {
		t.Fatalf("after index failure: task=%+v, want failed/attempt 1", firstTask)
	}
	before, err := st.ListAllKnowledge(ctx)
	if err != nil || len(before) != 1 {
		t.Fatalf("after index failure: knowledge rows=%d err=%v, want 1 partial row", len(before), err)
	}
	knowledgeID := before[0].ID
	if before[0].Status != "provisional" {
		t.Fatalf("rolled-back knowledge status = %q, want provisional", before[0].Status)
	}
	firstJob, _ := jobs.Get(ctx, job.ID)
	if firstJob.Status != scheduler.StatusPending || firstJob.Attempt != 1 {
		t.Fatalf("after index failure: job=%+v, want pending/attempt 1", firstJob)
	}

	// Fix the index and let the scheduler retry recover the partial row.
	fake.setFailIndex(false)
	waitDistillDone(t, ctx, ex, st, task.ID, 2*time.Second)

	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "done" || gotTask.Attempt != 2 {
		t.Fatalf("after retry: task=%+v, want done/attempt 2", gotTask)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("retry must keep exactly one knowledge row: rows=%d err=%v", len(all), err)
	}
	if all[0].ID != knowledgeID {
		t.Fatalf("retry knowledge id=%s, want deterministic %s", all[0].ID, knowledgeID)
	}
	if all[0].Status != "active" {
		t.Fatalf("recovered knowledge status = %q, want active", all[0].Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 1 || ids[0] != knowledgeID {
		t.Fatalf("indexed knowledge ids = %v, want [%s]", ids, knowledgeID)
	}
	if attempts, _, _ := fake.stats(); attempts != 2 {
		t.Fatalf("index attempts = %d, want 2 (one failure + one success)", attempts)
	}
	if s.Wiki != nil {
		content, _, err := s.Wiki.Read(knowledgeID)
		if err != nil {
			t.Fatalf("recovered knowledge not published to wiki: %v", err)
		}
		if !strings.Contains(content, "Weekly deployment checklist") {
			t.Fatalf("wiki content = %q, want distilled title", content)
		}
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 0 {
		t.Fatalf("published recovery should not leave open review tickets: %+v", tickets)
	}
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-index-fail", 1)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != "distilled" {
		t.Fatalf("turn status = %q, want distilled", turn.Status)
	}
	state, ok, err := st.GetSessionState(ctx, "sess-index-fail")
	if err != nil || !ok || state.LastDistilledTurn != 1 {
		t.Fatalf("watermark = %+v ok=%v err=%v, want 1", state, ok, err)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 2 {
		t.Fatalf("after retry: job=%+v, want done/attempt 2", gotJob)
	}
}

func TestDistillRetryAfterWikiFailureFinalizes(t *testing.T) {
	ctx := context.Background()
	s, st, acl, dir := newDistillWikiService(t)
	if s.Wiki == nil {
		t.Skip("git wiki store unavailable")
	}
	s.LLM = llm.NewClient(llm.Config{APIBase: newReusableLLMServer(t).URL})
	insertTestAPIKey(t, st, "key_wiki_fail", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 5, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	task := insertDistillTaskForTest(t, st, "sess-wiki-fail", 1, "key_wiki_fail", acl, "pending")
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())

	wikiDir := filepath.Join(dir, "wiki")
	brokenDir := filepath.Join(dir, "wiki.broken")
	if err := os.Rename(wikiDir, brokenDir); err != nil {
		t.Fatalf("move wiki repo aside: %v", err)
	}
	restored := false
	defer func() {
		if !restored {
			_ = os.Rename(brokenDir, wikiDir)
		}
	}()

	// First attempt saves the active knowledge row, then fails publishing wiki.
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first attempt: n=%d err=%v", n, err)
	}
	firstTask, _ := st.GetDistillationTask(ctx, task.ID)
	if firstTask.Status != "failed" || firstTask.Attempt != 1 {
		t.Fatalf("after wiki failure: task=%+v, want failed/attempt 1", firstTask)
	}
	before, err := st.ListAllKnowledge(ctx)
	if err != nil || len(before) != 1 {
		t.Fatalf("after wiki failure: knowledge rows=%d err=%v, want 1 partial row", len(before), err)
	}
	knowledgeID := before[0].ID
	if _, _, err := s.Wiki.Read(knowledgeID); err == nil {
		t.Fatal("wiki node should not exist after the failed wiki publish")
	}

	if err := os.Rename(brokenDir, wikiDir); err != nil {
		t.Fatalf("restore wiki repo: %v", err)
	}
	restored = true
	waitDistillDone(t, ctx, ex, st, task.ID, 2*time.Second)

	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "done" || gotTask.Attempt != 2 {
		t.Fatalf("after retry: task=%+v, want done/attempt 2", gotTask)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("retry must keep exactly one knowledge row: rows=%d err=%v", len(all), err)
	}
	if all[0].ID != knowledgeID {
		t.Fatalf("retry knowledge id=%s, want deterministic %s", all[0].ID, knowledgeID)
	}
	if all[0].Status != "active" {
		t.Fatalf("recovered knowledge status = %q, want active", all[0].Status)
	}
	content, _, err := s.Wiki.Read(knowledgeID)
	if err != nil {
		t.Fatalf("recovered knowledge not published to wiki: %v", err)
	}
	if !strings.Contains(content, "Weekly deployment checklist") {
		t.Fatalf("wiki content = %q, want distilled title", content)
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 0 {
		t.Fatalf("published recovery should not leave open review tickets: %+v", tickets)
	}
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-wiki-fail", 1)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != "distilled" {
		t.Fatalf("turn status = %q, want distilled", turn.Status)
	}
	state, ok, err := st.GetSessionState(ctx, "sess-wiki-fail")
	if err != nil || !ok || state.LastDistilledTurn != 1 {
		t.Fatalf("watermark = %+v ok=%v err=%v, want 1", state, ok, err)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 2 {
		t.Fatalf("after retry: job=%+v, want done/attempt 2", gotJob)
	}
}

func TestDistillRetriesBeyondSchedulerMaxAttempts(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if _, err := s.SaveDistillConsistencyConfig(ctx, DistillConsistencyConfig{
		GapPolicy:           "skip",
		GapWaitTimeoutSec:   300,
		SessionLeaseMinutes: 10,
		DistillMaxRetries:   10,
	}, "test"); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKey(t, st, "unused_key", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	// Executor MaxAttempts=5 is below 1+distill_max_retries=11: the error
	// budget advertised by ProcessDistillationTask must win.
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 5, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	// Missing API key makes every attempt fail after claiming one task attempt.
	task := insertDistillTaskForTest(t, st, "sess-retry10", 1, "key_never_exists", acl, "pending")
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())

	seen := map[int]bool{}
	jobPendingAtAttempt6 := false
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := ex.ProcessOnce(ctx); err != nil {
			t.Fatal(err)
		}
		gotTask, err := st.GetDistillationTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		gotJob, err := jobs.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		seen[gotTask.Attempt] = true
		if gotTask.Attempt >= 6 {
			if gotJob.Status == scheduler.StatusFailed && gotTask.Attempt < 11 {
				t.Fatalf("job failed before advertised budget at task attempt %d: job=%+v", gotTask.Attempt, gotJob)
			}
			if gotJob.Status == scheduler.StatusPending {
				if gotJob.Attempt < 6 {
					t.Fatalf("job attempt %d behind task attempt %d", gotJob.Attempt, gotTask.Attempt)
				}
				jobPendingAtAttempt6 = true
			}
		}
		if gotJob.Status == scheduler.StatusFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not exhaust advertised budget: job=%+v task=%+v", gotJob, gotTask)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !jobPendingAtAttempt6 {
		t.Fatal("never observed the job running beyond scheduler MaxAttempts=5")
	}
	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Attempt != 11 || gotTask.Status != "failed" {
		t.Fatalf("final task = %+v, want failed/attempt 11", gotTask)
	}
	if len(seen) != 11 {
		t.Fatalf("observed task attempts = %d (%v), want 11", len(seen), seen)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusFailed || gotJob.Attempt != 11 {
		t.Fatalf("final job = %+v, want failed/attempt 11", gotJob)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("failing task must not create knowledge: rows=%d err=%v", len(all), err)
	}
}

func TestDistillFinalAttemptPostSaveFailureCreatesReviewTicket(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.LLM = llm.NewClient(llm.Config{APIBase: newReusableLLMServer(t).URL})
	fake := &flakySearchBackend{failIndex: true}
	s.Search = fake
	if _, err := s.SaveDistillConsistencyConfig(ctx, DistillConsistencyConfig{
		GapPolicy:           "skip",
		GapWaitTimeoutSec:   300,
		SessionLeaseMinutes: 10,
		DistillMaxRetries:   0,
	}, "test"); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKey(t, st, "key_last_attempt", acl)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 5, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)

	task := insertDistillTaskForTest(t, st, "sess-last-attempt", 1, "key_last_attempt", acl, "pending")
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("only attempt: n=%d err=%v", n, err)
	}
	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Status != "failed" || gotTask.Attempt != 1 {
		t.Fatalf("exhausted task = %+v, want failed/attempt 1", gotTask)
	}
	gotJob, _ := jobs.Get(ctx, job.ID)
	if gotJob.Status != scheduler.StatusFailed || gotJob.Attempt != 1 {
		t.Fatalf("exhausted job = %+v, want failed/attempt 1 (advertised budget 1)", gotJob)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 || all[0].Status != "provisional" {
		t.Fatalf("partial knowledge = %+v err=%v, want one provisional row", all, err)
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 1 || tickets[0].KnowledgeID != all[0].ID {
		t.Fatalf("open review tickets = %+v, want one for knowledge %s", tickets, all[0].ID)
	}
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-last-attempt", 1)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != "failed" {
		t.Fatalf("turn status = %q, want failed", turn.Status)
	}
	if state, ok, err := st.GetSessionState(ctx, "sess-last-attempt"); err != nil || (ok && state.LastDistilledTurn != 0) {
		t.Fatalf("watermark must not advance on exhausted attempt: state=%+v ok=%v err=%v", state, ok, err)
	}
}
