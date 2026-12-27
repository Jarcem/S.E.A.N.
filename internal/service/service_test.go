package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func testService(t *testing.T) (*Service, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 424242, EmbeddingDim: 32, SearchBackend: "embedded"}
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s, err := New(context.Background(), st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Keep distillation tests deterministic: no observation window / merge window.
	s.MVP.ObservationHours = 0
	s.MVP.MergeWindowSec = 0
	acl, err := st.EnsureDefaultACL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Seed a real source_document + chunk (without a visible knowledge row) so
	// shared test proposals can carry a verifiable evidence chain.
	now := domain.Now()
	fixtureDoc := domain.SourceDocument{
		ID: testFixtureSourceDocID, OriginalFilename: testFixtureFilename, SourceType: "upload",
		ContentHash: sha256Hex([]byte(testFixtureQuote)), MimeType: "text/plain", SizeBytes: int64(len(testFixtureQuote)),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl.ID, Status: "active", CreatedBy: "test", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertSourceDocument(context.Background(), fixtureDoc); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`,
		testFixtureChunkID, "k_test_fixture", 0, testFixtureQuote, sha256Hex([]byte(testFixtureQuote)), nil, acl.ID, 1, testFixtureSourceDocID); err != nil {
		t.Fatal(err)
	}
	return s, st, acl.ID
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

const (
	testFixtureSourceDocID = "src_test_fixture"
	testFixtureChunkID     = "chunk_test_fixture"
	testFixtureFilename    = "test-fixture.txt"
	testFixtureQuote       = "SEAN test fixture source chunk for verified proposal evidence."
)

// verifiedFixtureEvidence returns a persisted/referenceable evidence item whose
// chunk and source document are seeded by testService. It is the shared
// verified evidence chain for tests that expect proposals to auto-publish.
func verifiedFixtureEvidence(id, knowledgeID string) domain.Evidence {
	return domain.Evidence{
		ID: id, KnowledgeID: knowledgeID, ChunkID: testFixtureChunkID,
		EvidenceType: "doc", RefPath: testFixtureFilename, PageNo: 1, Quote: testFixtureQuote,
		SourceDocumentID: testFixtureSourceDocID,
		ContentHash:      evidenceHashForQuote(testFixtureQuote),
		Verification:     VerificationVerifiedChunk,
		VerifiedAt:       "2026-01-01T00:00:00Z",
	}
}

// testProposalEvidence returns explicit caller-supplied evidence for proposals
// that a test expects to pass the quality gate and auto-publish. The evidence
// points at the seeded real source_document/chunk so verification yields
// verified_chunk. Proposals without evidence intentionally stay provisional
// for human review.
func testProposalEvidence() []ProposeEvidence {
	return []ProposeEvidence{{
		EvidenceType: "doc", RefPath: testFixtureFilename, Quote: testFixtureQuote,
		ChunkID: testFixtureChunkID, SourceDocumentID: testFixtureSourceDocID, PageNo: 1,
	}}
}

func TestImportThenHybridSearch(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{Filename: "memory.txt", Data: []byte("SEAN provides shared cross-agent memory. Cross-agent memory improves delivery consistency and evidence reuse."), ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test"})
	if err != nil {
		t.Fatal(err)
	}
	if doc.ID == "" || job.ID == "" {
		t.Fatal("missing ids")
	}
	waitFor(t, "import job ready", func() bool {
		j, e := st.GetImportJob(ctx, job.ID)
		return e == nil && (j.Status == "ready" || j.Status == "failed")
	})
	j, _ := st.GetImportJob(ctx, job.ID)
	if j.Status != "ready" {
		t.Fatalf("import failed: %s", j.ErrorMessage)
	}
	resp, err := s.SearchKnowledge(ctx, "cross-agent memory", SearchOptions{TopK: 5}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) == 0 || !strings.Contains(strings.ToLower(resp.Results[0].Title), "memory") {
		t.Fatalf("unexpected results: %+v", resp.Results)
	}
	resp2, _ := s.SearchKnowledge(ctx, "cross-agent memory", SearchOptions{TopK: 5}, []string{"other"})
	if len(resp2.Results) != 0 {
		t.Fatalf("ACL leak: %+v", resp2.Results)
	}
	rj, err := s.ReindexSource(ctx, doc.ID, "key:test")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reindex ready", func() bool {
		j, e := st.GetImportJob(ctx, rj.ID)
		return e == nil && (j.Status == "ready" || j.Status == "failed")
	})
	if all, _ := st.ListAllKnowledge(ctx); len(all) != 1 {
		t.Fatalf("reindex should replace prior derived knowledge, got %d", len(all))
	}
}

func TestTurnEventDistillsAndPublishes(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := domain.Now()
	k := domain.APIKey{ID: "key_test", KeyHash: "x:y", Name: "agent", Role: "rd-agent", ACLPolicyID: acl, Status: "active", Scopes: []string{"*"}, CreatedAt: now}
	if err := st.InsertAPIKey(ctx, k); err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-1", TurnSeq: 1, ConclusionDigest: "Weekly deployment checklist prevents rollback", Content: "We learned that the weekly deployment checklist prevents rollbacks after a failed release.", ProjectID: "proj", KnowledgeDomain: "delivery"}, "key_test", acl)
	if err != nil || r.EventID == "" {
		t.Fatalf("submit event: %+v %v", r, err)
	}
	waitFor(t, "distillation done", func() bool {
		ts, _ := st.FindDistillationTask(ctx, "sess-1", 1)
		return len(ts.Status) > 0 && ts.Status == "done"
	})
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Knowledge-QC reusability gate: without an LLM the deterministic fallback is
	// conservative and holds the item as provisional (never auto-published).
	if len(all) != 1 || all[0].Status != "provisional" {
		t.Fatalf("expected one provisional (reusability-unverified) knowledge: %+v", all)
	}
	r2, err := s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-1", TurnSeq: 1, ConclusionDigest: "Weekly deployment checklist prevents rollback", Content: "We learned that the weekly deployment checklist prevents rollbacks after a failed release.", ProjectID: "proj", KnowledgeDomain: "delivery"}, "key_test", acl)
	if err != nil || !r2.Duplicate {
		t.Fatalf("duplicate event: %+v %v", r2, err)
	}
	_, err = s.SubmitTurnConclusion(ctx, TurnEventInput{SessionID: "sess-1", TurnSeq: 1, ConclusionDigest: "different", Content: "different content", ProjectID: "proj", KnowledgeDomain: "delivery"}, "key_test", acl)
	if err == nil {
		t.Fatal("want conflict for same turn with different content")
	}
}

func TestQualityGateBlocksSecretsAndLowConfidence(t *testing.T) {
	k := domain.Knowledge{Title: "t", Summary: "api_key=supersecretvalue", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "a", Confidence: 0.9, Status: "provisional"}
	ev := []domain.Evidence{{ID: "e", RefPath: "doc"}}
	if d := EvaluateQualityGate(k, ev, 0.7); d.Passed {
		t.Fatal("secret-like content must not auto-publish")
	}
	k.Summary = "normal summary"
	k.Confidence = 0.5
	if d := EvaluateQualityGate(k, ev, 0.7); d.Passed {
		t.Fatal("low confidence must not auto-publish")
	}
	k.Confidence = 0.9
	k.Summary = "合同金额 100 万，报价已确认"
	if d := EvaluateQualityGate(k, ev, 0.7); d.Passed {
		t.Fatal("high-risk topic must require human review")
	}
}
