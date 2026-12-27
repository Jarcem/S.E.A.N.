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
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

type roleBindingEnvelope struct {
	Binding     domain.RoleBinding `json:"binding"`
	Item        domain.RoleBinding `json:"item"`
	ID          string             `json:"id"`
	Subject     string             `json:"subject"`
	Role        string             `json:"role"`
	ACLPolicyID string             `json:"acl_policy_id"`
	Created     bool               `json:"created"`
	Updated     bool               `json:"updated"`
}

func doRoleBindingRequest(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	return adminScopedRequest(t, http.DefaultClient, method, url, token, body)
}

func mustCreateRoleBinding(t *testing.T, f *aclIsolationFixture, body any) roleBindingEnvelope {
	t.Helper()
	resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/role-bindings = %d: %s, want 200", resp.StatusCode, raw)
	}
	var env roleBindingEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode role binding envelope: %v (%s)", err, raw)
	}
	if env.Binding.ID == "" || env.Item.ID != env.Binding.ID || env.ID != env.Binding.ID {
		t.Fatalf("role binding response missing id fields: %s", raw)
	}
	if env.Subject != env.Binding.Subject || env.Role != env.Binding.Role || env.ACLPolicyID != env.Binding.ACLPolicyID {
		t.Fatalf("role binding response flattened fields disagree with binding: %s", raw)
	}
	return env
}

func mustDeleteRoleBinding(t *testing.T, f *aclIsolationFixture, id string) {
	t.Helper()
	resp, raw := doRoleBindingRequest(t, "DELETE", f.ts.URL+"/api/admin/role-bindings/"+id, f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/admin/role-bindings/%s = %d: %s, want 200", id, resp.StatusCode, raw)
	}
}

