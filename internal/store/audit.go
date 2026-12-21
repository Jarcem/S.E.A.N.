package store

import (
	"context"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func (s *Store) InsertAudit(ctx context.Context, e domain.AuditEvent) error {
	if e.ID == "" {
		e.ID = domain.NewID("audit")
	}
	if e.TS == "" {
		e.TS = domain.Now()
	}
	_, err := s.exec(ctx, "INSERT INTO audit_log(id,ts,actor,actor_type,action,resource_type,resource_id,acl_policy_id,decision,detail,ip) VALUES(?,?,?,?,?,?,?,?,?,?,?)", e.ID, e.TS, e.Actor, e.ActorType, e.Action, e.ResourceType, e.ResourceID, e.ACLPolicyID, e.Decision, e.Detail, e.IP)
	return err
}

func (s *Store) ListAudit(ctx context.Context, limit, offset int) ([]domain.AuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.query(ctx, "SELECT id,ts,actor,actor_type,action,resource_type,resource_id,acl_policy_id,decision,detail,ip FROM audit_log ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.AuditEvent{}
	for rows.Next() {
		var e domain.AuditEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.ActorType, &e.Action, &e.ResourceType, &e.ResourceID, &e.ACLPolicyID, &e.Decision, &e.Detail, &e.IP); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
