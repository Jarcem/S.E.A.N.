package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/activation"
	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	now := time.Now()
	if remaining, locked := s.loginGuard.locked(ip, now); locked {
		retry := int(math.Ceil(remaining.Seconds()))
		if retry < 1 {
			retry = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		_ = s.St.InsertAudit(r.Context(), domain.AuditEvent{Actor: "anonymous", ActorType: string(auth.ActorTypeUser), Action: "admin_login", ResourceType: "iam", ResourceID: "session", Decision: "deny", Detail: "login locked after repeated failures", IP: ip})
		writeError(w, tooManyRequests(fmt.Sprintf("too many failed login attempts; login is locked, try again in %d seconds", retry)))
		return
	}
	var in struct {
		APIKey string `json:"api_key"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	raw := strings.TrimSpace(in.APIKey)
	if raw == "" {
		writeError(w, badRequest("api_key is required"))
		return
	}
	p, err := s.authenticateKey(r.Context(), raw)
	if err != nil {
		lockedNow := s.loginGuard.recordFailure(ip, now)
		detail := "invalid credentials"
		if lockedNow {
			detail = "invalid credentials; failure lock engaged"
		}
		_ = s.St.InsertAudit(r.Context(), domain.AuditEvent{Actor: "anonymous", ActorType: string(auth.ActorTypeUser), Action: "admin_login", ResourceType: "iam", ResourceID: "session", Decision: "deny", Detail: detail, IP: ip})
		s.writeAuthError(w, err)
		return
	}
	if !p.IsGlobalAdmin() {
		writeError(w, forbidden("admin role required"))
		return
	}
	// A successful admin login clears the IP's failure counter and lock.
	s.loginGuard.reset(ip)
	sess, err := s.Sessions.Create(p)
	if err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sess.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.cookieSecure(r), MaxAge: int(time.Until(sess.ExpiresAt).Seconds())})
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "admin_login", "iam", "session", "", "allow", ""))
	writeJSON(w, 200, map[string]any{"authenticated": true, "role": p.Role, "expires_at": sess.ExpiresAt.Format(time.RFC3339)})
}
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.Sessions.Delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteLaxMode, Secure: s.cookieSecure(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	writeJSON(w, 200, map[string]any{
		"authenticated": true,
		"role":          p.Role,
		"name":          p.Name,
		"acl_policy_id": p.ACLPolicyID,
		"bindings":      p.Bindings,
		"global_admin":  p.IsGlobalAdmin(),
	})
}

func actorAudit(p auth.Principal, action, resType, resID, acl, decision, detail string) domain.AuditEvent {
	a := p.Actor()
	return domain.AuditEvent{Actor: a.Name, ActorType: string(a.Type), Action: action, ResourceType: resType, ResourceID: resID, ACLPolicyID: acl, Decision: decision, Detail: detail}
}
func systemAudit(action, resType, resID, acl, decision, detail string) domain.AuditEvent {
	return domain.AuditEvent{Actor: "system", ActorType: "system", Action: action, ResourceType: resType, ResourceID: resID, ACLPolicyID: acl, Decision: decision, Detail: detail}
}

// actorAuditAtIP projects p for an audit event and records the effective
// client IP (trust-proxy aware). Entrypoints that have an *http.Request use
// this so login/import/agent audit rows carry the same IP as the rate limits.
func (s *Server) actorAuditAtIP(r *http.Request, p auth.Principal, action, resType, resID, acl, decision, detail string) domain.AuditEvent {
	e := actorAudit(p, action, resType, resID, acl, decision, detail)
	e.IP = s.clientIP(r)
	return e
}

// cookieSecure reports whether the admin session cookie must carry Secure:
// always over TLS, or when SEAN_COOKIE_SECURE=true (e.g. TLS terminated by a
// trusted reverse proxy). HttpOnly and SameSite=Lax are always set.
func (s *Server) cookieSecure(r *http.Request) bool {
	return (r != nil && r.TLS != nil) || s.Cfg.CookieSecure
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	items, err := s.St.ListAPIKeys(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Name        string   `json:"name"`
		Owner       string   `json:"owner"`
		Role        string   `json:"role"`
		ACLPolicyID string   `json:"acl_policy_id"`
		Scopes      []string `json:"scopes"`
		ExpiresAt   *string  `json:"expires_at"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		writeError(w, badRequest("name is required"))
		return
	}
	if in.Role == "" {
		in.Role = auth.RoleRDAgent
	}
	if !auth.IsPresetRole(in.Role) {
		writeError(w, badRequest("unknown role"))
		return
	}
	if in.ACLPolicyID == "" {
		in.ACLPolicyID = p.ACLPolicyID
	}
	if _, err := s.St.GetACL(r.Context(), in.ACLPolicyID); err != nil {
		writeError(w, notFound("acl policy not found"))
		return
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{"*"}
	}
	if in.ExpiresAt != nil && *in.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, *in.ExpiresAt); err != nil {
			writeError(w, badRequest("expires_at must be RFC3339 (or null)"))
			return
		}
	} else {
		in.ExpiresAt = nil
	}
	raw, err := auth.GenerateAPIKey()
	if err != nil {
		writeError(w, err)
		return
	}
	hash, err := auth.HashAPIKey(raw.Raw)
	if err != nil {
		writeError(w, err)
		return
	}
	k := domain.APIKey{ID: domain.NewID("key"), KeyHash: hash, Name: in.Name, Owner: in.Owner, Role: in.Role, ACLPolicyID: in.ACLPolicyID, Status: "active", Scopes: in.Scopes, CreatedAt: domain.Now(), ExpiresAt: in.ExpiresAt}
	if err := s.St.InsertAPIKey(r.Context(), k); err != nil {
		writeError(w, err)
		return
	}
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "key_create", "api_key", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("role=%s", k.Role)))
	writeJSON(w, 201, map[string]any{"api_key": raw.Raw, "item": k})
}
func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	ok, err := s.St.RevokeAPIKey(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, notFound("api key not found"))
		return
	}
	_ = s.Sessions.RevokeAPIKey(id)
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "key_revoke", "api_key", id, "", "allow", ""))
	writeJSON(w, 200, map[string]any{"revoked": true, "id": id})
}
func (s *Server) handleListACLs(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	items, err := s.St.ListACLs(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) handleCreateACL(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		writeError(w, badRequest("name is required"))
		return
	}
	acl, err := s.St.CreateACL(r.Context(), in.Name, in.Description)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.Auth.EnsureDomain(acl.ID); err != nil {
		writeError(w, err)
		return
	}
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "acl_create", "acl_policy", acl.ID, acl.ID, "allow", acl.Name))
	writeJSON(w, 201, acl)
}
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, err := s.St.ListAudit(r.Context(), limit, off)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "limit": limit, "offset": off})
}
func (s *Server) handleGetMVPConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	writeJSON(w, 200, s.Svc.MVP)
}
func (s *Server) handleSetMVPConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeError(w, badRequest("Content-Type must be application/json"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, badRequest("invalid JSON: "+err.Error()))
		return
	}
	var in config.MVPConfig
	if err := json.Unmarshal(raw, &in); err != nil {
		writeError(w, badRequest("invalid JSON: "+err.Error()))
		return
	}
	// Legacy API clients may not send the R-08 auto-publish breaker fields;
	// fill safe defaults for absent fields while preserving explicit values.
	config.ApplyMVPConfigBreakerDefaults(raw, &in)
	if err := s.Svc.SetMVPConfig(r.Context(), in, p.Subject()); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, s.Svc.MVP)
}
func (s *Server) activationScope(r *http.Request) (string, string) {
	qt := r.URL.Query().Get("scope_type")
	qid := r.URL.Query().Get("scope_id")
	if qt == "" {
		qt = "global"
	}
	if qid == "" {
		qid = "global"
	}
	return qt, qid
}

