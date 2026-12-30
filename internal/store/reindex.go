package store

import (
	"context"
	"fmt"
)

// DeleteKnowledgeBySource removes knowledge derived from one source document
// before a re-import, keeping a single active derivation per source. It uses
// the same complete per-knowledge cleanup as the R-05 erase path (version
// snapshots, Wiki read models, classification/conflict history, feedback,
// activation graph and search/hint payload references); the source document
// itself is kept because the import that is replacing these items still owns it.
func (s *Store) DeleteKnowledgeBySource(ctx context.Context, sourceDocID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, s.q("SELECT id,node_id FROM knowledge WHERE source_document_id = ?"), sourceDocID)
	if err != nil {
		return err
	}
	type ref struct{ id, nodeID string }
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.id, &r.nodeID); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(refs) == 0 {
		return tx.Commit()
	}
	for _, r := range refs {
		if _, _, err := eraseKnowledgeRowsTx(ctx, tx, s.Backend, r.id, r.nodeID); err != nil {
			return fmt.Errorf("cleanup source knowledge: %w", err)
		}
	}
	return tx.Commit()
}
