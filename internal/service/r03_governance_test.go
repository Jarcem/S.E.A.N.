package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/llm"
)

// seedR03Knowledge persists one knowledge item directly through the store so
// tests control vectors, claims, authority and source-document linkage. With
// withChunk=false the row has no chunk/vector at all (the rule-only path);
// withVector=false the chunk exists but its embedding is empty.
func seedR03Knowledge(t *testing.T, s *Service, k domain.Knowledge, withChunk, withVector bool) domain.Knowledge {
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
		k.CreatedAt = domain.Now()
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
	if k.ConflictState == "" {
		k.ConflictState = "none"
	}
	var chunks []domain.KnowledgeChunk
	if withChunk {
		var vec []float32
		if withVector {
			v64 := s.Embedder.Embed(k.Summary)
			vec = make([]float32, len(v64))
			for i, f := range v64 {
				vec[i] = float32(f)
			}
		}
		chunks = []domain.KnowledgeChunk{{ID: k.ID + "_c", KnowledgeID: k.ID, ChunkIndex: 0, Content: k.Summary, ContentHash: sha256Hex([]byte(k.Summary)), Embedding: vec, ACLPolicyID: k.ACLPolicyID}}
	}
	if err := s.St.SaveKnowledgeBundle(context.Background(), k, chunks, nil, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", k.ID, err)
	}
	return k
}

func r03SetGovConfig(t *testing.T, s *Service, mutate func(*GovernanceConfig)) {
	t.Helper()
	cfg := DefaultGovernanceConfig()
	mutate(&cfg)
	if _, err := s.SaveGovernanceConfig(context.Background(), cfg, "test"); err != nil {
		t.Fatalf("save governance config: %v", err)
	}
}

