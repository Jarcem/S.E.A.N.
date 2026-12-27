package api

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestAgentTurnEndpoint(t *testing.T) {
	f := newACLIsolationFixture(t)
	url := f.ts.URL + "/api/agent/turn"
	ctx := context.Background()

	countRows := func(table string) int {
		t.Helper()
		var n int
		if err := f.st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	// Authentication and search permission are required.
	resp, body := postJSON(t, http.DefaultClient, url, "", map[string]any{"session_id": "s1", "turn_id": "t1"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/agent/turn = %d: %s, want 401", resp.StatusCode, body)
	}
	noSearch, _ := createScopedAPIKey(t, f, "turn-no-search", auth.RoleRDAgent, f.aclA, []string{"get_code_context"})
	resp, body = postJSON(t, http.DefaultClient, url, noSearch, map[string]any{"session_id": "s1", "turn_id": "t1"})
	requireForbiddenE4031(t, "get_code_context-only POST /api/agent/turn", resp, body)

	searchKey, _ := createScopedAPIKey(t, f, "turn-search", auth.RoleRDAgent, f.aclA, []string{"search_knowledge"})

	// Required fields are validated.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"missing session_id", map[string]any{"turn_id": "t1"}},
		{"blank session_id", map[string]any{"session_id": "   ", "turn_id": "t1"}},
		{"missing turn_id", map[string]any{"session_id": "s1"}},
		{"blank turn_id", map[string]any{"session_id": "s1", "turn_id": "  "}},
	} {
		resp, body = postJSON(t, http.DefaultClient, url, searchKey, tc.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
			t.Fatalf("%s POST /api/agent/turn = %d: %s, want 400 E4001", tc.name, resp.StatusCode, body)
		}
	}

	// Authorized hook reports a turn; whitespace is trimmed and metadata stored.
	auditBefore, searchBefore, hintBefore := countRows("audit_log"), countRows("search_event"), countRows("wiki_hint_event")
	reqBody := map[string]any{
		"session_id": " s1 ", "turn_id": " t1 ", "platform": " dsh ",
		"project_id": " p1 ", "knowledge_domain": " d1 ",
	}
	resp, body = postJSON(t, http.DefaultClient, url, searchKey, reqBody)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("authorized POST /api/agent/turn = %d: %s, want 200 ok", resp.StatusCode, body)
	}
	turn, err := f.st.GetAgentTurn(ctx, "s1", "t1")
	if err != nil {
		t.Fatalf("stored agent turn: %v", err)
	}
	if turn.Platform != "dsh" || turn.ProjectID != "p1" || turn.KnowledgeDomain != "d1" {
		t.Fatalf("stored agent turn = %+v, want trimmed metadata", turn)
	}

	// Idempotent replay: same (session_id, turn_id) keeps one row.
	resp, body = postJSON(t, http.DefaultClient, url, searchKey, reqBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replay POST /api/agent/turn = %d: %s, want 200", resp.StatusCode, body)
	}
	if n := countRows("agent_turn"); n != 1 {
		t.Fatalf("agent_turn rows = %d, want 1 after replay", n)
	}
	// The endpoint writes only agent_turn: no search, hint or audit side effects.
	if n := countRows("search_event"); n != searchBefore {
		t.Fatalf("search_event rows = %d, want unchanged %d", n, searchBefore)
	}
	if n := countRows("wiki_hint_event"); n != hintBefore {
		t.Fatalf("wiki_hint_event rows = %d, want unchanged %d", n, hintBefore)
	}
	if n := countRows("audit_log"); n != auditBefore {
		t.Fatalf("audit_log rows = %d, want unchanged %d", n, auditBefore)
	}
}

func monitorUsage(t *testing.T, tsURL, adminKey string) (usage map[string]any, wikiHint map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", tsURL+"/api/admin/monitor", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("monitor = %d: %s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	u, ok := out["usage"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing usage map: %s", body)
	}
	wh, ok := u["wiki_hint"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing usage.wiki_hint map: %s", body)
	}
	return u, wh
}

func requireNumber(t *testing.T, name string, got any, want float64) {
	t.Helper()
	n, ok := got.(float64)
	if !ok {
		t.Fatalf("%s = %v (%T), want %v", name, got, got, want)
	}
	if math.Abs(n-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", name, n, want)
	}
}

