package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

// R-08 same-session auto-publish circuit breaker.
//
// State is persisted per session in the existing settings table (no schema
// change) as JSON under "distill_session_breaker_<session>":
//
//	{"events":["<RFC3339Nano>", ...], "open_until":"...", "opened_at":"...", "opens":1}
//
// The breaker is a rolling window over bad auto-publish outcomes across every
// auto-publish trigger that can be attributed to a session (distillation,
// propose_knowledge and observation promotion):
//   - open conflict detected for the candidate
//   - candidate rejected by LLM conflict resolution
//   - conflict detector error (fail-closed)
//   - duplicate hit on a dedup path (distillation, proposal or promotion)
//
// Clean auto-publish candidates do not count as bad and do not reset the
// window (rolling window, so repeated bad outcomes in a burst accumulate even
// when interleaved with clean candidates). Events older than the configured
// window are pruned whenever the state is read for monitoring or updated.
// Once the bad-event count inside the window reaches the threshold, the breaker
// opens for the configured cooldown. While open (now < open_until), a
// distillation candidate that would otherwise auto-publish (active/observed) is
// held provisional with a review ticket and an audit event, and is never
// indexed, published or written to the LLM-Wiki. Conflict detection still runs
// for candidates that reach it; held candidates short-circuit before it.
// After the cooldown expires normal auto-publish resumes. Session A's breaker
// never affects session B because the state key and window are per session.

const sessionBreakerSettingPrefix = "distill_session_breaker_"

// Bad-event kinds recorded by the auto-publish paths.
const (
	breakerEventOpenConflict     = "open_conflict"
	breakerEventConflictRejected = "conflict_rejected"
	breakerEventDetectorError    = "conflict_detector_error"
	breakerEventDuplicate        = "duplicate"
)

type sessionBreakerState struct {
	Events    []string `json:"events,omitempty"`
	OpenUntil string   `json:"open_until,omitempty"`
	OpenedAt  string   `json:"opened_at,omitempty"`
	Opens     int      `json:"opens,omitempty"`
}

// SessionBreakerStatus is the per-session breaker view for monitoring and tests.
type SessionBreakerStatus struct {
	SessionID       string   `json:"session_id"`
	Enabled         bool     `json:"enabled"`
	Open            bool     `json:"open"`
	OpenUntil       string   `json:"open_until,omitempty"`
	BadEvents       int      `json:"bad_events"`
	Events          []string `json:"events,omitempty"`
	Threshold       int      `json:"threshold"`
	WindowMinutes   int      `json:"window_minutes"`
	CooldownMinutes int      `json:"cooldown_minutes"`
}

// SessionBreakerMonitorStatus is the monitor-facing aggregate of the R-08
// per-session auto-publish breakers. Sessions lists the sessions with an open
// breaker or at least one bad event in the current window.
type SessionBreakerMonitorStatus struct {
	Enabled         bool                   `json:"enabled"`
	Threshold       int                    `json:"threshold"`
	WindowMinutes   int                    `json:"window_minutes"`
	CooldownMinutes int                    `json:"cooldown_minutes"`
	OpenSessions    int                    `json:"open_sessions"`
	TrackedSessions int                    `json:"tracked_sessions"`
	Sessions        []SessionBreakerStatus `json:"sessions"`
}

func sessionBreakerSettingKey(sessionID string) string {
	return sessionBreakerSettingPrefix + sessionID
}

// autoPublishBreakerConfig returns the effective runtime breaker settings,
// falling back to the safe defaults when a zero-value Service/MVP config is
// encountered.
func (s *Service) autoPublishBreakerConfig() (enabled bool, threshold int, window, cooldown time.Duration) {
	enabled = s.MVP.AutoPublishBreakerEnabled
	threshold = s.MVP.AutoPublishBreakerThreshold
	if threshold < 1 {
		threshold = config.DefaultAutoPublishBreakerThreshold
	}
	windowMinutes := s.MVP.AutoPublishBreakerWindowMinutes
	if windowMinutes < 1 {
		windowMinutes = config.DefaultAutoPublishBreakerWindowMinutes
	}
	cooldownMinutes := s.MVP.AutoPublishBreakerCooldownMinutes
	if cooldownMinutes < 1 {
		cooldownMinutes = config.DefaultAutoPublishBreakerCooldownMinutes
	}
	return enabled, threshold, time.Duration(windowMinutes) * time.Minute, time.Duration(cooldownMinutes) * time.Minute
}

