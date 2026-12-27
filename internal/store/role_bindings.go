package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// role_binding CRUD. The schema stores one row per (subject, role,
// acl_policy_id); there are no timestamp columns. Validation mirrors the
// permission model:
//
//   - subject: "key:<id>" or "user:<id>"; a bare value is treated as an API
//     key id and normalized to "key:<id>". Other namespaces are rejected.
//   - role: one of the five preset roles (a "role:" prefix is accepted).
//   - acl_policy_id: an existing acl_policy id, or ""/"*" for a global binding
//     (canonicalized to "" so the UNIQUE constraint sees one global row).
//   - a key subject must reference an existing api_key row (user subjects are
//     not backed by a table and are accepted as-is).
//
// Invalid input wraps auth.ErrInvalidPolicy; a missing api key or ACL wraps
// ErrNotFound; a duplicate of a different binding on update wraps ErrConflict.
const roleBindingCols = "id,subject,role,acl_policy_id"

func scanRoleBinding(sc rowScanner) (domain.RoleBinding, error) {
	var b domain.RoleBinding
	err := sc.Scan(&b.ID, &b.Subject, &b.Role, &b.ACLPolicyID)
	return b, err
}

// normalizeRoleBindingSubject converts a role_binding subject to its canonical
// Casbin form: "key:<id>" or "user:<id>". A bare value is treated as an API key
// id. Unknown namespaces and empty ids are rejected.
func normalizeRoleBindingSubject(subject string) (string, error) {
	s := strings.TrimSpace(subject)
	if s == "" {
		return "", fmt.Errorf("%w: empty role binding subject", auth.ErrInvalidPolicy)
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		ns := strings.ToLower(strings.TrimSpace(s[:i]))
		id := strings.TrimSpace(s[i+1:])
		if id == "" {
			return "", fmt.Errorf("%w: empty role binding subject id %q", auth.ErrInvalidPolicy, s)
		}
		switch ns {
		case "key":
			return auth.APIKeySubject(id), nil
		case "user":
			return auth.UserSubject(id), nil
		default:
			return "", fmt.Errorf("%w: unsupported role binding subject namespace %q", auth.ErrInvalidPolicy, ns)
		}
	}
	return auth.APIKeySubject(s), nil
}

// normalizeRoleBindingRole canonicalizes a role name. Only preset roles are
// accepted.
func normalizeRoleBindingRole(role string) (string, error) {
	r := strings.TrimSpace(role)
	r = strings.TrimSpace(strings.TrimPrefix(r, "role:"))
	if r == "" {
		return "", fmt.Errorf("%w: empty role binding role", auth.ErrInvalidPolicy)
	}
	if !auth.IsPresetRole(r) {
		return "", fmt.Errorf("%w: unknown role %q", auth.ErrInvalidPolicy, r)
	}
	return r, nil
}

// normalizeRoleBindingACL maps "" and "*" (the global wildcard domain) to the
// canonical empty string used by the schema; any other value is a concrete
// acl_policy_id.
func normalizeRoleBindingACL(aclID string) string {
	a := strings.TrimSpace(aclID)
	if a == "" || a == auth.GlobalDomain {
		return ""
	}
	return a
}

// validateRoleBinding normalizes b in place and verifies that the referenced
// key and ACL exist.
func (s *Store) validateRoleBinding(ctx context.Context, b *domain.RoleBinding) error {
	subject, err := normalizeRoleBindingSubject(b.Subject)
	if err != nil {
		return err
	}
	b.Subject = subject
	if strings.HasPrefix(subject, "key:") {
		keyID := strings.TrimPrefix(subject, "key:")
		if _, err := s.GetAPIKey(ctx, keyID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return fmt.Errorf("%w: api key %q not found", ErrNotFound, keyID)
			}
			return err
		}
	}
	role, err := normalizeRoleBindingRole(b.Role)
	if err != nil {
		return err
	}
	b.Role = role
	aclID := normalizeRoleBindingACL(b.ACLPolicyID)
	if aclID != "" {
		if _, err := s.GetACL(ctx, aclID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return fmt.Errorf("%w: acl policy %q not found", ErrNotFound, aclID)
			}
			return err
		}
	}
	b.ACLPolicyID = aclID
	return nil
}