func r03OpenConflict(t *testing.T, s *Service, st interface {
	ListKnowledgeConflicts(context.Context, []string, int) ([]domain.KnowledgeConflict, error)
}, candidateID string) domain.KnowledgeConflict {
	t.Helper()
	conflicts, err := st.ListKnowledgeConflicts(context.Background(), []string{"open"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conflicts {
		if c.KnowledgeID == candidateID {
			return c
		}
	}
	t.Fatalf("no open conflict for %s: %+v", candidateID, conflicts)
	return domain.KnowledgeConflict{}
}

func TestR03AuthorityRulesPersistenceAcrossProposeEditAndImport(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	r03SetGovConfig(t, s, func(c *GovernanceConfig) {
		c.LLMConflictResolution = false
		c.AuthorityRules = []map[string]any{
			{"source_type": "manual", "project_id": "proj", "knowledge_domain": "delivery", "owner": "key:key_owner", "level": float64(4), "reason": "signed SOP"},
			{"source_type": "rag", "project_id": "proj", "knowledge_domain": "delivery", "level": float64(2), "reason": "trusted import"},
			{"source_document_id": "doc_contract", "level": float64(5), "reason": "signed contract"},
			{"source_type": "legacy-rule-only", "level": float64(1)},
		}
	})

	// Propose persists the matching rule's level/reason on the stored row.
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Deployment approvals", Summary: "Deployment checklist requires two approvals before release.",
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual", Confidence: 0.99,
		Evidence: testProposalEvidence(),
	}, "key_owner", acl)
	if err != nil {
		t.Fatalf("ProposeKnowledge: %v", err)
	}
	if res.Status != "active" {
		t.Fatalf("proposal status = %q, want active", res.Status)
	}
	k, err := st.GetKnowledge(ctx, res.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if k.AuthorityLevel != 4 || k.AuthorityReason != "signed SOP" {
		t.Fatalf("propose authority = (%d,%q), want (4,signed SOP)", k.AuthorityLevel, k.AuthorityReason)
	}
	if k.ConflictState != "none" {
		t.Fatalf("propose conflict_state = %q, want none", k.ConflictState)
	}

	// Manual edit keeps the evaluated authority persisted (traceable).
	edited, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{
		Title: "Deployment approvals v2", Summary: "Deployment checklist requires two approvals and a sign-off before release.",
		ProjectID: "proj", KnowledgeDomain: "delivery",
	}, "admin")
	if err != nil {
		t.Fatalf("EditKnowledge: %v", err)
	}
	if edited.AuthorityLevel != 4 || edited.AuthorityReason != "signed SOP" {
		t.Fatalf("edit authority = (%d,%q), want (4,signed SOP)", edited.AuthorityLevel, edited.AuthorityReason)
	}
	reloaded, _ := st.GetKnowledge(ctx, k.ID)
	if reloaded.AuthorityLevel != 4 || reloaded.AuthorityReason != "signed SOP" {
		t.Fatalf("edit did not persist authority: %+v", reloaded)
	}

	// Rule selectors: source_document_id, source_type legacy, owner mismatch.
	cases := []struct {
		name      string
		k         domain.Knowledge
		wantLevel int
		wantRes   string
	}{
		{"source_document_id", domain.Knowledge{SourceType: "x", SourceDocumentID: "doc_contract"}, 5, "signed contract"},
		{"legacy source_type only", domain.Knowledge{SourceType: "legacy-rule-only"}, 1, "authority_rule[3]"},
		{"owner mismatch", domain.Knowledge{SourceType: "manual", ProjectID: "proj", KnowledgeDomain: "delivery", Owner: "key:someone"}, 0, ""},
		{"domain mismatch", domain.Knowledge{SourceType: "manual", ProjectID: "proj", KnowledgeDomain: "other", Owner: "key:key_owner"}, 0, ""},
	}
	for _, tc := range cases {
		level, reason := s.evaluateAuthority(ctx, tc.k)
		if level != tc.wantLevel || reason != tc.wantRes {
			t.Fatalf("%s: authority = (%d,%q), want (%d,%q)", tc.name, level, reason, tc.wantLevel, tc.wantRes)
		}
	}

	// Import stays a trusted direct path: no conflict/dedupe gate, but the
	// evaluated authority level/reason is persisted.
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename:  "trusted-policy.txt",
		Data:      []byte("Trusted import policy: release approvals require a deployment checklist and two reviewers."),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:owner",
	})
	if err != nil {
		t.Fatalf("StartSourceImport: %v", err)
	}
	waitFor(t, "trusted import ready", func() bool {
		j, e := st.GetImportJob(ctx, job.ID)
		return e == nil && (j.Status == "ready" || j.Status == "failed")
	})
	j, _ := st.GetImportJob(ctx, job.ID)
	if j.Status != "ready" {
		t.Fatalf("import failed: %s", j.ErrorMessage)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var imported *domain.Knowledge
	for i := range all {
		if all[i].SourceDocumentID == doc.ID {
			imported = &all[i]
		}
	}
	if imported == nil {
		t.Fatal("imported knowledge not found")
	}
	if imported.Status != "active" {
		t.Fatalf("imported status = %q, want active (trusted direct path)", imported.Status)
	}
	if imported.AuthorityLevel != 2 || imported.AuthorityReason != "trusted import" {
		t.Fatalf("import authority = (%d,%q), want (2,trusted import)", imported.AuthorityLevel, imported.AuthorityReason)
	}
	if conflicts, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(conflicts) != 0 {
		t.Fatalf("trusted import must not run conflict detection, got %+v", conflicts)
	}
}

func TestR03ClaimConflictDetectedWithoutVectors(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// Neither side has a chunk or embedding: the rule path alone must detect.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_exist_claim", Title: "Deploy SLA", Summary: "Deployment SLA is five days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "deploy_sla", ClaimValue: "5 days",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_cand_claim", Title: "Deploy SLA update", Summary: "Deployment SLA is six days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "deploy_sla", ClaimValue: "6 days",
	}, false, false)

	open, rejected, err := s.DetectConflicts(ctx, cand, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	if rejected {
		t.Fatal("rule contradiction without LLM must not reject automatically")
	}
	if open != 1 {
		t.Fatalf("open conflicts = %d, want 1", open)
	}
	c := r03OpenConflict(t, s, st, cand.ID)
	if c.DetectedBy != "rule" || c.OtherKnowledgeID != "k_exist_claim" {
		t.Fatalf("conflict wrong: %+v", c)
	}
	if !strings.Contains(c.Reason, "deploy_sla") {
		t.Fatalf("conflict reason missing claim key: %q", c.Reason)
	}
	if c.DecisionTicketID == "" {
		t.Fatal("open conflict missing decision ticket")
	}
	gotCand, _ := st.GetKnowledge(ctx, cand.ID)
	gotExist, _ := st.GetKnowledge(ctx, "k_exist_claim")
	if gotCand.ConflictState != "open" || gotExist.ConflictState != "open" {
		t.Fatalf("conflict states = cand:%q exist:%q, want open/open", gotCand.ConflictState, gotExist.ConflictState)
	}

	// End-to-end propose: an auto-publishable candidate that contradicts an
	// existing claim without a vector is held provisional with Next=conflict.
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Deploy SLA seven days", Summary: "Deployment SLA for production is seven days after review.",
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual", Confidence: 0.99,
		ClaimKey: "deploy_sla", ClaimValue: "7 days",
		Evidence: testProposalEvidence(),
	}, "key_prop", acl)
	if err != nil {
		t.Fatalf("ProposeKnowledge: %v", err)
	}
	if res.Status != "provisional" || res.Next != "conflict" {
		t.Fatalf("proposal result = %+v, want provisional/conflict", res)
	}
	propConflict := r03OpenConflict(t, s, st, res.KnowledgeID)
	if propConflict.DetectedBy != "rule" || propConflict.OtherKnowledgeID != "k_exist_claim" {
		t.Fatalf("propose conflict wrong: %+v", propConflict)
	}
}

