package service

import (
	"context"
	"testing"
)

type emptyEmbedder struct{}

func (emptyEmbedder) Embed(string) []float64 { return nil }
func (emptyEmbedder) Dimensions() int        { return 0 }

func TestProposeRejectsEmptyEmbedding(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.Embedder = emptyEmbedder{}
	_, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", SourceType: "manual", Confidence: 0.99}, "k", acl)
	if err == nil {
		t.Fatal("expected empty-embedding error")
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatalf("no provisional knowledge should be saved, got %d rows", len(all))
	}
}
