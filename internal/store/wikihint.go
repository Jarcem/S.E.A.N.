package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// UpsertWikiSummaryCard maintains the wiki_summary_card read model. Cards whose
// status is not searchable are marked inactive so the hint index never exposes
// them. The card is refreshed whenever knowledge is published or corrected.
func (s *Store) UpsertWikiSummaryCard(ctx context.Context, k domain.Knowledge) error {
	active := boolInt(k.Status == "active" || k.Status == "provisional")
	_, err := s.exec(ctx, "INSERT INTO wiki_summary_card(knowledge_id,title,summary,project_id,knowledge_domain,confidence,status,updated_at,active) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(knowledge_id) DO UPDATE SET title=excluded.title,summary=excluded.summary,project_id=excluded.project_id,knowledge_domain=excluded.knowledge_domain,confidence=excluded.confidence,status=excluded.status,updated_at=excluded.updated_at,active=excluded.active",
		k.ID, k.Title, k.Summary, k.ProjectID, k.KnowledgeDomain, k.Confidence, k.Status, k.UpdatedAt, active)
	if err != nil {
		return err
	}
	return nil
}

// InsertWikiHintEvent records one wiki-hint exposure.
func (s *Store) InsertWikiHintEvent(ctx context.Context, ev domain.WikiHintEvent) error {
	if ev.ID == "" {
		ev.ID = domain.NewID("hint")
	}
	if ev.Hints == "" {
		ev.Hints = "[]"
	}
	_, err := s.exec(ctx, "INSERT INTO wiki_hint_event(id,session_id,turn_id,platform,query,hints,hint_count,created_at) VALUES(?,?,?,?,?,?,?,?)",
		ev.ID, ev.SessionID, ev.TurnID, ev.Platform, ev.Query, ev.Hints, ev.HintCount, ev.CreatedAt)
	return err
}

// GetWikiHintEvent loads one hint event by id. It is used to validate an
// optional search hint_id before a search is served.
func (s *Store) GetWikiHintEvent(ctx context.Context, id string) (domain.WikiHintEvent, error) {
	var ev domain.WikiHintEvent
	err := s.queryRow(ctx, "SELECT id,session_id,turn_id,platform,query,hints,hint_count,created_at FROM wiki_hint_event WHERE id = ?", id).
		Scan(&ev.ID, &ev.SessionID, &ev.TurnID, &ev.Platform, &ev.Query, &ev.Hints, &ev.HintCount, &ev.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ev, ErrNotFound
	}
	if err != nil {
		return ev, err
	}
	return ev, nil
}

// GetWikiHintEventBySessionTurn returns an existing hint event for idempotent
// replay of the same (session_id, turn_id) request.
func (s *Store) GetWikiHintEventBySessionTurn(ctx context.Context, sessionID, turnID string) (domain.WikiHintEvent, error) {
	var ev domain.WikiHintEvent
	err := s.queryRow(ctx, "SELECT id,session_id,turn_id,platform,query,hints,hint_count,created_at FROM wiki_hint_event WHERE session_id = ? AND turn_id = ? ORDER BY created_at DESC LIMIT 1", sessionID, turnID).
		Scan(&ev.ID, &ev.SessionID, &ev.TurnID, &ev.Platform, &ev.Query, &ev.Hints, &ev.HintCount, &ev.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ev, ErrNotFound
	}
	if err != nil {
		return ev, err
	}
	return ev, nil
}

// HintsDecode decodes a stored hints JSON payload.
func HintsDecode(raw string) ([]domain.WikiHintItem, error) {
	var out []domain.WikiHintItem
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}