// enrichActivation computes the derived single-hop reachability fields for an
// activation config before it is serialized (they are not persisted columns).
func (s *Server) enrichActivation(c *domain.ActivationConfig) {
	ap := activation.Params{Alpha: c.Alpha, MaxHops: c.MaxHops, Threshold: c.Threshold, EdgeScale: c.EdgeScale}
	c.SingleHopReachable = ap.SingleHopReachable()
	c.ReachabilityWarning = ap.ReachabilityWarning()
}

func (s *Server) handleGetActivation(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	qt, qid := s.activationScope(r)
	c, err := s.St.GetActivationConfig(r.Context(), qt, qid)
	if errors.Is(err, store.ErrNotFound) {
		c, err = s.St.EnsureActivationConfig(r.Context(), qt, qid)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	s.enrichActivation(&c)
	writeJSON(w, 200, c)
}
func (s *Server) handleSetActivation(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		ScopeType    string   `json:"scope_type"`
		ScopeID      string   `json:"scope_id"`
		Enabled      *bool    `json:"enabled"`
		Alpha        *float64 `json:"alpha"`
		MaxHops      *int     `json:"max_hops"`
		Threshold    *float64 `json:"activation_threshold"`
		EdgeScale    *float64 `json:"edge_weight_scale"`
		Guard        *bool    `json:"self_reinforcement_guard"`
		TraceEnabled *bool    `json:"trace_enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	qt, qid := in.ScopeType, in.ScopeID
	if qt == "" {
		qt = "global"
	}
	if qid == "" {
		qid = "global"
	}
	c, err := s.St.GetActivationConfig(r.Context(), qt, qid)
	if errors.Is(err, store.ErrNotFound) {
		c, _ = s.St.EnsureActivationConfig(r.Context(), qt, qid)
	} else if err != nil {
		writeError(w, err)
		return
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	if in.Alpha != nil {
		c.Alpha = *in.Alpha
	}
	if in.MaxHops != nil {
		c.MaxHops = *in.MaxHops
	}
	if in.Threshold != nil {
		c.Threshold = *in.Threshold
	}
	if in.EdgeScale != nil {
		c.EdgeScale = *in.EdgeScale
	}
	if in.Guard != nil {
		c.SelfReinforcementGuard = *in.Guard
	}
	if in.TraceEnabled != nil {
		c.TraceEnabled = *in.TraceEnabled
	}
	if err := (activation.Params{Alpha: c.Alpha, MaxHops: c.MaxHops, Threshold: c.Threshold, EdgeScale: c.EdgeScale}).Validate(); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	c.Version++
	c.UpdatedBy = p.Subject()
	c.UpdatedAt = domain.Now()
	s.enrichActivation(&c)
	if err := s.St.UpdateActivationConfig(r.Context(), c); err != nil {
		writeError(w, err)
		return
	}
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "config_change", "activation_config", qt+":"+qid, c.ScopeID, "allow", fmt.Sprintf("version=%d", c.Version)))
	writeJSON(w, 200, c)
}

var _ = json.Marshal
