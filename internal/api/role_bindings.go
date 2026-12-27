package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// Dynamic role_binding admin API.
//
// Routes (all require the IAM admin scope: iam/* + manage):
//
//	GET    /api/admin/role-bindings        list every role_binding row
//	POST   /api/admin/role-bindings        upsert one role_binding row
//	DELETE /api/admin/role-bindings/{id}   delete one role_binding row
//
// POST accepts {id?, api_key_id | subject, role, acl_policy_id?, update_api_key?}:
//   - api_key_id is sugar for subject "key:<id>"; subject accepts "key:<id>",
//     "user:<id>" or a bare API key id (normalized to "key:<id>");
//   - role must be one of the five preset roles;
//   - acl_policy_id "" or "*" (or omitted on create) creates a global binding;
//     any other value must name an existing acl_policy;
//   - id selects an existing row to update; omitted subject/role and omitted
//     acl_policy_id keep the stored values;
//   - update_api_key=true is the explicit backwards-compatible path that
//     updates api_key.role / api_key.acl_policy_id (the historical meaning of
//     this route). The same operation is available as
//     PATCH /api/admin/api-keys/{id} with {role?, acl_policy_id?}.
//
// The response is a flat upsert envelope carrying the binding under both
// "binding" and "item" plus the flattened fields (id, subject, role,
// acl_policy_id) and created/updated flags, so old and new clients can decode
// it. Every successful write updates the in-process Casbin enforcer
// immediately, revokes sessions for the affected key subject(s), and writes a
// role_binding_change / role_binding_delete audit event with actor and detail.

// loadRoleBindingRows maps persisted role_binding rows to the neutral auth
// mapping used to load the enforcer. Rows with an unknown role are skipped
// (fail closed) instead of breaking startup or reload.
func loadRoleBindingRows(ctx context.Context, st *store.Store) ([]auth.RoleBindingRow, error) {
	bindings, err := st.ListRoleBindings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]auth.RoleBindingRow, 0, len(bindings))
	for _, b := range bindings {
		if !auth.IsPresetRole(b.Role) {
			log.Printf("sean: skipping role_binding %s with unknown role %q", b.ID, b.Role)
			continue
		}
		out = append(out, auth.RoleBindingRow{Subject: b.Subject, Role: b.Role, ACLPolicyID: b.ACLPolicyID})
	}
	return out, nil
}

// syncRoleBindings atomically reloads every role_binding row into the enforcer
// while keeping the seeded/custom p rules intact. It is the fallback when an
// incremental Add/RemoveRoleBinding call fails, so the enforcer never stays
// stale relative to the database.
func (s *Server) syncRoleBindings(ctx context.Context) error {
	rows, err := loadRoleBindingRows(ctx, s.St)
	if err != nil {
		return err
	}
	return s.Auth.ReplaceRoleBindings(rows)
}

// writeRoleBindingStoreError maps store/auth validation errors onto the API
// error shape: missing key/ACL/binding -> 404, duplicate -> 409, malformed
// subject/role/ACL -> 400.
func writeRoleBindingStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, notFound(err.Error()))
	case errors.Is(err, store.ErrConflict):
		writeError(w, conflict(err.Error()))
	case errors.Is(err, auth.ErrInvalidPolicy):
		writeError(w, badRequest(err.Error()))
	default:
		writeError(w, err)
	}
}

func roleBindingACLLabel(aclID string) string {
	if strings.TrimSpace(aclID) == "" {
		return auth.GlobalDomain
	}
	return aclID
}