func listRoleBindingsAPI(t *testing.T, baseURL, token string) []domain.RoleBinding {
	t.Helper()
	resp, raw := doRoleBindingRequest(t, "GET", baseURL+"/api/admin/role-bindings", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/role-bindings = %d: %s, want 200", resp.StatusCode, raw)
	}
	var out struct {
		Items []domain.RoleBinding `json:"items"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode role binding list: %v (%s)", err, raw)
	}
	return out.Items
}

func auditEventsFor(t *testing.T, f *aclIsolationFixture, action, resourceID string) []domain.AuditEvent {
	t.Helper()
	events, err := f.st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	var out []domain.AuditEvent
	for _, e := range events {
		if e.Action == action && e.ResourceID == resourceID {
			out = append(out, e)
		}
	}
	return out
}

func enforcerHasBinding(f *aclIsolationFixture, subject, role, aclID string) bool {
	want := auth.NormalizeDomain(aclID)
	for _, b := range f.srv.Auth.RoleBindings() {
		if b.Subject == subject && b.Role == role && auth.NormalizeDomain(b.ACLPolicyID) == want {
			return true
		}
	}
	return false
}

// TestAdminRoleBindingCRUD exercises GET/POST/DELETE /api/admin/role-bindings:
// upsert normalization, idempotency, update, validation errors, enforcer sync
// and audit events.
func TestAdminRoleBindingCRUD(t *testing.T) {
	f := newACLIsolationFixture(t)
	keySubject := "key:" + f.keyAItem.ID

	env := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    f.keyAItem.ID,
		"role":          auth.RoleReviewer,
		"acl_policy_id": f.aclB,
	})
	b := env.Binding
	if !strings.HasPrefix(b.ID, "rb_") {
		t.Fatalf("role binding id = %q, want rb_ prefix", b.ID)
	}
	if b.Subject != keySubject || b.Role != auth.RoleReviewer || b.ACLPolicyID != f.aclB {
		t.Fatalf("created binding = %+v", b)
	}
	if !env.Created || env.Updated {
		t.Fatalf("created flags = created:%v updated:%v, want true/false", env.Created, env.Updated)
	}
	if !enforcerHasBinding(f, keySubject, auth.RoleReviewer, f.aclB) {
		t.Fatalf("enforcer missing binding %s/%s@%s: %+v", keySubject, auth.RoleReviewer, f.aclB, f.srv.Auth.RoleBindings())
	}

	items := listRoleBindingsAPI(t, f.ts.URL, f.adminKey)
	if len(items) != 1 || items[0] != b {
		t.Fatalf("GET role-bindings = %+v, want [%+v]", items, b)
	}

	// An idempotent upsert of the same triple (bare subject, role: prefix) keeps
	// the same id and is reported as an update.
	dup := mustCreateRoleBinding(t, f, map[string]any{
		"subject":       f.keyAItem.ID,
		"role":          "role:" + auth.RoleReviewer,
		"acl_policy_id": f.aclB,
	})
	if dup.Binding.ID != b.ID || dup.Binding.Subject != keySubject {
		t.Fatalf("duplicate upsert = %+v, want same id %s", dup.Binding, b.ID)
	}
	if dup.Created || !dup.Updated {
		t.Fatalf("duplicate flags = created:%v updated:%v, want false/true", dup.Created, dup.Updated)
	}

	// Update by id: change role and make the binding global with "*".
	updated := mustCreateRoleBinding(t, f, map[string]any{
		"id":            b.ID,
		"role":          auth.RoleWebUser,
		"acl_policy_id": "*",
	})
	if updated.Binding.ID != b.ID || updated.Binding.Role != auth.RoleWebUser || updated.Binding.ACLPolicyID != "" {
		t.Fatalf("updated binding = %+v, want same id, web-user, global", updated.Binding)
	}
	if !enforcerHasBinding(f, keySubject, auth.RoleWebUser, "") {
		t.Fatalf("enforcer not updated to global web-user: %+v", f.srv.Auth.RoleBindings())
	}
	if enforcerHasBinding(f, keySubject, auth.RoleReviewer, f.aclB) {
		t.Fatalf("old reviewer binding still present in enforcer: %+v", f.srv.Auth.RoleBindings())
	}

	// Update by id with only acl_policy_id keeps subject and role; omitted ACL
	// keeps the stored global ACL. Set it back to aclB.
	back := mustCreateRoleBinding(t, f, map[string]any{"id": b.ID, "role": auth.RoleReviewer, "acl_policy_id": f.aclB})
	if back.Binding.Subject != keySubject || back.Binding.Role != auth.RoleReviewer || back.Binding.ACLPolicyID != f.aclB {
		t.Fatalf("re-updated binding = %+v", back.Binding)
	}
	// Only changing role keeps the stored ACL.
	roleOnly := mustCreateRoleBinding(t, f, map[string]any{"id": b.ID, "role": auth.RoleWebUser})
	if roleOnly.Binding.ACLPolicyID != f.aclB || roleOnly.Binding.Role != auth.RoleWebUser {
		t.Fatalf("role-only update = %+v, want web-user@aclB preserved", roleOnly.Binding)
	}

	// Audit: role_binding_change with actor and detail.
	audits := auditEventsFor(t, f, "role_binding_change", b.ID)
	if len(audits) == 0 {
		t.Fatal("no role_binding_change audit event recorded")
	}
	last := audits[0]
	if last.ActorType != string(auth.ActorTypeAPIKey) || last.Actor == "" || last.ResourceType != "role_binding" {
		t.Fatalf("role_binding_change audit = %+v", last)
	}
	if !strings.Contains(last.Detail, "subject="+keySubject) || !strings.Contains(last.Detail, "role="+auth.RoleWebUser) {
		t.Fatalf("role_binding_change audit detail = %q", last.Detail)
	}

	// Validation errors.
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"api_key_id": f.keyAItem.ID, "role": "superuser"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown role = %d: %s, want 400", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"role": auth.RoleReviewer}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing subject = %d: %s, want 400", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"api_key_id": f.keyAItem.ID, "subject": "key:other", "role": auth.RoleReviewer}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("both api_key_id and subject = %d: %s, want 400", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"subject": "svc:worker", "role": auth.RoleReviewer}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed subject = %d: %s, want 400", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"api_key_id": "key_missing", "role": auth.RoleReviewer}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing key = %d: %s, want 404", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"api_key_id": f.keyAItem.ID, "role": auth.RoleReviewer, "acl_policy_id": "acl_missing"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing ACL = %d: %s, want 404", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"id": "rb_missing", "subject": f.keyAItem.ID, "role": auth.RoleReviewer}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("update missing binding = %d: %s, want 404", resp.StatusCode, raw)
	}
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, []any{}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-object body = %d: %s, want 400", resp.StatusCode, raw)
	}
	// Duplicate triple on update is a conflict.
	other := mustCreateRoleBinding(t, f, map[string]any{"api_key_id": f.keyAItem.ID, "role": auth.RoleReviewer, "acl_policy_id": f.aclB})
	if resp, raw := doRoleBindingRequest(t, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{"id": other.Binding.ID, "role": auth.RoleWebUser, "acl_policy_id": f.aclB}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("update to duplicate triple = %d: %s, want 409", resp.StatusCode, raw)
	}

	// DELETE: removes the row, enforcer g rule, and audits role_binding_delete.
	mustDeleteRoleBinding(t, f, b.ID)
	if enforcerHasBinding(f, keySubject, auth.RoleWebUser, f.aclB) {
		t.Fatalf("deleted binding still in enforcer: %+v", f.srv.Auth.RoleBindings())
	}
	items = listRoleBindingsAPI(t, f.ts.URL, f.adminKey)
	if len(items) != 1 || items[0].ID != other.Binding.ID {
		t.Fatalf("role bindings after delete = %+v, want only %s", items, other.Binding.ID)
	}
	if audits := auditEventsFor(t, f, "role_binding_delete", b.ID); len(audits) == 0 || !strings.Contains(audits[0].Detail, "subject="+keySubject) {
		t.Fatalf("role_binding_delete audit = %+v", audits)
	}
	if resp, raw := doRoleBindingRequest(t, "DELETE", f.ts.URL+"/api/admin/role-bindings/"+b.ID, f.adminKey, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing binding = %d: %s, want 404", resp.StatusCode, raw)
	}
}

// TestRoleBindingGrantsCrossACLRead verifies that a binding to another ACL
// actually changes single-object and list authorization immediately, that a
// global binding applies everywhere, and that deleting the binding revokes the
// extra access immediately.
func TestRoleBindingGrantsCrossACLRead(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_rb_a", f.aclA, "Binding alpha record", "binding alpha content")
	f.seedKnowledge(t, "kn_rb_b", f.aclB, "Binding beta record", "binding beta content")

	// Before any binding, acl_a's rd-agent sees only its own ACL.
	items, _ := listKnowledgeFor(t, f.ts, f.keyA)
	if ids := knowledgeIDSet(items); !ids["kn_rb_a"] || ids["kn_rb_b"] {
		t.Fatalf("unbound keyA list = %v, want only kn_rb_a", ids)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_b"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unbound cross-ACL detail = %d: %s, want 403", resp.StatusCode, body)
	}

	// Explicit binding to acl_b: immediate read access, no restart.
	env := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    f.keyAItem.ID,
		"role":          auth.RoleReviewer,
		"acl_policy_id": f.aclB,
	})
	items, _ = listKnowledgeFor(t, f.ts, f.keyA)
	if ids := knowledgeIDSet(items); !ids["kn_rb_a"] || !ids["kn_rb_b"] {
		t.Fatalf("bound keyA list = %v, want kn_rb_a + kn_rb_b", ids)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_b"); resp.StatusCode != http.StatusOK {
		t.Fatalf("bound cross-ACL detail = %d: %s, want 200", resp.StatusCode, body)
	}
	// keyB (acl_b) remains confined to acl_b.
	if resp, body := getKnowledgeDetail(t, f, f.keyB, "kn_rb_a"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("keyB cross-ACL detail = %d: %s, want 403", resp.StatusCode, body)
	}

	// Removing the binding immediately closes acl_b again.
	mustDeleteRoleBinding(t, f, env.Binding.ID)
	items, _ = listKnowledgeFor(t, f.ts, f.keyA)
	if ids := knowledgeIDSet(items); !ids["kn_rb_a"] || ids["kn_rb_b"] {
		t.Fatalf("keyA list after binding delete = %v, want only kn_rb_a", ids)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_b"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-ACL detail after binding delete = %d: %s, want 403", resp.StatusCode, body)
	}

	// A global binding ("*") applies in every ACL domain.
	global := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    f.keyAItem.ID,
		"role":          auth.RoleWebUser,
		"acl_policy_id": "*",
	})
	if global.Binding.ACLPolicyID != "" {
		t.Fatalf("global binding stored acl = %q, want empty", global.Binding.ACLPolicyID)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_b"); resp.StatusCode != http.StatusOK {
		t.Fatalf("global-binding cross-ACL detail = %d: %s, want 200", resp.StatusCode, body)
	}
	mustDeleteRoleBinding(t, f, global.Binding.ID)
}

// TestRoleBindingCrossACLImportUsesBindingRoleOnly verifies that a write with
// an explicit target ACL is governed by the binding role in that ACL: the key's
// base role (reviewer, which can propose) must NOT authorize an import into an
// ACL where the binding grants only maintenance-bot, while a binding role that
// can propose (rd-agent) does authorize it.
func TestRoleBindingCrossACLImportUsesBindingRoleOnly(t *testing.T) {
	f := newACLIsolationFixture(t)
	token, key := createScopedAPIKey(t, f, "reviewer-base-rb", auth.RoleReviewer, f.aclA, []string{"*"})
	importInto := func(aclID string) (*http.Response, []byte) {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("files", "rb-import.txt")
		_, _ = fw.Write([]byte("Role binding import content for the bound ACL."))
		_ = mw.WriteField("project_id", "proj-rb-import")
		_ = mw.WriteField("knowledge_domain", "general")
		_ = mw.WriteField("acl_policy_id", aclID)
		_ = mw.Close()
		req, err := http.NewRequest("POST", f.ts.URL+"/api/sources/import", &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}

	// Without a binding, cross-ACL import is denied.
	if resp, body := importInto(f.aclB); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unbound cross-ACL import = %d: %s, want 403", resp.StatusCode, body)
	}

	// Binding grants maintenance-bot in acl_b: maintenance-bot cannot propose,
	// and the base reviewer role must not apply in this extra domain.
	env := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    key.ID,
		"role":          auth.RoleMaintenanceBot,
		"acl_policy_id": f.aclB,
	})
	if resp, body := importInto(f.aclB); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("import into acl_b with maintenance-bot binding = %d: %s, want 403 (base reviewer must not leak)", resp.StatusCode, body)
	}

	// Switch the binding to rd-agent (can propose): import into acl_b succeeds.
	upd := mustCreateRoleBinding(t, f, map[string]any{"id": env.Binding.ID, "role": auth.RoleRDAgent})
	if upd.Binding.Role != auth.RoleRDAgent || upd.Binding.ACLPolicyID != f.aclB {
		t.Fatalf("updated binding = %+v", upd.Binding)
	}
	if resp, body := importInto(f.aclB); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("import into acl_b with rd-agent binding = %d: %s, want 202", resp.StatusCode, body)
	}
	// Importing into the key's own ACL still uses the base reviewer role.
	if resp, body := importInto(f.aclA); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("import into own acl_a = %d: %s, want 202", resp.StatusCode, body)
	}
}

// TestRoleBindingBindingWithinOwnACLAndScope verifies a binding inside the key's
// own ACL adds its role there while the key's scopes still narrow the effective
// permission set.
func TestRoleBindingBindingWithinOwnACLAndScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_scope_rb_a", f.aclA, "Scope binding own record", "scope binding own content")

	// Base maintenance-bot cannot propose; binding rd-agent in its own ACL adds
	// propose. The key scope only permits knowledge:read, so propose is still
	// denied by the scope whitelist.
	token, key := createScopedAPIKey(t, f, "maint-own-rb", auth.RoleMaintenanceBot, f.aclA, []string{"knowledge:read"})
	proposeBody := map[string]any{
		"title": "Scope-gated proposal", "summary": "Proposal content that requires propose scope.",
		"project_id": "proj-scope-rb", "knowledge_domain": "general",
	}
	if resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/knowledge", token, proposeBody); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("propose before binding = %d: %s, want 403", resp.StatusCode, body)
	}
	mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    key.ID,
		"role":          auth.RoleRDAgent,
		"acl_policy_id": f.aclA,
	})
	// Casbin now allows propose in acl_a via the binding, but the key's scopes
	// (knowledge:read only) must still reject it.
	if resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/knowledge", token, proposeBody); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("propose after own-ACL binding with read-only scope = %d: %s, want 403", resp.StatusCode, body)
	}

	// A key scoped to knowledge:read can read a bound ACL but cannot search.
	readToken, readKey := createScopedAPIKey(t, f, "read-bound-rb", auth.RoleRDAgent, f.aclA, []string{"knowledge:read"})
	f.seedKnowledge(t, "kn_scope_rb_b", f.aclB, "Scope binding beta record", "scope binding beta content")
	mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    readKey.ID,
		"role":          auth.RoleReviewer,
		"acl_policy_id": f.aclB,
	})
	if resp, body := getKnowledgeDetail(t, f, readToken, "kn_scope_rb_b"); resp.StatusCode != http.StatusOK {
		t.Fatalf("read-only-scope bound cross-ACL detail = %d: %s, want 200", resp.StatusCode, body)
	}
	if resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/search", readToken, map[string]any{"query": "scope binding beta"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only-scope search = %d: %s, want 403", resp.StatusCode, body)
	}
}

// TestRoleBindingSessionInvalidation verifies that changing or deleting a
// role binding revokes the affected key's sessions, so a cookie-authenticated
// principal is re-authenticated with the new bindings.
func TestRoleBindingSessionInvalidation(t *testing.T) {
	f := newACLIsolationFixture(t)

	// Create an admin key we can log in with and capture its id.
	resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/admin/api-keys", f.adminKey, map[string]any{
		"name": "admin-rb-session", "role": auth.RoleAdmin, "acl_policy_id": f.aclA, "scopes": []string{"*"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin key = %d: %s", resp.StatusCode, body)
	}
	var created struct {
		APIKey string        `json:"api_key"`
		Item   domain.APIKey `json:"item"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.APIKey == "" || created.Item.ID == "" {
		t.Fatalf("decode created admin key: %v (%s)", err, body)
	}
	adminToken := created.APIKey
	adminID := created.Item.ID

	login := func() *http.Client {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		resp, body := postJSON(t, client, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": adminToken})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admin login = %d: %s", resp.StatusCode, body)
		}
		return client
	}
	meStatus := func(client *http.Client) int {
		t.Helper()
		resp, _ := adminScopedRequest(t, client, "GET", f.ts.URL+"/api/admin/me", "", nil)
		return resp.StatusCode
	}

	client := login()
	if got := meStatus(client); got != http.StatusOK {
		t.Fatalf("session /api/admin/me = %d, want 200", got)
	}
	env := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id":    adminID,
		"role":          auth.RoleReviewer,
		"acl_policy_id": f.aclB,
	})
	// The binding changed for this key: its session must be gone.
	if got := meStatus(client); got != http.StatusUnauthorized {
		t.Fatalf("session after role binding change = %d, want 401", got)
	}
	// A fresh login carries the loaded bindings.
	client = login()
	resp, raw := adminScopedRequest(t, client, "GET", f.ts.URL+"/api/admin/me", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relogin /api/admin/me = %d: %s", resp.StatusCode, raw)
	}
	var me struct {
		Bindings    []domain.RoleBinding `json:"bindings"`
		GlobalAdmin bool                 `json:"global_admin"`
	}
	if err := json.Unmarshal(raw, &me); err != nil || len(me.Bindings) != 1 || me.Bindings[0].ID != env.Binding.ID || !me.GlobalAdmin {
		t.Fatalf("session /me after binding = %s (%v)", raw, err)
	}

	// Deleting the binding revokes sessions as well.
	mustDeleteRoleBinding(t, f, env.Binding.ID)
	if got := meStatus(client); got != http.StatusUnauthorized {
		t.Fatalf("session after role binding delete = %d, want 401", got)
	}

	// Updating the key's base role/ACL through PATCH also revokes its sessions.
	client = login()
	resp, body = adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/api-keys/"+adminID, f.adminKey, map[string]any{"role": auth.RoleAdmin})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH admin key = %d: %s, want 200", resp.StatusCode, body)
	}
	if got := meStatus(client); got != http.StatusUnauthorized {
		t.Fatalf("session after key PATCH = %d, want 401", got)
	}
}