func TestR03ClaimNormalizationAndSameValueIsNotConflict(t *testing.T) {
	cases := []struct {
		name      string
		a, b      string
		wantEqual bool
	}{
		{"numeric equal", "5", "5.0", true},
		{"numeric diff", "5", "6", false},
		{"unit plural equal", "5 days", "5 day", true},
		{"unit conversion time", "120 hours", "5 days", true},
		{"unit conversion ms", "100 ms", "0.1 s", true},
		{"unit mismatch", "5 hours", "5 days", false},
		{"date slash equal", "2026-01-02", "2026/1/2", true},
		{"date month name equal", "Jan 2, 2026", "2026-01-02", true},
		{"date diff", "2026-01-02", "2026-01-03", false},
		{"negation differs", "required", "not required", false},
		{"negation synonym", "disabled", "not enabled", true},
		{"negation chinese", "启用", "未启用", false},
		{"bool spelling", "yes", "true", true},
		{"text case", "US-East", "us-east", true},
	}
	for _, tc := range cases {
		na, nb := normalizeClaimValue(tc.a), normalizeClaimValue(tc.b)
		if (na == nb) != tc.wantEqual {
			t.Fatalf("%s: normalize(%q)=%q normalize(%q)=%q, wantEqual=%v", tc.name, tc.a, na, tc.b, nb, tc.wantEqual)
		}
	}
	// claimsConflict pairs the normalization with the same non-empty key rule.
	if hit, contradiction := claimsConflict("sla", "5 days", "", "5 days"); hit || contradiction {
		t.Fatalf("empty claim key must not hit: hit=%v contradiction=%v", hit, contradiction)
	}
	if hit, contradiction := claimsConflict("sla", "5 days", "SLA", "120 hours"); !hit || contradiction {
		t.Fatalf("same key+normalized value must not contradict: hit=%v contradiction=%v", hit, contradiction)
	}
	if hit, contradiction := claimsConflict("sla", "required", "sla", "not required"); !hit || !contradiction {
		t.Fatalf("same key+negated value must contradict: hit=%v contradiction=%v", hit, contradiction)
	}

	ctx := context.Background()
	s, st, acl := testService(t)
	// Same claim key and equal normalized value: not a conflict even when the
	// summaries are identical (embedding similarity 1.0).
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_same_val_exist", Title: "Primary region", Summary: "The primary region is us-east.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "region", ClaimValue: "us-east",
	}, true, true)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_same_val_cand", Title: "Primary region", Summary: "The primary region is us-east.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "region", ClaimValue: "US-East",
	}, true, true)
	vec := s.Embedder.Embed(cand.Summary)
	if open, rejected, err := s.DetectConflicts(ctx, cand, vec, "test"); err != nil || open != 0 || rejected {
		t.Fatalf("same claim value: open=%d rejected=%v err=%v, want 0 false nil", open, rejected, err)
	}

	// A different claim key falls back to the embedding path.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_other_key_exist", Title: "Backup region", Summary: "The backup region is eu-west.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "backup_region", ClaimValue: "eu-west",
	}, true, true)
	cand2 := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_other_key_cand", Title: "Backup region", Summary: "The backup region is eu-west.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "failover_region", ClaimValue: "eu-west",
	}, true, true)
	open, _, err := s.DetectConflicts(ctx, cand2, s.Embedder.Embed(cand2.Summary), "test")
	if err != nil || open != 1 {
		t.Fatalf("embedding fallback: open=%d err=%v, want 1", open, err)
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	var found bool
	for _, c := range conflicts {
		if c.KnowledgeID == cand2.ID {
			found = true
			if c.DetectedBy != "rule" || !strings.Contains(c.Reason, "semantically similar") {
				t.Fatalf("embedding conflict wrong: %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("embedding fallback conflict missing: %+v", conflicts)
	}
}

func TestR03ConflictScopeCrossProjectACLDomainAndSourceDoc(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	acl2, err := st.CreateACL(ctx, "r03-scope-acl2", "")
	if err != nil {
		t.Fatal(err)
	}

	// Same ACL + same domain, cross-project: still in scope.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_xproj_exist", Title: "Cross project fact", Summary: "Cross project rollout window is one day.",
		ProjectID: "other", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "rollout_window", ClaimValue: "1 day",
	}, false, false)
	crossProj := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_xproj_cand", Title: "Cross project candidate", Summary: "Cross project rollout window is two days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "rollout_window", ClaimValue: "2 days",
	}, false, false)
	if open, _, err := s.DetectConflicts(ctx, crossProj, nil, "test"); err != nil || open != 1 {
		t.Fatalf("cross-project same ACL/domain: open=%d err=%v, want 1", open, err)
	}

	// Same domain + project but different ACL: out of scope.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_acl_exist", Title: "Other ACL fact", Summary: "Other ACL fact value is one.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl2.ID, Status: "active",
		ClaimKey: "acl_fact", ClaimValue: "1",
	}, false, false)
	crossACL := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_acl_cand", Title: "ACL candidate", Summary: "ACL candidate fact value is two.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "acl_fact", ClaimValue: "2",
	}, false, false)
	if open, _, err := s.DetectConflicts(ctx, crossACL, nil, "test"); err != nil || open != 0 {
		t.Fatalf("cross-ACL: open=%d err=%v, want 0", open, err)
	}

	// Same ACL + project but different knowledge_domain: out of scope.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_domain_exist", Title: "Other domain fact", Summary: "Other domain fact value is one.",
		ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active",
		ClaimKey: "domain_fact", ClaimValue: "1",
	}, false, false)
	crossDomain := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_domain_cand", Title: "Domain candidate", Summary: "Domain candidate fact value is two.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "domain_fact", ClaimValue: "2",
	}, false, false)
	if open, _, err := s.DetectConflicts(ctx, crossDomain, nil, "test"); err != nil || open != 0 {
		t.Fatalf("cross-domain: open=%d err=%v, want 0", open, err)
	}

	// Pages from the same source document are never compared against each other,
	// even when they carry contradictory claims or identical summaries.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_doc_exist", Title: "Doc page 1", Summary: "Document page one states the policy window is one day.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		SourceDocumentID: "doc_shared_r03", ClaimKey: "doc_policy", ClaimValue: "1 day",
	}, false, false)
	sameDoc := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_doc_cand", Title: "Doc page 2", Summary: "Document page two states the policy window is two days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		SourceDocumentID: "doc_shared_r03", ClaimKey: "doc_policy", ClaimValue: "2 days",
	}, false, false)
	if open, _, err := s.DetectConflicts(ctx, sameDoc, nil, "test"); err != nil || open != 0 {
		t.Fatalf("same source document page comparison: open=%d err=%v, want 0", open, err)
	}
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_doc_sim_exist", Title: "Similar doc page 1", Summary: "Identical doc page text about release checklist.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		SourceDocumentID: "doc_shared_sim",
	}, true, true)
	sameDocSim := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_scope_doc_sim_cand", Title: "Similar doc page 2", Summary: "Identical doc page text about release checklist.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		SourceDocumentID: "doc_shared_sim",
	}, true, true)
	if open, _, err := s.DetectConflicts(ctx, sameDocSim, s.Embedder.Embed(sameDocSim.Summary), "test"); err != nil || open != 0 {
		t.Fatalf("same source document similarity: open=%d err=%v, want 0", open, err)
	}
}

