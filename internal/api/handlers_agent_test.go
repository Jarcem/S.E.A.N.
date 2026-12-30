package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// agentPostJSON posts JSON with the bearer token (no extra headers).
func agentPostJSON(t *testing.T, url, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	return agentPostWithHeaders(t, url, token, headers, body)
}

// agentPostRaw posts raw bytes with an explicit Content-Type.
func agentPostRaw(t *testing.T, url, token, contentType string, raw []byte) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

// agentPostWithHeaders posts JSON with additional headers (e.g.
// X-SEAN-Session-Id) so HTTP agent transport tests can exercise header
// fallbacks.
func agentPostWithHeaders(t *testing.T, url, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func agentCountTable(t *testing.T, st *store.Store, table string) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func agentStep(t *testing.T, out agentSelftestResponse, name string) agentSelftestStep {
	t.Helper()
	for _, step := range out.Steps {
		if step.Name == name {
			return step
		}
	}
	t.Fatalf("selftest response missing step %q: %+v", name, out.Steps)
	return agentSelftestStep{}
}

// agentMCPSearchResponse calls the search_knowledge MCP tool and decodes the
// full SearchResponse so tests can compare it field-for-field with the HTTP
// entrypoint.
func agentMCPSearchResponse(t *testing.T, ts *httptest.Server, token string, args map[string]any) service.SearchResponse {
	t.Helper()
	hc := &http.Client{Transport: bearerRoundTripper{base: http.DefaultTransport, token: token}}
	client := mcp.NewClient(&mcp.Implementation{Name: "agent-http-parity-test", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_knowledge", Arguments: args})
	if err != nil {
		t.Fatalf("mcp search_knowledge: %v", err)
	}
	if res.IsError {
		t.Fatalf("mcp search_knowledge returned tool error: %+v", res.Content)
	}
	for _, c := range res.Content {
		tc, ok := c.(*mcp.TextContent)
		if !ok {
			continue
		}
		var out service.SearchResponse
		if err := json.Unmarshal([]byte(tc.Text), &out); err == nil && out.SearchID != "" {
			return out
		}
	}
	t.Fatalf("mcp search_knowledge: no search response in %+v", res.Content)
	return service.SearchResponse{}
}

func agentSortSearchItems(items []service.SearchItem) []service.SearchItem {
	out := append([]service.SearchItem(nil), items...)
	sort.Slice(out, func(i, j int) bool { return out[i].KnowledgeID < out[j].KnowledgeID })
	return out
}

func agentDecodeSearch(t *testing.T, body []byte) service.SearchResponse {
	t.Helper()
	var out service.SearchResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode search response: %v (%s)", err, body)
	}
	return out
}

func TestAgentSearchAuthValidationAndPermissions(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_auth_a", f.aclA, "Auth boundary record", "agent auth validation record alphaonlytoken")

	paths := []string{"/api/agent/search", "/api/agent/recall", "/api/agent/selftest"}
	for _, path := range paths {
		for _, token := range []string{"", "sean_invalid_key_value"} {
			resp, body := agentPostJSON(t, f.ts.URL+path, token, nil, map[string]any{"query": "x", "user_message": "x"})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("POST %s token=%q = %d: %s, want 401", path, token, resp.StatusCode, body)
			}
			if !strings.Contains(string(body), "E4011") {
				t.Fatalf("POST %s token=%q error body = %s, want E4011", path, token, body)
			}
		}
	}

	// A key without a knowledge search scope is forbidden on search and recall.
	noSearchKey, _ := createScopedAPIKey(t, f, "agent-no-search", auth.RoleRDAgent, f.aclA, []string{"get_knowledge"})
	for _, path := range []string{"/api/agent/search", "/api/agent/recall"} {
		resp, body := agentPostJSON(t, f.ts.URL+path, noSearchKey, nil, map[string]any{"query": "agent auth", "user_message": "agent auth"})
		requireForbiddenE4031(t, "POST "+path+" without search scope", resp, body)
	}
	// A search_code-only scope is not a knowledge search permission (same as MCP).
	codeKey, _ := createScopedAPIKey(t, f, "agent-code-only", auth.RoleRDAgent, f.aclA, []string{"search_code"})
	resp, body := agentPostJSON(t, f.ts.URL+"/api/agent/search", codeKey, nil, map[string]any{"query": "agent auth"})
	requireForbiddenE4031(t, "POST /api/agent/search with search_code scope", resp, body)

	// A search_knowledge-only scope works for both HTTP search and recall,
	// mirroring the MCP search_knowledge authorization.
	searchOnlyKey, _ := createScopedAPIKey(t, f, "agent-search-only", auth.RoleRDAgent, f.aclA, []string{"search_knowledge"})
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", searchOnlyKey, map[string]string{agentSessionHeader: "sess-search-only"}, map[string]any{"query": "agent auth validation"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search_knowledge-only POST /api/agent/search = %d: %s, want 200", resp.StatusCode, body)
	}
	out := agentDecodeSearch(t, body)
	if out.SearchID == "" || !agentHasKnowledge(out.Results, "kn_auth_a") {
		t.Fatalf("search_knowledge-only response = %s, want kn_auth_a and search_id", body)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/recall", searchOnlyKey, map[string]string{agentSessionHeader: "sess-search-only"}, map[string]any{"user_message": "agent auth validation"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search_knowledge-only POST /api/agent/recall = %d: %s, want 200", resp.StatusCode, body)
	}
	// The search_knowledge-only key lacks feedback permission.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", searchOnlyKey, nil, map[string]any{"search_id": out.SearchID, "task_outcome": "success", "items": []map[string]any{{"knowledge_id": "kn_auth_a", "verdict": "adopted"}}})
	requireForbiddenE4031(t, "POST /api/search/feedback with search_knowledge-only scope", resp, body)

	// Request validation returns 400 E4001, not 403/500.
	searchInvalid := []struct {
		name        string
		contentType string
		raw         string
	}{
		{"missing query", "application/json", `{}`},
		{"blank query", "application/json", `{"query":"   "}`},
		{"malformed JSON", "application/json", `{"query":`},
		{"wrong content type", "text/plain", `{"query":"x"}`},
	}
	for _, tc := range searchInvalid {
		resp, body := agentPostRaw(t, f.ts.URL+"/api/agent/search", f.keyA, tc.contentType, []byte(tc.raw))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
			t.Fatalf("search validation %s = %d: %s, want 400 E4001", tc.name, resp.StatusCode, body)
		}
	}
	recallInvalid := []struct {
		name string
		raw  string
	}{
		{"missing user_message", `{}`},
		{"blank user_message", `{"user_message":" \t "}`},
		{"malformed JSON", `{"user_message":`},
	}
	for _, tc := range recallInvalid {
		resp, body := agentPostRaw(t, f.ts.URL+"/api/agent/recall", f.keyA, "application/json", []byte(tc.raw))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
			t.Fatalf("recall validation %s = %d: %s, want 400 E4001", tc.name, resp.StatusCode, body)
		}
	}
	// The search scope key still gets a useful selftest report (200, ok=false)
	// instead of a 403, so the caller can see which capability is missing.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", noSearchKey, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selftest without search scope = %d: %s, want 200 capability report", resp.StatusCode, body)
	}
	var report agentSelftestResponse
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode selftest: %v (%s)", err, body)
	}
	if report.OK {
		t.Fatalf("selftest for no-search key ok = true: %s", body)
	}
	if agentStep(t, report, "auth").OK != true || agentStep(t, report, "search_permission").OK != false {
		t.Fatalf("selftest no-search steps = %+v", report.Steps)
	}
}

