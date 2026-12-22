package service

import (
	"context"
	"time"
)

// auditRetentionDays is the default audit_log retention window (R-05). It can
// be raised or lowered without changing the cleanup job shape.
const auditRetentionDays = 90

// DeleteKnowledge removes one knowledge item end-to-end (right to erasure): the
// search index is dropped, the knowledge row and its derived data are deleted,
// and an audit event records the erase.
func (s *Service) DeleteKnowledge(ctx context.Context, id, actor string) error {
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		return err
	}
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{id})
	}
	if err := s.St.DeleteKnowledgeByID(ctx, id); err != nil {
		return err
	}
	_ = s.audit(ctx, actor, "knowledge_delete", "knowledge", id, k.ACLPolicyID, "allow", "")
	return nil
}

// RunRetention prunes audit_log rows beyond the retention window. Other
// time-bound data (activation_trace) is already pruned opportunistically on
// write; turn_conclusion content is cleared at distillation time.
func (s *Service) RunRetention(ctx context.Context) (int64, error) {
	cutoff := time.Now().UTC().Add(-auditRetentionDays * 24 * time.Hour).Format(time.RFC3339)
	n, err := s.St.DeleteAuditBefore(ctx, cutoff)
	if err != nil {
		return 0, err
	}
	_ = s.audit(ctx, "system", "retention_cleanup", "audit_log", "", "", "allow", "")
	return n, nil
}
