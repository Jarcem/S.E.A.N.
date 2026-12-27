package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/scheduler"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// insertTurnOnly records a turn conclusion without creating a distillation task
// so gap-wait tests control exactly which task runs.
func insertTurnOnly(t *testing.T, st *store.Store, sessionID string, turnSeq int, projectID, domainName, aclPolicyID, content string) {
	t.Helper()
	now := domain.Now()
	tc := domain.TurnConclusion{
		ID:               domain.NewID("turn"),
		SessionID:        sessionID,
		TurnSeq:          turnSeq,
		ConclusionDigest: "digest-" + sessionID + "-" + content[:min(len(content), 24)],
		Content:          content,
		ContentHash:      "hash-" + sessionID + "-" + content,
		ProjectID:        projectID,
		KnowledgeDomain:  domainName,
		ACLPolicyID:      aclPolicyID,
		Status:           "submitted",
		CreatedAt:        now,
	}
	if _, _, err := st.InsertTurnConclusionIfAbsent(context.Background(), tc); err != nil {
		t.Fatalf("insert turn conclusion: %v", err)
	}
}

func saveWaitGapConfig(t *testing.T, s *Service, timeoutSec int) {
	t.Helper()
	if _, err := s.SaveDistillConsistencyConfig(context.Background(), DistillConsistencyConfig{
		GapPolicy:           "wait",
		GapWaitTimeoutSec:   timeoutSec,
		SessionLeaseMinutes: 10,
		DistillMaxRetries:   3,
	}, "test"); err != nil {
		t.Fatal(err)
	}
}

func saveSkipGapConfig(t *testing.T, s *Service) {
	t.Helper()
	if _, err := s.SaveDistillConsistencyConfig(context.Background(), DistillConsistencyConfig{
		GapPolicy:           "skip",
		GapWaitTimeoutSec:   300,
		SessionLeaseMinutes: 10,
		DistillMaxRetries:   3,
	}, "test"); err != nil {
		t.Fatal(err)
	}
}

