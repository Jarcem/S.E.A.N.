package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// DefaultHintSearchLookahead is the fallback window used to attribute a
// search_event to an earlier Wiki-Hint in the same session when the hint event
// has no exact hint_id link. Exact attribution uses search_event.hint_id ->
// wiki_hint_event.id (and then search_feedback for adoption); the lookahead is
// only an approximation for legacy/unlinked hint events.
const DefaultHintSearchLookahead = 30 * time.Minute

type hintTurnKey struct {
	sessionID string
	turnID    string
}

type hintEventRow struct {
	ID        string
	At        time.Time
	SessionID string
	TurnID    string
	Hints     string
	HintCount int
}

type hintExposureRow struct {
	at          time.Time
	hintID      string
	sessionID   string
	knowledgeID string
}

type hintSearchRow struct {
	ID        string
	SessionID string
	HintID    string
	At        time.Time
}

// WikiHintStats aggregates the persistent Wiki-Hint metrics over rows created
// at/after since (inclusive), excluding smoke-*/selftest*/eval-* sessions.
//
// Metrics and their raw denominators:
//   - wiki_hint_turn_coverage = hinted turns / agent_turn rows
//   - hint_exposure_count     = sum(hint_count)
//   - hint_to_search_rate     = hinted turns attributed to a search / hinted turns.
//     Attribution is exact-first: a hint event with one or more search_event rows
//     carrying its hint_id (and a compatible session) is attributed through that
//     link; only hint events with no exact link fall back to a same-session search
//     in [hint time, hint time + lookahead].
//   - hint_to_adoption_rate   = hint-exposed knowledge_ids adopted / total
//     exposures (sum hint_count). Exact chain: hint_id -> linked search_event.id
//     -> search_feedback verdict='adopted' for a knowledge id in the hint. Only
//     hint events without any exact link fall back to the same-session adoption
//     window.
//   - knowledge_utilization_rate = distinct knowledge adopted via feedback in
//     the window (non-excluded sessions) / active knowledge (status='active')
//
// A hint event is never treated as a search: search_task_coverage is computed
// only from search_event elsewhere. All rates are derived by the caller so an
// empty denominator stays null instead of becoming 0 or NaN.
func (s *Store) WikiHintStats(ctx context.Context, since string, lookahead time.Duration) (domain.WikiHintStats, error) {
	var out domain.WikiHintStats
	if lookahead <= 0 {
		lookahead = DefaultHintSearchLookahead
	}
	out.SearchLookaheadMinutes = int(lookahead / time.Minute)
	sinceAt, err := parseUsageTime(since)
	if err != nil {
		return out, fmt.Errorf("parse hint stats since %q: %w", since, err)
	}

	// Denominator: distinct reported turns in the window.
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM agent_turn WHERE created_at >= ? AND session_id <> '' AND turn_id <> '' AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&out.AgentTurns); err != nil {
		return out, fmt.Errorf("count agent turns: %w", err)
	}

	// Hint events. All rows are loaded so a search can resolve a hint_id link
	// even when the hint itself is just outside the metrics window; only
	// in-window, non-excluded hint events count toward coverage/exposures.
	hintRows, err := s.query(ctx,
		"SELECT id,session_id,turn_id,hints,hint_count,created_at FROM wiki_hint_event ORDER BY created_at, id")
	if err != nil {
		return out, fmt.Errorf("list wiki hint events: %w", err)
	}
	allHintsByID := map[string]hintEventRow{}
	hintTurns := map[hintTurnKey][]hintEventRow{}
	var exposures []hintExposureRow
	for hintRows.Next() {
		var id, sessionID, turnID, hints, createdAt string
		var hintCount int
		if err := hintRows.Scan(&id, &sessionID, &turnID, &hints, &hintCount, &createdAt); err != nil {
			hintRows.Close()
			return out, fmt.Errorf("scan wiki hint event: %w", err)
		}
		hintAt, err := parseUsageTime(createdAt)
		if err != nil {
			hintRows.Close()
			return out, fmt.Errorf("parse wiki hint created_at %q: %w", createdAt, err)
		}
		row := hintEventRow{ID: id, At: hintAt, SessionID: sessionID, TurnID: turnID, Hints: hints, HintCount: hintCount}
		allHintsByID[id] = row
		if hintAt.Before(sinceAt) || isExcludedSession(sessionID) {
			continue
		}
		out.HintEvents++
		out.HintExposureCount += hintCount
		if sessionID != "" && turnID != "" {
			key := hintTurnKey{sessionID: sessionID, turnID: turnID}
			hintTurns[key] = append(hintTurns[key], row)
		}
		// A corrupt hints payload must not fail the whole dashboard; it still
		// counts toward hint_count (exposure) but contributes no knowledge ids.
		items, _ := HintsDecode(hints)
		for _, item := range items {
			if item.KnowledgeID == "" || sessionID == "" {
				continue
			}
			exposures = append(exposures, hintExposureRow{at: hintAt, hintID: id, sessionID: sessionID, knowledgeID: item.KnowledgeID})
		}
	}
	if err := hintRows.Err(); err != nil {
		hintRows.Close()
		return out, fmt.Errorf("iterate wiki hint events: %w", err)
	}
	hintRows.Close()
	out.HintedTurns = len(hintTurns)

	// Same-session searches in the window (fallback) plus exact hint_id links.
	searches, err := s.searchEventsForHints(ctx, since)
	if err != nil {
		return out, err
	}
	searchTimes := map[string][]time.Time{}
	exactByHint := map[string][]hintSearchRow{}
	for _, sr := range searches {
		if sr.SessionID != "" {
			searchTimes[sr.SessionID] = append(searchTimes[sr.SessionID], sr.At)
		}
		if sr.HintID == "" {
			continue
		}
		hint, ok := allHintsByID[sr.HintID]
		if !ok {
			continue
		}
		if hint.SessionID != "" && hint.SessionID != sr.SessionID {
			continue
		}
		exactByHint[sr.HintID] = append(exactByHint[sr.HintID], sr)
		out.HintIDLinkedSearches++
	}
	for sessionID := range searchTimes {
		sort.Slice(searchTimes[sessionID], func(i, j int) bool { return searchTimes[sessionID][i].Before(searchTimes[sessionID][j]) })
	}

	// Hint→search attribution. A hint event with an exact link uses only that
	// link; the time-window fallback applies only when the hint has no link.
	for key, hints := range hintTurns {
		hit, hasExact := false, false
		for _, h := range hints {
			if len(exactByHint[h.ID]) > 0 {
				hasExact = true
				hit = true
				continue
			}
			if hasEventInWindow(searchTimes[key.sessionID], h.At, h.At.Add(lookahead)) {
				hit = true
			}
		}
		if hit {
			out.HintedTurnsWithSearch++
		}
		if hasExact {
			out.ExactAttributedTurns++
		} else {
			out.ApproxFallbackTurns++
		}
	}
	switch {
	case out.HintedTurns == 0:
		out.AttributionMode = "none"
	case out.ExactAttributedTurns == 0:
		out.AttributionMode = "approximate"
	case out.ApproxFallbackTurns == 0:
		out.AttributionMode = "exact"
	default:
		out.AttributionMode = "mixed"
	}

	// Adopted feedback in the window: utilization numerator plus adoption
	// evidence for hint exposures. Exact chain first (linked search ids), then
	// same-session fallback only for hint events without any exact link.
	adoptedBySession, adoptedBySearch, adoptedDistinct, err := s.adoptedFeedbackSince(ctx, since)
	if err != nil {
		return out, err
	}
	out.AdoptedKnowledge = len(adoptedDistinct)
	for _, exp := range exposures {
		if exact := exactByHint[exp.hintID]; len(exact) > 0 {
			for _, sr := range exact {
				if adoptedBySearch[sr.ID][exp.knowledgeID] {
					out.HintAdoptedExposures++
					break
				}
			}
			continue
		}
		times := adoptedBySession[exp.sessionID][exp.knowledgeID]
		if hasEventInWindow(times, exp.at, time.Time{}) {
			out.HintAdoptedExposures++
		}
	}

	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge WHERE status = 'active'").Scan(&out.ActiveKnowledge); err != nil {
		return out, fmt.Errorf("count active knowledge: %w", err)
	}
	return out, nil
}

