package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// createScopedAPIKey creates an API key bound to aclID with the given role and
// scope whitelist through the admin API, returning the plaintext key and row.
func createScopedAPIKey(t *testing.T, f *aclIsolationFixture, name, role, aclID string, scopes []string) (string, domain.APIKey) {
	t.Helper()
	resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/admin/api-keys", f.adminKey, map[string]any{
		"name": name, "role": role, "acl_policy_id": aclID, "scopes": scopes,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create scoped key %q = %d: %s", name, resp.StatusCode, body)
	}
	var out struct {
		APIKey string        `json:"api_key"`
		Item   domain.APIKey `json:"item"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.APIKey == "" || out.Item.ID == "" {
		t.Fatalf("decode scoped key %q: %v (%s)", name, err, body)
	}
	return out.APIKey, out.Item
}

func postWikiHint(t *testing.T, f *aclIsolationFixture, token, query string) (*http.Response, []byte) {
	t.Helper()
	return postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/wiki-hint", token, map[string]any{"query": query})
}

func getKnowledgeDetail(t *testing.T, f *aclIsolationFixture, token, id string) (*http.Response, []byte) {
	t.Helper()
	return aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/"+id, token)
}

func listKnowledgeHTTP(t *testing.T, f *aclIsolationFixture, token string) (*http.Response, []byte) {
	t.Helper()
	return aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge", token)
}

func requireForbiddenE4031(t *testing.T, what string, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("%s = %d, want 403: %s", what, resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "E4031") {
		t.Fatalf("%s error body = %s, want E4031", what, body)
	}
}

// mcpSearchProbe calls the search_knowledge MCP tool and distinguishes an
// authorization denial (E4031, surfaced as a tool error) from a successful
// search returning hits.
func mcpSearchProbe(t *testing.T, ts *httptest.Server, token, query string) (hits []aclSearchHit, denied bool, detail string) {
	t.Helper()
	hc := &http.Client{Transport: bearerRoundTripper{base: http.DefaultTransport, token: token}}
	client := mcp.NewClient(&mcp.Implementation{Name: "scope-auth-test", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_knowledge", Arguments: map[string]any{"query": query}})
	if err != nil {
		return nil, true, err.Error()
	}
	if res.IsError {
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		return nil, true, b.String()
	}
	for _, c := range res.Content {
		tc, ok := c.(*mcp.TextContent)
		if !ok {
			continue
		}
		var out struct {
			SearchID string         `json:"search_id"`
			Results  []aclSearchHit `json:"results"`
		}
		if err := json.Unmarshal([]byte(tc.Text), &out); err == nil && out.SearchID != "" {
			return out.Results, false, tc.Text
		}
	}
	t.Fatalf("mcp search_knowledge(%q): no search response in %+v", query, res.Content)
	return nil, false, ""
}

func requireMCPDenied(t *testing.T, f *aclIsolationFixture, token, query, label string) {
	t.Helper()
	hits, denied, detail := mcpSearchProbe(t, f.ts, token, query)
	if !denied {
		t.Fatalf("%s: MCP search_knowledge was not denied; hits=%+v", label, hits)
	}
	if !strings.Contains(detail, "E4031") {
		t.Fatalf("%s: MCP search_knowledge denial detail = %q, want E4031", label, detail)
	}
}

func requireMCPSearchHit(t *testing.T, f *aclIsolationFixture, token, query, wantID, forbiddenID string) {
	t.Helper()
	hits, denied, detail := mcpSearchProbe(t, f.ts, token, query)
	if denied {
		t.Fatalf("MCP search_knowledge denied: %s", detail)
	}
	if !hasSearchHit(hits, wantID) {
		t.Fatalf("MCP search_knowledge missing %s: %+v", wantID, hits)
	}
	if forbiddenID != "" && hasSearchHit(hits, forbiddenID) {
		t.Fatalf("MCP search_knowledge leaked %s: %+v", forbiddenID, hits)
	}
}

// TestKnowledgeDetailReadAuthorization is the API-level regression test for
// GET /api/knowledge/{id}: the handler must enforce the read permission
// (scopes ∩ Casbin) before returning knowledge, chunks or evidence.
func TestKnowledgeDetailReadAuthorization(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_scope_a", f.aclA, "Alpha scope record", "scope auth isolation record alphaonlytoken")
	f.seedKnowledge(t, "kn_scope_b", f.aclB, "Beta scope record", "scope auth isolation record betaonlytoken")

	// Authorized reader (wildcard scope, own ACL) remains 200 with the payload.
	resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_scope_a")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorized reader GET knowledge detail = %d: %s, want 200", resp.StatusCode, body)
	}
	var out struct {
		Knowledge domain.Knowledge        `json:"knowledge"`
		Chunks    []domain.KnowledgeChunk `json:"chunks"`
		Evidence  []domain.Evidence       `json:"evidence"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Knowledge.ID != "kn_scope_a" {
		t.Fatalf("authorized GET knowledge detail body = %s (%v)", body, err)
	}
	if len(out.Chunks) == 0 {
		t.Fatalf("authorized GET knowledge detail returned no chunks: %s", body)
	}
	if !strings.Contains(string(body), `"evidence"`) {
		t.Fatalf("authorized GET knowledge detail has no evidence field: %s", body)
	}

	// Non-admin cross-ACL read remains 403 even for an authorized reader.
	resp, body = getKnowledgeDetail(t, f, f.keyA, "kn_scope_b")
	requireForbiddenE4031(t, "cross-ACL GET knowledge detail", resp, body)

	// Keys whose scopes carry no read permission for knowledge are forbidden
	// before any knowledge/chunk/evidence is returned.
	noRead := []struct {
		name   string
		scopes []string
	}{
		{"search_knowledge tool scope", []string{"search_knowledge"}},
		{"bare search action scope", []string{"search"}},
		{"knowledge:search resource scope", []string{"knowledge:search"}},
		{"search_code code-repo tool scope", []string{"search_code"}},
		{"get_code_context code-repo tool scope", []string{"get_code_context"}},
		{"code_repo:read resource scope", []string{"code_repo:read"}},
	}
	for _, tc := range noRead {
		t.Run("no-read/"+tc.name, func(t *testing.T) {
			token, _ := createScopedAPIKey(t, f, "no-read-"+tc.name, auth.RoleRDAgent, f.aclA, tc.scopes)
			resp, body := getKnowledgeDetail(t, f, token, "kn_scope_a")
			requireForbiddenE4031(t, "GET knowledge detail with scopes "+strings.Join(tc.scopes, ","), resp, body)
		})
	}

	// Explicit read-deny: wildcard scopes + rd-agent would otherwise allow
	// read, but a key-subject deny row overrides the role allow.
	denyKey, denyItem := createScopedAPIKey(t, f, "explicit-read-deny", auth.RoleRDAgent, f.aclA, []string{"*"})
	if ok, err := f.srv.Auth.AddPolicy(auth.Deny(auth.APIKeySubject(denyItem.ID), f.aclA, "knowledge/*", auth.ActionRead)); err != nil || !ok {
		t.Fatalf("AddPolicy(key read deny): ok=%v err=%v", ok, err)
	}
	resp, body = getKnowledgeDetail(t, f, denyKey, "kn_scope_a")
	requireForbiddenE4031(t, "explicit read-deny key GET knowledge detail", resp, body)

	// Narrow-scope admin keys: the global admin Casbin rule cannot bypass the
	// scope whitelist on the detail read gate.
	narrowAdmin := []struct {
		name   string
		scopes []string
	}{
		{"search-only", []string{"search"}},
		{"search_knowledge-only", []string{"search_knowledge"}},
		{"get_code_context-only", []string{"get_code_context"}},
		{"code_repo:read-only", []string{"code_repo:read"}},
	}
	for _, tc := range narrowAdmin {
		t.Run("narrow-admin/"+tc.name, func(t *testing.T) {
			token, _ := createScopedAPIKey(t, f, "narrow-admin-"+tc.name, auth.RoleAdmin, f.aclA, tc.scopes)
			resp, body := getKnowledgeDetail(t, f, token, "kn_scope_a")
			requireForbiddenE4031(t, "narrow-scope admin GET knowledge detail with scopes "+strings.Join(tc.scopes, ","), resp, body)
		})
	}

	// Control: an admin key whose scope permits knowledge read still reads
	// detail globally.
	adminKey, _ := createScopedAPIKey(t, f, "narrow-admin-read-control", auth.RoleAdmin, f.aclA, []string{"knowledge:read"})
	resp, body = getKnowledgeDetail(t, f, adminKey, "kn_scope_b")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin key scoped knowledge:read GET cross-ACL detail = %d: %s, want 200", resp.StatusCode, body)
	}
}