func TestAgentSearchHTTPMatchesMCP(t *testing.T) {
	f := newACLIsolationFixture(t)
	sharedQuery := "parity agent search record"
	f.seedKnowledge(t, "kn_parity_a", f.aclA, "Alpha parity record", sharedQuery+" alphaonlytoken")
	f.seedKnowledge(t, "kn_parity_b", f.aclB, "Beta parity record", sharedQuery+" betaonlytoken")

	args := map[string]any{
		"query":              sharedQuery,
		"project_id":         "proj-isolation",
		"knowledge_domain":   "general",
		"top_k":              5,
		"include_evidence":   true,
		"activation_enabled": false,
		"session_id":         "parity-session",
	}
	resp, body := agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, args)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agent/search = %d: %s, want 200", resp.StatusCode, body)
	}
	httpOut := agentDecodeSearch(t, body)
	if httpOut.SearchID == "" {
		t.Fatalf("HTTP search response missing search_id: %s", body)
	}
	mcpOut := agentMCPSearchResponse(t, f.ts, f.keyA, args)
	if mcpOut.SearchID == "" {
		t.Fatalf("MCP search response missing search_id")
	}

	// The HTTP response must expose the same SearchResponse fields and the
	// same result payload as MCP (only search_id legitimately differs).
	rawKeys := map[string]json.RawMessage{}
	if err := json.Unmarshal(body, &rawKeys); err != nil {
		t.Fatalf("decode raw search response: %v", err)
	}
	for _, key := range []string{"search_id", "results", "total", "has_more", "activation_trace_id"} {
		if _, ok := rawKeys[key]; !ok {
			t.Fatalf("HTTP search response missing %q: %s", key, body)
		}
	}
	if _, ok := rawKeys["activation_enabled"]; ok {
		t.Fatalf("HTTP search response must not expose activation_enabled: %s", body)
	}
	if httpOut.Total != mcpOut.Total || httpOut.HasMore != mcpOut.HasMore {
		t.Fatalf("HTTP total/has_more = %d/%v, MCP = %d/%v", httpOut.Total, httpOut.HasMore, mcpOut.Total, mcpOut.HasMore)
	}
	httpItems := agentSortSearchItems(httpOut.Results)
	mcpItems := agentSortSearchItems(mcpOut.Results)
	if !reflect.DeepEqual(httpItems, mcpItems) {
		t.Fatalf("HTTP results differ from MCP results:\nHTTP=%+v\nMCP =%+v", httpItems, mcpItems)
	}
	if !agentHasKnowledge(httpOut.Results, "kn_parity_a") || agentHasKnowledge(httpOut.Results, "kn_parity_b") {
		t.Fatalf("HTTP ACL-filtered results = %+v, want only kn_parity_a", httpOut.Results)
	}
	// Result JSON uses the same per-item field names as MCP.
	if !strings.Contains(string(body), `"knowledge_id"`) || !strings.Contains(string(body), `"acl_policy_id"`) {
		t.Fatalf("HTTP search result missing expected fields: %s", body)
	}

	// Both transports wrote a search_event with the supplied session_id.
	for name, searchID := range map[string]string{"http": httpOut.SearchID, "mcp": mcpOut.SearchID} {
		ev, err := f.st.GetSearchEvent(context.Background(), searchID)
		if err != nil {
			t.Fatalf("%s search_event %s: %v", name, searchID, err)
		}
		if ev.SessionID != "parity-session" {
			t.Fatalf("%s search_event session_id = %q, want parity-session", name, ev.SessionID)
		}
		if ev.APIKeyID != f.keyAItem.ID {
			t.Fatalf("%s search_event api_key_id = %q, want %q", name, ev.APIKeyID, f.keyAItem.ID)
		}
		if ev.ResultCount == 0 {
			t.Fatalf("%s search_event recorded no results: %+v", name, ev)
		}
	}

	// HTTP search audits http_search with actor principal, resource knowledge
	// and top_k only — never the query text.
	var actor, actorType, action, resType, resID, detail, acl string
	err := f.st.DB.QueryRowContext(context.Background(),
		"SELECT actor, actor_type, action, resource_type, resource_id, acl_policy_id, detail FROM audit_log WHERE action = ? AND resource_id = ?",
		"http_search", httpOut.SearchID,
	).Scan(&actor, &actorType, &action, &resType, &resID, &acl, &detail)
	if err != nil {
		t.Fatalf("http_search audit row: %v", err)
	}
	if actor != "agent-a" || actorType != "api_key" || resType != "knowledge" || acl != f.aclA {
		t.Fatalf("http_search audit = actor=%q type=%q res=%q acl=%q", actor, actorType, resType, acl)
	}
	if detail != "top_k=5" {
		t.Fatalf("http_search audit detail = %q, want top_k=5", detail)
	}
	if resID == sharedQuery || strings.Contains(detail, sharedQuery) {
		t.Fatalf("http_search audit leaked query text: resource_id=%q detail=%q", resID, detail)
	}
}

