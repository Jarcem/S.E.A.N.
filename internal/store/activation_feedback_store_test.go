package store

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestActivationFeedbackSignalsJoinAndEdgeHelpers(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	recent := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339Nano)
	old := now.Add(-60 * 24 * time.Hour).Format(time.RFC3339Nano)
	for _, ev := range []domain.SearchEvent{
		{ID: "srch_recent", SessionID: "sess-1", APIKeyID: "key_1", ActivationEnabled: true, ResultCount: 2, Results: `[]`, CreatedAt: recent},
		{ID: "srch_old", SessionID: "sess-2", APIKeyID: "key_1", ActivationEnabled: true, ResultCount: 2, Results: `[]`, CreatedAt: old},
	} {
		if err := s.InsertSearchEvent(ctx, ev); err != nil {
			t.Fatalf("insert search event: %v", err)
		}
	}
	if err := s.ReplaceSearchFeedback(ctx, "srch_recent", []domain.SearchFeedback{
		{SearchID: "srch_recent", KnowledgeID: "k_b", Verdict: "adopted", TaskOutcome: "success", CreatedAt: recent, UpdatedAt: recent},
		{SearchID: "srch_recent", KnowledgeID: "k_a", Verdict: "rejected", TaskOutcome: "success", CreatedAt: recent, UpdatedAt: recent},
	}); err != nil {
		t.Fatalf("replace recent feedback: %v", err)
	}
	if err := s.ReplaceSearchFeedback(ctx, "srch_old", []domain.SearchFeedback{
		{SearchID: "srch_old", KnowledgeID: "k_old", Verdict: "adopted", TaskOutcome: "success", CreatedAt: old, UpdatedAt: old},
	}); err != nil {
		t.Fatalf("replace old feedback: %v", err)
	}

	since := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
	signals, err := s.ListActivationFeedbackSignals(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 2 {
		t.Fatalf("recent signals = %d, want 2: %+v", len(signals), signals)
	}
	// Ordered by search created_at, search id, knowledge id.
	if signals[0].SessionID != "sess-1" || signals[0].SearchID != "srch_recent" || signals[0].KnowledgeID != "k_a" || signals[0].Verdict != "rejected" || signals[0].TaskOutcome != "success" || signals[0].CreatedAt != recent {
		t.Fatalf("first signal = %+v", signals[0])
	}
	if signals[1].KnowledgeID != "k_b" || signals[1].Verdict != "adopted" {
		t.Fatalf("second signal = %+v", signals[1])
	}
	for _, sig := range signals {
		if sig.SearchID == "srch_old" {
			t.Fatal("old search event outside the window was returned")
		}
	}

	// ReplaceFeedbackCooccurEdges full replacement + ListActivationEdgesByType.
	first := []domain.ActivationEdge{
		{SrcID: "a", DstID: "b", EdgeType: "feedback_cooccur", Weight: 0.3, Source: "feedback"},
		{SrcID: "b", DstID: "a", EdgeType: "feedback_cooccur", Weight: 0.3, Source: "feedback"},
	}
	if err := s.ReplaceFeedbackCooccurEdges(ctx, first); err != nil {
		t.Fatal(err)
	}
	edges, err := s.ListActivationEdgesByType(ctx, "feedback_cooccur")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 2 {
		t.Fatalf("feedback edges after replace = %+v", edges)
	}
	for _, e := range edges {
		if e.Source != "feedback" || e.EdgeType != "feedback_cooccur" || e.Weight != 0.3 {
			t.Fatalf("feedback edge fields = %+v", e)
		}
	}
	second := []domain.ActivationEdge{{SrcID: "c", DstID: "d", EdgeType: "feedback_cooccur", Weight: 0.4, Source: "feedback"}}
	if err := s.ReplaceFeedbackCooccurEdges(ctx, second); err != nil {
		t.Fatal(err)
	}
	edges, err = s.ListActivationEdgesByType(ctx, "feedback_cooccur")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].SrcID != "c" || edges[0].DstID != "d" {
		t.Fatalf("feedback edges after second replace = %+v", edges)
	}

	// DeleteActivationEdge removes one directed edge and reports existence.
	deleted, err := s.DeleteActivationEdge(ctx, "c", "d", "feedback_cooccur")
	if err != nil || !deleted {
		t.Fatalf("delete existing feedback edge = %v, %v", deleted, err)
	}
	deleted, err = s.DeleteActivationEdge(ctx, "c", "d", "feedback_cooccur")
	if err != nil || deleted {
		t.Fatalf("delete missing feedback edge = %v, %v; want false,nil", deleted, err)
	}

	// Other edge types are untouched by feedback replacement.
	if err := s.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "x", DstID: "y", EdgeType: "explicit_link", Weight: 0.8, Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFeedbackCooccurEdges(ctx, []domain.ActivationEdge{{SrcID: "e", DstID: "f", EdgeType: "feedback_cooccur", Weight: 0.25, Source: "feedback"}}); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	explicitKept := false
	for _, e := range all {
		if e.EdgeType == "explicit_link" && e.SrcID == "x" && e.DstID == "y" {
			explicitKept = true
		}
	}
	if !explicitKept {
		t.Fatalf("feedback replacement removed explicit edge: %+v", all)
	}
}
