package store

import (
	"context"
	"fmt"
)

// ChunkEmbeddingRebuildRow is one chunk row that needs its embedding and
// embedding_model/embedding_dim refreshed by the offline rebuild command
// (§5.2.5). For live knowledge_chunk rows Version is 0 and ID is the chunk id.
// For knowledge_version_chunk snapshots Version is the snapshot version and
// the update key is (KnowledgeID, Version, ChunkIndex); ID carries the
// historical chunk_id for diagnostics. Embedding is decoded float32 data and
// HasEmbedding distinguishes a stored empty vector from SQL NULL.
type ChunkEmbeddingRebuildRow struct {
	ID             string    `json:"id"`
	KnowledgeID    string    `json:"knowledge_id"`
	Version        int       `json:"version"`
	ChunkIndex     int       `json:"chunk_index"`
	Content        string    `json:"content"`
	ContentHash    string    `json:"content_hash"`
	Embedding      []float32 `json:"-"`
	HasEmbedding   bool      `json:"has_embedding"`
	EmbeddingModel string    `json:"embedding_model"`
	EmbeddingDim   int       `json:"embedding_dim"`
}

func clampRebuildLimit(limit int) int {
	if limit <= 0 {
		return 64
	}
	if limit > 1000 {
		return 1000
	}
	return limit
}

// ListLiveChunksNeedingEmbedding returns up to limit live knowledge_chunk rows
// whose embedding_model or embedding_dim differs from the target model/dim or
// whose embedding BLOB is NULL. Rows are updated in place by the caller, which
// makes the next query naturally continue with the remaining rows (resumable
// batching without a cursor). Embeddings are preserved unless explicitly
// re-embedded; this method only reads them.
func (s *Store) ListLiveChunksNeedingEmbedding(ctx context.Context, model string, dim, limit int) ([]ChunkEmbeddingRebuildRow, error) {
	rows, err := s.query(ctx, `SELECT id,knowledge_id,chunk_index,content,content_hash,embedding,embedding_model,embedding_dim
FROM knowledge_chunk
WHERE embedding_model <> ? OR embedding_dim <> ? OR embedding IS NULL
ORDER BY id
LIMIT ?`, model, dim, clampRebuildLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChunkEmbeddingRebuildRow{}
	for rows.Next() {
		var r ChunkEmbeddingRebuildRow
		var emb []byte
		if err := rows.Scan(&r.ID, &r.KnowledgeID, &r.ChunkIndex, &r.Content, &r.ContentHash, &emb, &r.EmbeddingModel, &r.EmbeddingDim); err != nil {
			return nil, err
		}
		r.Embedding = decodeEmbedding(emb)
		r.HasEmbedding = emb != nil
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListVersionChunksNeedingEmbedding returns up to limit knowledge_version_chunk
// snapshot rows needing the same model/dim refresh. The update key is
// (KnowledgeID, Version, ChunkIndex); Embeddings are read, never cleared.
func (s *Store) ListVersionChunksNeedingEmbedding(ctx context.Context, model string, dim, limit int) ([]ChunkEmbeddingRebuildRow, error) {
	rows, err := s.query(ctx, `SELECT knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,embedding_model,embedding_dim
FROM knowledge_version_chunk
WHERE embedding_model <> ? OR embedding_dim <> ? OR embedding IS NULL
ORDER BY knowledge_id, version, chunk_index
LIMIT ?`, model, dim, clampRebuildLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChunkEmbeddingRebuildRow{}
	for rows.Next() {
		var r ChunkEmbeddingRebuildRow
		var emb []byte
		if err := rows.Scan(&r.KnowledgeID, &r.Version, &r.ID, &r.ChunkIndex, &r.Content, &r.ContentHash, &emb, &r.EmbeddingModel, &r.EmbeddingDim); err != nil {
			return nil, err
		}
		r.Embedding = decodeEmbedding(emb)
		r.HasEmbedding = emb != nil
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateLiveChunkEmbedding stores a recomputed embedding together with its
// model/dim on one live chunk row. It returns ErrNotFound when the chunk id
// does not exist.
func (s *Store) UpdateLiveChunkEmbedding(ctx context.Context, id string, embedding []float32, model string, dim int) error {
	res, err := s.exec(ctx, "UPDATE knowledge_chunk SET embedding=?, embedding_model=?, embedding_dim=? WHERE id=?", encodeEmbedding(embedding), model, dim, id)
	if err != nil {
		return fmt.Errorf("update live chunk embedding %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateVersionChunkEmbedding stores a recomputed embedding together with its
// model/dim on one version snapshot row, keyed by (knowledge_id, version,
// chunk_index). It returns ErrNotFound when no matching snapshot row exists.
func (s *Store) UpdateVersionChunkEmbedding(ctx context.Context, knowledgeID string, version, chunkIndex int, embedding []float32, model string, dim int) error {
	res, err := s.exec(ctx, "UPDATE knowledge_version_chunk SET embedding=?, embedding_model=?, embedding_dim=? WHERE knowledge_id=? AND version=? AND chunk_index=?", encodeEmbedding(embedding), model, dim, knowledgeID, version, chunkIndex)
	if err != nil {
		return fmt.Errorf("update version chunk embedding %s v%d[%d]: %w", knowledgeID, version, chunkIndex, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CountChunksNeedingEmbedding reports how many live chunks and version snapshot
// chunks currently need re-embedding for the target model/dim. It is used for
// rebuild progress totals and preflight output.
func (s *Store) CountChunksNeedingEmbedding(ctx context.Context, model string, dim int) (live, version int, err error) {
	where := "WHERE embedding_model <> ? OR embedding_dim <> ? OR embedding IS NULL"
	if err = s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge_chunk "+where, model, dim, model, dim).Scan(&live); err != nil {
		return 0, 0, err
	}
	if err = s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk "+where, model, dim, model, dim).Scan(&version); err != nil {
		return 0, 0, err
	}
	return live, version, nil
}
