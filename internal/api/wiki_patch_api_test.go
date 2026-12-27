package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func apiSeedWikiKnowledge(t *testing.T, st *store.Store, k domain.Knowledge, evidence []domain.Evidence) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	if k.NodeID == "" {
		k.NodeID = k.ID
	}
	if k.Status == "" {
		k.Status = "active"
	}
	if k.Confidence == 0 {
		k.Confidence = 0.9
	}
	if k.SourceType == "" {
		k.SourceType = "manual"
	}
	if k.Version == 0 {
		k.Version = 1
	}
	if k.CreatedAt == "" {
		k.CreatedAt = now
	}
	if k.UpdatedAt == "" {
		k.UpdatedAt = k.CreatedAt
	}
	chunk := domain.KnowledgeChunk{ID: k.ID + "_chunk0", KnowledgeID: k.ID, ChunkIndex: 0, Content: k.Summary, ContentHash: "hash-" + k.ID, ACLPolicyID: k.ACLPolicyID}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{chunk}, evidence, "api-test"); err != nil {
		t.Fatalf("seed API knowledge %s: %v", k.ID, err)
	}
	return k
}

func apiWriteWiki(t *testing.T, f *aclIsolationFixture, nodeID, content string) string {
	t.Helper()
	if f.srv.Svc.Wiki == nil {
		t.Fatal("wiki store not initialised")
	}
	hash, err := f.srv.Svc.Wiki.Write(nodeID, content, map[string]string{"node_id": nodeID})
	if err != nil {
		t.Fatalf("write wiki %s: %v", nodeID, err)
	}
	return hash
}

func apiDecodeImpact(t *testing.T, body []byte) service.WikiImpact {
	t.Helper()
	var out service.WikiImpact
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode impact: %v (%s)", err, body)
	}
	return out
}

func apiHasAudit(t *testing.T, st *store.Store, action, resourceID string) bool {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == action && (resourceID == "" || e.ResourceID == resourceID) {
			return true
		}
	}
	return false
}

