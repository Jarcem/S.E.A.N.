package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func openStatsTestStore(t *testing.T) *Store {
	t.Helper()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func hintJSON(t *testing.T, ids ...string) string {
	t.Helper()
	items := make([]domain.WikiHintItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, domain.WikiHintItem{KnowledgeID: id})
	}
	b, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpsertAgentTurnIdempotent(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	now := time.Now().UTC()
	firstAt := now.Add(-time.Hour).Format(time.RFC3339Nano)
	secondAt := now.Format(time.RFC3339Nano)

	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "s1", TurnID: "t1", Platform: "dsh", ProjectID: "p1", KnowledgeDomain: "d1", CreatedAt: firstAt}); err != nil {
		t.Fatal(err)
	}
	first, err := st.GetAgentTurn(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	// Replay with changed metadata: same row, non-empty metadata updated,
	// empty metadata preserved, original created_at kept.
	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "s1", TurnID: "t1", Platform: "codex", CreatedAt: secondAt}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetAgentTurn(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID {
		t.Fatalf("id = %q, want %q (upsert must not replace the row)", got.ID, first.ID)
	}
	if got.Platform != "codex" || got.ProjectID != "p1" || got.KnowledgeDomain != "d1" {
		t.Fatalf("metadata = %+v, want platform=codex project=p1 domain=d1", got)
	}
	if got.CreatedAt != firstAt {
		t.Fatalf("created_at = %q, want %q", got.CreatedAt, firstAt)
	}
	var n int
	if err := st.queryRow(ctx, "SELECT COUNT(*) FROM agent_turn WHERE session_id = ? AND turn_id = ?", "s1", "t1").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("agent_turn rows = %d, want 1", n)
	}
	if _, err := st.GetAgentTurn(ctx, "s1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAgentTurn missing err = %v, want ErrNotFound", err)
	}
}

func TestWikiHintStatsNoData(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	since := time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339)
	wh, err := st.WikiHintStats(ctx, since, DefaultHintSearchLookahead)
	if err != nil {
		t.Fatal(err)
	}
	if wh.AgentTurns != 0 || wh.HintEvents != 0 || wh.HintedTurns != 0 || wh.HintExposureCount != 0 ||
		wh.HintedTurnsWithSearch != 0 || wh.HintAdoptedExposures != 0 || wh.AdoptedKnowledge != 0 || wh.ActiveKnowledge != 0 {
		t.Fatalf("no-data stats = %+v, want all zeros", wh)
	}
	if wh.SearchLookaheadMinutes != 30 {
		t.Fatalf("lookahead = %d, want 30", wh.SearchLookaheadMinutes)
	}
}

