package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestSessionExclusionRule(t *testing.T) {
	excluded := []string{"smoke-1", "SMOKE-abc", "Smoke-", "selftest", "selftest-2", "SelfTestX", "eval-1", "EVAL-run"}
	for _, s := range excluded {
		if !isExcludedSession(s) {
			t.Errorf("isExcludedSession(%q) = false, want true", s)
		}
	}
	included := []string{"", "s1", "team-smoke-1", "evaluation", "smoke", "eval", "my-selftest"}
	for _, s := range included {
		if isExcludedSession(s) {
			t.Errorf("isExcludedSession(%q) = true, want false", s)
		}
	}
}

func TestUsageStats(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC()
	recent := now.Add(-time.Hour).Format(time.RFC3339Nano)
	old := now.AddDate(0, 0, -40).Format(time.RFC3339Nano)
	insertSearch := func(id, session, at string, resultCount int) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, SessionID: session, APIKeyID: "key", ResultCount: resultCount, Results: "[]", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	insertTurn := func(id, session string, seq int, at string) {
		t.Helper()
		if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: id, SessionID: session, TurnSeq: seq, ContentHash: id, Status: "distilled", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	addFeedback := func(searchID, knowledgeID, at string) {
		t.Helper()
		if err := st.ReplaceSearchFeedback(ctx, searchID, []domain.SearchFeedback{{
			SearchID: searchID, KnowledgeID: knowledgeID, Verdict: "adopted", TaskOutcome: "success",
			Actor: "a", CreatedAt: at, UpdatedAt: at,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	// Included sessions: s1 and s2 have both a search and a turn; s3 only a
	// turn; nosession has a search without a session id.
	insertSearch("srch_s1", "s1", recent, 1)
	insertSearch("srch_s2", "s2", recent, 1)
	insertSearch("srch_nosession", "", recent, 1)
	insertTurn("t1", "s1", 1, recent)
	insertTurn("t2", "s2", 2, recent)
	insertTurn("t3", "s3", 3, recent)
	addFeedback("srch_s1", "k1", recent)

	// Excluded synthetic sessions (case-insensitive prefixes). They contribute
	// searches, turns and feedback that must all disappear from the counts.
	insertSearch("srch_smoke", "SMOKE-1", recent, 1)
	insertTurn("t_smoke", "SMOKE-1", 1, recent)
	addFeedback("srch_smoke", "k_smoke", recent)
	insertSearch("srch_selftest", "SelfTest-2", recent, 1)
	insertTurn("t_selftest", "SelfTest-2", 1, recent)
	addFeedback("srch_selftest", "k_selftest", recent)
	insertSearch("srch_eval", "eval-run", recent, 1)
	insertTurn("t_eval", "eval-run", 1, recent)

	// Outside the window: ignored even though the session is not excluded.
	insertSearch("srch_old", "old", old, 1)
	insertTurn("t_old", "old", 1, old)
	addFeedback("srch_old", "k_old", old)

	since := now.AddDate(0, 0, -30).Format(time.RFC3339)
	u, err := st.UsageStats(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if u.TurnConclusions != 3 {
		t.Fatalf("turn conclusions = %d, want 3", u.TurnConclusions)
	}
	if u.Searches != 3 {
		t.Fatalf("searches = %d, want 3 (2 with session + 1 without; excluded/old removed)", u.Searches)
	}
	if u.SearchesWithSession != 2 {
		t.Fatalf("searches with session = %d, want 2", u.SearchesWithSession)
	}
	if u.SearchesWithoutSession != 1 {
		t.Fatalf("searches without session = %d, want 1", u.SearchesWithoutSession)
	}
	if u.SessionsWithTurn != 3 {
		t.Fatalf("sessions with turn = %d, want 3", u.SessionsWithTurn)
	}
	if u.SessionsWithSearchAndTurn != 2 {
		t.Fatalf("sessions with search and turn = %d, want 2", u.SessionsWithSearchAndTurn)
	}
	if u.FeedbackSearches != 1 {
		t.Fatalf("feedback searches = %d, want 1 (excluded/old feedback removed)", u.FeedbackSearches)
	}
	if u.SearchesWithResults != 3 {
		t.Fatalf("searches with results = %d, want 3", u.SearchesWithResults)
	}
}
