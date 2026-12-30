package store

import (
	"context"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
)

func saveStoreKnowledge(t *testing.T, s *Store, k domain.Knowledge) domain.Knowledge {
	t.Helper()
	if k.NodeID == "" {
		k.NodeID = k.ID
	}
	if k.Title == "" {
		k.Title = "title " + k.ID
	}
	if k.Version == 0 {
		k.Version = 1
	}
	if k.CreatedAt == "" {
		k.CreatedAt = "2026-01-01T00:00:00Z"
	}
	if k.UpdatedAt == "" {
		k.UpdatedAt = k.CreatedAt
	}
	if k.Confidence == 0 {
		k.Confidence = 0.9
	}
	if k.SourceType == "" {
		k.SourceType = "manual"
	}
	if k.Status == "" {
		k.Status = "provisional"
	}
	if err := s.SaveKnowledgeBundle(context.Background(), k, nil, nil, "test"); err != nil {
		t.Fatalf("save knowledge %s: %v", k.ID, err)
	}
	return k
}

func TestR03KnowledgeGovernanceRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := domain.Knowledge{
		ID: "k_r03_round", NodeID: "k_r03_round", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl.ID, Status: "active",
		Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		AuthorityLevel: 4, AuthorityReason: "signed SOP", ClaimKey: "deploy_sla", ClaimValue: "5 days",
		ConflictState: "open", SupersededBy: "k_winner",
	}
	ch := domain.KnowledgeChunk{ID: "ch_r03_round", KnowledgeID: k.ID, ChunkIndex: 0, Content: k.Summary, ContentHash: "h", Embedding: []float32{1, 0}, ACLPolicyID: acl.ID}
	if err := s.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AuthorityLevel != 4 || got.AuthorityReason != "signed SOP" || got.ClaimKey != "deploy_sla" || got.ClaimValue != "5 days" || got.ConflictState != "open" || got.SupersededBy != "k_winner" {
		t.Fatalf("governance fields not persisted/loaded: %+v", got)
	}
	// ListSearchableChunks scans the same columns and must return them too.
	rows, err := s.ListSearchableChunks(ctx, []string{acl.ID}, "proj", "delivery", "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("search rows = %d err=%v", len(rows), err)
	}
	sk := rows[0].Knowledge
	if sk.AuthorityLevel != 4 || sk.AuthorityReason != "signed SOP" || sk.ClaimKey != "deploy_sla" || sk.ClaimValue != "5 days" || sk.ConflictState != "open" || sk.SupersededBy != "k_winner" {
		t.Fatalf("search row governance fields wrong: %+v", sk)
	}

	// UpdateKnowledge (edit path) persists the governance fields as well.
	got.AuthorityLevel = 2
	got.AuthorityReason = "manual override"
	got.ClaimValue = "6 days"
	got.ConflictState = "resolved"
	got.SupersededBy = ""
	got.Version = 2
	if err := s.UpdateKnowledge(ctx, got, "bob"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AuthorityLevel != 2 || reloaded.AuthorityReason != "manual override" || reloaded.ClaimValue != "6 days" || reloaded.ConflictState != "resolved" || reloaded.SupersededBy != "" {
		t.Fatalf("edit did not persist governance fields: %+v", reloaded)
	}
	versions, err := s.ListKnowledgeVersions(ctx, k.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("version chain = %d err=%v, want 2", len(versions), err)
	}
	if versions[0].Summary != "Deploy SLA is 5 days." || versions[1].Summary != "Deploy SLA is 5 days." {
		t.Fatalf("version summaries wrong: %+v", versions)
	}

	// SupersedeKnowledge sets status, superseded_by and resolved state while
	// preserving the row for history.
	if err := s.SupersedeKnowledge(ctx, k.ID, "k_winner"); err != nil {
		t.Fatal(err)
	}
	sup, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sup.Status != "superseded" || sup.SupersededBy != "k_winner" || sup.ConflictState != "resolved" {
		t.Fatalf("supersede fields wrong: %+v", sup)
	}

	// Defaults for legacy-style inserts with empty governance fields.
	def := saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_r03_default", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "active"})
	gotDef, err := s.GetKnowledge(ctx, def.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDef.AuthorityLevel != 0 || gotDef.AuthorityReason != "" || gotDef.ClaimKey != "" || gotDef.ClaimValue != "" || gotDef.ConflictState != "none" || gotDef.SupersededBy != "" {
		t.Fatalf("default governance fields wrong: %+v", gotDef)
	}
}

func TestR03ListConflictCandidatesScopeAndProjectPriority(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acl2, err := s.CreateACL(ctx, "r03-other-acl", "")
	if err != nil {
		t.Fatal(err)
	}
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_self", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "active"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_same_old", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "active", UpdatedAt: "2026-01-01T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_same_obs", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "observed", UpdatedAt: "2026-01-02T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_same_prov", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "provisional", UpdatedAt: "2026-01-03T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_other_project", ACLPolicyID: acl.ID, ProjectID: "other", KnowledgeDomain: "delivery", Status: "active", UpdatedAt: "2026-12-31T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_rejected", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "rejected", UpdatedAt: "2026-12-30T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_superseded", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "superseded", UpdatedAt: "2026-12-29T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_other_domain", ACLPolicyID: acl.ID, ProjectID: "proj", KnowledgeDomain: "notes", Status: "active", UpdatedAt: "2026-12-28T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})
	saveStoreKnowledge(t, s, domain.Knowledge{ID: "k_other_acl", ACLPolicyID: acl2.ID, ProjectID: "proj", KnowledgeDomain: "delivery", Status: "active", UpdatedAt: "2026-12-27T00:00:00Z", CreatedAt: "2026-01-01T00:00:00Z"})

	got, err := s.ListConflictCandidates(ctx, acl.ID, "delivery", "proj", "k_self", 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"k_same_prov", "k_same_obs", "k_same_old", "k_other_project"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %d (%v), want %v", len(got), knowledgeIDs(got), want)
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("candidate order = %v, want %v", knowledgeIDs(got), want)
		}
	}
	// Same-project priority also applies under a limit.
	limited, err := s.ListConflictCandidates(ctx, acl.ID, "delivery", "proj", "k_self", 2)
	if err != nil {
		t.Fatal(err)
	}
	if ids := knowledgeIDs(limited); len(ids) != 2 || ids[0] != "k_same_prov" || ids[1] != "k_same_obs" {
		t.Fatalf("limited candidates = %v", ids)
	}
}

