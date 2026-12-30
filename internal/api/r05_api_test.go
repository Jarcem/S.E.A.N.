package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/wiki"
)

func r05CreateKey(t *testing.T, ts *httptest.Server, adminKey, name, role, aclID string, scopes []string) string {
	t.Helper()
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/api-keys", adminKey, map[string]any{
		"name": name, "role": role, "acl_policy_id": aclID, "scopes": scopes,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key %q = %d: %s", name, resp.StatusCode, body)
	}
	var out struct {
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.APIKey == "" {
		t.Fatalf("decode key %q: %v (%s)", name, err, body)
	}
	return out.APIKey
}

func r05APICount(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func TestArchiveConfigAPI(t *testing.T) {
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	getView := func(token string) (*http.Response, []byte, map[string]any) {
		t.Helper()
		resp, body := adminScopedRequest(t, http.DefaultClient, http.MethodGet, ts.URL+"/api/config/archive", token, nil)
		var view map[string]any
		if resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal(body, &view); err != nil {
				t.Fatalf("decode archive view: %v (%s)", err, body)
			}
		}
		return resp, body, view
	}

	// Default is local, with no secret and the reserved OSS status.
	resp, body, view := getView(adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config/archive = %d: %s", resp.StatusCode, body)
	}
	if view["backend"] != "local" || view["has_secret"] != false {
		t.Fatalf("default archive view = %v", view)
	}
	if view["secret_write_only"] != true || view["oss_implemented"] != false || view["oss_status"] != "reserved_not_connected" {
		t.Fatalf("archive view reserved flags = %v", view)
	}
	if _, ok := view["oss_access_key_secret"]; ok || strings.Contains(string(body), "oss_access_key_secret") {
		t.Fatalf("default archive view exposes secret field: %s", body)
	}

	// Validation errors return 400 E4001.
	for _, payload := range []map[string]any{
		{"backend": "s3"},
		{"backend": "oss"},
		{"backend": "oss", "oss_endpoint": "ftp://oss.example.com", "oss_bucket": "b", "oss_region": "r", "oss_access_key_id": "id", "oss_access_key_secret": "sec"},
	} {
		resp, body := adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", adminKey, payload)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
			t.Fatalf("POST invalid archive config %v = %d: %s, want 400 E4001", payload, resp.StatusCode, body)
		}
	}

	const secret = "API_OSS_SECRET_R05_DO_NOT_ECHO"
	ossPayload := map[string]any{
		"backend":               "oss",
		"oss_endpoint":          "https://oss-cn-hangzhou.aliyuncs.com",
		"oss_bucket":            "sean-archive",
		"oss_region":            "cn-hangzhou",
		"oss_prefix":            "audit/",
		"oss_access_key_id":     "AKID_API_R05",
		"oss_access_key_secret": secret,
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", adminKey, ossPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST archive config = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), secret) || strings.Contains(string(body), "oss_access_key_secret") {
		t.Fatalf("POST response leaked secret: %s", body)
	}
	var postView map[string]any
	if err := json.Unmarshal(body, &postView); err != nil {
		t.Fatal(err)
	}
	if postView["backend"] != "oss" || postView["has_secret"] != true || postView["oss_bucket"] != "sean-archive" || postView["oss_prefix"] != "audit/" {
		t.Fatalf("POST archive view = %v", postView)
	}
	// Secret persisted server-side but never returned by GET.
	stored, ok, err := st.GetSetting(context.Background(), "archive_config")
	if err != nil || !ok || !strings.Contains(stored, secret) {
		t.Fatalf("stored archive_config missing secret: ok=%v err=%v raw=%q", ok, err, stored)
	}
	resp, body, view = getView(adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET archive after save = %d: %s", resp.StatusCode, body)
	}
	if view["backend"] != "oss" || view["has_secret"] != true || view["oss_bucket"] != "sean-archive" {
		t.Fatalf("archive view after save = %v", view)
	}
	if strings.Contains(string(body), secret) || strings.Contains(string(body), "oss_access_key_secret") {
		t.Fatalf("GET leaked secret: %s", body)
	}
	// Audit detail records the change but never the secret.
	audits, err := st.ListAudit(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, e := range audits {
		if e.Action == "config_change" && e.ResourceType == "archive_config" {
			foundAudit = true
			if strings.Contains(e.Detail, secret) {
				t.Fatalf("archive config audit leaked secret: %q", e.Detail)
			}
		}
	}
	if !foundAudit {
		t.Fatal("missing archive_config config_change audit event")
	}

	// POST with an empty secret preserves the stored secret.
	ossPayload["oss_bucket"] = "sean-archive-2"
	ossPayload["oss_access_key_secret"] = ""
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", adminKey, ossPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST archive config preserving secret = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), secret) || !strings.Contains(string(body), `"has_secret":true`) {
		t.Fatalf("preserve-secret response unexpected: %s", body)
	}
	loaded, err := srv.Svc.LoadArchiveConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OSSAccessKeySecret != secret || loaded.OSSBucket != "sean-archive-2" {
		t.Fatalf("empty secret did not preserve stored secret: %+v", loaded)
	}

	// Route scopes: config:read reads only; config writes only; non-admin denied.
	configReader := r05CreateKey(t, ts, adminKey, "r05-config-read", auth.RoleAdmin, aclID, []string{"config:read"})
	if resp, body, _ := getView(configReader); resp.StatusCode != http.StatusOK {
		t.Fatalf("config:read GET archive = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", configReader, map[string]any{"backend": "local"})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("config:read POST archive = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	configWriter := r05CreateKey(t, ts, adminKey, "r05-config-write", auth.RoleAdmin, aclID, []string{"config"})
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", configWriter, map[string]any{"backend": "local"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config write POST archive = %d: %s", resp.StatusCode, body)
	}
	if resp, body, _ := getView(configWriter); resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("config write GET archive = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	agentKey := r05CreateKey(t, ts, adminKey, "r05-agent", auth.RoleRDAgent, aclID, []string{"*"})
	if resp, body, _ := getView(agentKey); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin GET archive = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodPost, ts.URL+"/api/config/archive", agentKey, map[string]any{"backend": "local"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin POST archive = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodGet, ts.URL+"/api/config/archive", "", nil)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "E4011") {
		t.Fatalf("unauthenticated GET archive = %d: %s, want 401 E4011", resp.StatusCode, body)
	}
}

