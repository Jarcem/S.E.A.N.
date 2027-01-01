package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"reflect"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
)

func adminScopedRequest(t *testing.T, client *http.Client, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body for %s %s: %v", method, url, err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func createScopedAdminKey(t *testing.T, f *aclIsolationFixture, name string, scopes []string) string {
	t.Helper()
	token, _ := createScopedAPIKey(t, f, name, auth.RoleAdmin, f.aclA, scopes)
	return token
}

func requireScopePassed(t *testing.T, label string, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || strings.Contains(string(body), "E4031") {
		t.Fatalf("%s was rejected by the authorization gate (%d): %s", label, resp.StatusCode, body)
	}
}

// TestAdminScopeDeniedForNarrowAdminKeys verifies that a narrow-scope admin
// key cannot use admin, config, audit, review, wiki, backup or maintenance
// endpoints, while /api/admin/me remains available as an identity-only route.
func TestAdminScopeDeniedForNarrowAdminKeys(t *testing.T) {
	f := newACLIsolationFixture(t)

	type probe struct {
		method string
		path   string
		body   any
	}
	allDenied := []probe{
		// IAM: iam/* + manage.
		{"GET", "/api/admin/api-keys", nil},
		{"POST", "/api/admin/api-keys", map[string]any{}},
		{"POST", "/api/admin/api-keys/key_missing/revoke", map[string]any{}},
		{"PATCH", "/api/admin/api-keys/key_missing", map[string]any{}},
		{"GET", "/api/admin/role-bindings", nil},
		{"POST", "/api/admin/role-bindings", map[string]any{}},
		{"DELETE", "/api/admin/role-bindings/rb_missing", nil},
		{"GET", "/api/admin/acl-policies", nil},
		{"POST", "/api/admin/acl-policies", map[string]any{"name": "narrow-denied-acl"}},
		// Config reads: config/* + read; writes: config/* + config.
		{"GET", "/api/config/storage", nil},
		{"POST", "/api/config/storage", map[string]any{}},
		{"GET", "/api/config/models", nil},
		{"POST", "/api/config/models", map[string]any{}},
		{"GET", "/api/config/governance", nil},
		{"POST", "/api/config/governance", map[string]any{}},
		{"GET", "/api/config/experiment", nil},
		{"POST", "/api/config/experiment", map[string]any{}},
		{"GET", "/api/config/distill-consistency", nil},
		{"POST", "/api/config/distill-consistency", map[string]any{}},
		{"GET", "/api/config/taxonomy-replan", nil},
		{"POST", "/api/config/taxonomy-replan", map[string]any{}},
		{"GET", "/api/config/operations", nil},
		{"POST", "/api/config/operations", map[string]any{}},
		{"GET", "/api/config/wiki-plans", nil},
		{"POST", "/api/config/wiki-plans", map[string]any{}},
		{"DELETE", "/api/config/wiki-plans/general", nil},
		{"GET", "/api/config/mvp", nil},
		{"POST", "/api/config/mvp", map[string]any{}},
		{"GET", "/api/config/activation", nil},
		{"POST", "/api/config/activation", map[string]any{}},
		// Audit: audit/* + read.
		{"GET", "/api/audit", nil},
		// Knowledge reads: knowledge/* + read.
		{"GET", "/api/review/tickets", nil},
		{"GET", "/api/activation/traces", nil},
		{"GET", "/api/admin/monitor", nil},
		{"GET", "/api/admin/wiki", nil},
		{"GET", "/api/admin/wiki/kn_missing", nil},
		{"GET", "/api/admin/wiki/drafts", nil},
		{"GET", "/api/admin/activation/weights", nil},
		{"GET", "/api/admin/conflicts", nil},
		{"GET", "/api/admin/knowledge/kn_missing/classification", nil},
		// Knowledge edits: knowledge/* + publish.
		{"DELETE", "/api/admin/knowledge/kn_missing", nil},
		{"POST", "/api/knowledge/kn_missing", map[string]any{}},
		{"PATCH", "/api/admin/knowledge/kn_missing", map[string]any{}},
		{"POST", "/api/admin/knowledge/kn_missing/rollback", map[string]any{"version": 1}},
		{"GET", "/api/admin/knowledge/kn_missing/versions", nil},
		{"POST", "/api/admin/wiki/kn_missing/edit", map[string]any{}},
		{"POST", "/api/admin/wiki/kn_missing/rollback", map[string]any{}},
		{"POST", "/api/admin/wiki/drafts/wd_missing/apply", map[string]any{}},
		{"POST", "/api/admin/knowledge/kn_missing/classification/replan", map[string]any{}},
		{"PATCH", "/api/admin/knowledge/kn_missing/classification", map[string]any{}},
		// Review decisions: knowledge/* + approve.
		{"POST", "/api/review/tickets/t_missing/approve", map[string]any{}},
		{"POST", "/api/review/tickets/t_missing/reject", map[string]any{}},
		{"POST", "/api/admin/conflicts/c_missing/resolve", map[string]any{}},
		// Maintenance: system/* + maintain.
		{"POST", "/api/admin/backup", map[string]any{}},
		{"POST", "/api/admin/monitor/reset", map[string]any{}},
		{"POST", "/api/admin/wiki/reconcile", map[string]any{}},
		{"POST", "/api/admin/activation/weights/import", map[string]any{"schema_version": 1}},
	}

	narrowKeys := []struct {
		name   string
		scopes []string
		probes []probe
	}{
		{"search_knowledge", []string{"search_knowledge"}, allDenied},
		// The "only propose/search" example must not reach any admin route.
		{"propose+search", []string{"propose", "search"}, []probe{
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"GET", "/api/config/storage", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"POST", "/api/admin/wiki/kn_missing/edit", map[string]any{}},
			{"POST", "/api/admin/knowledge/kn_missing/classification/replan", map[string]any{}},
			{"POST", "/api/admin/backup", map[string]any{}},
			{"GET", "/api/admin/monitor", nil},
		}},
	}

	for _, nk := range narrowKeys {
		token := createScopedAdminKey(t, f, "narrow-admin-"+nk.name, nk.scopes)
		t.Run(nk.name+"/me identity-only", func(t *testing.T) {
			resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/me", token, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/admin/me with narrow admin scopes %v = %d: %s, want 200", nk.scopes, resp.StatusCode, body)
			}
		})
		for _, p := range nk.probes {
			t.Run(nk.name+"/"+p.method+" "+p.path, func(t *testing.T) {
				resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, token, p.body)
				requireForbiddenE4031(t, nk.name+" "+p.method+" "+p.path, resp, body)
			})
		}
	}
}

