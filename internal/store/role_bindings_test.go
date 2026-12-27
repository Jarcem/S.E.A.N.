package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestRoleBindingCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	aclA, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	aclB, err := s.CreateACL(ctx, "role-binding-other", "other ACL")
	if err != nil {
		t.Fatal(err)
	}
	now := domain.Now()
	key := domain.APIKey{ID: domain.NewID("key"), KeyHash: "fp:phc", Name: "rb-key", Role: "rd-agent", ACLPolicyID: aclA.ID, Status: "active", Scopes: []string{"*"}, CreatedAt: now}
	if err := s.InsertAPIKey(ctx, key); err != nil {
		t.Fatal(err)
	}

	// Bare subject = API key id, normalized to key:<id>; id auto-generated rb_...
	b1, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: key.ID, Role: auth.RoleReviewer, ACLPolicyID: aclB.ID})
	if err != nil {
		t.Fatalf("create role binding: %v", err)
	}
	if !strings.HasPrefix(b1.ID, "rb_") || b1.ID == "rb_" {
		t.Fatalf("generated role binding id = %q, want rb_...", b1.ID)
	}
	if b1.Subject != "key:"+key.ID || b1.Role != auth.RoleReviewer || b1.ACLPolicyID != aclB.ID {
		t.Fatalf("created binding = %+v", b1)
	}

	// Idempotent upsert of the same (subject, role, acl): same row, even when
	// supplied with an explicit key: prefix or role: prefix.
	dup, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: "key:" + key.ID, Role: "role:" + auth.RoleReviewer, ACLPolicyID: aclB.ID})
	if err != nil {
		t.Fatalf("idempotent upsert: %v", err)
	}
	if dup.ID != b1.ID {
		t.Fatalf("idempotent upsert created a new row: %+v vs %+v", dup, b1)
	}

	// Global bindings: "" and "*" are both stored canonically as "" and are the
	// same unique row.
	g1, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: key.ID, Role: auth.RoleWebUser, ACLPolicyID: "*"})
	if err != nil {
		t.Fatalf("create global binding: %v", err)
	}
	if g1.ACLPolicyID != "" {
		t.Fatalf("global binding ACL = %q, want empty", g1.ACLPolicyID)
	}
	g2, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: key.ID, Role: auth.RoleWebUser, ACLPolicyID: ""})
	if err != nil || g2.ID != g1.ID {
		t.Fatalf("global upsert with empty ACL: got=%+v err=%v, want same id %s", g2, err, g1.ID)
	}

	// User subjects are accepted without an api_key row.
	u1, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: "user:u-1", Role: auth.RoleAdmin, ACLPolicyID: ""})
	if err != nil {
		t.Fatalf("create user binding: %v", err)
	}
	if u1.Subject != "user:u-1" {
		t.Fatalf("user binding subject = %q", u1.Subject)
	}

	// Update by id: omitted subject/role keep the stored values.
	upd, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{ID: b1.ID, ACLPolicyID: aclA.ID})
	if err != nil {
		t.Fatalf("update binding by id: %v", err)
	}
	if upd.ID != b1.ID || upd.Subject != "key:"+key.ID || upd.Role != auth.RoleReviewer || upd.ACLPolicyID != aclA.ID {
		t.Fatalf("updated binding = %+v", upd)
	}
	// Explicit role change on update.
	upd, err = s.UpsertRoleBinding(ctx, domain.RoleBinding{ID: b1.ID, Subject: key.ID, Role: auth.RoleMaintenanceBot, ACLPolicyID: aclA.ID})
	if err != nil {
		t.Fatalf("update binding role: %v", err)
	}
	if upd.Role != auth.RoleMaintenanceBot {
		t.Fatalf("updated role = %q", upd.Role)
	}

	// Updating a row onto another row's unique triple is a conflict.
	if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{ID: b1.ID, Subject: key.ID, Role: auth.RoleWebUser, ACLPolicyID: ""}); !errors.Is(err, ErrConflict) {
		t.Fatalf("update to duplicate triple err = %v, want ErrConflict", err)
	}

	// Listing.
	all, err := s.ListRoleBindings(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListRoleBindings len = %d, want 3: %+v", len(all), all)
	}
	got, err := s.GetRoleBinding(ctx, b1.ID)
	if err != nil || got != upd {
		t.Fatalf("GetRoleBinding = %+v, %v; want %+v", got, err, upd)
	}
	if _, err := s.GetRoleBinding(ctx, "rb_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRoleBinding missing err = %v, want ErrNotFound", err)
	}
	byKey, err := s.ListRoleBindingsBySubject(ctx, key.ID)
	if err != nil {
		t.Fatalf("list by bare subject: %v", err)
	}
	if len(byKey) != 2 {
		t.Fatalf("ListRoleBindingsBySubject(key) len = %d, want 2: %+v", len(byKey), byKey)
	}
	byUser, err := s.ListRoleBindingsBySubject(ctx, "user:u-1")
	if err != nil || len(byUser) != 1 || byUser[0].ID != u1.ID {
		t.Fatalf("ListRoleBindingsBySubject(user) = %+v, %v", byUser, err)
	}
	byUnknown, err := s.ListRoleBindingsBySubject(ctx, "key:key_missing")
	if err != nil || len(byUnknown) != 0 {
		t.Fatalf("ListRoleBindingsBySubject(unknown) = %+v, %v; want empty, nil", byUnknown, err)
	}

	// Validation failures.
	invalidSubject := []string{"", "   ", "svc:worker", "key:", "user:  "}
	for _, subj := range invalidSubject {
		if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: subj, Role: auth.RoleReviewer, ACLPolicyID: aclA.ID}); !errors.Is(err, auth.ErrInvalidPolicy) {
			t.Errorf("UpsertRoleBinding(subject %q) err = %v, want ErrInvalidPolicy", subj, err)
		}
	}
	for _, role := range []string{"", "superuser", "role:"} {
		if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: key.ID, Role: role, ACLPolicyID: aclA.ID}); !errors.Is(err, auth.ErrInvalidPolicy) {
			t.Errorf("UpsertRoleBinding(role %q) err = %v, want ErrInvalidPolicy", role, err)
		}
	}
	if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: "key:key_missing", Role: auth.RoleReviewer, ACLPolicyID: aclA.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpsertRoleBinding(missing key) err = %v, want ErrNotFound", err)
	}
	if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{Subject: key.ID, Role: auth.RoleReviewer, ACLPolicyID: "acl_missing"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpsertRoleBinding(missing ACL) err = %v, want ErrNotFound", err)
	}
	if _, err := s.UpsertRoleBinding(ctx, domain.RoleBinding{ID: "rb_missing", Subject: key.ID, Role: auth.RoleReviewer, ACLPolicyID: aclA.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpsertRoleBinding(update missing id) err = %v, want ErrNotFound", err)
	}
	if _, err := s.ListRoleBindingsBySubject(ctx, "svc:worker"); !errors.Is(err, auth.ErrInvalidPolicy) {
		t.Errorf("ListRoleBindingsBySubject(malformed) err = %v, want ErrInvalidPolicy", err)
	}
	// Failed writes leave the table unchanged.
	all, _ = s.ListRoleBindings(ctx)
	if len(all) != 3 {
		t.Fatalf("role_binding count after failed validations = %d, want 3", len(all))
	}

	// Delete.
	ok, err := s.DeleteRoleBinding(ctx, b1.ID)
	if err != nil || !ok {
		t.Fatalf("DeleteRoleBinding = %v, %v; want true, nil", ok, err)
	}
	if ok, err := s.DeleteRoleBinding(ctx, b1.ID); err != nil || ok {
		t.Fatalf("second DeleteRoleBinding = %v, %v; want false, nil", ok, err)
	}
	if _, err := s.GetRoleBinding(ctx, b1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
	all, _ = s.ListRoleBindings(ctx)
	if len(all) != 2 {
		t.Fatalf("role_binding count after delete = %d, want 2", len(all))
	}
}