func knowledgeIDs(items []domain.Knowledge) []string {
	out := make([]string, len(items))
	for i, k := range items {
		out[i] = k.ID
	}
	return out
}

func TestR03ListOpenConflictsForKnowledgeBothSides(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := domain.Now()
	open := domain.KnowledgeConflict{ID: "kc_open_r03", KnowledgeID: "k_a", OtherKnowledgeID: "k_b", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", CreatedAt: now}
	resolved := domain.KnowledgeConflict{ID: "kc_res_r03", KnowledgeID: "k_a", OtherKnowledgeID: "k_c", ConflictType: "contradiction", DetectedBy: "rule", Status: "resolved", CreatedAt: now}
	if err := s.InsertKnowledgeConflict(ctx, open); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertKnowledgeConflict(ctx, resolved); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"k_a", "k_b"} {
		got, err := s.ListOpenConflictsForKnowledge(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ID != "kc_open_r03" {
			t.Fatalf("open conflicts for %s = %+v, want only kc_open_r03", id, got)
		}
	}
	if got, _ := s.ListOpenConflictsForKnowledge(ctx, "k_c"); len(got) != 0 {
		t.Fatalf("resolved conflict leaked for k_c: %+v", got)
	}
	both, err := s.ListOpenConflictKnowledgeIDsBothSides(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(both) != 2 {
		t.Fatalf("both-side open ids = %v, want k_a and k_b", both)
	}
	// The legacy candidate-only query used by existing callers stays unchanged.
	candidatesOnly, err := s.ListOpenConflictKnowledgeIDs(ctx)
	if err != nil || len(candidatesOnly) != 1 || candidatesOnly[0] != "k_a" {
		t.Fatalf("candidate-only open ids = %v err=%v, want [k_a]", candidatesOnly, err)
	}
}