// searchEventsForHints lists in-window, non-excluded search events with the
// identifiers needed for exact hint attribution and same-session fallback.
func (s *Store) searchEventsForHints(ctx context.Context, since string) ([]hintSearchRow, error) {
	rows, err := s.query(ctx,
		"SELECT id,session_id,hint_id,created_at FROM search_event WHERE created_at >= ? AND "+
			notExcludedSessionSQL("session_id")+" ORDER BY created_at, id", since)
	if err != nil {
		return nil, fmt.Errorf("list search events for hint metrics: %w", err)
	}
	defer rows.Close()
	out := []hintSearchRow{}
	for rows.Next() {
		var sr hintSearchRow
		var createdAt string
		if err := rows.Scan(&sr.ID, &sr.SessionID, &sr.HintID, &createdAt); err != nil {
			return nil, fmt.Errorf("scan search event for hint metrics: %w", err)
		}
		t, err := parseUsageTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse search created_at %q: %w", createdAt, err)
		}
		sr.At = t
		out = append(out, sr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate search events for hint metrics: %w", err)
	}
	return out, nil
}

// adoptedFeedbackSince returns adopted feedback grouped by session and
// knowledge id (fallback attribution), by search id and knowledge id (exact
// chain), plus the distinct adopted knowledge set over all non-excluded
// sessions (including searches with an empty session_id, which still represent
// a real adoption for knowledge_utilization_rate).
func (s *Store) adoptedFeedbackSince(ctx context.Context, since string) (map[string]map[string][]time.Time, map[string]map[string]bool, map[string]bool, error) {
	rows, err := s.query(ctx,
		"SELECT e.id,e.session_id,sf.knowledge_id,e.created_at FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id "+
			"WHERE sf.verdict = 'adopted' AND e.created_at >= ? AND "+notExcludedSessionSQL("e.session_id"), since)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list adopted feedback for hint metrics: %w", err)
	}
	defer rows.Close()
	bySession := map[string]map[string][]time.Time{}
	bySearch := map[string]map[string]bool{}
	distinct := map[string]bool{}
	for rows.Next() {
		var searchID, sessionID, knowledgeID, createdAt string
		if err := rows.Scan(&searchID, &sessionID, &knowledgeID, &createdAt); err != nil {
			return nil, nil, nil, fmt.Errorf("scan adopted feedback for hint metrics: %w", err)
		}
		if knowledgeID == "" {
			continue
		}
		t, err := parseUsageTime(createdAt)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse adopted search created_at %q: %w", createdAt, err)
		}
		distinct[knowledgeID] = true
		if bySearch[searchID] == nil {
			bySearch[searchID] = map[string]bool{}
		}
		bySearch[searchID][knowledgeID] = true
		if sessionID == "" {
			continue
		}
		if bySession[sessionID] == nil {
			bySession[sessionID] = map[string][]time.Time{}
		}
		bySession[sessionID][knowledgeID] = append(bySession[sessionID][knowledgeID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("iterate adopted feedback for hint metrics: %w", err)
	}
	for sessionID := range bySession {
		for knowledgeID := range bySession[sessionID] {
			times := bySession[sessionID][knowledgeID]
			sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		}
	}
	return bySession, bySearch, distinct, nil
}

// hasEventInWindow reports whether any sorted event time falls in [from, to].
// An empty to means no upper bound (used for hint→adoption).
func hasEventInWindow(times []time.Time, from, to time.Time) bool {
	if len(times) == 0 {
		return false
	}
	idx := sort.Search(len(times), func(i int) bool { return !times[i].Before(from) })
	if idx >= len(times) {
		return false
	}
	if to.IsZero() {
		return true
	}
	return !times[idx].After(to)
}

func parseUsageTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}