// TestGlobalAdminBindingGrantsAdminAPI verifies that a global admin binding
// makes a non-admin base key a global admin for admin routes and login, while
// an admin binding scoped to one ACL is not global.
func TestGlobalAdminBindingGrantsAdminAPI(t *testing.T) {
	f := newACLIsolationFixture(t)

	token, key := createScopedAPIKey(t, f, "rd-global-admin", auth.RoleRDAgent, f.aclA, []string{"*"})
	// Before the binding the rd-agent base key cannot reach admin IAM routes.
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", token, nil)
	requireForbiddenE4031(t, "rd-agent before admin binding", resp, body)

	env := mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id": key.ID, "role": auth.RoleAdmin, "acl_policy_id": "*",
	})
	if env.Binding.Role != auth.RoleAdmin || env.Binding.ACLPolicyID != "" {
		t.Fatalf("global admin binding = %+v", env.Binding)
	}
	// The same raw key now passes adminHandler and the IAM scope.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("global admin binding GET /api/admin/api-keys = %d: %s, want 200", resp.StatusCode, body)
	}
	resp, raw := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/me", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("global admin binding /api/admin/me = %d: %s", resp.StatusCode, raw)
	}
	var me struct {
		Role        string               `json:"role"`
		GlobalAdmin bool                 `json:"global_admin"`
		Bindings    []domain.RoleBinding `json:"bindings"`
	}
	if err := json.Unmarshal(raw, &me); err != nil || !me.GlobalAdmin || me.Role != auth.RoleRDAgent || len(me.Bindings) != 1 || me.Bindings[0].Role != auth.RoleAdmin {
		t.Fatalf("global admin binding /me = %s (%v)", raw, err)
	}
	// Login is allowed because the effective principal is a global admin.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, body = postJSON(t, client, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": token})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("global admin binding login = %d: %s, want 200", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, client, "GET", f.ts.URL+"/api/admin/api-keys", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("global admin binding session GET api-keys = %d: %s, want 200", resp.StatusCode, body)
	}

	// A scoped admin binding (acl_b only) is not a global admin.
	scopedToken, scopedKey := createScopedAPIKey(t, f, "rd-scoped-admin", auth.RoleRDAgent, f.aclA, []string{"*"})
	mustCreateRoleBinding(t, f, map[string]any{
		"api_key_id": scopedKey.ID, "role": auth.RoleAdmin, "acl_policy_id": f.aclB,
	})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/api-keys", scopedToken, nil)
	requireForbiddenE4031(t, "domain-scoped admin binding", resp, body)
}