// GetRoleBinding returns one role_binding row by id, or ErrNotFound.
func (s *Store) GetRoleBinding(ctx context.Context, id string) (domain.RoleBinding, error) {
	b, err := scanRoleBinding(s.queryRow(ctx, "SELECT "+roleBindingCols+" FROM role_binding WHERE id = ?", strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	if err != nil {
		return b, fmt.Errorf("get role binding %q: %w", id, err)
	}
	return b, nil
}

// ListRoleBindings returns every role_binding row in a stable order.
func (s *Store) ListRoleBindings(ctx context.Context) ([]domain.RoleBinding, error) {
	rows, err := s.query(ctx, "SELECT "+roleBindingCols+" FROM role_binding ORDER BY subject, role, acl_policy_id, id")
	if err != nil {
		return nil, fmt.Errorf("list role bindings: %w", err)
	}
	defer rows.Close()
	out := []domain.RoleBinding{}
	for rows.Next() {
		b, err := scanRoleBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListRoleBindingsBySubject returns every role_binding row for one subject. The
// subject is normalized like UpsertRoleBinding (bare value = API key id).
func (s *Store) ListRoleBindingsBySubject(ctx context.Context, subject string) ([]domain.RoleBinding, error) {
	subj, err := normalizeRoleBindingSubject(subject)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, "SELECT "+roleBindingCols+" FROM role_binding WHERE subject = ? ORDER BY role, acl_policy_id, id", subj)
	if err != nil {
		return nil, fmt.Errorf("list role bindings for %q: %w", subj, err)
	}
	defer rows.Close()
	out := []domain.RoleBinding{}
	for rows.Next() {
		b, err := scanRoleBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// getRoleBindingByTriple returns the row for the unique (subject, role, ACL)
// key.
func (s *Store) getRoleBindingByTriple(ctx context.Context, subject, role, aclID string) (domain.RoleBinding, error) {
	b, err := scanRoleBinding(s.queryRow(ctx, "SELECT "+roleBindingCols+" FROM role_binding WHERE subject = ? AND role = ? AND acl_policy_id = ?", subject, role, aclID))
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	if err != nil {
		return b, fmt.Errorf("get role binding triple: %w", err)
	}
	return b, nil
}

// UpsertRoleBinding creates or updates a dynamic role binding.
//
// When b.ID is empty a new row is inserted with an auto-generated "rb_..." id; a
// binding with the same (subject, role, acl_policy_id) already present is
// returned unchanged (idempotent upsert). When b.ID is set the existing row is
// updated; an omitted subject or role keeps the stored value, while an empty
// acl_policy_id explicitly means a global binding. The returned binding is the
// canonical persisted row (normalized subject/role/ACL).
func (s *Store) UpsertRoleBinding(ctx context.Context, b domain.RoleBinding) (domain.RoleBinding, error) {
	id := strings.TrimSpace(b.ID)
	if id != "" {
		existing, err := s.GetRoleBinding(ctx, id)
		if err != nil {
			return domain.RoleBinding{}, err
		}
		if strings.TrimSpace(b.Subject) == "" {
			b.Subject = existing.Subject
		}
		if strings.TrimSpace(b.Role) == "" {
			b.Role = existing.Role
		}
		if err := s.validateRoleBinding(ctx, &b); err != nil {
			return domain.RoleBinding{}, err
		}
		var otherID string
		err = s.queryRow(ctx, "SELECT id FROM role_binding WHERE subject = ? AND role = ? AND acl_policy_id = ? AND id <> ?", b.Subject, b.Role, b.ACLPolicyID, id).Scan(&otherID)
		if err == nil {
			return domain.RoleBinding{}, fmt.Errorf("%w: role binding for %s/%s already exists as %s", ErrConflict, b.Subject, b.Role, otherID)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.RoleBinding{}, fmt.Errorf("check duplicate role binding: %w", err)
		}
		if _, err := s.exec(ctx, "UPDATE role_binding SET subject = ?, role = ?, acl_policy_id = ? WHERE id = ?", b.Subject, b.Role, b.ACLPolicyID, id); err != nil {
			return domain.RoleBinding{}, fmt.Errorf("update role binding %q: %w", id, err)
		}
		b.ID = id
		return b, nil
	}

	if err := s.validateRoleBinding(ctx, &b); err != nil {
		return domain.RoleBinding{}, err
	}
	if existing, err := s.getRoleBindingByTriple(ctx, b.Subject, b.Role, b.ACLPolicyID); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return domain.RoleBinding{}, err
	}
	b.ID = domain.NewID("rb")
	if _, err := s.exec(ctx, "INSERT INTO role_binding(id,subject,role,acl_policy_id) VALUES(?,?,?,?)", b.ID, b.Subject, b.Role, b.ACLPolicyID); err != nil {
		// A concurrent insert of the same triple wins the UNIQUE constraint:
		// return the stored row so the upsert stays idempotent.
		if existing, lookupErr := s.getRoleBindingByTriple(ctx, b.Subject, b.Role, b.ACLPolicyID); lookupErr == nil {
			return existing, nil
		}
		return domain.RoleBinding{}, fmt.Errorf("insert role binding: %w", err)
	}
	return b, nil
}

// DeleteRoleBinding removes one role_binding row by id. It reports whether a
// row existed.
func (s *Store) DeleteRoleBinding(ctx context.Context, id string) (bool, error) {
	res, err := s.exec(ctx, "DELETE FROM role_binding WHERE id = ?", strings.TrimSpace(id))
	if err != nil {
		return false, fmt.Errorf("delete role binding %q: %w", id, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