func TestWikiImpactAPIAndScopes(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()
	a := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{
		ID: "k_api_a", Title: "API target", Summary: "api target summary",
		ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclA,
		SourceDocumentID: "doc-api-shared",
	}, nil)
	b := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{
		ID: "k_api_b", Title: "API peer", Summary: "api peer summary",
		ProjectID: "proj-other", KnowledgeDomain: "other", ACLPolicyID: f.aclA,
		SourceDocumentID: "doc-api-shared",
	}, nil)
	other := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{
		ID: "k_api_other_acl", Title: "Other ACL page", Summary: "other acl summary",
		ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclB,
		SourceDocumentID: "doc-api-shared",
	}, nil)

	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/wiki/impact?knowledge_id="+a.ID, f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET impact = %d: %s", resp.StatusCode, body)
	}
	impact := apiDecodeImpact(t, body)
	if impact.Target.NodeID != a.NodeID || !strings.Contains(strings.Join(impact.Target.Reasons, " "), "knowledge node") {
		t.Fatalf("unexpected impact target: %+v", impact.Target)
	}
	if len(impact.AffectedNodeIDs) != 1 || impact.AffectedNodeIDs[0] != b.ID {
		t.Fatalf("affected nodes = %v, want [%s]; items=%+v", impact.AffectedNodeIDs, b.ID, impact.Affected)
	}
	if len(impact.Affected) != 1 || !strings.Contains(strings.Join(impact.Affected[0].Reasons, " "), "doc-api-shared") {
		t.Fatalf("shared source doc reason missing: %+v", impact.Affected)
	}
	for _, it := range impact.Affected {
		if it.NodeID == other.ID {
			t.Fatalf("cross-ACL node leaked into API impact: %+v", it)
		}
	}

	// POST form supports single and multiple ids.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/impact", f.adminKey, map[string]any{"knowledge_id": a.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST impact = %d: %s", resp.StatusCode, body)
	}
	if got := apiDecodeImpact(t, body); len(got.AffectedNodeIDs) != 1 || got.AffectedNodeIDs[0] != b.ID {
		t.Fatalf("POST impact affected = %v", got.AffectedNodeIDs)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/impact", f.adminKey, map[string]any{"knowledge_ids": []string{a.ID, b.ID}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST multi impact = %d: %s", resp.StatusCode, body)
	}
	var multi struct {
		Items []service.WikiImpact `json:"items"`
		Total int                  `json:"total"`
	}
	if err := json.Unmarshal(body, &multi); err != nil || multi.Total != 2 || len(multi.Items) != 2 {
		t.Fatalf("multi impact response = %+v err=%v body=%s", multi, err, body)
	}

	// Missing knowledge -> 404; missing parameter -> 400.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/wiki/impact?knowledge_id=k_missing", f.adminKey, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing knowledge impact = %d: %s, want 404", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/wiki/impact", f.adminKey, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing knowledge_id impact = %d: %s, want 400", resp.StatusCode, body)
	}

	// Scope gates: impact is knowledge:read; generate is publish OR maintain.
	readKey := createScopedAdminKey(t, f, "wiki-impact-read", []string{"knowledge:read"})
	publishKey := createScopedAdminKey(t, f, "wiki-impact-publish", []string{"knowledge:publish"})
	maintKey := createScopedAdminKey(t, f, "wiki-impact-maint", []string{"system:maintain"})
	narrowKey := createScopedAdminKey(t, f, "wiki-impact-narrow", []string{"search_knowledge"})

	check := func(label, method, path, token string, body any, want int) []byte {
		t.Helper()
		resp, out := adminScopedRequest(t, http.DefaultClient, method, f.ts.URL+path, token, body)
		if resp.StatusCode != want {
			t.Fatalf("%s: %s %s = %d, want %d: %s", label, method, path, resp.StatusCode, want, out)
		}
		return out
	}
	check("read key impact", "GET", "/api/admin/wiki/impact?knowledge_id="+a.ID, readKey, nil, http.StatusOK)
	check("publish key impact denied", "GET", "/api/admin/wiki/impact?knowledge_id="+a.ID, publishKey, nil, http.StatusForbidden)
	check("maintain key impact denied", "GET", "/api/admin/wiki/impact?knowledge_id="+a.ID, maintKey, nil, http.StatusForbidden)
	check("narrow key impact denied", "GET", "/api/admin/wiki/impact?knowledge_id="+a.ID, narrowKey, nil, http.StatusForbidden)

	// generate accepts either publish or maintain scope.
	genBody := map[string]any{"knowledge_id": a.ID, "patch_type": "Update"}
	genByPublish := check("publish key generate", "POST", "/api/admin/wiki/patches/generate", publishKey, genBody, http.StatusOK)
	genByMaint := check("maintain key generate", "POST", "/api/admin/wiki/patches/generate", maintKey, genBody, http.StatusOK)
	check("read key generate denied", "POST", "/api/admin/wiki/patches/generate", readKey, genBody, http.StatusForbidden)
	check("narrow key generate denied", "POST", "/api/admin/wiki/patches/generate", narrowKey, genBody, http.StatusForbidden)

	var genDraft struct {
		ID        string           `json:"id"`
		Status    string           `json:"status"`
		PatchType string           `json:"patch_type"`
		PatchID   string           `json:"patch_id"`
		Draft     domain.WikiDraft `json:"draft"`
	}
	if err := json.Unmarshal(genByMaint, &genDraft); err != nil {
		t.Fatalf("decode generate response: %v (%s)", err, genByMaint)
	}
	if genDraft.ID == "" || genDraft.PatchID != genDraft.ID || genDraft.Draft.ID != genDraft.ID || genDraft.Status != "hold" {
		t.Fatalf("generate response envelope = %+v", genDraft)
	}
	_ = genByPublish
	_ = ctx

	// Draft detail is knowledge:read; publish-only key is denied.
	check("read key draft detail", "GET", "/api/admin/wiki/drafts/"+genDraft.ID, readKey, nil, http.StatusOK)
	check("publish key draft detail denied", "GET", "/api/admin/wiki/drafts/"+genDraft.ID, publishKey, nil, http.StatusForbidden)
	check("maintain key draft detail denied", "GET", "/api/admin/wiki/drafts/"+genDraft.ID, maintKey, nil, http.StatusForbidden)

	// Reject requires publish scope.
	check("read key reject denied", "POST", "/api/admin/wiki/drafts/"+genDraft.ID+"/reject", readKey, map[string]any{}, http.StatusForbidden)
	check("maint key reject denied", "POST", "/api/admin/wiki/drafts/"+genDraft.ID+"/reject", maintKey, map[string]any{}, http.StatusForbidden)
	rejBody := check("publish key reject", "POST", "/api/admin/wiki/drafts/"+genDraft.ID+"/reject", publishKey, map[string]any{}, http.StatusOK)
	var rejected domain.WikiDraft
	if err := json.Unmarshal(rejBody, &rejected); err != nil || rejected.Status != "rejected" {
		t.Fatalf("reject response = %+v err=%v", rejected, err)
	}

	// Rollback requires publish scope (404/400 vs 403 checked with a missing id
	// is not enough: use a real published draft below in the lifecycle test).
	check("read key rollback denied", "POST", "/api/admin/wiki/patches/"+genDraft.ID+"/rollback", readKey, map[string]any{}, http.StatusForbidden)
	check("maint key rollback denied", "POST", "/api/admin/wiki/patches/"+genDraft.ID+"/rollback", maintKey, map[string]any{}, http.StatusForbidden)
}