func TestAgentSearchSessionHeaderAndFeedbackFlow(t *testing.T) {
	f := newACLIsolationFixture(t)
	query := "session header feedback record"
	f.seedKnowledge(t, "kn_sess_a", f.aclA, "Session feedback record", query+" alphaonlytoken")

	// X-SEAN-Session-Id is used when the body has no session_id.
	resp, body := agentPostWithHeaders(t, f.ts.URL+"/api/agent/search", f.keyA,
		map[string]string{agentSessionHeader: "sess-from-header"}, map[string]any{"query": query, "top_k": 5})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("header search = %d: %s, want 200", resp.StatusCode, body)
	}
	out := agentDecodeSearch(t, body)
	ev, err := f.st.GetSearchEvent(context.Background(), out.SearchID)
	if err != nil {
		t.Fatalf("search_event for header search: %v", err)
	}
	if ev.SessionID != "sess-from-header" {
		t.Fatalf("header search_event session_id = %q, want sess-from-header", ev.SessionID)
	}
	if !agentHasKnowledge(out.Results, "kn_sess_a") || !strings.Contains(string(body), `"knowledge_id"`) {
		t.Fatalf("header search results = %s, want kn_sess_a", body)
	}

	// A body session_id wins over the header.
	resp, body = agentPostWithHeaders(t, f.ts.URL+"/api/agent/search", f.keyA,
		map[string]string{agentSessionHeader: "sess-ignored-header"}, map[string]any{"query": query, "session_id": "sess-from-body"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("body session search = %d: %s, want 200", resp.StatusCode, body)
	}
	bodyOut := agentDecodeSearch(t, body)
	ev, err = f.st.GetSearchEvent(context.Background(), bodyOut.SearchID)
	if err != nil {
		t.Fatalf("search_event for body session search: %v", err)
	}
	if ev.SessionID != "sess-from-body" {
		t.Fatalf("body session search_event session_id = %q, want sess-from-body", ev.SessionID)
	}

	// The feedback endpoint accepts the search_id returned by HTTP search.
	fbBody := map[string]any{
		"search_id":    out.SearchID,
		"task_outcome": "success",
		"items":        []map[string]any{{"knowledge_id": "kn_sess_a", "verdict": "adopted"}},
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", f.keyA, nil, fbBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/search/feedback = %d: %s, want 200", resp.StatusCode, body)
	}
	var fb service.SearchFeedbackResult
	if err := json.Unmarshal(body, &fb); err != nil {
		t.Fatalf("decode feedback result: %v (%s)", err, body)
	}
	if fb.SearchID != out.SearchID || fb.ReturnedItems != 1 || fb.Adopted != 1 || fb.Unused != 0 {
		t.Fatalf("feedback result = %+v, want adopted=1 unused=0 for %s", fb, out.SearchID)
	}
	var verdict string
	if err := f.st.DB.QueryRowContext(context.Background(), "SELECT verdict FROM search_feedback WHERE search_id = ? AND knowledge_id = ?", out.SearchID, "kn_sess_a").Scan(&verdict); err != nil {
		t.Fatalf("stored feedback row: %v", err)
	}
	if verdict != "adopted" {
		t.Fatalf("stored verdict = %q, want adopted", verdict)
	}
	// Another key cannot submit feedback for this search_id.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", f.keyB, nil, fbBody)
	requireForbiddenE4031(t, "cross-key POST /api/search/feedback", resp, body)
}

