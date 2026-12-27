package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

const turnCols = "id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at"

func scanTurn(sc rowScanner) (domain.TurnConclusion, error) {
	var t domain.TurnConclusion
	var refs string
	err := sc.Scan(&t.ID, &t.SessionID, &t.TurnSeq, &t.ConclusionDigest, &t.Content, &t.ContentRef, &t.ContentHash, &t.ProjectID, &t.KnowledgeDomain, &t.PostID, &t.ToolCallSummary, &refs, &t.Status, &t.CreatedAt)
	if err != nil {
		return t, err
	}
	_ = json.Unmarshal([]byte(refs), &t.ArtifactRefs)
	return t, nil
}

func (s *Store) GetTurnConclusionBySessionSeq(ctx context.Context, sessionID string, turnSeq int) (domain.TurnConclusion, error) {
	t, err := scanTurn(s.queryRow(ctx, "SELECT "+turnCols+" FROM turn_conclusion WHERE session_id = ? AND turn_seq = ?", sessionID, turnSeq))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// ListTurnConclusionsBySessionRange returns conclusions for one session with
// turn_seq in [fromSeq, toSeq], ordered by turn_seq.
func (s *Store) ListTurnConclusionsBySessionRange(ctx context.Context, sessionID string, fromSeq, toSeq int) ([]domain.TurnConclusion, error) {
	rows, err := s.query(ctx, "SELECT "+turnCols+" FROM turn_conclusion WHERE session_id = ? AND turn_seq >= ? AND turn_seq <= ? ORDER BY turn_seq", sessionID, fromSeq, toSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TurnConclusion{}
	for rows.Next() {
		t, err := scanTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MaxTurnConclusionSeq returns the highest turn_seq recorded for a session, or
// 0 when the session has no conclusions.
func (s *Store) MaxTurnConclusionSeq(ctx context.Context, sessionID string) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COALESCE(MAX(turn_seq), 0) FROM turn_conclusion WHERE session_id = ?", sessionID).Scan(&n)
	return n, err
}

// InsertTurnConclusionIfAbsent is idempotent for identical content and returns
// ErrConflict for the same (session_id, turn_seq) with different content.
func (s *Store) InsertTurnConclusionIfAbsent(ctx context.Context, t domain.TurnConclusion) (domain.TurnConclusion, bool, error) {
	existing, err := s.GetTurnConclusionBySessionSeq(ctx, t.SessionID, t.TurnSeq)
	if err == nil {
		if existing.ContentHash != t.ContentHash {
			return existing, false, ErrConflict
		}
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return t, false, err
	}
	refs, _ := json.Marshal(t.ArtifactRefs)
	if t.ArtifactRefs == nil {
		refs = []byte("[]")
	}
	_, err = s.exec(ctx, "INSERT INTO turn_conclusion("+turnCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)", t.ID, t.SessionID, t.TurnSeq, t.ConclusionDigest, t.Content, t.ContentRef, t.ContentHash, t.ProjectID, t.KnowledgeDomain, t.PostID, t.ToolCallSummary, string(refs), t.Status, t.CreatedAt)
	if err != nil {
		// Handle a racing duplicate insert.
		existing, gerr := s.GetTurnConclusionBySessionSeq(ctx, t.SessionID, t.TurnSeq)
		if gerr == nil {
			if existing.ContentHash != t.ContentHash {
				return existing, false, ErrConflict
			}
			return existing, false, nil
		}
		return t, false, fmt.Errorf("insert turn conclusion: %w", err)
	}
	return t, true, nil
}

func (s *Store) SetTurnConclusionStatus(ctx context.Context, id, status string) error {
	_, err := s.exec(ctx, "UPDATE turn_conclusion SET status = ? WHERE id = ?", status, id)
	return err
}

const taskCols = "id,session_id,turn_seq,api_key_id,status,attempt,error_message,created_at,updated_at"

func scanDistillTask(sc rowScanner) (domain.DistillationTask, error) {
	var t domain.DistillationTask
	err := sc.Scan(&t.ID, &t.SessionID, &t.TurnSeq, &t.APIKeyID, &t.Status, &t.Attempt, &t.ErrorMessage, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) InsertDistillationTask(ctx context.Context, t domain.DistillationTask) error {
	_, err := s.exec(ctx, "INSERT INTO distillation_task("+taskCols+") VALUES(?,?,?,?,?,?,?,?,?)", t.ID, t.SessionID, t.TurnSeq, t.APIKeyID, t.Status, t.Attempt, t.ErrorMessage, t.CreatedAt, t.UpdatedAt)
	return err
}

func (s *Store) GetDistillationTask(ctx context.Context, id string) (domain.DistillationTask, error) {
	t, err := scanDistillTask(s.queryRow(ctx, "SELECT "+taskCols+" FROM distillation_task WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) FindDistillationTask(ctx context.Context, sessionID string, turnSeq int) (domain.DistillationTask, error) {
	t, err := scanDistillTask(s.queryRow(ctx, "SELECT "+taskCols+" FROM distillation_task WHERE session_id = ? AND turn_seq = ? ORDER BY created_at DESC LIMIT 1", sessionID, turnSeq))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// ClaimDistillationTask atomically claims one attempt of a distillation task and
// increments its attempt counter. A task is claimable when it is pending or
// failed, or when it is running but its lease is stale (updated_at older than
// sessionLeaseMinutes). At most 1+maxRetries total attempts are allowed.
//
// Optional trailing arguments are (sessionLeaseMinutes, maxRetries). Omitted
// arguments use the shipped defaults (10 minutes, 3 retries).
func (s *Store) ClaimDistillationTask(ctx context.Context, id string, policy ...int) (bool, error) {
	leaseMinutes, maxRetries := 10, 3
	if len(policy) > 0 && policy[0] > 0 {
		leaseMinutes = policy[0]
	}
	if len(policy) > 1 && policy[1] >= 0 {
		maxRetries = policy[1]
	}
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339Nano)
	staleBefore := now.Add(-time.Duration(leaseMinutes) * time.Minute).Format(time.RFC3339Nano)
	maxAttempts := 1 + maxRetries
	res, err := s.exec(ctx,
		"UPDATE distillation_task SET status='running', attempt=attempt+1, error_message='', updated_at=? WHERE id=? AND attempt < ? AND (status IN ('pending','failed') OR (status='running' AND updated_at <= ?))",
		nowS, id, maxAttempts, staleBefore)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReleaseDistillationClaim rolls back a claim that has not started executing
// (for example because the per-session lease was busy). It returns the task to
// pending and decrements the attempt counter so waiting for a lease does not
// consume the task's retry budget. The update only applies while the task is
// still running at the given attempt.
func (s *Store) ReleaseDistillationClaim(ctx context.Context, id string, attempt int) (bool, error) {
	res, err := s.exec(ctx, "UPDATE distillation_task SET status='pending', attempt=CASE WHEN attempt > 0 THEN attempt - 1 ELSE 0 END, updated_at=? WHERE id=? AND status='running' AND attempt=?", domain.Now(), id, attempt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) UpdateDistillationTask(ctx context.Context, t domain.DistillationTask) error {
	_, err := s.exec(ctx, "UPDATE distillation_task SET status=?, attempt=?, error_message=?, updated_at=? WHERE id=?", t.Status, t.Attempt, t.ErrorMessage, t.UpdatedAt, t.ID)
	return err
}

func (s *Store) ListDistillationTasks(ctx context.Context, statuses []string, limit int) ([]domain.DistillationTask, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{}
	q := "SELECT " + taskCols + " FROM distillation_task"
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
	out := []domain.DistillationTask{}
	for rows.Next() {
		t, err := scanDistillTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func validStatus(status string) bool { return strings.TrimSpace(status) != "" }
