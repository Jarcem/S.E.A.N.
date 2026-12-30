package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
)

func seedAPIKnowledge(t *testing.T, srv *Server, k domain.Knowledge) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	if k.NodeID == "" {
		k.NodeID = k.ID
	}
	if k.Title == "" {
		k.Title = "title " + k.ID
	}
	if k.Version == 0 {
		k.Version = 1
	}
	if k.Confidence == 0 {
		k.Confidence = 0.9
	}
	if k.SourceType == "" {
		k.SourceType = "manual"
	}
	if k.CreatedAt == "" {
		k.CreatedAt = "2026-01-01T00:00:00Z"
	}
	if k.UpdatedAt == "" {
		k.UpdatedAt = k.CreatedAt
	}
	if k.ConflictState == "" {
		k.ConflictState = "none"
	}
	var chunks []domain.KnowledgeChunk
	if k.Status == "active" || k.Status == "provisional" {
		chunks = []domain.KnowledgeChunk{{ID: k.ID + "_c", KnowledgeID: k.ID, ChunkIndex: 0, Content: k.Summary, ContentHash: "h", ACLPolicyID: k.ACLPolicyID}}
	}
	if err := srv.St.SaveKnowledgeBundle(ctx, k, chunks, nil, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", k.ID, err)
	}
	return k
}

