package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func TestDeleteKnowledgeEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	res, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "To erase", Summary: "Knowledge that should be erasable.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKnowledge(ctx, res.KnowledgeID, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetKnowledge(ctx, res.KnowledgeID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("knowledge still present: %v", err)
	}
}

func TestRunRetentionPrunesAudit(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	old := time.Now().UTC().Add(-200 * 24 * time.Hour).Format(time.RFC3339)
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_old", TS: old, Action: "test", Decision: "allow"})
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_new", TS: domain.Now(), Action: "test", Decision: "allow"})
	if _, err := s.RunRetention(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.ID == "audit_old" {
			t.Fatal("old audit event was not pruned")
		}
	}
}
