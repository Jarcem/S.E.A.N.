package auth

import (
	"errors"
	"fmt"
	"strings"
)

// GlobalDomain is the wildcard acl_policy domain ("*"). A policy rule with
// Dom == "*" applies to every domain; a role binding with domain "*" is global.
const GlobalDomain = "*"

// Policy effects used in p.eft.
const (
	EffectAllow = "allow"
	EffectDeny  = "deny"
)

// ErrInvalidPolicy reports an invalid policy rule or role binding.
var ErrInvalidPolicy = errors.New("auth: invalid policy")

// PolicyRule is one Casbin p rule (the ptype "p" is implicit):
//
//	(sub, dom, obj, act, eft)
//
// Dom is the acl_policy_id ("" is normalized to "*"); Eft is "allow" or
// "deny" ("" is normalized to "allow"). Sub may be "role:<name>",
// "key:<id>" or "user:<id>". Obj and Act may use "*" wildcards.
type PolicyRule struct {
	Sub string
	Dom string
	Obj string
	Act string
	Eft string
}

// Allow returns an allow PolicyRule. The eft is always set explicitly so the
// Casbin model never depends on a missing column being treated as allow.
func Allow(sub, dom, obj, act string) PolicyRule {
	return PolicyRule{Sub: sub, Dom: dom, Obj: obj, Act: act, Eft: EffectAllow}
}

// Deny returns a deny PolicyRule. A matching deny overrides every allow.
func Deny(sub, dom, obj, act string) PolicyRule {
	return PolicyRule{Sub: sub, Dom: dom, Obj: obj, Act: act, Eft: EffectDeny}
}

// Validate reports whether the rule can be loaded into the enforcer.
func (r PolicyRule) Validate() error {
	_, err := normalizePolicyRule(r)
	return err
}

// NormalizeDomain trims a domain and maps the empty string to the global
// wildcard domain "*".
func NormalizeDomain(dom string) string {
	d := strings.TrimSpace(dom)
	if d == "" {
		return GlobalDomain
	}
	return d
}

// normalizePolicyRule validates a rule and returns the five Casbin columns.
func normalizePolicyRule(r PolicyRule) ([]string, error) {
	sub := strings.TrimSpace(r.Sub)
	dom := NormalizeDomain(r.Dom)
	obj := strings.TrimSpace(r.Obj)
	act := strings.TrimSpace(r.Act)
	eft := strings.ToLower(strings.TrimSpace(r.Eft))
	if eft == "" {
		eft = EffectAllow
	}
	if sub == "" {
		return nil, fmt.Errorf("%w: empty subject", ErrInvalidPolicy)
	}
	if obj == "" {
		return nil, fmt.Errorf("%w: empty object", ErrInvalidPolicy)
	}
	if act == "" {
		return nil, fmt.Errorf("%w: empty action", ErrInvalidPolicy)
	}
	if eft != EffectAllow && eft != EffectDeny {
		return nil, fmt.Errorf("%w: effect %q must be %q or %q", ErrInvalidPolicy, r.Eft, EffectAllow, EffectDeny)
	}
	return []string{sub, dom, obj, act, eft}, nil
}

// PolicyRow mirrors one row of the casbin_policy table:
//
//	ptype=p: v0=sub, v1=obj, v2=act, v3=eft (v4/v5 reserved, ignored)
//	ptype=g: v0=subject, v1=role target; the domain comes from ACLPolicyID
//
// ACLPolicyID is the acl_policy_id ("" means the global domain "*").
// Role bindings normally come from the role_binding table (RoleBindingRow);
// ptype=g rows are accepted for forward compatibility with role->role rules.
type PolicyRow struct {
	ACLPolicyID string
	PType       string
	V0          string
	V1          string
	V2          string
	V3          string
	V4          string
	V5          string
}

// RoleBindingRow mirrors a role_binding row already joined with role.name.
// ACLPolicyID is the acl_policy_id ("" means a global binding). Subject is
// normally "key:<id>" or "user:<id>"; a bare subject is treated as an API key
// id by NormalizeBindingSubject. Role is the role name (e.g. "rd-agent"); a
// "role:" prefix is accepted and kept as-is.
type RoleBindingRow struct {
	Subject     string
	Role        string
	ACLPolicyID string
}

// PolicyRowFromRule converts a p rule to the casbin_policy row shape. Global
// rules (Dom "*") become rows with an empty ACLPolicyID, matching the
// "empty = global" convention of the database schema.
func PolicyRowFromRule(rule PolicyRule) PolicyRow {
	dom := NormalizeDomain(rule.Dom)
	eft := strings.ToLower(strings.TrimSpace(rule.Eft))
	if eft == "" {
		eft = EffectAllow
	}
	row := PolicyRow{
		PType: "p",
		V0:    strings.TrimSpace(rule.Sub),
		V1:    strings.TrimSpace(rule.Obj),
		V2:    strings.TrimSpace(rule.Act),
		V3:    eft,
	}
	if dom != GlobalDomain {
		row.ACLPolicyID = dom
	}
	return row
}

// NormalizeBindingSubject converts a stored role_binding.subject into a
// Casbin subject. Already-prefixed values ("key:", "user:", "role:" or any
// other namespaced "x:" form) are kept; a bare value is treated as an API key
// id and prefixed with "key:".
func NormalizeBindingSubject(subject string) string {
	s := strings.TrimSpace(subject)
	if s == "" {
		return ""
	}
	if strings.Contains(s, ":") {
		return s
	}
	return APIKeySubject(s)
}

// roleBindingRule validates a RoleBindingRow and returns the three Casbin g
// columns: subject, role subject and domain.
func roleBindingRule(b RoleBindingRow) ([]string, error) {
	subject := NormalizeBindingSubject(b.Subject)
	if subject == "" {
		return nil, fmt.Errorf("%w: empty role binding subject", ErrInvalidPolicy)
	}
	role := strings.TrimSpace(b.Role)
	if role == "" {
		return nil, fmt.Errorf("%w: empty role binding role", ErrInvalidPolicy)
	}
	return []string{subject, RoleSubject(role), NormalizeDomain(b.ACLPolicyID)}, nil
}
