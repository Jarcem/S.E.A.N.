package service

import (
	"context"
	"testing"
)

func TestCorrectClassification(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "summary", "proj", "delivery", acl)
	c, err := s.CorrectClassification(ctx, "k_a", "proj2", "domain2", "note", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != "human" || c.Confidence != 1 || c.ProjectID != "proj2" || c.KnowledgeDomain != "domain2" {
		t.Fatalf("unexpected classification record: %+v", c)
	}
	k, _ := st.GetKnowledge(ctx, "k_a")
	if k.ProjectID != "proj2" || k.KnowledgeDomain != "domain2" {
		t.Fatalf("knowledge not reclassified: %+v", k)
	}
	latest, _ := st.LatestKnowledgeClassification(ctx, "k_a")
	if latest.Source != "human" {
		t.Fatalf("expected human classification, got %+v", latest)
	}
}

func TestReclassifyDisabledWithoutLLM(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if _, err := s.ReclassifyKnowledge(ctx, "k_x", false, "admin"); err == nil {
		t.Fatal("expected reclassify to fail when LLM is unavailable")
	}
}
