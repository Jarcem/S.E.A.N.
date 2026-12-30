package auth

import "strings"

// Preset roles from the permission model design §4.3.
const (
	RoleRDAgent        = "rd-agent"
	RoleReviewer       = "reviewer"
	RoleWebUser        = "web-user"
	RoleMaintenanceBot = "maintenance-bot"
	RoleAdmin          = "admin"
)

// AllRoles returns the five preset roles in design order.
func AllRoles() []string {
	return []string{RoleRDAgent, RoleReviewer, RoleWebUser, RoleMaintenanceBot, RoleAdmin}
}

// IsPresetRole reports whether name is one of the five preset roles.
func IsPresetRole(name string) bool {
	switch name {
	case RoleRDAgent, RoleReviewer, RoleWebUser, RoleMaintenanceBot, RoleAdmin:
		return true
	}
	return false
}

// Action vocabulary from the permission model design §4.1. ActionWildcard is
// only meaningful inside policy rules.
const (
	ActionSearch   = "search"
	ActionRead     = "read"
	ActionPropose  = "propose"
	ActionPublish  = "publish"
	ActionApprove  = "approve"
	ActionConfig   = "config"
	ActionMaintain = "maintain"
	ActionManage   = "manage"
	// ActionFeedback is the independent action for search_feedback. It is
	// separate from ActionSearch so feedback can be granted (or withheld)
	// without granting search, and search can be granted without feedback.
	// Legacy keys whose scopes carry "search" or "knowledge:search" remain
	// allowed to call search_feedback; see ScopeSet.Allows.
	ActionFeedback = "feedback"

	ActionWildcard = "*"
)

// AllActions returns the nine action verbs from design §4.1 plus the M1.1-A
// independent feedback action, in order.
func AllActions() []string {
	return []string{ActionSearch, ActionRead, ActionPropose, ActionPublish, ActionApprove, ActionConfig, ActionMaintain, ActionManage, ActionFeedback}
}

// IsAction reports whether action is one of the nine canonical actions.
func IsAction(action string) bool {
	switch action {
	case ActionSearch, ActionRead, ActionPropose, ActionPublish, ActionApprove, ActionConfig, ActionMaintain, ActionManage, ActionFeedback:
		return true
	}
	return false
}

// Resource types from the permission model design §4.2. Objects are written
// "<resource_type>/<scope>" (see ResourceObject).
const (
	ResourceKnowledge       = "knowledge"
	ResourceCodeRepo        = "code_repo"
	ResourceConfig          = "config"
	ResourceIAM             = "iam"
	ResourceAudit           = "audit"
	ResourceSystem          = "system"
	ResourceKnowledgeDomain = "knowledge_domain"

	ResourceWildcard = "*"
)

// AllResourceTypes returns the documented resource types. knowledge_domain is
// part of the vocabulary but is not granted to preset roles (only admin's
// wildcard covers it).
func AllResourceTypes() []string {
	return []string{ResourceKnowledge, ResourceCodeRepo, ResourceConfig, ResourceIAM, ResourceAudit, ResourceSystem, ResourceKnowledgeDomain}
}

// IsResourceType reports whether t is a documented resource type.
func IsResourceType(t string) bool {
	for _, known := range AllResourceTypes() {
		if t == known {
			return true
		}
	}
	return false
}

// ResourceObject builds an object string "<resource_type>/<scope>". An empty
// scope becomes "*", e.g. ResourceObject(ResourceKnowledge, "project-alpha")
// == "knowledge/project-alpha".
func ResourceObject(resourceType, scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = ResourceWildcard
	}
	return strings.TrimSpace(resourceType) + "/" + scope
}

// ResourceTypeOf returns the resource type prefix of an object string.
// ResourceTypeOf("knowledge/project-alpha") == "knowledge".
func ResourceTypeOf(obj string) string {
	t, _, _ := strings.Cut(obj, "/")
	return t
}

// RoleGrant is one row of the preset role permission matrix.
type RoleGrant struct {
	Role    string
	Objects []string // object patterns such as "knowledge/*"
	Actions []string // actions granted on every listed object
	Global  bool     // true for admin: its policy applies to every domain
}

