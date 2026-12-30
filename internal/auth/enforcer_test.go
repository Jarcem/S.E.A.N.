package auth

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
)

func newTestEnforcer(t *testing.T, domains ...string) *Enforcer {
	t.Helper()
	e, err := NewEnforcer(WithDefaultRoles(domains...))
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}
	return e
}

var matrixTestObjects = []string{
	"knowledge/project-alpha",
	"knowledge/secret-proj",
	"code_repo/12",
	"config/activation",
	"iam/key",
	"audit/log",
	"system/maintain",
	"knowledge_domain/thermal",
	"other/thing",
}

func isOneOfString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// expectedRoleAllowed is the design §4.3 matrix expressed independently of
// the implementation: each role action applies to all of its object ranges.
func expectedRoleAllowed(role, action, obj string) bool {
	switch role {
	case RoleAdmin:
		return true
	case RoleRDAgent:
		if action == ActionFeedback {
			return strings.HasPrefix(obj, "knowledge/")
		}
		return isOneOfString([]string{ActionSearch, ActionRead, ActionPropose, ActionFeedback}, action) &&
			(strings.HasPrefix(obj, "knowledge/") || strings.HasPrefix(obj, "code_repo/"))
	case RoleReviewer:
		return isOneOfString([]string{ActionSearch, ActionRead, ActionPropose, ActionPublish, ActionApprove, ActionFeedback}, action) &&
			strings.HasPrefix(obj, "knowledge/")
	case RoleWebUser:
		return isOneOfString([]string{ActionSearch, ActionRead, ActionPropose, ActionFeedback}, action) &&
			strings.HasPrefix(obj, "knowledge/")
	case RoleMaintenanceBot:
		return isOneOfString([]string{ActionSearch, ActionRead, ActionMaintain}, action) &&
			(strings.HasPrefix(obj, "knowledge/") || strings.HasPrefix(obj, "system/"))
	}
	return false
}

func checkRoleMatrix(t *testing.T, e *Enforcer, dom string) {
	t.Helper()
	for _, role := range AllRoles() {
		for _, action := range AllActions() {
			for _, obj := range matrixTestObjects {
				want := expectedRoleAllowed(role, action, obj)
				got, err := e.Enforce(RoleSubject(role), dom, obj, action)
				if err != nil {
					t.Fatalf("Enforce(%q, %q, %q, %q): %v", role, dom, obj, action, err)
				}
				if got != want {
					t.Errorf("Enforce(%q, %q, %q, %q) = %v, want %v", role, dom, obj, action, got, want)
				}
			}
		}
	}
}

func TestVocabularies(t *testing.T) {
	if got := AllRoles(); !reflect.DeepEqual(got, []string{"rd-agent", "reviewer", "web-user", "maintenance-bot", "admin"}) {
		t.Fatalf("AllRoles() = %v", got)
	}
	for _, role := range AllRoles() {
		if !IsPresetRole(role) {
			t.Errorf("IsPresetRole(%q) = false", role)
		}
	}
	if IsPresetRole("superuser") || IsPresetRole("") {
		t.Error("unknown roles must not be preset")
	}
	if got := AllActions(); !reflect.DeepEqual(got, []string{"search", "read", "propose", "publish", "approve", "config", "maintain", "manage", "feedback"}) {
		t.Fatalf("AllActions() = %v", got)
	}
	for _, act := range AllActions() {
		if !IsAction(act) {
			t.Errorf("IsAction(%q) = false", act)
		}
	}
	if IsAction("delete") || IsAction("*") || IsAction("") {
		t.Error("unknown actions must not be canonical")
	}
	if got := len(AllResourceTypes()); got != 7 {
		t.Fatalf("AllResourceTypes() returned %d types, want 7", got)
	}
	for _, want := range []string{"knowledge", "code_repo", "config", "iam", "audit", "system", "knowledge_domain"} {
		if !IsResourceType(want) {
			t.Errorf("IsResourceType(%q) = false", want)
		}
	}
	if IsResourceType("nope") {
		t.Error("IsResourceType(nope) must be false")
	}
	if got := ResourceObject(ResourceKnowledge, "project-alpha"); got != "knowledge/project-alpha" {
		t.Fatalf("ResourceObject = %q", got)
	}
	if got := ResourceObject(ResourceCodeRepo, ""); got != "code_repo/*" {
		t.Fatalf("ResourceObject(empty scope) = %q", got)
	}
	if got := ResourceTypeOf("knowledge/project-alpha"); got != "knowledge" {
		t.Fatalf("ResourceTypeOf = %q", got)
	}
	if got := ResourceTypeOf("bare"); got != "bare" {
		t.Fatalf("ResourceTypeOf(bare) = %q", got)
	}
}

func TestDefaultRoleMatrixShape(t *testing.T) {
	matrix := DefaultRoleMatrix()
	if len(matrix) != 5 {
		t.Fatalf("DefaultRoleMatrix() returned %d grants, want 5", len(matrix))
	}
	byRole := make(map[string]RoleGrant, len(matrix))
	for _, grant := range matrix {
		byRole[grant.Role] = grant
	}
	checks := []struct {
		role    string
		actions []string
		objects []string
		global  bool
	}{
		{RoleRDAgent, []string{ActionSearch, ActionRead, ActionPropose, ActionFeedback}, []string{"knowledge/*", "code_repo/*"}, false},
		{RoleReviewer, []string{ActionSearch, ActionRead, ActionPropose, ActionPublish, ActionApprove, ActionFeedback}, []string{"knowledge/*"}, false},
		{RoleWebUser, []string{ActionSearch, ActionRead, ActionPropose, ActionFeedback}, []string{"knowledge/*"}, false},
		{RoleMaintenanceBot, []string{ActionSearch, ActionRead, ActionMaintain}, []string{"knowledge/*", "system/*"}, false},
		{RoleAdmin, AllActions(), []string{"*"}, true},
	}
	for _, c := range checks {
		grant, ok := byRole[c.role]
		if !ok {
			t.Fatalf("role %q missing from matrix", c.role)
		}
		if !reflect.DeepEqual(grant.Actions, c.actions) {
			t.Errorf("%s actions = %v, want %v", c.role, grant.Actions, c.actions)
		}
		if !reflect.DeepEqual(grant.Objects, c.objects) {
			t.Errorf("%s objects = %v, want %v", c.role, grant.Objects, c.objects)
		}
		if grant.Global != c.global {
			t.Errorf("%s global = %v, want %v", c.role, grant.Global, c.global)
		}
	}
}

