package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Jarcem/SEAN/internal/domain"
)

const conflictCols = "id,knowledge_id,other_knowledge_id,project_id,knowledge_domain,conflict_type,detected_by,status,resolution,decision_ticket_id,reason,resolved_by,resolved_at,created_at"

func scanConflict(sc rowScanner) (domain.KnowledgeConflict, error) {
	var c domain.KnowledgeConflict
	err := sc.Scan(&c.ID, &c.KnowledgeID, &c.OtherKnowledgeID, &c.ProjectID, &c.KnowledgeDomain, &c.ConflictType, &c.DetectedBy, &c.Status, &c.Resolution, &c.DecisionTicketID, &c.Reason, &c.ResolvedBy, &c.ResolvedAt, &c.CreatedAt)
	return c, err
}

func (s *Store) InsertKnowledgeConflict(ctx context.Context, c domain.KnowledgeConflict) error {
	_, err := s.exec(ctx, "INSERT INTO knowledge_conflict("+conflictCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)", c.ID, c.KnowledgeID, c.OtherKnowledgeID, c.ProjectID, c.KnowledgeDomain, c.ConflictType, c.DetectedBy, c.Status, c.Resolution, c.DecisionTicketID, c.Reason, c.ResolvedBy, c.ResolvedAt, c.CreatedAt)
	return err
}

func (s *Store) GetKnowledgeConflict(ctx context.Context, id string) (domain.KnowledgeConflict, error) {
	c, err := scanConflict(s.queryRow(ctx, "SELECT "+conflictCols+" FROM knowledge_conflict WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func (s *Store) ListKnowledgeConflicts(ctx context.Context, statuses []string, limit int) ([]domain.KnowledgeConflict, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{}
	q := "SELECT " + conflictCols + " FROM knowledge_conflict"
	if len(statuses) > 0 {
		q += " WHERE status IN (" + placeholders(len(statuses)) + ")"
		for _, v := range statuses {
			args = append(args, v)
		}
	}
	q += " ORDER BY created_at, id LIMIT ?"
	args = append(args, limit)
	rows, err := s.query(ctx, q, args...)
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

func (s *Store) UpdateKnowledgeConflict(ctx context.Context, c domain.KnowledgeConflict) error {
	_, err := s.exec(ctx, "UPDATE knowledge_conflict SET status=?, resolution=?, resolved_by=?, resolved_at=?, reason=? WHERE id=?", c.Status, c.Resolution, c.ResolvedBy, c.ResolvedAt, c.Reason, c.ID)
	return err
}

// ListOpenConflictsForKnowledge returns the open conflicts involving one
// knowledge item on either side. Soft-deleted/unknown ids simply return none.
func (s *Store) ListOpenConflictsForKnowledge(ctx context.Context, knowledgeID string) ([]domain.KnowledgeConflict, error) {
	rows, err := s.query(ctx, "SELECT "+conflictCols+" FROM knowledge_conflict WHERE status = ? AND (knowledge_id = ? OR other_knowledge_id = ?) ORDER BY created_at, id", "open", knowledgeID, knowledgeID)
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

// ListOpenConflictKnowledgeIDs returns distinct candidate knowledge ids that
// currently have at least one open conflict (used to flag search results).
func (s *Store) ListOpenConflictKnowledgeIDs(ctx context.Context) ([]string, error) {
	rows, err := s.query(ctx, "SELECT DISTINCT knowledge_id FROM knowledge_conflict WHERE status = ?", "open")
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

// ListOpenConflictKnowledgeIDsBothSides returns distinct knowledge ids that
// currently have an open conflict on either side of the pair. Search uses this
// so both the new candidate and the existing item are flagged conflict_open
// and conflicting facts are never silently hidden.
func (s *Store) ListOpenConflictKnowledgeIDsBothSides(ctx context.Context) ([]string, error) {
	rows, err := s.query(ctx, "SELECT DISTINCT id FROM (SELECT knowledge_id AS id FROM knowledge_conflict WHERE status = ? UNION SELECT other_knowledge_id AS id FROM knowledge_conflict WHERE status = ?)", "open", "open")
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
