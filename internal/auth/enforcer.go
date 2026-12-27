package auth

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
)

// casbinModelText is the embedded Casbin model from permission model design
// §3.2. Two details are made explicit for safety:
//
//   - p.obj == "*" short-circuits keyMatch2 so the admin wildcard rule does not
//     pass "*" to keyMatch2 (which only expands "/*" and would reject a bare
//     "*" regex);
//   - p.dom == "*" is checked in the matcher, giving admin global rules.
//
// Role binding domain "*" is handled by the wildcard domain matching function
// registered in newCasbinEnforcer (an in-memory equivalent of expanding global
// role_binding rows over every acl_policy).
const casbinModelText = `
[request_definition]
r = sub, dom, obj, act

[policy_definition]
p = sub, dom, obj, act, eft

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))

[matchers]
m = g(r.sub, p.sub, r.dom) && (r.dom == p.dom || p.dom == "*") && (p.obj == "*" || keyMatch2(r.obj, p.obj)) && (r.act == p.act || p.act == "*")
`

var errNilEnforcer = errors.New("auth: enforcer is not initialized; use NewEnforcer")

// matchDomain lets a g rule whose domain is "*" apply in every ACL domain.
// Only exact matches and the "*" wildcard are accepted.
func matchDomain(dom, pattern string) bool {
	return pattern == GlobalDomain || dom == pattern
}

// newCasbinEnforcer builds a fresh Casbin enforcer with the embedded model and
// no policy rows.
func newCasbinEnforcer() (*casbin.Enforcer, error) {
	m, err := model.NewModelFromString(casbinModelText)
	if err != nil {
		return nil, fmt.Errorf("auth: load embedded casbin model: %w", err)
	}
	ce, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, fmt.Errorf("auth: create casbin enforcer: %w", err)
	}
	ce.EnableLog(false)
	if !ce.AddNamedDomainMatchingFunc("g", "wildcard", matchDomain) {
		return nil, errors.New("auth: register casbin domain matching function")
	}
	return ce, nil
}

// Enforcer is a concurrency-safe wrapper around an embedded Casbin enforcer.
// Use NewEnforcer to create one. Policy mutations take a write lock; Enforce
// and other reads take a read lock. Reload builds a new enforcer off to the
// side and swaps it atomically, so a bad reload never leaves a partial policy.
type Enforcer struct {
	mu sync.RWMutex
	e  *casbin.Enforcer
}

// Option configures a new Enforcer.
type Option func(*Enforcer) error

// WithDefaultRoles seeds the preset role matrix (permission model design
// §4.3). The single global admin rule is always installed. Domain-scoped role
// rules are installed for each supplied acl_policy domain. With no domains
// only the admin rule is seeded: call EnsureDomain(dom) after creating each
// ACL policy so the default roles exist for that domain.
func WithDefaultRoles(domains ...string) Option {
	doms := append([]string(nil), domains...)
	return func(e *Enforcer) error {
		return e.EnsureDomains(doms...)
	}
}

