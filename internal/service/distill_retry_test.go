package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/scheduler"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func insertTestAPIKey(t *testing.T, st *store.Store, id, acl string) {
	t.Helper()
	k := domain.APIKey{ID: id, KeyHash: "hash-" + id, Name: "agent", Role: "rd-agent", ACLPolicyID: acl, Status: "active", Scopes: []string{"*"}, CreatedAt: domain.Now()}
	if err := st.InsertAPIKey(context.Background(), k); err != nil {
		t.Fatalf("insert api key %s: %v", id, err)
	}
}

// insertDistillTaskForTest seeds one turn conclusion and its distillation task
// (both bound to aclPolicyID) so retry behaviour can be driven deterministically
// through ProcessDistillationTask.
func insertDistillTaskForTest(t *testing.T, st *store.Store, sessionID string, turnSeq int, apiKeyID, aclPolicyID, status string) domain.DistillationTask {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	tc := domain.TurnConclusion{
		ID:               domain.NewID("turn"),
		SessionID:        sessionID,
		TurnSeq:          turnSeq,
		ConclusionDigest: "Weekly deployment checklist prevents rollback",
		Content:          "We learned that the weekly deployment checklist prevents rollbacks after a failed release.",
		ContentHash:      "hash-" + sessionID + "-" + status,
		ProjectID:        "proj",
		KnowledgeDomain:  "delivery",
		ACLPolicyID:      aclPolicyID,
		Status:           "submitted",
		CreatedAt:        now,
	}
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, tc); err != nil {
		t.Fatalf("insert turn conclusion: %v", err)
	}
	task := domain.DistillationTask{
		ID:          domain.NewID("distill"),
		SessionID:   sessionID,
		TurnSeq:     turnSeq,
		APIKeyID:    apiKeyID,
		ACLPolicyID: aclPolicyID,
		Status:      status,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.InsertDistillationTask(ctx, task); err != nil {
		t.Fatalf("insert distillation task: %v", err)
	}
	return task
}

func TestDistillRetryAfterDependencyFixed(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// The task references an API key that does not exist yet, so the first
	// attempt fails in a dependency lookup (a transient upstream failure).
	task := insertDistillTaskForTest(t, st, "sess-retry", 1, "key_late", acl, "pending")

	if err := s.ProcessDistillationTask(ctx, task.ID); err == nil {
		t.Fatal("first attempt should fail while the API key dependency is missing")
	}
	afterFail, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterFail.Status != "failed" || afterFail.Attempt != 1 {
		t.Fatalf("after failed attempt: status=%q attempt=%d, want failed/1", afterFail.Status, afterFail.Attempt)
	}
	if afterFail.ErrorMessage == "" {
		t.Fatal("failed attempt should record its error message")
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("failed attempt must not create knowledge: %d rows, err=%v", len(all), err)
	}

	// Fix the dependency, then let the scheduler-style retry reclaim the failed
	// task. It must complete and create exactly one knowledge item.
	insertTestAPIKey(t, st, "key_late", acl)
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("retry after dependency fix: %v", err)
	}
	afterRetry, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterRetry.Status != "done" || afterRetry.Attempt != 2 {
		t.Fatalf("after retry: status=%q attempt=%d, want done/2", afterRetry.Status, afterRetry.Attempt)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("retry should create exactly one knowledge item, got %d", len(all))
	}
	// A further call for the completed task is a no-op and must not duplicate.
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("processing done task: %v", err)
	}
	all, err = st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("completed task must not duplicate knowledge, got %d rows", len(all))
	}
}

func TestDistillAttemptCapHonorsConfiguredRetries(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if _, err := s.SaveDistillConsistencyConfig(ctx, DistillConsistencyConfig{
		GapPolicy:           "skip",
		GapWaitTimeoutSec:   300,
		SessionLeaseMinutes: 10,
		DistillMaxRetries:   2,
	}, "test"); err != nil {
		t.Fatal(err)
	}
	task := insertDistillTaskForTest(t, st, "sess-cap", 1, "key_missing", acl, "pending")
	const wantAttempts = 3 // 1 initial attempt + 2 configured retries

	for attempt := 1; attempt <= wantAttempts; attempt++ {
		if err := s.ProcessDistillationTask(ctx, task.ID); err == nil {
			t.Fatalf("attempt %d: expected a retryable error", attempt)
		}
		got, err := st.GetDistillationTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "failed" || got.Attempt != attempt {
			t.Fatalf("after attempt %d: status=%q attempt=%d, want failed/%d", attempt, got.Status, got.Attempt, attempt)
		}
	}

	// The next scheduler retry must not claim beyond the configured cap.
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("retry beyond the attempt cap should be a no-op, got %v", err)
	}
	got, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempt != wantAttempts || got.Status != "failed" {
		t.Fatalf("exhausted task: status=%q attempt=%d, want failed/%d", got.Status, got.Attempt, wantAttempts)
	}
	// Fixing the dependency later cannot revive an exhausted task.
	insertTestAPIKey(t, st, "key_missing", acl)
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("exhausted task should remain a no-op, got %v", err)
	}
	got, err = st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempt != wantAttempts || got.Status != "failed" {
		t.Fatalf("exhausted task changed after dependency fix: status=%q attempt=%d", got.Status, got.Attempt)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("exhausted task must not create knowledge: %d rows, err=%v", len(all), err)
	}
}