func TestDefaultRoleMatrixAuthorization(t *testing.T) {
	const dom = "acl_5"
	t.Run("seeded with WithDefaultRoles", func(t *testing.T) {
		checkRoleMatrix(t, newTestEnforcer(t, dom), dom)
	})
	t.Run("reloaded from default casbin_policy rows", func(t *testing.T) {
		e, err := NewEnforcer()
		if err != nil {
			t.Fatalf("NewEnforcer: %v", err)
		}
		rows := DefaultPolicyRowsForDomains(dom)
		if len(rows) != 24 {
			t.Fatalf("DefaultPolicyRowsForDomains returned %d rows, want 24", len(rows))
		}
		if err := e.Reload(rows, nil); err != nil {
			t.Fatalf("Reload(default rows): %v", err)
		}
		checkRoleMatrix(t, e, dom)
	})
	t.Run("domain isolation", func(t *testing.T) {
		e := newTestEnforcer(t, dom)
		for _, role := range []string{RoleRDAgent, RoleReviewer, RoleWebUser, RoleMaintenanceBot} {
			ok, err := e.Enforce(RoleSubject(role), "acl_other", "knowledge/project-alpha", ActionRead)
			if err != nil {
				t.Fatalf("Enforce: %v", err)
			}
			if ok {
				t.Errorf("%s must not be allowed in an unseeded domain", role)
			}
		}
		if ok, err := e.Enforce(RoleSubject(RoleAdmin), "acl_other", "iam/key", ActionManage); err != nil || !ok {
			t.Fatalf("admin global rule must apply in every domain: ok=%v err=%v", ok, err)
		}
	})
	t.Run("unknown role denied", func(t *testing.T) {
		e := newTestEnforcer(t, dom)
		if ok, err := e.Enforce("role:ghost", dom, "knowledge/project-alpha", ActionRead); err != nil || ok {
			t.Fatalf("unknown role must be denied: ok=%v err=%v", ok, err)
		}
	})
	t.Run("empty request arguments denied", func(t *testing.T) {
		e := newTestEnforcer(t, dom)
		for _, args := range [][4]string{
			{"", dom, "knowledge/project-alpha", ActionRead},
			{RoleSubject(RoleAdmin), dom, "", ActionRead},
			{RoleSubject(RoleAdmin), dom, "iam/key", ""},
		} {
			if ok, err := e.Enforce(args[0], args[1], args[2], args[3]); err != nil || ok {
				t.Errorf("Enforce(%v) = %v, %v; want false, nil", args, ok, err)
			}
		}
	})
}