func TestR03ResolveMergeWithContent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	existing := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_merge_exist", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "deploy_sla", ClaimValue: "5 days",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_merge_cand", Title: "Deploy SLA update", Summary: "Deploy SLA is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "deploy_sla", ClaimValue: "6 days",
	}, true, true)
	fake.markIndexed(existing.ID)
	if s.Wiki != nil {
		if err := s.writeWiki(ctx, existing); err != nil {
			t.Fatalf("seed existing wiki: %v", err)
		}
	}
	open, _, err := s.DetectConflicts(ctx, cand, s.Embedder.Embed(cand.Summary), "test")
	if err != nil || open != 1 {
		t.Fatalf("DetectConflicts = %d, %v; want 1", open, err)
	}
	c := r03OpenConflict(t, s, st, cand.ID)
	merged := "Deployment SLA is 6 days after approval; emergency releases remain 5 days."
	resolved, err := s.ResolveConflictWithContent(ctx, c.ID, "merge", "combine both facts", merged, "admin")
	if err != nil {
		t.Fatalf("ResolveConflictWithContent: %v", err)
	}
	if resolved.Status != "resolved" || resolved.Resolution != "merge" || resolved.ResolvedBy != "admin" {
		t.Fatalf("resolved conflict = %+v", resolved)
	}
	gotCand, _ := st.GetKnowledge(ctx, cand.ID)
	if gotCand.Status != "active" || gotCand.Summary != merged || gotCand.Version != 2 || gotCand.ConflictState != "resolved" || gotCand.SupersededBy != "" {
		t.Fatalf("merged candidate wrong: %+v", gotCand)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, cand.ID)
	if err != nil || len(chunks) != 1 {
		t.Fatalf("merged chunks = %d err=%v", len(chunks), err)
	}
	if chunks[0].Content != merged || len(chunks[0].Embedding) == 0 || chunks[0].ContentHash != sha256Hex([]byte(merged)) {
		t.Fatalf("merged chunk 0 not rebuilt: %+v", chunks[0])
	}
	versions, err := st.ListKnowledgeVersions(ctx, cand.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("version chain = %d err=%v, want 2", len(versions), err)
	}
	if versions[0].Version != 1 || versions[0].Summary != "Deploy SLA is 6 days." {
		t.Fatalf("old version not preserved: %+v", versions[0])
	}
	if versions[1].Version != 2 || versions[1].Summary != merged {
		t.Fatalf("new version wrong: %+v", versions[1])
	}
	gotOther, _ := st.GetKnowledge(ctx, existing.ID)
	if gotOther.Status != "superseded" || gotOther.SupersededBy != cand.ID || gotOther.ConflictState != "resolved" {
		t.Fatalf("superseded other wrong: %+v", gotOther)
	}
	if fake.has(existing.ID) {
		t.Fatal("superseded knowledge still in search index")
	}
	if !fake.has(cand.ID) {
		t.Fatal("merged candidate not indexed")
	}
	foundMerged := false
	for _, ch := range fake.chunks() {
		if ch.KnowledgeID == cand.ID && ch.Text == merged {
			foundMerged = true
		}
	}
	if !foundMerged {
		t.Fatalf("index did not receive rebuilt merged chunk: %+v", fake.chunks())
	}
	if s.Wiki != nil {
		content, _, err := s.Wiki.Read(cand.NodeID)
		if err != nil || !strings.Contains(content, merged) {
			t.Fatalf("merged candidate wiki = %q err=%v", content, err)
		}
		if _, _, err := s.Wiki.Read(existing.NodeID); err == nil {
			t.Fatal("superseded knowledge still present in wiki")
		}
	}
	if c.DecisionTicketID != "" {
		tk, err := st.GetDecisionTicket(ctx, c.DecisionTicketID)
		if err != nil || tk.Status != "approved" {
			t.Fatalf("conflict ticket = %+v err=%v, want approved", tk, err)
		}
	}
}