func TestDistillLeaseBusyRequeuesTask(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_lease", acl)
	task := insertDistillTaskForTest(t, st, "sess-lease", 1, "key_lease", acl, "pending")

	// Another task for the same session currently holds the per-session lease.
	if !s.sessLease.acquire("sess-lease", time.Minute) {
		t.Fatal("could not acquire test session lease")
	}
	if err := s.ProcessDistillationTask(ctx, task.ID); err == nil {
		t.Fatal("expected a retryable error while the session lease is busy")
	}
	got, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "pending" || got.Attempt != 0 {
		t.Fatalf("lease-busy task must return to pending and roll back its attempt: status=%q attempt=%d", got.Status, got.Attempt)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("lease-busy attempt must not create knowledge: %d rows, err=%v", len(all), err)
	}

	// After the lease is released the scheduler retry succeeds.
	s.sessLease.release("sess-lease")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("retry after lease release: %v", err)
	}
	got, err = st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "done" || got.Attempt != 1 {
		t.Fatalf("after lease release: status=%q attempt=%d, want done/1", got.Status, got.Attempt)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 1 {
		t.Fatalf("lease retry should create exactly one knowledge item: %d rows, err=%v", len(all), err)
	}
}

func TestDistillReclaimsStaleRunningTask(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_stale", acl)
	task := insertDistillTaskForTest(t, st, "sess-stale", 1, "key_stale", acl, "running")
	task.Attempt = 1
	task.UpdatedAt = time.Now().UTC().Add(-11 * time.Minute).Format(time.RFC3339Nano)
	if err := st.UpdateDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("stale running task should be reclaimed: %v", err)
	}
	got, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "done" || got.Attempt != 2 {
		t.Fatalf("stale running task after reclaim: status=%q attempt=%d, want done/2", got.Status, got.Attempt)
	}
}

func TestDistillSchedulerRetryAfterDependencyFixed(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	exec := scheduler.NewExecutor(jobs, scheduler.Config{
		MaxAttempts:  5,
		BaseBackoff:  time.Millisecond,
		MaxBackoff:   2 * time.Millisecond,
		ScanInterval: time.Millisecond,
	})
	exec.Register("distillation", func(ctx context.Context, payload json.RawMessage) error {
		var p DistillTaskPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return s.ProcessDistillationTask(ctx, p.TaskID)
	})

	// The task references an API key that does not exist yet, so the first
	// scheduler execution fails and the executor must reschedule the job.
	if _, err := s.SubmitTurnConclusion(ctx, TurnEventInput{
		SessionID:        "sess-sched",
		TurnSeq:          1,
		ConclusionDigest: "Weekly deployment checklist prevents rollback",
		Content:          "We learned that the weekly deployment checklist prevents rollbacks after a failed release.",
		ProjectID:        "proj",
		KnowledgeDomain:  "delivery",
	}, "key_sched", acl); err != nil {
		t.Fatal(err)
	}
	if n, err := exec.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first scheduler run: n=%d err=%v", n, err)
	}
	task, err := st.FindDistillationTask(ctx, "sess-sched", 1)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "failed" || task.Attempt != 1 {
		t.Fatalf("after first scheduler run: status=%q attempt=%d, want failed/1", task.Status, task.Attempt)
	}

	// Fix the dependency and let the scheduler's retry reclaim the failed task.
	insertTestAPIKey(t, st, "key_sched", acl)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := exec.ProcessOnce(ctx); err != nil {
			t.Fatal(err)
		}
		task, err = st.GetDistillationTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduler did not reclaim the failed task: status=%q attempt=%d", task.Status, task.Attempt)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if task.Attempt != 2 {
		t.Fatalf("scheduler retry attempt = %d, want 2", task.Attempt)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("scheduler retry should create exactly one knowledge item, got %d", len(all))
	}
}

func TestDistillDoesNotReclaimFreshRunningTask(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	insertTestAPIKey(t, st, "key_fresh", acl)
	task := insertDistillTaskForTest(t, st, "sess_fresh", 1, "key_fresh", acl, "running")
	task.Attempt = 1
	if err := st.UpdateDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	err := s.ProcessDistillationTask(ctx, task.ID)
	if err == nil {
		t.Fatal("fresh running task should request a deferred retry")
	}
	if !scheduler.IsDeferred(err) {
		t.Fatalf("fresh running task error = %v, want a scheduler soft retry", err)
	}
	var deferred *scheduler.DeferredError
	if !errors.As(err, &deferred) || deferred.After <= 0 {
		t.Fatalf("fresh running task deferred delay = %+v, want positive lease delay", deferred)
	}
	got, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.Attempt != 1 {
		t.Fatalf("fresh running task changed: status=%q attempt=%d, want running/1", got.Status, got.Attempt)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("fresh running task must not create knowledge: %d rows, err=%v", len(all), err)
	}
}
