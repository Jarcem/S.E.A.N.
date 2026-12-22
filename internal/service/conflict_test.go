package service

import (
	"context"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func saveActive(t *testing.T, s *Service, id, summary, project, domainName, acl string) {
	t.Helper()
	now := domain.Now()
	k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: summary, ProjectID: project, KnowledgeDomain: domainName, ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	vec64 := s.Embedder.Embed(summary)
	vec := make([]float32, len(vec64))
	for i, f := range vec64 {
		vec[i] = float32(f)
	}
	ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: summary, ContentHash: "h", Embedding: vec, ACLPolicyID: acl}
	if err := s.St.SaveKnowledgeBundle(context.Background(), k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
}

func TestDetectConflictsCreatesOpenConflict(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "deployment requires checklist", "proj", "delivery", acl)
	k := domain.Knowledge{ID: "k_new", NodeID: "k_new", Title: "t2", Summary: "deployment requires checklist", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Confidence: 0.9, Status: "provisional"}
	vec := s.Embedder.Embed("deployment requires checklist")
	open, rejected, err := s.DetectConflicts(ctx, k, vec, "test")
	if err != nil {
		t.Fatal(err)
	}
	if rejected {
		t.Fatal("expected no auto-reject without LLM")
	}
	if open != 1 {
		t.Fatalf("expected 1 open conflict, got %d", open)
	}
	items, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 10)
	if len(items) != 1 || items[0].KnowledgeID != "k_new" || items[0].OtherKnowledgeID != "k_a" {
		t.Fatalf("conflict not recorded: %+v", items)
	}
	ids, _ := st.ListOpenConflictKnowledgeIDs(ctx)
	if len(ids) != 1 || ids[0] != "k_new" {
		t.Fatalf("open conflict ids wrong: %v", ids)
	}
}

func TestResolveConflictKeepOld(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "existing", "proj", "delivery", acl)
	now := domain.Now()
	kn := domain.Knowledge{ID: "k_b", NodeID: "k_b", Title: "t", Summary: "new", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "k_b_c", KnowledgeID: "k_b", Content: "new", ContentHash: "h", ACLPolicyID: acl}
	if err := st.SaveKnowledgeBundle(ctx, kn, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	ticket := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: "k_b", Kind: "conflict", Reason: "x", Status: "open", CreatedBy: "t", CreatedAt: now}
	if err := st.CreateDecisionTicket(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	c := domain.KnowledgeConflict{ID: domain.NewID("kc"), KnowledgeID: "k_b", OtherKnowledgeID: "k_a", ProjectID: "proj", KnowledgeDomain: "delivery", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", DecisionTicketID: ticket.ID, Reason: "x", CreatedAt: now}
	if err := st.InsertKnowledgeConflict(ctx, c); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.ResolveConflict(ctx, c.ID, "keep_old", "", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Status != "resolved" || resolved.Resolution != "keep_old" {
		t.Fatalf("conflict not resolved: %+v", resolved)
	}
	kb, _ := st.GetKnowledge(ctx, "k_b")
	if kb.Status != "rejected" {
		t.Fatalf("keep_old should reject candidate, got %q", kb.Status)
	}
}