func TestR03ResolveMergeWithoutContentCombinesSummaries(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	existingSummary := "Existing deploy rule: releases happen on Tuesday."
	candSummary := "Candidate deploy rule: releases happen on Thursday."
	existing := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_merge2_exist", Title: "Deploy day", Summary: existingSummary,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "deploy_day", ClaimValue: "Tuesday",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_merge2_cand", Title: "Deploy day update", Summary: candSummary,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "deploy_day", ClaimValue: "Thursday",
	}, true, true)
	if open, _, err := s.DetectConflicts(ctx, cand, s.Embedder.Embed(cand.Summary), "test"); err != nil || open != 1 {
		t.Fatalf("DetectConflicts = %d, %v; want 1", open, err)
	}
	c := r03OpenConflict(t, s, st, cand.ID)
	if _, err := s.ResolveConflict(ctx, c.ID, "merge", "", "admin"); err != nil {
		t.Fatalf("ResolveConflict merge: %v", err)
	}
	want := candSummary + "\n\n" + existingSummary
	gotCand, _ := st.GetKnowledge(ctx, cand.ID)
	if gotCand.Summary != want {
		t.Fatalf("fallback merge summary = %q, want %q", gotCand.Summary, want)
	}
	chunks, _ := st.GetKnowledgeChunks(ctx, cand.ID)
	if len(chunks) == 0 || chunks[0].Content != want {
		t.Fatalf("fallback merge chunk = %+v, want %q", chunks, want)
	}
	gotOther, _ := st.GetKnowledge(ctx, existing.ID)
	if gotOther.Status != "superseded" || gotOther.SupersededBy != cand.ID || gotOther.ConflictState != "resolved" {
		t.Fatalf("fallback merge other = %+v", gotOther)
	}
}

