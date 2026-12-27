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

// ErrSessionACLConflict reports that a session_id already belongs to a
// different ACL policy (or to a legacy turn with no recorded owner) and that a
// cross-ACL reuse was rejected. It wraps ErrConflict so transport layers map it
// to a conflict/409 response.
var ErrSessionACLConflict = fmt.Errorf("%w: session_id is owned by another ACL policy", ErrConflict)

const turnCols = "id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at,acl_policy_id"

func scanTurn(sc rowScanner) (domain.TurnConclusion, error) {
	var t domain.TurnConclusion
	var refs string
	err := sc.Scan(&t.ID, &t.SessionID, &t.TurnSeq, &t.ConclusionDigest, &t.Content, &t.ContentRef, &t.ContentHash, &t.ProjectID, &t.KnowledgeDomain, &t.PostID, &t.ToolCallSummary, &refs, &t.Status, &t.CreatedAt, &t.ACLPolicyID)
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

// sessionACLConflictError builds a clear fail-closed ownership error for a
// session_id that already has a row owned by another ACL (or by no recorded
// ACL, as with unresolved legacy rows).
func sessionACLConflictError(sessionID, existingACL, incomingACL string) error {
	if existingACL == "" {
		return fmt.Errorf("%w: session_id %q has legacy turn rows with no recorded ACL owner; refusing turn from ACL %q", ErrSessionACLConflict, sessionID, incomingACL)
	}
	return fmt.Errorf("%w: session_id %q is owned by ACL %q; refusing turn from ACL %q", ErrSessionACLConflict, sessionID, existingACL, incomingACL)
}

// checkTurnSessionACL rejects any incoming ACL that differs from an existing
// turn row of the same session, including legacy empty-ACL rows vs non-empty ones.
func (s *Store) checkTurnSessionACL(ctx context.Context, sessionID, incomingACL string) error {
	var existingACL string
	err := s.queryRow(ctx, "SELECT acl_policy_id FROM turn_conclusion WHERE session_id = ? AND acl_policy_id <> ? ORDER BY turn_seq LIMIT 1", sessionID, incomingACL).Scan(&existingACL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return sessionACLConflictError(sessionID, existingACL, incomingACL)
}

// InsertTurnConclusionIfAbsent is idempotent for identical content and returns
// ErrConflict for the same (session_id, turn_seq) with different content.
//
// Session ownership is fail-closed: a session_id belongs to the ACL of its
// first accepted turn. Before any insert, an existing row for the same session
// with a different acl_policy_id (including a legacy empty-ACL row versus a
// non-empty incoming ACL) returns an error wrapping ErrSessionACLConflict / ErrConflict
// instead of appending or merging another ACL's turn. A same-ACL duplicate
// with identical content remains idempotent.
func (s *Store) InsertTurnConclusionIfAbsent(ctx context.Context, t domain.TurnConclusion) (domain.TurnConclusion, bool, error) {
	if err := s.checkTurnSessionACL(ctx, t.SessionID, t.ACLPolicyID); err != nil {
		return t, false, err
	}
	existing, err := s.GetTurnConclusionBySessionSeq(ctx, t.SessionID, t.TurnSeq)
	if err == nil {
		if existing.ACLPolicyID != t.ACLPolicyID {
			return existing, false, sessionACLConflictError(t.SessionID, existing.ACLPolicyID, t.ACLPolicyID)
		}
		if existing.ContentHash != t.ContentHash {
			return existing, false, fmt.Errorf("%w: session_id %q turn_seq %d already exists with different content", ErrConflict, t.SessionID, t.TurnSeq)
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
	_, err = s.exec(ctx, "INSERT INTO turn_conclusion("+turnCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", t.ID, t.SessionID, t.TurnSeq, t.ConclusionDigest, t.Content, t.ContentRef, t.ContentHash, t.ProjectID, t.KnowledgeDomain, t.PostID, t.ToolCallSummary, string(refs), t.Status, t.CreatedAt, t.ACLPolicyID)
	if err != nil {
		// A racing insert may have created a row for the session between the
		// ownership check and this insert. Detect an ownership conflict first,
		// then handle a same-ACL duplicate.
		if cerr := s.checkTurnSessionACL(ctx, t.SessionID, t.ACLPolicyID); cerr != nil {
			return t, false, cerr
		}
		existing, gerr := s.GetTurnConclusionBySessionSeq(ctx, t.SessionID, t.TurnSeq)
		if gerr == nil {
			if existing.ACLPolicyID != t.ACLPolicyID {
				return existing, false, sessionACLConflictError(t.SessionID, existing.ACLPolicyID, t.ACLPolicyID)
			}
			if existing.ContentHash != t.ContentHash {
				return existing, false, fmt.Errorf("%w: session_id %q turn_seq %d already exists with different content", ErrConflict, t.SessionID, t.TurnSeq)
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

const taskCols = "id,session_id,turn_seq,api_key_id,status,attempt,error_message,created_at,updated_at,acl_policy_id"

func scanDistillTask(sc rowScanner) (domain.DistillationTask, error) {
	var t domain.DistillationTask
	err := sc.Scan(&t.ID, &t.SessionID, &t.TurnSeq, &t.APIKeyID, &t.Status, &t.Attempt, &t.ErrorMessage, &t.CreatedAt, &t.UpdatedAt, &t.ACLPolicyID)
	return t, err
}

func (s *Store) InsertDistillationTask(ctx context.Context, t domain.DistillationTask) error {
	_, err := s.exec(ctx, "INSERT INTO distillation_task("+taskCols+") VALUES(?,?,?,?,?,?,?,?,?,?)", t.ID, t.SessionID, t.TurnSeq, t.APIKeyID, t.Status, t.Attempt, t.ErrorMessage, t.CreatedAt, t.UpdatedAt, t.ACLPolicyID)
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