// DefaultRoleMatrix returns the preset role matrix of permission model design
// §4.3. As the table specifies one "default obj range" per role, every listed
// action applies to every listed object pattern of that role:
//
//	rd-agent        search/read/propose/feedback on knowledge/* and code_repo/*
//	reviewer        search/read/propose/publish/approve/feedback on knowledge/*
//	web-user        search/read/propose/feedback on knowledge/*
//	maintenance-bot search/read/maintain     on knowledge/* and system/*
//	admin           all actions              on * in every domain
//
// feedback is granted to rd-agent, reviewer and web-user on knowledge/* only
// and deliberately not to maintenance-bot. rd-agent's other actions cover both
// of its object ranges; defaultDomainPolicies restricts feedback to
// knowledge/* so the grant is not widened to code_repo/*.
func DefaultRoleMatrix() []RoleGrant {
	return []RoleGrant{
		{
			Role:    RoleRDAgent,
			Objects: []string{"knowledge/*", "code_repo/*"},
			Actions: []string{ActionSearch, ActionRead, ActionPropose, ActionFeedback},
		},
		{
			Role:    RoleReviewer,
			Objects: []string{"knowledge/*"},
			Actions: []string{ActionSearch, ActionRead, ActionPropose, ActionPublish, ActionApprove, ActionFeedback},
		},
		{
			Role:    RoleWebUser,
			Objects: []string{"knowledge/*"},
			Actions: []string{ActionSearch, ActionRead, ActionPropose, ActionFeedback},
		},
		{
			Role:    RoleMaintenanceBot,
			Objects: []string{"knowledge/*", "system/*"},
			Actions: []string{ActionSearch, ActionRead, ActionMaintain},
		},
		{
			Role:    RoleAdmin,
			Objects: []string{ResourceWildcard},
			Actions: AllActions(),
			Global:  true,
		},
	}
}

// adminRule is the single global admin wildcard rule from design §3.5.
func adminRule() PolicyRule {
	return PolicyRule{Sub: RoleSubject(RoleAdmin), Dom: GlobalDomain, Obj: ResourceWildcard, Act: ActionWildcard, Eft: EffectAllow}
}

// defaultDomainPolicies returns the preset non-admin p rules for one ACL
// domain. The global admin rule is appended by DefaultPoliciesForDomain and
// EnsureDomains.
func defaultDomainPolicies(dom string) []PolicyRule {
	dom = NormalizeDomain(dom)
	var rules []PolicyRule
	for _, g := range DefaultRoleMatrix() {
		if g.Global {
			continue
		}
		for _, obj := range g.Objects {
			for _, act := range g.Actions {
				// feedback is a knowledge-only action: rd-agent's grant also
				// lists code_repo/* for its other actions, so skip feedback
				// there instead of widening it beyond the role matrix.
				if act == ActionFeedback && obj != "knowledge/*" {
					continue
				}
				rules = append(rules, PolicyRule{
					Sub: RoleSubject(g.Role),
					Dom: dom,
					Obj: obj,
					Act: act,
					Eft: EffectAllow,
				})
			}
		}
	}
	return rules
}

// DefaultPoliciesForDomain returns the preset p rules for one ACL domain: the
// domain-scoped role grants plus the single global admin rule (Dom "*").
// Domain "" is normalized to "*" (global role templates).
func DefaultPoliciesForDomain(dom string) []PolicyRule {
	rules := defaultDomainPolicies(dom)
	return append(rules, adminRule())
}

// DefaultPolicyRowsForDomains converts the preset matrix into casbin_policy
// rows, deduplicated, for seeding a database. The global admin row is always
// included; non-admin rows are emitted for each supplied domain. With no
// domains only the admin row is returned (call this again with new ACL ids as
// they are created, or use Enforcer.EnsureDomains directly).
func DefaultPolicyRowsForDomains(domains ...string) []PolicyRow {
	seen := make(map[string]struct{})
	var out []PolicyRow
	add := func(rule PolicyRule) {
		row := PolicyRowFromRule(rule)
		key := row.ACLPolicyID + "\x00" + row.V0 + "\x00" + row.V1 + "\x00" + row.V2 + "\x00" + row.V3
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, row)
	}
	if len(domains) == 0 {
		add(adminRule())
		return out
	}
	for _, dom := range domains {
		for _, rule := range DefaultPoliciesForDomain(dom) {
			add(rule)
		}
	}
	return out
}
