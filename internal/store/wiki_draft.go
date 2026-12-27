package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

const wikiDraftCols = "id,knowledge_id,node_id,content,base_commit,status,run_id,reason,created_at,updated_at,patch_type,evidence_ids,confidence,target,merge_targets,decision_ticket_id,before_knowledge_version,before_knowledge_status,published_commit,published_version,created_by"

func scanWikiDraft(sc rowScanner) (domain.WikiDraft, error) {
	var d domain.WikiDraft
	err := sc.Scan(&d.ID, &d.KnowledgeID, &d.NodeID, &d.Content, &d.BaseCommit, &d.Status, &d.RunID, &d.Reason, &d.CreatedAt, &d.UpdatedAt,
		&d.PatchType, &d.EvidenceIDs, &d.Confidence, &d.Target, &d.MergeTargets, &d.DecisionTicketID, &d.BeforeKnowledgeVersion, &d.BeforeKnowledgeStatus, &d.PublishedCommit, &d.PublishedVersion, &d.CreatedBy)
	return d, err
}

func (s *Store) InsertWikiDraft(ctx context.Context, d domain.WikiDraft) error {
	if d.EvidenceIDs == "" {
		d.EvidenceIDs = "[]"
	}
	if d.MergeTargets == "" {
		d.MergeTargets = "[]"
	}
	_, err := s.exec(ctx, "INSERT INTO wiki_draft("+wikiDraftCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		d.ID, d.KnowledgeID, d.NodeID, d.Content, d.BaseCommit, d.Status, d.RunID, d.Reason, d.CreatedAt, d.UpdatedAt,
		d.PatchType, d.EvidenceIDs, d.Confidence, d.Target, d.MergeTargets, d.DecisionTicketID, d.BeforeKnowledgeVersion, d.BeforeKnowledgeStatus, d.PublishedCommit, d.PublishedVersion, d.CreatedBy)
	return err
}

func (s *Store) GetWikiDraft(ctx context.Context, id string) (domain.WikiDraft, error) {
	d, err := scanWikiDraft(s.queryRow(ctx, "SELECT "+wikiDraftCols+" FROM wiki_draft WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (s *Store) ListWikiDrafts(ctx context.Context, status string, limit int) ([]domain.WikiDraft, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{}
	q := "SELECT " + wikiDraftCols + " FROM wiki_draft"
	if status != "" {
		q += " WHERE status = ?"
		args = append(args, status)
	}
	q += " ORDER BY created_at, id LIMIT ?"
	args = append(args, limit)
	rows, err := s.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.WikiDraft
	for rows.Next() {
		d, err := scanWikiDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateWikiDraftStatus(ctx context.Context, id, status string) error {
	_, err := s.exec(ctx, "UPDATE wiki_draft SET status=?, updated_at=? WHERE id=?", status, domain.Now(), id)
	return err
}

// UpdateWikiDraft persists the mutable patch fields of an existing draft. It is
// used for hold/approve/reject/stale transitions and for recording the published
// commit/version after a patch is applied.
func (s *Store) UpdateWikiDraft(ctx context.Context, d domain.WikiDraft) error {
	if d.EvidenceIDs == "" {
		d.EvidenceIDs = "[]"
	}
	if d.MergeTargets == "" {
		d.MergeTargets = "[]"
	}
	res, err := s.exec(ctx, `UPDATE wiki_draft SET content=?, base_commit=?, status=?, run_id=?, reason=?, updated_at=?,
patch_type=?, evidence_ids=?, confidence=?, target=?, merge_targets=?, decision_ticket_id=?, before_knowledge_version=?, before_knowledge_status=?, published_commit=?, published_version=?, created_by=? WHERE id=?`,
		d.Content, d.BaseCommit, d.Status, d.RunID, d.Reason, d.UpdatedAt,
		d.PatchType, d.EvidenceIDs, d.Confidence, d.Target, d.MergeTargets, d.DecisionTicketID, d.BeforeKnowledgeVersion, d.BeforeKnowledgeStatus, d.PublishedCommit, d.PublishedVersion, d.CreatedBy, d.ID)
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
	return nil
}
