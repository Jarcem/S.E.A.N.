package store

import (
	"context"
	"fmt"
	"strings"
)

// DeleteKnowledgeBySource removes knowledge derived from one source document
// before a re-import, keeping a single active derivation per source.
func (s *Store) DeleteKnowledgeBySource(ctx context.Context, sourceDocID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, s.q("SELECT id FROM knowledge WHERE source_document_id = ?"), sourceDocID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(ids) == 0 {
		return tx.Commit()
	}
	qmarks := placeholders(len(ids))
	args := make([]any, len(ids))
	for i, v := range ids {
		args[i] = v
	}
	stmts := []string{
		"DELETE FROM evidence WHERE knowledge_id IN (" + qmarks + ")",
		"DELETE FROM knowledge_chunk WHERE knowledge_id IN (" + qmarks + ")",
		"DELETE FROM knowledge_version_chunk WHERE knowledge_id IN (" + qmarks + ")",
		"DELETE FROM knowledge_version WHERE knowledge_id IN (" + qmarks + ")",
		"DELETE FROM activation_edge WHERE src_id IN (" + qmarks + ") OR dst_id IN (" + qmarks + ")",
		"DELETE FROM activation_node WHERE node_id IN (" + qmarks + ")",
		"DELETE FROM knowledge WHERE id IN (" + qmarks + ")",
	}
	for _, st := range stmts {
		a := args
		if strings.Contains(st, "src_id") {
			a = append(append([]any{}, args...), args...)
		}
		if _, err := tx.ExecContext(ctx, s.q(st), a...); err != nil {
			return fmt.Errorf("cleanup source knowledge: %w", err)
		}
	}
	return tx.Commit()
}
