package auth

import (
	"reflect"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func bindingPrincipal(id, role, aclID string, scopes []string, bindings ...domain.RoleBinding) Principal {
	p := PrincipalFromAPIKey(domain.APIKey{ID: id, Name: id, Role: role, ACLPolicyID: aclID, Status: "active", Scopes: scopes})
	for i := range bindings {
		bindings[i].Subject = APIKeySubject(id)
	}
	p.Bindings = bindings
	return p
}

// TestBindingAwarePrincipalAuthorization covers the dynamic role_binding
// semantics of principalDomainAllowed / Allowed / AllowedDomains:
//
//   - no bindings: existing fail-closed cross-ACL confinement;
//   - inside the key's own ACL the base role plus bindings applying there apply;
//   - an explicit binding in another ACL grants the binding role there only
//     (the base role must not leak into that domain);
//   - global bindings ("*") apply in every ACL domain;
//   - admin base role and global admin binding remain global, a domain-scoped
//     admin binding is not global;
//   - api_key scopes still narrow every domain.
func TestBindingAwarePrincipalAuthorization(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b", "acl_c")

	p := bindingPrincipal("key_rd", RoleRDAgent, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_rd", Role: RoleReviewer, ACLPolicyID: "acl_b"})
	// The runtime loads persisted bindings into the enforcer as well.
	if ok, err := e.AddRoleBinding("key:key_rd", RoleReviewer, "acl_b"); err != nil || !ok {
		t.Fatalf("AddRoleBinding: ok=%v err=%v", ok, err)
	}

	if got, want := p.BindingDomains(), []string{"acl_b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("BindingDomains() = %v, want %v", got, want)
	}
	if got, want := p.EffectiveRoles("acl_a"), []string{RoleRDAgent}; !reflect.DeepEqual(got, want) {
		t.Errorf("EffectiveRoles(own ACL) = %v, want %v", got, want)
	}
	if got, want := p.EffectiveRoles("acl_b"), []string{RoleReviewer}; !reflect.DeepEqual(got, want) {
		t.Errorf("EffectiveRoles(bound ACL) = %v, want %v (base role must not apply there)", got, want)
	}
	if got := p.EffectiveRoles("acl_c"); len(got) != 0 {
		t.Errorf("EffectiveRoles(unbound ACL) = %v, want none", got)
	}
	if p.IsGlobalAdmin() {
		t.Error("non-admin key with scoped reviewer binding must not be a global admin")
	}

	cases := []struct {
		name string
		dom  string
		obj  string
		act  string
		tool string
		want bool
	}{
		// Own ACL: base rd-agent applies.
		{"own ACL read", "acl_a", "knowledge/project-alpha", ActionRead, "get_knowledge", true},
		{"own ACL search", "acl_a", "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"own ACL code repo read", "acl_a", "code_repo/12", ActionRead, "get_code_context", true},
		{"own ACL base role cannot publish", "acl_a", "knowledge/project-alpha", ActionPublish, "commit_knowledge", false},
		// Extra bound domain: binding reviewer applies.
		{"bound ACL publish via binding", "acl_b", "knowledge/project-alpha", ActionPublish, "commit_knowledge", true},
		{"bound ACL approve via binding", "acl_b", "knowledge/project-alpha", ActionApprove, "resolve_decision", true},
		{"bound ACL search via binding", "acl_b", "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"bound ACL binding role has no code repo", "acl_b", "code_repo/12", ActionRead, "get_code_context", false},
		{"bound ACL binding role cannot manage", "acl_b", "iam/key", ActionManage, "manage_api_key", false},
		// Unbound domain stays denied.
		{"unbound ACL denied", "acl_c", "knowledge/project-alpha", ActionSearch, "search_knowledge", false},
		{"literal wildcard domain denied for non-admin", "*", "knowledge/project-alpha", ActionSearch, "search_knowledge", false},
	}
	for _, tc := range cases {
		got, err := e.Allowed(p, tc.dom, tc.obj, tc.act, tc.tool)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
	}
	// EnforcePrincipal is binding-aware too (no scope intersection).
	if ok, err := e.EnforcePrincipal(p, "acl_b", "knowledge/project-alpha", ActionApprove); err != nil || !ok {
		t.Errorf("EnforcePrincipal(bound ACL, approve) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := e.EnforcePrincipal(p, "acl_b", "code_repo/12", ActionRead); err != nil || ok {
		t.Errorf("EnforcePrincipal(bound ACL, code_repo) = %v, %v; want false, nil (base role must not leak)", ok, err)
	}
	if ok, err := e.EnforcePrincipal(p, "acl_c", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Errorf("EnforcePrincipal(unbound ACL) = %v, %v; want false, nil", ok, err)
	}

	// Batch ACL prefilter honors bindings, preserves candidate order and
	// deduplicates: acl_b (binding) then acl_a (own ACL); acl_c is excluded.
	got, err := e.AllowedDomains(p, "knowledge/*", []string{ActionRead}, []string{"acl_c", "acl_b", "acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains: %v", err)
	}
	if want := []string{"acl_b", "acl_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains = %v, want %v", got, want)
	}
	// A binding role that cannot search (maintenance-bot has search/read, so use
	// a write action to prove the binding's own action set is what matters).
	got, err = e.AllowedDomains(p, "knowledge/*", []string{ActionPublish}, []string{"acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains(publish): %v", err)
	}
	if want := []string{"acl_b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(publish) = %v, want %v (only the bound reviewer ACL)", got, want)
	}

	// Scopes still narrow granted bindings.
	pScoped := bindingPrincipal("key_scoped", RoleRDAgent, "acl_a", []string{"knowledge:read"},
		domain.RoleBinding{Subject: "key:key_scoped", Role: RoleReviewer, ACLPolicyID: "acl_b"})
	scopeCases := []struct {
		name string
		dom  string
		obj  string
		act  string
		want bool
	}{
		{"bound read allowed by scope", "acl_b", "knowledge/project-alpha", ActionRead, true},
		{"bound publish denied by scope", "acl_b", "knowledge/project-alpha", ActionPublish, false},
		{"bound search denied by scope", "acl_b", "knowledge/project-alpha", ActionSearch, false},
		{"own read allowed by scope", "acl_a", "knowledge/project-alpha", ActionRead, true},
		{"own code repo read denied by resource scope", "acl_a", "code_repo/12", ActionRead, false},
	}
	for _, tc := range scopeCases {
		got, err := e.Allowed(pScoped, tc.dom, tc.obj, tc.act, "")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Removing the binding takes effect immediately: the extra domain is no
	// longer allowed and the prefilter returns only the own ACL.
	pNoBindings := p
	pNoBindings.Bindings = nil
	if ok, err := e.Allowed(pNoBindings, "acl_b", "knowledge/project-alpha", ActionPublish, ""); err != nil || ok {
		t.Errorf("after removing binding, acl_b publish = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.EnforcePrincipal(pNoBindings, "acl_b", "knowledge/project-alpha", ActionRead); err != nil || ok {
		t.Errorf("after removing binding, acl_b read = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.Allowed(pNoBindings, "acl_a", "knowledge/project-alpha", ActionRead, ""); err != nil || !ok {
		t.Errorf("after removing binding, own ACL read = %v, %v; want true, nil", ok, err)
	}
	got, err = e.AllowedDomains(pNoBindings, "knowledge/*", nil, []string{"acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains(after removal): %v", err)
	}
	if want := []string{"acl_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(after removal) = %v, want %v", got, want)
	}

	// A binding inside the key's own ACL adds its role there without widening
	// the domain scope.
	pOwn := bindingPrincipal("key_own", RoleWebUser, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_own", Role: RoleReviewer, ACLPolicyID: "acl_a"})
	if ok, err := e.Allowed(pOwn, "acl_a", "knowledge/project-alpha", ActionPublish, ""); err != nil || !ok {
		t.Errorf("own-ACL binding must grant reviewer publish: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(pOwn, "acl_b", "knowledge/project-alpha", ActionSearch, ""); err != nil || ok {
		t.Errorf("own-ACL binding must not grant acl_b: ok=%v err=%v", ok, err)
	}
	got, err = e.AllowedDomains(pOwn, "knowledge/*", nil, []string{"acl_a", "acl_b"})
	if err != nil || !reflect.DeepEqual(got, []string{"acl_a"}) {
		t.Fatalf("AllowedDomains(own-ACL binding) = %v, %v; want [acl_a]", got, err)
	}
}

// TestGlobalAndAdminBindings verifies wildcard-domain bindings and the admin
// cases: an admin base role or a global admin binding is global, a scoped admin
// binding is only admin inside its domain, and a non-admin global binding
// applies in every ACL domain without making literal "*" a target domain.
func TestGlobalAndAdminBindings(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b", "acl_c")

	// Non-admin global binding (domain "" / "*"): applies to every seeded ACL.
	pGlobal := bindingPrincipal("key_global", RoleMaintenanceBot, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_global", Role: RoleWebUser, ACLPolicyID: ""})
	if pGlobal.IsGlobalAdmin() {
		t.Error("non-admin global binding must not be treated as global admin")
	}
	if got := pGlobal.BindingDomains(); len(got) != 0 {
		t.Errorf("BindingDomains() for global binding = %v, want none", got)
	}
	if got, want := pGlobal.EffectiveRoles("acl_b"), []string{RoleWebUser}; !reflect.DeepEqual(got, want) {
		t.Errorf("EffectiveRoles(acl_b) = %v, want %v", got, want)
	}
	for _, dom := range []string{"acl_a", "acl_b", "acl_c"} {
		if ok, err := e.Allowed(pGlobal, dom, "knowledge/project-alpha", ActionSearch, ""); err != nil || !ok {
			t.Errorf("global web-user binding search in %s = %v, %v; want true, nil", dom, ok, err)
		}
		if ok, err := e.Allowed(pGlobal, dom, "knowledge/project-alpha", ActionPublish, ""); err != nil || ok {
			t.Errorf("global web-user binding publish in %s = %v, %v; want false, nil", dom, ok, err)
		}
	}
	got, err := e.AllowedDomains(pGlobal, "knowledge/*", nil, []string{"acl_a", "acl_b", "acl_c", "acl_unknown"})
	if err != nil {
		t.Fatalf("AllowedDomains(global binding): %v", err)
	}
	// acl_unknown has no seeded web-user p rule, so it is not returned.
	if want := []string{"acl_a", "acl_b", "acl_c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(global binding) = %v, want %v", got, want)
	}
	// A global binding grants roles in concrete domains, not the literal "*"
	// target domain.
	if ok, err := e.Allowed(pGlobal, "*", "knowledge/project-alpha", ActionSearch, ""); err != nil || ok {
		t.Errorf("non-admin global binding with literal '*' domain = %v, %v; want false, nil", ok, err)
	}

	// Scoped admin binding (admin in acl_b only): admin inside acl_b, not
	// global, and not admin in own acl_a or other domains.
	pScopedAdmin := bindingPrincipal("key_scoped_admin", RoleRDAgent, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_scoped_admin", Role: RoleAdmin, ACLPolicyID: "acl_b"})
	if pScopedAdmin.IsGlobalAdmin() {
		t.Error("domain-scoped admin binding must not be a global admin")
	}
	if ok, err := e.Allowed(pScopedAdmin, "acl_b", "iam/key", ActionManage, ""); err != nil || !ok {
		t.Errorf("scoped admin binding manage in acl_b = %v, %v; want true, nil", ok, err)
	}
	if ok, err := e.Allowed(pScopedAdmin, "acl_a", "iam/key", ActionManage, ""); err != nil || ok {
		t.Errorf("scoped admin binding manage in own acl_a = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.Allowed(pScopedAdmin, "acl_c", "iam/key", ActionManage, ""); err != nil || ok {
		t.Errorf("scoped admin binding manage in acl_c = %v, %v; want false, nil", ok, err)
	}
	got, err = e.AllowedDomains(pScopedAdmin, "knowledge/*", nil, []string{"acl_a", "acl_b", "acl_c"})
	if err != nil {
		t.Fatalf("AllowedDomains(scoped admin): %v", err)
	}
	if want := []string{"acl_a", "acl_b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(scoped admin) = %v, want %v", got, want)
	}

	// Global admin binding: admin everywhere, even in unseeded domains.
	pGlobalAdmin := bindingPrincipal("key_global_admin", RoleRDAgent, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_global_admin", Role: RoleAdmin, ACLPolicyID: "*"})
	if !pGlobalAdmin.IsGlobalAdmin() {
		t.Fatal("global admin binding must make the principal a global admin")
	}
	for _, dom := range []string{"acl_a", "acl_b", "acl_c", "acl_unseeded"} {
		if ok, err := e.Allowed(pGlobalAdmin, dom, "iam/key", ActionManage, ""); err != nil || !ok {
			t.Errorf("global admin binding manage in %s = %v, %v; want true, nil", dom, ok, err)
		}
	}
	got, err = e.AllowedDomains(pGlobalAdmin, "knowledge/*", nil, []string{"acl_a", "acl_unseeded"})
	if err != nil || !reflect.DeepEqual(got, []string{"acl_a", "acl_unseeded"}) {
		t.Fatalf("AllowedDomains(global admin binding) = %v, %v", got, err)
	}

	// Admin base role remains global with no bindings at all.
	pBaseAdmin := bindingPrincipal("key_admin", RoleAdmin, "acl_a", nil)
	for _, dom := range []string{"acl_a", "acl_unseeded"} {
		if ok, err := e.Allowed(pBaseAdmin, dom, "iam/key", ActionManage, ""); err != nil || !ok {
			t.Errorf("admin base role manage in %s = %v, %v; want true, nil", dom, ok, err)
		}
	}
	if ok, err := e.EnforcePrincipal(pBaseAdmin, "acl_unseeded", "config/activation", ActionConfig); err != nil || !ok {
		t.Errorf("admin base role config in unseeded domain = %v, %v; want true, nil", ok, err)
	}
}

// TestBindingRuntimeEnforcerSync verifies that bindings loaded into the enforcer
// via AddRoleBinding take effect immediately and are removed by
// RemoveRoleBinding, and that ReplaceRoleBindings swaps only the g rules while
// keeping the preset p matrix (startup/resync path).
func TestBindingRuntimeEnforcerSync(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b")
	p := bindingPrincipal("key_sync", RoleRDAgent, "acl_a", []string{"*"})

	// Own-ACL binding via the enforcer's key:<id> g rule works even before the
	// principal's Bindings list is populated (the domain is allowed by base ACL).
	if ok, err := e.AddRoleBinding("key_sync", RoleReviewer, "acl_a"); err != nil || !ok {
		t.Fatalf("AddRoleBinding(own ACL): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(p, "acl_a", "knowledge/project-alpha", ActionPublish, ""); err != nil || !ok {
		t.Fatalf("own-ACL g binding publish = %v, %v; want true, nil", ok, err)
	}
	// A g binding in a different ACL does not widen the principal's domain
	// without a matching Principal.Bindings entry.
	if ok, err := e.AddRoleBinding("key_sync", RoleReviewer, "acl_b"); err != nil || !ok {
		t.Fatalf("AddRoleBinding(other ACL): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(p, "acl_b", "knowledge/project-alpha", ActionPublish, ""); err != nil || ok {
		t.Fatalf("g binding alone must not cross the principal's ACL confinement: ok=%v err=%v", ok, err)
	}

	// Once the binding is loaded onto the principal, it is authorized at once.
	p.Bindings = []domain.RoleBinding{{Subject: "key:key_sync", Role: RoleReviewer, ACLPolicyID: "acl_b"}}
	if ok, err := e.Allowed(p, "acl_b", "knowledge/project-alpha", ActionPublish, ""); err != nil || !ok {
		t.Fatalf("binding-aware publish in acl_b = %v, %v; want true, nil", ok, err)
	}
	// Removing the g binding makes even the own-ACL binding disappear
	// immediately; the cross-ACL binding is unaffected because the principal
	// still carries it and the preset role p rules are seeded in acl_b.
	if ok, err := e.RemoveRoleBinding("key_sync", RoleReviewer, "acl_a"); err != nil || !ok {
		t.Fatalf("RemoveRoleBinding(own ACL): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(p, "acl_a", "knowledge/project-alpha", ActionPublish, ""); err != nil || ok {
		t.Fatalf("own-ACL publish after removal = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.Allowed(p, "acl_b", "knowledge/project-alpha", ActionPublish, ""); err != nil || !ok {
		t.Fatalf("cross-ACL binding should still apply: ok=%v err=%v", ok, err)
	}

	// ReplaceRoleBindings swaps all g rules and preserves the p matrix.
	pBefore := len(e.Policies())
	if err := e.ReplaceRoleBindings([]RoleBindingRow{
		{Subject: "key:key_sync", Role: RoleReviewer, ACLPolicyID: "acl_b"},
	}); err != nil {
		t.Fatalf("ReplaceRoleBindings: %v", err)
	}
	if got := len(e.Policies()); got != pBefore {
		t.Fatalf("p rule count after ReplaceRoleBindings = %d, want %d", got, pBefore)
	}
	if got := e.RoleBindings(); len(got) != 1 || got[0] != (RoleBindingRow{Subject: "key:key_sync", Role: RoleReviewer, ACLPolicyID: "acl_b"}) {
		t.Fatalf("RoleBindings() after Replace = %+v", got)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_a", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("preset p rules must survive ReplaceRoleBindings: ok=%v err=%v", ok, err)
	}
	// Invalid replacement is rejected atomically and keeps the previous g rules.
	if err := e.ReplaceRoleBindings([]RoleBindingRow{{Subject: "key:x", Role: ""}}); err == nil {
		t.Fatal("ReplaceRoleBindings with empty role succeeded, want error")
	}
	if got := len(e.RoleBindings()); got != 1 {
		t.Fatalf("g rule count after failed Replace = %d, want 1", got)
	}
	if err := e.ReplaceRoleBindings(nil); err != nil {
		t.Fatalf("ReplaceRoleBindings(nil): %v", err)
	}
	if got := len(e.RoleBindings()); got != 0 {
		t.Fatalf("g rule count after empty Replace = %d, want 0", got)
	}
	if ok, err := e.Enforce(RoleSubject(RoleAdmin), "acl_a", "iam/key", ActionManage); err != nil || !ok {
		t.Fatalf("admin p rule must survive empty ReplaceRoleBindings: ok=%v err=%v", ok, err)
	}
}

// TestSessionClonesAndRevokesBindings verifies sessions keep an independent copy
// of the principal's dynamic bindings and can be revoked by subject.
func TestSessionClonesAndRevokesBindings(t *testing.T) {
	st := NewSessionStore(0)
	p := bindingPrincipal("key_sess", RoleRDAgent, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_sess", Role: RoleReviewer, ACLPolicyID: "acl_b"})
	sess, err := st.Create(p)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	p.Bindings[0].Role = RoleAdmin
	got, ok := st.Get(sess.Token)
	if !ok {
		t.Fatal("session missing")
	}
	if len(got.Principal.Bindings) != 1 || got.Principal.Bindings[0].Role != RoleReviewer || got.Principal.Bindings[0].ACLPolicyID != "acl_b" {
		t.Fatalf("stored session bindings = %+v, want reviewer@acl_b", got.Principal.Bindings)
	}
	// Mutating the returned copy must not affect the stored session.
	got.Principal.Bindings[0].Role = RoleAdmin
	again, _ := st.Get(sess.Token)
	if again.Principal.Bindings[0].Role != RoleReviewer {
		t.Fatalf("session bindings leaked through Get copy: %+v", again.Principal.Bindings)
	}
	if n := st.RevokeSubject(APIKeySubject("key_sess")); n != 1 {
		t.Fatalf("RevokeSubject removed %d sessions, want 1", n)
	}
	if _, ok := st.Get(sess.Token); ok {
		t.Fatal("revoked session still readable")
	}
}
