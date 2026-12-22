package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestActivationRelatedness(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "deployment checklist prevents rollback", "proj", "delivery", acl)
	saveActive(t, s, "k_b", "release gates reduce incidents", "proj", "delivery", acl)
	if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{ID: "e1", SrcID: "k_a", DstID: "k_b", EdgeType: "explicit_link", Weight: 0.8}); err != nil {
		t.Fatal(err)
	}
	vec := s.Embedder.Embed("deployment checklist prevents rollback")
	score, err := s.activationRelatedness(ctx, vec, acl, "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if score < 0 || score > 1 {
		t.Fatalf("relatedness out of range: %v", score)
	}
	if score == 0 {
		t.Fatal("expected non-zero relatedness for matching domain")
	}
}
