package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/backend"
)

// TestWikiHintReplayDoesNotLeakAcrossACLs covers the session/turn replay cache:
// the cache is keyed by session_id+turn_id rather than by API key, so cached
// hints must be re-filtered against the current caller's ACL scope.
func TestWikiHintReplayDoesNotLeakAcrossACLs(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{
		id: "wh_replay_b", acl: "acl-b", project: "proj", domain: "delivery",
	})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit("wh_replay_b", 0.9, 0.8)}}
	s.Search = fake

	in := WikiHintInput{
		Query: "wiki hint replay query", SessionID: "sess-replay", TurnID: "turn-1",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}

	first, err := s.WikiHint(ctx, in, []string{"acl-b"}, "key_b")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 1 || first.Hints[0].KnowledgeID != "wh_replay_b" {
		t.Fatalf("initial hints = %+v, want wh_replay_b", first.Hints)
	}
	if fake.calls != 1 {
		t.Fatalf("initial backend calls = %d, want 1", fake.calls)
	}

	// A different key bound to another ACL replays the same session/turn. It must
	// receive no cached hints from acl-b and must not hit the backend again.
	foreign, err := s.WikiHint(ctx, in, []string{acl}, "key_a")
	if err != nil {
		t.Fatalf("foreign replay WikiHint: %v", err)
	}
	if len(foreign.Hints) != 0 {
		t.Fatalf("foreign replay leaked hints: %+v", foreign.Hints)
	}
	if foreign.HintText != "" {
		t.Fatalf("foreign replay leaked hint text: %q", foreign.HintText)
	}
	if fake.calls != 1 {
		t.Fatalf("foreign replay called backend: calls = %d, want 1", fake.calls)
	}

	// The owning key can still replay its own cached hint.
	own, err := s.WikiHint(ctx, in, []string{"acl-b"}, "key_b")
	if err != nil {
		t.Fatalf("own replay WikiHint: %v", err)
	}
	if len(own.Hints) != 1 || own.Hints[0].KnowledgeID != "wh_replay_b" {
		t.Fatalf("own replay hints = %+v, want wh_replay_b", own.Hints)
	}
	if fake.calls != 1 {
		t.Fatalf("own replay called backend: calls = %d, want 1", fake.calls)
	}
}
