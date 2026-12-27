package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func TestSearchKnowledgeRecordsSearchEvent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if _, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "Feedback adoption tracking", Summary: "Record feedback for search results to measure adoption and noise.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl); err != nil {
		t.Fatal(err)
	}
	resp, err := s.SearchKnowledge(ctx, "feedback adoption tracking", SearchOptions{TopK: 5, APIKeyID: "key_test", SessionID: "sess-feedback", ExperimentID: "exp-1", ExperimentArm: "on", AssignmentSource: "hash"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(resp.SearchID, "srch_") {
		t.Fatalf("search_id = %q", resp.SearchID)
	}
	if len(resp.Results) == 0 {
		t.Fatal("expected at least one search result")
	}
	ev, err := st.GetSearchEvent(ctx, resp.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.APIKeyID != "key_test" || ev.SessionID != "sess-feedback" || ev.ResultCount != len(resp.Results) {
		t.Fatalf("unexpected search event: %+v", ev)
	}
	if ev.ExperimentID != "exp-1" || ev.ExperimentArm != "on" || ev.AssignmentSource != "hash" {
		t.Fatalf("experiment fields not persisted: %+v", ev)
	}
	var refs []domain.SearchResultRef
	if err := json.Unmarshal([]byte(ev.Results), &refs); err != nil || len(refs) != len(resp.Results) {
		t.Fatalf("search event results invalid: %q (%v)", ev.Results, err)
	}
	if refs[0].KnowledgeID != resp.Results[0].KnowledgeID {
		t.Fatalf("first stored ref = %+v, want %s", refs[0], resp.Results[0].KnowledgeID)
	}
}

func TestSearchFeedbackValidationAndStats(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	insertEvent := func(id string, refs []domain.SearchResultRef) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, APIKeyID: "key_test", ActivationEnabled: true, ResultCount: len(refs), ActivationOnlyCount: 1, Results: mustJSON(t, refs), CreatedAt: domain.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	insertEvent("srch_test1", []domain.SearchResultRef{{KnowledgeID: "k_a"}, {KnowledgeID: "k_b", ActivationOnly: true}})
	insertEvent("srch_test2", []domain.SearchResultRef{{KnowledgeID: "k_a"}})

	before, err := s.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if before.SearchesTotal != 2 || before.SearchesWithFeedback != 0 || before.AdoptionRate != nil || before.NoiseRate != nil {
		t.Fatalf("unexpected initial summary: %+v", before)
	}

	out, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", TaskOutcome: "success", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_a", Verdict: "adopted"}, {KnowledgeID: "k_b", Verdict: "rejected"}}}, "key_test", "key:key_test")
	if err != nil {
		t.Fatal(err)
	}
	if out.Adopted != 1 || out.Rejected != 1 || out.Unused != 0 || out.ReturnedItems != 2 || out.TaskOutcome != "success" {
		t.Fatalf("unexpected result: %+v", out)
	}
	sum, err := s.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if sum.SearchesTotal != 2 || sum.SearchesWithFeedback != 1 || !near(sum.FeedbackCoverageRate, 0.5) {
		t.Fatalf("unexpected coverage fields: %+v", sum)
	}
	if sum.ReturnedItems != 2 || sum.Adopted != 1 || sum.Rejected != 1 || sum.Unused != 0 || !near(sum.AdoptionRate, 0.5) || !near(sum.RejectionRate, 0.5) {
		t.Fatalf("unexpected adoption fields: %+v", sum)
	}
	if sum.ActivationOnlyItems != 1 || sum.ActivationOnlyAdopted != 0 || !near(sum.NoiseRate, 1.0) || sum.TaskOutcomes["success"] != 1 {
		t.Fatalf("unexpected activation/noise fields: %+v", sum)
	}

	// Re-submit: omitted returned items become unused and the old verdict set is replaced.
	out2, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", TaskOutcome: "partial", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_b", Verdict: "adopted"}}}, "key_test", "key:key_test")
	if err != nil {
		t.Fatal(err)
	}
	if out2.Adopted != 1 || out2.Unused != 1 || out2.Rejected != 0 {
		t.Fatalf("unexpected replacement result: %+v", out2)
	}
	sum2, err := s.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if sum2.Adopted != 1 || sum2.Rejected != 0 || sum2.Unused != 1 || sum2.ActivationOnlyAdopted != 1 || !near(sum2.NoiseRate, 0) || !near(sum2.AdoptionRate, 0.5) {
		t.Fatalf("unexpected replaced stats: %+v", sum2)
	}
	if sum2.TaskOutcomes["partial"] != 1 || sum2.TaskOutcomes["success"] != 0 {
		t.Fatalf("task outcome replacement failed: %+v", sum2.TaskOutcomes)
	}

	// Ownership and validation errors.
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_a", Verdict: "unused"}}}, "other_key", "key:other"); !errors.Is(err, ErrSearchFeedbackForbidden) {
		t.Fatalf("expected forbidden for another key, got %v", err)
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_missing", Verdict: "adopted"}}}, "key_test", "key:key_test"); err == nil {
		t.Fatal("expected error for knowledge_id not returned by the search")
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_a", Verdict: "maybe"}}}, "key_test", "key:key_test"); err == nil {
		t.Fatal("expected error for invalid verdict")
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_test1", TaskOutcome: "great", Items: []SearchFeedbackItemInput{{KnowledgeID: "k_a", Verdict: "unused"}}}, "key_test", "key:key_test"); err == nil {
		t.Fatal("expected error for invalid task_outcome")
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_missing"}, "key_test", "key:key_test"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	// A zero-result search cannot receive feedback.
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_empty", APIKeyID: "key_test", Results: "[]", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{SearchID: "srch_empty"}, "key_test", "key:key_test"); err == nil {
		t.Fatal("expected error for empty search")
	}
}

func near(p *float64, want float64) bool {
	return p != nil && math.Abs(*p-want) < 1e-9
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
