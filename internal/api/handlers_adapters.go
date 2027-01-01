package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/clientadapters"
)

// handleListAdapters serves GET /api/admin/adapters. It reports the current
// state of the optional compatibility adapters and never starts them.
func (s *Server) handleListAdapters(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if s.Adapters == nil {
		writeJSON(w, 200, clientadapters.Overview{AutoStart: false, Adapters: []clientadapters.Status{}})
		return
	}
	writeJSON(w, 200, s.Adapters.Overview())
}

// handleStartAdapter serves POST /api/admin/adapters/{name}/start. The optional
// JSON body {"api_key": "..."} supplies an agent API key for this start only;
// it is passed to the local adapter process environment and never persisted,
// logged, or returned. When omitted, SEAN_ADAPTER_AGENT_KEY / SEAN_AGENT_KEY
// is used.
func (s *Server) handleStartAdapter(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if s.Adapters == nil {
		writeError(w, &apiError{503, "E5031", "client adapter manager is unavailable"})
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	var in struct {
		APIKey string `json:"api_key"`
	}
	if err := decodeOptionalJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	st, err := s.Adapters.Start(r.Context(), name, in.APIKey)
	if err != nil {
		if errors.Is(err, clientadapters.ErrUnknownAdapter) {
			writeError(w, notFound("unknown client adapter"))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "adapter_start", "adapter", name, "", "allow", fmt.Sprintf("listen=%s key_source=%s", st.Listen, st.KeySource)))
	writeJSON(w, 200, map[string]any{"ok": true, "adapter": st})
}

// handleStopAdapter serves POST /api/admin/adapters/{name}/stop. It is
// idempotent: stopping an already stopped adapter succeeds.
func (s *Server) handleStopAdapter(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if s.Adapters == nil {
		writeError(w, &apiError{503, "E5031", "client adapter manager is unavailable"})
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	st, err := s.Adapters.Stop(r.Context(), name)
	if err != nil {
		if errors.Is(err, clientadapters.ErrUnknownAdapter) {
			writeError(w, notFound("unknown client adapter"))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "adapter_stop", "adapter", name, "", "allow", "status=stopped"))
	writeJSON(w, 200, map[string]any{"ok": true, "adapter": st})
}

// decodeOptionalJSON decodes a small JSON object, accepting an empty body as
// an empty object. It mirrors readJSON's JSON Content-Type rule when a body
// is present.
func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return badRequest("read body: " + err.Error())
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return badRequest("Content-Type must be application/json")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return badRequest("invalid JSON: " + err.Error())
	}
	return nil
}
