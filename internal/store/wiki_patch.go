package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

// This file holds the read/restore helpers used by the Wiki-M impact analysis
// and complete patch pipeline. They are additive and do not change the schema.

// ListKnowledgeConflictsForKnowledge returns every conflict row that references
// knowledgeID as either side, ordered deterministically.
func (s *Store) ListKnowledgeConflictsForKnowledge(ctx context.Context, knowledgeID string) ([]domain.KnowledgeConflict, error) {
	rows, err := s.query(ctx, "SELECT "+conflictCols+" FROM knowledge_conflict WHERE knowledge_id = ? OR other_knowledge_id = ? ORDER BY created_at, id", knowledgeID, knowledgeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeConflict{}
	for rows.Next() {
		c, err := scanConflict(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListDecisionTicketsForKnowledge returns decision tickets registered for one
// knowledge item, newest first.
func (s *Store) ListDecisionTicketsForKnowledge(ctx context.Context, knowledgeID string, limit int) ([]domain.DecisionTicket, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx, "SELECT "+decisionTicketCols+" FROM decision_ticket WHERE knowledge_id = ? ORDER BY created_at DESC, id DESC LIMIT ?", knowledgeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DecisionTicket{}
	for rows.Next() {
		t, err := scanDecisionTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetEvidenceWithACL loads one evidence row and the ACL policy of the knowledge
// item it belongs to. Callers use this to decide whether an evidence reference
// is real and readable inside a patch's ACL.
func (s *Store) GetEvidenceWithACL(ctx context.Context, evidenceID string) (domain.Evidence, string, error) {
	var e domain.Evidence
	var aclID string
	err := s.queryRow(ctx, "SELECT e.id,e.knowledge_id,e.chunk_id,e.evidence_type,e.ref_path,e.page_no,e.quote,k.acl_policy_id FROM evidence e JOIN knowledge k ON k.id = e.knowledge_id WHERE e.id = ?", evidenceID).
		Scan(&e.ID, &e.KnowledgeID, &e.ChunkID, &e.EvidenceType, &e.RefPath, &e.PageNo, &e.Quote, &aclID)
	if errors.Is(err, sql.ErrNoRows) {
		return e, "", ErrNotFound
	}
	return e, aclID, err
}

// HasRejectedFeedbackForKnowledge reports whether a search feedback rejected
// this knowledge item at least once.
func (s *Store) HasRejectedFeedbackForKnowledge(ctx context.Context, knowledgeID string) (bool, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM search_feedback WHERE knowledge_id = ? AND verdict = 'rejected'", knowledgeID).Scan(&n)
	return n > 0, err
}

// ListRejectedFeedbackForKnowledge returns rejected feedback notes for a
// knowledge item so patch generation can use them as correction hints.
func (s *Store) ListRejectedFeedbackForKnowledge(ctx context.Context, knowledgeID string, limit int) ([]domain.SearchFeedback, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.query(ctx, "SELECT id,search_id,knowledge_id,verdict,task_outcome,activation_only,note,actor,created_at,updated_at FROM search_feedback WHERE knowledge_id = ? AND verdict = 'rejected' ORDER BY created_at DESC, id DESC LIMIT ?", knowledgeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SearchFeedback{}
	for rows.Next() {
		var f domain.SearchFeedback
		var activationOnly int
		if err := rows.Scan(&f.ID, &f.SearchID, &f.KnowledgeID, &f.Verdict, &f.TaskOutcome, &activationOnly, &f.Note, &f.Actor, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.ActivationOnly = activationOnly == 1
		out = append(out, f)
	}
	return out, rows.Err()
}

const knowledgeVersionCols = "id,knowledge_id,version,title,summary,content_hash,status,created_by,created_at"

func scanKnowledgeVersion(sc rowScanner) (domain.KnowledgeVersion, error) {
	var v domain.KnowledgeVersion
	err := sc.Scan(&v.ID, &v.KnowledgeID, &v.Version, &v.Title, &v.Summary, &v.ContentHash, &v.Status, &v.CreatedBy, &v.CreatedAt)
	return v, err
}

// GetKnowledgeVersion loads one immutable knowledge_version row.
func (s *Store) GetKnowledgeVersion(ctx context.Context, knowledgeID string, version int) (domain.KnowledgeVersion, error) {
	v, err := scanKnowledgeVersion(s.queryRow(ctx, "SELECT "+knowledgeVersionCols+" FROM knowledge_version WHERE knowledge_id = ? AND version = ?", knowledgeID, version))
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// ListKnowledgeVersions returns the version chain of one knowledge item,
// oldest first.
func (s *Store) ListKnowledgeVersions(ctx context.Context, knowledgeID string) ([]domain.KnowledgeVersion, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeVersionCols+" FROM knowledge_version WHERE knowledge_id = ? ORDER BY version, id", knowledgeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.KnowledgeVersion{}
	for rows.Next() {
		v, err := scanKnowledgeVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RestoreKnowledgeVersion puts a knowledge item, its chunks and its version
// chain back to an earlier snapshot. It is used for publish compensation
// (restore the pre-edit state), patch rollback (restore the recorded
// before_knowledge_version), merge rollback and explicit version rollback.
// Versions newer than the restored version are removed together with their
// chunk snapshots so the chain stays contiguous and a later edit cannot
// collide on UNIQUE(knowledge_id, version).
//
// title/summary/project/domain/valid_to/confidence/status/version/updated_at
// are restored. Chunk restoration is snapshot-aware:
//   - When knowledge_version_chunk rows exist for (k.ID, k.Version), every
//     current chunk is replaced with the snapshot rows. Original chunk ids are
//     reused so evidence links stay valid, and page/source/hash/embedding are
//     restored from the snapshot. Restored chunks take the knowledge item's
//     current ACL (ACL ownership is not versioned; the snapshot keeps the
//     historical ACL for audit only).
//   - Legacy versions without snapshot rows keep the old behavior: the single
//     chunk argument, when non-nil, is updated in place (chunk 0 rebuilt by the
//     caller from the restored summary). When the knowledge has no chunk rows
//     at all, the supplied chunk is inserted as the new chunk 0. A nil chunk
//     leaves chunks untouched (chunkless knowledge).
func (s *Store) RestoreKnowledgeVersion(ctx context.Context, k domain.Knowledge, chunk *domain.KnowledgeChunk) error {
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
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET title=?, summary=?, project_id=?, knowledge_domain=?, valid_to=?, confidence=?, status=?, version=?, updated_at=? WHERE id=?"),
		k.Title, k.Summary, k.ProjectID, k.KnowledgeDomain, k.ValidTo, k.Confidence, k.Status, k.Version, k.UpdatedAt, k.ID)
	if err != nil {
		return fmt.Errorf("restore knowledge: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, s.q("DELETE FROM knowledge_version WHERE knowledge_id = ? AND version > ?"), k.ID, k.Version); err != nil {
		return fmt.Errorf("trim knowledge versions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, s.q("DELETE FROM knowledge_version_chunk WHERE knowledge_id = ? AND version > ?"), k.ID, k.Version); err != nil {
		return fmt.Errorf("trim knowledge version chunk snapshots: %w", err)
	}
	snapChunks, err := s.knowledgeVersionChunksTx(ctx, tx, k.ID, k.Version)
	if err != nil {
		return fmt.Errorf("load knowledge version chunks: %w", err)
	}
	if len(snapChunks) > 0 {
		// Snapshot exists: replace the live chunk set with it. Deleting first
		// avoids primary-key collisions on reused chunk ids and drops chunks
		// that did not exist at the target version.
		if _, err := tx.ExecContext(ctx, s.q("DELETE FROM knowledge_chunk WHERE knowledge_id = ?"), k.ID); err != nil {
			return fmt.Errorf("clear knowledge chunks: %w", err)
		}
		for _, c := range snapChunks {
			aclID := k.ACLPolicyID
			if aclID == "" {
				aclID = c.ACLPolicyID
			}
			if _, err := tx.ExecContext(ctx, s.q("INSERT INTO knowledge_chunk("+chunkCols+") VALUES(?,?,?,?,?,?,?,?,?)"),
				c.ID, k.ID, c.ChunkIndex, c.Content, c.ContentHash, encodeEmbedding(c.Embedding), aclID, c.PageNo, c.SourceDocID); err != nil {
				return fmt.Errorf("restore knowledge chunk snapshot: %w", err)
			}
		}
	} else if chunk != nil {
		if chunk.KnowledgeID != k.ID {
			return ErrNotFound
		}
		chunkRes, err := tx.ExecContext(ctx, s.q("UPDATE knowledge_chunk SET content=?, content_hash=?, embedding=?, acl_policy_id=?, page_no=?, source_doc_id=? WHERE id=? AND knowledge_id=?"),
			chunk.Content, chunk.ContentHash, encodeEmbedding(chunk.Embedding), chunk.ACLPolicyID, chunk.PageNo, chunk.SourceDocID, chunk.ID, k.ID)
		if err != nil {
			return fmt.Errorf("restore knowledge chunk: %w", err)
		}
		n, err := chunkRes.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// Legacy fallback for a knowledge item that had no chunks when the
			// target version was recorded: create chunk 0 from the rebuilt chunk
			// only when no current chunk row exists, otherwise the chunk id is
			// stale and the restore must fail.
			if chunk.ID == "" {
				return ErrNotFound
			}
			var existing int
			if err := tx.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM knowledge_chunk WHERE knowledge_id = ?"), k.ID).Scan(&existing); err != nil {
				return err
			}
			if existing > 0 {
				return ErrNotFound
			}
			if _, err := tx.ExecContext(ctx, s.q("INSERT INTO knowledge_chunk("+chunkCols+") VALUES(?,?,?,?,?,?,?,?,?)"),
				chunk.ID, k.ID, chunk.ChunkIndex, chunk.Content, chunk.ContentHash, encodeEmbedding(chunk.Embedding), chunk.ACLPolicyID, chunk.PageNo, chunk.SourceDocID); err != nil {
				return fmt.Errorf("insert restored knowledge chunk: %w", err)
			}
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
