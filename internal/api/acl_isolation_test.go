package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// aclIsolationFixture wires a fresh API server with two explicit ACL domains
// (plus the bootstrap default ACL), an rd-agent key bound to each domain and
// the bootstrap admin key. Both ACL domains receive the preset role matrix, so
// role-level Casbin checks alone would allow either rd-agent to read the other
// domain: the fixture is the exact setup for the cross-ACL read leak.
type aclIsolationFixture struct {
	srv      *Server
	st       *store.Store
	ts       *httptest.Server
	adminKey string
	aclA     string
	aclB     string
	keyA     string
	keyB     string
	keyAItem domain.APIKey
	keyBItem domain.APIKey
}

func newACLIsolationFixture(t *testing.T, mutate ...func(*config.Config)) *aclIsolationFixture {
	t.Helper()
	srv, st, _, adminKey := testAPIServer(t, mutate...)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	f := &aclIsolationFixture{srv: srv, st: st, ts: ts, adminKey: adminKey}

	createACL := func(name string) string {
		resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/acl-policies", adminKey, map[string]any{"name": name})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create ACL %q = %d: %s", name, resp.StatusCode, body)
		}
		var acl domain.ACLPolicy
		if err := json.Unmarshal(body, &acl); err != nil || acl.ID == "" {
			t.Fatalf("decode created ACL %q: %v (%s)", name, err, body)
		}
		return acl.ID
	}
	f.aclA = createACL("isolation-a")
	f.aclB = createACL("isolation-b")

	createKey := func(name, aclID string) (string, domain.APIKey) {
		resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/api-keys", adminKey, map[string]any{
			"name": name, "role": auth.RoleRDAgent, "acl_policy_id": aclID, "scopes": []string{"*"},
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create key %q = %d: %s", name, resp.StatusCode, body)
		}
		var out struct {
			APIKey string        `json:"api_key"`
			Item   domain.APIKey `json:"item"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.APIKey == "" || out.Item.ID == "" {
			t.Fatalf("decode created key %q: %v (%s)", name, err, body)
		}
		return out.APIKey, out.Item
	}
	f.keyA, f.keyAItem = createKey("agent-a", f.aclA)
	f.keyB, f.keyBItem = createKey("agent-b", f.aclB)
	return f
}

// seedKnowledge inserts active knowledge plus a searchable chunk directly via
// SaveKnowledgeBundle, so the test does not depend on the propose/quality-gate
// pipeline (which may keep a candidate provisional pending evidence).
func (f *aclIsolationFixture) seedKnowledge(t *testing.T, id, aclID, title, content string) {
	t.Helper()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id, Title: title, Summary: content,
		ProjectID: "proj-isolation", KnowledgeDomain: "general",
		ACLPolicyID: aclID, Status: "active", Confidence: 0.9,
		SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	ch := domain.KnowledgeChunk{
		ID: id + "_chunk", KnowledgeID: id, ChunkIndex: 0, Content: content,
		ContentHash: "hash-" + id, ACLPolicyID: aclID,
	}
	if err := f.st.SaveKnowledgeBundle(context.Background(), k, []domain.KnowledgeChunk{ch}, nil, "acl-isolation-test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", id, err)
	}
}

func aclDoGet(t *testing.T, client *http.Client, url, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func listKnowledgeFor(t *testing.T, ts *httptest.Server, token string) ([]domain.Knowledge, []byte) {
	t.Helper()
	resp, body := aclDoGet(t, http.DefaultClient, ts.URL+"/api/knowledge", token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/knowledge = %d: %s", resp.StatusCode, body)
	}
	var out struct {
		Items []domain.Knowledge `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode knowledge list: %v (%s)", err, body)
	}
	return out.Items, body
}

func knowledgeIDSet(items []domain.Knowledge) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, k := range items {
		out[k.ID] = true
	}
	return out
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func sameStringSet(got, want []string) bool {
	return reflect.DeepEqual(sortedStrings(got), sortedStrings(want))
}

type aclSearchHit struct {
	KnowledgeID string `json:"knowledge_id"`
	ACLPolicyID string `json:"acl_policy_id"`
}

// mcpSearchKnowledge calls the search_knowledge MCP tool with the given API key
// and returns the parsed results. A successful search with no hits yields an
// empty slice (not an error).
func mcpSearchKnowledge(t *testing.T, ts *httptest.Server, token, query string) []aclSearchHit {
	t.Helper()
	hc := &http.Client{Transport: bearerRoundTripper{base: http.DefaultTransport, token: token}}
	client := mcp.NewClient(&mcp.Implementation{Name: "acl-isolation-test", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "search_knowledge", Arguments: map[string]any{"query": query}})
	if err != nil {
		t.Fatalf("mcp search_knowledge(%q): %v", query, err)
	}
	if res.IsError {
		t.Fatalf("mcp search_knowledge(%q) returned tool error: %+v", query, res.Content)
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
			return out.Results
		}
	}
	t.Fatalf("mcp search_knowledge(%q): no search response in %+v", query, res.Content)
	return nil
}

