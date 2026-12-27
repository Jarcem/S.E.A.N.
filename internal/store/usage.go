package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// notExcludedSessionSQL builds the shared SQL predicate that ignores synthetic
// sessions from AUC usage and Wiki-Hint metrics. The rule is a case-insensitive
// prefix match on session_id: smoke-*, selftest* and eval-*. It mirrors
// isExcludedSession and domain.ExcludedSessionPrefixes; keep all three in sync.
func notExcludedSessionSQL(column string) string {
	return "LOWER(COALESCE(" + column + ",'')) NOT LIKE 'smoke-%'" +
		" AND LOWER(COALESCE(" + column + ",'')) NOT LIKE 'selftest%'" +
		" AND LOWER(COALESCE(" + column + ",'')) NOT LIKE 'eval-%'"
}

// isExcludedSession reports whether a session id is synthetic and must be
// excluded from usage/Wiki-Hint metrics. The rule is the case-insensitive
// prefix list smoke-*, selftest* and eval-*. Empty ids are not excluded here.
func isExcludedSession(sessionID string) bool {
	s := strings.ToLower(sessionID)
	for _, prefix := range domain.ExcludedSessionPrefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// UsageStats returns raw AUC usage counts for rows created at/after since.
// The window boundary is inclusive (created_at >= since). Sessions matching
// the smoke-*/selftest*/eval-* exclusion rule are removed from every count,
// including feedback coverage (via the owning search_event).
func (s *Store) UsageStats(ctx context.Context, since string) (domain.UsageStats, error) {
	var u domain.UsageStats
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM turn_conclusion WHERE created_at >= ? AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.TurnConclusions); err != nil {
		return u, fmt.Errorf("count turn conclusions: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM search_event WHERE created_at >= ? AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.Searches); err != nil {
		return u, fmt.Errorf("count searches: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM search_event WHERE created_at >= ? AND session_id <> '' AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.SearchesWithSession); err != nil {
		return u, fmt.Errorf("count searches with session: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM search_event WHERE created_at >= ? AND session_id = '' AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.SearchesWithoutSession); err != nil {
		return u, fmt.Errorf("count searches without session: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(DISTINCT session_id) FROM turn_conclusion WHERE created_at >= ? AND session_id <> '' AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.SessionsWithTurn); err != nil {
		return u, fmt.Errorf("count sessions with turn: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(DISTINCT e.session_id) FROM search_event e JOIN turn_conclusion t ON t.session_id = e.session_id "+
			"WHERE e.session_id <> '' AND e.created_at >= ? AND t.created_at >= ? AND "+
			notExcludedSessionSQL("e.session_id")+" AND "+notExcludedSessionSQL("t.session_id"), since, since).
		Scan(&u.SessionsWithSearchAndTurn); err != nil {
		return u, fmt.Errorf("count sessions with search and turn: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(DISTINCT sf.search_id) FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id "+
			"WHERE e.created_at >= ? AND "+notExcludedSessionSQL("e.session_id"), since).
		Scan(&u.FeedbackSearches); err != nil {
		return u, fmt.Errorf("count feedback searches: %w", err)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(DISTINCT id) FROM search_event WHERE created_at >= ? AND result_count > 0 AND "+notExcludedSessionSQL("session_id"), since).
		Scan(&u.SearchesWithResults); err != nil {
		return u, fmt.Errorf("count searches with results: %w", err)
	}
	return u, nil
}