func (s *Service) loadSessionBreakerState(ctx context.Context, sessionID string) (sessionBreakerState, error) {
	var st sessionBreakerState
	raw, ok, err := s.St.GetSetting(ctx, sessionBreakerSettingKey(sessionID))
	if err != nil {
		return st, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return st, nil
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		// A corrupt breaker record must not block distillation; treat it as an
		// empty window so the next event rewrites clean state.
		return sessionBreakerState{}, nil
	}
	return st, nil
}

func (s *Service) saveSessionBreakerState(ctx context.Context, sessionID string, st sessionBreakerState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.St.SetSetting(ctx, sessionBreakerSettingKey(sessionID), string(raw))
}

// pruneBreakerEvents drops malformed events and events older than the rolling
// window, returning normalized RFC3339Nano timestamps in original order.
func pruneBreakerEvents(events []string, now time.Time, window time.Duration) []string {
	cutoff := now.Add(-window)
	out := make([]string, 0, len(events))
	for _, raw := range events {
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
		if err != nil || !t.After(cutoff) {
			continue
		}
		out = append(out, t.UTC().Format(time.RFC3339Nano))
	}
	return out
}

// sessionBreakerOpenAt reports whether the per-session breaker is currently open
// at now, plus its open_until and the number of bad events still in the window.
// It is read-only: stale events are ignored here and pruned on the next write.
func (s *Service) sessionBreakerOpenAt(ctx context.Context, sessionID string, now time.Time) (open bool, openUntil time.Time, badEvents int) {
	enabled, _, window, _ := s.autoPublishBreakerConfig()
	if !enabled || strings.TrimSpace(sessionID) == "" {
		return false, time.Time{}, 0
	}
	s.breakerMu.Lock()
	defer s.breakerMu.Unlock()
	st, err := s.loadSessionBreakerState(ctx, sessionID)
	if err != nil {
		return false, time.Time{}, 0
	}
	events := pruneBreakerEvents(st.Events, now, window)
	if st.OpenUntil != "" {
		if t, perr := time.Parse(time.RFC3339Nano, st.OpenUntil); perr == nil && now.Before(t) {
			return true, t.UTC(), len(events)
		}
	}
	return false, time.Time{}, len(events)
}

// autoPublishBreakerHold applies the per-session breaker to a candidate that
// passed the quality gate and would otherwise auto-publish (active/observed).
// When the session's breaker is open, it flips the decision to failed with a
// review reason and returns the hold note. It is shared by distillation,
// propose_knowledge and observation promotion so all auto-publish triggers use
// identical hold semantics. A candidate without a session id cannot be
// attributed and is never held.
func (s *Service) autoPublishBreakerHold(ctx context.Context, sessionID string, decision *QualityDecision) (bool, string) {
	if decision == nil || !decision.Passed || strings.TrimSpace(sessionID) == "" {
		return false, ""
	}
	if open, openUntil, badEvents := s.sessionBreakerOpenAt(ctx, sessionID, time.Now().UTC()); open {
		note := fmt.Sprintf("session auto-publish breaker is open until %s (bad_events=%d)", openUntil.Format(time.RFC3339Nano), badEvents)
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, note)
		return true, note
	}
	return false, ""
}

// recordSessionBreakerOutcome records one bad auto-publish outcome for a
// session. Calls without a session id are a no-op: the breaker cannot attribute
// them, so existing no-session behaviour is unchanged.
func (s *Service) recordSessionBreakerOutcome(ctx context.Context, sessionID, kind, actor, detail string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.recordSessionBreakerEvent(ctx, sessionID, kind, actor, detail)
}

