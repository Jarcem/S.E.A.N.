package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestFeedbackSummaryByActivation(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)

	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_on", SessionID: "s", APIKeyID: "k", ActivationEnabled: true, ResultCount: 2, Results: `[{"knowledge_id":"a"},{"knowledge_id":"b"}]`, CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_on", []domain.SearchFeedback{
		{SearchID: "srch_on", KnowledgeID: "a", Verdict: "adopted", TaskOutcome: "success", Actor: "k", CreatedAt: domain.Now(), UpdatedAt: domain.Now()},
		{SearchID: "srch_on", KnowledgeID: "b", Verdict: "unused", TaskOutcome: "success", Actor: "k", CreatedAt: domain.Now(), UpdatedAt: domain.Now()},
	}); err != nil {
		t.Fatal(err)
	}

	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_off", SessionID: "s", APIKeyID: "k", ActivationEnabled: false, ResultCount: 1, Results: `[{"knowledge_id":"c"}]`, CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_off", []domain.SearchFeedback{{SearchID: "srch_off", KnowledgeID: "c", Verdict: "unused", TaskOutcome: "failed", Actor: "k", CreatedAt: domain.Now(), UpdatedAt: domain.Now()}}); err != nil {
		t.Fatal(err)
	}

	sum, err := s.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if sum.ByActivationEnabled == nil {
		t.Fatal("by_activation_enabled missing")
	}
	on := sum.ByActivationEnabled["on"]
	if on.SearchesTotal != 1 || on.Adopted != 1 || on.ReturnedItems != 2 {
		t.Fatalf("on arm = %+v", on)
	}
	off := sum.ByActivationEnabled["off"]
	if off.SearchesTotal != 1 || off.Adopted != 0 || off.ReturnedItems != 1 {
		t.Fatalf("off arm = %+v", off)
	}
}