func hasAuditAction(audit []domain.AuditEvent, action string, detailParts ...string) bool {
	for _, a := range audit {
		if a.Action != action {
			continue
		}
		ok := true
		for _, part := range detailParts {
			if !strings.Contains(a.Detail, part) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestGapPolicyWaitDefersThenMergesWhenGapFilled drives the real scheduler
// executor: task for turn 2 arrives before turn 1. It must defer without
// consuming either attempt budget or holding the session lease, then merge
// turns 1..2 once the missing turn arrives.
func TestGapPolicyWaitDefersThenMergesWhenGapFilled(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.MVP.MergeWindowSec = 600
	saveWaitGapConfig(t, s, 300)
	insertTestAPIKey(t, st, "key_gap_wait", acl)

	const session = "sess-gap-wait"
	task := insertDistillTaskForTest(t, st, session, 2, "key_gap_wait", acl, "pending")
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	ex := newDistillExecutor(jobs, scheduler.Config{MaxAttempts: 2, StaleRunningAfter: 30 * time.Second})
	registerDistillHandler(ex, s)
	job := enqueueDistillJob(t, ctx, jobs, task.ID, time.Now().UTC())

	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first schedule: n=%d err=%v", n, err)
	}
	gotJob, err := jobs.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotJob.Status != scheduler.StatusPending || gotJob.Attempt != 0 {
		t.Fatalf("gap wait must soft-retry the job without charging attempts: %+v", gotJob)
	}
	gotTask, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != "pending" || gotTask.Attempt != 0 {
		t.Fatalf("gap wait must release the claim: task=%+v, want pending/attempt 0", gotTask)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("deferred gap wait must not create knowledge: rows=%d err=%v", len(all), err)
	}
	if state, ok, err := st.GetSessionState(ctx, session); err != nil || (ok && state.LastDistilledTurn != 0) {
		t.Fatalf("gap wait must not advance the watermark: state=%+v ok=%v err=%v", state, ok, err)
	}
	// The per-session lease must be free while waiting.
	if !s.sessLease.acquire(session, time.Minute) {
		t.Fatal("gap wait must not hold the per-session lease")
	}
	s.sessLease.release(session)

	// The wait start is persisted so the timeout survives soft retries.
	waitKey := gapWaitSettingPrefix + session
	if raw, ok, err := st.GetSetting(ctx, waitKey); err != nil || !ok || strings.TrimSpace(raw) == "" {
		t.Fatalf("gap wait start not persisted: raw=%q ok=%v err=%v", raw, ok, err)
	}

	// The missing turn arrives; the next eligible scheduler run must merge 1..2.
	insertTurnOnly(t, st, session, 1, "proj", "delivery", acl, "First turn: deployment checklist prevents rollback.")
	waitDistillDone(t, ctx, ex, st, task.ID, 3*time.Second)

	gotTask, err = st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != "done" || gotTask.Attempt != 1 {
		t.Fatalf("after gap fill: task=%+v, want done/attempt 1 (wait never charged an attempt)", gotTask)
	}
	gotJob, err = jobs.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotJob.Status != scheduler.StatusDone || gotJob.Attempt != 1 {
		t.Fatalf("after gap fill: job=%+v, want done/attempt 1", gotJob)
	}
	state, ok, err := st.GetSessionState(ctx, session)
	if err != nil || !ok || state.LastDistilledTurn != 2 {
		t.Fatalf("watermark after gap fill = %+v ok=%v err=%v, want 2", state, ok, err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("gap-filled distillation must merge into one knowledge row: rows=%d err=%v", len(all), err)
	}
	if !strings.Contains(all[0].Summary, "First turn: deployment checklist prevents rollback.") ||
		!strings.Contains(all[0].Summary, "weekly deployment checklist prevents rollbacks") {
		t.Fatalf("merged summary = %q, want both turn 1 and turn 2 content", all[0].Summary)
	}
	for _, seq := range []int{1, 2} {
		turn, err := st.GetTurnConclusionBySessionSeq(ctx, session, seq)
		if err != nil {
			t.Fatal(err)
		}
		if turn.Status != "distilled" {
			t.Fatalf("turn %d status = %q, want distilled after merge", seq, turn.Status)
		}
	}
	if raw, ok, err := st.GetSetting(ctx, waitKey); err != nil || (ok && strings.TrimSpace(raw) != "") {
		t.Fatalf("gap wait marker should be cleared after gap fill: raw=%q ok=%v err=%v", raw, ok, err)
	}
	audit, err := st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	if hasAuditAction(audit, "turn_seq_gap") {
		t.Fatalf("gap was filled before timeout; unexpected turn_seq_gap audit: %+v", audit)
	}
}

func TestGapPolicyWaitTimesOutThenSkipsWithAudit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveWaitGapConfig(t, s, 1)
	insertTestAPIKey(t, st, "key_gap_timeout", acl)

	const session = "sess-gap-timeout"
	task := insertDistillTaskForTest(t, st, session, 3, "key_gap_timeout", acl, "pending")
	err := s.ProcessDistillationTask(ctx, task.ID)
	if err == nil || !scheduler.IsDeferred(err) {
		t.Fatalf("first run with missing turns 1..2 should soft-retry, got %v", err)
	}
	gotTask, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != "pending" || gotTask.Attempt != 0 {
		t.Fatalf("timed-out-later wait must first release its claim: task=%+v", gotTask)
	}

	// Pretend the wait started long enough ago that the configured 1s timeout
	// has already elapsed when the soft retry runs.
	waitKey := gapWaitSettingPrefix + session
	if err := st.SetSetting(ctx, waitKey, time.Now().UTC().Add(-2*time.Second).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("after gap wait timeout, processing should proceed with skip: %v", err)
	}
	gotTask, err = st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != "done" || gotTask.Attempt != 1 {
		t.Fatalf("after timeout: task=%+v, want done/attempt 1", gotTask)
	}
	state, ok, err := st.GetSessionState(ctx, session)
	if err != nil || !ok || state.LastDistilledTurn != 3 {
		t.Fatalf("watermark after timeout = %+v ok=%v err=%v, want 3", state, ok, err)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 1 {
		t.Fatalf("timeout skip should still distill turn 3 into one row: rows=%d err=%v", len(all), err)
	}
	audit, err := st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !hasAuditAction(audit, "turn_seq_gap", "turn_seq=1", "gap_policy=wait") ||
		!hasAuditAction(audit, "turn_seq_gap", "turn_seq=2", "gap_policy=wait") {
		t.Fatalf("expected turn_seq_gap audits for missing turns 1 and 2: %+v", audit)
	}
	if !hasAuditAction(audit, "turn_seq_gap_wait_timeout", "turn_seq=[1 2]") {
		t.Fatalf("expected gap wait timeout audit: %+v", audit)
	}
	if raw, ok, err := st.GetSetting(ctx, waitKey); err != nil || (ok && strings.TrimSpace(raw) != "") {
		t.Fatalf("gap wait marker should be cleared after timeout: raw=%q ok=%v err=%v", raw, ok, err)
	}
}

// TestGapPolicyWaitIsDefaultButSkipRemainsExplicitlyAvailable pins the R-09
// default: a fresh install waits for missing turns (soft retry without
// consuming attempts), while an explicit skip config keeps the immediate
// skip-and-audit behaviour.
func TestGapPolicyWaitIsDefaultButSkipRemainsExplicitlyAvailable(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	cfg, err := s.LoadDistillConsistencyConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GapPolicy != "wait" || cfg.GapWaitTimeoutSec != 300 || cfg.SessionLeaseMinutes != 10 || cfg.DistillMaxRetries != 3 {
		t.Fatalf("default distill consistency = %+v, want wait/300/10/3", cfg)
	}
	insertTestAPIKey(t, st, "key_gap_skip", acl)
	const defaultSession = "sess-gap-default-wait"
	defaultTask := insertDistillTaskForTest(t, st, defaultSession, 2, "key_gap_skip", acl, "pending")
	err = s.ProcessDistillationTask(ctx, defaultTask.ID)
	if err == nil || !scheduler.IsDeferred(err) {
		t.Fatalf("default wait must defer a missing-turn task, got err=%v", err)
	}
	gotDefault, err := st.GetDistillationTask(ctx, defaultTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDefault.Status != "pending" || gotDefault.Attempt != 0 {
		t.Fatalf("default wait task = %+v, want pending/attempt 0", gotDefault)
	}
	if all, err := st.ListAllKnowledge(ctx); err != nil || len(all) != 0 {
		t.Fatalf("deferred default wait must not create knowledge: rows=%d err=%v", len(all), err)
	}

	// Explicitly selecting skip restores the immediate gap-processing path.
	saveSkipGapConfig(t, s)
	const session = "sess-gap-skip"
	task := insertDistillTaskForTest(t, st, session, 3, "key_gap_skip", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("skip policy must process gaps immediately without soft retry: %v", err)
	}
	gotTask, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != "done" || gotTask.Attempt != 1 {
		t.Fatalf("skip task = %+v, want done/attempt 1", gotTask)
	}
	audit, err := st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !hasAuditAction(audit, "turn_seq_gap", "turn_seq=1", "gap_policy=skip") ||
		!hasAuditAction(audit, "turn_seq_gap", "turn_seq=2", "gap_policy=skip") {
		t.Fatalf("expected skip gap audits for turns 1 and 2: %+v", audit)
	}
	if _, ok, err := st.GetSetting(ctx, gapWaitSettingPrefix+session); err != nil || ok {
		t.Fatalf("skip policy must not create gap wait state: ok=%v err=%v", ok, err)
	}
}
