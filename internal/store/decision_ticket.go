package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

const decisionTicketCols = "id,knowledge_id,kind,reason,status,created_by,created_at,decided_at,decided_by,note"

func scanDecisionTicket(sc interface{ Scan(dest ...any) error }) (domain.DecisionTicket, error) {
	var t domain.DecisionTicket
	var decidedAt sql.NullString
	if err := sc.Scan(&t.ID, &t.KnowledgeID, &t.Kind, &t.Reason, &t.Status, &t.CreatedBy, &t.CreatedAt, &decidedAt, &t.DecidedBy, &t.Note); err != nil {
		return t, err
	}
	if decidedAt.Valid {
		t.DecidedAt = decidedAt.String
	}
	return t, nil
}

func (s *Store) CreateDecisionTicket(ctx context.Context, t domain.DecisionTicket) error {
	if t.ID == "" {
		t.ID = domain.NewID("ticket")
	}
	if t.Status == "" {
		t.Status = "open"
	}
	_, err := s.exec(ctx, "INSERT INTO decision_ticket("+decisionTicketCols+") VALUES(?,?,?,?,?,?,?,?,?,?)",
		t.ID, t.KnowledgeID, t.Kind, t.Reason, t.Status, t.CreatedBy, t.CreatedAt, t.DecidedAt, t.DecidedBy, t.Note)
	if err != nil {
		return fmt.Errorf("create decision ticket: %w", err)
	}
	return nil
}

func (s *Store) GetDecisionTicket(ctx context.Context, id string) (domain.DecisionTicket, error) {
	t, err := scanDecisionTicket(s.queryRow(ctx, "SELECT "+decisionTicketCols+" FROM decision_ticket WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) ListDecisionTickets(ctx context.Context, status string, limit int) ([]domain.DecisionTicket, error) {
	q := "SELECT " + decisionTicketCols + " FROM decision_ticket"
	var args []any
	if status != "" {
		q += " WHERE status = ?"
		args = append(args, status)
	}
	q += " ORDER BY created_at DESC, id DESC"
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.query(ctx, q, args...)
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

func (s *Store) DecideDecisionTicket(ctx context.Context, id, status, decidedBy, note string) (domain.DecisionTicket, bool, error) {
	res, err := s.exec(ctx, "UPDATE decision_ticket SET status=?, decided_by=?, note=?, decided_at=? WHERE id=?",
		status, decidedBy, note, domain.Now(), id)
	if err != nil {
		return domain.DecisionTicket{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return domain.DecisionTicket{}, false, err
	}
	t, err := s.GetDecisionTicket(ctx, id)
	return t, true, err
}

// UpdateKnowledgeStatus changes one knowledge item's lifecycle status.
func (s *Store) UpdateKnowledgeStatus(ctx context.Context, id, status string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q("UPDATE knowledge SET status=?, updated_at=? WHERE id=?"), status, domain.Now(), id)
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
