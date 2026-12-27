package auth

import (
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// ActorType is the audit_log.actor_type vocabulary: api_key / user / system.
type ActorType string

const (
	ActorTypeAPIKey ActorType = "api_key"
	ActorTypeUser   ActorType = "user"
	ActorTypeSystem ActorType = "system"
)

// Valid reports whether t is a known actor type.
func (t ActorType) Valid() bool {
	switch t {
	case ActorTypeAPIKey, ActorTypeUser, ActorTypeSystem:
		return true
	}
	return false
}

// KeyStatus is the api_key.status vocabulary: active / revoked / expired.
type KeyStatus string

const (
	KeyStatusActive  KeyStatus = "active"
	KeyStatusRevoked KeyStatus = "revoked"
	KeyStatusExpired KeyStatus = "expired"
)

// Valid reports whether s is one of the three documented key statuses.
func (s KeyStatus) Valid() bool {
	switch s {
	case KeyStatusActive, KeyStatusRevoked, KeyStatusExpired:
		return true
	}
	return false
}

// APIKeySubject returns the Casbin subject for an API key id: "key:<id>".
// An already-prefixed value is accepted and returned unchanged.
func APIKeySubject(id string) string {
	id = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "key:"))
	if id == "" {
		return ""
	}
	return "key:" + id
}

// UserSubject returns the Casbin subject for a user id: "user:<id>".
func UserSubject(id string) string {
	id = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "user:"))
	if id == "" {
		return ""
	}
	return "user:" + id
}

// RoleSubject returns the Casbin subject for a role name: "role:<name>".
// An already-prefixed value is accepted and returned unchanged.
func RoleSubject(name string) string {
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "role:"))
	if name == "" {
		return ""
	}
	return "role:" + name
}

// Principal is the authenticated identity context for one request. Per the
// permission model design §5.3 it is passed in-process instead of a raw API
// key: subject ("key:<id>"), default acl_policy_id, role and scopes.
//
// An API key keeps api_key.role / api_key.acl_policy_id as its base role and
// base ACL. Dynamic role_binding rows for the key's subject are loaded from the
// store when the request authenticates and attached to Bindings; authorization
// evaluates the base role inside the key's own ACL and the binding roles in the
// domains they name (a global binding, ACLPolicyID "" / "*", applies in every
// ACL domain). See EffectiveRoles, BindingDomains and IsGlobalAdmin.
type Principal struct {
	Kind        ActorType
	ID          string
	Name        string
	Owner       string
	Role        string
	ACLPolicyID string
	Scopes      ScopeSet
	Status      KeyStatus
	ExpiresAt   *time.Time
	// Bindings are the dynamic role_binding rows loaded for this principal's
	// subject. Empty means the principal only has its base role/ACL.
	Bindings []domain.RoleBinding
}

// Subject returns the Casbin subject for the principal:
// "key:<ID>" for API keys, "user:<ID>" for users and "system" for system.
func (p Principal) Subject() string {
	switch p.Kind {
	case ActorTypeUser:
		return UserSubject(p.ID)
	case ActorTypeSystem:
		return "system"
	default:
		return APIKeySubject(p.ID)
	}
}

// RoleSubject returns "role:<Role>" or "" when no role is assigned.
func (p Principal) RoleSubject() string {
	if strings.TrimSpace(p.Role) == "" {
		return ""
	}
	return RoleSubject(p.Role)
}

// normalizeRoleName trims a role name and tolerates a "role:" prefix.
func normalizeRoleName(role string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(role), "role:"))
}

// IsGlobalAdmin reports whether the principal is an admin in every ACL domain.
// That is the case for an admin base role (api_key.role == "admin") and for an
// explicit global admin role binding (role "admin" with ACLPolicyID "" / "*").
// An admin binding scoped to one ACL domain is not global: it only grants the
// admin role inside that domain.
func (p Principal) IsGlobalAdmin() bool {
	if normalizeRoleName(p.Role) == RoleAdmin {
		return true
	}
	for _, b := range p.Bindings {
		if normalizeRoleName(b.Role) == RoleAdmin && NormalizeDomain(b.ACLPolicyID) == GlobalDomain {
			return true
		}
	}
	return false
}