func TestR03ResolveKeepStatesAndSupersededBy(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	r03SetGovConfig(t, s, func(c *GovernanceConfig) {
		c.LLMConflictResolution = false
		c.ConflictSimilarity = 0.99
		c.DedupThreshold = 0.99
	})

	// keep_new: candidate becomes active, other is superseded_by candidate.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_kn_exist", Title: "Old fact", Summary: "Old deploy window is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "keepnew_key", ClaimValue: "5 days",
	}, false, false)
	candNew := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_kn_cand", Title: "New fact", Summary: "New deploy window is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "keepnew_key", ClaimValue: "6 days",
	}, true, true)
	if open, _, err := s.DetectConflicts(ctx, candNew, s.Embedder.Embed(candNew.Summary), "test"); err != nil || open != 1 {
		t.Fatalf("keep_new setup: open=%d err=%v", open, err)
	}
	cNew := r03OpenConflict(t, s, st, candNew.ID)
	if _, err := s.ResolveConflict(ctx, cNew.ID, "keep_new", "new wins", "admin"); err != nil {
		t.Fatalf("resolve keep_new: %v", err)
	}
	gotCand, _ := st.GetKnowledge(ctx, candNew.ID)
	gotOther, _ := st.GetKnowledge(ctx, "k_kn_exist")
	if gotCand.Status != "active" || gotCand.ConflictState != "resolved" {
		t.Fatalf("keep_new candidate = %+v", gotCand)
	}
	if gotOther.Status != "superseded" || gotOther.SupersededBy != candNew.ID || gotOther.ConflictState != "resolved" {
		t.Fatalf("keep_new other = %+v", gotOther)
	}

	// keep_old: candidate rejected, other remains active and is not superseded.
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_ko_exist", Title: "Old fact", Summary: "Old backup window is 2 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "keepold_key", ClaimValue: "2 days",
	}, false, false)
	candOld := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_ko_cand", Title: "New fact", Summary: "New backup window is 3 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "keepold_key", ClaimValue: "3 days",
	}, true, true)
	if open, _, err := s.DetectConflicts(ctx, candOld, s.Embedder.Embed(candOld.Summary), "test"); err != nil || open != 1 {
		t.Fatalf("keep_old setup: open=%d err=%v", open, err)
	}
	cOld := r03OpenConflict(t, s, st, candOld.ID)
	if _, err := s.ResolveConflict(ctx, cOld.ID, "keep_old", "old wins", "admin"); err != nil {
		t.Fatalf("resolve keep_old: %v", err)
	}
	gotCand, _ = st.GetKnowledge(ctx, candOld.ID)
	gotOther, _ = st.GetKnowledge(ctx, "k_ko_exist")
	if gotCand.Status != "rejected" || gotCand.ConflictState != "resolved" {
		t.Fatalf("keep_old candidate = %+v", gotCand)
	}
	if gotOther.Status != "active" || gotOther.SupersededBy != "" || gotOther.ConflictState != "resolved" {
		t.Fatalf("keep_old other = %+v", gotOther)
	}
}

