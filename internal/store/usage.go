package store

import (
	"context"
	"fmt"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// UsageStats returns raw AUC usage counts for rows created at/after since.
// The window boundary is inclusive (created_at >= since).
func (s *Store) UsageStats(ctx context.Context, since string) (domain.UsageStats, error) {
	var u domain.UsageStats
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM turn_conclusion WHERE created_at >= ?", since).Scan(&u.TurnConclusions); err != nil {
		return u, fmt.Errorf("count turn conclusions: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM search_event WHERE created_at >= ?", since).Scan(&u.Searches); err != nil {
		return u, fmt.Errorf("count searches: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(DISTINCT session_id) FROM turn_conclusion WHERE created_at >= ? AND session_id <> ''", since).Scan(&u.SessionsWithTurn); err != nil {
		return u, fmt.Errorf("count sessions with turn: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(DISTINCT e.session_id) FROM search_event e JOIN turn_conclusion t ON t.session_id = e.session_id WHERE e.session_id <> '' AND e.created_at >= ? AND t.created_at >= ?", since, since).Scan(&u.SessionsWithSearchAndTurn); err != nil {
		return u, fmt.Errorf("count sessions with search and turn: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(DISTINCT sf.search_id) FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id WHERE e.created_at >= ?", since).Scan(&u.FeedbackSearches); err != nil {
		return u, fmt.Errorf("count feedback searches: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(DISTINCT id) FROM search_event WHERE created_at >= ? AND result_count > 0", since).Scan(&u.SearchesWithResults); err != nil {
		return u, fmt.Errorf("count searches with results: %w", err)
	}
	return u, nil
}
