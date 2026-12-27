package service

import (
	"context"
	"testing"
)

func TestAutoPublishKillSwitch(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	s.MVP.AutoPublishEnabled = false

	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Kill switch keeps provisional", Summary: "High-confidence proposal must not auto-publish when the kill switch is off.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99,
		Evidence: testProposalEvidence(),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "provisional" {
		t.Fatalf("status = %q, want provisional (auto-publish disabled)", res.Status)
	}
}
