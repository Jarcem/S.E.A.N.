package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
)

const knowledgeCols = "id,node_id,title,summary,project_id,knowledge_domain,post_id,acl_policy_id,status,confidence,source_type,source_document_id,valid_from,valid_to,version,created_at,updated_at,owner,source_session_id,observation_until,authority_level,authority_reason,claim_key,claim_value,conflict_state,superseded_by"
const chunkCols = "id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id"
const evidenceCols = "id,knowledge_id,chunk_id,evidence_type,ref_path,page_no,quote,source_document_id,content_hash,verification,verified_at"

func scanKnowledge(sc rowScanner) (domain.Knowledge, error) {
	var k domain.Knowledge
	var vf, vt, obs sql.NullString
	err := sc.Scan(&k.ID, &k.NodeID, &k.Title, &k.Summary, &k.ProjectID, &k.KnowledgeDomain, &k.PostID, &k.ACLPolicyID, &k.Status, &k.Confidence, &k.SourceType, &k.SourceDocumentID, &vf, &vt, &k.Version, &k.CreatedAt, &k.UpdatedAt, &k.Owner, &k.SourceSessionID, &obs, &k.AuthorityLevel, &k.AuthorityReason, &k.ClaimKey, &k.ClaimValue, &k.ConflictState, &k.SupersededBy)
	k.ValidFrom, k.ValidTo = nullStr(vf), nullStr(vt)
	k.ObservationUntil = nullStr(obs)
	return k, err
}

