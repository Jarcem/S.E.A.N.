package service

import (
	"context"
	"testing"
)

func TestProposeIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	in := ProposeInput{Title: "Idempotent", Summary: "Idempotent knowledge proposal.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence(), IdempotencyKey: "idem-1"}
	r1, err := s.ProposeKnowledge(ctx, in, "k", acl)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.ProposeKnowledge(ctx, in, "k", acl)
	if err != nil {
		t.Fatal(err)
	}
	if r1.KnowledgeID != r2.KnowledgeID {
		t.Fatalf("same idempotency key should return the same id: %q vs %q", r1.KnowledgeID, r2.KnowledgeID)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, k := range all {
		if k.ID == r1.KnowledgeID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected 1 knowledge row, got %d", count)
	}
}
