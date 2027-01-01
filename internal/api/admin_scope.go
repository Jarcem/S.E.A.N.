package api

import (
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
)

// adminScope is the permission an admin-only endpoint requires in addition to
// the admin role. It is enforced with s.can(p, obj, act, ""), i.e. the same
// ScopeSet ∩ Casbin check used by the agent endpoints: Casbin's global
// role:admin wildcard rule passes any obj/act, while the key's scope whitelist
// still narrows the request. Bootstrap/admin keys with "*" or empty scopes are
// unrestricted and keep working.
//
// Route mapping decisions:
//   - GET /api/admin/me: identity only (adminIdentityScope). Any authenticated
//     admin may read its own principal regardless of scope whitelist.
//   - IAM (/api/admin/api-keys* including PATCH /api/admin/api-keys/{id},
//     GET/POST /api/admin/role-bindings and DELETE /api/admin/role-bindings/{id},
//     /api/admin/acl-policies*): iam/* + manage.
//   - Config reads (GET): config/* + read. Config writes (POST/DELETE):
//     config/* + config.
//     GET /api/config/mvp and GET /api/config/activation remain authHandler
//     routes readable by any authenticated caller; for admin keys their scope
//     whitelist is still enforced with the same config/* + read requirement.
//   - Audit (/api/audit): audit/* + read.
//   - Knowledge-facing admin reads (monitor overview, review ticket list,
//     conflict list, wiki nodes/drafts, classification lookup, activation
//     traces and activation weight export): knowledge/* + read.
//   - Knowledge mutations (knowledge correct/edit/delete/version-rollback,
//     wiki edit/rollback/apply, classification correction and replan):
//     knowledge/* + publish. Classification replan is treated as publish,
//     not propose, because the service applies the new project/domain to
//     stored knowledge immediately. Knowledge version history reads
//     (/api/admin/knowledge/{id}/versions) require knowledge/* + read.
//   - Review decisions (ticket approve/reject, conflict resolve):
//     knowledge/* + approve.
//   - Operational maintenance (backup, wiki reconcile, activation weight
//     import, monitor counter reset): system/* + maintain.
//
// An empty/non-identity scope with missing obj or act is denied (fail closed).
type adminScope struct {
	identity bool
	obj      string
	act      string
}

var (
	adminIdentityScope         = adminScope{identity: true}
	adminIAMScope              = adminScope{obj: "iam/*", act: auth.ActionManage}
	adminConfigReadScope       = adminScope{obj: "config/*", act: auth.ActionRead}
	adminConfigWriteScope      = adminScope{obj: "config/*", act: auth.ActionConfig}
	adminAuditReadScope        = adminScope{obj: "audit/*", act: auth.ActionRead}
	adminKnowledgeReadScope    = adminScope{obj: "knowledge/*", act: auth.ActionRead}
	adminKnowledgePublishScope = adminScope{obj: "knowledge/*", act: auth.ActionPublish}
	adminKnowledgeApproveScope = adminScope{obj: "knowledge/*", act: auth.ActionApprove}
	adminSystemMaintainScope   = adminScope{obj: "system/*", act: auth.ActionMaintain}
)

// allowsAdminScope evaluates an admin route's required scope against the
// principal. It fails closed for a misconfigured requirement.
func (s *Server) allowsAdminScope(p auth.Principal, scope adminScope) bool {
	if scope.identity {
		return true
	}
	if scope.obj == "" || scope.act == "" {
		return false
	}
	return s.can(p, scope.obj, scope.act, "")
}

// adminScopeIfAdmin enforces an admin scope on an authHandler route that is
// also available to non-admin authenticated callers (the two public config
// reads). Existing non-admin behavior is unchanged; an admin key's whitelist
// still narrows the request as it does on adminHandler routes.
func (s *Server) adminScopeIfAdmin(scope adminScope, next func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
	return s.authHandler(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if p.IsGlobalAdmin() && !s.allowsAdminScope(p, scope) {
			writeError(w, forbidden("api key scope does not permit this admin operation"))
			return
		}
		next(w, r, p)
	})
}