// ListConflictCandidates returns the R-03 conflict candidate pool for one
// knowledge item: same ACL and same knowledge_domain, covering active,
// provisional and observed knowledge, excluding the item itself. Candidates in
// the same project are ordered first so conflict review prefers same-project
// facts before cross-project ones.
func (s *Store) ListConflictCandidates(ctx context.Context, aclID, domainName, projectID, excludeID string, limit int) ([]domain.Knowledge, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.query(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE acl_policy_id = ? AND knowledge_domain = ? AND status IN ('active','provisional','observed') AND id <> ? ORDER BY CASE WHEN project_id = ? THEN 0 ELSE 1 END, updated_at DESC, id DESC LIMIT ?", aclID, domainName, excludeID, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func decodeEmbedding(b []byte) []float32 {
	if len(b)%4 != 0 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func encodeEmbedding(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

func scanChunk(sc rowScanner) (domain.KnowledgeChunk, error) {
	var c domain.KnowledgeChunk
	var emb []byte
	err := sc.Scan(&c.ID, &c.KnowledgeID, &c.ChunkIndex, &c.Content, &c.ContentHash, &emb, &c.ACLPolicyID, &c.PageNo, &c.SourceDocID)
	c.Embedding = decodeEmbedding(emb)
	return c, err
}

func (s *Store) GetKnowledge(ctx context.Context, id string) (domain.Knowledge, error) {
	k, err := scanKnowledge(s.queryRow(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// ListObservationDue returns observed knowledge whose observation window has
// elapsed (observation_until <= cutoff), ready to be promoted.
func (s *Store) ListObservationDue(ctx context.Context, cutoff string) ([]domain.Knowledge, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE status = 'observed' AND observation_until IS NOT NULL AND observation_until <= ? ORDER BY observation_until, id", cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// PromoteKnowledge finalizes an observed item: status is set and its
// observation deadline is cleared.
func (s *Store) PromoteKnowledge(ctx context.Context, id, status string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET status=?, observation_until=NULL, updated_at=? WHERE id=?"), status, domain.Now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) GetKnowledgeByNode(ctx context.Context, nodeID string) (domain.Knowledge, error) {
	k, err := scanKnowledge(s.queryRow(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE node_id = ?", nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *Store) ListKnowledge(ctx context.Context, aclIDs []string, projectID, domainName string, includeInactive bool) ([]domain.Knowledge, error) {
	if len(aclIDs) == 0 {
		return []domain.Knowledge{}, nil
	}
	args := make([]any, 0, len(aclIDs)+2)
	args = append(args, aclIDsAsAny(aclIDs)...)
	query := "SELECT " + knowledgeCols + " FROM knowledge WHERE acl_policy_id IN (" + placeholders(len(aclIDs)) + ")"
	if !includeInactive {
		query += " AND status IN ('active','provisional')"
	}
	if projectID != "" {
		query += " AND project_id = ?"
		args = append(args, projectID)
	}
	if domainName != "" {
		query += " AND knowledge_domain = ?"
		args = append(args, domainName)
	}
	query += " ORDER BY updated_at DESC, id DESC"
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func aclIDsAsAny(ids []string) []any {
	out := make([]any, len(ids))
	for i, v := range ids {
		out[i] = v
	}
	return out
}

func (s *Store) ListAllKnowledge(ctx context.Context) ([]domain.Knowledge, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeCols+" FROM knowledge ORDER BY updated_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ListKnowledgeIDsBySource returns knowledge ids derived from one source document.
func (s *Store) ListKnowledgeIDsBySource(ctx context.Context, sourceDocID string) ([]string, error) {
	rows, err := s.query(ctx, "SELECT id FROM knowledge WHERE source_document_id = ? ORDER BY id", sourceDocID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) CountKnowledge(ctx context.Context) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge").Scan(&n)
	return n, err
}

func (s *Store) GetKnowledgeChunks(ctx context.Context, knowledgeID string) ([]domain.KnowledgeChunk, error) {
	rows, err := s.query(ctx, "SELECT "+chunkCols+" FROM knowledge_chunk WHERE knowledge_id = ? ORDER BY chunk_index", knowledgeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, err := scanChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetKnowledgeChunk returns one chunk by id. Evidence verification resolves
// chunk-linked evidence through this lookup, never through the raw source blob.
func (s *Store) GetKnowledgeChunk(ctx context.Context, id string) (domain.KnowledgeChunk, error) {
	c, err := scanChunk(s.queryRow(ctx, "SELECT "+chunkCols+" FROM knowledge_chunk WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// ListChunksBySourceDocument returns the chunks belonging to one source
// document within one ACL. Chunks written by the importer carry source_doc_id;
// legacy/backfilled chunks are resolved through their knowledge row's
// source_document_id as well. The ACL filter is always applied server-side.
func (s *Store) ListChunksBySourceDocument(ctx context.Context, sourceDocID, aclID string) ([]domain.KnowledgeChunk, error) {
	rows, err := s.query(ctx, "SELECT "+chunkCols+" FROM knowledge_chunk c WHERE c.acl_policy_id = ? AND (c.source_doc_id = ? OR c.knowledge_id IN (SELECT k.id FROM knowledge k WHERE k.source_document_id = ? AND k.acl_policy_id = ?)) ORDER BY c.knowledge_id, c.chunk_index, c.id", aclID, sourceDocID, sourceDocID, aclID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, err := scanChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type SearchChunk struct {
	Knowledge domain.Knowledge
	Chunk     domain.KnowledgeChunk
}

// ListSearchableChunks returns candidate chunks after server-side ACL and
// optional project/domain/post filtering. Valid_to is parsed and filtered
// fail-closed in Go (matching the search governance predicate) instead of
// relying on a textual timestamp comparison.
func (s *Store) ListSearchableChunks(ctx context.Context, aclIDs []string, projectID, domainName, postID string) ([]SearchChunk, error) {
	if len(aclIDs) == 0 {
		return []SearchChunk{}, nil
	}
	args := make([]any, 0, len(aclIDs)+3)
	args = append(args, aclIDsAsAny(aclIDs)...)
	query := "SELECT " + prefixCols("k", knowledgeCols) + "," + prefixCols("c", chunkCols) + " FROM knowledge_chunk c JOIN knowledge k ON k.id = c.knowledge_id WHERE k.acl_policy_id IN (" + placeholders(len(aclIDs)) + ") AND k.status IN ('active','provisional')"
	if projectID != "" {
		query += " AND k.project_id = ?"
		args = append(args, projectID)
	}
	if domainName != "" {
		query += " AND k.knowledge_domain = ?"
		args = append(args, domainName)
	}
	if postID != "" {
		query += " AND k.post_id = ?"
		args = append(args, postID)
	}
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchChunk{}
	now := time.Now().UTC()
	for rows.Next() {
		var k domain.Knowledge
		var c domain.KnowledgeChunk
		var scopes struct{ dummy int }
		_ = scopes
		var vf, vt, obs sql.NullString
		var emb []byte
		err := rows.Scan(&k.ID, &k.NodeID, &k.Title, &k.Summary, &k.ProjectID, &k.KnowledgeDomain, &k.PostID, &k.ACLPolicyID, &k.Status, &k.Confidence, &k.SourceType, &k.SourceDocumentID, &vf, &vt, &k.Version, &k.CreatedAt, &k.UpdatedAt, &k.Owner, &k.SourceSessionID, &obs, &k.AuthorityLevel, &k.AuthorityReason, &k.ClaimKey, &k.ClaimValue, &k.ConflictState, &k.SupersededBy, &c.ID, &c.KnowledgeID, &c.ChunkIndex, &c.Content, &c.ContentHash, &emb, &c.ACLPolicyID, &c.PageNo, &c.SourceDocID)
		if err != nil {
			return nil, err
		}
		k.ValidFrom, k.ValidTo = nullStr(vf), nullStr(vt)
		k.ObservationUntil = nullStr(obs)
		c.Embedding = decodeEmbedding(emb)
		if k.ValidTo != nil {
			validTo, perr := time.Parse(time.RFC3339Nano, *k.ValidTo)
			if perr != nil || !validTo.After(now) {
				continue
			}
		}
		out = append(out, SearchChunk{Knowledge: k, Chunk: c})
	}
	return out, rows.Err()
}

func (s *Store) ListKnowledgeChunksByACL(ctx context.Context, aclID string) ([]domain.KnowledgeChunk, error) {
	rows, err := s.query(ctx, "SELECT c.id,c.knowledge_id,c.chunk_index,c.content,c.content_hash,c.embedding,c.acl_policy_id,c.page_no,c.source_doc_id FROM knowledge_chunk c WHERE c.acl_policy_id = ? ORDER BY c.knowledge_id,c.chunk_index", aclID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeChunk{}
	for rows.Next() {
		c, err := scanChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveKnowledgeBundle inserts a new knowledge item, its first version, chunks,
// and evidence in one transaction.
func (s *Store) SaveKnowledgeBundle(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk, evidence []domain.Evidence, createdBy string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	commit := false
	defer func() {
		if !commit {
			_ = tx.Rollback()
		}
	}()
	q := s.q
	if k.ConflictState == "" {
		k.ConflictState = "none"
	}
	_, err = tx.ExecContext(ctx, q("INSERT INTO knowledge("+knowledgeCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"), k.ID, k.NodeID, k.Title, k.Summary, k.ProjectID, k.KnowledgeDomain, k.PostID, k.ACLPolicyID, k.Status, k.Confidence, k.SourceType, k.SourceDocumentID, k.ValidFrom, k.ValidTo, k.Version, k.CreatedAt, k.UpdatedAt, k.Owner, k.SourceSessionID, k.ObservationUntil, k.AuthorityLevel, k.AuthorityReason, k.ClaimKey, k.ClaimValue, k.ConflictState, k.SupersededBy)
	if err != nil {
		return fmt.Errorf("insert knowledge: %w", err)
	}
	h := sha256.Sum256([]byte(k.Title + "\n" + k.Summary))
	_, err = tx.ExecContext(ctx, q("INSERT INTO knowledge_version(id,knowledge_id,version,title,summary,content_hash,status,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?)"), domain.NewID("kv"), k.ID, k.Version, k.Title, k.Summary, hex.EncodeToString(h[:]), "published", createdBy, k.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert knowledge version: %w", err)
	}
	for _, c := range chunks {
		_, err = tx.ExecContext(ctx, q("INSERT INTO knowledge_chunk("+chunkCols+") VALUES(?,?,?,?,?,?,?,?,?)"), c.ID, c.KnowledgeID, c.ChunkIndex, c.Content, c.ContentHash, encodeEmbedding(c.Embedding), c.ACLPolicyID, c.PageNo, c.SourceDocID)
		if err != nil {
			return fmt.Errorf("insert knowledge chunk: %w", err)
		}
		// Snapshot the initial chunks with the first knowledge_version row so a
		// later rollback to this version can restore every chunk exactly (R-04).
		if err := s.insertKnowledgeVersionChunkTx(ctx, tx, k.ID, k.Version, c); err != nil {
			return fmt.Errorf("snapshot knowledge chunk: %w", err)
		}
	}
	for _, e := range evidence {
		_, err = tx.ExecContext(ctx, q("INSERT INTO evidence("+evidenceCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?)"), e.ID, e.KnowledgeID, e.ChunkID, e.EvidenceType, e.RefPath, e.PageNo, e.Quote, e.SourceDocumentID, e.ContentHash, e.Verification, e.VerifiedAt)
		if err != nil {
			return fmt.Errorf("insert evidence: %w", err)
		}
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, k.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	commit = true
	return nil
}

// UpdateKnowledge applies a correction to one knowledge item: it bumps the
// version, writes the editable metadata (title, summary, project/domain,
// validity, confidence, status) and appends a knowledge_version row so the
// LLM-Wiki chain keeps the full edit history.
func (s *Store) UpdateKnowledge(ctx context.Context, k domain.Knowledge, createdBy string) error {
	return s.UpdateKnowledgeWithChunk(ctx, k, nil, createdBy)
}

// UpdateKnowledgeWithChunk applies a manual edit atomically: it updates the
// knowledge row, appends the next knowledge_version row and, when chunk is
// non-nil, rewrites the edited first chunk (content, hash, embedding, ACL,
// page and source document) in one DB transaction. Any failure (including a
// chunk update that matches no row) rolls the whole edit back, so callers never
// observe a metadata-only or chunk-only edit. Pass a nil chunk for the
// metadata-only edit allowed when the knowledge item has no chunks.
func (s *Store) UpdateKnowledgeWithChunk(ctx context.Context, k domain.Knowledge, chunk *domain.KnowledgeChunk, createdBy string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	commit := false
	defer func() {
		if !commit {
			_ = tx.Rollback()
		}
	}()
	if k.ConflictState == "" {
		k.ConflictState = "none"
	}
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET title=?, summary=?, project_id=?, knowledge_domain=?, valid_to=?, confidence=?, status=?, version=?, updated_at=?, authority_level=?, authority_reason=?, claim_key=?, claim_value=?, conflict_state=?, superseded_by=? WHERE id=?"),
		k.Title, k.Summary, k.ProjectID, k.KnowledgeDomain, k.ValidTo, k.Confidence, k.Status, k.Version, k.UpdatedAt, k.AuthorityLevel, k.AuthorityReason, k.ClaimKey, k.ClaimValue, k.ConflictState, k.SupersededBy, k.ID)
	if err != nil {
		return fmt.Errorf("update knowledge: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	h := sha256.Sum256([]byte(k.Title + "\n" + k.Summary))
	if _, err := tx.ExecContext(ctx, s.q("INSERT INTO knowledge_version(id,knowledge_id,version,title,summary,content_hash,status,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?)"),
		domain.NewID("kv"), k.ID, k.Version, k.Title, k.Summary, hex.EncodeToString(h[:]), k.Status, createdBy, k.UpdatedAt); err != nil {
		return fmt.Errorf("append knowledge version: %w", err)
	}
	if chunk != nil {
		// Never let a chunk from another knowledge item be rewritten through this
		// knowledge item's edit transaction.
		if chunk.KnowledgeID != k.ID {
			return ErrNotFound
		}
		chunkRes, err := tx.ExecContext(ctx, s.q("UPDATE knowledge_chunk SET content=?, content_hash=?, embedding=?, acl_policy_id=?, page_no=?, source_doc_id=? WHERE id=? AND knowledge_id=?"),
			chunk.Content, chunk.ContentHash, encodeEmbedding(chunk.Embedding), chunk.ACLPolicyID, chunk.PageNo, chunk.SourceDocID, chunk.ID, k.ID)
		if err != nil {
			return fmt.Errorf("update knowledge chunk: %w", err)
		}
		n, err := chunkRes.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
	}
	// Snapshot all chunks as they stand after this edit, in the same
	// transaction as the version row. The snapshot belongs to the version just
	// written, so rolling back to it restores the full multi-chunk state.
	if err := s.snapshotKnowledgeChunksTx(ctx, tx, k.ID, k.Version); err != nil {
		return fmt.Errorf("snapshot knowledge chunks: %w", err)
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, k.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	commit = true
	return nil
}

// UpdateKnowledgeChunk persists the derived fields of one knowledge chunk by
// chunk id and owning knowledge id. It returns ErrNotFound when no matching row
// exists so callers never assume an edit reached the authoritative SQL store.
func (s *Store) UpdateKnowledgeChunk(ctx context.Context, c domain.KnowledgeChunk) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge_chunk SET content=?, content_hash=?, embedding=?, acl_policy_id=?, page_no=?, source_doc_id=? WHERE id=? AND knowledge_id=?"),
		c.Content, c.ContentHash, encodeEmbedding(c.Embedding), c.ACLPolicyID, c.PageNo, c.SourceDocID, c.ID, c.KnowledgeID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, c.KnowledgeID); err != nil {
		return err
	}
	return tx.Commit()
}

// InsertKnowledgeChunk appends one knowledge chunk. It is used when a merge
// rebuilds the first chunk of a knowledge item that previously had no chunk row.
func (s *Store) InsertKnowledgeChunk(ctx context.Context, c domain.KnowledgeChunk) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, s.q("INSERT INTO knowledge_chunk("+chunkCols+") VALUES(?,?,?,?,?,?,?,?,?)"),
		c.ID, c.KnowledgeID, c.ChunkIndex, c.Content, c.ContentHash, encodeEmbedding(c.Embedding), c.ACLPolicyID, c.PageNo, c.SourceDocID)
	if err != nil {
		return err
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, c.KnowledgeID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateKnowledgeAuthority persists the evaluated authority level/reason for
// one knowledge item without touching its content or lifecycle status.
func (s *Store) UpdateKnowledgeAuthority(ctx context.Context, id string, level int, reason string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET authority_level=?, authority_reason=?, updated_at=? WHERE id=?"), level, reason, domain.Now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SetKnowledgeConflictState updates only the R-03 conflict state
// (none/open/resolved) of one knowledge item.
func (s *Store) SetKnowledgeConflictState(ctx context.Context, id, state string) error {
	if state == "" {
		state = "none"
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET conflict_state=?, updated_at=? WHERE id=?"), state, domain.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SupersedeKnowledge marks other as superseded by the surviving knowledge item,
// records the conflict state as resolved and preserves the row for history.
func (s *Store) SupersedeKnowledge(ctx context.Context, id, supersededBy string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET status='superseded', superseded_by=?, conflict_state='resolved', updated_at=? WHERE id=?"), supersededBy, domain.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if err := s.InvalidateKnowledgeIndexTx(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetEvidenceForKnowledge(ctx context.Context, knowledgeID string) ([]domain.Evidence, error) {
	rows, err := s.query(ctx, "SELECT "+evidenceCols+" FROM evidence WHERE knowledge_id = ? ORDER BY id", knowledgeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Evidence{}
	for rows.Next() {
		var e domain.Evidence
		if err := rows.Scan(&e.ID, &e.KnowledgeID, &e.ChunkID, &e.EvidenceType, &e.RefPath, &e.PageNo, &e.Quote, &e.SourceDocumentID, &e.ContentHash, &e.Verification, &e.VerifiedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
