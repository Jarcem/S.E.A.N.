package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestApplyWikiDraft(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "old summary", "proj", "delivery", acl)
	now := domain.Now()
	d := domain.WikiDraft{ID: "wd1", KnowledgeID: "k_a", NodeID: "k_a", Content: "# t\n\nnew refined summary\n", Status: "draft", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertWikiDraft(ctx, d); err != nil {
		t.Fatal(err)
	}
	applied, err := s.ApplyWikiDraft(ctx, "wd1", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if applied.Status != "published" {
		t.Fatalf("draft not published: %+v", applied)
	}
	k, _ := st.GetKnowledge(ctx, "k_a")
	if k.Summary != "new refined summary" {
		t.Fatalf("summary not updated: %q", k.Summary)
	}
}