func TestMonitorUsageNullDenominators(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	u, wh := monitorUsage(t, ts.URL, adminKey)
	// Every rate with an empty denominator must be JSON null, never 0.
	for _, k := range []string{"search_task_coverage", "search_calls_per_turn", "feedback_coverage_rate", "session_id_coverage"} {
		v, ok := u[k]
		if !ok {
			t.Fatalf("usage missing %q", k)
		}
		if v != nil {
			t.Fatalf("usage.%s = %v, want null for empty denominator", k, v)
		}
	}
	for _, k := range []string{"wiki_hint_turn_coverage", "hint_to_search_rate", "hint_to_adoption_rate", "knowledge_utilization_rate"} {
		v, ok := wh[k]
		if !ok {
			t.Fatalf("usage.wiki_hint missing %q", k)
		}
		if v != nil {
			t.Fatalf("usage.wiki_hint.%s = %v, want null for empty denominator", k, v)
		}
	}
	for _, k := range []string{"turn_conclusions", "searches", "searches_with_session", "searches_without_session", "searches_with_results", "feedback_searches", "sessions_total", "sessions_with_search"} {
		requireNumber(t, "usage."+k, u[k], 0)
	}
	for _, k := range []string{"agent_turns", "hint_events", "hinted_turns", "hint_exposure_count", "hinted_turns_with_search", "hint_adopted_exposures", "adopted_knowledge", "active_knowledge"} {
		requireNumber(t, "usage.wiki_hint."+k, wh[k], 0)
	}
	if prefixes, ok := u["excluded_session_prefixes"].([]any); !ok || len(prefixes) != 3 {
		t.Fatalf("excluded_session_prefixes = %v, want 3 prefixes", u["excluded_session_prefixes"])
	}
	if den, ok := u["denominators"].(map[string]any); !ok || len(den) != 4 {
		t.Fatalf("usage.denominators = %v, want explicit denominators", u["denominators"])
	}
}

// TestSearchTaskCoverageIgnoresHints verifies the core Wiki-Hint boundary: a
// hint event and an agent_turn must never be counted as a search.
func TestSearchTaskCoverageIgnoresHints(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	recent := now.Add(-time.Hour).Format(time.RFC3339Nano)
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{
		ID: "turn_hint_only", SessionID: "s_hint_only", TurnSeq: 1, ContentHash: "h", Status: "distilled", CreatedAt: recent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{
		ID: "hint_only", SessionID: "s_hint_only", TurnID: "t1", Platform: "dsh",
		Hints: `[{"knowledge_id":"k1"}]`, HintCount: 1, CreatedAt: recent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "s_hint_only", TurnID: "t1", Platform: "dsh", CreatedAt: recent}); err != nil {
		t.Fatal(err)
	}
	u, wh := monitorUsage(t, ts.URL, adminKey)
	requireNumber(t, "usage.searches", u["searches"], 0)
	requireNumber(t, "usage.sessions_total", u["sessions_total"], 1)
	requireNumber(t, "usage.sessions_with_search", u["sessions_with_search"], 0)
	requireNumber(t, "usage.search_task_coverage", u["search_task_coverage"], 0)
	requireNumber(t, "usage.wiki_hint.hinted_turns", wh["hinted_turns"], 1)
	requireNumber(t, "usage.wiki_hint.agent_turns", wh["agent_turns"], 1)
	requireNumber(t, "usage.wiki_hint.wiki_hint_turn_coverage", wh["wiki_hint_turn_coverage"], 1)
}

