package service

import (
	"context"
	"testing"
)

func TestSelfReinforcementGuardAppliedFlag(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	// Make one active (searchable) item so the guard flag path is exercised.
	s.MVP.ObservationHours = 0
	if _, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "Guard probe", Summary: "Knowledge used to verify the self-reinforcement guard flag.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key", acl); err != nil {
		t.Fatal(err)
	}

	r1, err := s.SearchKnowledge(ctx, "guard probe", SearchOptions{TopK: 5, SessionID: "sess-1"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if !r1.SelfReinforcementGuardApplied {
		t.Fatal("guard should be applied when a session id is supplied")
	}

	r2, err := s.SearchKnowledge(ctx, "guard probe", SearchOptions{TopK: 5}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if r2.SelfReinforcementGuardApplied {
		t.Fatal("guard must not silently claim to be applied without a session id")
	}
}
