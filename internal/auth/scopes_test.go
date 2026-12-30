package auth

import (
	"reflect"
	"testing"
)

func TestParseScopes(t *testing.T) {
	good := []struct {
		name         string
		raw          string
		want         ScopeSet
		unrestricted bool
	}{
		{"null", "null", nil, true},
		{"empty bytes", "", nil, true},
		{"whitespace bytes", "  \n\t ", nil, true},
		{"empty array", "[]", nil, true},
		{"wildcard", `["*"]`, ScopeSet{"*"}, true},
		{"tools trimmed and deduped", `["search_knowledge", " get_knowledge ", "search_knowledge", ""]`, ScopeSet{"search_knowledge", "get_knowledge"}, false},
		{"colon entries", `["knowledge:read", "iam:*"]`, ScopeSet{"knowledge:read", "iam:*"}, false},
		{"wildcard among entries", `["search_knowledge", "*"]`, ScopeSet{"search_knowledge", "*"}, true},
	}
	for _, tc := range good {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseScopes([]byte(tc.raw))
			if err != nil {
				t.Fatalf("ParseScopes(%q): %v", tc.raw, err)
			}
			if !reflect.DeepEqual([]string(got), []string(tc.want)) {
				t.Fatalf("ParseScopes(%q) = %v, want %v", tc.raw, got, tc.want)
			}
			if got.Unrestricted() != tc.unrestricted {
				t.Fatalf("Unrestricted() = %v, want %v", got.Unrestricted(), tc.unrestricted)
			}
		})
	}
	bad := []string{
		`{}`,
		`"search_knowledge"`,
		`[1]`,
		`["search_knowledge",]`,
		`not json`,
		`[null]`,
		`["a", 2]`,
	}
	for _, raw := range bad {
		if got, err := ParseScopes([]byte(raw)); err == nil {
			t.Errorf("ParseScopes(%q) = %v, want error", raw, got)
		}
	}
}