// TestScopeResourceMatchingAPIProbes is the API-level regression test for
// cross-resource scope matching: code-repo tool scopes must not authorize
// knowledge search/read/wiki-hint, while knowledge tool, action-only and
// resource:action scopes keep working as documented.
func TestScopeResourceMatchingAPIProbes(t *testing.T) {
	f := newACLIsolationFixture(t)
	const searchQuery = "resource boundary record"
	f.seedKnowledge(t, "kn_scope_a", f.aclA, "Alpha resource record", searchQuery+" alphaonlytoken")
	f.seedKnowledge(t, "kn_scope_b", f.aclB, "Beta resource record", searchQuery+" betaonlytoken")
	aclIDs := []string{f.aclA, f.aclB}
	expectDomains := func(t *testing.T, item domain.APIKey, want []string) {
		t.Helper()
		p := auth.PrincipalFromAPIKey(item)
		got, err := f.srv.Auth.AllowedDomains(p, "knowledge/*", []string{auth.ActionSearch, auth.ActionRead}, aclIDs)
		if err != nil {
			t.Fatalf("AllowedDomains: %v", err)
		}
		if len(got) != len(want) {
			t.Fatalf("AllowedDomains(scopes=%v) = %v, want %v", p.Scopes, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("AllowedDomains(scopes=%v) = %v, want %v", p.Scopes, got, want)
			}
		}
	}

	t.Run("search_code-only key", func(t *testing.T) {
		token, item := createScopedAPIKey(t, f, "search-code-only", auth.RoleRDAgent, f.aclA, []string{"search_code"})
		expectDomains(t, item, nil)
		resp, body := postWikiHint(t, f, token, searchQuery)
		requireForbiddenE4031(t, "search_code-only POST /api/agent/wiki-hint", resp, body)
		resp, body = listKnowledgeHTTP(t, f, token)
		requireForbiddenE4031(t, "search_code-only GET /api/knowledge", resp, body)
		resp, body = getKnowledgeDetail(t, f, token, "kn_scope_a")
		requireForbiddenE4031(t, "search_code-only GET knowledge detail", resp, body)
		requireMCPDenied(t, f, token, searchQuery, "search_code-only")
	})

	t.Run("get_code_context-only key", func(t *testing.T) {
		token, item := createScopedAPIKey(t, f, "get-code-context-only", auth.RoleRDAgent, f.aclA, []string{"get_code_context"})
		expectDomains(t, item, nil)
		resp, body := listKnowledgeHTTP(t, f, token)
		requireForbiddenE4031(t, "get_code_context-only GET /api/knowledge", resp, body)
		resp, body = getKnowledgeDetail(t, f, token, "kn_scope_a")
		requireForbiddenE4031(t, "get_code_context-only GET knowledge detail", resp, body)
		resp, body = postWikiHint(t, f, token, searchQuery)
		requireForbiddenE4031(t, "get_code_context-only POST /api/agent/wiki-hint", resp, body)
		requireMCPDenied(t, f, token, searchQuery, "get_code_context-only")
	})

	t.Run("search_knowledge-only key", func(t *testing.T) {
		token, item := createScopedAPIKey(t, f, "search-knowledge-only", auth.RoleRDAgent, f.aclA, []string{"search_knowledge"})
		expectDomains(t, item, []string{f.aclA})
		requireMCPSearchHit(t, f, token, searchQuery, "kn_scope_a", "kn_scope_b")
		resp, body := postWikiHint(t, f, token, searchQuery)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search_knowledge-only POST /api/agent/wiki-hint = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = listKnowledgeHTTP(t, f, token)
		requireForbiddenE4031(t, "search_knowledge-only GET /api/knowledge", resp, body)
		resp, body = getKnowledgeDetail(t, f, token, "kn_scope_a")
		requireForbiddenE4031(t, "search_knowledge-only GET knowledge detail", resp, body)
	})

	t.Run("get_knowledge-only key", func(t *testing.T) {
		token, item := createScopedAPIKey(t, f, "get-knowledge-only", auth.RoleRDAgent, f.aclA, []string{"get_knowledge"})
		expectDomains(t, item, []string{f.aclA})
		resp, body := getKnowledgeDetail(t, f, token, "kn_scope_a")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get_knowledge-only GET own knowledge detail = %d: %s, want 200", resp.StatusCode, body)
		}
		// The list/read HTTP gate passes Tool="" and must still accept the
		// get_knowledge tool entry for the knowledge resource.
		resp, body = listKnowledgeHTTP(t, f, token)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get_knowledge-only GET /api/knowledge = %d: %s, want 200", resp.StatusCode, body)
		}
		var list struct {
			Items []domain.Knowledge `json:"items"`
		}
		if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 1 || list.Items[0].ID != "kn_scope_a" {
			t.Fatalf("get_knowledge-only GET /api/knowledge body = %s (%v), want only kn_scope_a", body, err)
		}
		// Own read permission does not cross ACLs and does not imply search.
		resp, body = getKnowledgeDetail(t, f, token, "kn_scope_b")
		requireForbiddenE4031(t, "get_knowledge-only cross-ACL GET knowledge detail", resp, body)
		resp, body = postWikiHint(t, f, token, searchQuery)
		requireForbiddenE4031(t, "get_knowledge-only POST /api/agent/wiki-hint", resp, body)
		requireMCPDenied(t, f, token, searchQuery, "get_knowledge-only")
	})

	t.Run("action-only and resource:action scopes", func(t *testing.T) {
		cases := []struct {
			name       string
			scopes     []string
			wantDetail bool
			wantList   bool
			wantHint   bool
			wantSearch bool
		}{
			{"bare read action", []string{"read"}, true, true, false, false},
			{"knowledge:read resource action", []string{"knowledge:read"}, true, true, false, false},
			{"bare search action", []string{"search"}, false, false, true, true},
			{"knowledge:search resource action", []string{"knowledge:search"}, false, false, true, true},
			{"knowledge:* resource wildcard", []string{"knowledge:*"}, true, true, true, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				token, item := createScopedAPIKey(t, f, "action-"+tc.name, auth.RoleRDAgent, f.aclA, tc.scopes)
				expectDomains(t, item, []string{f.aclA})

				resp, body := getKnowledgeDetail(t, f, token, "kn_scope_a")
				if tc.wantDetail {
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("scopes %v GET knowledge detail = %d: %s, want 200", tc.scopes, resp.StatusCode, body)
					}
				} else {
					requireForbiddenE4031(t, "scopes "+strings.Join(tc.scopes, ",")+" GET knowledge detail", resp, body)
				}

				resp, body = listKnowledgeHTTP(t, f, token)
				if tc.wantList {
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("scopes %v GET /api/knowledge = %d: %s, want 200", tc.scopes, resp.StatusCode, body)
					}
				} else {
					requireForbiddenE4031(t, "scopes "+strings.Join(tc.scopes, ",")+" GET /api/knowledge", resp, body)
				}

				resp, body = postWikiHint(t, f, token, searchQuery)
				if tc.wantHint {
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("scopes %v POST /api/agent/wiki-hint = %d: %s, want 200", tc.scopes, resp.StatusCode, body)
					}
				} else {
					requireForbiddenE4031(t, "scopes "+strings.Join(tc.scopes, ",")+" POST /api/agent/wiki-hint", resp, body)
				}

				if tc.wantSearch {
					requireMCPSearchHit(t, f, token, searchQuery, "kn_scope_a", "kn_scope_b")
				} else {
					requireMCPDenied(t, f, token, searchQuery, "scopes "+strings.Join(tc.scopes, ","))
				}
			})
		}
	})
}
