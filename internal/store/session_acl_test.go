package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func turnForACL(sessionID string, turnSeq int, aclID, contentHash string) domain.TurnConclusion {
	return domain.TurnConclusion{
		ID:               domain.NewID("turn"),
		SessionID:        sessionID,
		TurnSeq:          turnSeq,
		ConclusionDigest: "digest-" + contentHash,
		Content:          "content-" + contentHash,
		ContentHash:      contentHash,
		ACLPolicyID:      aclID,
		Status:           "submitted",
		CreatedAt:        domain.Now(),
	}
}

// TestTurnConclusionCrossACLSessionRejected verifies fail-closed session
// ownership at the store boundary: a session_id belongs to the ACL of its first
// accepted turn, and any other ACL reusing it is rejected with a conflict rather
// than merged. Same-ACL idempotency and multi-turn writes still work.
func TestTurnConclusionCrossACLSessionRejected(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)

	// First accepted turn binds "shared" to acl-a.
	first := turnForACL("shared", 1, "acl-a", "h1")
	first.ArtifactRefs = []string{"artifact-a"}
	got, created, err := s.InsertTurnConclusionIfAbsent(ctx, first)
	if err != nil || !created || got.ID != first.ID || got.ACLPolicyID != "acl-a" {
		t.Fatalf("first insert: got=%+v created=%v err=%v", got, created, err)
	}

	// Same ACL, same turn/content remains idempotent and returns the original row.
	dup, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("shared", 1, "acl-a", "h1"))
	if err != nil || created || dup.ID != first.ID || dup.ACLPolicyID != "acl-a" {
		t.Fatalf("same-ACL duplicate: got=%+v created=%v err=%v", got, created, err)
	}
	// Same ACL, different content is still the ordinary content conflict.
	if _, _, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("shared", 1, "acl-a", "h1-different")); !errors.Is(err, ErrConflict) || errors.Is(err, ErrSessionACLConflict) {
		t.Fatalf("same-ACL content conflict: err=%v, want plain ErrConflict", err)
	}
	// Same ACL may append further turns.
	second, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("shared", 2, "acl-a", "h2"))
	if err != nil || !created || second.ACLPolicyID != "acl-a" {
		t.Fatalf("same-ACL second turn: got=%+v created=%v err=%v", second, created, err)
	}

	// Another ACL appending the next turn is rejected before insert.
	_, created, err = s.InsertTurnConclusionIfAbsent(ctx, turnForACL("shared", 3, "acl-b", "h3"))
	if created || !errors.Is(err, ErrConflict) || !errors.Is(err, ErrSessionACLConflict) {
		t.Fatalf("cross-ACL append: created=%v err=%v, want ErrSessionACLConflict wrapping ErrConflict", created, err)
	}
	if msg := err.Error(); !strings.Contains(msg, "owned by ACL") || !strings.Contains(msg, "acl-a") || !strings.Contains(msg, "acl-b") {
		t.Fatalf("cross-ACL error message not clear: %q", msg)
	}

	// Another ACL replaying an existing turn_seq with identical content is a
	// conflict, never an idempotent duplicate.
	replay := turnForACL("shared", 1, "acl-b", "h1")
	_, created, err = s.InsertTurnConclusionIfAbsent(ctx, replay)
	if created || !errors.Is(err, ErrSessionACLConflict) {
		t.Fatalf("cross-ACL replay: created=%v err=%v, want ErrSessionACLConflict", created, err)
	}

	// Legacy/empty ACL rows from the same session can never be joined by a real ACL.
	_, created, err = s.InsertTurnConclusionIfAbsent(ctx, turnForACL("shared", 4, "", "h4"))
	if created || !errors.Is(err, ErrSessionACLConflict) {
		t.Fatalf("empty-ACL append to owned session: created=%v err=%v, want ErrSessionACLConflict", created, err)
	}

	rows, err := s.ListTurnConclusionsBySessionRange(ctx, "shared", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].TurnSeq != 1 || rows[1].TurnSeq != 2 {
		t.Fatalf("shared session rows = %+v, want only ACL a turns 1..2", rows)
	}
	for _, r := range rows {
		if r.ACLPolicyID != "acl-a" {
			t.Fatalf("shared session row %d has ACL %q, want acl-a", r.TurnSeq, r.ACLPolicyID)
		}
	}

	// A different session_id under ACL b is unaffected and accepts its own turns.
	ownB, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("b-session", 1, "acl-b", "hb1"))
	if err != nil || !created || ownB.ACLPolicyID != "acl-b" {
		t.Fatalf("acl-b own session: got=%+v created=%v err=%v", ownB, created, err)
	}
}

