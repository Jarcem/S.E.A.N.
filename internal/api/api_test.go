package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

func testAPIServer(t *testing.T, mutate ...func(*config.Config)) (*Server, *store.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 77, EmbeddingDim: 32, SearchBackend: "embedded", Addr: ":0"}
	for _, m := range mutate {
		if m != nil {
			m(&cfg)
		}
	}
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc, err := service.New(context.Background(), st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(context.Background(), svc, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	acls, _ := st.ListACLs(context.Background())
	return srv, st, acls[0].ID, srv.BootstrapAdminKey
}

func postJSON(t *testing.T, client *http.Client, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func TestAdminSessionAndKeyLifecycle(t *testing.T) {
	srv, _, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, body := postJSON(t, c, ts.URL+"/api/admin/session", "", map[string]any{"api_key": adminKey})
	if resp.StatusCode != 200 {
		t.Fatalf("login %d %s", resp.StatusCode, body)
	}
	if len(resp.Cookies()) == 0 {
		t.Fatal("no session cookie")
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/admin/me", nil)
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("me=%d", r.StatusCode)
	}
	resp, body = postJSON(t, c, ts.URL+"/api/admin/api-keys", "", map[string]any{"name": "agent-one", "role": "rd-agent", "acl_policy_id": aclID, "scopes": []string{"*"}})
	if resp.StatusCode != 201 {
		t.Fatalf("create key %d %s", resp.StatusCode, body)
	}
	var out struct {
		APIKey string `json:"api_key"`
		Item   struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.APIKey == "" || out.Item.ID == "" {
		t.Fatalf("bad create response %s", body)
	}
	// Agent key can use authorized read endpoint.
	req, _ = http.NewRequest("GET", ts.URL+"/api/sources", nil)
	req.Header.Set("Authorization", "Bearer "+out.APIKey)
	r, e := c.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("agent list sources=%d", r.StatusCode)
	}
	// Admin revoke via session cookie.
	resp, body = postJSON(t, c, ts.URL+"/api/admin/api-keys/"+out.Item.ID+"/revoke", "", map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("revoke %d %s", resp.StatusCode, body)
	}
	req, _ = http.NewRequest("GET", ts.URL+"/api/sources", nil)
	req.Header.Set("Authorization", "Bearer "+out.APIKey)
	r, _ = c.Do(req)
	r.Body.Close()
	if r.StatusCode != 401 {
		t.Fatalf("revoked key still works: %d", r.StatusCode)
	}
}

func TestImportPollAndMCPCall(t *testing.T) {
	srv, _, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	// Use admin key directly as the API key for this end-to-end check.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("files", "handbook.txt")
	_, _ = fw.Write([]byte("Cross-agent memory is stored as reviewed shared knowledge and shipped as evidence."))
	_ = mw.WriteField("project_id", "proj")
	_ = mw.WriteField("knowledge_domain", "delivery")
	_ = mw.WriteField("acl_policy_id", aclID)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/api/sources/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("import %d %s", resp.StatusCode, body)
	}
	var imp struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(body, &imp)
	if imp.JobID == "" {
		t.Fatalf("no job id: %s", body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		rq, _ := http.NewRequest("GET", ts.URL+"/api/sources/imports/"+imp.JobID, nil)
		rq.Header.Set("Authorization", "Bearer "+adminKey)
		rr, e := http.DefaultClient.Do(rq)
		if e != nil {
			t.Fatal(e)
		}
		bb, _ := io.ReadAll(rr.Body)
		rr.Body.Close()
		var j struct {
			Status string `json:"status"`
			Error  string `json:"error_message"`
		}
		_ = json.Unmarshal(bb, &j)
		if j.Status == "ready" {
			break
		}
		if j.Status == "failed" {
			t.Fatalf("import failed: %s", j.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("import timeout: %s", bb)
		}
		time.Sleep(20 * time.Millisecond)
	}

	hc := &http.Client{Transport: bearerRoundTripper{base: http.DefaultTransport, token: adminKey}}
	client := mcp.NewClient(&mcp.Implementation{Name: "api-test", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	for _, want := range []string{"search_knowledge", "propose_knowledge", "search_feedback", "search_code", "analyze_change_impact"} {
		if !names[want] {
			t.Fatalf("missing tool %q: %v", want, names)
		}
	}
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_knowledge", Arguments: map[string]any{"query": "cross-agent memory"}})
	if err != nil {
		t.Fatalf("search call: %v", err)
	}
	if res.IsError {
		t.Fatalf("search tool returned error: %+v", res.Content)
	}
	found := false
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && strings.Contains(tc.Text, "Cross-agent memory") {
			found = true
		}
	}
	if !found {
		t.Fatalf("search result missing expected doc: %+v", res.Content)
	}
	var sr struct {
		SearchID string `json:"search_id"`
		Results  []struct {
			KnowledgeID string `json:"knowledge_id"`
		} `json:"results"`
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			if err := json.Unmarshal([]byte(tc.Text), &sr); err == nil && sr.SearchID != "" {
				break
			}
		}
	}
	if sr.SearchID == "" || len(sr.Results) == 0 {
		t.Fatalf("search response missing search_id/results: %+v", res.Content)
	}
	fbRes, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_feedback", Arguments: map[string]any{
		"search_id": sr.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": sr.Results[0].KnowledgeID, "verdict": "adopted"}},
	}})
	if err != nil {
		t.Fatalf("search_feedback call: %v", err)
	}
	if fbRes.IsError {
		t.Fatalf("search_feedback tool returned error: %+v", fbRes.Content)
	}
	if fb, err := srv.Svc.SearchFeedbackSummary(context.Background(), 30); err != nil || fb.SearchesWithFeedback != 1 || fb.Adopted != 1 {
		t.Fatalf("search_feedback was not recorded: %+v %v", fb, err)
	}
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_code", Arguments: map[string]any{"query": "x"}}); err != nil {
		t.Fatal(err)
	} else if !res.IsError {
		t.Fatal("search_code should be disabled in M1")
	}
}

