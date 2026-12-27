package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func insertKey(t *testing.T, s *Service, acl string) string {
	t.Helper()
	now := domain.Now()
	k := domain.APIKey{ID: "key_test", KeyHash: "x:y", Name: "agent", Role: "rd-agent", ACLPolicyID: acl, Status: "active", Scopes: []string{"*"}, CreatedAt: now}
	if err := s.St.InsertAPIKey(context.Background(), k); err != nil {
		t.Fatal(err)
	}
	return "key_test"
}

func TestDistillIdempotencyOnRetry(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	key := insertKey(t, s, acl)
	r, err := s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-1", TurnSeq: 1, ConclusionDigest: "d", Content: "c", ProjectID: "proj", KnowledgeDomain: "delivery"}, key, acl)
	if err != nil || r.EventID == "" {
		t.Fatalf("submit: %+v %v", r, err)
	}
	waitFor(t, "distill done", func() bool {
		ts, _ := st.FindDistillationTask(ctx, "sess-1", 1)
		return ts.Status == "done"
	})
	all, _ := st.ListAllKnowledge(ctx)
	if len(all) != 1 {
		t.Fatalf("expected one knowledge, got %d", len(all))
	}
	kid := all[0].ID
	// Simulate a crash between save and watermark commit: reset the watermark and
	// create a fresh pending task for the same turn; the deterministic id must dedupe.
	if err := st.SetSessionState(ctx, "sess-1", 0); err != nil {
		t.Fatal(err)
	}
	now := domain.Now()
	task := domain.DistillationTask{ID: domain.NewID("distill"), SessionID: "sess-1", TurnSeq: 1, APIKeyID: key, ACLPolicyID: acl, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	all2, _ := st.ListAllKnowledge(ctx)
	if len(all2) != 1 || all2[0].ID != kid {
		t.Fatalf("retry duplicated knowledge: %d rows, id=%s want %s", len(all2), all2[0].ID, kid)
	}
	taskAfter, _ := st.GetDistillationTask(ctx, task.ID)
	if taskAfter.Status != "done" {
		t.Fatalf("retry task not done: %+v", taskAfter)
	}
}

func TestTurnSeqGapBoundaryAudit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// This test covers boundary-gap auditing on the immediate skip path; pin the
	// explicit skip policy now that wait is the default.
	saveSkipGapConfig(t, s)
	key := insertKey(t, s, acl)
	s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-2", TurnSeq: 1, ConclusionDigest: "d1", Content: "c1", ProjectID: "proj", KnowledgeDomain: "delivery"}, key, acl)
	waitFor(t, "turn 1 done", func() bool {
		ts, _ := st.FindDistillationTask(ctx, "sess-2", 1)
		return ts.Status == "done"
	})
	// Skip turn 2; submit turn 3. The boundary gap (turn 2) must be audited.
	s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-2", TurnSeq: 3, ConclusionDigest: "d3", Content: "c3", ProjectID: "proj", KnowledgeDomain: "delivery"}, key, acl)
	waitFor(t, "turn 3 done", func() bool {
		ts, _ := st.FindDistillationTask(ctx, "sess-2", 3)
		return ts.Status == "done"
	})
	audit, _ := st.ListAudit(ctx, 200, 0)
	found := false
	for _, a := range audit {
		if a.Action == "turn_seq_gap" && strings.Contains(a.Detail, "turn_seq=2") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected boundary gap audit for turn_seq=2, got %+v", audit)
	}
}

func TestLateTurnIgnoredAudit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	key := insertKey(t, s, acl)
	s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-3", TurnSeq: 1, ConclusionDigest: "d", Content: "c", ProjectID: "proj", KnowledgeDomain: "delivery"}, key, acl)
	waitFor(t, "turn done", func() bool {
		ts, _ := st.FindDistillationTask(ctx, "sess-3", 1)
		return ts.Status == "done"
	})
	now := domain.Now()
	task := domain.DistillationTask{ID: domain.NewID("distill"), SessionID: "sess-3", TurnSeq: 1, APIKeyID: key, ACLPolicyID: acl, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	audit, _ := st.ListAudit(ctx, 200, 0)
	found := false
	for _, a := range audit {
		if a.Action == "late_turn_ignored" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected late_turn_ignored audit")
	}
	all, _ := st.ListAllKnowledge(ctx)
	if len(all) != 1 {
		t.Fatalf("late turn must not create knowledge, got %d", len(all))
	}
}
