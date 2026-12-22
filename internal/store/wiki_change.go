package store

import (
	"context"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

type WikiChangeEvent struct {
	ID              string `json:"id"`
	KnowledgeID     string `json:"knowledge_id"`
	Kind            string `json:"kind"`
	ProjectID       string `json:"project_id"`
	KnowledgeDomain string `json:"knowledge_domain"`
	CreatedAt       string `json:"created_at"`
	ConsumedAt      string `json:"consumed_at"`
	RunID           string `json:"run_id"`
}

func (s *Store) InsertWikiChangeEvent(ctx context.Context, e WikiChangeEvent) error {
	_, err := s.exec(ctx, "INSERT INTO wiki_change_event(id,knowledge_id,kind,project_id,knowledge_domain,created_at,consumed_at,run_id) VALUES(?,?,?,?,?,?,?,?)", e.ID, e.KnowledgeID, e.Kind, e.ProjectID, e.KnowledgeDomain, e.CreatedAt, e.ConsumedAt, e.RunID)
	return err
}

func (s *Store) ListPendingWikiChangeEvents(ctx context.Context, limit int) ([]WikiChangeEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.query(ctx, "SELECT id,knowledge_id,kind,project_id,knowledge_domain,created_at,consumed_at,run_id FROM wiki_change_event WHERE consumed_at = '' ORDER BY created_at, id LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WikiChangeEvent
	for rows.Next() {
		var e WikiChangeEvent
		if err := rows.Scan(&e.ID, &e.KnowledgeID, &e.Kind, &e.ProjectID, &e.KnowledgeDomain, &e.CreatedAt, &e.ConsumedAt, &e.RunID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) MarkWikiChangeConsumed(ctx context.Context, id, runID string) error {
	_, err := s.exec(ctx, "UPDATE wiki_change_event SET consumed_at=?, run_id=? WHERE id=? AND consumed_at = ''", domain.Now(), runID, id)
	return err
}
