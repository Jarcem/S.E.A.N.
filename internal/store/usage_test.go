package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestUsageStats(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := domain.Now()
	insertSearch := func(id, session string) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, SessionID: session, APIKeyID: "key", ResultCount: 1, Results: "[]", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	insertTurn := func(id, session string) {
		t.Helper()
		if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: id, SessionID: session, TurnSeq: 1, ContentHash: id, Status: "distilled", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}

	// Two sessions search and have turns; one session only has a turn.
	insertSearch("srch_s1", "s1")
	insertSearch("srch_s2", "s2")
	insertTurn("t1", "s1")
	insertTurn("t2", "s2")
	insertTurn("t3", "s3")
	// One search has feedback.
	if err := st.ReplaceSearchFeedback(ctx, "srch_s1", []domain.SearchFeedback{{SearchID: "srch_s1", KnowledgeID: "k1", Verdict: "adopted", TaskOutcome: "success", Actor: "a", CreatedAt: now, UpdatedAt: now}}); err != nil {
		t.Fatal(err)
	}

	since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	u, err := st.UsageStats(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if u.TurnConclusions != 3 {
		t.Fatalf("turn conclusions = %d, want 3", u.TurnConclusions)
	}
	if u.Searches != 2 {
		t.Fatalf("searches = %d, want 2", u.Searches)
	}
	if u.SessionsWithTurn != 3 {
		t.Fatalf("sessions with turn = %d, want 3", u.SessionsWithTurn)
	}
	if u.SessionsWithSearchAndTurn != 2 {
		t.Fatalf("sessions with search and turn = %d, want 2", u.SessionsWithSearchAndTurn)
	}
	if u.FeedbackSearches != 1 {
		t.Fatalf("feedback searches = %d, want 1", u.FeedbackSearches)
	}
	if u.SearchesWithResults != 2 {
		t.Fatalf("searches with results = %d, want 2", u.SearchesWithResults)
	}
}
