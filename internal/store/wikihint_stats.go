package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// DefaultHintSearchLookahead is the window used to attribute a search_event to
// an earlier Wiki-Hint in the same session. search_event does not yet carry
// hint_id, so hint→search is necessarily an approximation (same session,
// search at/after the hint event and within this lookahead).
const DefaultHintSearchLookahead = 30 * time.Minute

type hintTurnKey struct {
	sessionID string
	turnID    string
}

type hintExposureRow struct {
	at          time.Time
	sessionID   string
	knowledgeID string
}

// WikiHintStats aggregates the persistent Wiki-Hint metrics over rows created
// at/after since (inclusive), excluding smoke-*/selftest*/eval-* sessions.
//
// Metrics and their raw denominators:
//   - wiki_hint_turn_coverage = hinted turns / agent_turn rows
//   - hint_exposure_count     = sum(hint_count)
//   - hint_to_search_rate     = hinted turns with a same-session search in
//     [hint time, hint time + lookahead] / hinted turns
//   - hint_to_adoption_rate   = hint-exposed knowledge_ids later adopted in the
//     same session / total exposures (sum hint_count)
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

	// Denominator: distinct reported turns in the window.
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM agent_turn WHERE created_at >= ? AND session_id <> '' AND turn_id <> '' AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&out.AgentTurns); err != nil {
		return out, fmt.Errorf("count agent turns: %w", err)
	}

	// Hint events: coverage, exposure and adoption candidates.
	hintRows, err := s.query(ctx,
		"SELECT session_id,turn_id,hints,hint_count,created_at FROM wiki_hint_event WHERE created_at >= ? AND "+
			notExcludedSessionSQL("session_id")+" ORDER BY created_at, id", since)
	if err != nil {
		return out, fmt.Errorf("list wiki hint events: %w", err)
	}
	hintTimes := map[hintTurnKey][]time.Time{}
	var exposures []hintExposureRow
	for hintRows.Next() {
		var sessionID, turnID, hints, createdAt string
		var hintCount int
		if err := hintRows.Scan(&sessionID, &turnID, &hints, &hintCount, &createdAt); err != nil {
			hintRows.Close()
			return out, fmt.Errorf("scan wiki hint event: %w", err)
		}
		hintAt, err := parseUsageTime(createdAt)
		if err != nil {
			hintRows.Close()
			return out, fmt.Errorf("parse wiki hint created_at %q: %w", createdAt, err)
		}
		out.HintEvents++
		out.HintExposureCount += hintCount
		if sessionID != "" && turnID != "" {
			key := hintTurnKey{sessionID: sessionID, turnID: turnID}
			hintTimes[key] = append(hintTimes[key], hintAt)
		}
		// A corrupt hints payload must not fail the whole dashboard; it still
		// counts toward hint_count (exposure) but contributes no knowledge ids.
		items, _ := HintsDecode(hints)
		for _, item := range items {
			if item.KnowledgeID == "" || sessionID == "" {
				continue
			}
			exposures = append(exposures, hintExposureRow{at: hintAt, sessionID: sessionID, knowledgeID: item.KnowledgeID})
		}
	}
	if err := hintRows.Err(); err != nil {
		hintRows.Close()
		return out, fmt.Errorf("iterate wiki hint events: %w", err)
	}
	hintRows.Close()
	out.HintedTurns = len(hintTimes)

	// Same-session searches in the window, for hint→search attribution.
	searchTimes, err := s.searchTimesBySession(ctx, since)
	if err != nil {
		return out, err
	}
	for key, times := range hintTimes {
		searches := searchTimes[key.sessionID]
		hit := false
		for _, hintAt := range times {
			if hasEventInWindow(searches, hintAt, hintAt.Add(lookahead)) {
				hit = true
				break
			}
		}
		if hit {
			out.HintedTurnsWithSearch++
		}
	}

	// Adopted feedback in the window: utilization numerator plus adoption
	// evidence for same-session hint exposures.
	adoptedBySession, adoptedDistinct, err := s.adoptedFeedbackSince(ctx, since)
	if err != nil {
		return out, err
	}
	out.AdoptedKnowledge = len(adoptedDistinct)
	for _, exp := range exposures {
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

func (s *Store) searchTimesBySession(ctx context.Context, since string) (map[string][]time.Time, error) {
	rows, err := s.query(ctx,
		"SELECT session_id,created_at FROM search_event WHERE created_at >= ? AND session_id <> '' AND "+
			notExcludedSessionSQL("session_id"), since)
	if err != nil {
		return nil, fmt.Errorf("list search events for hint metrics: %w", err)
	}
	defer rows.Close()
	out := map[string][]time.Time{}
	for rows.Next() {
		var sessionID, createdAt string
		if err := rows.Scan(&sessionID, &createdAt); err != nil {
			return nil, fmt.Errorf("scan search event for hint metrics: %w", err)
		}
		t, err := parseUsageTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse search created_at %q: %w", createdAt, err)
		}
		out[sessionID] = append(out[sessionID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate search events for hint metrics: %w", err)
	}
	for sessionID := range out {
		sort.Slice(out[sessionID], func(i, j int) bool { return out[sessionID][i].Before(out[sessionID][j]) })
	}
	return out, nil
}

// adoptedFeedbackSince returns adopted feedback grouped by session and
// knowledge id, plus the distinct adopted knowledge set over all non-excluded
// sessions (including searches with an empty session_id, which still represent
// a real adoption for knowledge_utilization_rate).
func (s *Store) adoptedFeedbackSince(ctx context.Context, since string) (map[string]map[string][]time.Time, map[string]bool, error) {
	rows, err := s.query(ctx,
		"SELECT e.session_id,sf.knowledge_id,e.created_at FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id "+
			"WHERE sf.verdict = 'adopted' AND e.created_at >= ? AND "+notExcludedSessionSQL("e.session_id"), since)
	if err != nil {
		return nil, nil, fmt.Errorf("list adopted feedback for hint metrics: %w", err)
	}
	defer rows.Close()
	bySession := map[string]map[string][]time.Time{}
	distinct := map[string]bool{}
	for rows.Next() {
		var sessionID, knowledgeID, createdAt string
		if err := rows.Scan(&sessionID, &knowledgeID, &createdAt); err != nil {
			return nil, nil, fmt.Errorf("scan adopted feedback for hint metrics: %w", err)
		}
		if knowledgeID == "" {
			continue
		}
		t, err := parseUsageTime(createdAt)
		if err != nil {
			return nil, nil, fmt.Errorf("parse adopted search created_at %q: %w", createdAt, err)
		}
		distinct[knowledgeID] = true
		if sessionID == "" {
			continue
		}
		if bySession[sessionID] == nil {
			bySession[sessionID] = map[string][]time.Time{}
		}
		bySession[sessionID][knowledgeID] = append(bySession[sessionID][knowledgeID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate adopted feedback for hint metrics: %w", err)
	}
	for sessionID := range bySession {
		for knowledgeID := range bySession[sessionID] {
			times := bySession[sessionID][knowledgeID]
			sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		}
	}
	return bySession, distinct, nil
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
