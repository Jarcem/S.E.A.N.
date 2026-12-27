package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func (s *Store) UpsertActivationNode(ctx context.Context, nodeID, nodeType string) error {
	_, err := s.exec(ctx, "INSERT INTO activation_node(node_id,node_type,updated_at) VALUES(?,?,?) ON CONFLICT(node_id) DO UPDATE SET node_type=excluded.node_type, updated_at=excluded.updated_at", nodeID, nodeType, domain.Now())
	return err
}

func (s *Store) UpsertActivationEdge(ctx context.Context, e domain.ActivationEdge) error {
	if e.ID == "" {
		e.ID = domain.NewID("edge")
	}
	if e.UpdatedAt == "" {
		e.UpdatedAt = domain.Now()
	}
	_, err := s.exec(ctx, "INSERT INTO activation_edge(id,src_id,dst_id,edge_type,weight,source,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(src_id,dst_id,edge_type) DO UPDATE SET weight=excluded.weight, source=excluded.source, updated_at=excluded.updated_at", e.ID, e.SrcID, e.DstID, e.EdgeType, e.Weight, e.Source, e.UpdatedAt)
	return err
}

func (s *Store) ListActivationEdges(ctx context.Context) ([]domain.ActivationEdge, error) {
	rows, err := s.query(ctx, "SELECT id,src_id,dst_id,edge_type,weight,source,updated_at FROM activation_edge ORDER BY src_id,dst_id,edge_type")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationEdge{}
	for rows.Next() {
		var e domain.ActivationEdge
		if err := rows.Scan(&e.ID, &e.SrcID, &e.DstID, &e.EdgeType, &e.Weight, &e.Source, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListActivationNodes(ctx context.Context) ([]string, error) {
	rows, err := s.query(ctx, "SELECT node_id FROM activation_node ORDER BY node_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

const activationCfgCols = "scope_type,scope_id,enabled,alpha,max_hops,activation_threshold,edge_weight_scale,self_reinforcement_guard,trace_enabled,params,version,updated_by,updated_at"

func scanActivationCfg(sc rowScanner) (domain.ActivationConfig, error) {
	var c domain.ActivationConfig
	var enabled, guard, trace int
	err := sc.Scan(&c.ScopeType, &c.ScopeID, &enabled, &c.Alpha, &c.MaxHops, &c.Threshold, &c.EdgeScale, &guard, &trace, &c.Params, &c.Version, &c.UpdatedBy, &c.UpdatedAt)
	c.Enabled, c.SelfReinforcementGuard, c.TraceEnabled = enabled == 1, guard == 1, trace == 1
	return c, err
}

// EnsureActivationConfig inserts documented defaults for an unseen scope.
func (s *Store) EnsureActivationConfig(ctx context.Context, scopeType, scopeID string) (domain.ActivationConfig, error) {
	c, err := s.GetActivationConfig(ctx, scopeType, scopeID)
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return c, err
	}
	now := domain.Now()
	_, err = s.exec(ctx, "INSERT INTO activation_config("+activationCfgCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", scopeType, scopeID, 1, activation.DefaultAlpha, activation.DefaultMaxHops, activation.DefaultThreshold, activation.DefaultEdgeScale, 1, 1, "{}", 1, "system", now)
	if err != nil {
		return c, fmt.Errorf("insert activation config: %w", err)
	}
	return s.GetActivationConfig(ctx, scopeType, scopeID)
}

func (s *Store) GetActivationConfig(ctx context.Context, scopeType, scopeID string) (domain.ActivationConfig, error) {
	c, err := scanActivationCfg(s.queryRow(ctx, "SELECT "+activationCfgCols+" FROM activation_config WHERE scope_type = ? AND scope_id = ?", scopeType, scopeID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func (s *Store) UpdateActivationConfig(ctx context.Context, c domain.ActivationConfig) error {
	_, err := s.exec(ctx, "UPDATE activation_config SET enabled=?,alpha=?,max_hops=?,activation_threshold=?,edge_weight_scale=?,self_reinforcement_guard=?,trace_enabled=?,params=?,version=?,updated_by=?,updated_at=? WHERE scope_type=? AND scope_id=?", boolInt(c.Enabled), c.Alpha, c.MaxHops, c.Threshold, c.EdgeScale, boolInt(c.SelfReinforcementGuard), boolInt(c.TraceEnabled), c.Params, c.Version, c.UpdatedBy, c.UpdatedAt, c.ScopeType, c.ScopeID)
	return err
}

func (s *Store) InsertActivationTrace(ctx context.Context, t domain.ActivationTrace) error {
	if t.ID == "" {
		t.ID = domain.NewID("trace")
	}
	if t.Path == "" {
		t.Path = "[]"
	}
	if t.Params == "" {
		t.Params = "{}"
	}
	_, err := s.exec(ctx, "INSERT INTO activation_trace(id,trace_id,query,project_id,knowledge_domain,seed_ids,lit_ids,params,path,duration_ms,weight_version,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", t.ID, t.TraceID, t.Query, t.ProjectID, t.KnowledgeDomain, t.SeedIDs, t.LitIDs, t.Params, t.Path, t.DurationMS, t.WeightVersion, t.CreatedAt)
	if err == nil {
		// The design keeps actor traces for 7 days; prune opportunistically.
		_, _ = s.exec(ctx, "DELETE FROM activation_trace WHERE created_at < ?", traceCutoff(time.Now().UTC()))
	}
	return err
}

func traceCutoff(now time.Time) string {
	return now.Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
}

func (s *Store) ListActivationTraces(ctx context.Context, limit int) ([]domain.ActivationTrace, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx, "SELECT id,trace_id,query,project_id,knowledge_domain,seed_ids,lit_ids,params,path,duration_ms,weight_version,created_at FROM activation_trace ORDER BY created_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationTrace{}
	for rows.Next() {
		var t domain.ActivationTrace
		if err := rows.Scan(&t.ID, &t.TraceID, &t.Query, &t.ProjectID, &t.KnowledgeDomain, &t.SeedIDs, &t.LitIDs, &t.Params, &t.Path, &t.DurationMS, &t.WeightVersion, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// IncrementActivationCooccurrence records one co-activation of an unordered
// knowledge pair. Pending increments are consumed by the Hebbian maintenance
// job; the pair is stored canonically (src_id < dst_id).
func (s *Store) IncrementActivationCooccurrence(ctx context.Context, a, b string) error {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" || a == b {
		return nil
	}
	if a > b {
		a, b = b, a
	}
	_, err := s.exec(ctx, "INSERT INTO activation_cooccurrence(src_id,dst_id,pending,last_seen_at) VALUES(?,?,1,?) ON CONFLICT(src_id,dst_id) DO UPDATE SET pending=activation_cooccurrence.pending+1, last_seen_at=excluded.last_seen_at", a, b, domain.Now())
	return err
}

func (s *Store) ListPendingActivationCooccurrences(ctx context.Context, limit int) ([]domain.ActivationCooccurrence, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := s.query(ctx, "SELECT src_id,dst_id,pending,last_seen_at FROM activation_cooccurrence WHERE pending > 0 ORDER BY last_seen_at, src_id, dst_id LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationCooccurrence{}
	for rows.Next() {
		var c domain.ActivationCooccurrence
		if err := rows.Scan(&c.SrcID, &c.DstID, &c.Pending, &c.LastSeenAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConsumeActivationCooccurrence subtracts the processed pending signals while
// preserving increments that raced with maintenance.
func (s *Store) ConsumeActivationCooccurrence(ctx context.Context, srcID, dstID string, applied int) error {
	if applied <= 0 {
		return nil
	}
	_, err := s.exec(ctx, "UPDATE activation_cooccurrence SET pending = pending - ? WHERE src_id = ? AND dst_id = ? AND pending >= ?", applied, srcID, dstID, applied)
	return err
}

// DeleteActivationTracesBefore removes traces older than cutoff (RFC3339).
func (s *Store) DeleteActivationTracesBefore(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM activation_trace WHERE created_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ListActivationFeedbackSignals returns search_feedback rows joined with their
// search_event within the window starting at since (search_event.created_at).
// Rows are ordered deterministically by search time, search id and knowledge
// id so recomputation is reproducible.
func (s *Store) ListActivationFeedbackSignals(ctx context.Context, since string) ([]domain.ActivationFeedbackSignal, error) {
	rows, err := s.query(ctx, "SELECT e.session_id,e.id,sf.verdict,sf.task_outcome,sf.knowledge_id,e.created_at FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id WHERE e.created_at >= ? ORDER BY e.created_at,e.id,sf.knowledge_id", since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationFeedbackSignal{}
	for rows.Next() {
		var sig domain.ActivationFeedbackSignal
		if err := rows.Scan(&sig.SessionID, &sig.SearchID, &sig.Verdict, &sig.TaskOutcome, &sig.KnowledgeID, &sig.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, sig)
	}
	return out, rows.Err()
}

// ListActivationEdgesByType returns all activation edges of one edge_type,
// ordered deterministically.
func (s *Store) ListActivationEdgesByType(ctx context.Context, edgeType string) ([]domain.ActivationEdge, error) {
	rows, err := s.query(ctx, "SELECT id,src_id,dst_id,edge_type,weight,source,updated_at FROM activation_edge WHERE edge_type = ? ORDER BY src_id,dst_id", edgeType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationEdge{}
	for rows.Next() {
		var e domain.ActivationEdge
		if err := rows.Scan(&e.ID, &e.SrcID, &e.DstID, &e.EdgeType, &e.Weight, &e.Source, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteActivationEdge removes one directed edge identified by
// (src_id, dst_id, edge_type). It reports whether a row was deleted.
func (s *Store) DeleteActivationEdge(ctx context.Context, srcID, dstID, edgeType string) (bool, error) {
	res, err := s.exec(ctx, "DELETE FROM activation_edge WHERE src_id = ? AND dst_id = ? AND edge_type = ?", srcID, dstID, edgeType)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReplaceFeedbackCooccurEdges atomically replaces the complete set of
// feedback_cooccur edges. It is a full-state replacement helper for tests and
// recovery tooling; the maintenance path uses change-based upsert/delete so
// unchanged edges keep their updated_at and audit trail.
func (s *Store) ReplaceFeedbackCooccurEdges(ctx context.Context, edges []domain.ActivationEdge) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, s.q("DELETE FROM activation_edge WHERE edge_type = ?"), "feedback_cooccur"); err != nil {
		return fmt.Errorf("delete feedback_cooccur edges: %w", err)
	}
	now := domain.Now()
	for _, e := range edges {
		if e.EdgeType == "" {
			e.EdgeType = "feedback_cooccur"
		}
		if e.EdgeType != "feedback_cooccur" {
			return fmt.Errorf("replace feedback edges: unexpected edge_type %q", e.EdgeType)
		}
		if e.Source == "" {
			e.Source = "feedback"
		}
		if e.UpdatedAt == "" {
			e.UpdatedAt = now
		}
		id := e.ID
		if id == "" {
			id = domain.NewID("edge")
		}
		if _, err := tx.ExecContext(ctx, s.q("INSERT INTO activation_edge(id,src_id,dst_id,edge_type,weight,source,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(src_id,dst_id,edge_type) DO UPDATE SET weight=excluded.weight, source=excluded.source, updated_at=excluded.updated_at"), id, e.SrcID, e.DstID, e.EdgeType, e.Weight, e.Source, e.UpdatedAt); err != nil {
			return fmt.Errorf("insert feedback_cooccur edge: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit feedback edges: %w", err)
	}
	return nil
}