func TestEnsureDomainAndDefaultPolicies(t *testing.T) {
	e := newTestEnforcer(t) // no domains: only the global admin rule
	if got := len(e.Policies()); got != 1 {
		t.Fatalf("fresh enforcer policy count = %d, want 1 (admin only)", got)
	}
	if ok, err := e.Enforce(RoleSubject(RoleAdmin), "acl_x", "iam/key", ActionManage); err != nil || !ok {
		t.Fatalf("admin must work without any ACL domain: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_1", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Fatalf("rd-agent must be denied before EnsureDomain: ok=%v err=%v", ok, err)
	}
	if err := e.EnsureDomain("acl_1"); err != nil {
		t.Fatalf("EnsureDomain: %v", err)
	}
	if got := len(e.Policies()); got != 24 {
		t.Fatalf("policy count after EnsureDomain = %d, want 24", got)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_1", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("rd-agent in ensured domain: ok=%v err=%v", ok, err)
	}
	// EnsureDomain is idempotent.
	if err := e.EnsureDomain("acl_1"); err != nil {
		t.Fatalf("EnsureDomain (second call): %v", err)
	}
	if got := len(e.Policies()); got != 24 {
		t.Fatalf("policy count after repeated EnsureDomain = %d, want 24", got)
	}
	// EnsureDomain never disturbs custom policies.
	if ok, err := e.AddPolicy(Allow("key:key_custom", "acl_1", "knowledge/*", ActionRead)); err != nil || !ok {
		t.Fatalf("AddPolicy(custom): ok=%v err=%v", ok, err)
	}
	if err := e.EnsureDomain("acl_1"); err != nil {
		t.Fatalf("EnsureDomain after custom policy: %v", err)
	}
	if got := len(e.Policies()); got != 25 {
		t.Fatalf("policy count after custom + EnsureDomain = %d, want 25", got)
	}
	if ok, err := e.Enforce("key:key_custom", "acl_1", "knowledge/project-alpha", ActionRead); err != nil || !ok {
		t.Fatalf("custom policy lost after EnsureDomain: ok=%v err=%v", ok, err)
	}
	// A second domain receives its own 23 role rules; the admin rule is shared.
	if err := e.EnsureDomain("acl_2"); err != nil {
		t.Fatalf("EnsureDomain(acl_2): %v", err)
	}
	if got := len(e.Policies()); got != 48 {
		t.Fatalf("policy count after second domain = %d, want 48", got)
	}
	if ok, err := e.Enforce(RoleSubject(RoleWebUser), "acl_2", "knowledge/project-alpha", ActionPropose); err != nil || !ok {
		t.Fatalf("web-user in acl_2: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleWebUser), "acl_3", "knowledge/project-alpha", ActionPropose); err != nil || ok {
		t.Fatalf("web-user in unseeded acl_3 must be denied: ok=%v err=%v", ok, err)
	}

	rules := DefaultPoliciesForDomain("acl_x")
	if len(rules) != 24 {
		t.Fatalf("DefaultPoliciesForDomain returned %d rules, want 24", len(rules))
	}
	for _, rule := range rules {
		if err := rule.Validate(); err != nil {
			t.Errorf("default rule %+v invalid: %v", rule, err)
		}
		if !strings.HasPrefix(rule.Sub, "role:") {
			t.Errorf("default rule subject %q must be a role subject", rule.Sub)
		}
		if rule.Eft != EffectAllow {
			t.Errorf("default rule effect = %q, want allow", rule.Eft)
		}
		if rule.Sub == RoleSubject(RoleAdmin) && (rule.Dom != GlobalDomain || rule.Obj != "*" || rule.Act != "*") {
			t.Errorf("admin default rule must be global wildcard: %+v", rule)
		}
	}

	if rows := DefaultPolicyRowsForDomains(); len(rows) != 1 || rows[0].V0 != RoleSubject(RoleAdmin) || rows[0].ACLPolicyID != "" || rows[0].V1 != "*" || rows[0].V2 != "*" || rows[0].V3 != EffectAllow {
		t.Fatalf("DefaultPolicyRowsForDomains() = %+v, want only the global admin row", rows)
	}
	if rows := DefaultPolicyRowsForDomains("d1", "d2"); len(rows) != 47 {
		t.Fatalf("DefaultPolicyRowsForDomains(d1,d2) returned %d rows, want 47", len(rows))
	}
	if rows := DefaultPolicyRowsForDomains("d1", "d1"); len(rows) != 24 {
		t.Fatalf("DefaultPolicyRowsForDomains(d1,d1) returned %d rows, want 24", len(rows))
	}
}

func TestExplicitDenyOverridesAllow(t *testing.T) {
	e := newTestEnforcer(t, "acl_5")
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead); err != nil || !ok {
		t.Fatalf("precondition: rd-agent read allowed: ok=%v err=%v", ok, err)
	}
	if ok, err := e.AddPolicy(Deny(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead)); err != nil || !ok {
		t.Fatalf("AddPolicy(deny): ok=%v err=%v", ok, err)
	}
	if ok, err := e.AddPolicy(Deny(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead)); err != nil || ok {
		t.Fatalf("duplicate deny should return false, nil: ok=%v err=%v", ok, err)
	}
	checks := []struct {
		name string
		obj  string
		act  string
		want bool
	}{
		{"denied read on secret", "knowledge/secret-proj", ActionRead, false},
		{"other object still allowed", "knowledge/project-alpha", ActionRead, true},
		{"other action on secret allowed", "knowledge/secret-proj", ActionSearch, true},
		{"propose on secret allowed", "knowledge/secret-proj", ActionPropose, true},
	}
	for _, tc := range checks[:4] {
		ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", tc.obj, tc.act)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if ok != tc.want {
			t.Errorf("%s: Enforce = %v, want %v", tc.name, ok, tc.want)
		}
	}
	// The deny rule is scoped to role:rd-agent, so reviewer is unaffected.
	if ok, err := e.Enforce(RoleSubject(RoleReviewer), "acl_5", "knowledge/secret-proj", ActionRead); err != nil || !ok {
		t.Fatalf("deny must not affect other roles: ok=%v err=%v", ok, err)
	}
	if ok, err := e.RemovePolicy(Deny(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead)); err != nil || !ok {
		t.Fatalf("RemovePolicy(deny): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead); err != nil || !ok {
		t.Fatalf("after removing deny, rd-agent read secret must be allowed: ok=%v err=%v", ok, err)
	}
	if ok, err := e.RemovePolicy(Deny(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead)); err != nil || ok {
		t.Fatalf("removing a missing policy should return false, nil: ok=%v err=%v", ok, err)
	}
}

func TestRoleBindingsAndKeySubjectPolicies(t *testing.T) {
	e := newTestEnforcer(t, "acl_5")
	if ok, err := e.AddRoleBinding("key_42", RoleRDAgent, "acl_5"); err != nil || !ok {
		t.Fatalf("AddRoleBinding: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_42", "acl_5", "knowledge/project-alpha", ActionRead); err != nil || !ok {
		t.Fatalf("bound key should inherit rd-agent read: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_42", "acl_6", "knowledge/project-alpha", ActionRead); err != nil || ok {
		t.Fatalf("binding must be scoped to its domain: ok=%v err=%v", ok, err)
	}
	// A key-specific deny overrides the role-derived allow.
	if ok, err := e.AddPolicy(Deny("key:key_42", "acl_5", "knowledge/secret-proj", ActionRead)); err != nil || !ok {
		t.Fatalf("AddPolicy(key deny): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_42", "acl_5", "knowledge/secret-proj", ActionRead); err != nil || ok {
		t.Fatalf("key-specific deny must override role allow: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_42", "acl_5", "knowledge/project-alpha", ActionRead); err != nil || !ok {
		t.Fatalf("other objects remain allowed: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionRead); err != nil || !ok {
		t.Fatalf("role policy itself is unchanged by the key deny: ok=%v err=%v", ok, err)
	}
	if got := e.RoleBindings(); len(got) != 1 || got[0] != (RoleBindingRow{Subject: "key:key_42", Role: RoleRDAgent, ACLPolicyID: "acl_5"}) {
		t.Fatalf("RoleBindings() = %+v", got)
	}
	if ok, err := e.AddRoleBinding("key:key_42", RoleRDAgent, "acl_5"); err != nil || ok {
		t.Fatalf("duplicate AddRoleBinding should return false, nil: ok=%v err=%v", ok, err)
	}
	if ok, err := e.RemoveRoleBinding("key:key_42", RoleRDAgent, "acl_5"); err != nil || !ok {
		t.Fatalf("RemoveRoleBinding: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_42", "acl_5", "knowledge/project-alpha", ActionRead); err != nil || ok {
		t.Fatalf("unbound key must be denied: ok=%v err=%v", ok, err)
	}
	// A global binding applies in every domain, including domains without
	// preset role rules (admin has a global rule).
	if ok, err := e.AddRoleBinding("user:u1", RoleAdmin, ""); err != nil || !ok {
		t.Fatalf("AddRoleBinding(global admin): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("user:u1", "acl_unseeded", "iam/key", ActionManage); err != nil || !ok {
		t.Fatalf("global admin binding must apply to any domain: ok=%v err=%v", ok, err)
	}
	if ok, err := e.AddRoleBinding("key_global", RoleRDAgent, ""); err != nil || !ok {
		t.Fatalf("AddRoleBinding(global rd-agent): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_global", "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("global rd-agent binding in seeded domain: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_global", "acl_unseeded", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Fatalf("global rd-agent binding in unseeded domain has no role rule: ok=%v err=%v", ok, err)
	}
	// A direct key:<id> allow rule works without a role binding.
	if ok, err := e.AddPolicy(Allow("key:key_direct", "acl_5", "knowledge/*", ActionRead)); err != nil || !ok {
		t.Fatalf("AddPolicy(direct key): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_direct", "acl_5", "knowledge/project-alpha", ActionRead); err != nil || !ok {
		t.Fatalf("direct key allow: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:key_direct", "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Fatalf("direct key allow is action-specific: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce("key:nobody", "acl_5", "knowledge/project-alpha", ActionRead); err != nil || ok {
		t.Fatalf("unknown key subject must be denied: ok=%v err=%v", ok, err)
	}
}

func TestReloadFromDBRows(t *testing.T) {
	e := newTestEnforcer(t, "acl_5")
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("precondition: default rd-agent must work before reload: ok=%v err=%v", ok, err)
	}
	rows := []PolicyRow{
		{ACLPolicyID: "acl_5", PType: "p", V0: "role:reviewer", V1: "knowledge/*", V2: "read", V3: "allow"},
		{ACLPolicyID: "acl_5", PType: "p", V0: "role:reviewer", V1: "knowledge/*", V2: "publish", V3: ""},
		{ACLPolicyID: "acl_5", PType: "p", V0: "key:key_42", V1: "knowledge/secret", V2: "read", V3: "deny"},
		{ACLPolicyID: "acl_5", PType: "g", V0: "key:key_42", V1: "role:reviewer"},
		{ACLPolicyID: "", PType: "p", V0: "role:admin", V1: "*", V2: "*", V3: "allow"},
		{ACLPolicyID: "", PType: "p", V0: "key:key_77", V1: "knowledge/*", V2: "read", V3: "allow"},
	}
	bindings := []RoleBindingRow{
		{Subject: "user:u9", Role: RoleReviewer, ACLPolicyID: "acl_5"},
		{Subject: "key:key_88", Role: RoleAdmin, ACLPolicyID: ""},
	}
	if err := e.Reload(rows, bindings); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	checks := []struct {
		name string
		sub  string
		dom  string
		obj  string
		act  string
		want bool
	}{
		{"binding grants reviewer read", "user:u9", "acl_5", "knowledge/x", ActionRead, true},
		{"binding does not grant search", "user:u9", "acl_5", "knowledge/x", ActionSearch, false},
		{"empty eft row means allow", "user:u9", "acl_5", "knowledge/x", ActionPublish, true},
		{"g row grants role to key", "key:key_42", "acl_5", "knowledge/x", ActionRead, true},
		{"explicit deny row for key wins", "key:key_42", "acl_5", "knowledge/secret", ActionRead, false},
		{"deny row is key-specific", "user:u9", "acl_5", "knowledge/secret", ActionRead, true},
		{"global p row applies to any domain", "key:key_77", "acl_any", "knowledge/x", ActionRead, true},
		{"global admin binding in another domain", "key:key_88", "acl_any", "iam/key", ActionManage, true},
		{"global admin p row", "role:admin", "acl_any", "config/activation", ActionConfig, true},
		{"unknown key denied", "key:key_999", "acl_5", "knowledge/x", ActionRead, false},
		{"old default rd-agent rule was replaced", "role:rd-agent", "acl_5", "knowledge/x", ActionSearch, false},
	}
	for _, tc := range checks {
		ok, err := e.Enforce(tc.sub, tc.dom, tc.obj, tc.act)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if ok != tc.want {
			t.Errorf("%s: Enforce = %v, want %v", tc.name, ok, tc.want)
		}
	}
	if got := len(e.Policies()); got != 5 {
		t.Fatalf("policy count after Reload = %d, want 5", got)
	}
	if got := len(e.RoleBindings()); got != 3 {
		t.Fatalf("role binding count after Reload = %d, want 3", got)
	}

	invalid := []struct {
		name     string
		policies []PolicyRow
		bindings []RoleBindingRow
	}{
		{"unsupported ptype", []PolicyRow{{PType: "x"}}, nil},
		{"empty ptype", []PolicyRow{{V0: "role:reviewer"}}, nil},
		{"missing p subject", []PolicyRow{{PType: "p", ACLPolicyID: "acl_5", V1: "knowledge/*", V2: "read"}}, nil},
		{"missing p object", []PolicyRow{{PType: "p", ACLPolicyID: "acl_5", V0: "role:reviewer", V2: "read"}}, nil},
		{"missing p action", []PolicyRow{{PType: "p", ACLPolicyID: "acl_5", V0: "role:reviewer", V1: "knowledge/*"}}, nil},
		{"bad effect", []PolicyRow{{PType: "p", ACLPolicyID: "acl_5", V0: "role:reviewer", V1: "knowledge/*", V2: "read", V3: "maybe"}}, nil},
		{"g row without role", []PolicyRow{{PType: "g", V0: "key:x"}}, nil},
		{"binding without subject", nil, []RoleBindingRow{{Role: "reviewer", ACLPolicyID: "acl_5"}}},
		{"binding without role", nil, []RoleBindingRow{{Subject: "key:x", ACLPolicyID: "acl_5"}}},
	}
	for _, tc := range invalid {
		t.Run("invalid reload/"+tc.name, func(t *testing.T) {
			err := e.Reload(tc.policies, tc.bindings)
			if err == nil {
				t.Fatal("Reload succeeded, want error")
			}
			if !errors.Is(err, ErrInvalidPolicy) {
				t.Fatalf("error %v does not wrap ErrInvalidPolicy", err)
			}
			// The previous policy must be intact after a failed reload.
			if got := len(e.Policies()); got != 5 {
				t.Fatalf("policy count after failed reload = %d, want 5", got)
			}
			if got := len(e.RoleBindings()); got != 3 {
				t.Fatalf("binding count after failed reload = %d, want 3", got)
			}
			if ok, err := e.Enforce("user:u9", "acl_5", "knowledge/x", ActionRead); err != nil || !ok {
				t.Fatalf("policy changed after failed reload: ok=%v err=%v", ok, err)
			}
		})
	}

	// Reload with nothing clears every rule (default deny).
	if err := e.Reload(nil, nil); err != nil {
		t.Fatalf("Reload(empty): %v", err)
	}
	if got := len(e.Policies()); got != 0 {
		t.Fatalf("policy count after empty Reload = %d, want 0", got)
	}
	if got := len(e.RoleBindings()); got != 0 {
		t.Fatalf("binding count after empty Reload = %d, want 0", got)
	}
	if ok, err := e.Enforce("role:admin", "acl_5", "iam/key", ActionManage); err != nil || ok {
		t.Fatalf("empty policy must deny admin: ok=%v err=%v", ok, err)
	}
	if err := e.EnsureDomain("acl_5"); err != nil {
		t.Fatalf("EnsureDomain after empty Reload: %v", err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("EnsureDomain must restore preset rules: ok=%v err=%v", ok, err)
	}
}

func TestPolicyRowsAndBindingSubjectHelpers(t *testing.T) {
	row := PolicyRowFromRule(Allow(RoleSubject(RoleWebUser), "acl_5", "knowledge/*", ActionRead))
	want := PolicyRow{ACLPolicyID: "acl_5", PType: "p", V0: "role:web-user", V1: "knowledge/*", V2: "read", V3: "allow"}
	if row != want {
		t.Fatalf("PolicyRowFromRule = %+v, want %+v", row, want)
	}
	global := PolicyRowFromRule(Allow(RoleSubject(RoleAdmin), "", ResourceWildcard, ActionWildcard))
	if global.ACLPolicyID != "" || global.V0 != "role:admin" || global.V1 != "*" || global.V2 != "*" || global.V3 != "allow" {
		t.Fatalf("global PolicyRowFromRule = %+v", global)
	}
	if rules := DefaultPoliciesForDomain(""); len(rules) != 24 {
		t.Fatalf("DefaultPoliciesForDomain(empty) returned %d rules, want 24 global-template rules", len(rules))
	}

	subjects := []struct {
		in   string
		want string
	}{
		{"key_42", "key:key_42"},
		{"key:key_42", "key:key_42"},
		{"user:u1", "user:u1"},
		{"role:admin", "role:admin"},
		{"svc:worker", "svc:worker"},
		{"  user:u1  ", "user:u1"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range subjects {
		if got := NormalizeBindingSubject(tc.in); got != tc.want {
			t.Errorf("NormalizeBindingSubject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEnforcePrincipalAndScopes(t *testing.T) {
	e := newTestEnforcer(t, "acl_5")
	base := domain.APIKey{ID: "key_abc", Name: "agent-1", Role: RoleRDAgent, ACLPolicyID: "acl_5", Status: "active"}
	makePrincipal := func(scopes ...string) Principal {
		k := base
		k.Scopes = scopes
		return PrincipalFromAPIKey(k)
	}
	pAll := makePrincipal()
	if pAll.Subject() != "key:key_abc" || pAll.RoleSubject() != "role:rd-agent" {
		t.Fatalf("principal subjects = %q / %q", pAll.Subject(), pAll.RoleSubject())
	}
	allowCases := []struct {
		name string
		p    Principal
		dom  string
		obj  string
		act  string
		tool string
		want bool
	}{
		{"unrestricted search", pAll, "acl_5", "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"unrestricted read", pAll, "acl_5", "knowledge/project-alpha", ActionRead, "get_evidence", true},
		{"unrestricted propose", pAll, "acl_5", "knowledge/project-alpha", ActionPropose, "propose_knowledge", true},
		{"casbin denies publish", pAll, "acl_5", "knowledge/project-alpha", ActionPublish, "commit_knowledge", false},
		{"casbin denies manage", pAll, "acl_5", "iam/key", ActionManage, "manage_api_key", false},
		{"rd-agent reads code repo", pAll, "acl_5", "code_repo/12", ActionRead, "get_code_context", true},
		{"rd-agent cannot maintain system", pAll, "acl_5", "system/maintain", ActionMaintain, "", false},
		{"unseeded domain denied", pAll, "acl_other", "knowledge/project-alpha", ActionSearch, "search_knowledge", false},
	}
	for _, tc := range allowCases {
		got, err := e.Allowed(tc.p, tc.dom, tc.obj, tc.act, tc.tool)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Scope whitelist narrows Casbin: only search_knowledge is permitted.
	pSearch := makePrincipal("search_knowledge")
	scopeCases := []struct {
		name string
		p    Principal
		obj  string
		act  string
		tool string
		want bool
	}{
		{"tool+action in scopes", pSearch, "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"read denied by scopes", pSearch, "knowledge/project-alpha", ActionRead, "get_knowledge", false},
		{"propose denied by scopes", pSearch, "knowledge/project-alpha", ActionPropose, "propose_knowledge", false},
		{"other search tool denied by scopes", pSearch, "code_repo/12", ActionSearch, "search_code", false},
		{"action-only check via tool entry", pSearch, "knowledge/project-alpha", ActionSearch, "", true},
		{"read action-only denied", pSearch, "knowledge/project-alpha", ActionRead, "", false},
	}
	for _, tc := range scopeCases {
		got, err := e.Allowed(tc.p, "acl_5", tc.obj, tc.act, tc.tool)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
	}

	// A resource:action scope only covers that resource type.
	pRead := makePrincipal("knowledge:read")
	groupCases := []struct {
		name string
		obj  string
		act  string
		tool string
		want bool
	}{
		{"knowledge read via tool", "knowledge/project-alpha", ActionRead, "get_knowledge", true},
		{"knowledge read via evidence", "knowledge/project-alpha", ActionRead, "get_evidence", true},
		{"knowledge search denied by scope", "knowledge/project-alpha", ActionSearch, "search_knowledge", false},
		{"code_repo read denied by resource scope", "code_repo/12", ActionRead, "get_code_context", false},
		{"publish denied by scope", "knowledge/project-alpha", ActionPublish, "commit_knowledge", false},
	}
	for _, tc := range groupCases {
		got, err := e.Allowed(pRead, "acl_5", tc.obj, tc.act, tc.tool)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Reviewer with read-only tool scopes: Casbin would allow publish, scopes deny it.
	reviewer := PrincipalFromAPIKey(domain.APIKey{
		ID: "key_rev", Name: "reviewer-1", Role: RoleReviewer, ACLPolicyID: "acl_5", Status: "active",
		Scopes: []string{"search_knowledge", "propose_knowledge"},
	})
	reviewCases := []struct {
		obj  string
		act  string
		tool string
		want bool
	}{
		{"knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"knowledge/project-alpha", ActionPropose, "propose_knowledge", true},
		{"knowledge/project-alpha", ActionRead, "get_knowledge", false},
		{"knowledge/project-alpha", ActionPublish, "commit_knowledge", false},
		{"knowledge/project-alpha", ActionApprove, "resolve_decision", false},
	}
	for _, tc := range reviewCases {
		got, err := e.Allowed(reviewer, "acl_5", tc.obj, tc.act, tc.tool)
		if err != nil {
			t.Fatalf("reviewer %s %s: %v", tc.act, tc.tool, err)
		}
		if got != tc.want {
			t.Errorf("reviewer %s/%s: Allowed = %v, want %v", tc.act, tc.tool, got, tc.want)
		}
	}

	// A wildcard scope grants nothing beyond Casbin.
	admin := PrincipalFromAPIKey(domain.APIKey{
		ID: "key_admin", Name: "admin-1", Role: RoleAdmin, ACLPolicyID: "acl_5", Status: "active", Scopes: []string{"*"},
	})
	if ok, err := e.Allowed(admin, "acl_5", "iam/key", ActionManage, "manage_api_key"); err != nil || !ok {
		t.Fatalf("admin with wildcard scope: ok=%v err=%v", ok, err)
	}
	rdWildcard := makePrincipal("*")
	if ok, err := e.Allowed(rdWildcard, "acl_5", "iam/key", ActionManage, "manage_api_key"); err != nil || ok {
		t.Fatalf("scopes cannot grant an action Casbin denies: ok=%v err=%v", ok, err)
	}

	// Explicit key deny overrides the role allow inside Allowed as well.
	if ok, err := e.AddPolicy(Deny(pAll.Subject(), "acl_5", "knowledge/secret-proj", ActionSearch)); err != nil || !ok {
		t.Fatalf("AddPolicy(deny): ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(pAll, "acl_5", "knowledge/secret-proj", ActionSearch, "search_knowledge"); err != nil || ok {
		t.Fatalf("key deny must override role allow in Allowed: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(pAll, "acl_5", "knowledge/project-alpha", ActionSearch, "search_knowledge"); err != nil || !ok {
		t.Fatalf("other object remains allowed: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/secret-proj", ActionSearch); err != nil || !ok {
		t.Fatalf("key deny must not change role rule: ok=%v err=%v", ok, err)
	}

	// A user principal with an admin role is authorized by the role subject.
	user := Principal{Kind: ActorTypeUser, ID: "u-1", Role: RoleAdmin}
	if ok, err := e.EnforcePrincipal(user, "acl_5", "iam/key", ActionManage); err != nil || !ok {
		t.Fatalf("user with admin role: ok=%v err=%v", ok, err)
	}
	if ok, err := e.Allowed(user, "acl_any", "audit/log", ActionRead, ""); err != nil || !ok {
		t.Fatalf("user with admin role in any domain: ok=%v err=%v", ok, err)
	}
	// A principal without role and without matching key policy is denied.
	noRole := Principal{Kind: ActorTypeAPIKey, ID: "key_norole"}
	if ok, err := e.EnforcePrincipal(noRole, "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Fatalf("no-role principal must be denied: ok=%v err=%v", ok, err)
	}
	var zero Principal
	if ok, err := e.EnforcePrincipal(zero, "acl_5", "knowledge/project-alpha", ActionSearch); err != nil || ok {
		t.Fatalf("zero principal must be denied: ok=%v err=%v", ok, err)
	}
}

func TestAllowedDomains(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b")
	rd := PrincipalFromAPIKey(domain.APIKey{
		ID: "key_rd", Name: "rd", Role: RoleRDAgent, ACLPolicyID: "acl_a", Status: "active", Scopes: []string{"search_knowledge"},
	})
	// The default role matrix is seeded into every ACL domain, so Casbin alone
	// would allow rd-agent to search/read acl_b as well. Non-admin principals
	// are confined to the ACL policy they are bound to: only acl_a may be
	// returned even when every ACL is supplied as a candidate.
	got, err := e.AllowedDomains(rd, "knowledge/*", []string{ActionSearch, ActionRead}, []string{"acl_a", "acl_b", "acl_c", "acl_a"})
	if err != nil {
		t.Fatalf("AllowedDomains: %v", err)
	}
	if want := []string{"acl_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains = %v, want %v (non-admin must only get its own ACL)", got, want)
	}
	// Candidate order is preserved and the own ACL is still deduplicated when
	// it appears after other (cross-ACL) candidates.
	got, err = e.AllowedDomains(rd, "knowledge/*", []string{ActionSearch}, []string{"acl_b", "acl_c", "acl_a", "acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains(own ACL last): %v", err)
	}
	if want := []string{"acl_a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowedDomains(own ACL last) = %v, want %v", got, want)
	}
	// Empty acts defaults to search/read; cross-ACL candidates are never
	// returned, and there is no fallback to the own ACL when it is absent from
	// the candidates.
	got, err = e.AllowedDomains(rd, "knowledge/*", nil, []string{"acl_b", "acl_c"})
	if err != nil {
		t.Fatalf("AllowedDomains(default acts): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("AllowedDomains(default acts) = %v, want none", got)
	}
	// The scope whitelist filters actions too: publish is not in scopes.
	got, err = e.AllowedDomains(rd, "knowledge/*", []string{ActionPublish}, []string{"acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains(publish): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("AllowedDomains(publish) = %v, want none", got)
	}
	// Every non-admin role is confined to its own ACL domain.
	for _, role := range []string{RoleRDAgent, RoleReviewer, RoleWebUser, RoleMaintenanceBot} {
		p := PrincipalFromAPIKey(domain.APIKey{ID: "key_" + role, Name: role, Role: role, ACLPolicyID: "acl_a", Status: "active"})
		got, err := e.AllowedDomains(p, "knowledge/*", []string{ActionSearch, ActionRead}, []string{"acl_a", "acl_b"})
		if err != nil {
			t.Fatalf("AllowedDomains(%s): %v", role, err)
		}
		if want := []string{"acl_a"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s AllowedDomains = %v, want %v", role, got, want)
		}
	}
	// A non-admin principal with no ACL binding (or an explicit "*" binding)
	// gets no domains at all, even if "*" is supplied as a candidate.
	for _, aclID := range []string{"", "  ", "*"} {
		noACL := Principal{Kind: ActorTypeAPIKey, ID: "key_noacl", Role: RoleRDAgent, ACLPolicyID: aclID, Status: KeyStatusActive}
		got, err := e.AllowedDomains(noACL, "knowledge/*", nil, []string{"acl_a", "acl_b", "*"})
		if err != nil {
			t.Fatalf("AllowedDomains(no ACL %q): %v", aclID, err)
		}
		if len(got) != 0 {
			t.Errorf("AllowedDomains(no ACL %q) = %v, want none", aclID, got)
		}
	}
	// Admin remains global: every candidate, deduplicated and in candidate
	// order, regardless of its own ACLPolicyID.
	admins := []Principal{
		{Kind: ActorTypeAPIKey, ID: "key_admin", Role: RoleAdmin, Status: KeyStatusActive},
		PrincipalFromAPIKey(domain.APIKey{ID: "key_admin2", Name: "admin2", Role: RoleAdmin, ACLPolicyID: "acl_a", Status: "active"}),
	}
	for _, admin := range admins {
		got, err = e.AllowedDomains(admin, "knowledge/*", []string{ActionRead}, []string{"acl_a", "acl_z", "acl_a"})
		if err != nil {
			t.Fatalf("AllowedDomains(admin): %v", err)
		}
		if want := []string{"acl_a", "acl_z"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("AllowedDomains(admin) = %v, want %v", got, want)
		}
	}
	// An explicit deny in the own domain removes it from the projection; the
	// other seeded domain remains inaccessible.
	if _, err := e.AddPolicy(Deny(RoleSubject(RoleRDAgent), "acl_a", "knowledge/secret", ActionSearch)); err != nil {
		t.Fatalf("AddPolicy(deny): %v", err)
	}
	got, err = e.AllowedDomains(rd, "knowledge/secret", []string{ActionSearch}, []string{"acl_a", "acl_b"})
	if err != nil {
		t.Fatalf("AllowedDomains(deny): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("AllowedDomains(deny) = %v, want none", got)
	}
}

func TestNonAdminPrincipalConfinedToOwnACL(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b")
	// Precondition: the default matrix is seeded in both domains, so a raw
	// role check is allowed in acl_b. The leak came from using that role check
	// for a principal bound to another ACL.
	if ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_b", "knowledge/project-alpha", ActionSearch); err != nil || !ok {
		t.Fatalf("precondition: rd-agent must be seeded in acl_b: ok=%v err=%v", ok, err)
	}
	rdA := PrincipalFromAPIKey(domain.APIKey{ID: "key_rd_a", Name: "rd-a", Role: RoleRDAgent, ACLPolicyID: "acl_a", Status: "active"})
	// A principal bound to acl_a has no permission in acl_b, even though Casbin
	// has an allow rule for its role there.
	if ok, err := e.Allowed(rdA, "acl_b", "knowledge/project-alpha", ActionSearch, "search_knowledge"); err != nil || ok {
		t.Fatalf("Allowed(rd-a, acl_b) = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.EnforcePrincipal(rdA, "acl_b", "knowledge/project-alpha", ActionRead); err != nil || ok {
		t.Fatalf("EnforcePrincipal(rd-a, acl_b) = %v, %v; want false, nil", ok, err)
	}
	if ok, err := e.Allowed(rdA, "acl_b", "knowledge/secret-proj", ActionSearch, "search_knowledge"); err != nil || ok {
		t.Fatalf("Allowed(rd-a, acl_b secret) = %v, %v; want false, nil", ok, err)
	}
	// Its own domain stays readable.
	if ok, err := e.Allowed(rdA, "acl_a", "knowledge/project-alpha", ActionSearch, "search_knowledge"); err != nil || !ok {
		t.Fatalf("Allowed(rd-a, acl_a) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := e.EnforcePrincipal(rdA, "acl_a", "knowledge/project-alpha", ActionRead); err != nil || !ok {
		t.Fatalf("EnforcePrincipal(rd-a, acl_a) = %v, %v; want true, nil", ok, err)
	}
	// A non-admin principal without an ACL binding cannot read any domain,
	// including the global "*" domain.
	noACL := Principal{Kind: ActorTypeAPIKey, ID: "key_noacl", Role: RoleRDAgent, Status: KeyStatusActive}
	for _, dom := range []string{"", "*", "acl_a"} {
		if ok, err := e.Allowed(noACL, dom, "knowledge/project-alpha", ActionSearch, ""); err != nil || ok {
			t.Errorf("Allowed(no ACL, %q) = %v, %v; want false, nil", dom, ok, err)
		}
		if ok, err := e.EnforcePrincipal(noACL, dom, "knowledge/project-alpha", ActionSearch); err != nil || ok {
			t.Errorf("EnforcePrincipal(no ACL, %q) = %v, %v; want false, nil", dom, ok, err)
		}
	}
	// Admin remains global, including keys with or without an ACL binding.
	for _, admin := range []Principal{
		PrincipalFromAPIKey(domain.APIKey{ID: "key_admin", Name: "admin", Role: RoleAdmin, ACLPolicyID: "acl_a", Status: "active"}),
		{Kind: ActorTypeAPIKey, ID: "key_admin_global", Role: RoleAdmin, Status: KeyStatusActive},
	} {
		if ok, err := e.Allowed(admin, "acl_b", "knowledge/project-alpha", ActionSearch, "search_knowledge"); err != nil || !ok {
			t.Errorf("Allowed(admin, acl_b) = %v, %v; want true, nil", ok, err)
		}
		if ok, err := e.EnforcePrincipal(admin, "acl_b", "iam/key", ActionManage); err != nil || !ok {
			t.Errorf("EnforcePrincipal(admin, acl_b) = %v, %v; want true, nil", ok, err)
		}
	}
}

func TestConcurrentEnforceAndReload(t *testing.T) {
	e := newTestEnforcer(t, "acl_5")
	rows := DefaultPolicyRowsForDomains("acl_5")
	admin := PrincipalFromAPIKey(domain.APIKey{ID: "key_admin", Name: "admin", Role: RoleAdmin, ACLPolicyID: "acl_5", Status: "active"})
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	report := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				ok, err := e.Enforce(RoleSubject(RoleRDAgent), "acl_5", "knowledge/project-alpha", ActionSearch)
				if err != nil || !ok {
					report(fmt.Errorf("concurrent Enforce = %v, %v", ok, err))
					return
				}
				ok, err = e.Allowed(admin, "acl_5", "iam/key", ActionManage, "")
				if err != nil || !ok {
					report(fmt.Errorf("concurrent Allowed = %v, %v", ok, err))
					return
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if err := e.Reload(rows, nil); err != nil {
					report(fmt.Errorf("concurrent Reload: %w", err))
					return
				}
				if _, err := e.AddPolicy(Allow("key:key_tmp", "acl_5", "knowledge/*", ActionRead)); err != nil {
					report(fmt.Errorf("concurrent AddPolicy: %w", err))
					return
				}
				if _, err := e.RemovePolicy(Allow("key:key_tmp", "acl_5", "knowledge/*", ActionRead)); err != nil {
					report(fmt.Errorf("concurrent RemovePolicy: %w", err))
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if ok, err := e.Enforce(RoleSubject(RoleAdmin), "acl_5", "iam/key", ActionManage); err != nil || !ok {
		t.Fatalf("final state: admin manage = %v, %v", ok, err)
	}
}