// NewEnforcer creates an enforcer with the embedded Casbin model and no policy
// unless options (such as WithDefaultRoles) add some. With no matching allow
// rule every request is denied.
func NewEnforcer(opts ...Option) (*Enforcer, error) {
	ce, err := newCasbinEnforcer()
	if err != nil {
		return nil, err
	}
	e := &Enforcer{e: ce}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// NewEnforcerWithDefaults is shorthand for NewEnforcer(WithDefaultRoles(domains...)).
func NewEnforcerWithDefaults(domains ...string) (*Enforcer, error) {
	return NewEnforcer(WithDefaultRoles(domains...))
}

// EnsureDomains idempotently installs the preset role matrix for each domain
// and makes sure the global admin rule exists. Existing custom policies are
// left untouched. With no domains only the admin rule is ensured.
func (e *Enforcer) EnsureDomains(domains ...string) error {
	if e == nil || e.e == nil {
		return errNilEnforcer
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.addPolicyLocked(adminRule()); err != nil {
		return fmt.Errorf("auth: ensure admin policy: %w", err)
	}
	for _, d := range domains {
		dom := NormalizeDomain(d)
		for _, rule := range defaultDomainPolicies(dom) {
			if _, err := e.addPolicyLocked(rule); err != nil {
				return fmt.Errorf("auth: ensure default roles for domain %q: %w", dom, err)
			}
		}
	}
	return nil
}

// EnsureDomain idempotently installs the preset role matrix for one ACL
// domain plus the global admin rule. Call it after creating a new acl_policy.
func (e *Enforcer) EnsureDomain(dom string) error {
	return e.EnsureDomains(dom)
}

// addPolicyLocked normalizes and adds one p rule. The caller holds e.mu.
func (e *Enforcer) addPolicyLocked(rule PolicyRule) (bool, error) {
	norm, err := normalizePolicyRule(rule)
	if err != nil {
		return false, err
	}
	return e.e.AddPolicy(norm)
}

// Enforce reports whether sub may perform act on obj in domain dom. dom is an
// acl_policy_id ("" is normalized to "*"). An empty sub, obj or act is denied.
func (e *Enforcer) Enforce(sub, dom, obj, act string) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	if strings.TrimSpace(sub) == "" || strings.TrimSpace(obj) == "" || strings.TrimSpace(act) == "" {
		return false, nil
	}
	dom = NormalizeDomain(dom)
	e.mu.RLock()
	defer e.mu.RUnlock()
	ok, err := e.e.Enforce(sub, dom, obj, act)
	if err != nil {
		return false, fmt.Errorf("auth: enforce: %w", err)
	}
	return ok, nil
}

// EnforcePrincipal evaluates the Casbin policy for the principal's effective
// subjects. In M1 an API key acts as its assigned role, so the role subject
// ("role:<Role>") is evaluated; the direct subject ("key:<ID>", "user:<ID>")
// is evaluated as well, which lets explicit key-specific deny rows override a
// role allow. A deny match on any evaluated subject wins over every allow.
//
// This is the M1 role path:
//
//	EnforcePrincipal(p, p.ACLPolicyID, obj, act)
//
// Non-admin principals are confined to their own ACLPolicyID: a request for
// any other domain is denied before Casbin is consulted, because the default
// role matrix is seeded into every ACL domain. Admin remains global.
//
// For role-only evaluation use Enforce(RoleSubject(p.Role), ...).
// Authentication (IsActive) and scopes (Allowed) are separate steps.
func (e *Enforcer) EnforcePrincipal(p Principal, dom, obj, act string) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	if strings.TrimSpace(obj) == "" || strings.TrimSpace(act) == "" {
		return false, nil
	}
	if !principalDomainAllowed(p, dom) {
		return false, nil
	}
	subjects := make([]string, 0, 2)
	if s := p.Subject(); s != "" {
		subjects = append(subjects, s)
	}
	if s := p.RoleSubject(); s != "" {
		subjects = append(subjects, s)
	}
	if len(subjects) == 0 {
		return false, nil
	}
	dom = NormalizeDomain(dom)
	e.mu.RLock()
	defer e.mu.RUnlock()
	anyAllow := false
	for _, sub := range subjects {
		ok, explain, err := e.e.EnforceEx(sub, dom, obj, act)
		if err != nil {
			return false, fmt.Errorf("auth: enforce for %q: %w", sub, err)
		}
		if ok {
			anyAllow = true
			continue
		}
		// With the allow-and-deny effect, a false result whose explain rule is a
		// deny means an explicit deny matched and must override any allow from
		// another subject (e.g. a key-specific deny over a role allow).
		if len(explain) >= 5 && explain[4] == EffectDeny {
			return false, nil
		}
	}
	return anyAllow, nil
}

// principalDomainAllowed reports whether dom lies inside the principal's ACL
// scope. The admin role is global; every non-admin principal is confined to
// its own ACLPolicyID, and a non-admin without an ACL binding (empty or "*")
// gets no domain at all (fail closed).
func principalDomainAllowed(p Principal, dom string) bool {
	if p.Role == RoleAdmin {
		return true
	}
	own := NormalizeDomain(p.ACLPolicyID)
	if own == GlobalDomain {
		return false
	}
	return NormalizeDomain(dom) == own
}