// auditAutoPublishBreakerHold writes the shared auto_publish_breaker_hold audit
// for a held candidate. prefix optionally identifies the trigger (task,
// proposal, promotion) before the shared "session=... <note>" suffix.
func (s *Service) auditAutoPublishBreakerHold(ctx context.Context, actor, knowledgeID, aclID, sessionID, note, prefix string) {
	detail := fmt.Sprintf("session=%s %s", sessionID, note)
	if strings.TrimSpace(prefix) != "" {
		detail = strings.TrimSpace(prefix) + " " + detail
	}
	_ = s.audit(ctx, actor, "auto_publish_breaker_hold", "knowledge", knowledgeID, aclID, "allow", detail)
}

// recordSessionBreakerEvent records one bad distillation outcome for sessionID
// using the current wall clock.
func (s *Service) recordSessionBreakerEvent(ctx context.Context, sessionID, kind, actor, detail string) SessionBreakerStatus {
	return s.recordSessionBreakerEventAt(ctx, sessionID, kind, actor, detail, time.Now().UTC())
}

// recordSessionBreakerEventAt records one bad outcome at now, prunes events
// outside the rolling window, and opens the breaker (idempotently) when the
// threshold is reached. Opening writes an audit event plus an alert audit/webhook
// once per opening; subsequent bad events while already open do not extend the
// cooldown or emit duplicate alerts.
func (s *Service) recordSessionBreakerEventAt(ctx context.Context, sessionID, kind, actor, detail string, now time.Time) SessionBreakerStatus {
	enabled, threshold, window, cooldown := s.autoPublishBreakerConfig()
	status := SessionBreakerStatus{
		SessionID:       sessionID,
		Enabled:         enabled,
		Threshold:       threshold,
		WindowMinutes:   int(window / time.Minute),
		CooldownMinutes: int(cooldown / time.Minute),
	}
	if !enabled || strings.TrimSpace(sessionID) == "" {
		return status
	}
	now = now.UTC()
	s.breakerMu.Lock()
	st, err := s.loadSessionBreakerState(ctx, sessionID)
	if err != nil {
		s.breakerMu.Unlock()
		return status
	}
	st.Events = pruneBreakerEvents(st.Events, now, window)
	st.Events = append(st.Events, now.Format(time.RFC3339Nano))
	wasOpen := false
	if st.OpenUntil != "" {
		if t, perr := time.Parse(time.RFC3339Nano, st.OpenUntil); perr == nil && now.Before(t) {
			wasOpen = true
		}
	}
	openedNow := false
	if wasOpen {
		// Already open: keep the existing cooldown window untouched.
	} else if len(st.Events) >= threshold {
		until := now.Add(cooldown)
		st.OpenUntil = until.Format(time.RFC3339Nano)
		st.OpenedAt = now.Format(time.RFC3339Nano)
		st.Opens++
		openedNow = true
	} else {
		// Cooldown expired (or never opened): clear any stale deadline.
		st.OpenUntil = ""
	}
	saveErr := s.saveSessionBreakerState(ctx, sessionID, st)
	s.breakerMu.Unlock()
	if saveErr != nil {
		return status
	}
	status.BadEvents = len(st.Events)
	status.Events = append([]string(nil), st.Events...)
	if st.OpenUntil != "" {
		if t, perr := time.Parse(time.RFC3339Nano, st.OpenUntil); perr == nil && now.Before(t) {
			status.Open = true
			status.OpenUntil = t.UTC().Format(time.RFC3339Nano)
		}
	}
	if openedNow {
		openDetail := fmt.Sprintf("session=%s bad_events=%d threshold=%d window_minutes=%d cooldown_minutes=%d open_until=%s trigger=%s",
			sessionID, len(st.Events), threshold, int(window/time.Minute), int(cooldown/time.Minute), status.OpenUntil, kind)
		if strings.TrimSpace(detail) != "" {
			openDetail += " detail=" + detail
		}
		_ = s.audit(ctx, actor, "auto_publish_breaker_open", "distillation_session", sessionID, "", "allow", openDetail)
		s.emitAutoPublishBreakerAlert(ctx, sessionID, actor, fmt.Sprintf(
			"session %s auto-publish breaker opened: %d bad events in %d minutes (threshold %d), cooldown %d minutes, open_until=%s",
			sessionID, len(st.Events), int(window/time.Minute), threshold, int(cooldown/time.Minute), status.OpenUntil))
	}
	return status
}