// TestAdminScopeAllowsMatchingOperations verifies the route-aware scope
// mapping for correctly scoped admin keys, wildcard/empty-scope admins, and
// that unrelated privileges remain denied.
func TestAdminScopeAllowsMatchingOperations(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_scope_a", f.aclA, "Scope admin record", "scope admin content")

	t.Run("wildcard bootstrap and empty scopes remain unrestricted", func(t *testing.T) {
		for _, path := range []string{
			"/api/admin/api-keys", "/api/audit", "/api/config/storage",
			"/api/admin/monitor", "/api/admin/wiki",
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+path, f.adminKey, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("bootstrap admin GET %s = %d: %s, want 200", path, resp.StatusCode, body)
			}
		}
		resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/backup", f.adminKey, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bootstrap admin POST /api/admin/backup = %d: %s, want 200", resp.StatusCode, body)
		}

		wildcard := createScopedAdminKey(t, f, "admin-wildcard", []string{"*"})
		resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", wildcard, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("wildcard-scope admin GET /api/admin/api-keys = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/storage", wildcard, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("wildcard-scope admin POST /api/config/storage = %d: %s, want 200", resp.StatusCode, body)
		}

		// Empty/nil scopes in an existing api_key row are also unrestricted.
		raw, err := auth.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		hash, err := auth.HashAPIKey(raw.Raw)
		if err != nil {
			t.Fatal(err)
		}
		empty := domain.APIKey{
			ID: domain.NewID("key"), KeyHash: hash, Name: "admin-empty-scopes",
			Owner: "system", Role: auth.RoleAdmin, ACLPolicyID: f.aclA,
			Status: "active", Scopes: nil, CreatedAt: domain.Now(),
		}
		if err := f.st.InsertAPIKey(context.Background(), empty); err != nil {
			t.Fatalf("insert empty-scope admin key: %v", err)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", raw.Raw, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("empty-scope admin GET /api/admin/api-keys = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/audit", raw.Raw, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("empty-scope admin GET /api/audit = %d: %s, want 200", resp.StatusCode, body)
		}
	})

	t.Run("iam scopes", func(t *testing.T) {
		iamManage := createScopedAdminKey(t, f, "admin-iam-manage", []string{"iam:manage"})
		for _, path := range []string{"/api/admin/api-keys", "/api/admin/acl-policies", "/api/admin/role-bindings"} {
			resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+path, iamManage, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("iam:manage admin GET %s = %d: %s, want 200", path, resp.StatusCode, body)
			}
		}
		resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/acl-policies", iamManage, map[string]any{"name": "scope-iam-acl"})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("iam:manage admin POST /api/admin/acl-policies = %d: %s, want 201", resp.StatusCode, body)
		}
		// New role-binding and key-role routes are inside the IAM scope: the
		// scope gate passes and missing resources surface as handler-level 404s.
		resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/role-bindings/rb_missing", iamManage, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("iam:manage admin DELETE missing role-binding = %d: %s, want 404", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/api-keys/key_missing", iamManage, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("iam:manage admin PATCH missing key = %d: %s, want 404", resp.StatusCode, body)
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/audit", nil},
			{"GET", "/api/config/storage", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"GET", "/api/admin/monitor", nil},
			{"POST", "/api/admin/wiki/kn_scope_a/edit", map[string]any{}},
			{"POST", "/api/admin/backup", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, iamManage, p.body)
			requireForbiddenE4031(t, "iam:manage admin "+p.method+" "+p.path, resp, body)
		}

		manageBare := createScopedAdminKey(t, f, "admin-manage-bare", []string{"manage"})
		resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", manageBare, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bare manage admin GET /api/admin/api-keys = %d: %s, want 200", resp.StatusCode, body)
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/audit", nil},
			{"GET", "/api/config/storage", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"GET", "/api/admin/monitor", nil},
			{"POST", "/api/admin/backup", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, manageBare, p.body)
			requireForbiddenE4031(t, "bare manage admin "+p.method+" "+p.path, resp, body)
		}
	})

	t.Run("config scopes", func(t *testing.T) {
		configWrite := createScopedAdminKey(t, f, "admin-config-write", []string{"config"})
		resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/storage", configWrite, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("config-scope admin POST /api/config/storage = %d: %s, want 200", resp.StatusCode, body)
		}
		// Action "config" alone is a write grant; config reads need read.
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/config/storage", nil},
			{"GET", "/api/config/mvp", nil},
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"POST", "/api/admin/backup", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, configWrite, p.body)
			requireForbiddenE4031(t, "config-scope admin "+p.method+" "+p.path, resp, body)
		}

		configRead := createScopedAdminKey(t, f, "admin-config-read", []string{"config:read"})
		for _, path := range []string{"/api/config/storage", "/api/config/models", "/api/config/mvp", "/api/config/activation"} {
			resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+path, configRead, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("config:read admin GET %s = %d: %s, want 200", path, resp.StatusCode, body)
			}
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/api/config/storage", map[string]any{}},
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"GET", "/api/admin/monitor", nil},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, configRead, p.body)
			requireForbiddenE4031(t, "config:read admin "+p.method+" "+p.path, resp, body)
		}
	})

	t.Run("knowledge read scopes", func(t *testing.T) {
		readKey := createScopedAdminKey(t, f, "admin-knowledge-read", []string{"knowledge:read"})
		for _, path := range []string{
			"/api/admin/monitor",
			"/api/review/tickets",
			"/api/admin/conflicts",
			"/api/admin/wiki",
			"/api/admin/wiki/drafts",
			"/api/activation/traces",
			"/api/admin/activation/weights",
			"/api/admin/knowledge/kn_scope_a/classification",
			"/api/admin/knowledge/kn_scope_a/versions",
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+path, readKey, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("knowledge:read admin GET %s = %d: %s, want 200", path, resp.StatusCode, body)
			}
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"GET", "/api/config/storage", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"GET", "/api/config/mvp", nil},
			{"POST", "/api/admin/backup", map[string]any{}},
			{"POST", "/api/admin/wiki/kn_scope_a/edit", map[string]any{}},
			{"POST", "/api/admin/knowledge/kn_scope_a/rollback", map[string]any{"version": 1}},
			{"POST", "/api/review/tickets/t_missing/approve", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, readKey, p.body)
			requireForbiddenE4031(t, "knowledge:read admin "+p.method+" "+p.path, resp, body)
		}
	})

	t.Run("knowledge publish scopes", func(t *testing.T) {
		publishKey := createScopedAdminKey(t, f, "admin-knowledge-publish", []string{"knowledge:publish"})
		// Scope gate passes; the handlers then report missing/invalid input
		// (404/400) rather than 403.
		resp, body := adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/knowledge/kn_missing", publishKey, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("knowledge:publish admin PATCH missing knowledge = %d: %s, want 404", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/knowledge/kn_missing", publishKey, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("knowledge:publish admin DELETE missing knowledge = %d: %s, want 404", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/kn_missing/edit", publishKey, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("knowledge:publish admin wiki edit missing node = %d: %s, want 404", resp.StatusCode, body)
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			// A non-object body makes readJSON reject with 400 after the
			// scope gate has already passed, avoiding a real edit.
			{"POST", "/api/knowledge/kn_scope_a", []any{}},
			{"POST", "/api/admin/wiki/kn_scope_a/rollback", map[string]any{}},
			{"POST", "/api/admin/knowledge/kn_scope_a/rollback", map[string]any{}},
			{"POST", "/api/admin/wiki/drafts/wd_missing/apply", map[string]any{}},
			{"POST", "/api/admin/knowledge/kn_scope_a/classification/replan", map[string]any{}},
			{"PATCH", "/api/admin/knowledge/kn_scope_a/classification", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, publishKey, p.body)
			requireScopePassed(t, "knowledge:publish admin "+p.method+" "+p.path, resp, body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("knowledge:publish admin %s %s = %d: %s, want handler-level 400", p.method, p.path, resp.StatusCode, body)
			}
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/admin/monitor", nil},
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"POST", "/api/admin/backup", map[string]any{}},
			{"GET", "/api/admin/knowledge/kn_scope_a/versions", nil},
			{"POST", "/api/review/tickets/t_missing/approve", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, publishKey, p.body)
			requireForbiddenE4031(t, "knowledge:publish admin "+p.method+" "+p.path, resp, body)
		}
	})

	t.Run("knowledge approve scopes", func(t *testing.T) {
		approveKey := createScopedAdminKey(t, f, "admin-knowledge-approve", []string{"knowledge:approve"})
		resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/review/tickets/t_missing/approve", approveKey, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("knowledge:approve admin approve missing ticket = %d: %s, want 404", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/review/tickets/t_missing/reject", approveKey, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("knowledge:approve admin reject missing ticket = %d: %s, want 404", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/conflicts/c_missing/resolve", approveKey, map[string]any{})
		requireScopePassed(t, "knowledge:approve admin resolve missing conflict", resp, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("knowledge:approve admin resolve missing conflict = %d: %s, want handler-level 400", resp.StatusCode, body)
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/admin/monitor", nil},
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"POST", "/api/admin/wiki/kn_missing/edit", map[string]any{}},
			{"POST", "/api/admin/backup", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, approveKey, p.body)
			requireForbiddenE4031(t, "knowledge:approve admin "+p.method+" "+p.path, resp, body)
		}
	})

	t.Run("system maintain scopes", func(t *testing.T) {
		maintainKey := createScopedAdminKey(t, f, "admin-system-maintain", []string{"system:maintain"})
		resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/backup", maintainKey, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("system:maintain admin POST /api/admin/backup = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/reconcile", maintainKey, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("system:maintain admin POST /api/admin/wiki/reconcile = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/activation/weights/import", maintainKey, map[string]any{"schema_version": 1})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("system:maintain admin POST /api/admin/activation/weights/import = %d: %s, want 200", resp.StatusCode, body)
		}
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/monitor/reset", maintainKey, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("system:maintain admin POST /api/admin/monitor/reset = %d: %s, want 200", resp.StatusCode, body)
		}
		for _, p := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/admin/monitor", nil},
			{"GET", "/api/admin/activation/weights", nil},
			{"GET", "/api/admin/api-keys", nil},
			{"GET", "/api/audit", nil},
			{"GET", "/api/config/storage", nil},
			{"POST", "/api/config/storage", map[string]any{}},
			{"POST", "/api/admin/wiki/kn_missing/edit", map[string]any{}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, p.method, f.ts.URL+p.path, maintainKey, p.body)
			requireForbiddenE4031(t, "system:maintain admin "+p.method+" "+p.path, resp, body)
		}
	})
}

