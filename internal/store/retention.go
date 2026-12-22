package store

import (
	"context"
	"fmt"
)

// DeleteKnowledgeByID hard-deletes one knowledge item and its derived rows:
// evidence, chunks, version history, activation edges/nodes and any open
// decision ticket. It implements the right-to-erasure path (R-05).
func (s *Store) DeleteKnowledgeByID(ctx context.Context, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmts := []struct {
		q    string
		args []any
	}{
		{"DELETE FROM evidence WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_chunk WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_version WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM activation_edge WHERE src_id = ? OR dst_id = ?", []any{id, id}},
		{"DELETE FROM activation_node WHERE node_id = ?", []any{id}},
		{"DELETE FROM decision_ticket WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge WHERE id = ?", []any{id}},
	}
	for _, st := range stmts {
		if _, err := tx.ExecContext(ctx, s.q(st.q), st.args...); err != nil {
			return fmt.Errorf("delete knowledge %s: %w", id, err)
		}
	}
	return tx.Commit()
}

// ClearTurnConclusionContent removes the long-lived raw assistant text after a
// turn has been distilled, keeping only the conclusion digest (R-05).
func (s *Store) ClearTurnConclusionContent(ctx context.Context, id string) error {
	_, err := s.exec(ctx, "UPDATE turn_conclusion SET content = '', content_ref = '' WHERE id = ?", id)
	return err
}

// DeleteAuditBefore removes audit events older than cutoff (RFC3339) and returns
// the number of rows removed (R-05 retention cleanup).
func (s *Store) DeleteAuditBefore(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM audit_log WHERE ts < ?", cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