// TestTurnConclusionLegacyEmptyACLFailClosed verifies the legacy ” ACL cases
// in both directions, and that a new session id under another ACL still works.
func TestTurnConclusionLegacyEmptyACLFailClosed(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)

	// Session with a legacy row whose ACL was never resolved.
	if _, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("legacy", 1, "", "lh1")); err != nil || !created {
		t.Fatalf("legacy first insert: created=%v err=%v", created, err)
	}
	_, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("legacy", 2, "acl-a", "lh2"))
	if created || !errors.Is(err, ErrSessionACLConflict) || !errors.Is(err, ErrConflict) {
		t.Fatalf("non-empty ACL over legacy session: created=%v err=%v, want ErrSessionACLConflict/ErrConflict", created, err)
	}
	if !strings.Contains(err.Error(), "legacy") {
		t.Fatalf("legacy conflict message not clear: %q", err.Error())
	}
	// A second unowned legacy row for the same session is not a cross-ACL reuse.
	if _, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("legacy", 2, "", "lh2")); err != nil || !created {
		t.Fatalf("legacy same-ACL insert: created=%v err=%v", created, err)
	}

	// Session owned by a real ACL refuses an incoming legacy/empty ACL row.
	if _, _, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("owned", 1, "acl-a", "oh1")); err != nil {
		t.Fatal(err)
	}
	_, created, err = s.InsertTurnConclusionIfAbsent(ctx, turnForACL("owned", 2, "", "oh2"))
	if created || !errors.Is(err, ErrSessionACLConflict) || !errors.Is(err, ErrConflict) {
		t.Fatalf("empty ACL over owned session: created=%v err=%v, want ErrSessionACLConflict/ErrConflict", created, err)
	}

	// A different session_id can be owned by ACL b and accepts its own turns.
	if _, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("b-session", 1, "acl-b", "bh1")); err != nil || !created {
		t.Fatalf("acl-b session insert: created=%v err=%v", created, err)
	}
	if _, created, err := s.InsertTurnConclusionIfAbsent(ctx, turnForACL("b-session", 2, "acl-b", "bh2")); err != nil || !created {
		t.Fatalf("acl-b session append: created=%v err=%v", created, err)
	}
}

func TestDistillationTaskACLRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := domain.Now()
	task := domain.DistillationTask{ID: "task-acl", SessionID: "sess-acl", TurnSeq: 1, APIKeyID: "key-a", ACLPolicyID: "acl-a", Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := s.InsertDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDistillationTask(ctx, task.ID)
	if err != nil || got.ACLPolicyID != "acl-a" {
		t.Fatalf("get task ACL = %q err=%v, want acl-a", got.ACLPolicyID, err)
	}
	found, err := s.FindDistillationTask(ctx, "sess-acl", 1)
	if err != nil || found.ID != task.ID || found.ACLPolicyID != "acl-a" {
		t.Fatalf("find task: %+v err=%v", found, err)
	}
	list, err := s.ListDistillationTasks(ctx, nil, 10)
	if err != nil || len(list) != 1 || list[0].ACLPolicyID != "acl-a" {
		t.Fatalf("list tasks: %+v err=%v", list, err)
	}
}