// TestRoleBindingEnforcerStartupLoad verifies that api.New loads persisted
// role_binding rows into the Casbin enforcer at startup, so a fresh server
// honors bindings that were written directly to the store (no API call on the
// new server).
func TestRoleBindingEnforcerStartupLoad(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_startup_a", f.aclA, "Startup alpha", "startup alpha content")
	f.seedKnowledge(t, "kn_startup_b", f.aclB, "Startup beta", "startup beta content")

	// Persist the binding straight to the store; the original server (created
	// before the row existed) is not updated.
	if _, err := f.st.UpsertRoleBinding(context.Background(), domain.RoleBinding{
		Subject: f.keyAItem.ID, Role: auth.RoleReviewer, ACLPolicyID: f.aclB,
	}); err != nil {
		t.Fatalf("persist role binding: %v", err)
	}
	if enforcerHasBinding(f, "key:"+f.keyAItem.ID, auth.RoleReviewer, f.aclB) {
		t.Fatal("precondition: original server should not have loaded the later binding")
	}

	srv2, err := New(context.Background(), f.srv.Svc, f.st, f.srv.Cfg)
	if err != nil {
		t.Fatalf("api.New with persisted bindings: %v", err)
	}
	ts2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(ts2.Close)

	// The binding is loaded into the enforcer at startup (raw g rule works).
	found := false
	for _, b := range srv2.Auth.RoleBindings() {
		if b.Subject == "key:"+f.keyAItem.ID && b.Role == auth.RoleReviewer && b.ACLPolicyID == f.aclB {
			found = true
		}
	}
	if !found {
		t.Fatalf("startup enforcer missing persisted binding: %+v", srv2.Auth.RoleBindings())
	}
	if ok, err := srv2.Auth.Enforce("key:"+f.keyAItem.ID, f.aclB, "knowledge/*", auth.ActionRead); err != nil || !ok {
		t.Fatalf("startup enforcer raw g enforce = %v, %v; want true, nil", ok, err)
	}

	// End-to-end on the new server: the bound key reads acl_b without restart.
	if resp, body := getKnowledgeDetail(t, &aclIsolationFixture{srv: srv2, st: f.st, ts: ts2, adminKey: f.adminKey}, f.keyA, "kn_startup_b"); resp.StatusCode != http.StatusOK {
		t.Fatalf("startup-loaded binding cross-ACL detail = %d: %s, want 200", resp.StatusCode, body)
	}
	items, _ := listKnowledgeFor(t, ts2, f.keyA)
	if ids := knowledgeIDSet(items); !ids["kn_startup_a"] || !ids["kn_startup_b"] {
		t.Fatalf("startup-loaded binding list = %v, want both ACL records", ids)
	}
}

