package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

// knowledge_version_chunk stores the immutable per-version chunk snapshots
// (R-04). A snapshot is written in the same transaction as the matching
// knowledge_version row: SaveKnowledgeBundle captures the initial chunks and
// UpdateKnowledgeWithChunk captures the current chunks after an edit. Readers
// that find no snapshot rows for a version fall back to the legacy behavior of
// rebuilding chunk 0 from the restored summary.
const knowledgeVersionChunkCols = "knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id"

func scanKnowledgeVersionChunk(sc rowScanner) (domain.KnowledgeChunk, int, error) {
	var c domain.KnowledgeChunk
	var version int
	var emb []byte
	err := sc.Scan(&c.KnowledgeID, &version, &c.ID, &c.ChunkIndex, &c.Content, &c.ContentHash, &emb, &c.ACLPolicyID, &c.PageNo, &c.SourceDocID)
	c.Embedding = decodeEmbedding(emb)
	return c, version, err
}

// GetKnowledgeVersionChunks returns the chunk snapshot recorded for one
// knowledge version, ordered by chunk_index then chunk_id. It returns an empty
// slice (and no error) for legacy versions that predate snapshots, so callers
// can distinguish "no snapshot" from a storage failure.
func (s *Store) GetKnowledgeVersionChunks(ctx context.Context, knowledgeID string, version int) ([]domain.KnowledgeChunk, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeVersionChunkCols+" FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = ? ORDER BY chunk_index, chunk_id", knowledgeID, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, _, err := scanKnowledgeVersionChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CountKnowledgeVersionChunks reports how many snapshot rows exist for one
// knowledge version. Zero means the version predates snapshots (legacy).
func (s *Store) CountKnowledgeVersionChunks(ctx context.Context, knowledgeID string, version int) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = ?", knowledgeID, version).Scan(&n)
	return n, err
}

func (s *Store) insertKnowledgeVersionChunkTx(ctx context.Context, tx *sql.Tx, knowledgeID string, version int, c domain.KnowledgeChunk) error {
	_, err := tx.ExecContext(ctx, s.q("INSERT INTO knowledge_version_chunk("+knowledgeVersionChunkCols+") VALUES(?,?,?,?,?,?,?,?,?,?)"),
		knowledgeID, version, c.ID, c.ChunkIndex, c.Content, c.ContentHash, encodeEmbedding(c.Embedding), c.ACLPolicyID, c.PageNo, c.SourceDocID)
	return err
}

// snapshotKnowledgeChunksTx copies the current knowledge_chunk rows into
// knowledge_version_chunk for the given version. It must run inside the same
// transaction that wrote the knowledge_version row so a snapshot can never be
// observed without its version (or vice versa).
func (s *Store) snapshotKnowledgeChunksTx(ctx context.Context, tx *sql.Tx, knowledgeID string, version int) error {
	rows, err := tx.QueryContext(ctx, s.q("SELECT "+chunkCols+" FROM knowledge_chunk WHERE knowledge_id = ? ORDER BY chunk_index, id"), knowledgeID)
	if err != nil {
		return err
	}
	chunks := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, err := scanChunk(rows)
		if err != nil {
			rows.Close()
			return err
		}
		chunks = append(chunks, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, c := range chunks {
		if err := s.insertKnowledgeVersionChunkTx(ctx, tx, knowledgeID, version, c); err != nil {
			return fmt.Errorf("insert knowledge version chunk snapshot: %w", err)
		}
	}
	return nil
}

// knowledgeVersionChunksTx loads the snapshot rows for one version inside a
// restore transaction. It returns the same shape as GetKnowledgeVersionChunks.
func (s *Store) knowledgeVersionChunksTx(ctx context.Context, tx *sql.Tx, knowledgeID string, version int) ([]domain.KnowledgeChunk, error) {
	rows, err := tx.QueryContext(ctx, s.q("SELECT "+knowledgeVersionChunkCols+" FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = ? ORDER BY chunk_index, chunk_id"), knowledgeID, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, _, err := scanKnowledgeVersionChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
