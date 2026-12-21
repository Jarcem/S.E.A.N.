package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestSelfReinforcementGuardSkipsSameSessionEdges(t *testing.T) {
	s, st, acl := testService(t)
	ctx := context.Background()
	now := domain.Now()
	mk := func(id string) domain.Knowledge {
		return domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "summary text", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: acl, Status: "active", Confidence: 0.9, Version: 1, Owner: "o", SourceSessionID: "sess", CreatedAt: now, UpdatedAt: now}
	}
	vec := make([]float32, 32)
	for i := range vec {
		vec[i] = 1.0 / 5.656854249492381
	}
	k1 := mk(domain.NewID("k"))
	k2 := mk(domain.NewID("k"))
	ch := func(kid string) domain.KnowledgeChunk {
		return domain.KnowledgeChunk{ID: domain.NewID("chunk"), KnowledgeID: kid, ChunkIndex: 0, Content: "summary text", ContentHash: "h", Embedding: vec, ACLPolicyID: acl}
	}
	if err := st.SaveKnowledgeBundle(ctx, k1, []domain.KnowledgeChunk{ch(k1.ID)}, []domain.Evidence{{ID: domain.NewID("ev"), KnowledgeID: k1.ID, RefPath: "r"}}, "o"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKnowledgeBundle(ctx, k2, []domain.KnowledgeChunk{ch(k2.ID)}, []domain.Evidence{{ID: domain.NewID("ev"), KnowledgeID: k2.ID, RefPath: "r"}}, "o"); err != nil {
		t.Fatal(err)
	}
	if err := s.connectKnowledge(ctx, k2, []domain.KnowledgeChunk{ch(k2.ID)}); err != nil {
		t.Fatal(err)
	}
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.SrcID == k2.ID || e.DstID == k2.ID {
			t.Fatalf("same-session edge must be suppressed by guard: %+v", e)
		}
	}
}
