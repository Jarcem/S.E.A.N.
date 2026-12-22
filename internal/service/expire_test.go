package service

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestExpireKnowledge(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := domain.Now()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	save := func(id string, validTo *string) {
		k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: acl}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	save("k_expired", &past)
	save("k_active", nil)

	n, err := s.ExpireKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expired = %d, want 1", n)
	}
	k1, _ := st.GetKnowledge(ctx, "k_expired")
	if k1.Status != "expired" {
		t.Fatalf("k_expired status = %q", k1.Status)
	}
	k2, _ := st.GetKnowledge(ctx, "k_active")
	if k2.Status != "active" {
		t.Fatalf("k_active status = %q", k2.Status)
	}
}
