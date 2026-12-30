package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/service"
)

// Agent transport headers shared by the HTTP agent entrypoints.
const (
	agentSessionHeader = "X-SEAN-Session-Id"
	agentTraceHeader   = "X-Activation-Trace"
	// agentSelfReinforcementHeader reports the R-11 self-reinforcement guard
	// mode for a search response: off | applied | degraded.
	agentSelfReinforcementHeader = "X-SEAN-Self-Reinforcement"
)

// agentSearchRequest mirrors mcpSearchKnowledgeArgs so POST /api/agent/search
// accepts the same fields as the search_knowledge MCP tool.
type agentSearchRequest struct {
	Query             string `json:"query"`
	ProjectID         string `json:"project_id,omitempty"`
	KnowledgeDomain   string `json:"knowledge_domain,omitempty"`
	PostID            string `json:"post_id,omitempty"`
	SessionID         string `json:"session_id,omitempty"`
	HintID            string `json:"hint_id,omitempty"`
	ContractVersion   string `json:"contract_version,omitempty"`
	TopK              int    `json:"top_k,omitempty"`
	IncludeEvidence   bool   `json:"include_evidence,omitempty"`
	ActivationEnabled *bool  `json:"activation_enabled,omitempty"`
	TraceEnabled      *bool  `json:"trace_enabled,omitempty"`
}