// Allowed evaluates the intersection required by design §5.5: the operation
// must both be inside the api_key.scopes whitelist and pass Casbin for the
// principal. tool is the tool / operation name (may be "" when the caller only
// checks a canonical action); the resource type is derived from obj for
// "resource:action" scope entries.
//
// Allowed is purely authorization; the caller must already have authenticated
// the API key (Principal.IsActive). dom must be the principal's own
// ACLPolicyID for non-admin principals: the default role matrix is seeded into
// every ACL domain, so Casbin alone would grant a role access across ACLs.
// Cross-ACL requests from a non-admin principal are denied here regardless of
// the Casbin rules in the target domain; admin remains global.
func (e *Enforcer) Allowed(p Principal, dom, obj, act, tool string) (bool, error) {
	if !principalDomainAllowed(p, dom) {
		return false, nil
	}
	if !p.Scopes.Allows(ScopeRequest{Tool: tool, Action: act, Resource: ResourceTypeOf(obj)}) {
		return false, nil
	}
	return e.EnforcePrincipal(p, dom, obj, act)
}

// AddPolicy adds one p rule. It returns false without an error when the exact
// rule already exists.
func (e *Enforcer) AddPolicy(rule PolicyRule) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	norm, err := normalizePolicyRule(rule)
	if err != nil {
		return false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.e.AddPolicy(norm)
}

