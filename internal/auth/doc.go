// Package auth implements SEAN's authentication and authorization core.
//
// It provides:
//
//   - API key generation and parsing ("sean_<kid>.<secret>"), Argon2id PHC
//     hashing and the "<fingerprint>:<phc>" api_key.key_hash storage format;
//   - the preset role/permission matrix (permission model design §4.3) and an
//     embedded Casbin model with dynamic add / reload and per-domain defaults;
//   - api_key.scopes whitelist checks intersected with Casbin decisions;
//   - Principal/Actor projections and in-memory session token helpers.
//
// Preset roles are seeded per ACL domain with WithDefaultRoles(domains...) or
// EnsureDomain(dom). In M1 an API key acts as its assigned role
// (api_key.role), so the typical authorization call is:
//
//	ok, err := enf.Enforce(auth.RoleSubject(principal.Role), principal.ACLPolicyID, obj, act)
//
// or, combining api_key.scopes with the role policy:
//
//	ok, err := enf.Allowed(principal, principal.ACLPolicyID, obj, act, tool)
//
// Allowed and EnforcePrincipal confine non-admin principals to their own
// ACLPolicyID (admin is global); AllowedDomains likewise only projects that
// own ACL, because the preset role matrix is seeded into every ACL domain.
//
// Package auth never persists raw API keys: only key_hash and the 16-hex
// fingerprint may be stored or logged.
package auth
