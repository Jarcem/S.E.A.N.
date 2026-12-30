package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

const errorCitationReviewCols = "id,search_id,knowledge_id,activation_only,arm,reviewer,verdict,note,reviewed_at,created_at,updated_at"

func scanErrorCitationReview(sc rowScanner) (domain.ErrorCitationReview, error) {
	var r domain.ErrorCitationReview
	var activationOnly int
	if err := sc.Scan(&r.ID, &r.SearchID, &r.KnowledgeID, &activationOnly, &r.Arm, &r.Reviewer, &r.Verdict, &r.Note, &r.ReviewedAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return r, err
	}
	r.ActivationOnly = activationOnly == 1
	return r, nil
}

// UpsertErrorCitationReview inserts a review or updates the existing review for
// the same (search_id, knowledge_id, reviewer) key. On update the original id
// and created_at are preserved and updated_at is taken from r. The bool result
// reports whether a new row was created.
func (s *Store) UpsertErrorCitationReview(ctx context.Context, r domain.ErrorCitationReview) (domain.ErrorCitationReview, bool, error) {
	if r.ID == "" {
		r.ID = domain.NewID("ecr")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return r, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID, createdAt string
	err = tx.QueryRowContext(ctx, s.q("SELECT id, created_at FROM error_citation_review WHERE search_id = ? AND knowledge_id = ? AND reviewer = ?"),
		r.SearchID, r.KnowledgeID, r.Reviewer).Scan(&existingID, &createdAt)
	created := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		created = true
		if _, err := tx.ExecContext(ctx, s.q("INSERT INTO error_citation_review(id,search_id,knowledge_id,activation_only,arm,reviewer,verdict,note,reviewed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)"),
			r.ID, r.SearchID, r.KnowledgeID, boolInt(r.ActivationOnly), r.Arm, r.Reviewer, r.Verdict, r.Note, r.ReviewedAt, r.CreatedAt, r.UpdatedAt); err != nil {
			return r, false, fmt.Errorf("insert error citation review: %w", err)
		}
	case err != nil:
		return r, false, fmt.Errorf("look up error citation review: %w", err)
	default:
		r.ID = existingID
		r.CreatedAt = createdAt
		if _, err := tx.ExecContext(ctx, s.q("UPDATE error_citation_review SET activation_only = ?, arm = ?, verdict = ?, note = ?, reviewed_at = ?, updated_at = ? WHERE id = ?"),
			boolInt(r.ActivationOnly), r.Arm, r.Verdict, r.Note, r.ReviewedAt, r.UpdatedAt, r.ID); err != nil {
			return r, false, fmt.Errorf("update error citation review: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return r, false, fmt.Errorf("commit error citation review: %w", err)
	}
	return r, created, nil
}

// GetErrorCitationReview loads one review by its natural key.
func (s *Store) GetErrorCitationReview(ctx context.Context, searchID, knowledgeID, reviewer string) (domain.ErrorCitationReview, error) {
	r, err := scanErrorCitationReview(s.queryRow(ctx, "SELECT "+errorCitationReviewCols+" FROM error_citation_review WHERE search_id = ? AND knowledge_id = ? AND reviewer = ?",
		searchID, knowledgeID, reviewer))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, fmt.Errorf("get error citation review: %w", err)
	}
	return r, nil
}

// ListErrorCitationReviews lists reviews newest first (reviewed_at DESC,
// created_at DESC, id DESC). searchID and since are optional filters; since is
// an inclusive lower bound on reviewed_at and is expected to be a normalized
// UTC RFC3339 timestamp. limit <= 0 means no limit; callers normally pass a
// bounded limit.
func (s *Store) ListErrorCitationReviews(ctx context.Context, searchID, since string, limit int) ([]domain.ErrorCitationReview, error) {
	query := "SELECT " + errorCitationReviewCols + " FROM error_citation_review WHERE 1 = 1"
	args := []any{}
	if searchID != "" {
		query += " AND search_id = ?"
		args = append(args, searchID)
	}
	if since != "" {
		query += " AND reviewed_at >= ?"
		args = append(args, since)
	}
	query += " ORDER BY reviewed_at DESC, created_at DESC, id DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list error citation reviews: %w", err)
	}
	defer rows.Close()
	out := []domain.ErrorCitationReview{}
	for rows.Next() {
		r, err := scanErrorCitationReview(rows)
		if err != nil {
			return nil, fmt.Errorf("scan error citation review: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ErrorCitationAggregate computes the reviewed-adopted-item error-citation
// aggregate for searches created at/after since (UTC RFC3339 text).
//
// Definitions (monitor feedback.error_citation):
//   - reviewed_adopted_items: distinct (search_id, knowledge_id) pairs whose
//     current search_feedback verdict is "adopted" and that have >=1 row in
//     error_citation_review.
//   - errors: those pairs where at least one review verdict is not "correct"
//     (wrong, outdated, conflict, irrelevant, or any other non-correct value).
//   - error_citation_rate: errors / reviewed_adopted_items, null when the
//     denominator is 0 (computed in the service layer).
//
// Reviews for non-adopted feedback, deleted feedback or missing searches do not
// contribute. Arm is derived by joining search_event on the review's search.
func (s *Store) ErrorCitationAggregate(ctx context.Context, since string) (domain.ErrorCitationAggregate, error) {
	return s.errorCitationAggregate(ctx, since, nil)
}

// ErrorCitationAggregateByActivation splits the same aggregate into the on/off
// activation arms (search_event.activation_enabled) for the monitor.
func (s *Store) ErrorCitationAggregateByActivation(ctx context.Context, since string) (map[string]domain.ErrorCitationAggregate, error) {
	on, err := s.errorCitationAggregate(ctx, since, ptrBool(true))
	if err != nil {
		return nil, err
	}
	off, err := s.errorCitationAggregate(ctx, since, ptrBool(false))
	if err != nil {
		return nil, err
	}
	return map[string]domain.ErrorCitationAggregate{"on": on, "off": off}, nil
}

func (s *Store) errorCitationAggregate(ctx context.Context, since string, arm *bool) (domain.ErrorCitationAggregate, error) {
	var agg domain.ErrorCitationAggregate
	args := []any{since}
	armFilter := ""
	if arm != nil {
		armFilter = " AND e.activation_enabled = ?"
		args = append(args, boolInt(*arm))
	}
	query := "SELECT COUNT(*), COALESCE(SUM(r.has_error), 0) FROM (" +
		" SELECT sf.search_id, sf.knowledge_id," +
		" MAX(CASE WHEN er.verdict <> 'correct' THEN 1 ELSE 0 END) AS has_error" +
		" FROM search_feedback sf" +
		" JOIN error_citation_review er ON er.search_id = sf.search_id AND er.knowledge_id = sf.knowledge_id" +
		" JOIN search_event e ON e.id = sf.search_id" +
		" WHERE sf.verdict = 'adopted' AND e.created_at >= ?" + armFilter +
		" GROUP BY sf.search_id, sf.knowledge_id" +
		") r"
	if err := s.queryRow(ctx, query, args...).Scan(&agg.ReviewedAdoptedItems, &agg.Errors); err != nil {
		return agg, fmt.Errorf("aggregate error citation reviews: %w", err)
	}
	return agg, nil
}
