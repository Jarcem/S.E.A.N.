package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// UpsertAgentTurn records a platform turn idempotently. The unique key is
// (session_id, turn_id): retries update non-empty metadata in place while
// preserving the original id and created_at, so a single turn can never be
// double-counted in the wiki_hint_turn_coverage denominator.
func (s *Store) UpsertAgentTurn(ctx context.Context, t domain.AgentTurn) error {
	if t.ID == "" {
		t.ID = domain.NewID("aturn")
	}
	if t.CreatedAt == "" {
		t.CreatedAt = domain.Now()
	}
	_, err := s.exec(ctx,
		"INSERT INTO agent_turn(id,session_id,turn_id,platform,project_id,knowledge_domain,created_at) VALUES(?,?,?,?,?,?,?) "+
			"ON CONFLICT(session_id,turn_id) DO UPDATE SET "+
			"platform=CASE WHEN excluded.platform <> '' THEN excluded.platform ELSE agent_turn.platform END, "+
			"project_id=CASE WHEN excluded.project_id <> '' THEN excluded.project_id ELSE agent_turn.project_id END, "+
			"knowledge_domain=CASE WHEN excluded.knowledge_domain <> '' THEN excluded.knowledge_domain ELSE agent_turn.knowledge_domain END",
		t.ID, t.SessionID, t.TurnID, t.Platform, t.ProjectID, t.KnowledgeDomain, t.CreatedAt)
	return err
}

// GetAgentTurn loads the turn recorded for a (session_id, turn_id) pair.
func (s *Store) GetAgentTurn(ctx context.Context, sessionID, turnID string) (domain.AgentTurn, error) {
	var t domain.AgentTurn
	err := s.queryRow(ctx,
		"SELECT id,session_id,turn_id,platform,project_id,knowledge_domain,created_at FROM agent_turn WHERE session_id = ? AND turn_id = ?",
		sessionID, turnID).
		Scan(&t.ID, &t.SessionID, &t.TurnID, &t.Platform, &t.ProjectID, &t.KnowledgeDomain, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	return t, nil
}