func (s *Server) handleListRoleBindings(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	items, err := s.St.ListRoleBindings(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleUpsertRoleBinding(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		ID           string  `json:"id"`
		APIKeyID     string  `json:"api_key_id"`
		Subject      string  `json:"subject"`
		Role         string  `json:"role"`
		ACLPolicyID  *string `json:"acl_policy_id"`
		UpdateAPIKey bool    `json:"update_api_key"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	id := strings.TrimSpace(in.ID)
	apiKeyID := strings.TrimSpace(in.APIKeyID)
	subject := strings.TrimSpace(in.Subject)
	role := strings.TrimSpace(in.Role)
	aclGiven := in.ACLPolicyID != nil
	acl := ""
	if aclGiven {
		acl = strings.TrimSpace(*in.ACLPolicyID)
	}

	// Explicit backwards-compatible path: historically this route changed the
	// API key's base role/ACL. Keep it available behind update_api_key=true
	// (and via PATCH /api/admin/api-keys/{id}) instead of silently repurposing
	// an old client request into a role binding.
	if in.UpdateAPIKey {
		if apiKeyID == "" {
			writeError(w, badRequest("api_key_id is required when update_api_key=true"))
			return
		}
		if !aclGiven || acl == "" || acl == auth.GlobalDomain {
			writeError(w, badRequest("acl_policy_id must name an existing ACL policy when update_api_key=true"))
			return
		}
		s.applyKeyRoleUpdate(w, r, p, apiKeyID, role, acl)
		return
	}

	if apiKeyID != "" && subject != "" {
		writeError(w, badRequest("provide either api_key_id or subject, not both"))
		return
	}
	if subject == "" && apiKeyID != "" {
		subject = auth.APIKeySubject(apiKeyID)
	}

	var prev *domain.RoleBinding
	if id != "" {
		existing, err := s.St.GetRoleBinding(r.Context(), id)
		if err != nil {
			writeRoleBindingStoreError(w, err)
			return
		}
		prev = &existing
		if subject == "" {
			subject = existing.Subject
		}
		if role == "" {
			role = existing.Role
		}
		if !aclGiven {
			acl = existing.ACLPolicyID
		}
	}
	if subject == "" {
		writeError(w, badRequest("api_key_id or subject is required"))
		return
	}
	if role == "" {
		writeError(w, badRequest("role is required"))
		return
	}

	// Record the row ids before an insert so an idempotent upsert of an
	// existing (subject, role, acl) triple is reported as updated, not created.
	var beforeIDs map[string]struct{}
	if prev == nil {
		if all, err := s.St.ListRoleBindings(r.Context()); err == nil {
			beforeIDs = make(map[string]struct{}, len(all))
			for _, b := range all {
				beforeIDs[b.ID] = struct{}{}
			}
		}
	}

	binding, err := s.St.UpsertRoleBinding(r.Context(), domain.RoleBinding{
		ID:          id,
		Subject:     subject,
		Role:        role,
		ACLPolicyID: acl,
	})
	if err != nil {
		writeRoleBindingStoreError(w, err)
		return
	}

	created := prev == nil
	if created && beforeIDs != nil {
		_, existed := beforeIDs[binding.ID]
		created = !existed
	}

	// Apply the change to the Casbin enforcer before acknowledging the write.
	if prev != nil && (prev.Subject != binding.Subject || prev.Role != binding.Role || prev.ACLPolicyID != binding.ACLPolicyID) {
		if _, err := s.Auth.RemoveRoleBinding(prev.Subject, prev.Role, prev.ACLPolicyID); err != nil {
			if syncErr := s.syncRoleBindings(r.Context()); syncErr != nil {
				writeError(w, fmt.Errorf("remove previous role binding from enforcer: %v (resync failed: %v)", err, syncErr))
				return
			}
		}
	}
	if _, err := s.Auth.AddRoleBinding(binding.Subject, binding.Role, binding.ACLPolicyID); err != nil {
		if syncErr := s.syncRoleBindings(r.Context()); syncErr != nil {
			writeError(w, fmt.Errorf("add role binding to enforcer: %v (resync failed: %v)", err, syncErr))
			return
		}
	}

	// Sessions cache the principal and its bindings; end them so the next
	// request re-authenticates and picks up the new binding set.
	s.Sessions.RevokeSubject(binding.Subject)
	if prev != nil && prev.Subject != binding.Subject {
		s.Sessions.RevokeSubject(prev.Subject)
	}

	action := "role_binding_change"
	detail := fmt.Sprintf("subject=%s role=%s acl_policy_id=%s", binding.Subject, binding.Role, roleBindingACLLabel(binding.ACLPolicyID))
	if !created {
		detail += " updated=true"
	}
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, action, "role_binding", binding.ID, binding.ACLPolicyID, "allow", detail))

	writeJSON(w, 200, map[string]any{
		"binding":       binding,
		"item":          binding,
		"id":            binding.ID,
		"subject":       binding.Subject,
		"role":          binding.Role,
		"acl_policy_id": binding.ACLPolicyID,
		"created":       created,
		"updated":       !created,
	})
}

func (s *Server) handleDeleteRoleBinding(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, badRequest("role binding id is required"))
		return
	}
	prev, err := s.St.GetRoleBinding(r.Context(), id)
	if err != nil {
		writeRoleBindingStoreError(w, err)
		return
	}
	ok, err := s.St.DeleteRoleBinding(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, notFound("role binding not found"))
		return
	}
	if _, err := s.Auth.RemoveRoleBinding(prev.Subject, prev.Role, prev.ACLPolicyID); err != nil {
		if syncErr := s.syncRoleBindings(r.Context()); syncErr != nil {
			writeError(w, fmt.Errorf("remove role binding from enforcer: %v (resync failed: %v)", err, syncErr))
			return
		}
	}
	s.Sessions.RevokeSubject(prev.Subject)
	detail := fmt.Sprintf("subject=%s role=%s acl_policy_id=%s", prev.Subject, prev.Role, roleBindingACLLabel(prev.ACLPolicyID))
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "role_binding_delete", "role_binding", prev.ID, prev.ACLPolicyID, "allow", detail))
	writeJSON(w, 200, map[string]any{"deleted": true, "id": prev.ID, "binding": prev})
}

// handlePatchKey updates an API key's base role and/or base ACL. This preserves
// the role/ACL update capability the old POST /role-bindings route exposed,
// now under a dedicated key resource. Sessions for the key are revoked so the
// new base role takes effect on the next request.
func (s *Server) handlePatchKey(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Role        string  `json:"role"`
		ACLPolicyID *string `json:"acl_policy_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	k, err := s.St.GetAPIKey(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, notFound("api key not found"))
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = k.Role
	}
	acl := k.ACLPolicyID
	if in.ACLPolicyID != nil {
		acl = strings.TrimSpace(*in.ACLPolicyID)
	}
	s.applyKeyRoleUpdate(w, r, p, k.ID, role, acl)
}

// applyKeyRoleUpdate validates and persists an API key's base role/ACL, revokes
// its sessions and audits a permission_change event. It is shared by
// PATCH /api/admin/api-keys/{id} and the legacy update_api_key=true path.
func (s *Server) applyKeyRoleUpdate(w http.ResponseWriter, r *http.Request, p auth.Principal, keyID, role, aclID string) {
	role = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(role), "role:"))
	if !auth.IsPresetRole(role) {
		writeError(w, badRequest("unknown role"))
		return
	}
	if aclID == "" || aclID == auth.GlobalDomain {
		writeError(w, badRequest("acl_policy_id is required"))
		return
	}
	if _, err := s.St.GetAPIKey(r.Context(), keyID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("api key not found"))
		} else {
			writeError(w, err)
		}
		return
	}
	if _, err := s.St.GetACL(r.Context(), aclID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("acl policy not found"))
		} else {
			writeError(w, err)
		}
		return
	}
	ok, err := s.St.UpdateAPIKeyRole(r.Context(), keyID, role, aclID)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, notFound("api key not found"))
		return
	}
	_ = s.Sessions.RevokeAPIKey(keyID)
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "permission_change", "api_key", keyID, aclID, "allow", fmt.Sprintf("role=%s", role)))
	writeJSON(w, 200, map[string]any{"updated": true, "api_key_id": keyID, "role": role, "acl_policy_id": aclID})
}
