package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

// seedGuardKnowledge writes one knowledge item with an explicit status and
// SourceSessionID for the R-11 API guard tests.
func seedGuardKnowledge(t *testing.T, f *aclIsolationFixture, id, title, content, status, sourceSession string) {
	t.Helper()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id, Title: title, Summary: content,
		ProjectID: "proj-isolation", KnowledgeDomain: "general",
		ACLPolicyID: f.aclA, Status: status, Confidence: 0.9,
		SourceType: "manual", SourceSessionID: sourceSession, Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	vec64 := f.srv.Svc.Embedder.Embed(content)
	vec := make([]float32, len(vec64))
	for i := range vec64 {
		vec[i] = float32(vec64[i])
	}
	ch := domain.KnowledgeChunk{ID: id + "_chunk", KnowledgeID: id, ChunkIndex: 0, Content: content, ContentHash: "hash-" + id, Embedding: vec, ACLPolicyID: f.aclA}
	if err := f.st.SaveKnowledgeBundle(context.Background(), k, []domain.KnowledgeChunk{ch}, nil, "guard-api-test"); err != nil {
		t.Fatalf("seed guard knowledge %s: %v", id, err)
	}
}

func TestAgentSearchSelfReinforcementHeaderAndFailSafe(t *testing.T) {
	f := newACLIsolationFixture(t)
	activeSummary := "self reinforcement guard api active verified token"
	seedGuardKnowledge(t, f, "kn_guard_active", "Guard active", activeSummary, "active", "")
	seedGuardKnowledge(t, f, "kn_guard_own_prov", "Guard own provisional", "self reinforcement guard api own provisional token", "provisional", "sess-guard-api")
	seedGuardKnowledge(t, f, "kn_guard_other_prov", "Guard other provisional", activeSummary, "provisional", "sess-other")

	search := func(headers map[string]string) (*http.Response, service.SearchResponse) {
		t.Helper()
		resp, body := agentPostWithHeaders(t, f.ts.URL+"/api/agent/search", f.keyA, headers, map[string]any{
			"query": "self reinforcement guard api", "project_id": "proj-isolation",
			"knowledge_domain": "general", "top_k": 10, "activation_enabled": false,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/agent/search = %d: %s", resp.StatusCode, body)
		}
		return resp, agentDecodeSearch(t, body)
	}
	ids := func(out service.SearchResponse) map[string]bool {
		m := map[string]bool{}
		for _, it := range out.Results {
			m[it.KnowledgeID] = true
		}
		return m
	}

	// No session id: fail-safe returns only active knowledge and marks degraded
	// in both the JSON body and the X-SEAN-Self-Reinforcement header.
	resp, out := search(nil)
	if got := resp.Header.Get(agentSelfReinforcementHeader); got != "degraded" {
		t.Fatalf("no-session X-SEAN-Self-Reinforcement = %q, want degraded", got)
	}
	if out.SelfReinforcement != "degraded" {
		t.Fatalf("no-session JSON self_reinforcement = %q, want degraded", out.SelfReinforcement)
	}
	got := ids(out)
	if !got["kn_guard_active"] || got["kn_guard_own_prov"] || got["kn_guard_other_prov"] {
		t.Fatalf("no-session results = %v, want only active knowledge", got)
	}

	// Session A: own-session provisional is excluded, other-session provisional
	// remains; marker/header report applied.
	resp, out = search(map[string]string{agentSessionHeader: "sess-guard-api"})
	if got := resp.Header.Get(agentSelfReinforcementHeader); got != "applied" {
		t.Fatalf("session A header = %q, want applied", got)
	}
	if out.SelfReinforcement != "applied" {
		t.Fatalf("session A JSON marker = %q, want applied", out.SelfReinforcement)
	}
	got = ids(out)
	if !got["kn_guard_active"] || !got["kn_guard_other_prov"] || got["kn_guard_own_prov"] {
		t.Fatalf("session A results = %v, want active + other-session provisional", got)
	}

	// Session isolation: the other session hides its own provisional and sees A's.
	resp, out = search(map[string]string{agentSessionHeader: "sess-other"})
	if got := resp.Header.Get(agentSelfReinforcementHeader); got != "applied" {
		t.Fatalf("session other header = %q, want applied", got)
	}
	got = ids(out)
	if !got["kn_guard_active"] || !got["kn_guard_own_prov"] || got["kn_guard_other_prov"] {
		t.Fatalf("session other results = %v, want active + session A provisional", got)
	}

	// Disabling the guard via the activation scope toggle removes filtering and
	// reports the explicit off marker.
	resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/activation", f.adminKey, map[string]any{
		"scope_type": "global", "scope_id": "global", "self_reinforcement_guard": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable guard via activation API = %d: %s", resp.StatusCode, body)
	}
	resp, out = search(nil)
	if got := resp.Header.Get(agentSelfReinforcementHeader); got != "off" {
		t.Fatalf("guard-off header = %q, want off", got)
	}
	if out.SelfReinforcement != "off" {
		t.Fatalf("guard-off JSON marker = %q, want off", out.SelfReinforcement)
	}
	got = ids(out)
	if !got["kn_guard_active"] || !got["kn_guard_own_prov"] || !got["kn_guard_other_prov"] {
		t.Fatalf("guard-off results = %v, want no filtering", got)
	}
}