func TestMonitorUsageWikiHintPayload(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()
	base := time.Now().UTC()
	at := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339Nano) }

	seedKnowledge := func(id, status string) {
		t.Helper()
		k := domain.Knowledge{
			ID: id, NodeID: id, Title: id, Summary: "summary " + id,
			ProjectID: "p1", KnowledgeDomain: "d1", ACLPolicyID: "acl_default",
			Status: status, Confidence: 0.9, SourceType: "manual", Version: 1,
			CreatedAt: at(-72 * time.Hour), UpdatedAt: at(-72 * time.Hour),
		}
		if err := st.SaveKnowledgeBundle(ctx, k, nil, nil, "test"); err != nil {
			t.Fatalf("seed knowledge %s: %v", id, err)
		}
	}
	for _, id := range []string{"k1", "k2", "k3", "k4", "k9"} {
		seedKnowledge(id, "active")
	}
	seedKnowledge("k5", "provisional")
	seedKnowledge("k6", "observed")

	addTurn := func(id, session string, seq int, d time.Duration) {
		t.Helper()
		if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{
			ID: id, SessionID: session, TurnSeq: seq, ContentHash: id, Status: "distilled", CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	addTurn("turn_a1", "sA", 1, -2*time.Hour)
	addTurn("turn_a2", "sA", 2, -time.Hour)
	addTurn("turn_b1", "sB", 1, -time.Hour)
	addTurn("turn_smoke", "SMOKE-9", 1, -time.Hour)

	upsertTurn := func(session, turn string, d time.Duration) {
		t.Helper()
		if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: session, TurnID: turn, Platform: "dsh", CreatedAt: at(d)}); err != nil {
			t.Fatal(err)
		}
	}
	upsertTurn("sA", "t1", -2*time.Hour)
	upsertTurn("sA", "t2", -time.Hour)
	upsertTurn("sB", "t3", -time.Hour)
	upsertTurn("SMOKE-9", "tx", -time.Hour)

	addHint := func(id, session, turn string, d time.Duration, ids ...string) {
		t.Helper()
		items := make([]domain.WikiHintItem, 0, len(ids))
		for _, kid := range ids {
			items = append(items, domain.WikiHintItem{KnowledgeID: kid})
		}
		raw, _ := json.Marshal(items)
		if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{
			ID: id, SessionID: session, TurnID: turn, Platform: "dsh",
			Hints: string(raw), HintCount: len(ids), CreatedAt: at(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	addHint("hint_a", "sA", "t1", -2*time.Hour, "k1", "k2")
	addHint("hint_b", "sA", "t2", -time.Hour, "k3")
	addHint("hint_c", "sB", "t3", -time.Hour, "k4")
	addHint("hint_smoke", "SMOKE-9", "tx", -time.Hour, "k9")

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
	addSearch("srch_1", "sA", -2*time.Hour+10*time.Minute, 1)
	addAdopted("srch_1", "k1", -2*time.Hour+10*time.Minute)
	addSearch("srch_2", "sA", -29*time.Minute, 1) // 31m after hint_b: not hint→search
	addAdopted("srch_2", "k3", -29*time.Minute)
	addSearch("srch_3", "sB", -45*time.Minute, 1) // 15m after hint_c: hint→search
	addAdopted("srch_3", "k4", -45*time.Minute)
	addSearch("srch_sC", "sC", -10*time.Minute, 0)
	addAdopted("srch_sC", "k1", -10*time.Minute)
	addSearch("srch_nosess", "", -10*time.Minute, 1)
	addSearch("srch_smoke", "SMOKE-9", -2*time.Hour+10*time.Minute, 1)
	addAdopted("srch_smoke", "k9", -2*time.Hour+10*time.Minute)

	u, wh := monitorUsage(t, ts.URL, adminKey)

	requireNumber(t, "usage.turn_conclusions", u["turn_conclusions"], 3)
	requireNumber(t, "usage.searches", u["searches"], 5)
	requireNumber(t, "usage.searches_with_session", u["searches_with_session"], 4)
	requireNumber(t, "usage.searches_without_session", u["searches_without_session"], 1)
	requireNumber(t, "usage.searches_with_results", u["searches_with_results"], 4)
	requireNumber(t, "usage.feedback_searches", u["feedback_searches"], 4)
	requireNumber(t, "usage.sessions_total", u["sessions_total"], 2)
	requireNumber(t, "usage.sessions_with_search", u["sessions_with_search"], 2)
	requireNumber(t, "usage.session_id_coverage", u["session_id_coverage"], 0.8)
	requireNumber(t, "usage.search_task_coverage", u["search_task_coverage"], 1.0)
	requireNumber(t, "usage.search_calls_per_turn", u["search_calls_per_turn"], 5.0/3.0)
	requireNumber(t, "usage.feedback_coverage_rate", u["feedback_coverage_rate"], 1.0)

	requireNumber(t, "usage.wiki_hint.agent_turns", wh["agent_turns"], 3)
	requireNumber(t, "usage.wiki_hint.hinted_turns", wh["hinted_turns"], 3)
	requireNumber(t, "usage.wiki_hint.hint_events", wh["hint_events"], 3)
	requireNumber(t, "usage.wiki_hint.hint_exposure_count", wh["hint_exposure_count"], 4)
	requireNumber(t, "usage.wiki_hint.hinted_turns_with_search", wh["hinted_turns_with_search"], 2)
	requireNumber(t, "usage.wiki_hint.hint_adopted_exposures", wh["hint_adopted_exposures"], 3)
	requireNumber(t, "usage.wiki_hint.adopted_knowledge", wh["adopted_knowledge"], 3)
	requireNumber(t, "usage.wiki_hint.active_knowledge", wh["active_knowledge"], 5)
	requireNumber(t, "usage.wiki_hint.wiki_hint_turn_coverage", wh["wiki_hint_turn_coverage"], 1.0)
	requireNumber(t, "usage.wiki_hint.hint_to_search_rate", wh["hint_to_search_rate"], 2.0/3.0)
	requireNumber(t, "usage.wiki_hint.hint_to_adoption_rate", wh["hint_to_adoption_rate"], 0.75)
	requireNumber(t, "usage.wiki_hint.knowledge_utilization_rate", wh["knowledge_utilization_rate"], 0.6)
	attr, _ := wh["attribution"].(string)
	if !strings.Contains(strings.ToLower(attr), "approximate") && !strings.Contains(attr, "近似") {
		t.Fatalf("usage.wiki_hint.attribution = %v, want explicit approximation note", wh["attribution"])
	}
}

func TestMonitorUsageWikiHintExactAttributionPayload(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()
	base := time.Now().UTC()
	at := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339Nano) }

	k := domain.Knowledge{
		ID: "k_exact", NodeID: "k_exact", Title: "exact", Summary: "summary exact",
		ProjectID: "p1", KnowledgeDomain: "d1", ACLPolicyID: "acl_default",
		Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1,
		CreatedAt: at(-72 * time.Hour), UpdatedAt: at(-72 * time.Hour),
	}
	if err := st.SaveKnowledgeBundle(ctx, k, nil, nil, "test"); err != nil {
		t.Fatal(err)
	}
	for _, h := range []domain.WikiHintEvent{
		{ID: "hint_exact", SessionID: "sA", TurnID: "t1", Platform: "dsh", Query: "q", Hints: `[{"knowledge_id":"k_exact"}]`, HintCount: 1, CreatedAt: at(-2 * time.Hour)},
		{ID: "hint_fallback", SessionID: "sB", TurnID: "t2", Platform: "dsh", Query: "q", Hints: `[{"knowledge_id":"k_exact"}]`, HintCount: 1, CreatedAt: at(-time.Hour)},
	} {
		if err := st.InsertWikiHintEvent(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []domain.SearchEvent{
		{ID: "srch_exact", SessionID: "sA", APIKeyID: "key", HintID: "hint_exact", ContractVersion: "1", EntrySource: "http", ResultCount: 1, Results: `[{"knowledge_id":"k_exact"}]`, CreatedAt: at(-2*time.Hour + 5*time.Minute)},
		{ID: "srch_fallback", SessionID: "sB", APIKeyID: "key", ContractVersion: "1", EntrySource: "http", ResultCount: 1, Results: `[{"knowledge_id":"k_exact"}]`, CreatedAt: at(-time.Hour + 5*time.Minute)},
	} {
		if err := st.InsertSearchEvent(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"srch_exact", "srch_fallback"} {
		tsAt := domain.Now()
		if err := st.ReplaceSearchFeedback(ctx, id, []domain.SearchFeedback{{
			SearchID: id, KnowledgeID: "k_exact", Verdict: "adopted", TaskOutcome: "success",
			Actor: "a", CreatedAt: tsAt, UpdatedAt: tsAt,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	_, wh := monitorUsage(t, ts.URL, adminKey)
	requireNumber(t, "usage.wiki_hint.hint_id_linked_searches", wh["hint_id_linked_searches"], 1)
	requireNumber(t, "usage.wiki_hint.exact_attributed_turns", wh["exact_attributed_turns"], 1)
	requireNumber(t, "usage.wiki_hint.approx_fallback_turns", wh["approx_fallback_turns"], 1)
	if got, _ := wh["attribution_mode"].(string); got != "mixed" {
		t.Fatalf("attribution_mode = %v, want mixed", wh["attribution_mode"])
	}
	requireNumber(t, "usage.wiki_hint.hinted_turns_with_search", wh["hinted_turns_with_search"], 2)
	requireNumber(t, "usage.wiki_hint.hint_adopted_exposures", wh["hint_adopted_exposures"], 2)
	requireNumber(t, "usage.wiki_hint.hint_to_search_rate", wh["hint_to_search_rate"], 1.0)
	requireNumber(t, "usage.wiki_hint.hint_to_adoption_rate", wh["hint_to_adoption_rate"], 1.0)
	attr, _ := wh["attribution"].(string)
	if !strings.Contains(strings.ToLower(attr), "exact") || !strings.Contains(strings.ToLower(attr), "approximate") {
		t.Fatalf("attribution = %q, want exact-first + approximate fallback note", attr)
	}
}