func TestEmbeddedAdminPanelAndCSP(t *testing.T) {
	srv, _, _, _ := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ts.URL + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 301 || !strings.HasSuffix(resp.Header.Get("Location"), "/admin/") {
		t.Fatalf("admin redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, err = client.Get(ts.URL + "/admin/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "SEAN") {
		t.Fatalf("admin page: %d len=%d", resp.StatusCode, len(body))
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatal("missing CSP")
	}
	for _, asset := range []string{"/admin/admin.css", "/admin/admin.js"} {
		r, err := client.Get(ts.URL + asset)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("%s -> %d", asset, r.StatusCode)
		}
	}
}

func TestMetricsEndpoint(t *testing.T) {
	srv, _, _, _ := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "sean_http_requests_total") {
		t.Fatalf("metrics endpoint: %d %s", resp.StatusCode, body)
	}
}

func TestSearchFeedbackHTTPAndMonitor(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()
	p, err := srv.AuthenticateRawKey(ctx, adminKey)
	if err != nil {
		t.Fatal(err)
	}
	results := `[{"knowledge_id":"k_a"},{"knowledge_id":"k_b","activation_only":true}]`
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_http_test", APIKeyID: p.ID, ActivationEnabled: true, ResultCount: 2, ActivationOnlyCount: 1, Results: results, CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/search/feedback", adminKey, map[string]any{
		"search_id": "srch_http_test", "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "k_a", "verdict": "adopted"}, {"knowledge_id": "k_b", "verdict": "unused"}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("post search feedback = %d: %s", resp.StatusCode, body)
	}
	var out service.SearchFeedbackResult
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Adopted != 1 || out.Unused != 1 || out.ReturnedItems != 2 || out.TaskOutcome != "success" {
		t.Fatalf("unexpected feedback result: %+v", out)
	}
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/search/feedback", adminKey, map[string]any{
		"search_id": "srch_http_test", "items": []map[string]any{{"knowledge_id": "k_not_returned", "verdict": "adopted"}},
	})
	if resp.StatusCode != 400 || !strings.Contains(string(body), "E4001") {
		t.Fatalf("unknown knowledge should be 400: %d %s", resp.StatusCode, body)
	}
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/search/feedback", adminKey, map[string]any{"search_id": "srch_missing"})
	if resp.StatusCode != 404 {
		t.Fatalf("missing search should be 404: %d %s", resp.StatusCode, body)
	}

	req, _ := http.NewRequest("GET", ts.URL+"/api/admin/monitor", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	mbody, _ := io.ReadAll(mresp.Body)
	mresp.Body.Close()
	if mresp.StatusCode != 200 {
		t.Fatalf("monitor = %d: %s", mresp.StatusCode, mbody)
	}
	var mon map[string]any
	if err := json.Unmarshal(mbody, &mon); err != nil {
		t.Fatal(err)
	}
	fb, ok := mon["feedback"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing feedback section: %s", mbody)
	}
	if fb["searches_with_feedback"] != float64(1) || fb["adopted"] != float64(1) || fb["unused"] != float64(1) || fb["activation_only_items"] != float64(1) {
		t.Fatalf("unexpected monitor feedback: %+v", fb)
	}
	if fb["noise_rate"] != float64(1) {
		t.Fatalf("noise_rate = %v, want 1 (activation-only item was unused)", fb["noise_rate"])
	}
}

