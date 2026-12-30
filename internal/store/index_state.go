package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
)

// knowledgeIndexStateCols is the canonical column list for
// knowledge_index_state. It is shared by the read/query helpers below.
const knowledgeIndexStateCols = "knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at"

// KnowledgeIndexState is one row of knowledge_index_state (§5.2.1). A missing
// row means the knowledge item's index status is unknown / not yet reconciled.
// Dirty means the item must be checked against indexed_fingerprint; Revision is
// bumped by every invalidation so index writes can use compare-and-swap.
type KnowledgeIndexState struct {
	KnowledgeID        string  `json:"knowledge_id"`
	Dirty              bool    `json:"dirty"`
	Revision           int64   `json:"revision"`
	IndexedFingerprint string  `json:"indexed_fingerprint"`
	EmbeddingModel     string  `json:"embedding_model"`
	EmbeddingDim       int     `json:"embedding_dim"`
	IndexedAt          *string `json:"indexed_at,omitempty"`
	LastError          string  `json:"last_error"`
	Attempts           int     `json:"attempts"`
	NextRetryAt        *string `json:"next_retry_at,omitempty"`
	UpdatedAt          string  `json:"updated_at"`
}

func scanKnowledgeIndexState(sc rowScanner) (KnowledgeIndexState, error) {
	var st KnowledgeIndexState
	var dirty int
	var indexedAt, nextRetryAt sql.NullString
	err := sc.Scan(&st.KnowledgeID, &dirty, &st.Revision, &st.IndexedFingerprint, &st.EmbeddingModel, &st.EmbeddingDim, &indexedAt, &st.LastError, &st.Attempts, &nextRetryAt, &st.UpdatedAt)
	st.Dirty = dirty != 0
	st.IndexedAt = nullStr(indexedAt)
	st.NextRetryAt = nullStr(nextRetryAt)
	return st, err
}

// InvalidateKnowledgeIndexTx marks one knowledge item dirty inside an existing
// transaction. It must be called in the same transaction as the knowledge/chunk
// write so an index reconciliation can never miss a committed change (§5.2.2).
// The upsert increments revision, clears the previous error/retry schedule and
// preserves indexed_fingerprint (reconcile compares the current fingerprint
// against it). Attempts are preserved until a successful index write resets
// them.
func (s *Store) InvalidateKnowledgeIndexTx(ctx context.Context, tx *sql.Tx, knowledgeID string) error {
	return invalidateKnowledgeIndexTx(ctx, tx, s.Backend, knowledgeID)
}

// InvalidateKnowledgeIndex marks one knowledge item dirty in its own
// transaction. Store write paths use the Tx variant together with their data
// change; this helper exists for callers that need a standalone invalidation.
func (s *Store) InvalidateKnowledgeIndex(ctx context.Context, knowledgeID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, knowledgeID); err != nil {
		return err
	}
	return tx.Commit()
}

func invalidateKnowledgeIndexTx(ctx context.Context, tx *sql.Tx, backend, knowledgeID string) error {
	_, err := tx.ExecContext(ctx, qForBackend(backend, `INSERT INTO knowledge_index_state
(knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at)
VALUES(?,1,1,'','',0,NULL,'',0,NULL,?)
ON CONFLICT(knowledge_id) DO UPDATE SET
  dirty = 1,
  -- PostgreSQL reports "column reference revision is ambiguous" when the
  -- target column is unqualified in ON CONFLICT DO UPDATE (excluded.revision
  -- also exists). Table-qualifying the target row works on both SQLite and PG.
  revision = knowledge_index_state.revision + 1,
  last_error = '',
  next_retry_at = NULL,
  updated_at = excluded.updated_at`), knowledgeID, domain.Now())
	if err != nil {
		return fmt.Errorf("invalidate knowledge index %s: %w", knowledgeID, err)
	}
	return nil
}

