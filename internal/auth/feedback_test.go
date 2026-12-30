package auth

import (
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
)

// TestFeedbackActionRoleMatrix verifies the independent feedback action across
// the preset role matrix, scoped keys and a custom role that has feedback but
// no search.
func TestFeedbackActionRoleMatrix(t *testing.T) {
	e := newTestEnforcer(t, "acl_a")

	roleCases := []struct {
		name string
		role string
		want bool
	}{
		{"rd-agent feedback", RoleRDAgent, true},
		{"reviewer feedback", RoleReviewer, true},
		{"web-user feedback", RoleWebUser, true},
		{"maintenance-bot feedback", RoleMaintenanceBot, false},
		{"admin feedback", RoleAdmin, true},
	}
	for _, tc := range roleCases {
		t.Run("role/"+tc.name, func(t *testing.T) {
			p := bindingPrincipal("key_"+tc.role, tc.role, "acl_a", nil)
			got, err := e.Allowed(p, "acl_a", "knowledge/*", ActionFeedback, "search_feedback")
			if err != nil {
				t.Fatalf("Allowed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Allowed(role=%s, feedback) = %v, want %v", tc.role, got, tc.want)
			}
			// Search remains governed by the search action only.
			search, err := e.Allowed(p, "acl_a", "knowledge/*", ActionSearch, "search_knowledge")
			if err != nil {
				t.Fatalf("Allowed(search): %v", err)
			}
			if !search {
				t.Fatalf("Allowed(role=%s, search) = false, want true", tc.role)
			}
		})
	}

	feedbackCases := []struct {
		name   string
		role   string
		scopes []string
		want   bool
	}{
		{"unrestricted rd-agent", RoleRDAgent, nil, true},
		{"legacy bare search scope", RoleRDAgent, []string{"search"}, true},
		{"legacy knowledge:search scope", RoleRDAgent, []string{"knowledge:search"}, true},
		{"new feedback scope", RoleRDAgent, []string{"feedback"}, true},
		{"new knowledge:feedback scope", RoleRDAgent, []string{"knowledge:feedback"}, true},
		{"tool name scope", RoleRDAgent, []string{"search_feedback"}, true},
		{"resource wildcard scope", RoleRDAgent, []string{"knowledge:*"}, true},
		{"read scope denied", RoleRDAgent, []string{"read"}, false},
		{"search_knowledge tool scope denied", RoleRDAgent, []string{"search_knowledge"}, false},
		{"search_code scope denied", RoleRDAgent, []string{"search_code"}, false},
		{"maintenance-bot with wildcard denied", RoleMaintenanceBot, []string{"*"}, false},
		{"maintenance-bot with feedback scope denied", RoleMaintenanceBot, []string{"feedback"}, false},
	}
	for _, tc := range feedbackCases {
		t.Run("scope/"+tc.name, func(t *testing.T) {
			p := bindingPrincipal("key_scope_"+tc.name, tc.role, "acl_a", tc.scopes)
			got, err := e.Allowed(p, "acl_a", "knowledge/*", ActionFeedback, "search_feedback")
			if err != nil {
				t.Fatalf("Allowed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Allowed(role=%s scopes=%v feedback) = %v, want %v", tc.role, tc.scopes, got, tc.want)
			}
		})
	}

	// A feedback-only scope grants feedback but never search (and vice versa
	// for the legacy search scope).
	feedbackOnly := bindingPrincipal("key_feedback_only", RoleRDAgent, "acl_a", []string{"feedback"})
	if ok, err := e.Allowed(feedbackOnly, "acl_a", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
		t.Fatalf("feedback scope feedback = %v, %v; want true", ok, err)
	}
	// rd-agent's feedback grant is knowledge-only: it is not widened to its
	// code_repo/* object range.
	if ok, err := e.Allowed(feedbackOnly, "acl_a", "code_repo/12", ActionFeedback, "search_feedback"); err != nil || ok {
		t.Fatalf("rd-agent code_repo feedback = %v, %v; want false", ok, err)
	}
	if ok, err := e.Allowed(feedbackOnly, "acl_a", "knowledge/*", ActionSearch, "search_knowledge"); err != nil || ok {
		t.Fatalf("feedback scope search = %v, %v; want false", ok, err)
	}
	legacySearch := bindingPrincipal("key_legacy_search", RoleRDAgent, "acl_a", []string{"search"})
	if ok, err := e.Allowed(legacySearch, "acl_a", "knowledge/*", ActionSearch, "search_knowledge"); err != nil || !ok {
		t.Fatalf("legacy search scope search = %v, %v; want true", ok, err)
	}
	if ok, err := e.Allowed(legacySearch, "acl_a", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
		t.Fatalf("legacy search scope feedback = %v, %v; want true", ok, err)
	}

	// A custom role can be granted feedback without search: the base role is
	// empty and the dynamic binding supplies only the feedback action.
	customRole := "feedback-only-custom"
	if _, err := e.AddPolicy(Allow(RoleSubject(customRole), "acl_a", "knowledge/*", ActionFeedback)); err != nil {
		t.Fatalf("AddPolicy(custom feedback): %v", err)
	}
	custom := bindingPrincipal("key_custom_feedback", "", "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_custom_feedback", Role: customRole, ACLPolicyID: "acl_a"})
	if ok, err := e.Allowed(custom, "acl_a", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
		t.Fatalf("custom feedback role feedback = %v, %v; want true", ok, err)
	}
	if ok, err := e.Allowed(custom, "acl_a", "knowledge/*", ActionSearch, "search_knowledge"); err != nil || ok {
		t.Fatalf("custom feedback role search = %v, %v; want false", ok, err)
	}
	if ok, err := e.Allowed(custom, "acl_a", "knowledge/*", ActionRead, "get_knowledge"); err != nil || ok {
		t.Fatalf("custom feedback role read = %v, %v; want false", ok, err)
	}
	customScoped := bindingPrincipal("key_custom_feedback_scoped", "", "acl_a", []string{"feedback"},
		domain.RoleBinding{Subject: "key:key_custom_feedback_scoped", Role: customRole, ACLPolicyID: "acl_a"})
	if ok, err := e.Allowed(customScoped, "acl_a", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
		t.Fatalf("custom feedback role + feedback scope = %v, %v; want true", ok, err)
	}
}