func hasSearchHit(hits []aclSearchHit, knowledgeID string) bool {
	for _, h := range hits {
		if h.KnowledgeID == knowledgeID {
			return true
		}
	}
	return false
}

// TestACLIsolationAcrossDomains is the end-to-end regression test for the
// cross-ACL read leak: two ACLs both carry the default rd-agent matrix, yet a
// key bound to acl_a must not list, get or MCP-search acl_b knowledge (and
// vice versa). Admin remains global.
func TestACLIsolationAcrossDomains(t *testing.T) {
	f := newACLIsolationFixture(t)

	// Both domains are seeded with the default role matrix; this is why a
	// role-only check used to leak across ACLs.
	for _, dom := range []string{f.aclA, f.aclB} {
		ok, err := f.srv.Auth.Enforce(auth.RoleSubject(auth.RoleRDAgent), dom, "knowledge/*", auth.ActionSearch)
		if err != nil || !ok {
			t.Fatalf("precondition: rd-agent default search must be seeded in %s: ok=%v err=%v", dom, ok, err)
		}
	}

	sharedQuery := "acl isolation record"
	f.seedKnowledge(t, "kn_iso_a", f.aclA, "Alpha isolation record", sharedQuery+" alphaonlytoken owned by acl alpha")
	f.seedKnowledge(t, "kn_iso_b", f.aclB, "Beta isolation record", sharedQuery+" betaonlytoken owned by acl beta")

	// ---- HTTP list: each key sees only its own ACL's knowledge ----
	itemsA, body := listKnowledgeFor(t, f.ts, f.keyA)
	if len(itemsA) != 1 || itemsA[0].ID != "kn_iso_a" {
		t.Fatalf("key A list = %+v (body %s), want only kn_iso_a", itemsA, body)
	}
	if itemsA[0].ACLPolicyID != f.aclA {
		t.Fatalf("key A list returned ACL %q, want %q", itemsA[0].ACLPolicyID, f.aclA)
	}
	itemsB, body := listKnowledgeFor(t, f.ts, f.keyB)
	if len(itemsB) != 1 || itemsB[0].ID != "kn_iso_b" {
		t.Fatalf("key B list = %+v (body %s), want only kn_iso_b", itemsB, body)
	}
	if itemsB[0].ACLPolicyID != f.aclB {
		t.Fatalf("key B list returned ACL %q, want %q", itemsB[0].ACLPolicyID, f.aclB)
	}
	adminItems, body := listKnowledgeFor(t, f.ts, f.adminKey)
	adminSet := knowledgeIDSet(adminItems)
	if !adminSet["kn_iso_a"] || !adminSet["kn_iso_b"] || len(adminItems) != 2 {
		t.Fatalf("admin list = %+v (body %s), want both kn_iso_a and kn_iso_b", adminItems, body)
	}

	// ---- HTTP detail: cross-ACL get is forbidden, own get works ----
	if resp, body := aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/kn_iso_b", f.keyA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("key A GET ACL B knowledge = %d: %s, want 403", resp.StatusCode, body)
	} else if !strings.Contains(string(body), "E4031") {
		t.Fatalf("key A GET ACL B knowledge error body = %s, want E4031", body)
	}
	if resp, body := aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/kn_iso_a", f.keyA); resp.StatusCode != http.StatusOK {
		t.Fatalf("key A GET own knowledge = %d: %s, want 200", resp.StatusCode, body)
	} else {
		var out struct {
			Knowledge domain.Knowledge `json:"knowledge"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.Knowledge.ID != "kn_iso_a" {
			t.Fatalf("key A GET own knowledge body = %s (%v)", body, err)
		}
	}
	if resp, body := aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/kn_iso_a", f.keyB); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("key B GET ACL A knowledge = %d: %s, want 403", resp.StatusCode, body)
	}
	if resp, body := aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/kn_iso_b", f.keyB); resp.StatusCode != http.StatusOK {
		t.Fatalf("key B GET own knowledge = %d: %s, want 200", resp.StatusCode, body)
	}
	// Admin remains global: it can read detail in either ACL.
	if resp, body := aclDoGet(t, http.DefaultClient, f.ts.URL+"/api/knowledge/kn_iso_b", f.adminKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("admin GET knowledge = %d: %s, want 200", resp.StatusCode, body)
	}

	// ---- MCP knowledge search: cross-ACL hits never leak into results ----
	// Query matches both ACLs' chunks; each non-admin key must only receive
	// results from its own ACL.
	hitsA := mcpSearchKnowledge(t, f.ts, f.keyA, sharedQuery)
	if !hasSearchHit(hitsA, "kn_iso_a") {
		t.Fatalf("key A MCP search missing own knowledge kn_iso_a: %+v", hitsA)
	}
	if hasSearchHit(hitsA, "kn_iso_b") {
		t.Fatalf("key A MCP search leaked ACL B knowledge kn_iso_b: %+v", hitsA)
	}
	for _, h := range hitsA {
		if h.ACLPolicyID != f.aclA {
			t.Fatalf("key A MCP search returned cross-ACL hit %+v (want ACL %s)", h, f.aclA)
		}
	}
	// A query naming only the other ACL's content must also stay isolated.
	hitsAOther := mcpSearchKnowledge(t, f.ts, f.keyA, "betaonlytoken")
	for _, h := range hitsAOther {
		if h.KnowledgeID == "kn_iso_b" || h.ACLPolicyID != f.aclA {
			t.Fatalf("key A MCP search for ACL B content leaked: %+v", h)
		}
	}

	hitsB := mcpSearchKnowledge(t, f.ts, f.keyB, sharedQuery)
	if !hasSearchHit(hitsB, "kn_iso_b") {
		t.Fatalf("key B MCP search missing own knowledge kn_iso_b: %+v", hitsB)
	}
	if hasSearchHit(hitsB, "kn_iso_a") {
		t.Fatalf("key B MCP search leaked ACL A knowledge kn_iso_a: %+v", hitsB)
	}
	for _, h := range hitsB {
		if h.ACLPolicyID != f.aclB {
			t.Fatalf("key B MCP search returned cross-ACL hit %+v (want ACL %s)", h, f.aclB)
		}
	}

	// Admin remains global: its MCP search sees knowledge from both ACLs.
	adminHits := mcpSearchKnowledge(t, f.ts, f.adminKey, sharedQuery)
	if !hasSearchHit(adminHits, "kn_iso_a") || !hasSearchHit(adminHits, "kn_iso_b") {
		t.Fatalf("admin MCP search = %+v, want both kn_iso_a and kn_iso_b", adminHits)
	}
}

// TestAllowedACLIDsFailClosed covers the server-side allowed-ACL projection:
// a non-admin key only gets its own ACL, an unauthorized/empty ACL yields an
// empty list (no own-ACL fallback), and admin keeps every ACL.
func TestAllowedACLIDsFailClosed(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()

	acls, err := f.st.ListACLs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allIDs := make([]string, 0, len(acls))
	for _, a := range acls {
		allIDs = append(allIDs, a.ID)
	}
	if len(allIDs) != 3 {
		t.Fatalf("fixture ACLs = %v, want default + acl_a + acl_b", allIDs)
	}

	// Authorized rd-agent keys get exactly their own ACL, not the other
	// domain that shares the same default role matrix.
	pA := auth.PrincipalFromAPIKey(f.keyAItem)
	if pA.Role != auth.RoleRDAgent || pA.ACLPolicyID != f.aclA {
		t.Fatalf("key A principal = %+v, want rd-agent bound to %s", pA, f.aclA)
	}
	if got := f.srv.allowedACLIDs(pA); !reflect.DeepEqual(got, []string{f.aclA}) {
		t.Fatalf("allowedACLIDs(key A) = %v, want [%s] only", got, f.aclA)
	}
	pB := auth.PrincipalFromAPIKey(f.keyBItem)
	if got := f.srv.allowedACLIDs(pB); !reflect.DeepEqual(got, []string{f.aclB}) {
		t.Fatalf("allowedACLIDs(key B) = %v, want [%s] only", got, f.aclB)
	}

	// The enforcer itself projects only the own ACL even when handed every ACL.
	if got, err := f.srv.Auth.AllowedDomains(pA, "knowledge/*", []string{auth.ActionSearch, auth.ActionRead}, allIDs); err != nil {
		t.Fatalf("AllowedDomains: %v", err)
	} else if want := []string{f.aclA}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(acl_a-bound rd-agent, all ACLs) = %v, want %v", got, want)
	}

	// Admin keeps every ACL (global), with or without an ACL binding.
	adminWithACL := auth.PrincipalFromAPIKey(domain.APIKey{ID: "key_admin_with_acl", Name: "admin", Role: auth.RoleAdmin, ACLPolicyID: f.aclA, Status: "active"})
	adminGlobal := auth.Principal{Kind: auth.ActorTypeAPIKey, ID: "key_admin_global", Role: auth.RoleAdmin, Status: auth.KeyStatusActive}
	for _, admin := range []auth.Principal{adminWithACL, adminGlobal} {
		if got := f.srv.allowedACLIDs(admin); !sameStringSet(got, allIDs) {
			t.Fatalf("allowedACLIDs(admin %s) = %v, want all %v", admin.ID, got, allIDs)
		}
		if got, err := f.srv.Auth.AllowedDomains(admin, "knowledge/*", []string{auth.ActionRead}, allIDs); err != nil {
			t.Fatalf("AllowedDomains(admin): %v", err)
		} else if !reflect.DeepEqual(got, allIDs) {
			t.Fatalf("AllowedDomains(admin) = %v, want all %v", got, allIDs)
		}
	}

	// Fail closed: empty ACL binding, an ACL not present in the ACL table, an
	// unknown role, or scopes that deny knowledge search/read must all yield an
	// empty list -- never a fallback to the key's ACLPolicyID.
	failClosed := []struct {
		name string
		p    auth.Principal
	}{
		{"empty ACL binding", auth.Principal{Kind: auth.ActorTypeAPIKey, ID: "key_empty_acl", Role: auth.RoleRDAgent, Status: auth.KeyStatusActive}},
		{"blank ACL binding", auth.Principal{Kind: auth.ActorTypeAPIKey, ID: "key_blank_acl", Role: auth.RoleRDAgent, ACLPolicyID: "   ", Status: auth.KeyStatusActive}},
		{"ACL not in ACL table", auth.PrincipalFromAPIKey(domain.APIKey{ID: "key_orphan", Name: "orphan", Role: auth.RoleRDAgent, ACLPolicyID: "acl_missing", Status: "active"})},
		{"unknown role", auth.Principal{Kind: auth.ActorTypeAPIKey, ID: "key_ghost", Role: "ghost", ACLPolicyID: f.aclA, Status: auth.KeyStatusActive}},
		{"scopes deny knowledge search/read", auth.PrincipalFromAPIKey(domain.APIKey{ID: "key_publish_only", Name: "publish-only", Role: auth.RoleRDAgent, ACLPolicyID: f.aclA, Status: "active", Scopes: []string{"commit_knowledge"}})},
	}
	for _, tc := range failClosed {
		t.Run("fail closed/"+tc.name, func(t *testing.T) {
			if got := f.srv.allowedACLIDs(tc.p); len(got) != 0 {
				t.Fatalf("allowedACLIDs(%s) = %v, want empty", tc.name, got)
			}
		})
	}

	// The search/read permission gate must also fail closed: a stale binding
	// whose Casbin rules still exist but whose ACL row is missing yields an
	// empty allowed-ACL projection and must not pass an empty filter to search.
	if _, err := f.srv.Auth.AddPolicy(auth.Allow(auth.RoleSubject(auth.RoleRDAgent), "acl_ghost", "knowledge/*", auth.ActionSearch)); err != nil {
		t.Fatalf("AddPolicy(ghost allow): %v", err)
	}
	ghostACL := auth.PrincipalFromAPIKey(domain.APIKey{ID: "key_ghost_acl", Name: "ghost-acl", Role: auth.RoleRDAgent, ACLPolicyID: "acl_ghost", Status: "active"})
	if ok, err := f.srv.Auth.Allowed(ghostACL, "acl_ghost", "knowledge/*", auth.ActionSearch, "search_knowledge"); err != nil || !ok {
		t.Fatalf("precondition: Casbin role allow in orphan domain: ok=%v err=%v", ok, err)
	}
	if got := f.srv.allowedACLIDs(ghostACL); len(got) != 0 {
		t.Fatalf("allowedACLIDs(orphan domain) = %v, want empty", got)
	}
	if f.srv.can(ghostACL, "knowledge/*", auth.ActionSearch, "search_knowledge") {
		t.Fatal("can(search) must be false when no authorized ACL domain exists")
	}
	if f.srv.can(ghostACL, "knowledge/*", auth.ActionRead, "") {
		t.Fatal("can(read) must be false when no authorized ACL domain exists")
	}
	if !f.srv.can(pA, "knowledge/*", auth.ActionSearch, "search_knowledge") {
		t.Fatal("can(search) must be true for an authorized key in its own ACL")
	}

	// An explicit deny on knowledge search/read in the key's own ACL removes it
	// from the projection (the other, equally seeded domain stays inaccessible).
	for _, act := range []string{auth.ActionSearch, auth.ActionRead} {
		if _, err := f.srv.Auth.AddPolicy(auth.Deny(auth.RoleSubject(auth.RoleRDAgent), f.aclA, "knowledge/*", act)); err != nil {
			t.Fatalf("AddPolicy(deny %s): %v", act, err)
		}
	}
	denied := auth.PrincipalFromAPIKey(domain.APIKey{ID: "key_denied", Name: "denied", Role: auth.RoleRDAgent, ACLPolicyID: f.aclA, Status: "active"})
	if got := f.srv.allowedACLIDs(denied); len(got) != 0 {
		t.Fatalf("allowedACLIDs(denied own ACL) = %v, want empty", got)
	}
}
