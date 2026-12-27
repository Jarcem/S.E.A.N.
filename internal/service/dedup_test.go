package service

import (
	"context"
	"testing"
)

func TestProposeDetectsDuplicate(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.MVP.ObservationHours = 0
	in := ProposeInput{Title: "Duplicate", Summary: "Near-identical knowledge used to verify semantic duplicate detection.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}
	r1, err := s.ProposeKnowledge(ctx, in, "k", acl)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.ProposeKnowledge(ctx, in, "k", acl)
	if err != nil {
		t.Fatal(err)
	}
	if r2.KnowledgeID != r1.KnowledgeID || r2.Next != "duplicate" {
		t.Fatalf("expected duplicate of %s, got %+v", r1.KnowledgeID, r2)
	}
	all, _ := st.ListAllKnowledge(ctx)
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