func TestR03KnowledgeAPIIncludeExpiredAndGovernanceFields(t *testing.T) {
	ctx := context.Background()
	srv, _, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	cfg := service.DefaultGovernanceConfig()
	cfg.LLMConflictResolution = false
	cfg.AuthorityRules = []map[string]any{
		{"source_type": "manual", "project_id": "proj", "knowledge_domain": "notes", "level": float64(3), "reason": "SOP"},
	}
	if _, err := srv.Svc.SaveGovernanceConfig(ctx, cfg, "test"); err != nil {
		t.Fatalf("save governance config: %v", err)
	}

	// Propose accepts claim_key/claim_value and persists evaluated authority.
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/knowledge", adminKey, map[string]any{
		"title": "Deploy SLA", "summary": "Deploy SLA is 5 days.",
		"project_id": "proj", "knowledge_domain": "notes", "source_type": "manual",
		"claim_key": "deploy_sla", "claim_value": "5 days",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("propose = %d %s", resp.StatusCode, body)
	}
	var proposed struct {
		KnowledgeID string `json:"knowledge_id"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(body, &proposed); err != nil || proposed.KnowledgeID == "" {
		t.Fatalf("bad propose response: %s (%v)", body, err)
	}

	// GET knowledge exposes all R-03 governance fields in API JSON.
	status, got := getJSONWithToken(t, ts.URL+"/api/knowledge/"+proposed.KnowledgeID, adminKey)
	if status != 200 {
		t.Fatalf("get knowledge = %d", status)
	}
	km, ok := got["knowledge"].(map[string]any)
	if !ok {
		t.Fatalf("get knowledge missing knowledge object: %+v", got)
	}
	if km["authority_level"] != float64(3) || km["authority_reason"] != "SOP" {
		t.Fatalf("authority JSON = %v/%v, want 3/SOP", km["authority_level"], km["authority_reason"])
	}
	if km["claim_key"] != "deploy_sla" || km["claim_value"] != "5 days" || km["conflict_state"] != "none" {
		t.Fatalf("claim/conflict JSON wrong: %+v", km)
	}
	if _, present := km["superseded_by"]; !present {
		t.Fatalf("superseded_by missing from knowledge JSON: %+v", km)
	}

	// include_expired=true returns the historical admin view; the default list
	// keeps its pre-existing behavior, and include_expired=false filters expired.
	expired := seedAPIKnowledge(t, srv, domain.Knowledge{
		ID: "k_r03_expired", Title: "Expired note", Summary: "This note has expired.", ProjectID: "proj", KnowledgeDomain: "notes",
		ACLPolicyID: aclID, Status: "expired",
	})
	type listResp struct {
		Items []domain.Knowledge `json:"items"`
	}
	hasID := func(items []domain.Knowledge, id string) bool {
		for _, k := range items {
			if k.ID == id {
				return true
			}
		}
		return false
	}
	_, body = aclDoGet(t, http.DefaultClient, ts.URL+"/api/knowledge?include_expired=true&limit=50", adminKey)
	var withExpired listResp
	if err := json.Unmarshal(body, &withExpired); err != nil {
		t.Fatalf("decode include_expired=true: %v %s", err, body)
	}
	if !hasID(withExpired.Items, expired.ID) || !hasID(withExpired.Items, proposed.KnowledgeID) {
		t.Fatalf("include_expired=true missing rows: %s", body)
	}
	_, body = aclDoGet(t, http.DefaultClient, ts.URL+"/api/knowledge?include_expired=false&limit=50", adminKey)
	var withoutExpired listResp
	if err := json.Unmarshal(body, &withoutExpired); err != nil {
		t.Fatalf("decode include_expired=false: %v %s", err, body)
	}
	if hasID(withoutExpired.Items, expired.ID) || !hasID(withoutExpired.Items, proposed.KnowledgeID) {
		t.Fatalf("include_expired=false filtering wrong: %s", body)
	}
	_, body = aclDoGet(t, http.DefaultClient, ts.URL+"/api/knowledge?limit=50", adminKey)
	var defaultList listResp
	if err := json.Unmarshal(body, &defaultList); err != nil {
		t.Fatalf("decode default list: %v %s", err, body)
	}
	if !hasID(defaultList.Items, expired.ID) {
		t.Fatalf("default list behavior changed (expired no longer returned): %s", body)
	}
}

func TestR03RecheckAndResolveMergeContentAPI(t *testing.T) {
	ctx := context.Background()
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	existing := seedAPIKnowledge(t, srv, domain.Knowledge{
		ID: "k_api_r03_exist", Title: "Deploy SLA", Summary: "Deploy SLA is 5 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclID, Status: "active",
		ClaimKey: "api_sla", ClaimValue: "5 days",
	})
	cand := seedAPIKnowledge(t, srv, domain.Knowledge{
		ID: "k_api_r03_cand", Title: "Deploy SLA update", Summary: "Deploy SLA is 6 days.",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclID, Status: "active",
		ClaimKey: "api_sla", ClaimValue: "6 days",
	})

	// Recheck route (knowledge publish scope): demotes conflicting candidate.
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/knowledge/"+cand.ID+"/conflict/recheck", adminKey, map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("recheck = %d %s", resp.StatusCode, body)
	}
	var recheck struct {
		KnowledgeID   string `json:"knowledge_id"`
		OpenConflicts int    `json:"open_conflicts"`
		Rejected      bool   `json:"rejected"`
		Status        string `json:"status"`
		ConflictState string `json:"conflict_state"`
	}
	if err := json.Unmarshal(body, &recheck); err != nil {
		t.Fatalf("decode recheck: %v %s", err, body)
	}
	if recheck.KnowledgeID != cand.ID || recheck.OpenConflicts != 1 || recheck.Rejected || recheck.Status != "provisional" || recheck.ConflictState != "open" {
		t.Fatalf("recheck response = %+v", recheck)
	}

	// Find the open conflict through the admin list API.
	status, list := getJSONWithToken(t, ts.URL+"/api/admin/conflicts?status=open", adminKey)
	if status != 200 {
		t.Fatalf("list conflicts = %d", status)
	}
	rawItems, _ := list["items"].([]any)
	var conflictID string
	for _, raw := range rawItems {
		m, _ := raw.(map[string]any)
		if m["knowledge_id"] == cand.ID && m["other_knowledge_id"] == existing.ID {
			conflictID, _ = m["id"].(string)
		}
	}
	if conflictID == "" {
		t.Fatalf("open conflict for %s not listed: %+v", cand.ID, list)
	}

	// Resolve API accepts merge_content and applies it to the candidate.
	merged := "Deploy SLA is 6 days for standard releases and 5 days for emergency releases."
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/admin/conflicts/"+conflictID+"/resolve", adminKey, map[string]any{
		"resolution": "merge", "note": "merge both facts", "merge_content": merged,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("resolve merge = %d %s", resp.StatusCode, body)
	}
	var resolved domain.KnowledgeConflict
	if err := json.Unmarshal(body, &resolved); err != nil {
		t.Fatalf("decode resolve: %v %s", err, body)
	}
	if resolved.Status != "resolved" || resolved.Resolution != "merge" {
		t.Fatalf("resolve response = %+v", resolved)
	}

	status, gotCand := getJSONWithToken(t, ts.URL+"/api/knowledge/"+cand.ID, adminKey)
	if status != 200 {
		t.Fatalf("get merged candidate = %d", status)
	}
	km, _ := gotCand["knowledge"].(map[string]any)
	if km["status"] != "active" || km["summary"] != merged || km["version"] != float64(2) || km["conflict_state"] != "resolved" || km["superseded_by"] != "" {
		t.Fatalf("merged candidate JSON = %+v", km)
	}
	status, gotOther := getJSONWithToken(t, ts.URL+"/api/knowledge/"+existing.ID, adminKey)
	if status != 200 {
		t.Fatalf("get superseded other = %d", status)
	}
	om, _ := gotOther["knowledge"].(map[string]any)
	if om["status"] != "superseded" || om["superseded_by"] != cand.ID || om["conflict_state"] != "resolved" {
		t.Fatalf("superseded other JSON = %+v", om)
	}
	// Old candidate version is preserved in the version chain.
	versions, err := st.ListKnowledgeVersions(ctx, cand.ID)
	if err != nil || len(versions) != 2 || versions[0].Summary != "Deploy SLA is 6 days." || versions[1].Summary != merged {
		t.Fatalf("version chain = %+v err=%v", versions, err)
	}

	// Recheck after resolution finds no open conflicts and keeps it active.
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/admin/knowledge/"+cand.ID+"/conflict/recheck", adminKey, map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("post-resolve recheck = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &recheck); err != nil {
		t.Fatal(err)
	}
	if recheck.OpenConflicts != 0 || recheck.Status != "active" || recheck.ConflictState != "resolved" {
		t.Fatalf("post-resolve recheck = %+v", recheck)
	}
	if all, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(all) != 1 {
		t.Fatalf("conflict rows = %d, want 1", len(all))
	}
}
