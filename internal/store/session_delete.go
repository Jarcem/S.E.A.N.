package store

import (
	"context"
	"fmt"
)

// SessionArtifactCounts reports how many per-session artifact rows an explicit
// session deletion removed. Knowledge items are erased through EraseKnowledge
// (with full residual cleanup) before these artifacts are removed.
type SessionArtifactCounts struct {
	TurnConclusions      int64
	DistillationTasks    int64
	SessionState         int64
	SearchEvents         int64
	SearchFeedback       int64
	WikiHintEvents       int64
	AgentTurns           int64
	ErrorCitationReviews int64
}

// ListKnowledgeIDsBySourceSession returns the knowledge ids distilled from one
// agent session. They are the items an explicit session deletion must erase
// completely.
func (s *Store) ListKnowledgeIDsBySourceSession(ctx context.Context, sessionID string) ([]string, error) {
	rows, err := s.query(ctx, "SELECT id FROM knowledge WHERE source_session_id = ? ORDER BY id", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeleteSessionArtifacts removes the session-scoped rows for one agent session
// in a single transaction: search events (and their feedback and optional
// error-citation reviews), wiki hint events, agent turns, turn conclusions,
// distillation tasks and session state. It is idempotent and returns per-table
// row counts. Knowledge rows are intentionally not touched here; callers erase
// them first via ListKnowledgeIDsBySourceSession + EraseKnowledge so the wiki
// page and source files are cleaned as well.
func (s *Store) DeleteSessionArtifacts(ctx context.Context, sessionID string) (SessionArtifactCounts, error) {
	var counts SessionArtifactCounts
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return counts, err
	}
	defer func() { _ = tx.Rollback() }()

	// Optional table from the parallel R-02 branch: clean reviews attached to
	// this session's searches while the search_event rows still exist.
	hasReviews, err := tableExistsTx(ctx, tx, s.Backend, "error_citation_review")
	if err != nil {
		return counts, fmt.Errorf("inspect error_citation_review: %w", err)
	}
	if hasReviews {
		res, err := tx.ExecContext(ctx, qForBackend(s.Backend, "DELETE FROM error_citation_review WHERE search_id IN (SELECT id FROM search_event WHERE session_id = ?)"), sessionID)
		if err != nil {
			return counts, fmt.Errorf("delete session error_citation_review: %w", err)
		}
		counts.ErrorCitationReviews, _ = res.RowsAffected()
	}

	steps := []struct {
		name string
		q    string
		dst  *int64
	}{
		{"search_feedback", "DELETE FROM search_feedback WHERE search_id IN (SELECT id FROM search_event WHERE session_id = ?)", &counts.SearchFeedback},
		{"search_event", "DELETE FROM search_event WHERE session_id = ?", &counts.SearchEvents},
		{"wiki_hint_event", "DELETE FROM wiki_hint_event WHERE session_id = ?", &counts.WikiHintEvents},
		{"agent_turn", "DELETE FROM agent_turn WHERE session_id = ?", &counts.AgentTurns},
		{"turn_conclusion", "DELETE FROM turn_conclusion WHERE session_id = ?", &counts.TurnConclusions},
		{"distillation_task", "DELETE FROM distillation_task WHERE session_id = ?", &counts.DistillationTasks},
		{"session_state", "DELETE FROM session_state WHERE session_id = ?", &counts.SessionState},
	}
	for _, st := range steps {
		res, err := tx.ExecContext(ctx, qForBackend(s.Backend, st.q), sessionID)
		if err != nil {
			return counts, fmt.Errorf("delete session %s: %w", st.name, err)
		}
		*st.dst, _ = res.RowsAffected()
	}
	if err := tx.Commit(); err != nil {
		return SessionArtifactCounts{}, fmt.Errorf("commit session artifact cleanup: %w", err)
	}
	return counts, nil
}
