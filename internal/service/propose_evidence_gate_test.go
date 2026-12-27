package service

import (
	"context"
	"math"
	"strings"
	"testing"
)

func TestProposeWithoutEvidenceStaysProvisional(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title:           "Evidence-free candidate",
		Summary:         "A high self-reported confidence must not replace caller-supplied evidence.",
		ProjectID:       "proj",
		KnowledgeDomain: "notes",
		SourceType:      "manual",
		Confidence:      1.0,
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "provisional" {
		t.Fatalf("status = %q, want provisional without evidence", res.Status)
	}
	k, err := st.GetKnowledge(ctx, res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if k.Status != "provisional" {
		t.Fatalf("stored status = %q, want provisional without evidence", k.Status)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Fatalf("no evidence rows may be fabricated for an evidence-free proposal, got %+v", evs)
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tk := range tickets {
		if tk.KnowledgeID == k.ID && tk.Kind == "quality_gate" {
			found = true
			if !strings.Contains(tk.Reason, "evidence") {
				t.Fatalf("review ticket reason = %q, want evidence failure", tk.Reason)
			}
		}
	}
	if !found {
		t.Fatalf("expected an open quality_gate review ticket for %s, got %+v", k.ID, tickets)
	}
}

func TestProposeConfidenceCappedAtPublishThreshold(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	threshold := s.MVP.ConfidencePublish
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title:           "Overstated confidence with evidence",
		Summary:         "Caller-supplied confidence above the publish threshold must be capped by the server.",
		ProjectID:       "proj",
		KnowledgeDomain: "notes",
		SourceType:      "manual",
		Confidence:      1.0,
		Evidence:        testProposalEvidence(),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "active" {
		t.Fatalf("status = %q, want active for evidence-backed proposal", res.Status)
	}
	k, err := st.GetKnowledge(ctx, res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(k.Confidence-threshold) > 1e-9 {
		t.Fatalf("stored confidence = %v, want capped at publish threshold %v", k.Confidence, threshold)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("caller-supplied evidence should be persisted, got %+v", evs)
	}
}

func TestProposeLowerConfidencePreserved(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	low := s.MVP.ConfidencePublish / 2
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title:           "Low confidence with evidence",
		Summary:         "Confidence below the publish threshold must be preserved and held for review.",
		ProjectID:       "proj",
		KnowledgeDomain: "notes",
		SourceType:      "manual",
		Confidence:      low,
		Evidence:        testProposalEvidence(),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "provisional" {
		t.Fatalf("status = %q, want provisional below threshold", res.Status)
	}
	k, err := st.GetKnowledge(ctx, res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(k.Confidence-low) > 1e-9 {
		t.Fatalf("stored confidence = %v, want preserved lower value %v", k.Confidence, low)
	}
}