func TestR03LLMRuleContradictionResolvesWithMergeContent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	g := &governanceLLM{conflictReply: `{"conflict":true,"resolution":"merge","confidence":0.95,"reason":"both rules can be merged","merge_content":"Merged policy: deploy with checklist and two approvals."}`}
	s.LLM = llm.NewClient(llm.Config{APIBase: newGovernanceLLM(t, g).URL})
	r03SetGovConfig(t, s, func(c *GovernanceConfig) {
		c.LLMConflictResolution = true
		c.LLMConflictMinConfidence = 0.7
		c.ConflictSimilarity = 0.99
		c.DedupThreshold = 0.99
	})
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_llm_exist", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "llm_sla", ClaimValue: "5 days", AuthorityLevel: 4, AuthorityReason: "sop",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_llm_cand", Title: "Deploy SLA update", Summary: "Deploy SLA is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "llm_sla", ClaimValue: "6 days",
	}, true, true)
	open, rejected, err := s.DetectConflicts(ctx, cand, s.Embedder.Embed(cand.Summary), "test")
	if err != nil {
		t.Fatal(err)
	}
	if open != 0 || rejected {
		t.Fatalf("LLM merge resolution: open=%d rejected=%v, want 0 false", open, rejected)
	}
	if g.callCount("conflict") != 1 {
		t.Fatalf("conflict LLM calls = %d, want 1", g.callCount("conflict"))
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, nil, 50)
	if len(conflicts) != 1 || conflicts[0].Status != "resolved" || conflicts[0].Resolution != "merge" || conflicts[0].DetectedBy != "rule" || conflicts[0].ResolvedBy != "llm" {
		t.Fatalf("LLM-resolved conflict = %+v", conflicts)
	}
	if !auditHas(t, st, "conflict_llm_resolved", conflicts[0].ID) {
		t.Fatal("missing conflict_llm_resolved audit")
	}
	gotCand, _ := st.GetKnowledge(ctx, cand.ID)
	wantMerged := "Merged policy: deploy with checklist and two approvals."
	if gotCand.Summary != wantMerged || gotCand.Version != 2 || gotCand.ConflictState != "resolved" {
		t.Fatalf("LLM merged candidate = %+v", gotCand)
	}
	chunks, _ := st.GetKnowledgeChunks(ctx, cand.ID)
	if len(chunks) == 0 || chunks[0].Content != wantMerged {
		t.Fatalf("LLM merged chunk = %+v", chunks)
	}
	gotOther, _ := st.GetKnowledge(ctx, "k_llm_exist")
	if gotOther.Status != "superseded" || gotOther.SupersededBy != cand.ID || gotOther.ConflictState != "resolved" {
		t.Fatalf("LLM merge other = %+v", gotOther)
	}
	if fake.has("k_llm_exist") {
		t.Fatal("LLM merge did not remove superseded item from index")
	}
}

func TestR03LLMCannotVetoRuleContradiction(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	g := &governanceLLM{conflictReply: `{"conflict":false,"resolution":"dismiss","confidence":0.99,"reason":"not a conflict"}`}
	s.LLM = llm.NewClient(llm.Config{APIBase: newGovernanceLLM(t, g).URL})
	r03SetGovConfig(t, s, func(c *GovernanceConfig) {
		c.LLMConflictResolution = true
		c.LLMConflictMinConfidence = 0.7
		c.ConflictSimilarity = 0.99
		c.DedupThreshold = 0.99
	})
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_veto_exist", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "veto_sla", ClaimValue: "5 days",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_veto_cand", Title: "Deploy SLA update", Summary: "Deploy SLA is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "veto_sla", ClaimValue: "6 days",
	}, false, false)
	open, rejected, err := s.DetectConflicts(ctx, cand, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	if open != 1 || rejected {
		t.Fatalf("rule contradiction after LLM veto: open=%d rejected=%v, want 1 false", open, rejected)
	}
	c := r03OpenConflict(t, s, st, cand.ID)
	if c.DetectedBy != "rule" || c.Status != "open" || c.Resolution != "" {
		t.Fatalf("rule conflict wrong: %+v", c)
	}
	// LLM was consulted for resolution but could not override detection.
	if g.callCount("conflict") != 1 {
		t.Fatalf("conflict LLM calls = %d, want 1", g.callCount("conflict"))
	}
	if conflicts, _ := st.ListKnowledgeConflicts(ctx, []string{"resolved"}, 50); len(conflicts) != 0 {
		t.Fatalf("LLM veto created resolved conflict: %+v", conflicts)
	}
}