// TestAdminSessionInheritsKeyScopes verifies that a session created by an
// admin key carries that key's scope whitelist and that the cookie-authenticated
// principal is subject to the same route scope checks.
func TestAdminSessionInheritsKeyScopes(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_scope_a", f.aclA, "Scope session record", "scope session content")

	narrow := createScopedAdminKey(t, f, "admin-session-read", []string{"knowledge:read"})
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, body := postJSON(t, client, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": narrow})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("narrow admin session login = %d: %s, want 200", resp.StatusCode, body)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			cookie = c
			break
		}
	}
	if cookie == nil {
		t.Fatal("narrow admin login did not set a session cookie")
	}
	sess, ok := f.srv.Sessions.Get(cookie.Value)
	if !ok {
		t.Fatal("session was not stored")
	}
	if want := auth.NewScopeSet([]string{"knowledge:read"}); !reflect.DeepEqual(sess.Principal.Scopes, want) {
		t.Fatalf("session principal scopes = %v, want %v", sess.Principal.Scopes, want)
	}

	for _, p := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/admin/me", http.StatusOK},
		{"GET", "/api/admin/monitor", http.StatusOK},
		{"GET", "/api/review/tickets", http.StatusOK},
		{"GET", "/api/admin/api-keys", http.StatusForbidden},
		{"GET", "/api/audit", http.StatusForbidden},
		{"GET", "/api/config/storage", http.StatusForbidden},
		{"POST", "/api/config/storage", http.StatusForbidden},
		{"POST", "/api/admin/backup", http.StatusForbidden},
		{"POST", "/api/admin/wiki/kn_scope_a/edit", http.StatusForbidden},
	} {
		var reqBody any
		if p.method != "GET" {
			reqBody = map[string]any{}
		}
		resp, body := adminScopedRequest(t, client, p.method, f.ts.URL+p.path, "", reqBody)
		if resp.StatusCode != p.want {
			t.Fatalf("narrow admin session %s %s = %d: %s, want %d", p.method, p.path, resp.StatusCode, body, p.want)
		}
		if p.want == http.StatusForbidden && !strings.Contains(string(body), "E4031") {
			t.Fatalf("narrow admin session %s %s error body = %s, want E4031", p.method, p.path, body)
		}
	}

	// A bootstrap/wildcard admin session still reaches every admin route.
	wideJar, _ := cookiejar.New(nil)
	wideClient := &http.Client{Jar: wideJar}
	resp, body = postJSON(t, wideClient, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": f.adminKey})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap admin session login = %d: %s, want 200", resp.StatusCode, body)
	}
	for _, path := range []string{"/api/admin/api-keys", "/api/audit", "/api/config/storage", "/api/admin/monitor"} {
		resp, body := adminScopedRequest(t, wideClient, "GET", f.ts.URL+path, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bootstrap admin session GET %s = %d: %s, want 200", path, resp.StatusCode, body)
		}
	}
}