func TestMonitorEndpoint(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/api/admin/monitor", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("monitor status %d: %s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"service", "metrics", "knowledge", "sources", "scheduler", "review", "observation", "activation", "gate", "distill_budget", "api_keys", "recent_audit", "feedback", "usage"} {
		if _, ok := out[k]; !ok {
			t.Fatalf("monitor response missing %q: %s", k, body)
		}
	}
}

func TestStorageConfigEndpoint(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	getStorage := func() map[string]any {
		req, _ := http.NewRequest("GET", ts.URL+"/api/config/storage", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("get storage = %d: %s", resp.StatusCode, body)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	st := getStorage()
	if st["restart_required"] != false || st["db_backend"] != "sqlite" || st["search_backend"] != "embedded" {
		t.Fatalf("unexpected initial storage config: %+v", st)
	}
	if st["data_dir"] != srv.Cfg.DataDir || st["lancedb_path"] == "" {
		t.Fatalf("missing derived storage fields: %+v", st)
	}

	dsn := "postgres://user:super-secret@127.0.0.1:5432/sean?sslmode=disable"
	upd := map[string]any{
		"db_backend": "postgres", "sqlite_path": srv.Cfg.SQLitePath, "postgres_dsn": dsn,
		"search_backend": "lancedb", "lancedb_path": filepath.Join(srv.Cfg.DataDir, "lancedb"),
	}
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/storage", adminKey, upd)
	if resp.StatusCode != 200 {
		t.Fatalf("post storage = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "super-secret") {
		t.Fatalf("postgres DSN leaked: %s", body)
	}
	var saved map[string]any
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["restart_required"] != true || saved["postgres_dsn_set"] != true || saved["db_backend"] != "postgres" || saved["search_backend"] != "lancedb" {
		t.Fatalf("unexpected saved storage config: %+v", saved)
	}
	if !strings.Contains(saved["postgres_dsn_hint"].(string), "127.0.0.1:5432") {
		t.Fatalf("expected masked DSN hint: %+v", saved["postgres_dsn_hint"])
	}
	if saved["active"].(map[string]any)["db_backend"] != "sqlite" {
		t.Fatalf("active backend must not change before restart: %+v", saved["active"])
	}
	// Empty DSN preserves the stored one.
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/storage", adminKey, map[string]any{"postgres_dsn": ""})
	if resp.StatusCode != 200 || !strings.Contains(string(body), "\"postgres_dsn_set\":true") {
		t.Fatalf("empty dsn should preserve stored dsn: %d %s", resp.StatusCode, body)
	}
	// Invalid search backend is a client error.
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/storage", adminKey, map[string]any{"search_backend": "faiss"})
	if resp.StatusCode != 400 || !strings.Contains(string(body), "E4001") {
		t.Fatalf("invalid search backend should be 400: %d %s", resp.StatusCode, body)
	}
	// A restart overlay reads the persisted layout before store.Open.
	applied, err := config.ApplyStoredStorageConfig(srv.Cfg)
	if err != nil {
		t.Fatal(err)
	}
	if applied.DBBackend != "postgres" || applied.SearchBackend != "lancedb" || applied.PostgresDSN != dsn {
		t.Fatalf("stored storage layout not applied: %+v", applied)
	}
}

func TestActivationTraceConfigEndpoint(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	getActivation := func() map[string]any {
		req, _ := http.NewRequest("GET", ts.URL+"/api/config/activation", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("get activation = %d: %s", resp.StatusCode, body)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	cfg := getActivation()
	if cfg["trace_enabled"] != true {
		t.Fatalf("trace_enabled should default true (first-release defaults): %+v", cfg)
	}
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/activation", adminKey, map[string]any{"scope_type": "global", "scope_id": "global", "trace_enabled": false})
	if resp.StatusCode != 200 {
		t.Fatalf("set trace_enabled = %d: %s", resp.StatusCode, body)
	}
	if cfg = getActivation(); cfg["trace_enabled"] != false {
		t.Fatalf("trace_enabled not persisted: %+v", cfg)
	}
}

func TestModelConfigEndpoint(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	getCfg := func() (int, map[string]any, []byte) {
		req, _ := http.NewRequest("GET", ts.URL+"/api/config/models", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		return resp.StatusCode, out, body
	}
	code, out, body := getCfg()
	if code != 200 {
		t.Fatalf("get model config = %d: %s", code, body)
	}
	if out["restart_required"] != false || out["embedding_dim"] != float64(32) {
		t.Fatalf("unexpected initial model config: %+v", out)
	}
	active, _ := out["active"].(map[string]any)
	if active["embedding_provider"] != "hash-fallback" || active["llm_provider"] != "deterministic" {
		t.Fatalf("unexpected active providers: %+v", active)
	}

	upd := map[string]any{
		"embedding_api_base": "http://127.0.0.1:1234/v1", "embedding_api_key": "sk-test-1234",
		"embedding_model": "text-embedding-nomic-embed-text-v1.5", "embedding_dim": 768,
		"llm_api_base": "", "llm_api_key": "", "llm_model": "",
	}
	resp, postBody := postJSON(t, http.DefaultClient, ts.URL+"/api/config/models", adminKey, upd)
	if resp.StatusCode != 200 {
		t.Fatalf("post model config = %d: %s", resp.StatusCode, postBody)
	}
	if strings.Contains(string(postBody), "sk-test-1234") {
		t.Fatalf("API key leaked in response: %s", postBody)
	}
	var saved map[string]any
	if err := json.Unmarshal(postBody, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["restart_required"] != true || saved["embedding_dim"] != float64(768) || saved["embedding_api_key_set"] != true || saved["embedding_api_key_hint"] != "••••1234" {
		t.Fatalf("unexpected saved model config: %+v", saved)
	}
	if saved["active"].(map[string]any)["embedding_dim"] != float64(32) {
		t.Fatalf("active dim should not change before restart: %+v", saved["active"])
	}
	// Empty API key means keep the stored key; clear flag removes it.
	upd2 := map[string]any{"embedding_api_base": "http://127.0.0.1:1234/v1", "embedding_model": "text-embedding-nomic-embed-text-v1.5", "embedding_dim": 768}
	resp, postBody = postJSON(t, http.DefaultClient, ts.URL+"/api/config/models", adminKey, upd2)
	if resp.StatusCode != 200 || !strings.Contains(string(postBody), "\"embedding_api_key_set\":true") {
		t.Fatalf("empty key should preserve stored key: %d %s", resp.StatusCode, postBody)
	}
	upd3 := map[string]any{"embedding_api_base": "http://127.0.0.1:1234/v1", "embedding_model": "text-embedding-nomic-embed-text-v1.5", "embedding_dim": 768, "clear_embedding_api_key": true}
	resp, postBody = postJSON(t, http.DefaultClient, ts.URL+"/api/config/models", adminKey, upd3)
	if resp.StatusCode != 200 || strings.Contains(string(postBody), "\"embedding_api_key_set\":true") {
		t.Fatalf("clear key failed: %d %s", resp.StatusCode, postBody)
	}
	// A restart reads the saved config back onto the runtime config.
	cfg, err := service.ApplyStoredModelConfig(context.Background(), st, srv.Cfg)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EmbeddingDim != 768 || cfg.EmbeddingAPIURL != "http://127.0.0.1:1234/v1" || cfg.EmbeddingModel != "text-embedding-nomic-embed-text-v1.5" {
		t.Fatalf("stored model config not applied: dim=%d base=%q model=%q", cfg.EmbeddingDim, cfg.EmbeddingAPIURL, cfg.EmbeddingModel)
	}
	// Validation failures are reported as E4001.
	bad := map[string]any{"embedding_dim": 2}
	resp, postBody = postJSON(t, http.DefaultClient, ts.URL+"/api/config/models", adminKey, bad)
	if resp.StatusCode != 400 || !strings.Contains(string(postBody), "E4001") {
		t.Fatalf("invalid dim should be 400: %d %s", resp.StatusCode, postBody)
	}
}

func TestWikiContentEndpoints(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	if srv.Svc.Wiki == nil {
		t.Fatal("wiki store not initialised")
	}
	oldHash, err := srv.Svc.Wiki.Write("k_wiki_test", "# First title\n\nFirst body.\n", map[string]string{
		"knowledge_id": "k_wiki_test", "project_id": "proj-alpha", "knowledge_domain": "rd-notes", "version": "1", "status": "active", "confidence": "0.800",
	})
	if err != nil {
		t.Fatal(err)
	}
	tipHash, err := srv.Svc.Wiki.Write("k_wiki_test", "# Second title\n\nSecond body.\n", map[string]string{
		"knowledge_id": "k_wiki_test", "project_id": "proj-alpha", "knowledge_domain": "rd-notes", "version": "2", "status": "active", "confidence": "0.900",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	get := func(path string, auth bool) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer "+adminKey)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}

	resp, body := get("/api/admin/wiki", false)
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated wiki list = %d: %s", resp.StatusCode, body)
	}
	resp, body = get("/api/admin/wiki", true)
	if resp.StatusCode != 200 {
		t.Fatalf("wiki list = %d: %s", resp.StatusCode, body)
	}
	var list struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(body, &list); err != nil || list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("bad wiki list: %s", body)
	}
	item := list.Items[0]
	if item["node_id"] != "k_wiki_test" || item["title"] != "Second title" || item["commit_hash"] != tipHash || item["version"] != float64(2) || item["version_count"] != float64(2) {
		t.Fatalf("bad wiki list item: %+v", item)
	}

	resp, body = get("/api/admin/wiki/k_wiki_test", true)
	if resp.StatusCode != 200 {
		t.Fatalf("wiki detail = %d: %s", resp.StatusCode, body)
	}
	var detail map[string]any
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail["content"] != "# Second title\n\nSecond body.\n" || detail["is_current"] != true || detail["commit_hash"] != tipHash || detail["version"] != float64(2) {
		t.Fatalf("bad current wiki detail: %+v", detail)
	}
	if versions, _ := detail["versions"].([]any); len(versions) != 2 {
		t.Fatalf("expected 2 versions: %+v", detail["versions"])
	}
	resp, body = get("/api/admin/wiki/k_wiki_test?commit="+oldHash, true)
	if resp.StatusCode != 200 {
		t.Fatalf("wiki historical detail = %d: %s", resp.StatusCode, body)
	}
	detail = map[string]any{}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail["content"] != "# First title\n\nFirst body.\n" || detail["is_current"] != false || detail["view_commit"] != oldHash || detail["version"] != float64(1) {
		t.Fatalf("bad historical wiki detail: %+v", detail)
	}
	resp, _ = get("/api/admin/wiki/k_wiki_test?commit=deadbeef", true)
	if resp.StatusCode != 400 {
		t.Fatalf("bad commit should be 400, got %d", resp.StatusCode)
	}
}

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(req)
}