func TestWikiHintStats(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	base := time.Now().UTC()
	at := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339Nano) }
	since := base.AddDate(0, 0, -30).Format(time.RFC3339)

	seedKnowledge := func(id, status string) {
		t.Helper()
		k := domain.Knowledge{
			ID: id, NodeID: id, Title: id, Summary: "summary " + id,
			ProjectID: "p1", KnowledgeDomain: "d1", ACLPolicyID: "acl",
			Status: status, Confidence: 0.9, SourceType: "manual", Version: 1,
			CreatedAt: at(-72 * time.Hour), UpdatedAt: at(-72 * time.Hour),
		}
		if err := st.SaveKnowledgeBundle(ctx, k, nil, nil, "test"); err != nil {
			t.Fatalf("seed knowledge %s: %v", id, err)
		}
	}
	// Active = k1, k2, k3, k4, k6 => 5. k5 and k7 are not active.
	for _, id := range []string{"k1", "k2", "k3", "k4", "k6"} {
		seedKnowledge(id, "active")
	}
	seedKnowledge("k5", "provisional")
	seedKnowledge("k7", "observed")

	upsertTurn := func(session, turn string, d time.Duration) {
		t.Helper()
		if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: session, TurnID: turn, Platform: "dsh", CreatedAt: at(d)}); err != nil {
			t.Fatal(err)
		}
	}
	// Three in-window agent turns; one smoke and one old turn must be ignored.
	upsertTurn("sA", "t1", -2*time.Hour)
	upsertTurn("sA", "t2", -time.Hour)
	upsertTurn("sB", "t3", -time.Hour)
	upsertTurn("smoke-1", "tx", -time.Hour)
	upsertTurn("old", "told", -40*24*time.Hour)

	addHint := func(id, session, turn string, d time.Duration, ids ...string) {
		t.Helper()
		if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{
			ID: id, SessionID: session, TurnID: turn, Platform: "dsh",
			Query: "q", Hints: hintJSON(t, ids...), HintCount: len(ids), CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Three in-window hinted turns / 4 exposures; excluded and old ignored.
	addHint("hint_a", "sA", "t1", -2*time.Hour, "k1", "k2")
	addHint("hint_b", "sA", "t2", -time.Hour, "k3")
	addHint("hint_c", "sB", "t3", -time.Hour, "k4")
	addHint("hint_smoke", "smoke-1", "tx", -time.Hour, "k9")
	addHint("hint_old", "old", "told", -40*24*time.Hour, "k5")

	addSearch := func(id, session string, d time.Duration, resultCount int) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
			ID: id, SessionID: session, APIKeyID: "key", ResultCount: resultCount, Results: "[]", CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	addAdopted := func(searchID, knowledgeID string, d time.Duration) {
		t.Helper()
		ts := at(d)
		if err := st.ReplaceSearchFeedback(ctx, searchID, []domain.SearchFeedback{{
			SearchID: searchID, KnowledgeID: knowledgeID, Verdict: "adopted", TaskOutcome: "success",
			Actor: "a", CreatedAt: ts, UpdatedAt: ts,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	// sA search before hint_a adopts k2: adoption precedes the hint, so it is
	// not a hint→adoption hit, but k2 still counts as adopted knowledge.
	addSearch("srch_pre", "sA", -2*time.Hour-10*time.Minute, 1)
	addAdopted("srch_pre", "k2", -2*time.Hour-10*time.Minute)
	// sA search 10 min after hint_a: hits hint→search and adopts k1 (hit).
	addSearch("srch_a1", "sA", -2*time.Hour+10*time.Minute, 1)
	addAdopted("srch_a1", "k1", -2*time.Hour+10*time.Minute)
	// sA search 31 min after hint_b: outside the 30 min lookahead, so t2 does
	// not count as hint→search, but the k3 adoption still follows hint_b.
	addSearch("srch_a2", "sA", -time.Hour+31*time.Minute, 1)
	addAdopted("srch_a2", "k3", -time.Hour+31*time.Minute)
	// sB search 15 min after hint_c: hit for both search and adoption.
	addSearch("srch_b1", "sB", -time.Hour+15*time.Minute, 1)
	addAdopted("srch_b1", "k4", -time.Hour+15*time.Minute)
	// Excluded session adopts k6: must not count toward utilization or hints.
	addSearch("srch_smoke", "smoke-1", -time.Hour+10*time.Minute, 1)
	addAdopted("srch_smoke", "k6", -time.Hour+10*time.Minute)
	// Old, out-of-window adoption of k5: must not count toward utilization.
	addSearch("srch_old", "old", -40*24*time.Hour+10*time.Minute, 1)
	addAdopted("srch_old", "k5", -40*24*time.Hour+10*time.Minute)

	wh, err := st.WikiHintStats(ctx, since, DefaultHintSearchLookahead)
	if err != nil {
		t.Fatal(err)
	}
	if wh.AgentTurns != 3 {
		t.Errorf("agent turns = %d, want 3", wh.AgentTurns)
	}
	if wh.HintEvents != 3 {
		t.Errorf("hint events = %d, want 3", wh.HintEvents)
	}
	if wh.HintedTurns != 3 {
		t.Errorf("hinted turns = %d, want 3", wh.HintedTurns)
	}
	if wh.HintExposureCount != 4 {
		t.Errorf("hint exposure count = %d, want 4", wh.HintExposureCount)
	}
	if wh.HintedTurnsWithSearch != 2 {
		t.Errorf("hinted turns with search = %d, want 2 (t1 and t3; t2 search is 31m after)", wh.HintedTurnsWithSearch)
	}
	if wh.HintAdoptedExposures != 3 {
		t.Errorf("hint adopted exposures = %d, want 3 (k1, k3, k4; k2 adoption precedes hint_a)", wh.HintAdoptedExposures)
	}
	if wh.AdoptedKnowledge != 4 {
		t.Errorf("adopted knowledge = %d, want 4 (k1,k2,k3,k4; excluded k6 and old k5 removed)", wh.AdoptedKnowledge)
	}
	if wh.ActiveKnowledge != 5 {
		t.Errorf("active knowledge = %d, want 5", wh.ActiveKnowledge)
	}
	if wh.SearchLookaheadMinutes != 30 {
		t.Errorf("lookahead = %d, want 30", wh.SearchLookaheadMinutes)
	}
	// Searches in this fixture carry no hint_id: all hinted turns use the
	// approximate same-session fallback.
	if wh.HintIDLinkedSearches != 0 || wh.ExactAttributedTurns != 0 || wh.ApproxFallbackTurns != 3 || wh.AttributionMode != "approximate" {
		t.Errorf("fallback attribution = linked=%d exact=%d approx=%d mode=%q", wh.HintIDLinkedSearches, wh.ExactAttributedTurns, wh.ApproxFallbackTurns, wh.AttributionMode)
	}
}

func TestSearchEventTraceFieldsRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	want := domain.SearchEvent{
		ID: "srch_trace", SessionID: "sess-trace", APIKeyID: "key", ProjectID: "p", KnowledgeDomain: "d",
		HintID: "hint_trace", ContractVersion: "1", EntrySource: "http",
		ActivationEnabled: true, ResultCount: 1, ActivationOnlyCount: 1,
		Results: `[{"knowledge_id":"k1","activation_only":true}]`, CreatedAt: domain.Now(),
	}
	if err := st.InsertSearchEvent(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSearchEvent(ctx, want.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HintID != "hint_trace" || got.ContractVersion != "1" || got.EntrySource != "http" {
		t.Fatalf("trace fields = hint_id=%q contract_version=%q entry_source=%q", got.HintID, got.ContractVersion, got.EntrySource)
	}
	// Existing rows written before the trace columns keep their previous shape
	// when the new fields are not set (defaults are empty strings).
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_no_trace", SessionID: "s", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	plain, err := st.GetSearchEvent(ctx, "srch_no_trace")
	if err != nil {
		t.Fatal(err)
	}
	if plain.HintID != "" || plain.ContractVersion != "" || plain.EntrySource != "" {
		t.Fatalf("default trace fields should be empty: %+v", plain)
	}
}

func TestWikiHintStatsExactAttribution(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	base := time.Now().UTC()
	at := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339Nano) }
	since := base.AddDate(0, 0, -30).Format(time.RFC3339)

	for _, id := range []string{"k1", "k2", "k3", "k4"} {
		k := domain.Knowledge{
			ID: id, NodeID: id, Title: id, Summary: "summary " + id,
			ProjectID: "p1", KnowledgeDomain: "d1", ACLPolicyID: "acl",
			Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1,
			CreatedAt: at(-72 * time.Hour), UpdatedAt: at(-72 * time.Hour),
		}
		if err := st.SaveKnowledgeBundle(ctx, k, nil, nil, "test"); err != nil {
			t.Fatalf("seed knowledge %s: %v", id, err)
		}
	}
	addHint := func(id, session, turn string, d time.Duration, ids ...string) {
		t.Helper()
		if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{
			ID: id, SessionID: session, TurnID: turn, Platform: "dsh",
			Query: "q", Hints: hintJSON(t, ids...), HintCount: len(ids), CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	addHint("hint_exact", "sA", "t1", -2*time.Hour, "k1", "k2")
	addHint("hint_fallback", "sA", "t2", -time.Hour, "k3")
	addHint("hint_none", "sB", "t3", -time.Hour, "k4")

	addSearch := func(id, session, hintID string, d time.Duration) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
			ID: id, SessionID: session, APIKeyID: "key", HintID: hintID,
			ResultCount: 1, Results: "[]", CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	addAdopted := func(searchID, knowledgeID string, d time.Duration) {
		t.Helper()
		ts := at(d)
		if err := st.ReplaceSearchFeedback(ctx, searchID, []domain.SearchFeedback{{
			SearchID: searchID, KnowledgeID: knowledgeID, Verdict: "adopted", TaskOutcome: "success",
			Actor: "a", CreatedAt: ts, UpdatedAt: ts,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	// Exact link 45 minutes after hint_exact: outside the 30-minute fallback
	// window, so it only counts because hint_id links it exactly.
	addSearch("srch_exact", "sA", "hint_exact", -2*time.Hour+45*time.Minute)
	addAdopted("srch_exact", "k1", -2*time.Hour+45*time.Minute)
	// Unlinked same-session search 10 minutes after hint_exact adopts k2. The
	// exact-linked hint must NOT use fallback, so k2 is not a hint→adoption hit.
	addSearch("srch_unlinked", "sA", "", -2*time.Hour+10*time.Minute)
	addAdopted("srch_unlinked", "k2", -2*time.Hour+10*time.Minute)
	// Wrong-session search claiming hint_fallback is ignored for exact links.
	addSearch("srch_wrong_session", "sC", "hint_fallback", -time.Hour+5*time.Minute)
	addAdopted("srch_wrong_session", "k3", -time.Hour+5*time.Minute)
	// No exact link for hint_fallback: same-session search 10 minutes later is
	// attributed by the 30-minute fallback (search + adoption).
	addSearch("srch_fallback", "sA", "", -time.Hour+10*time.Minute)
	addAdopted("srch_fallback", "k3", -time.Hour+10*time.Minute)

	wh, err := st.WikiHintStats(ctx, since, DefaultHintSearchLookahead)
	if err != nil {
		t.Fatal(err)
	}
	if wh.HintEvents != 3 || wh.HintedTurns != 3 || wh.HintExposureCount != 4 {
		t.Fatalf("exposure counts = %+v", wh)
	}
	if wh.HintIDLinkedSearches != 1 {
		t.Fatalf("hint_id linked searches = %d, want 1", wh.HintIDLinkedSearches)
	}
	if wh.ExactAttributedTurns != 1 || wh.ApproxFallbackTurns != 2 {
		t.Fatalf("attribution turns exact=%d approx=%d, want 1/2", wh.ExactAttributedTurns, wh.ApproxFallbackTurns)
	}
	if wh.AttributionMode != "mixed" {
		t.Fatalf("attribution mode = %q, want mixed", wh.AttributionMode)
	}
	if wh.HintedTurnsWithSearch != 2 {
		t.Fatalf("hinted turns with search = %d, want 2 (t1 exact, t2 fallback)", wh.HintedTurnsWithSearch)
	}
	// k1 exact adoption + k3 fallback adoption; k2 is not attributed through the
	// unlinked same-session search because hint_exact has an exact chain.
	if wh.HintAdoptedExposures != 2 {
		t.Fatalf("hint adopted exposures = %d, want 2 (k1 exact, k3 fallback)", wh.HintAdoptedExposures)
	}
	if wh.AdoptedKnowledge != 3 {
		t.Fatalf("adopted knowledge = %d, want 3 (k1,k2,k3)", wh.AdoptedKnowledge)
	}
	if wh.ActiveKnowledge != 4 {
		t.Fatalf("active knowledge = %d, want 4", wh.ActiveKnowledge)
	}
}

func TestWikiHintStatsExactMode(t *testing.T) {
	ctx := context.Background()
	st := openStatsTestStore(t)
	base := time.Now().UTC()
	at := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339Nano) }
	since := base.AddDate(0, 0, -30).Format(time.RFC3339)
	k := domain.Knowledge{ID: "k1", NodeID: "k1", Title: "k1", Summary: "summary", ProjectID: "p1", KnowledgeDomain: "d1", ACLPolicyID: "acl", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: at(-time.Hour), UpdatedAt: at(-time.Hour)}
	if err := st.SaveKnowledgeBundle(ctx, k, nil, nil, "test"); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_only", SessionID: "s1", TurnID: "t1", Hints: hintJSON(t, "k1"), HintCount: 1, CreatedAt: at(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_linked", SessionID: "s1", HintID: "hint_only", ResultCount: 1, Results: "[]", CreatedAt: at(-90 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	wh, err := st.WikiHintStats(ctx, since, DefaultHintSearchLookahead)
	if err != nil {
		t.Fatal(err)
	}
	if wh.ExactAttributedTurns != 1 || wh.ApproxFallbackTurns != 0 || wh.AttributionMode != "exact" {
		t.Fatalf("exact attribution = exact %d approx %d mode %q, want 1/0/exact", wh.ExactAttributedTurns, wh.ApproxFallbackTurns, wh.AttributionMode)
	}
	if wh.HintedTurnsWithSearch != 1 || wh.HintIDLinkedSearches != 1 {
		t.Fatalf("exact search counts = turns %d linked %d, want 1/1", wh.HintedTurnsWithSearch, wh.HintIDLinkedSearches)
	}
}
