package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func TestEvidenceChainProposePersistenceAndSearchIncludeEvidence(t *testing.T) {
	srv, st, aclID, adminKey := testAPIServer(t)
	srv.Svc.MVP.ObservationHours = 0
	srv.Svc.MVP.MergeWindowSec = 0
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()

	const (
		docID    = "src_api_evidence"
		chunkID  = "chunk_api_evidence"
		filename = "compliance-handbook.pdf"
		chunkTxt = "Compliance handbook requires quarterly access reviews for production systems."
	)
	now := domain.Now()
	doc := domain.SourceDocument{
		ID: docID, OriginalFilename: filename, SourceType: "upload", ContentHash: "h-api-evidence",
		MimeType: "application/pdf", SizeBytes: int64(len(chunkTxt)), ProjectID: "proj",
		KnowledgeDomain: "security", ACLPolicyID: aclID, Status: "active", CreatedBy: "test", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertSourceDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`,
		chunkID, "k_api_evidence_source", 0, chunkTxt, "h-api-chunk", nil, aclID, 7, docID); err != nil {
		t.Fatal(err)
	}

	// 1) POST /api/knowledge with chunk-linked evidence verifies at proposal
	// time, auto-publishes, and persists the verification metadata.
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/knowledge", adminKey, map[string]any{
		"title": "Quarterly access reviews", "summary": "Quarterly access reviews are required for production systems.",
		"project_id": "proj", "knowledge_domain": "security", "source_type": "manual", "confidence": 1.0,
		"evidence": []map[string]any{{
			"evidence_type": "doc", "ref_path": filename,
			"quote":    "quarterly ACCESS   reviews for production systems",
			"chunk_id": chunkID, "source_document_id": docID, "page_no": 7,
		}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/knowledge = %d: %s", resp.StatusCode, body)
	}
	var proposed service.ProposeResult
	if err := json.Unmarshal(body, &proposed); err != nil {
		t.Fatalf("decode propose result: %v (%s)", err, body)
	}
	if proposed.Status != "active" || proposed.KnowledgeID == "" {
		t.Fatalf("propose result = %+v, want active with id", proposed)
	}

	getKnowledge := func(id string) (domain.Knowledge, []domain.Evidence) {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/api/knowledge/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		raw, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/knowledge/%s = %d: %s", id, r.StatusCode, raw)
		}
		var out struct {
			Knowledge domain.Knowledge  `json:"knowledge"`
			Evidence  []domain.Evidence `json:"evidence"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode knowledge detail: %v (%s)", err, raw)
		}
		return out.Knowledge, out.Evidence
	}
	k, evs := getKnowledge(proposed.KnowledgeID)
	if k.Status != "active" || len(evs) != 1 {
		t.Fatalf("stored knowledge/evidence = %+v / %+v", k, evs)
	}
	ev := evs[0]
	if ev.Verification != service.VerificationVerifiedChunk || ev.VerifiedAt == "" || ev.ContentHash == "" {
		t.Fatalf("propose did not persist verification metadata: %+v", ev)
	}
	if ev.ChunkID != chunkID || ev.SourceDocumentID != docID || ev.PageNo != 7 {
		t.Fatalf("propose did not persist chain fields: %+v", ev)
	}
	if !strings.EqualFold(ev.Quote, "quarterly ACCESS   reviews for production systems") {
		t.Fatalf("persisted quote changed: %q", ev.Quote)
	}

	// 2) POST /api/agent/search with include_evidence returns the same chain
	// fields for the imported page/proposal.
	searchResp, searchBody := agentPostJSON(t, ts.URL+"/api/agent/search", adminKey, nil, map[string]any{
		"query": "compliance handbook quarterly access reviews", "top_k": 10,
		"include_evidence": true, "session_id": "sess-api-evidence",
	})
	if searchResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agent/search = %d: %s", searchResp.StatusCode, searchBody)
	}
	var searchOut service.SearchResponse
	if err := json.Unmarshal(searchBody, &searchOut); err != nil {
		t.Fatalf("decode search response: %v (%s)", err, searchBody)
	}
	found := false
	for _, item := range searchOut.Results {
		if item.KnowledgeID != proposed.KnowledgeID {
			continue
		}
		found = true
		if len(item.Evidence) != 1 {
			t.Fatalf("search item evidence = %+v, want 1", item.Evidence)
		}
		se := item.Evidence[0]
		if se.Verification != service.VerificationVerifiedChunk || se.SourceDocumentID != docID || se.ChunkID != chunkID || se.ContentHash == "" || se.VerifiedAt == "" || se.PageNo != 7 {
			t.Fatalf("search include_evidence chain fields = %+v", se)
		}
	}
	if !found {
		t.Fatalf("search did not return proposed knowledge %s: %+v", proposed.KnowledgeID, searchOut.Results)
	}

	// 3) Tampered API evidence is persisted as mismatch and held provisional.
	tamperedResp, tamperedBody := postJSON(t, http.DefaultClient, ts.URL+"/api/knowledge", adminKey, map[string]any{
		"title": "Tampered API evidence", "summary": "Quarterly firewall rules are reviewed by the platform team.",
		"project_id": "proj", "knowledge_domain": "security", "source_type": "manual", "confidence": 1.0,
		"evidence": []map[string]any{{
			"evidence_type": "doc", "ref_path": filename,
			"quote": "This quote is absent from the cited chunk.", "chunk_id": chunkID,
		}},
	})
	if tamperedResp.StatusCode != http.StatusCreated {
		t.Fatalf("tampered POST /api/knowledge = %d: %s", tamperedResp.StatusCode, tamperedBody)
	}
	var tampered service.ProposeResult
	if err := json.Unmarshal(tamperedBody, &tampered); err != nil {
		t.Fatal(err)
	}
	if tampered.Status != "provisional" {
		t.Fatalf("tampered proposal status = %q, want provisional", tampered.Status)
	}
	_, tamperedEvs := getKnowledge(tampered.KnowledgeID)
	if len(tamperedEvs) != 1 || tamperedEvs[0].Verification != service.VerificationMismatch || tamperedEvs[0].VerifiedAt != "" {
		t.Fatalf("tampered persisted evidence = %+v, want mismatch without verified_at", tamperedEvs)
	}

	// 4) Self-attested-only API evidence cannot auto-publish either.
	selfResp, selfBody := postJSON(t, http.DefaultClient, ts.URL+"/api/knowledge", adminKey, map[string]any{
		"title": "External API claim", "summary": "External vendor notes mention an annual DR drill.",
		"project_id": "proj", "knowledge_domain": "security", "source_type": "manual", "confidence": 1.0,
		"evidence": []map[string]any{{"evidence_type": "manual", "ref_path": "notes://vendor", "quote": "annual DR drill"}},
	})
	if selfResp.StatusCode != http.StatusCreated {
		t.Fatalf("self-attested POST /api/knowledge = %d: %s", selfResp.StatusCode, selfBody)
	}
	var self service.ProposeResult
	if err := json.Unmarshal(selfBody, &self); err != nil {
		t.Fatal(err)
	}
	if self.Status != "provisional" {
		t.Fatalf("self-attested proposal status = %q, want provisional", self.Status)
	}
	_, selfEvs := getKnowledge(self.KnowledgeID)
	if len(selfEvs) != 1 || selfEvs[0].Verification != service.VerificationSelfAttested || selfEvs[0].VerifiedAt != "" {
		t.Fatalf("self-attested persisted evidence = %+v", selfEvs)
	}
}
