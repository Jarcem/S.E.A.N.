package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Jarcem/SEAN/internal/domain"
)

const classificationCols = "id,knowledge_id,project_id,knowledge_domain,source,confidence,reason,changed_by,created_at"

func scanClassification(sc rowScanner) (domain.KnowledgeClassification, error) {
	var c domain.KnowledgeClassification
	err := sc.Scan(&c.ID, &c.KnowledgeID, &c.ProjectID, &c.KnowledgeDomain, &c.Source, &c.Confidence, &c.Reason, &c.ChangedBy, &c.CreatedAt)
	return c, err
}

func (s *Store) InsertKnowledgeClassification(ctx context.Context, c domain.KnowledgeClassification) error {
	_, err := s.exec(ctx, "INSERT INTO knowledge_classification("+classificationCols+") VALUES(?,?,?,?,?,?,?,?,?)", c.ID, c.KnowledgeID, c.ProjectID, c.KnowledgeDomain, c.Source, c.Confidence, c.Reason, c.ChangedBy, c.CreatedAt)
	return err
}

func (s *Store) LatestKnowledgeClassification(ctx context.Context, knowledgeID string) (domain.KnowledgeClassification, error) {
	c, err := scanClassification(s.queryRow(ctx, "SELECT "+classificationCols+" FROM knowledge_classification WHERE knowledge_id = ? ORDER BY created_at DESC, id DESC LIMIT 1", knowledgeID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// UpdateKnowledgeClassification updates the project/domain on the knowledge row.
func (s *Store) UpdateKnowledgeClassification(ctx context.Context, id, projectID, knowledgeDomain string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET project_id=?, knowledge_domain=?, updated_at=? WHERE id=?"), projectID, knowledgeDomain, domain.Now(), id)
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

// ListDistinctProjectDomains returns the existing project ids and knowledge domains.
func (s *Store) ListDistinctProjectDomains(ctx context.Context) (projects, domains []string, err error) {
	projects = []string{}
	domains = []string{}
	rows, err := s.query(ctx, "SELECT DISTINCT project_id FROM knowledge WHERE project_id != '' ORDER BY project_id")
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return nil, nil, err
		}
		projects = append(projects, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = s.query(ctx, "SELECT DISTINCT knowledge_domain FROM knowledge WHERE knowledge_domain != '' ORDER BY knowledge_domain")
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return nil, nil, err
		}
		domains = append(domains, v)
	}
	rows.Close()
	return projects, domains, rows.Err()
}