func TestScopeSetUnrestricted(t *testing.T) {
	cases := []struct {
		name   string
		scopes ScopeSet
		want   bool
	}{
		{"nil", nil, true},
		{"empty", ScopeSet{}, true},
		{"wildcard", ScopeSet{"*"}, true},
		{"wildcard with entries", ScopeSet{"search_knowledge", " * "}, true},
		{"one tool", ScopeSet{"search_knowledge"}, false},
		{"empty string entry", ScopeSet{""}, false},
		{"normalized empty", NewScopeSet([]string{" ", ""}), true},
	}
	for _, tc := range cases {
		if got := tc.scopes.Unrestricted(); got != tc.want {
			t.Errorf("%s: Unrestricted() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestScopeSetAllows(t *testing.T) {
	cases := []struct {
		name   string
		scopes ScopeSet
		req    ScopeRequest
		want   bool
	}{
		{"nil unrestricted", nil, ScopeRequest{Tool: "search_knowledge", Action: "search"}, true},
		{"empty unrestricted", ScopeSet{}, ScopeRequest{Action: "manage"}, true},
		{"wildcard unrestricted", ScopeSet{"*"}, ScopeRequest{Tool: "anything"}, true},
		{"wildcard among entries", ScopeSet{"search_knowledge", "*"}, ScopeRequest{Tool: "get_knowledge"}, true},
		{"tool match with action", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "search_knowledge", Action: "search"}, true},
		{"tool match tool-only", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "search_knowledge"}, true},
		{"different tool denied", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "search_code", Action: "search"}, false},
		{"action inferred from tool entry", ScopeSet{"search_knowledge"}, ScopeRequest{Action: "search"}, true},
		{"different action denied", ScopeSet{"search_knowledge"}, ScopeRequest{Action: "read"}, false},
		{"tool mismatch despite action", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "get_knowledge", Action: "search"}, false},
		{"bare action", ScopeSet{"read"}, ScopeRequest{Tool: "get_knowledge", Action: "read"}, true},
		{"bare action inferred from tool", ScopeSet{"read"}, ScopeRequest{Tool: "get_knowledge"}, true},
		{"bare action other tool denied", ScopeSet{"read"}, ScopeRequest{Tool: "search_knowledge"}, false},
		{"tool entry specific", ScopeSet{"get_knowledge"}, ScopeRequest{Tool: "get_knowledge", Action: "read"}, true},
		{"tool entry not evidence", ScopeSet{"get_knowledge"}, ScopeRequest{Tool: "get_evidence", Action: "read"}, false},
		{"tool entry allows read action", ScopeSet{"get_knowledge"}, ScopeRequest{Action: "read"}, true},
		{"resource action via tool", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "get_knowledge"}, true},
		{"resource action via evidence", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "get_evidence"}, true},
		{"resource action wrong resource", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "get_code_context"}, false},
		{"resource action explicit resource", ScopeSet{"knowledge:read"}, ScopeRequest{Resource: "knowledge", Action: "read"}, true},
		{"resource action wrong explicit resource", ScopeSet{"knowledge:read"}, ScopeRequest{Resource: "code_repo", Action: "read"}, false},
		{"resource action action-only", ScopeSet{"knowledge:read"}, ScopeRequest{Action: "read"}, true},
		{"resource action wrong action", ScopeSet{"knowledge:read"}, ScopeRequest{Action: "search"}, false},
		{"resource action tool wrong action", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "search_knowledge"}, false},
		{"resource wildcard publish", ScopeSet{"knowledge:*"}, ScopeRequest{Resource: "knowledge", Action: "publish"}, true},
		{"resource wildcard search", ScopeSet{"knowledge:*"}, ScopeRequest{Resource: "knowledge", Action: "search"}, true},
		{"resource wildcard wrong resource", ScopeSet{"knowledge:*"}, ScopeRequest{Resource: "code_repo", Action: "search"}, false},
		{"resource wildcard tool", ScopeSet{"knowledge:*"}, ScopeRequest{Tool: "get_knowledge"}, true},
		{"resource wildcard code tool denied", ScopeSet{"knowledge:*"}, ScopeRequest{Tool: "search_code"}, false},
		{"resource wildcard action-only", ScopeSet{"knowledge:*"}, ScopeRequest{Action: "read"}, true},
		{"tool action pair", ScopeSet{"get_knowledge:read"}, ScopeRequest{Tool: "get_knowledge", Action: "read"}, true},
		{"tool action pair other tool", ScopeSet{"get_knowledge:read"}, ScopeRequest{Tool: "get_evidence", Action: "read"}, false},
		{"tool action pair tool-only", ScopeSet{"get_knowledge:read"}, ScopeRequest{Tool: "get_knowledge"}, true},
		{"tool action pair action-only", ScopeSet{"get_knowledge:read"}, ScopeRequest{Action: "read"}, true},
		{"tool action pair wrong action", ScopeSet{"get_knowledge:read"}, ScopeRequest{Action: "search"}, false},
		{"iam manage resource", ScopeSet{"iam:manage"}, ScopeRequest{Resource: "iam", Action: "manage"}, true},
		{"iam manage action-only", ScopeSet{"iam:manage"}, ScopeRequest{Action: "manage"}, true},
		{"iam manage wrong resource", ScopeSet{"iam:manage"}, ScopeRequest{Resource: "config", Action: "manage"}, false},
		{"iam manage explicit resource tool", ScopeSet{"iam:manage"}, ScopeRequest{Tool: "manage_api_key", Action: "manage", Resource: "iam"}, true},
		{"iam manage unknown tool no resource", ScopeSet{"iam:manage"}, ScopeRequest{Tool: "manage_api_key", Action: "manage"}, false},
		{"bare manage", ScopeSet{"manage"}, ScopeRequest{Action: "manage"}, true},
		{"manage tool with action", ScopeSet{"manage"}, ScopeRequest{Tool: "manage_api_key", Action: "manage"}, true},
		{"manage tool without action", ScopeSet{"manage"}, ScopeRequest{Tool: "manage_api_key"}, false},
		{"unmatched entry", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "get_evidence", Action: "read", Resource: "knowledge"}, false},
		{"tool entries do not leak across tools", ScopeSet{"get_evidence"}, ScopeRequest{Tool: "get_knowledge", Action: "read"}, false},

		// search_feedback has its own feedback action. New scopes grant it
		// without granting search; legacy "search"/"knowledge:search" keep
		// working for search_feedback only.
		{"feedback tool entry", ScopeSet{"search_feedback"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"bare feedback allows feedback", ScopeSet{"feedback"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"resource feedback allows feedback", ScopeSet{"knowledge:feedback"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"bare feedback denies search", ScopeSet{"feedback"}, ScopeRequest{Tool: "search_knowledge", Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"resource feedback denies search", ScopeSet{"knowledge:feedback"}, ScopeRequest{Tool: "search_knowledge", Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"legacy bare search allows feedback", ScopeSet{"search"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"legacy knowledge:search allows feedback", ScopeSet{"knowledge:search"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"legacy search allows search_feedback without explicit action", ScopeSet{"search"}, ScopeRequest{Tool: "search_feedback"}, true},
		{"legacy search denies feedback on code_repo", ScopeSet{"search"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceCodeRepo}, false},
		{"legacy search keeps search_knowledge unaffected", ScopeSet{"search"}, ScopeRequest{Tool: "search_knowledge", Action: ActionSearch, Resource: ResourceKnowledge}, true},
		{"legacy search keeps search_code unaffected", ScopeSet{"search"}, ScopeRequest{Tool: "search_code", Action: ActionSearch, Resource: ResourceCodeRepo}, true},
		{"legacy search denies code_repo tool", ScopeSet{"knowledge:search"}, ScopeRequest{Tool: "search_code", Action: ActionSearch, Resource: ResourceCodeRepo}, false},
		{"search_knowledge tool entry does not grant feedback", ScopeSet{"search_knowledge"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, false},
		{"read scope does not grant feedback", ScopeSet{"read"}, ScopeRequest{Tool: "search_feedback", Action: ActionFeedback, Resource: ResourceKnowledge}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scopes.Allows(tc.req); got != tc.want {
				t.Errorf("Allows(%+v) = %v, want %v", tc.req, got, tc.want)
			}
			if got := ScopeAllows([]string(tc.scopes), tc.req); got != tc.want {
				t.Errorf("ScopeAllows(%v, %+v) = %v, want %v", []string(tc.scopes), tc.req, got, tc.want)
			}
		})
	}
}

func TestScopeSetAllowsResourceType(t *testing.T) {
	cases := []struct {
		name   string
		scopes ScopeSet
		req    ScopeRequest
		want   bool
	}{
		// Code-repo tool entries must not satisfy knowledge operations, even
		// when the caller only supplies Action and Resource (Tool empty).
		{"search_code entry denies knowledge search", ScopeSet{"search_code"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"search_code entry denies knowledge read", ScopeSet{"search_code"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"get_code_context entry denies knowledge read", ScopeSet{"get_code_context"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"get_code_context entry denies knowledge search", ScopeSet{"get_code_context"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"code-repo tool entries deny knowledge", ScopeSet{"search_code", "get_code_context"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"search_code entry allows code_repo search", ScopeSet{"search_code"}, ScopeRequest{Action: ActionSearch, Resource: ResourceCodeRepo}, true},
		{"get_code_context entry allows code_repo read", ScopeSet{"get_code_context"}, ScopeRequest{Action: ActionRead, Resource: ResourceCodeRepo}, true},

		// Knowledge tool entries still satisfy knowledge without an explicit
		// Tool, and do not leak into code_repo.
		{"search_knowledge entry allows knowledge search", ScopeSet{"search_knowledge"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, true},
		{"search_knowledge entry denies knowledge read", ScopeSet{"search_knowledge"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"search_knowledge entry denies code_repo search", ScopeSet{"search_knowledge"}, ScopeRequest{Action: ActionSearch, Resource: ResourceCodeRepo}, false},
		{"get_knowledge entry allows knowledge read", ScopeSet{"get_knowledge"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, true},
		{"get_knowledge entry denies knowledge search", ScopeSet{"get_knowledge"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"get_knowledge entry denies code_repo read", ScopeSet{"get_knowledge"}, ScopeRequest{Action: ActionRead, Resource: ResourceCodeRepo}, false},
		{"get_evidence entry allows knowledge read", ScopeSet{"get_evidence"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, true},

		// Exact tool entries are bound to the tool's canonical resource when
		// the request explicitly names a contradictory resource.
		{"exact search_code tool denies knowledge search", ScopeSet{"search_code"}, ScopeRequest{Tool: "search_code", Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"exact get_code_context tool denies knowledge read", ScopeSet{"get_code_context"}, ScopeRequest{Tool: "get_code_context", Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"exact get_knowledge tool denies code_repo read", ScopeSet{"get_knowledge"}, ScopeRequest{Tool: "get_knowledge", Action: ActionRead, Resource: ResourceCodeRepo}, false},
		{"exact get_knowledge tool allows knowledge read", ScopeSet{"get_knowledge"}, ScopeRequest{Tool: "get_knowledge", Action: ActionRead, Resource: ResourceKnowledge}, true},
		{"exact search_code tool allows code_repo search", ScopeSet{"search_code"}, ScopeRequest{Tool: "search_code", Action: ActionSearch, Resource: ResourceCodeRepo}, true},

		// Colon entries: both "resource:action" and "tool:action" forms respect
		// the requested resource type.
		{"search_code action pair denies knowledge search", ScopeSet{"search_code:search"}, ScopeRequest{Tool: "search_code", Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"get_code_context action pair denies knowledge read", ScopeSet{"get_code_context:read"}, ScopeRequest{Tool: "get_code_context", Action: ActionRead, Resource: ResourceKnowledge}, false},
		{"get_knowledge action pair allows knowledge read", ScopeSet{"get_knowledge:read"}, ScopeRequest{Tool: "get_knowledge", Action: ActionRead, Resource: ResourceKnowledge}, true},
		{"code_repo resource action denies knowledge search", ScopeSet{"code_repo:*"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"code_repo resource action allows code_repo read", ScopeSet{"code_repo:read"}, ScopeRequest{Action: ActionRead, Resource: ResourceCodeRepo}, true},
		{"knowledge resource action denies code_repo read", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "get_code_context", Action: ActionRead, Resource: ResourceCodeRepo}, false},

		// Documented action-only and resource:action forms continue to work.
		{"bare read allows knowledge read", ScopeSet{"read"}, ScopeRequest{Action: ActionRead, Resource: ResourceKnowledge}, true},
		{"bare search allows knowledge search", ScopeSet{"search"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, true},
		{"bare read denies knowledge search", ScopeSet{"read"}, ScopeRequest{Action: ActionSearch, Resource: ResourceKnowledge}, false},
		{"knowledge:read allows knowledge read via get_knowledge", ScopeSet{"knowledge:read"}, ScopeRequest{Tool: "get_knowledge", Action: ActionRead, Resource: ResourceKnowledge}, true},
		{"knowledge:* allows knowledge search", ScopeSet{"knowledge:*"}, ScopeRequest{Tool: "search_knowledge", Action: ActionSearch, Resource: ResourceKnowledge}, true},
		{"bare feedback allows knowledge feedback", ScopeSet{"feedback"}, ScopeRequest{Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"knowledge:feedback allows knowledge feedback", ScopeSet{"knowledge:feedback"}, ScopeRequest{Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"legacy search allows knowledge feedback", ScopeSet{"search"}, ScopeRequest{Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"legacy knowledge:search allows knowledge feedback", ScopeSet{"knowledge:search"}, ScopeRequest{Action: ActionFeedback, Resource: ResourceKnowledge}, true},
		{"legacy search denies code_repo feedback", ScopeSet{"search"}, ScopeRequest{Action: ActionFeedback, Resource: ResourceCodeRepo}, false},

		// Empty or wildcard resources impose no resource-type constraint.
		{"search_code entry allows unspecified resource", ScopeSet{"search_code"}, ScopeRequest{Action: ActionSearch}, true},
		{"get_code_context entry allows wildcard resource", ScopeSet{"get_code_context"}, ScopeRequest{Action: ActionRead, Resource: ResourceWildcard}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scopes.Allows(tc.req); got != tc.want {
				t.Errorf("Allows(%+v) = %v, want %v", tc.req, got, tc.want)
			}
		})
	}
}

// TestScopeResourceBoundariesThroughAllowed exercises the scope + Casbin
// intersection used by the HTTP/MCP gates: code-repo tool scopes must not
// project knowledge ACLs or authorize knowledge operations, while knowledge
// tool, action-only and resource:action scopes keep working.
func TestScopeResourceBoundariesThroughAllowed(t *testing.T) {
	e, err := NewEnforcer(WithDefaultRoles("acl_a", "acl_b"))
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}
	principal := func(scopes ...string) Principal {
		return Principal{
			Kind: ActorTypeAPIKey, ID: "key_scope_boundary", Name: "scope-boundary",
			Role: RoleRDAgent, ACLPolicyID: "acl_a", Status: KeyStatusActive,
			Scopes: NewScopeSet(scopes),
		}
	}

	allowedCases := []struct {
		name   string
		scopes []string
		obj    string
		act    string
		tool   string
		want   bool
	}{
		{"search_code denies knowledge search", []string{"search_code"}, "knowledge/project-alpha", ActionSearch, "", false},
		{"search_code denies knowledge read", []string{"search_code"}, "knowledge/project-alpha", ActionRead, "", false},
		{"get_code_context denies knowledge read", []string{"get_code_context"}, "knowledge/project-alpha", ActionRead, "", false},
		{"get_code_context denies knowledge read via tool", []string{"get_code_context"}, "knowledge/project-alpha", ActionRead, "get_code_context", false},
		{"search_code still allows code_repo search", []string{"search_code"}, "code_repo/12", ActionSearch, "search_code", true},
		{"get_code_context still allows code_repo read", []string{"get_code_context"}, "code_repo/12", ActionRead, "get_code_context", true},
		{"search_knowledge allows knowledge search", []string{"search_knowledge"}, "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"search_knowledge denies knowledge read", []string{"search_knowledge"}, "knowledge/project-alpha", ActionRead, "get_knowledge", false},
		{"get_knowledge allows knowledge read", []string{"get_knowledge"}, "knowledge/project-alpha", ActionRead, "get_knowledge", true},
		{"get_knowledge allows read gate without tool", []string{"get_knowledge"}, "knowledge/project-alpha", ActionRead, "", true},
		{"get_knowledge denies knowledge search", []string{"get_knowledge"}, "knowledge/project-alpha", ActionSearch, "", false},
		{"action-only read allows knowledge read", []string{"read"}, "knowledge/project-alpha", ActionRead, "get_knowledge", true},
		{"resource:action read allows knowledge read", []string{"knowledge:read"}, "knowledge/project-alpha", ActionRead, "get_knowledge", true},
		{"resource:action search allows knowledge search", []string{"knowledge:search"}, "knowledge/project-alpha", ActionSearch, "", true},
		{"search_feedback tool allows feedback", []string{"search_feedback"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", true},
		{"feedback action allows feedback", []string{"feedback"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", true},
		{"knowledge:feedback allows feedback", []string{"knowledge:feedback"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", true},
		{"feedback action denies search", []string{"feedback"}, "knowledge/project-alpha", ActionSearch, "search_knowledge", false},
		{"legacy search allows feedback", []string{"search"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", true},
		{"legacy knowledge:search allows feedback", []string{"knowledge:search"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", true},
		{"legacy search still allows search", []string{"search"}, "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"legacy search denies code_repo tool", []string{"knowledge:search"}, "code_repo/12", ActionSearch, "search_code", false},
		{"read scope denies feedback", []string{"read"}, "knowledge/project-alpha", ActionFeedback, "search_feedback", false},
		{"resource wildcard allows knowledge search", []string{"knowledge:*"}, "knowledge/project-alpha", ActionSearch, "search_knowledge", true},
		{"resource wildcard denies code_repo search", []string{"knowledge:*"}, "code_repo/12", ActionSearch, "search_code", false},
	}
	for _, tc := range allowedCases {
		t.Run("Allowed/"+tc.name, func(t *testing.T) {
			got, err := e.Allowed(principal(tc.scopes...), "acl_a", tc.obj, tc.act, tc.tool)
			if err != nil {
				t.Fatalf("Allowed: %v", err)
			}
			if got != tc.want {
				t.Errorf("Allowed(scopes=%v obj=%s act=%s tool=%q) = %v, want %v", tc.scopes, tc.obj, tc.act, tc.tool, got, tc.want)
			}
		})
	}

	// AllowedDomains is the server-side ACL projection behind http gates and
	// search filters; it checks tool="" with obj knowledge/*, so a code-repo
	// tool scope must not project any knowledge ACL.
	domainCases := []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"search_code-only", []string{"search_code"}, nil},
		{"get_code_context-only", []string{"get_code_context"}, nil},
		{"code-repo tools combined", []string{"search_code", "get_code_context"}, nil},
		{"code_repo resource action", []string{"code_repo:read"}, nil},
		{"search_knowledge-only", []string{"search_knowledge"}, []string{"acl_a"}},
		{"get_knowledge-only", []string{"get_knowledge"}, []string{"acl_a"}},
		{"get_evidence-only", []string{"get_evidence"}, []string{"acl_a"}},
		{"action-only search", []string{"search"}, []string{"acl_a"}},
		{"action-only read", []string{"read"}, []string{"acl_a"}},
		{"knowledge:read", []string{"knowledge:read"}, []string{"acl_a"}},
		{"knowledge:search", []string{"knowledge:search"}, []string{"acl_a"}},
		{"knowledge:*", []string{"knowledge:*"}, []string{"acl_a"}},
		{"search_code plus search_knowledge", []string{"search_code", "search_knowledge"}, []string{"acl_a"}},
	}
	for _, tc := range domainCases {
		t.Run("AllowedDomains/"+tc.name, func(t *testing.T) {
			got, err := e.AllowedDomains(principal(tc.scopes...), "knowledge/*", []string{ActionSearch, ActionRead}, []string{"acl_a", "acl_b"})
			if err != nil {
				t.Fatalf("AllowedDomains: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("AllowedDomains(scopes=%v) = %v, want %v", tc.scopes, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("AllowedDomains(scopes=%v) = %v, want %v", tc.scopes, got, tc.want)
				}
			}
		})
	}
}

func TestScopeSetAllowsAction(t *testing.T) {
	cases := []struct {
		name   string
		scopes ScopeSet
		action string
		want   bool
	}{
		{"unrestricted", nil, "manage", true},
		{"tool entry search", ScopeSet{"search_knowledge"}, ActionSearch, true},
		{"tool entry not read", ScopeSet{"search_knowledge"}, ActionRead, false},
		{"tool entry not propose", ScopeSet{"search_knowledge"}, ActionPropose, false},
		{"resource read", ScopeSet{"knowledge:read"}, ActionRead, true},
		{"resource not search", ScopeSet{"knowledge:read"}, ActionSearch, false},
		{"resource wildcard", ScopeSet{"knowledge:*"}, ActionPublish, true},
		{"resource wildcard read", ScopeSet{"knowledge:*"}, ActionRead, true},
		{"bare action", ScopeSet{"read"}, ActionRead, true},
		{"bare action not search", ScopeSet{"read"}, ActionSearch, false},
		{"tool entry read", ScopeSet{"get_knowledge"}, ActionRead, true},
		{"tool entry read not search", ScopeSet{"get_knowledge"}, ActionSearch, false},
		{"feedback allows feedback action", ScopeSet{"feedback"}, ActionFeedback, true},
		{"knowledge:feedback allows feedback action", ScopeSet{"knowledge:feedback"}, ActionFeedback, true},
		{"feedback does not allow search action", ScopeSet{"feedback"}, ActionSearch, false},
		{"legacy search allows feedback action", ScopeSet{"search"}, ActionFeedback, true},
		{"legacy knowledge:search allows feedback action", ScopeSet{"knowledge:search"}, ActionFeedback, true},
		{"search_feedback tool allows feedback action", ScopeSet{"search_feedback"}, ActionFeedback, true},
		{"wildcard", ScopeSet{"*"}, ActionManage, true},
	}
	for _, tc := range cases {
		if got := tc.scopes.AllowsAction(tc.action); got != tc.want {
			t.Errorf("%s: AllowsAction(%q) = %v, want %v", tc.name, tc.action, got, tc.want)
		}
	}
}

func TestScopeSetAllowsTool(t *testing.T) {
	cases := []struct {
		name   string
		scopes ScopeSet
		tool   string
		want   bool
	}{
		{"unrestricted", nil, "anything", true},
		{"tool match", ScopeSet{"search_knowledge"}, "search_knowledge", true},
		{"other search tool denied", ScopeSet{"search_knowledge"}, "search_code", false},
		{"other action tool denied", ScopeSet{"search_knowledge"}, "get_knowledge", false},
		{"resource read covers get_knowledge", ScopeSet{"knowledge:read"}, "get_knowledge", true},
		{"resource read covers get_evidence", ScopeSet{"knowledge:read"}, "get_evidence", true},
		{"resource read does not cover code context", ScopeSet{"knowledge:read"}, "get_code_context", false},
		{"resource read does not cover search", ScopeSet{"knowledge:read"}, "search_knowledge", false},
		{"resource wildcard covers knowledge tools", ScopeSet{"knowledge:*"}, "search_knowledge", true},
		{"resource wildcard covers evidence", ScopeSet{"knowledge:*"}, "get_evidence", true},
		{"resource wildcard does not cover code tools", ScopeSet{"knowledge:*"}, "search_code", false},
		{"bare action covers read tools", ScopeSet{"read"}, "get_knowledge", true},
		{"bare action does not cover search tools", ScopeSet{"read"}, "search_knowledge", false},
		{"tool entry", ScopeSet{"get_knowledge"}, "get_knowledge", true},
		{"tool entry does not cover evidence", ScopeSet{"get_knowledge"}, "get_evidence", false},
		{"tool action pair", ScopeSet{"get_knowledge:read"}, "get_knowledge", true},
		{"tool action pair does not cover evidence", ScopeSet{"get_knowledge:read"}, "get_evidence", false},
		{"feedback covers search_feedback", ScopeSet{"feedback"}, "search_feedback", true},
		{"knowledge:feedback covers search_feedback", ScopeSet{"knowledge:feedback"}, "search_feedback", true},
		{"feedback does not cover search_knowledge", ScopeSet{"feedback"}, "search_knowledge", false},
		{"search_feedback tool entry covers itself", ScopeSet{"search_feedback"}, "search_feedback", true},
		{"legacy search covers search_feedback", ScopeSet{"search"}, "search_feedback", true},
		{"legacy knowledge:search covers search_feedback", ScopeSet{"knowledge:search"}, "search_feedback", true},
		{"legacy search keeps search_knowledge covered", ScopeSet{"search"}, "search_knowledge", true},
	}
	for _, tc := range cases {
		if got := tc.scopes.AllowsTool(tc.tool); got != tc.want {
			t.Errorf("%s: AllowsTool(%q) = %v, want %v", tc.name, tc.tool, got, tc.want)
		}
	}
}

func TestLookupTool(t *testing.T) {
	want := map[string]ToolSpec{
		"search_knowledge":         {Action: ActionSearch, Resource: ResourceKnowledge},
		"search_feedback":          {Action: ActionFeedback, Resource: ResourceKnowledge},
		"search_code":              {Action: ActionSearch, Resource: ResourceCodeRepo},
		"get_knowledge":            {Action: ActionRead, Resource: ResourceKnowledge},
		"get_evidence":             {Action: ActionRead, Resource: ResourceKnowledge},
		"get_knowledge_lineage":    {Action: ActionRead, Resource: ResourceKnowledge},
		"get_code_context":         {Action: ActionRead, Resource: ResourceCodeRepo},
		"propose_knowledge":        {Action: ActionPropose, Resource: ResourceKnowledge},
		"correct_knowledge":        {Action: ActionPropose, Resource: ResourceKnowledge},
		"submit_distillation_task": {Action: ActionPropose, Resource: ResourceKnowledge},
		"submit_turn_conclusion":   {Action: ActionPropose, Resource: ResourceKnowledge},
		"commit_knowledge":         {Action: ActionPublish, Resource: ResourceKnowledge},
		"expire_knowledge":         {Action: ActionPublish, Resource: ResourceKnowledge},
		"request_decision":         {Action: ActionApprove, Resource: ResourceKnowledge},
		"resolve_decision":         {Action: ActionApprove, Resource: ResourceKnowledge},
	}
	for name, spec := range want {
		got, ok := LookupTool(name)
		if !ok || got != spec {
			t.Errorf("LookupTool(%q) = %+v, %v; want %+v, true", name, got, ok, spec)
		}
		act, ok := ToolAction(name)
		if !ok || act != spec.Action {
			t.Errorf("ToolAction(%q) = %q, %v; want %q, true", name, act, ok, spec.Action)
		}
	}
	if spec, ok := LookupTool("analyze_change_impact"); ok {
		t.Errorf("undocumented workflow tool must not be mapped: %+v", spec)
	}
	if _, ok := ToolAction("nope"); ok {
		t.Error("unknown tool must not have an action")
	}
}

func TestNewScopeSetCopiesAndNormalizes(t *testing.T) {
	input := []string{" a ", "", "b", "a", "  "}
	set := NewScopeSet(input)
	if want := (ScopeSet{"a", "b"}); !reflect.DeepEqual(set, want) {
		t.Fatalf("NewScopeSet = %v, want %v", set, want)
	}
	input[0] = "mutated"
	if set[0] != "a" {
		t.Fatalf("NewScopeSet must copy its input, got %v", set)
	}
}
