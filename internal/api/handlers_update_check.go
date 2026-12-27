package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

// handleGetUpdateCheckConfig returns the persisted update-check config. The
// optional token is write-only and is reported only as token_set.
func (s *Server) handleGetUpdateCheckConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadUpdateCheckConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	cfg.Token = ""
	writeJSON(w, http.StatusOK, cfg)
}

// handleSetUpdateCheckConfig updates enabled/interval/release API URL and an
// optional token. Omitted fields keep current values; an empty token keeps a
// previously stored token (environment tokens are never persisted).
func (s *Server) handleSetUpdateCheckConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Enabled         *bool   `json:"enabled"`
		IntervalMinutes *int    `json:"interval_minutes"`
		ReleaseAPIURL   *string `json:"release_api_url"`
		Token           *string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cur, err := s.Svc.LoadUpdateCheckConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.IntervalMinutes != nil {
		cur.IntervalMinutes = *in.IntervalMinutes
	}
	if in.ReleaseAPIURL != nil {
		cur.ReleaseAPIURL = strings.TrimSpace(*in.ReleaseAPIURL)
	}
	// Only a non-empty submitted token replaces the stored token; clearing the
	// UI field leaves any previously stored token untouched.
	cur.Token = ""
	if in.Token != nil {
		cur.Token = strings.TrimSpace(*in.Token)
	}
	saved, err := s.Svc.SaveUpdateCheckConfig(r.Context(), cur, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	if eff, lerr := s.Svc.LoadUpdateCheckConfig(r.Context()); lerr == nil {
		saved = eff
	}
	saved.Token = ""
	// An enabled config change gets an immediate background check so the
	// monitor reflects new settings without waiting for the next hourly tick.
	if saved.Enabled {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = s.Svc.RunUpdateCheck(ctx)
		}()
	}
	writeJSON(w, http.StatusOK, saved)
}