func TestAgentRecallShapeSessionAndACL(t *testing.T) {
	f := newACLIsolationFixture(t)
	shared := "recall prefetch record"
	f.seedKnowledge(t, "kn_recall_a1", f.aclA, "Alpha recall one", shared+" alphaonlytoken")
	f.seedKnowledge(t, "kn_recall_a2", f.aclA, "Alpha recall two", shared+" alphaonlytoken second")
	f.seedKnowledge(t, "kn_recall_b", f.aclB, "Beta recall record", shared+" betaonlytoken")

	marker := "do-not-echo-user-message-marker"
	resp, body := agentPostWithHeaders(t, f.ts.URL+"/api/agent/recall", f.keyA,
		map[string]string{agentSessionHeader: "recall-header-session"},
		map[string]any{"user_message": shared + " " + marker, "top_k": 5})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agent/recall = %d: %s, want 200", resp.StatusCode, body)
	}
	out := agentDecodeSearch(t, body)
	if out.SearchID == "" {
		t.Fatalf("recall response missing search_id: %s", body)
	}
	rawKeys := map[string]json.RawMessage{}
	if err := json.Unmarshal(body, &rawKeys); err != nil {
		t.Fatalf("decode recall raw body: %v", err)
	}
	for _, key := range []string{"search_id", "results", "total", "has_more", "activation_trace_id"} {
		if _, ok := rawKeys[key]; !ok {
			t.Fatalf("recall response missing %q: %s", key, body)
		}
	}
	if !agentHasKnowledge(out.Results, "kn_recall_a1") || !agentHasKnowledge(out.Results, "kn_recall_a2") {
		t.Fatalf("recall results = %+v, want both acl A records", out.Results)
	}
	if agentHasKnowledge(out.Results, "kn_recall_b") {
		t.Fatalf("recall leaked acl B record: %+v", out.Results)
	}
	if strings.Contains(string(body), marker) {
		t.Fatalf("recall response echoed user_message: %s", body)
	}
	ev, err := f.st.GetSearchEvent(context.Background(), out.SearchID)
	if err != nil {
		t.Fatalf("recall search_event: %v", err)
	}
	if ev.SessionID != "recall-header-session" || ev.APIKeyID != f.keyAItem.ID {
		t.Fatalf("recall search_event = %+v, want session/header and key A", ev)
	}
	var detail string
	if err := f.st.DB.QueryRowContext(context.Background(), "SELECT detail FROM audit_log WHERE action = ? AND resource_id = ?", "http_recall", out.SearchID).Scan(&detail); err != nil {
		t.Fatalf("http_recall audit row: %v", err)
	}
	if detail != "top_k=5" {
		t.Fatalf("http_recall audit detail = %q, want top_k=5", detail)
	}

	// Body session_id wins over header; ACL B key only sees ACL B.
	resp, body = agentPostWithHeaders(t, f.ts.URL+"/api/agent/recall", f.keyB,
		map[string]string{agentSessionHeader: "recall-ignored-header"},
		map[string]any{"user_message": shared, "session_id": "recall-body-session", "top_k": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recall key B = %d: %s, want 200", resp.StatusCode, body)
	}
	outB := agentDecodeSearch(t, body)
	if len(outB.Results) != 1 || outB.Results[0].KnowledgeID != "kn_recall_b" {
		t.Fatalf("recall key B results = %+v, want only kn_recall_b (top_k=1)", outB.Results)
	}
	evB, err := f.st.GetSearchEvent(context.Background(), outB.SearchID)
	if err != nil {
		t.Fatalf("recall key B search_event: %v", err)
	}
	if evB.SessionID != "recall-body-session" {
		t.Fatalf("recall body session_id = %q, want recall-body-session", evB.SessionID)
	}
}