func TestR03RecheckDemotesRemovesIndexWikiAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_recheck_exist", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "recheck_sla", ClaimValue: "5 days",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_recheck_cand", Title: "Deploy SLA update", Summary: "Deploy SLA is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "recheck_sla", ClaimValue: "6 days",
	}, true, true)
	fake.markIndexed(cand.ID)
	if s.Wiki != nil {
		if err := s.writeWiki(ctx, cand); err != nil {
			t.Fatalf("seed candidate wiki: %v", err)
		}
	}

	res, err := s.RecheckKnowledgeConflicts(ctx, cand.ID, "admin")
	if err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if res.OpenConflicts != 1 || res.Rejected || res.Status != "provisional" || res.ConflictState != "open" {
		t.Fatalf("recheck result = %+v", res)
	}
	got, _ := st.GetKnowledge(ctx, cand.ID)
	if got.Status != "provisional" || got.ConflictState != "open" {
		t.Fatalf("rechecked candidate = %+v", got)
	}
	if fake.has(cand.ID) {
		t.Fatal("rechecked conflicting candidate still in index")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(cand.NodeID); err == nil {
			t.Fatal("rechecked conflicting candidate still in wiki")
		}
	}
	c := r03OpenConflict(t, s, st, cand.ID)
	if c.DetectedBy != "rule" || c.DecisionTicketID == "" {
		t.Fatalf("recheck conflict wrong: %+v", c)
	}
	if n := countTicketsFor(t, st, "open", cand.ID, "conflict"); n != 1 {
		t.Fatalf("open conflict tickets = %d, want 1", n)
	}
	if !auditHas(t, st, "knowledge_conflict_recheck", cand.ID) {
		t.Fatal("missing knowledge_conflict_recheck audit")
	}

	// Re-running recheck is idempotent: same counts, no duplicate rows/tickets.
	res2, err := s.RecheckKnowledgeConflicts(ctx, cand.ID, "admin")
	if err != nil {
		t.Fatalf("second recheck: %v", err)
	}
	if res2.OpenConflicts != 1 || res2.Status != "provisional" || res2.ConflictState != "open" {
		t.Fatalf("second recheck result = %+v", res2)
	}
	if all, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(all) != 1 {
		t.Fatalf("conflict rows after recheck rerun = %d, want 1", len(all))
	}
	if n := countTicketsFor(t, st, "open", cand.ID, "conflict"); n != 1 {
		t.Fatalf("open conflict tickets after rerun = %d, want 1", n)
	}

	// A clean recheck leaves status/index untouched and reports zero conflicts.
	clean := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_recheck_clean", Title: "Clean fact", Summary: "A fact with no conflicting peer exists.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "clean_key", ClaimValue: "unique",
	}, true, true)
	fake.markIndexed(clean.ID)
	cleanRes, err := s.RecheckKnowledgeConflicts(ctx, clean.ID, "admin")
	if err != nil || cleanRes.OpenConflicts != 0 || cleanRes.Status != "active" || !fake.has(clean.ID) {
		t.Fatalf("clean recheck = %+v err=%v indexed=%v", cleanRes, err, fake.has(clean.ID))
	}
}

func TestR03RecheckOtherSideReusesOpenConflict(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_other_side_exist", Title: "Existing fact", Summary: "Existing fact value is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active",
		ClaimKey: "other_side_key", ClaimValue: "5 days",
	}, false, false)
	cand := seedR03Knowledge(t, s, domain.Knowledge{
		ID: "k_other_side_cand", Title: "Candidate fact", Summary: "Candidate fact value is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional",
		ClaimKey: "other_side_key", ClaimValue: "6 days",
	}, false, false)
	if open, _, err := s.DetectConflicts(ctx, cand, nil, "test"); err != nil || open != 1 {
		t.Fatalf("setup conflict: open=%d err=%v", open, err)
	}
	// Re-checking the existing side must reuse the already open pair/ticket and
	// must not create a reversed duplicate conflict or an extra ticket.
	res, err := s.RecheckKnowledgeConflicts(ctx, "k_other_side_exist", "admin")
	if err != nil {
		t.Fatalf("recheck other side: %v", err)
	}
	if res.OpenConflicts != 1 || res.Status != "provisional" || res.ConflictState != "open" {
		t.Fatalf("other-side recheck = %+v", res)
	}
	if all, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(all) != 1 {
		t.Fatalf("conflict rows = %d, want 1 (no reversed duplicate)", len(all))
	}
	if n := countTicketsFor(t, st, "open", cand.ID, "conflict"); n != 1 {
		t.Fatalf("candidate tickets = %d, want 1", n)
	}
	if n := countTicketsFor(t, st, "open", "k_other_side_exist", "conflict"); n != 0 {
		t.Fatalf("existing side got duplicate ticket: %d", n)
	}
}