// MarkKnowledgeIndexed records a successful index write only when the state
// revision still matches revision (compare-and-swap). A mismatched revision
// means an edit landed while the index write was in flight, so the dirty flag
// must stay set and false is returned. When no state row exists (for example a
// new import path that has not been invalidated yet) a clean row is inserted
// with revision 1, dirty=0 and the supplied fingerprint/model/dim.
func (s *Store) MarkKnowledgeIndexed(ctx context.Context, knowledgeID string, revision int64, fingerprint, model string, dim int) (bool, error) {
	if revision < 1 {
		revision = 1
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := domain.Now()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE knowledge_index_state
SET dirty = 0, indexed_fingerprint = ?, embedding_model = ?, embedding_dim = ?, indexed_at = ?, last_error = '', attempts = 0, next_retry_at = NULL, updated_at = ?
WHERE knowledge_id = ? AND revision = ?`), fingerprint, model, dim, now, now, knowledgeID, revision)
	if err != nil {
		return false, fmt.Errorf("mark knowledge indexed %s: %w", knowledgeID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		// Either the row does not exist yet or its revision moved. Insert only
		// when absent; an existing row with a different revision is a lost CAS.
		res, err = tx.ExecContext(ctx, s.q(`INSERT INTO knowledge_index_state
(knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at)
VALUES(?,0,1,?,?,?,?,'',0,NULL,?)
ON CONFLICT(knowledge_id) DO NOTHING`), knowledgeID, fingerprint, model, dim, now, now)
		if err != nil {
			return false, fmt.Errorf("insert knowledge index state %s: %w", knowledgeID, err)
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if inserted == 0 {
			return false, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MarkKnowledgeIndexFailed records a failed index write while keeping the item
// dirty. attempts is incremented, last_error and next_retry_at are stored and
// revision is left unchanged. The update is scoped to revision so a stale
// failure for an older revision cannot overwrite the retry schedule of a newer
// edit; when the state row is still absent a dirty row is inserted. An empty
// nextRetryAt stores NULL (retry immediately / on the next reconcile pass).
func (s *Store) MarkKnowledgeIndexFailed(ctx context.Context, knowledgeID string, revision int64, lastError, nextRetryAt string) (bool, error) {
	if revision < 1 {
		revision = 1
	}
	var retry any
	if nextRetryAt != "" {
		retry = nextRetryAt
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := domain.Now()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE knowledge_index_state
SET dirty = 1, attempts = attempts + 1, last_error = ?, next_retry_at = ?, updated_at = ?
WHERE knowledge_id = ? AND revision = ?`), lastError, retry, now, knowledgeID, revision)
	if err != nil {
		return false, fmt.Errorf("mark knowledge index failed %s: %w", knowledgeID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		res, err = tx.ExecContext(ctx, s.q(`INSERT INTO knowledge_index_state
(knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at)
VALUES(?,1,?,'','',0,NULL,?,1,?,?)
ON CONFLICT(knowledge_id) DO NOTHING`), knowledgeID, revision, lastError, retry, now)
		if err != nil {
			return false, fmt.Errorf("insert failed knowledge index state %s: %w", knowledgeID, err)
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if inserted == 0 {
			return false, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// NextIndexRetryAt computes the exponential retry deadline after the given
// attempt count: 30s * 2^(attempts-1), capped at one hour. Callers pass the
// result as nextRetryAt to MarkKnowledgeIndexFailed.
func NextIndexRetryAt(now time.Time, attempts int) string {
	if attempts < 1 {
		attempts = 1
	}
	delay := 30 * time.Second
	for i := 1; i < attempts && delay < time.Hour; i++ {
		delay *= 2
	}
	if delay > time.Hour {
		delay = time.Hour
	}
	return now.UTC().Add(delay).Format(time.RFC3339Nano)
}

// GetKnowledgeIndexState loads one index state row. ErrNotFound means no state
// row exists (unknown / not yet reconciled).
func (s *Store) GetKnowledgeIndexState(ctx context.Context, knowledgeID string) (KnowledgeIndexState, error) {
	st, err := scanKnowledgeIndexState(s.queryRow(ctx, "SELECT "+knowledgeIndexStateCols+" FROM knowledge_index_state WHERE knowledge_id = ?", knowledgeID))
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	return st, err
}

// ListKnowledgeIndexStates returns index state rows ordered by knowledge id,
// for monitoring and rebuild helpers. limit <= 0 returns all rows.
func (s *Store) ListKnowledgeIndexStates(ctx context.Context, limit int) ([]KnowledgeIndexState, error) {
	query := "SELECT " + knowledgeIndexStateCols + " FROM knowledge_index_state ORDER BY knowledge_id"
	args := []any{}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KnowledgeIndexState{}
	for rows.Next() {
		st, err := scanKnowledgeIndexState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ListDirtyKnowledgeIndex returns dirty=1 states whose retry deadline is due
// (next_retry_at IS NULL, empty, or <= now) and whose knowledge row still
// exists. Orphaned state rows are handled by the stale path instead. Results
// are ordered deterministically and limited.
func (s *Store) ListDirtyKnowledgeIndex(ctx context.Context, now string, limit int) ([]KnowledgeIndexState, error) {
	if now == "" {
		now = domain.Now()
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := s.query(ctx, `SELECT `+prefixCols("s", knowledgeIndexStateCols)+`
FROM knowledge_index_state s
JOIN knowledge k ON k.id = s.knowledge_id
WHERE s.dirty = 1 AND (s.next_retry_at IS NULL OR s.next_retry_at = '' OR s.next_retry_at <= ?)
ORDER BY s.updated_at, s.knowledge_id
LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KnowledgeIndexState{}
	for rows.Next() {
		st, err := scanKnowledgeIndexState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ListStaleKnowledgeIndex returns index state rows with a recorded fingerprint
// whose knowledge no longer exists or is no longer searchable (status not
// active/provisional, or valid_to already elapsed at now). The SQL narrows the
// candidate set and the exact valid_to comparison matches
// ListSearchableChunks in Go (malformed timestamps count as not searchable).
func (s *Store) ListStaleKnowledgeIndex(ctx context.Context, now string, limit int) ([]KnowledgeIndexState, error) {
	if now == "" {
		now = domain.Now()
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > 5000 {
		limit = 5000
	}
	return s.listStaleKnowledgeIndex(ctx, now, limit)
}

func (s *Store) listStaleKnowledgeIndex(ctx context.Context, now string, limit int) ([]KnowledgeIndexState, error) {
	nowTime, err := time.Parse(time.RFC3339Nano, now)
	if err != nil {
		return nil, fmt.Errorf("parse stale cutoff %q: %w", now, err)
	}
	rows, err := s.query(ctx, `SELECT `+prefixCols("s", knowledgeIndexStateCols)+`,k.id,k.status,k.valid_to
FROM knowledge_index_state s
LEFT JOIN knowledge k ON k.id = s.knowledge_id
WHERE s.indexed_fingerprint <> ''
  AND (k.id IS NULL OR k.status NOT IN ('active','provisional') OR k.valid_to IS NOT NULL)
ORDER BY s.updated_at, s.knowledge_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KnowledgeIndexState{}
	for rows.Next() {
		var st KnowledgeIndexState
		var dirty int
		var indexedAt, nextRetryAt sql.NullString
		var kID, status, validTo sql.NullString
		if err := rows.Scan(&st.KnowledgeID, &dirty, &st.Revision, &st.IndexedFingerprint, &st.EmbeddingModel, &st.EmbeddingDim, &indexedAt, &st.LastError, &st.Attempts, &nextRetryAt, &st.UpdatedAt, &kID, &status, &validTo); err != nil {
			return nil, err
		}
		st.Dirty = dirty != 0
		st.IndexedAt = nullStr(indexedAt)
		st.NextRetryAt = nullStr(nextRetryAt)
		stale := false
		switch {
		case !kID.Valid:
			stale = true
		case status.String != "active" && status.String != "provisional":
			stale = true
		case validTo.Valid:
			if validTo.String == "" {
				stale = true
			} else if vt, err := time.Parse(time.RFC3339Nano, validTo.String); err != nil || !vt.After(nowTime) {
				stale = true
			}
		}
		if stale {
			out = append(out, st)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CountDirtyKnowledgeIndex counts dirty state rows whose knowledge still
// exists, matching the dirty reconcile candidate set. Intended for monitoring.
func (s *Store) CountDirtyKnowledgeIndex(ctx context.Context) (int, error) {
	var n int
	err := s.queryRow(ctx, `SELECT COUNT(*) FROM knowledge_index_state s JOIN knowledge k ON k.id = s.knowledge_id WHERE s.dirty = 1`).Scan(&n)
	return n, err
}

// CountStaleKnowledgeIndex counts state rows that would be returned by
// ListStaleKnowledgeIndex at now. Intended for monitoring.
func (s *Store) CountStaleKnowledgeIndex(ctx context.Context, now string) (int, error) {
	if now == "" {
		now = domain.Now()
	}
	stale, err := s.listStaleKnowledgeIndex(ctx, now, 0)
	if err != nil {
		return 0, err
	}
	return len(stale), nil
}

// DeleteKnowledgeIndexState removes one state row. Callers invoke it after the
// derived index entry was deleted or when an orphaned row has been reconciled.
func (s *Store) DeleteKnowledgeIndexState(ctx context.Context, knowledgeID string) (bool, error) {
	res, err := s.exec(ctx, "DELETE FROM knowledge_index_state WHERE knowledge_id = ?", knowledgeID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ClearKnowledgeIndexState deletes every index state row (for example before a
// full index rebuild). It returns the number of rows removed.
func (s *Store) ClearKnowledgeIndexState(ctx context.Context) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM knowledge_index_state")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BackfillChunkEmbeddingMeta fills unknown embedding_model/embedding_dim values
// (” / 0) on both live chunks and version snapshots with the current effective
// model/dim. Non-empty model values and non-zero dim values are never
// overwritten, so partially populated rows keep their known half and repeated
// calls are idempotent. It returns the number of rows touched across both
// tables.
func (s *Store) BackfillChunkEmbeddingMeta(ctx context.Context, model string, dim int) (int64, error) {
	if dim < 0 {
		dim = 0
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var total int64
	for _, table := range []string{"knowledge_chunk", "knowledge_version_chunk"} {
		res, err := tx.ExecContext(ctx, s.q(`UPDATE `+table+`
SET embedding_model = CASE WHEN embedding_model = '' THEN ? ELSE embedding_model END,
    embedding_dim = CASE WHEN embedding_dim = 0 THEN ? ELSE embedding_dim END
WHERE embedding_model = '' OR embedding_dim = 0`), model, dim)
		if err != nil {
			return 0, fmt.Errorf("backfill %s embedding meta: %w", table, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		total += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}