type unhealthySearchBackend struct{}

func (unhealthySearchBackend) Index(context.Context, []backend.IndexChunk) error { return nil }
func (unhealthySearchBackend) Search(context.Context, backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}
func (unhealthySearchBackend) DeleteKnowledge(context.Context, []string) error { return nil }
func (unhealthySearchBackend) Health(context.Context) error {
	return context.DeadlineExceeded
}

func TestAgentSelftestCapabilitiesAndNoSideEffects(t *testing.T) {
	f := newACLIsolationFixture(t)
	tables := []string{"search_event", "search_feedback", "wiki_hint_event", "audit_log"}
	before := map[string]int{}
	for _, table := range tables {
		before[table] = agentCountTable(t, f.st, table)
	}

	resp, body := agentPostJSON(t, f.ts.URL+"/api/agent/selftest", f.keyA, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agent/selftest = %d: %s, want 200", resp.StatusCode, body)
	}
	var report agentSelftestResponse
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode selftest: %v (%s)", err, body)
	}
	if !report.OK {
		t.Fatalf("selftest ok = false: %s", body)
	}
	if report.ContractVersion != agentUsageContractVersion {
		t.Fatalf("selftest contract_version = %q, want %q", report.ContractVersion, agentUsageContractVersion)
	}
	if _, err := time.Parse(time.RFC3339, report.Timestamp); err != nil {
		t.Fatalf("selftest timestamp %q is not RFC3339: %v", report.Timestamp, err)
	}
	wantSteps := []string{"auth", "search_permission", "feedback_permission", "store", "search_backend", "wiki_hint"}
	if len(report.Steps) != len(wantSteps) {
		t.Fatalf("selftest steps = %+v, want %d steps %v", report.Steps, len(wantSteps), wantSteps)
	}
	for _, name := range wantSteps {
		step := agentStep(t, report, name)
		if !step.OK || strings.TrimSpace(step.Detail) == "" {
			t.Fatalf("selftest step %q = %+v, want ok with detail", name, step)
		}
	}
	// No key material or secrets may appear in the response.
	var keyHash string
	if err := f.st.DB.QueryRowContext(context.Background(), "SELECT key_hash FROM api_key WHERE id = ?", f.keyAItem.ID).Scan(&keyHash); err != nil || keyHash == "" {
		t.Fatalf("load stored key hash: %v", err)
	}
	if strings.Contains(string(body), f.keyA) || strings.Contains(string(body), keyHash) || strings.Contains(string(body), f.keyAItem.ID) {
		t.Fatalf("selftest response leaked API key material: %s", body)
	}
	for _, table := range tables {
		if after := agentCountTable(t, f.st, table); after != before[table] {
			t.Fatalf("selftest mutated %s rows: before=%d after=%d", table, before[table], after)
		}
	}

	// A search_knowledge-only key can search but lacks feedback permission: the
	// selftest reports that precisely and still performs no writes.
	searchOnlyKey, _ := createScopedAPIKey(t, f, "selftest-search-only", auth.RoleRDAgent, f.aclA, []string{"search_knowledge"})
	// Issuing the key itself audits; refresh the baseline before probing so only
	// selftest side effects are measured.
	for _, table := range tables {
		before[table] = agentCountTable(t, f.st, table)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", searchOnlyKey, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selftest search-only = %d: %s, want 200", resp.StatusCode, body)
	}
	var searchOnly agentSelftestResponse
	if err := json.Unmarshal(body, &searchOnly); err != nil {
		t.Fatalf("decode search-only selftest: %v", err)
	}
	if searchOnly.OK {
		t.Fatalf("search-only selftest should not be ok: %s", body)
	}
	if !agentStep(t, searchOnly, "search_permission").OK || agentStep(t, searchOnly, "feedback_permission").OK {
		t.Fatalf("search-only selftest steps = %+v, want search=true feedback=false", searchOnly.Steps)
	}
	for _, table := range tables {
		if after := agentCountTable(t, f.st, table); after != before[table] {
			t.Fatalf("search-only selftest mutated %s rows: before=%d after=%d", table, before[table], after)
		}
	}

	// If Wiki-Hint is disabled in MVP config, selftest surfaces the reduced
	// capability instead of claiming full readiness.
	f.srv.Svc.MVP.WikiHintEnabled = false
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", f.keyA, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selftest wiki-hint disabled = %d: %s, want 200", resp.StatusCode, body)
	}
	var noHint agentSelftestResponse
	if err := json.Unmarshal(body, &noHint); err != nil {
		t.Fatalf("decode no-hint selftest: %v", err)
	}
	if noHint.OK || agentStep(t, noHint, "wiki_hint").OK {
		t.Fatalf("selftest with wiki-hint disabled = %+v, want wiki_hint ok=false", noHint)
	}
	if !strings.Contains(agentStep(t, noHint, "wiki_hint").Detail, "disabled") {
		t.Fatalf("wiki_hint disabled detail = %q", agentStep(t, noHint, "wiki_hint").Detail)
	}

	// An unhealthy external search backend is reported without running a search.
	f.srv.Svc.MVP.WikiHintEnabled = true
	f.srv.Svc.Search = unhealthySearchBackend{}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", f.keyA, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selftest unhealthy backend = %d: %s, want 200", resp.StatusCode, body)
	}
	var unhealthy agentSelftestResponse
	if err := json.Unmarshal(body, &unhealthy); err != nil {
		t.Fatalf("decode unhealthy selftest: %v", err)
	}
	if unhealthy.OK || agentStep(t, unhealthy, "search_backend").OK {
		t.Fatalf("selftest with unhealthy backend = %+v, want search_backend ok=false", unhealthy)
	}
}