// TestFeedbackActionBindingDomains verifies that feedback follows search/read
// into explicit role-binding domains so a search performed in a bound ACL can
// be fed back, while a base role that lacks feedback still cannot feed back in
// its own ACL.
func TestFeedbackActionBindingDomains(t *testing.T) {
	e := newTestEnforcer(t, "acl_a", "acl_b")

	boundSearch := bindingPrincipal("key_bound_search", RoleRDAgent, "acl_a", []string{"search"},
		domain.RoleBinding{Subject: "key:key_bound_search", Role: RoleReviewer, ACLPolicyID: "acl_b"})
	for _, dom := range []string{"acl_a", "acl_b"} {
		if ok, err := e.Allowed(boundSearch, dom, "knowledge/*", ActionSearch, "search_knowledge"); err != nil || !ok {
			t.Fatalf("%s search = %v, %v; want true", dom, ok, err)
		}
		if ok, err := e.Allowed(boundSearch, dom, "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
			t.Fatalf("%s feedback with legacy search scope = %v, %v; want true", dom, ok, err)
		}
	}

	// maintenance-bot has search/read but no feedback in its own ACL; an
	// rd-agent binding in acl_b grants feedback only there.
	maint := bindingPrincipal("key_maint", RoleMaintenanceBot, "acl_a", []string{"*"},
		domain.RoleBinding{Subject: "key:key_maint", Role: RoleRDAgent, ACLPolicyID: "acl_b"})
	if ok, err := e.Allowed(maint, "acl_a", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || ok {
		t.Fatalf("own ACL feedback for maintenance-bot = %v, %v; want false", ok, err)
	}
	if ok, err := e.Allowed(maint, "acl_b", "knowledge/*", ActionFeedback, "search_feedback"); err != nil || !ok {
		t.Fatalf("bound ACL feedback via rd-agent binding = %v, %v; want true", ok, err)
	}
}