func TestSessionDeleteAPI(t *testing.T) {
	ctx := context.Background()
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	if srv.Svc.Wiki == nil {
		t.Fatal("wiki store unavailable: git is required for session delete coverage")
	}
	now := domain.Now()

	seedKnowledge := func(id, sessionID string) {
		t.Helper()
		k := domain.Knowledge{ID: id, NodeID: id, Title: "Session API " + id, Summary: "summary " + id, ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: aclID, Status: "active", Confidence: 0.9, SourceType: "hybrid", Version: 1, SourceSessionID: sessionID, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_chunk", KnowledgeID: id, ChunkIndex: 0, Content: "chunk " + id, ContentHash: "h-" + id, ACLPolicyID: aclID}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertWikiSummaryCard(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	seedKnowledge("k_api_sess", "sess-api-r05")
	seedKnowledge("k_api_keep", "sess-api-keep")

	if _, err := srv.Svc.Wiki.Write("k_api_sess", "session api wiki page", map[string]string{"title": "Session API k_api_sess"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "tc_api_sess", SessionID: "sess-api-r05", TurnSeq: 1, ConclusionDigest: "digest", Content: "content", ContentHash: "h-tc", Status: "distilled", CreatedAt: now, ACLPolicyID: aclID}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDistillationTask(ctx, domain.DistillationTask{ID: "dt_api_sess", SessionID: "sess-api-r05", TurnSeq: 1, Status: "done", CreatedAt: now, UpdatedAt: now, ACLPolicyID: aclID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionState(ctx, "sess-api-r05", 1); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_api_sess", SessionID: "sess-api-r05", APIKeyID: "key", Results: `[{"knowledge_id":"k_api_sess"},{"knowledge_id":"k_api_keep"}]`, ResultCount: 2, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_api_sess", []domain.SearchFeedback{
		{ID: "sf_api_sess_knowledge", SearchID: "srch_api_sess", KnowledgeID: "k_api_sess", Verdict: "adopted", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
		{ID: "sf_api_sess_other", SearchID: "srch_api_sess", KnowledgeID: "k_api_keep", Verdict: "unused", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_api_sess", SessionID: "sess-api-r05", TurnID: "t1", Hints: `[{"knowledge_id":"k_api_sess"}]`, HintCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "sess-api-r05", TurnID: "t1", Platform: "test", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: "ticket_api_sess", KnowledgeID: "k_api_sess", Kind: "quality_gate", Status: "open", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Control session rows that must survive.
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "tc_api_keep", SessionID: "sess-api-keep", TurnSeq: 1, ConclusionDigest: "keep", Content: "keep content", ContentHash: "h-tc-keep", Status: "distilled", CreatedAt: now, ACLPolicyID: aclID}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_api_keep", SessionID: "sess-api-keep", APIKeyID: "key", Results: `[{"knowledge_id":"k_api_keep"}]`, ResultCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	resp, body := adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/sess-api-r05", adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE session = %d: %s", resp.StatusCode, body)
	}
	var result service.SessionDeleteResult
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("decode session delete result: %v (%s)", err, body)
	}
	want := service.SessionDeleteCounts{Knowledge: 1, TurnConclusions: 1, DistillationTasks: 1, SessionState: 1, SearchEvents: 1, SearchFeedback: 1, WikiHintEvents: 1, AgentTurns: 1}
	if result.SessionID != "sess-api-r05" || result.Deleted != want {
		t.Fatalf("DELETE session result = %+v, want deleted=%+v", result, want)
	}
	if _, err := st.GetKnowledge(ctx, "k_api_sess"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session knowledge survived: %v", err)
	}
	if _, err := st.GetKnowledge(ctx, "k_api_keep"); err != nil {
		t.Fatalf("kept knowledge removed: %v", err)
	}
	if _, _, err := srv.Svc.Wiki.Read("k_api_sess"); !errors.Is(err, wiki.ErrNotFound) {
		t.Fatalf("session wiki page survived: %v", err)
	}
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = ?", "k_api_sess"); n != 0 {
		t.Fatalf("session summary card rows = %d, want 0", n)
	}
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM decision_ticket WHERE knowledge_id = ?", "k_api_sess"); n != 0 {
		t.Fatalf("session decision tickets = %d, want 0", n)
	}
	for _, q := range []string{
		"SELECT COUNT(*) FROM turn_conclusion WHERE session_id = 'sess-api-r05'",
		"SELECT COUNT(*) FROM distillation_task WHERE session_id = 'sess-api-r05'",
		"SELECT COUNT(*) FROM session_state WHERE session_id = 'sess-api-r05'",
		"SELECT COUNT(*) FROM search_event WHERE session_id = 'sess-api-r05'",
		"SELECT COUNT(*) FROM wiki_hint_event WHERE session_id = 'sess-api-r05'",
		"SELECT COUNT(*) FROM agent_turn WHERE session_id = 'sess-api-r05'",
	} {
		if n := r05APICount(t, st, q); n != 0 {
			t.Fatalf("%s = %d, want 0", q, n)
		}
	}
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM search_feedback WHERE search_id = 'srch_api_sess'"); n != 0 {
		t.Fatalf("session feedback rows = %d, want 0", n)
	}
	// Control session rows remain.
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM turn_conclusion WHERE session_id = 'sess-api-keep'"); n != 1 {
		t.Fatalf("control turn conclusions = %d, want 1", n)
	}
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM search_event WHERE session_id = 'sess-api-keep'"); n != 1 {
		t.Fatalf("control search events = %d, want 1", n)
	}
	if n := r05APICount(t, st, "SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = 'k_api_keep'"); n != 1 {
		t.Fatalf("control summary card rows = %d, want 1", n)
	}

	// Audit has session_delete and knowledge_delete events.
	audits, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	sessionAudits := 0
	detail := ""
	knowledgeAudit := false
	for _, e := range audits {
		if e.Action == "session_delete" && e.ResourceID == "sess-api-r05" {
			sessionAudits++
			detail = e.Detail
		}
		if e.Action == "knowledge_delete" && e.ResourceID == "k_api_sess" {
			knowledgeAudit = true
		}
	}
	if sessionAudits != 1 || !strings.Contains(detail, "knowledge=1") || !knowledgeAudit {
		t.Fatalf("audit events: session_delete count=%d detail=%q knowledge_delete=%v", sessionAudits, detail, knowledgeAudit)
	}

	// Idempotent second call and missing session both return zero counts.
	for _, sid := range []string{"sess-api-r05", "sess-api-never"} {
		resp, body := adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/"+sid, adminKey, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DELETE %s = %d: %s", sid, resp.StatusCode, body)
		}
		var again service.SessionDeleteResult
		if err := json.Unmarshal(body, &again); err != nil {
			t.Fatal(err)
		}
		if again.SessionID != sid || again.Deleted != (service.SessionDeleteCounts{}) {
			t.Fatalf("DELETE %s result = %+v, want zero counts", sid, again)
		}
	}

	// Route scope: system/* + maintain only; non-maintain admin and non-admin are denied.
	publishKey := r05CreateKey(t, ts, adminKey, "r05-session-publish", auth.RoleAdmin, aclID, []string{"knowledge:publish"})
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/sess-api-keep", publishKey, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("publish-scoped DELETE session = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	agentKey := r05CreateKey(t, ts, adminKey, "r05-session-agent", auth.RoleRDAgent, aclID, []string{"*"})
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/sess-api-keep", agentKey, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin DELETE session = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/sess-api-keep", "", nil)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "E4011") {
		t.Fatalf("unauthenticated DELETE session = %d: %s, want 401 E4011", resp.StatusCode, body)
	}
	maintainKey := r05CreateKey(t, ts, adminKey, "r05-session-maintain", auth.RoleAdmin, aclID, []string{"system:maintain"})
	resp, body = adminScopedRequest(t, http.DefaultClient, http.MethodDelete, ts.URL+"/api/admin/sessions/sess-api-keep", maintainKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system:maintain DELETE session = %d: %s", resp.StatusCode, body)
	}
	var maintainResult service.SessionDeleteResult
	if err := json.Unmarshal(body, &maintainResult); err != nil {
		t.Fatal(err)
	}
	if maintainResult.Deleted.Knowledge != 1 || maintainResult.Deleted.TurnConclusions != 1 || maintainResult.Deleted.SearchEvents != 1 {
		t.Fatalf("system:maintain DELETE session result = %+v, want knowledge=1 turn_conclusions=1 search_events=1", maintainResult)
	}
	// The maintain key cannot read or write archive config.
	if resp, body := adminScopedRequest(t, http.DefaultClient, http.MethodGet, ts.URL+"/api/config/archive", maintainKey, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("system:maintain GET archive = %d: %s, want 403", resp.StatusCode, body)
	}
}
