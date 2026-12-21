package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func (s *Store) GetSessionState(ctx context.Context, sessionID string) (domain.SessionState, bool, error) {
	var st domain.SessionState
	err := s.queryRow(ctx, "SELECT session_id, last_distilled_turn, updated_at FROM session_state WHERE session_id = ?", sessionID).
		Scan(&st.SessionID, &st.LastDistilledTurn, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SessionState{}, false, nil
	}
	if err != nil {
		return domain.SessionState{}, false, err
	}
	return st, true, nil
}

func (s *Store) SetSessionState(ctx context.Context, sessionID string, lastDistilledTurn int) error {
	now := domain.Now()
	if _, err := s.exec(ctx, "INSERT INTO session_state(session_id,last_distilled_turn,updated_at) VALUES(?,?,?) ON CONFLICT(session_id) DO UPDATE SET last_distilled_turn=?, updated_at=?",
		sessionID, lastDistilledTurn, now, lastDistilledTurn, now); err != nil {
		return err
	}
	return nil
}
