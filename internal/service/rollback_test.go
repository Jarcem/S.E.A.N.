package service

import (
	"context"
	"testing"
)

func TestRollbackWikiVersion(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if s.Wiki == nil {
		t.Skip("git wiki store unavailable")
	}
	// Publish v1 directly by disabling the observation window.
	s.MVP.ObservationHours = 0
	res, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "Rollback v1", Summary: "First published version used to verify rollback.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "active" {
		t.Fatalf("v1 status = %q, want active", res.Status)
	}
	// Correct to create a second wiki commit.
	if _, err := s.CorrectKnowledge(ctx, res.KnowledgeID, "Rollback v2", "Second published version.", "admin"); err != nil {
		t.Fatal(err)
	}
	versions, err := s.Wiki.Log(res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) < 2 {
		t.Fatalf("expected at least 2 versions, got %d", len(versions))
	}
	knowledgeID, err := s.RollbackWikiVersion(ctx, res.KnowledgeID, "", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if knowledgeID != res.KnowledgeID {
		t.Fatalf("knowledge_id = %q, want %q", knowledgeID, res.KnowledgeID)
	}
	k, err := st.GetKnowledge(ctx, res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if k.Status != "provisional" {
		t.Fatalf("status after rollback = %q, want provisional", k.Status)
	}
}