func TestWikiPatchAPIListGenerateApplyRejectApproveRollback(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()

	genAndApply := func(k domain.Knowledge, body map[string]any) domain.WikiDraft {
		t.Helper()
		genBody := map[string]any{"knowledge_id": k.ID}
		for key, value := range body {
			genBody[key] = value
		}
		resp, out := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/patches/generate", f.adminKey, genBody)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("generate %s = %d: %s", k.ID, resp.StatusCode, out)
		}
		var envelope struct {
			ID        string           `json:"id"`
			PatchID   string           `json:"patch_id"`
			Status    string           `json:"status"`
			PatchType string           `json:"patch_type"`
			Draft     domain.WikiDraft `json:"draft"`
		}
		if err := json.Unmarshal(out, &envelope); err != nil {
			t.Fatalf("decode generate envelope: %v (%s)", err, out)
		}
		if envelope.ID == "" || envelope.PatchID != envelope.ID || envelope.Draft.ID != envelope.ID {
			t.Fatalf("generate envelope ids = %+v", envelope)
		}
		return envelope.Draft
	}
	applyDraft := func(id string, wantStatus string) domain.WikiDraft {
		t.Helper()
		resp, out := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/drafts/"+id+"/apply", f.adminKey, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("apply %s = %d: %s", id, resp.StatusCode, out)
		}
		var d domain.WikiDraft
		if err := json.Unmarshal(out, &d); err != nil {
			t.Fatalf("decode apply response: %v (%s)", err, out)
		}
		if d.Status != wantStatus {
			t.Fatalf("apply %s status = %q, want %q", id, d.Status, wantStatus)
		}
		return d
	}

	// 1) generate (deterministic hold) -> list -> detail -> apply -> published.
	k1 := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{ID: "k_api_life1", Title: "API lifecycle", Summary: "api lifecycle summary", ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclA}, nil)
	base1 := apiWriteWiki(t, f, k1.NodeID, "# API lifecycle\n\nold lifecycle body\n")
	d1 := genAndApply(k1, nil)
	if d1.Status != "hold" || d1.PatchType != domain.WikiPatchUpdate {
		t.Fatalf("generated draft1 = %+v", d1)
	}
	if d1.BaseCommit != base1 {
		t.Fatalf("draft1 base = %q, want %q", d1.BaseCommit, base1)
	}
	// List drafts includes it (status filter).
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/wiki/drafts?status=hold", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list drafts = %d: %s", resp.StatusCode, body)
	}
	var list struct {
		Items []domain.WikiDraft `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) == 0 {
		t.Fatalf("draft list = %+v err=%v", list, err)
	}
	found := false
	for _, d := range list.Items {
		if d.ID == d1.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("generated draft %s missing from list", d1.ID)
	}
	// Draft detail.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/wiki/drafts/"+d1.ID, f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft detail = %d: %s", resp.StatusCode, body)
	}
	var detail domain.WikiDraft
	if err := json.Unmarshal(body, &detail); err != nil || detail.ID != d1.ID || detail.Status != "hold" {
		t.Fatalf("draft detail = %+v err=%v", detail, err)
	}
	applied1 := applyDraft(d1.ID, "published")
	if applied1.PublishedCommit == "" || applied1.PublishedVersion != 2 || applied1.BeforeKnowledgeVersion != 1 || applied1.BeforeKnowledgeStatus != "active" {
		t.Fatalf("applied draft1 = %+v", applied1)
	}
	got1, _ := f.st.GetKnowledge(ctx, k1.ID)
	if got1.Summary != "api lifecycle summary" || got1.Version != 2 {
		t.Fatalf("knowledge after API apply = %+v", got1)
	}
	content, tip, err := f.srv.Svc.Wiki.Read(k1.NodeID)
	if err != nil || tip != applied1.PublishedCommit || !strings.Contains(content, "api lifecycle summary") {
		t.Fatalf("wiki after API apply: tip=%s content=%q err=%v", tip, content, err)
	}
	if !apiHasAudit(t, f.st, "wiki_patch_created", d1.ID) || !apiHasAudit(t, f.st, "wiki_publish", k1.ID) {
		t.Fatal("missing wiki create/publish audit after API apply")
	}
	// Re-applying a published draft is rejected.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/drafts/"+d1.ID+"/apply", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("re-apply published draft = %d: %s, want 400", resp.StatusCode, body)
	}

	// 2) generate -> reject -> rejected, nothing written, ticket closed.
	k2 := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{ID: "k_api_life2", Title: "API reject", Summary: "api reject summary", ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclA}, nil)
	base2 := apiWriteWiki(t, f, k2.NodeID, "# API reject\n\nold reject body\n")
	d2 := genAndApply(k2, map[string]any{"patch_type": domain.WikiPatchUpdate})
	if d2.Status != "hold" || d2.DecisionTicketID == "" {
		t.Fatalf("draft2 = %+v", d2)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/drafts/"+d2.ID+"/reject", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject = %d: %s", resp.StatusCode, body)
	}
	var rejected domain.WikiDraft
	if err := json.Unmarshal(body, &rejected); err != nil || rejected.Status != "rejected" {
		t.Fatalf("reject response = %+v err=%v", rejected, err)
	}
	ticket2, _ := f.st.GetDecisionTicket(ctx, d2.DecisionTicketID)
	if ticket2.Status != "rejected" || ticket2.DecidedBy == "" {
		t.Fatalf("rejected ticket = %+v", ticket2)
	}
	content2, tip2, _ := f.srv.Svc.Wiki.Read(k2.NodeID)
	if tip2 != base2 || strings.Contains(content2, "api reject summary") {
		t.Fatalf("reject changed wiki: tip=%s content=%q", tip2, content2)
	}
	if !apiHasAudit(t, f.st, "wiki_patch_rejected", d2.ID) {
		t.Fatal("missing wiki_patch_rejected audit")
	}

	// 3) generate -> approve -> apply -> rollback restores base/knowledge.
	k3 := apiSeedWikiKnowledge(t, f.st, domain.Knowledge{ID: "k_api_life3", Title: "API rollback", Summary: "before rollback summary", ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclA}, nil)
	base3 := apiWriteWiki(t, f, k3.NodeID, "# API rollback\n\nold rollback body\n")
	d3 := genAndApply(k3, map[string]any{"patch_type": domain.WikiPatchUpdate})
	if d3.Status != "hold" {
		t.Fatalf("draft3 status = %q", d3.Status)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/drafts/"+d3.ID+"/approve", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d: %s", resp.StatusCode, body)
	}
	var approved domain.WikiDraft
	if err := json.Unmarshal(body, &approved); err != nil || approved.Status != "approved" {
		t.Fatalf("approve response = %+v err=%v", approved, err)
	}
	ticket3, _ := f.st.GetDecisionTicket(ctx, d3.DecisionTicketID)
	if ticket3.Status != "approved" {
		t.Fatalf("approved ticket = %+v", ticket3)
	}
	applied3 := applyDraft(d3.ID, "published")
	content3, tip3, _ := f.srv.Svc.Wiki.Read(k3.NodeID)
	if tip3 != applied3.PublishedCommit || tip3 == base3 || !strings.Contains(content3, "before rollback summary") {
		t.Fatalf("wiki after approve+apply: tip=%s content=%q", tip3, content3)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/patches/"+d3.ID+"/rollback", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback = %d: %s", resp.StatusCode, body)
	}
	var rolled domain.WikiDraft
	if err := json.Unmarshal(body, &rolled); err != nil || rolled.Status != "rolled_back" {
		t.Fatalf("rollback response = %+v err=%v", rolled, err)
	}
	content3r, tip3r, _ := f.srv.Svc.Wiki.Read(k3.NodeID)
	if tip3r != base3 || !strings.Contains(content3r, "old rollback body") {
		t.Fatalf("rollback did not restore wiki: tip=%s content=%q", tip3r, content3r)
	}
	got3, _ := f.st.GetKnowledge(ctx, k3.ID)
	if got3.Summary != "before rollback summary" || got3.Version != 1 || got3.Status != "active" {
		t.Fatalf("rollback did not restore knowledge: %+v", got3)
	}
	if !apiHasAudit(t, f.st, "wiki_rollback", d3.ID) {
		t.Fatal("missing wiki_rollback audit")
	}

	// 4) Error paths: unknown draft generate/approve/reject/rollback -> 404.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/patches/generate", f.adminKey, map[string]any{"knowledge_id": "k_missing"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("generate missing knowledge = %d: %s, want 404", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/drafts/wd_missing/reject", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reject missing draft = %d: %s, want 404", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/patches/wd_missing/rollback", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("rollback missing draft = %d: %s, want 404", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/wiki/patches/generate", f.adminKey, map[string]any{"knowledge_id": k1.ID, "patch_type": "Bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("generate bogus patch type = %d: %s, want 400", resp.StatusCode, body)
	}
}