func TestProposeSessionDrivesBreakerHoldViaAPI(t *testing.T) {
	f := newACLIsolationFixture(t)
	const (
		breakerDocID   = "src_api_breaker_evidence"
		breakerChunkID = "chunk_api_breaker_evidence"
		breakerFile    = "breaker-evidence.txt"
		breakerText    = "explicit test evidence for the API breaker proposal"
	)
	if err := f.st.InsertSourceDocument(context.Background(), domain.SourceDocument{
		ID: breakerDocID, OriginalFilename: breakerFile, SourceType: "upload",
		ContentHash: "hash-breaker-evidence", MimeType: "text/plain", SizeBytes: int64(len(breakerText)),
		ProjectID: "proj-isolation", KnowledgeDomain: "general", ACLPolicyID: f.aclA,
		Status: "active", CreatedBy: "test", CreatedAt: domain.Now(), UpdatedAt: domain.Now(),
	}); err != nil {
		t.Fatalf("seed breaker evidence source: %v", err)
	}
	if _, err := f.st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`,
		breakerChunkID, "k_api_breaker_evidence_source", 0, breakerText, "hash-breaker-chunk", nil, f.aclA, 1, breakerDocID); err != nil {
		t.Fatalf("seed breaker evidence chunk: %v", err)
	}
	breakerEvidence := []map[string]any{{
		"evidence_type": "doc", "ref_path": breakerFile, "quote": "explicit test evidence",
		"chunk_id": breakerChunkID, "source_document_id": breakerDocID, "page_no": 1,
	}}
	dupSummary := "Duplicate proposal summary for the API breaker."
	seedGuardKnowledge(t, f, "kn_prop_dup", "Duplicate proposal anchor", dupSummary, "active", "")

	postPropose := func(headers map[string]string, summary string) (*http.Response, service.ProposeResult, []byte) {
		t.Helper()
		resp, body := agentPostWithHeaders(t, f.ts.URL+"/api/knowledge", f.keyA, headers, map[string]any{
			"title": "API proposal", "summary": summary,
			"project_id": "proj-isolation", "knowledge_domain": "general",
			"source_type": "manual", "confidence": 0.99,
			"evidence": breakerEvidence,
		})
		var out service.ProposeResult
		if resp.StatusCode == http.StatusCreated {
			_ = json.Unmarshal(body, &out)
		}
		return resp, out, body
	}
	const session = "sess-api-breaker"
	headers := map[string]string{agentSessionHeader: session}

	// Three duplicate proposals through HTTP with X-SEAN-Session-Id open the
	// session breaker.
	for i := 0; i < 3; i++ {
		resp, out, body := postPropose(headers, dupSummary)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("duplicate propose %d = %d: %s", i+1, resp.StatusCode, body)
		}
		if out.Next != "duplicate" {
			t.Fatalf("duplicate propose %d = %+v, want next=duplicate", i+1, out)
		}
	}

	// A clean proposal in the same session is held provisional with a review
	// ticket, and the session id is persisted as SourceSessionID.
	resp, out, body := postPropose(headers, "Canary release cadence stays weekly for the search service.")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("held clean propose = %d: %s", resp.StatusCode, body)
	}
	if out.Status != "provisional" || out.Next != "quality_gate" {
		t.Fatalf("held clean propose result = %+v, want provisional/quality_gate", out)
	}
	held, err := f.st.GetKnowledge(context.Background(), out.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if held.Status != "provisional" || held.SourceSessionID != session {
		t.Fatalf("held proposal = status %q source_session %q, want provisional/%s", held.Status, held.SourceSessionID, session)
	}

	// A no-session proposal is unaffected by session A's open breaker and still
	// auto-publishes (existing behaviour, no session attribution).
	resp, out, body = postPropose(nil, "Support handovers include a written owner and expiry date.")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("no-session propose = %d: %s", resp.StatusCode, body)
	}
	if out.Status == "provisional" {
		t.Fatalf("no-session proposal must not be held by another session's breaker: %+v", out)
	}
	noSession, err := f.st.GetKnowledge(context.Background(), out.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if noSession.SourceSessionID != "" {
		t.Fatalf("no-session proposal source_session = %q, want empty", noSession.SourceSessionID)
	}

	// A body session_id (no header) is accepted and attributed on the stored
	// knowledge item; this fresh session is not affected by session A's breaker.
	resp2, body2 := agentPostWithHeaders(t, f.ts.URL+"/api/knowledge", f.keyA, nil, map[string]any{
		"title": "Body session proposal", "summary": "Incident retrospectives are scheduled within two business days.",
		"project_id": "proj-isolation", "knowledge_domain": "general", "source_type": "manual", "confidence": 0.99,
		"session_id": "sess-body-propose",
		"evidence":   breakerEvidence,
	})
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("body session propose direct = %d: %s", resp2.StatusCode, body2)
	}
	var out2 service.ProposeResult
	if err := json.Unmarshal(body2, &out2); err != nil {
		t.Fatalf("decode body session propose: %v (%s)", err, body2)
	}
	if out2.Status == "provisional" {
		t.Fatalf("fresh body session proposal should auto-publish: %+v", out2)
	}
	bodyK, err := f.st.GetKnowledge(context.Background(), out2.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if bodyK.SourceSessionID != "sess-body-propose" {
		t.Fatalf("body session_source = %q, want sess-body-propose", bodyK.SourceSessionID)
	}
}
