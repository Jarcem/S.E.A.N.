package service

import (
	"context"
	"testing"
	"time"
)

func TestSearchLanceDBActivationAllowedPredicate(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	future := now.Add(time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"

	fixtures := []governanceFixture{
		{id: "ok_active", acl: acl, project: "proj", domain: "delivery"},
		{id: "ok_provisional", acl: acl, project: "proj", domain: "delivery", status: "provisional"},
		{id: "ok_future", acl: acl, project: "proj", domain: "delivery", validTo: &future},
		{id: "ok_post_one", acl: acl, project: "proj", domain: "delivery", post: "post-one"},
		{id: "bad_rejected", acl: acl, project: "proj", domain: "delivery", status: "rejected"},
		{id: "bad_observed", acl: acl, project: "proj", domain: "delivery", status: "observed"},
		{id: "bad_expired", acl: acl, project: "proj", domain: "delivery", validTo: &past},
		{id: "bad_invalid", acl: acl, project: "proj", domain: "delivery", validTo: &badTime},
		{id: "bad_acl", acl: "acl-other", project: "proj", domain: "delivery"},
		{id: "bad_project", acl: acl, project: "other-proj", domain: "delivery"},
		{id: "bad_domain", acl: acl, project: "proj", domain: "other-domain"},
		{id: "bad_post", acl: acl, project: "proj", domain: "delivery", post: "post-two"},
	}
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
	}

	allowed := s.activationAllowed(ctx, []string{acl}, "proj", "delivery", "", now)
	want := map[string]bool{
		"ok_active":      true,
		"ok_provisional": true,
		"ok_future":      true,
		"ok_post_one":    true,
		"bad_rejected":   false,
		"bad_observed":   false,
		"bad_expired":    false,
		"bad_invalid":    false,
		"bad_acl":        false,
		"bad_project":    false,
		"bad_domain":     false,
		"bad_post":       true,
		"missing":        false,
	}
	for id, expect := range want {
		if got := allowed(id); got != expect {
			t.Errorf("activationAllowed(%s) = %v, want %v", id, got, expect)
		}
	}

	none := s.activationAllowed(ctx, nil, "", "", "", now)
	for _, id := range []string{"ok_active", "ok_provisional", "ok_future", "ok_post_one"} {
		if none(id) {
			t.Errorf("empty ACL must not allow %s", id)
		}
	}

	// Empty project/domain/post scope does not filter those fields.
	anyScope := s.activationAllowed(ctx, []string{acl}, "", "", "", now)
	for _, id := range []string{"ok_active", "ok_provisional", "ok_future", "ok_post_one", "bad_project", "bad_domain", "bad_post"} {
		if !anyScope(id) {
			t.Errorf("empty project/domain/post scope should allow %s", id)
		}
	}
	for _, id := range []string{"bad_rejected", "bad_expired", "bad_invalid", "bad_acl"} {
		if anyScope(id) {
			t.Errorf("empty project/domain scope must still reject %s", id)
		}
	}

	// A non-empty post_id filters exactly like project/domain. Items with an
	// empty derived post_id are excluded too, and the post filter applies even
	// when project/domain scope is empty.
	byPost := s.activationAllowed(ctx, []string{acl}, "proj", "delivery", "post-one", now)
	for id, expect := range map[string]bool{
		"ok_post_one": true,
		"ok_active":   false,
		"bad_post":    false,
		"missing":     false,
	} {
		if got := byPost(id); got != expect {
			t.Errorf("activationAllowed post-one(%s) = %v, want %v", id, got, expect)
		}
	}
	postOnly := s.activationAllowed(ctx, []string{acl}, "", "", "post-two", now)
	if !postOnly("bad_post") {
		t.Error("post-only scope should allow bad_post")
	}
	if postOnly("ok_post_one") || postOnly("ok_active") {
		t.Error("post-only scope must exclude items in other/empty posts")
	}
}