// TestRoleBindingAdminScope verifies IAM route scope enforcement on the new and
// repurposed endpoints, plus the backwards-compatible key role/ACL update paths
// (PATCH /api/admin/api-keys/{id} and POST /role-bindings with
// update_api_key=true).
func TestRoleBindingAdminScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_rb_scope_a", f.aclA, "RB scope alpha", "rb scope alpha content")
	f.seedKnowledge(t, "kn_rb_scope_b", f.aclB, "RB scope beta", "rb scope beta content")

	// Narrow admin keys cannot list/create/delete role bindings or PATCH keys.
	for _, key := range []struct {
		name   string
		scopes []string
	}{
		{"rb-read-only-admin", []string{"knowledge:read"}},
		{"rb-config-admin", []string{"config"}},
	} {
		token := createScopedAdminKey(t, f, key.name, key.scopes)
		for _, probe := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/api/admin/role-bindings", nil},
			{"POST", "/api/admin/role-bindings", map[string]any{}},
			{"DELETE", "/api/admin/role-bindings/rb_missing", nil},
			{"PATCH", "/api/admin/api-keys/" + f.keyAItem.ID, map[string]any{"role": auth.RoleAdmin}},
		} {
			resp, body := adminScopedRequest(t, http.DefaultClient, probe.method, f.ts.URL+probe.path, token, probe.body)
			requireForbiddenE4031(t, key.name+" "+probe.method+" "+probe.path, resp, body)
		}
	}

	// An IAM-scoped admin can use the whole role-binding surface.
	iam := createScopedAdminKey(t, f, "rb-iam-admin", []string{"iam:manage"})
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/role-bindings", iam, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("iam admin GET role-bindings = %d: %s, want 200", resp.StatusCode, body)
	}
	envResp, envRaw := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/role-bindings", iam, map[string]any{
		"api_key_id": f.keyAItem.ID, "role": auth.RoleReviewer, "acl_policy_id": f.aclB,
	})
	if envResp.StatusCode != http.StatusOK {
		t.Fatalf("iam admin POST role-binding = %d: %s, want 200", envResp.StatusCode, envRaw)
	}
	var env roleBindingEnvelope
	if err := json.Unmarshal(envRaw, &env); err != nil || env.Binding.ID == "" {
		t.Fatalf("decode iam-created binding: %v (%s)", err, envRaw)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/role-bindings/"+env.Binding.ID, iam, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("iam admin DELETE role-binding = %d: %s, want 200", resp.StatusCode, body)
	}
	// Missing resources are handler-level 404s once the scope gate passes.
	resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/role-bindings/rb_missing", iam, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("iam admin DELETE missing role-binding = %d: %s, want 404", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/api-keys/key_missing", iam, map[string]any{})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("iam admin PATCH missing key = %d: %s, want 404", resp.StatusCode, body)
	}

	// Backwards-compatible path 1: PATCH /api/admin/api-keys/{id} updates the
	// base role/ACL, audits permission_change and revokes the key's sessions.
	// Target non-admin keyA: switch base role/ACL from rd-agent@aclA to reviewer@aclB.
	resp, body = adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/api-keys/"+f.keyAItem.ID, f.adminKey, map[string]any{
		"role": auth.RoleReviewer, "acl_policy_id": f.aclB,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH key role/ACL = %d: %s, want 200", resp.StatusCode, body)
	}
	var patched struct {
		Updated     bool   `json:"updated"`
		APIKeyID    string `json:"api_key_id"`
		Role        string `json:"role"`
		ACLPolicyID string `json:"acl_policy_id"`
	}
	if err := json.Unmarshal(body, &patched); err != nil || !patched.Updated || patched.APIKeyID != f.keyAItem.ID || patched.Role != auth.RoleReviewer || patched.ACLPolicyID != f.aclB {
		t.Fatalf("PATCH response = %s (%v)", body, err)
	}
	// keyA now reads acl_b via its new base ACL and no longer reads acl_a.
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_scope_b"); resp.StatusCode != http.StatusOK {
		t.Fatalf("keyA after base ACL PATCH detail acl_b = %d: %s, want 200", resp.StatusCode, body)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_scope_a"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("keyA after base ACL PATCH detail acl_a = %d: %s, want 403", resp.StatusCode, body)
	}
	if audits := auditEventsFor(t, f, "permission_change", f.keyAItem.ID); len(audits) == 0 {
		t.Fatal("PATCH key role/ACL did not audit permission_change")
	}
	// Invalid PATCH requests.
	for _, tc := range []struct {
		name string
		body map[string]any
		want int
	}{
		{"unknown role", map[string]any{"role": "nope"}, http.StatusBadRequest},
		{"empty ACL", map[string]any{"acl_policy_id": ""}, http.StatusBadRequest},
		{"missing ACL", map[string]any{"acl_policy_id": "acl_missing"}, http.StatusNotFound},
	} {
		resp, body := adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/api-keys/"+f.keyAItem.ID, f.adminKey, tc.body)
		if resp.StatusCode != tc.want {
			t.Errorf("PATCH key %s = %d: %s, want %d", tc.name, resp.StatusCode, body, tc.want)
		}
	}

	// Backwards-compatible path 2: update_api_key=true on the old route.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{
		"update_api_key": true, "api_key_id": f.keyAItem.ID, "role": auth.RoleWebUser, "acl_policy_id": f.aclA,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST role-bindings update_api_key=true = %d: %s, want 200", resp.StatusCode, body)
	}
	var legacy struct {
		Updated     bool   `json:"updated"`
		APIKeyID    string `json:"api_key_id"`
		Role        string `json:"role"`
		ACLPolicyID string `json:"acl_policy_id"`
	}
	if err := json.Unmarshal(body, &legacy); err != nil || !legacy.Updated || legacy.Role != auth.RoleWebUser || legacy.ACLPolicyID != f.aclA {
		t.Fatalf("legacy update response = %s (%v)", body, err)
	}
	if resp, body := getKnowledgeDetail(t, f, f.keyA, "kn_rb_scope_a"); resp.StatusCode != http.StatusOK {
		t.Fatalf("keyA after legacy base ACL update detail acl_a = %d: %s, want 200", resp.StatusCode, body)
	}
	// update_api_key=true still validates input and does not create a binding.
	if resp, raw := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/role-bindings", f.adminKey, map[string]any{
		"update_api_key": true, "api_key_id": f.keyAItem.ID, "role": auth.RoleWebUser,
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("update_api_key=true without ACL = %d: %s, want 400", resp.StatusCode, raw)
	}
	for _, b := range listRoleBindingsAPI(t, f.ts.URL, f.adminKey) {
		if b.Subject == "key:"+f.keyAItem.ID {
			t.Fatalf("legacy update_api_key=true must not create a role binding: %+v", b)
		}
	}
}