// agentRecallRequest is the opt-in prefetch payload. Callers explicitly choose
// to request a search; full results are never injected automatically.
type agentRecallRequest struct {
	UserMessage     string `json:"user_message"`
	SessionID       string `json:"session_id,omitempty"`
	HintID          string `json:"hint_id,omitempty"`
	ContractVersion string `json:"contract_version,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	KnowledgeDomain string `json:"knowledge_domain,omitempty"`
	TopK            int    `json:"top_k,omitempty"`
	IncludeEvidence bool   `json:"include_evidence,omitempty"`
}

// agentSelftestStep is one capability probe reported by POST /api/agent/selftest.
type agentSelftestStep struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// agentSelftestResponse is the body of POST /api/agent/selftest. It never
// contains key material and the probe never writes search_event or feedback.
type agentSelftestResponse struct {
	OK              bool                `json:"ok"`
	ContractVersion string              `json:"contract_version"`
	Steps           []agentSelftestStep `json:"steps"`
	Timestamp       string              `json:"timestamp"`
}

// agentSessionID resolves the session id for one agent call: a non-empty body
// field wins, otherwise the X-SEAN-Session-Id header is used.
func agentSessionID(bodyValue string, r *http.Request) string {
	if v := strings.TrimSpace(bodyValue); v != "" {
		return v
	}
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(agentSessionHeader))
}

// agentTraceHeaderEnabled mirrors the MCP X-Activation-Trace header handling.
// Explicit trace_enabled in the body always takes precedence.
func agentTraceHeaderEnabled(r *http.Request) *bool {
	if r == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get(agentTraceHeader))) {
	case "1", "true", "yes", "on":
		v := true
		return &v
	case "0", "false", "no", "off":
		v := false
		return &v
	}
	return nil
}

// agentBadRequestError maps service validation errors to a 400 response. It
// returns false for errors that should keep the generic error mapping.
func agentBadRequestError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, service.ErrHintNotFound) || errors.Is(err, service.ErrHintSessionMismatch) {
		writeError(w, badRequest(err.Error()))
		return true
	}
	return false
}

// canAgentSearch is the HTTP counterpart of the search_knowledge MCP tool
// authorization. It intentionally checks the same tool name so scope-limited
// keys behave identically over MCP and HTTP (a search_knowledge / search /
// knowledge:search scope works, a search_code-only key does not).
func (s *Server) canAgentSearch(p auth.Principal) bool {
	return s.can(p, "knowledge/*", "search", "search_knowledge")
}

// canAgentFeedback is the search_feedback permission check shared by the MCP
// tool and POST /api/search/feedback. It uses the independent feedback action
// on knowledge/* (role matrix: rd-agent/reviewer/web-user, admin wildcard;
// maintenance-bot is not granted) so feedback can be granted without search.
// Legacy scopes "search"/"knowledge:search" still satisfy the scope half via
// ScopeSet.Allows; explicit feedback scopes do not grant search.
func (s *Server) canAgentFeedback(p auth.Principal) bool {
	return s.can(p, "knowledge/*", auth.ActionFeedback, "search_feedback")
}

// handleAgentSearch serves POST /api/agent/search. It calls the exact same
// service.SearchKnowledge path as the search_knowledge MCP tool (same options,
// ACL filter, validation, search_event and SearchResponse JSON) so HTTP and MCP
// clients observe the same results.
func (s *Server) handleAgentSearch(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.canAgentSearch(p) {
		writeError(w, forbidden("search permission required"))
		return
	}
	var in agentSearchRequest
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		writeError(w, badRequest("query is required"))
		return
	}
	traceEnabled := in.TraceEnabled
	if traceEnabled == nil {
		traceEnabled = agentTraceHeaderEnabled(r)
	}
	contractVersion := strings.TrimSpace(in.ContractVersion)
	if contractVersion == "" {
		contractVersion = agentUsageContractVersion
	}
	opts := service.SearchOptions{
		ProjectID:         in.ProjectID,
		KnowledgeDomain:   in.KnowledgeDomain,
		PostID:            in.PostID,
		SessionID:         agentSessionID(in.SessionID, r),
		HintID:            in.HintID,
		ContractVersion:   contractVersion,
		EntrySource:       "http",
		APIKeyID:          p.ID,
		TopK:              in.TopK,
		IncludeEvidence:   in.IncludeEvidence,
		ActivationEnabled: in.ActivationEnabled,
		TraceEnabled:      traceEnabled,
	}
	out, err := s.Svc.SearchKnowledge(r.Context(), query, opts, s.allowedACLIDs(p))
	if err != nil {
		if agentBadRequestError(w, err) {
			return
		}
		if strings.Contains(strings.ToLower(err.Error()), "query is required") {
			writeError(w, badRequest(err.Error()))
			return
		}
		writeError(w, err)
		return
	}
	// Audit detail deliberately carries only the requested top_k; the query text
	// is never copied into the audit log. The search event (with session_id) is
	// written by service.SearchKnowledge itself.
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "http_search", "knowledge", out.SearchID, p.ACLPolicyID, "allow", fmt.Sprintf("top_k=%d", in.TopK)))
	writeSelfReinforcementHeader(w, out)
	writeJSON(w, http.StatusOK, out)
}

// handleAgentRecall serves POST /api/agent/recall. It is an opt-in prefetch
// wrapper around one search (user_message acts as the query). The full results
// are returned only to the explicit caller; SEAN never injects them into a
// prompt. Wiki-Hint is the default narrow, non-citable hint mechanism.
func (s *Server) handleAgentRecall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.canAgentSearch(p) {
		writeError(w, forbidden("search permission required"))
		return
	}
	var in agentRecallRequest
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	userMessage := strings.TrimSpace(in.UserMessage)
	if userMessage == "" {
		writeError(w, badRequest("user_message is required"))
		return
	}
	contractVersion := strings.TrimSpace(in.ContractVersion)
	if contractVersion == "" {
		contractVersion = agentUsageContractVersion
	}
	opts := service.SearchOptions{
		ProjectID:       in.ProjectID,
		KnowledgeDomain: in.KnowledgeDomain,
		SessionID:       agentSessionID(in.SessionID, r),
		HintID:          in.HintID,
		ContractVersion: contractVersion,
		EntrySource:     "recall",
		APIKeyID:        p.ID,
		TopK:            in.TopK,
		IncludeEvidence: in.IncludeEvidence,
	}
	out, err := s.Svc.SearchKnowledge(r.Context(), userMessage, opts, s.allowedACLIDs(p))
	if err != nil {
		if agentBadRequestError(w, err) {
			return
		}
		if strings.Contains(strings.ToLower(err.Error()), "query is required") {
			writeError(w, badRequest(err.Error()))
			return
		}
		writeError(w, err)
		return
	}
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "http_recall", "knowledge", out.SearchID, p.ACLPolicyID, "allow", fmt.Sprintf("top_k=%d", in.TopK)))
	writeSelfReinforcementHeader(w, out)
	writeJSON(w, http.StatusOK, out)
}

// writeSelfReinforcementHeader mirrors the response JSON self_reinforcement
// marker as an HTTP header so agent adapters can detect degraded fail-safe
// filtering without parsing the body.
func writeSelfReinforcementHeader(w http.ResponseWriter, out *service.SearchResponse) {
	if w == nil || out == nil {
		return
	}
	writeSelfReinforcementMarker(w, out.SelfReinforcement)
}

// writeSelfReinforcementMarker writes the R-11 guard marker header
// (off | applied | degraded) for search-derived responses.
func writeSelfReinforcementMarker(w http.ResponseWriter, marker string) {
	if w == nil {
		return
	}
	if marker == "" {
		marker = "off"
	}
	w.Header().Set(agentSelfReinforcementHeader, marker)
}

// handleAgentSelftest serves POST /api/agent/selftest. It reports whether the
// current key can use the v1 contract: authentication, search permission,
// feedback permission, database reachability, search backend readiness and
// Wiki-Hint capability. The probe is read-only: it never runs a search, never
// writes search_event/wiki_hint_event/feedback/audit rows and never returns
// key material. Authentication failures are still handled by authHandler (401);
// a valid key with missing capabilities gets 200 with ok=false and per-step
// details so the caller can see exactly what to fix.
func (s *Server) handleAgentSelftest(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := r.Context()
	steps := make([]agentSelftestStep, 0, 6)
	add := func(name string, ok bool, detail string) {
		steps = append(steps, agentSelftestStep{Name: name, OK: ok, Detail: detail})
	}

	// Auth: reaching this handler means authHandler already validated the key.
	add("auth", true, fmt.Sprintf("api key authenticated (role=%s)", p.Role))

	searchOK := s.canAgentSearch(p)
	searchDetail := "knowledge search allowed"
	if !searchOK {
		searchDetail = "missing search permission (needs knowledge search scope and ACL)"
	}
	add("search_permission", searchOK, searchDetail)

	feedbackOK := s.canAgentFeedback(p)
	feedbackDetail := "search feedback allowed"
	if !feedbackOK {
		feedbackDetail = "missing feedback permission (needs knowledge feedback scope/role; legacy search scope also works)"
	}
	add("feedback_permission", feedbackOK, feedbackDetail)

	dbOK, dbDetail := s.selftestStore(ctx)
	add("store", dbOK, dbDetail)

	backendOK, backendDetail := s.selftestSearchBackend(ctx, dbOK)
	add("search_backend", backendOK, backendDetail)

	wikiOK, wikiDetail := s.selftestWikiHint()
	add("wiki_hint", wikiOK, wikiDetail)

	ok := true
	for _, step := range steps {
		if !step.OK {
			ok = false
		}
	}
	writeJSON(w, http.StatusOK, agentSelftestResponse{
		OK:              ok,
		ContractVersion: agentUsageContractVersion,
		Steps:           steps,
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
	})
}

// selftestStore pings the database without mutating anything. Details only
// name the backend and schema version, never credentials or DSNs.
func (s *Server) selftestStore(ctx context.Context) (bool, string) {
	if s.St == nil || s.St.DB == nil {
		return false, "store not initialized"
	}
	if err := s.St.DB.PingContext(ctx); err != nil {
		return false, "database unreachable"
	}
	if v, err := s.St.SchemaVersion(ctx); err == nil {
		return true, fmt.Sprintf("database reachable (backend=%s, schema=%s)", s.St.Backend, v)
	}
	return true, fmt.Sprintf("database reachable (backend=%s)", s.St.Backend)
}

// selftestSearchBackend checks the configured retrieval backend. In lancedb
// mode it calls the worker Health endpoint; the embedded fallback is ready when
// the database is reachable.
func (s *Server) selftestSearchBackend(ctx context.Context, dbOK bool) (bool, string) {
	if s.Svc == nil {
		return false, "service not initialized"
	}
	if s.Svc.Search != nil {
		if err := s.Svc.Search.Health(ctx); err != nil {
			return false, "lancedb search worker unhealthy"
		}
		return true, "lancedb search worker healthy"
	}
	backend := strings.TrimSpace(s.Cfg.SearchBackend)
	if backend == "" {
		backend = "embedded"
	}
	if !dbOK {
		return false, fmt.Sprintf("%s search backend unavailable: database not reachable", backend)
	}
	return true, fmt.Sprintf("%s search backend ready (in-process fallback)", backend)
}

// selftestWikiHint reports whether the default non-citable hint mechanism is
// enabled. Disabling it is supported, but then the wiki_hint step is reported
// as not ok so the selftest reflects the deployed capability.
func (s *Server) selftestWikiHint() (bool, string) {
	if s.Svc == nil {
		return false, "service not initialized"
	}
	if !s.Svc.MVP.WikiHintEnabled {
		return false, "disabled by configuration (wiki_hint_enabled=false)"
	}
	return true, fmt.Sprintf("enabled (limit=%d, summary_chars=%d)", s.Svc.MVP.WikiHintLimit, s.Svc.MVP.WikiHintSummaryChars)
}