// emitAutoPublishBreakerAlert follows the R-12 alert convention: an audit event
// with action "alert" and a best-effort webhook post to the configured URL.
func (s *Service) emitAutoPublishBreakerAlert(ctx context.Context, sessionID, actor, message string) {
	ev := AlertEvent{Rule: "auto_publish_breaker_open", Severity: "P2", Message: message}
	_ = s.audit(ctx, actor, "alert", "alert", ev.Rule, "", "allow", fmt.Sprintf("session=%s %s", sessionID, ev.Message))
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		ops = DefaultOperationsConfig()
	}
	if strings.TrimSpace(ops.AlertWebhookURL) == "" {
		return
	}
	_ = s.sendAlertWebhook(ops.AlertWebhookURL, []AlertEvent{ev})
}

// SessionBreakerMonitor returns the monitor-facing aggregate of per-session
// auto-publish breakers. Only sessions with an open breaker or bad events still
// inside the rolling window are listed.
func (s *Service) SessionBreakerMonitor(ctx context.Context) SessionBreakerMonitorStatus {
	enabled, threshold, window, cooldown := s.autoPublishBreakerConfig()
	out := SessionBreakerMonitorStatus{
		Enabled:         enabled,
		Threshold:       threshold,
		WindowMinutes:   int(window / time.Minute),
		CooldownMinutes: int(cooldown / time.Minute),
		Sessions:        []SessionBreakerStatus{},
	}
	s.breakerMu.Lock()
	defer s.breakerMu.Unlock()
	raw, err := s.St.ListSettingsByPrefix(ctx, sessionBreakerSettingPrefix)
	if err != nil {
		return out
	}
	now := time.Now().UTC()
	sessionIDs := make([]string, 0, len(raw))
	for key := range raw {
		if strings.HasPrefix(key, sessionBreakerSettingPrefix) {
			sessionIDs = append(sessionIDs, strings.TrimPrefix(key, sessionBreakerSettingPrefix))
		}
	}
	sort.Strings(sessionIDs)
	for _, sid := range sessionIDs {
		var st sessionBreakerState
		if v := strings.TrimSpace(raw[sessionBreakerSettingKey(sid)]); v != "" {
			if err := json.Unmarshal([]byte(v), &st); err != nil {
				continue
			}
		}
		events := pruneBreakerEvents(st.Events, now, window)
		open := false
		openUntil := ""
		if st.OpenUntil != "" {
			if t, perr := time.Parse(time.RFC3339Nano, st.OpenUntil); perr == nil && now.Before(t) {
				openUntil = t.UTC().Format(time.RFC3339Nano)
				open = enabled
			}
		}
		if !open && len(events) == 0 {
			continue
		}
		status := SessionBreakerStatus{
			SessionID:       sid,
			Enabled:         enabled,
			Open:            open,
			OpenUntil:       openUntil,
			BadEvents:       len(events),
			Threshold:       threshold,
			WindowMinutes:   int(window / time.Minute),
			CooldownMinutes: int(cooldown / time.Minute),
		}
		if len(events) > 0 {
			status.Events = events
		}
		if open {
			out.OpenSessions++
		}
		out.Sessions = append(out.Sessions, status)
	}
	out.TrackedSessions = len(out.Sessions)
	return out
}
