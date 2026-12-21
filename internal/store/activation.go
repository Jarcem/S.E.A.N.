package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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

const activationCfgCols = "scope_type,scope_id,enabled,alpha,max_hops,activation_threshold,edge_weight_scale,self_reinforcement_guard,params,version,updated_by,updated_at"

func scanActivationCfg(sc rowScanner) (domain.ActivationConfig, error) {
	var c domain.ActivationConfig
	var enabled, guard int
	err := sc.Scan(&c.ScopeType, &c.ScopeID, &enabled, &c.Alpha, &c.MaxHops, &c.Threshold, &c.EdgeScale, &guard, &c.Params, &c.Version, &c.UpdatedBy, &c.UpdatedAt)
	c.Enabled, c.SelfReinforcementGuard = enabled == 1, guard == 1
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
	_, err = s.exec(ctx, "INSERT INTO activation_config("+activationCfgCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", scopeType, scopeID, 1, 0.6, 4, 0.6, 0.4, 1, "{}", 1, "system", now)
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
	_, err := s.exec(ctx, "UPDATE activation_config SET enabled=?,alpha=?,max_hops=?,activation_threshold=?,edge_weight_scale=?,self_reinforcement_guard=?,params=?,version=?,updated_by=?,updated_at=? WHERE scope_type=? AND scope_id=?", boolInt(c.Enabled), c.Alpha, c.MaxHops, c.Threshold, c.EdgeScale, boolInt(c.SelfReinforcementGuard), c.Params, c.Version, c.UpdatedBy, c.UpdatedAt, c.ScopeType, c.ScopeID)
	return err
}

func (s *Store) InsertActivationTrace(ctx context.Context, t domain.ActivationTrace) error {
	if t.ID == "" {
		t.ID = domain.NewID("trace")
	}
	_, err := s.exec(ctx, "INSERT INTO activation_trace(id,trace_id,query,project_id,knowledge_domain,seed_ids,lit_ids,params,created_at) VALUES(?,?,?,?,?,?,?,?,?)", t.ID, t.TraceID, t.Query, t.ProjectID, t.KnowledgeDomain, t.SeedIDs, t.LitIDs, t.Params, t.CreatedAt)
	return err
}

func (s *Store) ListActivationTraces(ctx context.Context, limit int) ([]domain.ActivationTrace, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx, "SELECT id,trace_id,query,project_id,knowledge_domain,seed_ids,lit_ids,params,created_at FROM activation_trace ORDER BY created_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ActivationTrace{}
	for rows.Next() {
		var t domain.ActivationTrace
		if err := rows.Scan(&t.ID, &t.TraceID, &t.Query, &t.ProjectID, &t.KnowledgeDomain, &t.SeedIDs, &t.LitIDs, &t.Params, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