// EffectiveRoles returns the role names that apply to the principal in domain
// dom, deduplicated in stable order:
//
//   - inside the key's own ACL (p.ACLPolicyID, when it is a concrete non-global
//     domain) the base role applies;
//   - an admin base role applies in every domain;
//   - every binding role whose binding domain equals dom or is global ("*")
//     applies in dom.
//
// A base role therefore never leaks into a domain the key is only bound to via
// a role_binding: in an extra bound domain only the binding role(s) apply.
func (p Principal) EffectiveRoles(dom string) []string {
	d := NormalizeDomain(dom)
	seen := make(map[string]struct{}, 4)
	out := make([]string, 0, 4)
	add := func(role string) {
		r := normalizeRoleName(role)
		if r == "" {
			return
		}
		if _, ok := seen[r]; ok {
			return
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	if base := normalizeRoleName(p.Role); base != "" {
		own := NormalizeDomain(p.ACLPolicyID)
		if base == RoleAdmin || (own != GlobalDomain && d == own && d != GlobalDomain) {
			add(base)
		}
	}
	for _, b := range p.Bindings {
		bd := NormalizeDomain(b.ACLPolicyID)
		if bd == GlobalDomain || bd == d {
			add(b.Role)
		}
	}
	return out
}

// BindingDomains returns the concrete (non-global) ACL domains named by the
// principal's dynamic role bindings, deduplicated in binding order. Global
// bindings are not listed because they apply to every domain.
func (p Principal) BindingDomains() []string {
	seen := make(map[string]struct{}, len(p.Bindings))
	out := make([]string, 0, len(p.Bindings))
	for _, b := range p.Bindings {
		d := NormalizeDomain(b.ACLPolicyID)
		if d == GlobalDomain {
			continue
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	return out
}

// IsActive reports whether the principal may authenticate at now. API keys
// must have status "active" and must not be expired (expires_at, when set,
// must be strictly after now). User and system principals are always active.
// Authentication is separate from authorization: call IsActive before Allowed.
func (p Principal) IsActive(now time.Time) bool {
	switch p.Kind {
	case ActorTypeUser, ActorTypeSystem:
		return true
	}
	if p.Status != KeyStatusActive {
		return false
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return false
	}
	return true
}

// EffectiveStatus applies expiry to the stored status at now: revoked stays
// revoked, a past expires_at becomes "expired", otherwise the stored status
// is returned. It is useful for persisting the lazy expired transition.
func (p Principal) EffectiveStatus(now time.Time) KeyStatus {
	if p.Kind == ActorTypeUser || p.Kind == ActorTypeSystem {
		return KeyStatusActive
	}
	if p.Status == KeyStatusRevoked {
		return KeyStatusRevoked
	}
	if p.Status == KeyStatusExpired {
		return KeyStatusExpired
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return KeyStatusExpired
	}
	return p.Status
}

// Actor is the audit_log actor projection of a Principal (design §8.2):
// actor_type / actor (display name) / resource identity for detail fields.
type Actor struct {
	Type    ActorType
	Name    string // audit_log.actor: api_key.name / user / "system"
	Subject string // Casbin subject: key:<id>, user:<id> or system
	ID      string
	Owner   string
}

// Actor projects the principal for audit writes. When Name is empty it falls
// back to the display name ("system" for system actors, otherwise the ID or
// subject), so audit_log.actor is never empty.
func (p Principal) Actor() Actor {
	t := p.Kind
	if t == "" {
		t = ActorTypeAPIKey
	}
	subject := p.Subject()
	name := strings.TrimSpace(p.Name)
	if name == "" {
		switch t {
		case ActorTypeSystem:
			name = "system"
		case ActorTypeUser:
			name = p.ID
		default:
			name = p.ID
		}
	}
	if name == "" {
		name = subject
	}
	return Actor{Type: t, Name: name, Subject: subject, ID: p.ID, Owner: p.Owner}
}

// SystemActor returns the actor used for scheduler / maintenance audit events.
func SystemActor() Actor {
	return Actor{Type: ActorTypeSystem, Name: "system", Subject: "system"}
}

// ParseTimestamp parses the timestamp strings stored by the store package.
// RFC3339Nano / RFC3339 are accepted, as is the common SQLite
// "2006-01-02 15:04:05" form.
func ParseTimestamp(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("auth: parse timestamp: empty value")
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("auth: parse timestamp %q: unsupported format", s)
}

// PrincipalFromAPIKey converts an api_key row into the in-process identity
// context. Scopes are normalized; expires_at (stored as *string) is parsed
// into *time.Time. An unparseable expires_at fails closed: the key is treated
// as already expired rather than as never expiring.
func PrincipalFromAPIKey(k domain.APIKey) Principal {
	p := Principal{
		Kind:        ActorTypeAPIKey,
		ID:          k.ID,
		Name:        k.Name,
		Owner:       k.Owner,
		Role:        k.Role,
		ACLPolicyID: k.ACLPolicyID,
		Scopes:      NewScopeSet(k.Scopes),
		Status:      KeyStatus(k.Status),
	}
	if k.ExpiresAt != nil && strings.TrimSpace(*k.ExpiresAt) != "" {
		if t, err := ParseTimestamp(*k.ExpiresAt); err == nil {
			p.ExpiresAt = &t
		} else {
			zero := time.Time{}
			p.ExpiresAt = &zero
		}
	}
	return p
}