// AddPolicies adds several p rules and returns how many were newly added.
// Duplicate rules are skipped. All rules are validated before any is added, so
// an invalid rule leaves the policy unchanged.
func (e *Enforcer) AddPolicies(rules []PolicyRule) (int, error) {
	if e == nil || e.e == nil {
		return 0, errNilEnforcer
	}
	normalized := make([][]string, 0, len(rules))
	for i, rule := range rules {
		norm, err := normalizePolicyRule(rule)
		if err != nil {
			return 0, fmt.Errorf("auth: policy %d: %w", i, err)
		}
		normalized = append(normalized, norm)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	added := 0
	for i, norm := range normalized {
		ok, err := e.e.AddPolicy(norm)
		if err != nil {
			return added, fmt.Errorf("auth: add policy %d: %w", i, err)
		}
		if ok {
			added++
		}
	}
	return added, nil
}

// RemovePolicy removes one p rule (the effect is part of the key; an empty Eft
// normalizes to "allow").
func (e *Enforcer) RemovePolicy(rule PolicyRule) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	norm, err := normalizePolicyRule(rule)
	if err != nil {
		return false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.e.RemovePolicy(norm)
}

// AddRoleBinding adds one g rule: g(subject, role:<role>, dom). A bare subject
// is treated as an API key id; dom "" is the global domain "*" (binding applies
// to every ACL domain). M1 keys act as their role directly, so bindings are not
// required for the preset matrix; they are used by role_binding rows and for
// attaching a key/user subject to a preset role.
func (e *Enforcer) AddRoleBinding(subject, role, dom string) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	rule, err := roleBindingRule(RoleBindingRow{Subject: subject, Role: role, ACLPolicyID: dom})
	if err != nil {
		return false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.e.AddGroupingPolicy(rule)
}

// RemoveRoleBinding removes one g rule previously added with AddRoleBinding.
func (e *Enforcer) RemoveRoleBinding(subject, role, dom string) (bool, error) {
	if e == nil || e.e == nil {
		return false, errNilEnforcer
	}
	rule, err := roleBindingRule(RoleBindingRow{Subject: subject, Role: role, ACLPolicyID: dom})
	if err != nil {
		return false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.e.RemoveGroupingPolicy(rule)
}

// Policies returns a copy of all p rules currently loaded.
func (e *Enforcer) Policies() []PolicyRule {
	if e == nil || e.e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	rows, err := e.e.GetPolicy()
	if err != nil {
		return nil
	}
	out := make([]PolicyRule, 0, len(rows))
	for _, row := range rows {
		if len(row) < 5 {
			continue
		}
		out = append(out, PolicyRule{Sub: row[0], Dom: row[1], Obj: row[2], Act: row[3], Eft: row[4]})
	}
	return out
}

// RoleBindings returns a copy of all g rules currently loaded.
func (e *Enforcer) RoleBindings() []RoleBindingRow {
	if e == nil || e.e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	rows, err := e.e.GetGroupingPolicy()
	if err != nil {
		return nil
	}
	out := make([]RoleBindingRow, 0, len(rows))
	for _, row := range rows {
		if len(row) < 3 {
			continue
		}
		out = append(out, RoleBindingRow{
			Subject:     row[0],
			Role:        strings.TrimPrefix(row[1], "role:"),
			ACLPolicyID: row[2],
		})
	}
	return out
}

// Reload atomically replaces the complete in-memory policy with the supplied
// casbin_policy rows and role_binding rows. Existing rules not present in the
// arguments are removed; preset role rules must therefore be included (see
// DefaultPolicyRowsForDomains) or re-added with EnsureDomains. On any
// validation or build error the previous policy is kept unchanged.
//
// p rows: ACLPolicyID ("" = global) + V0=sub, V1=obj, V2=act, V3=eft; an empty
// V3 means allow and V4/V5 are ignored. g rows: V0=subject, V1=role target and
// ACLPolicyID is the domain. RoleBindingRow values are appended as g rules.
func (e *Enforcer) Reload(policies []PolicyRow, bindings []RoleBindingRow) error {
	if e == nil || e.e == nil {
		return errNilEnforcer
	}
	pRules := make([][]string, 0, len(policies))
	gRules := make([][]string, 0, len(policies)+len(bindings))
	for i, row := range policies {
		ptype := strings.ToLower(strings.TrimSpace(row.PType))
		switch ptype {
		case "p":
			norm, err := normalizePolicyRule(PolicyRule{Sub: row.V0, Dom: row.ACLPolicyID, Obj: row.V1, Act: row.V2, Eft: row.V3})
			if err != nil {
				return fmt.Errorf("auth: reload: policy row %d: %w", i, err)
			}
			pRules = append(pRules, norm)
		case "g":
			rule, err := roleBindingRule(RoleBindingRow{Subject: row.V0, Role: row.V1, ACLPolicyID: row.ACLPolicyID})
			if err != nil {
				return fmt.Errorf("auth: reload: policy row %d: %w", i, err)
			}
			gRules = append(gRules, rule)
		default:
			return fmt.Errorf("auth: reload: policy row %d: %w: unsupported ptype %q", i, ErrInvalidPolicy, row.PType)
		}
	}
	for i, b := range bindings {
		rule, err := roleBindingRule(b)
		if err != nil {
			return fmt.Errorf("auth: reload: role binding %d: %w", i, err)
		}
		gRules = append(gRules, rule)
	}
	ce, err := newCasbinEnforcer()
	if err != nil {
		return err
	}
	for i, rule := range pRules {
		if _, err := ce.AddPolicy(rule); err != nil {
			return fmt.Errorf("auth: reload: add policy %d: %w", i, err)
		}
	}
	for i, rule := range gRules {
		if _, err := ce.AddGroupingPolicy(rule); err != nil {
			return fmt.Errorf("auth: reload: add role binding %d: %w", i, err)
		}
	}
	e.mu.Lock()
	e.e = ce
	e.mu.Unlock()
	return nil
}

// AllowedDomains filters the candidate acl_policy domains down to those in
// which p is allowed to perform at least one of acts on obj. It applies both
// scopes and Casbin (via Allowed) and preserves candidate order, deduplicating
// normalized domains. When acts is empty it checks search and read (the
// prefilter actions of design §6.2).
//
// Non-admin principals are confined to the ACL policy they are bound to
// (p.ACLPolicyID): the default role matrix is seeded into every ACL domain, so
// Casbin role rules alone would let e.g. an acl_a-bound rd-agent read acl_b.
// A non-admin with no ACL policy binding gets no domains at all (fail closed),
// even if a wildcard candidate is supplied. Admin remains global and is
// evaluated against every candidate as before.
//
// It is a convenience for the server-side prefilter: pass a coarse object such
// as "knowledge/*" to project the set of readable knowledge domains, and still
// re-run Allowed for single-object reads.
func (e *Enforcer) AllowedDomains(p Principal, obj string, acts []string, candidates []string) ([]string, error) {
	if len(acts) == 0 {
		acts = []string{ActionSearch, ActionRead}
	}
	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		dom := NormalizeDomain(candidate)
		if _, ok := seen[dom]; ok {
			continue
		}
		seen[dom] = struct{}{}
		if !principalDomainAllowed(p, dom) {
			// Cross-ACL candidates are never readable by a non-admin even when
			// the default role matrix grants the role the action in that domain.
			continue
		}
		for _, act := range acts {
			ok, err := e.Allowed(p, dom, obj, act, "")
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, dom)
				break
			}
		}
	}
	return out, nil
}