func TestAgentWikiHintSessionHeaderAndNoSearchEvent(t *testing.T) {
	f := newACLIsolationFixture(t)
	query := "wiki hint header record"
	f.seedKnowledge(t, "kn_hint_a", f.aclA, "Alpha hint record", query+" alphaonlytoken")

	beforeSearchEvents := agentCountTable(t, f.st, "search_event")
	resp, body := agentPostWithHeaders(t, f.ts.URL+"/api/agent/wiki-hint", f.keyA,
		map[string]string{agentSessionHeader: "hint-header-session"},
		map[string]any{"query": query, "turn_id": "turn-7", "platform": "codex"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agent/wiki-hint with header session = %d: %s, want 200", resp.StatusCode, body)
	}
	var hintOut struct {
		HintID   string `json:"hint_id"`
		Hints    []any  `json:"hints"`
		HintText string `json:"hint_text"`
	}
	if err := json.Unmarshal(body, &hintOut); err != nil {
		t.Fatalf("decode wiki-hint: %v (%s)", err, body)
	}
	if hintOut.HintID == "" || len(hintOut.Hints) == 0 || !strings.Contains(hintOut.HintText, "<sean-wiki-hints") {
		t.Fatalf("wiki-hint response = %s, want hint_id/hints/hint_text", body)
	}
	if strings.Contains(string(body), "evidence") {
		t.Fatalf("wiki-hint response must not expose evidence: %s", body)
	}
	ev, err := f.st.GetWikiHintEventBySessionTurn(context.Background(), "hint-header-session", "turn-7")
	if err != nil {
		t.Fatalf("header wiki-hint event: %v", err)
	}
	if ev.ID != hintOut.HintID || ev.HintCount == 0 || ev.Platform != "codex" {
		t.Fatalf("wiki_hint_event = %+v, want hint id/count/platform", ev)
	}
	if after := agentCountTable(t, f.st, "search_event"); after != beforeSearchEvents {
		t.Fatalf("wiki-hint wrote search_event rows: before=%d after=%d", beforeSearchEvents, after)
	}
}

func TestAgentGuideAndUsageContractDistribution(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/agent/guide", nil)
	rec := httptest.NewRecorder()
	s.handleAgentGuide(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("guide status = %d, want 200", rec.Code)
	}
	var out struct {
		ContractVersion      string            `json:"contract_version"`
		InstructionsMarkdown string            `json:"instructions_markdown"`
		MCPInstructions      string            `json:"mcp_instructions"`
		Tools                map[string]string `json:"tools"`
		Endpoints            map[string]string `json:"endpoints"`
		PlatformSnippets     map[string]string `json:"platform_snippets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode guide: %v", err)
	}
	if out.ContractVersion != agentUsageContractVersion {
		t.Fatalf("contract_version = %q, want %q", out.ContractVersion, agentUsageContractVersion)
	}
	for _, key := range []string{"mcp", "guide", "search_http", "recall", "selftest", "wiki_hint", "feedback_http", "turn"} {
		if strings.TrimSpace(out.Endpoints[key]) == "" {
			t.Fatalf("guide endpoints missing %q: %+v", key, out.Endpoints)
		}
	}
	if strings.Contains(out.Endpoints["search_http"], "planned") {
		t.Fatalf("search_http still marked planned: %q", out.Endpoints["search_http"])
	}
	if !strings.Contains(out.Endpoints["search_http"], "/api/agent/search") ||
		!strings.Contains(out.Endpoints["recall"], "/api/agent/recall") ||
		!strings.Contains(out.Endpoints["selftest"], "/api/agent/selftest") ||
		!strings.Contains(out.Endpoints["wiki_hint"], "/api/agent/wiki-hint") ||
		!strings.Contains(out.Endpoints["turn"], "/api/agent/turn") {
		t.Fatalf("guide endpoint descriptions = %+v", out.Endpoints)
	}
	for _, key := range []string{"AGENTS.md", "CLAUDE.md", "DSH", "wiki_hint_hook", "http_client", "system"} {
		if strings.TrimSpace(out.PlatformSnippets[key]) == "" {
			t.Fatalf("guide platform_snippets missing %q: %+v", key, out.PlatformSnippets)
		}
	}
	joinedSnippets := strings.Join([]string{out.PlatformSnippets["DSH"], out.PlatformSnippets["wiki_hint_hook"], out.PlatformSnippets["http_client"]}, "\n")
	for _, want := range []string{"wiki-hint", "agent-adapters", "X-SEAN-Session-Id"} {
		if !strings.Contains(joinedSnippets, want) {
			t.Fatalf("guide platform snippets missing %q: %s", want, joinedSnippets)
		}
	}
	// The embedded usage markdown is the single contract and must document all
	// HTTP entrypoints, Wiki-Hint semantics and session/error handling.
	md := out.InstructionsMarkdown
	for _, want := range []string{
		"/api/agent/search", "/api/agent/recall", "/api/agent/selftest",
		"/api/agent/wiki-hint", "/api/agent/turn", "/api/search/feedback", "/api/agent/guide",
		"X-SEAN-Session-Id", "hint_id", "hints", "hint_text",
		"search_task_coverage", "wiki_hint_turn_coverage", "401", "403", "400",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("usage markdown missing %q", want)
		}
	}
	if !strings.Contains(out.MCPInstructions, "search_knowledge") || !strings.Contains(out.MCPInstructions, "search_feedback") {
		t.Fatalf("mcp_instructions = %q, want search_knowledge and search_feedback", out.MCPInstructions)
	}
	for _, tool := range []string{"search_knowledge", "search_feedback", "propose_knowledge"} {
		if strings.TrimSpace(out.Tools[tool]) == "" {
			t.Fatalf("guide tools missing %q", tool)
		}
	}

	// SEAN_AGENT_USAGE.md must remain byte-identical to the embedded copy.
	rootDoc, err := os.ReadFile("../../SEAN_AGENT_USAGE.md")
	if err != nil {
		t.Fatalf("read SEAN_AGENT_USAGE.md: %v", err)
	}
	if !bytes.Equal(rootDoc, agentUsageMarkdown) {
		t.Fatal("SEAN_AGENT_USAGE.md is not byte-identical to internal/api/agent_usage.md")
	}
}

func agentHasKnowledge(items []service.SearchItem, id string) bool {
	for _, item := range items {
		if item.KnowledgeID == id {
			return true
		}
	}
	return false
}

func TestAgentSearchHintIDTraceFieldsAndRejection(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()
	query := "hint attribution trace record"
	f.seedKnowledge(t, "kn_hint_trace", f.aclA, "Hint trace record", query+" hintonlytoken")

	// Issue a real Wiki-Hint event and capture its hint_id.
	resp, body := agentPostJSON(t, f.ts.URL+"/api/agent/wiki-hint", f.keyA, nil, map[string]any{
		"query": query, "session_id": "sess-hint", "turn_id": "turn-1", "platform": "dsh",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wiki-hint = %d: %s", resp.StatusCode, body)
	}
	var hintOut struct {
		HintID string `json:"hint_id"`
	}
	if err := json.Unmarshal(body, &hintOut); err != nil || hintOut.HintID == "" {
		t.Fatalf("decode wiki-hint: %v (%s)", err, body)
	}

	// HTTP search with an exact hint_id: default contract_version=1 and
	// server-set entry_source=http are persisted with the search_event.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{
		"query": query, "session_id": "sess-hint", "hint_id": hintOut.HintID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hint-linked search = %d: %s", resp.StatusCode, body)
	}
	httpOut := agentDecodeSearch(t, body)
	ev, err := f.st.GetSearchEvent(ctx, httpOut.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.HintID != hintOut.HintID || ev.ContractVersion != "1" || ev.EntrySource != "http" || ev.SessionID != "sess-hint" {
		t.Fatalf("http search_event trace = %+v", ev)
	}

	// Explicit contract_version is echoed into search_event and entry_source is
	// still server-set (never taken from the request body).
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{
		"query": query, "session_id": "sess-hint", "hint_id": hintOut.HintID,
		"contract_version": "2", "entry_source": "forged",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explicit contract_version search = %d: %s", resp.StatusCode, body)
	}
	ev2, err := f.st.GetSearchEvent(ctx, agentDecodeSearch(t, body).SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev2.ContractVersion != "2" || ev2.EntrySource != "http" || ev2.HintID != hintOut.HintID {
		t.Fatalf("explicit trace = contract=%q entry=%q hint=%q", ev2.ContractVersion, ev2.EntrySource, ev2.HintID)
	}

	// Recall accepts hint_id too and records entry_source=recall with default
	// contract_version=1.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/recall", f.keyA, nil, map[string]any{
		"user_message": query, "session_id": "sess-hint", "hint_id": hintOut.HintID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hint-linked recall = %d: %s", resp.StatusCode, body)
	}
	ev3, err := f.st.GetSearchEvent(ctx, agentDecodeSearch(t, body).SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev3.HintID != hintOut.HintID || ev3.ContractVersion != "1" || ev3.EntrySource != "recall" {
		t.Fatalf("recall search_event trace = %+v", ev3)
	}

	// MCP search_knowledge accepts hint_id and defaults entry_source=mcp,
	// contract_version=1.
	mcpOut := agentMCPSearchResponse(t, f.ts, f.keyA, map[string]any{
		"query": query, "session_id": "sess-hint", "hint_id": hintOut.HintID,
	})
	evMCP, err := f.st.GetSearchEvent(ctx, mcpOut.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if evMCP.HintID != hintOut.HintID || evMCP.ContractVersion != "1" || evMCP.EntrySource != "mcp" {
		t.Fatalf("mcp search_event trace = %+v", evMCP)
	}

	// Mismatched session hint_id is rejected with 400 on search and recall.
	for _, tc := range []struct {
		name string
		path string
		body map[string]any
	}{
		{"search", "/api/agent/search", map[string]any{"query": query, "session_id": "sess-other", "hint_id": hintOut.HintID}},
		{"recall", "/api/agent/recall", map[string]any{"user_message": query, "session_id": "sess-other", "hint_id": hintOut.HintID}},
		{"search no session", "/api/agent/search", map[string]any{"query": query, "hint_id": hintOut.HintID}},
	} {
		resp, body := agentPostJSON(t, f.ts.URL+tc.path, f.keyA, nil, tc.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") || !strings.Contains(string(body), "hint_id") {
			t.Fatalf("mismatched hint_id %s = %d: %s, want 400 E4001", tc.name, resp.StatusCode, body)
		}
	}

	// Unknown hint_id is also a 400 validation error and writes no event.
	before := agentCountTable(t, f.st, "search_event")
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{
		"query": query, "session_id": "sess-hint", "hint_id": "hint_does_not_exist",
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
		t.Fatalf("unknown hint_id search = %d: %s, want 400 E4001", resp.StatusCode, body)
	}
	if after := agentCountTable(t, f.st, "search_event"); after != before {
		t.Fatalf("rejected hint_id wrote search_event: before=%d after=%d", before, after)
	}

	// Searches without hint_id remain unaffected.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{
		"query": query, "session_id": "sess-plain",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plain search = %d: %s", resp.StatusCode, body)
	}
	evPlain, err := f.st.GetSearchEvent(ctx, agentDecodeSearch(t, body).SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if evPlain.HintID != "" || evPlain.ContractVersion != "1" || evPlain.EntrySource != "http" {
		t.Fatalf("plain search_event trace = %+v", evPlain)
	}
}
