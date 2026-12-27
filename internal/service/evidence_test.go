package service

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/llm"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func seedSourceChunk(t *testing.T, st *store.Store, docID, chunkID, filename, content, aclID string, page int) {
	t.Helper()
	now := domain.Now()
	doc := domain.SourceDocument{
		ID: docID, OriginalFilename: filename, SourceType: "upload",
		ContentHash: sha256Hex([]byte(content)), MimeType: "text/plain", SizeBytes: int64(len(content)),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclID, Status: "active", CreatedBy: "test", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertSourceDocument(context.Background(), doc); err != nil {
		t.Fatalf("insert source document %s: %v", docID, err)
	}
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`,
		chunkID, docID+"_knowledge", 0, content, sha256Hex([]byte(content)), nil, aclID, page, docID); err != nil {
		t.Fatalf("insert chunk %s: %v", chunkID, err)
	}
}

func importEvidenceDoc(t *testing.T, s *Service, st *store.Store, acl, filename, content string) (domain.SourceDocument, domain.Knowledge, []domain.KnowledgeChunk, []domain.Evidence) {
	t.Helper()
	ctx := context.Background()
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: filename, Data: []byte(content), ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test",
	})
	if err != nil {
		t.Fatalf("start import: %v", err)
	}
	waitFor(t, "import job ready", func() bool {
		j, e := st.GetImportJob(ctx, job.ID)
		return e == nil && (j.Status == "ready" || j.Status == "failed")
	})
	j, err := st.GetImportJob(ctx, job.ID)
	if err != nil || j.Status != "ready" {
		t.Fatalf("import job = %+v err=%v", j, err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found *domain.Knowledge
	for i := range all {
		if all[i].SourceDocumentID == doc.ID {
			found = &all[i]
		}
	}
	if found == nil {
		t.Fatalf("no knowledge produced for source %s: %+v", doc.ID, all)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, found.ID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, found.ID)
	if err != nil {
		t.Fatal(err)
	}
	return doc, *found, chunks, evs
}

func assertVerified(t *testing.T, ev domain.Evidence, wantStatus string) {
	t.Helper()
	if ev.Verification != wantStatus {
		t.Fatalf("verification = %q, want %q (evidence=%+v)", ev.Verification, wantStatus, ev)
	}
	if wantStatus == VerificationMismatch || wantStatus == VerificationSelfAttested {
		if ev.VerifiedAt != "" {
			t.Fatalf("%s evidence must not carry verified_at: %+v", wantStatus, ev)
		}
		return
	}
	if strings.TrimSpace(ev.VerifiedAt) == "" {
		t.Fatalf("verified evidence missing verified_at: %+v", ev)
	}
	if strings.TrimSpace(ev.ContentHash) == "" {
		t.Fatalf("verified evidence missing content_hash: %+v", ev)
	}
}

func TestVerifyEvidenceChainChunkSourceDigestAndRawDeletion(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	content := "Alpha deployment checklist prevents rollback. Failed releases are rolled back after review."
	doc, _, chunks, evs := importEvidenceDoc(t, s, st, acl, "release-notes.txt", content)
	if len(chunks) != 1 || len(evs) != 1 {
		t.Fatalf("import chunks/evidence = %d/%d, want 1/1", len(chunks), len(evs))
	}
	chunk := chunks[0]
	// Import-created evidence is server-verified against the actual chunk text.
	imported := evs[0]
	if imported.Verification != VerificationVerifiedChunk || imported.SourceDocumentID != doc.ID || imported.ChunkID != chunk.ID || imported.VerifiedAt == "" || imported.ContentHash == "" {
		t.Fatalf("imported evidence not server-verified: %+v", imported)
	}
	if imported.Quote != chunk.Content || !strings.Contains(chunk.Content, imported.Quote) {
		t.Fatalf("imported evidence quote %q not from chunk %q", imported.Quote, chunk.Content)
	}
	// Raw blob exists after import, then is removed. Verification must not need it.
	if _, err := os.Stat(doc.RawFileRef); err != nil {
		t.Fatalf("raw source blob missing after import: %v", err)
	}
	if err := os.Remove(doc.RawFileRef); err != nil {
		t.Fatalf("remove raw source blob: %v", err)
	}
	if _, err := os.Stat(doc.RawFileRef); !os.IsNotExist(err) {
		t.Fatalf("raw source blob still present: err=%v", err)
	}

	// 1) Chunk verification with case/whitespace-normalized quote.
	chunkEv, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "doc", ChunkID: chunk.ID,
		Quote: "  ALPHA   deployment checklist PREVENTS rollback.  ", PageNo: chunk.PageNo,
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, chunkEv, VerificationVerifiedChunk)
	if chunkEv.ChunkID != chunk.ID || chunkEv.SourceDocumentID != doc.ID {
		t.Fatalf("chunk verification did not resolve chunk/source: %+v", chunkEv)
	}
	if chunkEv.ContentHash != evidenceHashForQuote(chunkEv.Quote) {
		t.Fatalf("content_hash = %q, want hash of normalized quote %q", chunkEv.ContentHash, evidenceHashForQuote(chunkEv.Quote))
	}

	// 2) Source-document verification by id (no chunk_id).
	sourceByID, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "doc", SourceDocumentID: doc.ID,
		Quote: "Alpha deployment checklist prevents rollback.",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, sourceByID, VerificationVerifiedSource)
	if sourceByID.ChunkID != chunk.ID || sourceByID.SourceDocumentID != doc.ID {
		t.Fatalf("source verification by id did not attach chunk/source: %+v", sourceByID)
	}
	if want := evidenceHashForQuote(sourceByID.Quote); sourceByID.ContentHash != want {
		t.Fatalf("source content_hash = %q, want %q", sourceByID.ContentHash, want)
	}

	// 3) Source-document verification by ref_path (original filename).
	sourceByRef, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "doc", RefPath: doc.OriginalFilename,
		Quote: "Failed releases are rolled back after review.",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, sourceByRef, VerificationVerifiedSource)
	if sourceByRef.ChunkID != chunk.ID || sourceByRef.SourceDocumentID != doc.ID {
		t.Fatalf("source verification by ref did not attach chunk/source: %+v", sourceByRef)
	}

	// 4) Source-document verification by source_url.
	urlDoc := domain.SourceDocument{
		ID: "src_ev_url", OriginalFilename: "handbook-url.txt", SourceURL: "https://example.com/handbook.txt",
		SourceType: "url", ContentHash: "h-url", MimeType: "text/plain", SizeBytes: 10,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", CreatedAt: domain.Now(), UpdatedAt: domain.Now(),
	}
	if err := st.InsertSourceDocument(ctx, urlDoc); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`,
		"chunk_ev_url", "k_ev_url", 0, "URL handbook content mentions the canary gate.", "h-url-chunk", nil, acl, 4, urlDoc.ID); err != nil {
		t.Fatal(err)
	}
	sourceByURL, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "url", RefPath: "https://example.com/handbook.txt", Quote: "canary gate",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, sourceByURL, VerificationVerifiedSource)
	if sourceByURL.ChunkID != "chunk_ev_url" || sourceByURL.SourceDocumentID != urlDoc.ID || sourceByURL.PageNo != 4 {
		t.Fatalf("source verification by url did not attach chunk/source/page: %+v", sourceByURL)
	}

	// 5) Chat evidence against turn_conclusion digest (and content while kept).
	now := domain.Now()
	turn := domain.TurnConclusion{
		ID: "turn_ev_1", SessionID: "sess-ev-chain", TurnSeq: 1,
		ConclusionDigest: "Weekly deployment checklist prevents rollback",
		Content:          "We learned that the weekly deployment checklist prevents rollbacks after a failed release.",
		ContentHash:      "h-turn-1", ProjectID: "proj", KnowledgeDomain: "delivery",
		ACLPolicyID: acl, Status: "submitted", CreatedAt: now,
	}
	if _, created, err := st.InsertTurnConclusionIfAbsent(ctx, turn); err != nil || !created {
		t.Fatalf("insert turn: created=%v err=%v", created, err)
	}
	digestEv, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "chat", RefPath: "session:sess-ev-chain#turn-1",
		Quote: "WEEKLY   deployment checklist prevents rollback",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, digestEv, VerificationVerifiedDigest)
	if digestEv.ContentHash != evidenceHashForQuote(digestEv.Quote) {
		t.Fatalf("digest content_hash = %q, want normalized quote hash", digestEv.ContentHash)
	}
	contentEv, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "chat", RefPath: "session:sess-ev-chain#turn-1",
		Quote: "We learned that the weekly deployment checklist prevents rollbacks after a failed release.",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, contentEv, VerificationVerifiedDigest)

	// Merged range digest: turn-2..3 joined with " / ".
	for _, tc := range []domain.TurnConclusion{
		{ID: "turn_ev_2", SessionID: "sess-ev-chain", TurnSeq: 2, ConclusionDigest: "Canary deploys gate traffic", Content: "Canary deploy notes.", ContentHash: "h-turn-2", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "submitted", CreatedAt: now},
		{ID: "turn_ev_3", SessionID: "sess-ev-chain", TurnSeq: 3, ConclusionDigest: "Rollback runs in five minutes", Content: "Rollback notes.", ContentHash: "h-turn-3", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "submitted", CreatedAt: now},
	} {
		if _, created, err := st.InsertTurnConclusionIfAbsent(ctx, tc); err != nil || !created {
			t.Fatalf("insert turn %s: created=%v err=%v", tc.ID, created, err)
		}
	}
	rangeEv, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "chat", RefPath: "session:sess-ev-chain#turn-2..3",
		Quote: "Canary deploys gate traffic / Rollback runs in five minutes",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, rangeEv, VerificationVerifiedDigest)

	// Clearing the long-lived content must preserve digest verification.
	if err := st.ClearTurnConclusionContent(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	cleared, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-ev-chain", 1)
	if err != nil || cleared.Content != "" {
		t.Fatalf("turn content not cleared: %+v err=%v", cleared, err)
	}
	reverified, err := s.VerifyEvidenceChain(ctx, domain.Evidence{
		EvidenceType: "chat", RefPath: "session:sess-ev-chain#turn-1",
		Quote: "Weekly deployment checklist prevents rollback",
	}, acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, reverified, VerificationVerifiedDigest)
}

func TestVerifyEvidenceChainMismatchAndSelfAttested(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	content := "Beta source chunk says the checklist is mandatory before every release."
	doc, _, chunks, _ := importEvidenceDoc(t, s, st, acl, "beta-guide.txt", content)
	chunk := chunks[0]
	if _, err := st.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET page_no = 2 WHERE id = ?", chunk.ID); err != nil {
		t.Fatal(err)
	}
	chunk.PageNo = 2

	aclB := createSecondACL(t, st, "evidence-acl-b")
	seedSourceChunk(t, st, "src_ev_b", "chunk_ev_b", "beta-secret.txt", "Beta ACL secret chunk content.", aclB, 1)
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO turn_conclusion(id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at,acl_policy_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		"turn_ev_b", "sess-ev-b", 1, "Beta digest", "Beta content", "", "h-b", "proj", "delivery", "", "", "[]", "submitted", domain.Now(), aclB); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		ev   domain.Evidence
		acl  string
		want string
	}{
		{"missing chunk", domain.Evidence{ChunkID: "chunk_missing", Quote: content}, acl, VerificationMismatch},
		{"tampered quote on chunk", domain.Evidence{ChunkID: chunk.ID, Quote: "Release checklist is entirely optional."}, acl, VerificationMismatch},
		{"wrong claimed source document", domain.Evidence{ChunkID: chunk.ID, SourceDocumentID: "src_some_other", Quote: content}, acl, VerificationMismatch},
		{"claimed source document missing", domain.Evidence{SourceDocumentID: "src_missing", Quote: content}, acl, VerificationMismatch},
		{"quote absent from source document", domain.Evidence{SourceDocumentID: doc.ID, Quote: "text that appears nowhere"}, acl, VerificationMismatch},
		{"empty quote with source document", domain.Evidence{SourceDocumentID: doc.ID, Quote: ""}, acl, VerificationMismatch},
		{"source document ref absent from chunks", domain.Evidence{RefPath: doc.OriginalFilename, Quote: "not in the imported chunk"}, acl, VerificationMismatch},
		{"tampered content hash", domain.Evidence{ChunkID: chunk.ID, Quote: content, ContentHash: strings.Repeat("0", 64)}, acl, VerificationMismatch},
		{"wrong page number", domain.Evidence{ChunkID: chunk.ID, Quote: content, PageNo: 99}, acl, VerificationMismatch},
		{"cross-ACL chunk id", domain.Evidence{ChunkID: "chunk_ev_b", Quote: "Beta ACL secret chunk content."}, acl, VerificationMismatch},
		{"cross-ACL source document id", domain.Evidence{SourceDocumentID: "src_ev_b", Quote: "Beta ACL secret chunk content."}, acl, VerificationMismatch},
		{"cross-ACL source filename ref", domain.Evidence{RefPath: "beta-secret.txt", Quote: "Beta ACL secret chunk content."}, acl, VerificationMismatch},
		{"cross-ACL chat digest", domain.Evidence{EvidenceType: "chat", RefPath: "session:sess-ev-b#turn-1", Quote: "Beta digest"}, acl, VerificationMismatch},
		{"chat missing turn", domain.Evidence{EvidenceType: "chat", RefPath: "session:sess-ev-chain#turn-99", Quote: "digest"}, acl, VerificationMismatch},
		{"chat invalid ref", domain.Evidence{EvidenceType: "chat", RefPath: "turn-1..2", Quote: "digest"}, acl, VerificationMismatch},
		{"chat quote mismatch", domain.Evidence{EvidenceType: "chat", RefPath: "session:sess-ev-missing#turn-1", Quote: "digest"}, acl, VerificationMismatch},
		{"external manual reference self-attested", domain.Evidence{EvidenceType: "manual", RefPath: "notes://external", Quote: "External claim not stored in SEAN."}, acl, VerificationSelfAttested},
		{"unknown ref path self-attested", domain.Evidence{EvidenceType: "url", RefPath: "https://outside.example/article", Quote: "External article claim."}, acl, VerificationSelfAttested},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.VerifyEvidenceChain(ctx, tc.ev, tc.acl)
			if err != nil {
				t.Fatalf("VerifyEvidenceChain: %v", err)
			}
			assertVerified(t, got, tc.want)
		})
	}

	// A valid cross-ACL reference verifies under its own ACL.
	got, err := s.VerifyEvidenceChain(ctx, domain.Evidence{SourceDocumentID: "src_ev_b", Quote: "Beta ACL secret chunk content."}, aclB)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, got, VerificationVerifiedSource)
}

func TestEvaluateQualityGateEvidenceVerification(t *testing.T) {
	k := domain.Knowledge{
		Title: "Verified knowledge", Summary: "A normal summary.", ProjectID: "proj",
		KnowledgeDomain: "notes", ACLPolicyID: "acl", Owner: "key:test", Confidence: 0.9,
	}
	verified := domain.Evidence{ID: "ev_v", ChunkID: "chunk", EvidenceType: "doc", Quote: "q", Verification: VerificationVerifiedChunk}
	mismatch := domain.Evidence{ID: "ev_m", EvidenceType: "doc", Quote: "q", Verification: VerificationMismatch}
	selfAttested := domain.Evidence{ID: "ev_s", EvidenceType: "manual", RefPath: "notes://x", Quote: "q", Verification: VerificationSelfAttested}
	unverified := domain.Evidence{ID: "ev_u", EvidenceType: "doc", RefPath: "doc", Quote: "q"}

	cases := []struct {
		name string
		ev   []domain.Evidence
		want bool
	}{
		{"verified chunk passes", []domain.Evidence{verified}, true},
		{"verified source passes", []domain.Evidence{{ID: "ev_src", Verification: VerificationVerifiedSource, Quote: "q", RefPath: "file"}}, true},
		{"verified digest passes", []domain.Evidence{{ID: "ev_dig", Verification: VerificationVerifiedDigest, Quote: "q", RefPath: "session:s#turn-1"}}, true},
		{"verified plus self-attested supplemental passes", []domain.Evidence{verified, selfAttested}, true},
		{"self-attested only fails", []domain.Evidence{selfAttested}, false},
		{"mismatch fails", []domain.Evidence{mismatch}, false},
		{"verified plus mismatch fails", []domain.Evidence{verified, mismatch}, false},
		{"missing verification status fails", []domain.Evidence{unverified}, false},
		{"missing evidence fails", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := EvaluateQualityGate(k, tc.ev, 0.7)
			if d.Passed != tc.want {
				t.Fatalf("passed = %v, want %v (reasons=%v)", d.Passed, tc.want, d.Reasons)
			}
		})
	}
}

func openTicketFor(t *testing.T, st *store.Store, knowledgeID string) domain.DecisionTicket {
	t.Helper()
	tickets, err := st.ListDecisionTickets(context.Background(), "open", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		if tk.KnowledgeID == knowledgeID && tk.Kind == "quality_gate" {
			return tk
		}
	}
	t.Fatalf("no open quality_gate ticket for %s: %+v", knowledgeID, tickets)
	return domain.DecisionTicket{}
}

func TestProposeEvidenceVerificationPersistedAndGated(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)

	// 1) Verified chunk evidence auto-publishes and persists the chain fields.
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Deployment runbook", Summary: "Deployment runbooks require a canary gate and rollback rehearsal.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 1.0,
		Evidence: testProposalEvidence(),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "active" {
		t.Fatalf("verified proposal status = %q, want active", res.Status)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, res.KnowledgeID)
	if err != nil || len(evs) != 1 {
		t.Fatalf("persisted evidence = %+v err=%v, want 1", evs, err)
	}
	assertVerified(t, evs[0], VerificationVerifiedChunk)
	if evs[0].ChunkID != testFixtureChunkID || evs[0].SourceDocumentID != testFixtureSourceDocID || evs[0].Quote != testFixtureQuote {
		t.Fatalf("persisted evidence chain fields = %+v", evs[0])
	}
	if evs[0].ContentHash != evidenceHashForQuote(testFixtureQuote) {
		t.Fatalf("persisted content_hash = %q", evs[0].ContentHash)
	}

	// 2) Verified + self-attested supplemental evidence can still publish.
	res, err = s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Incident retro archive", Summary: "Incident retrospectives are archived within two business days.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.9,
		Evidence: append(testProposalEvidence(), ProposeEvidence{EvidenceType: "manual", RefPath: "notes://external", Quote: "supplemental claim"}),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "active" {
		t.Fatalf("verified + self-attested status = %q, want active", res.Status)
	}

	// 3) Quote tampering is persisted as mismatch and fails the gate.
	tampered, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Release branch naming", Summary: "Release branch naming follows the calendar week convention.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 1.0,
		Evidence: []ProposeEvidence{{
			EvidenceType: "doc", RefPath: testFixtureFilename, Quote: "This sentence is not in the chunk.",
			ChunkID: testFixtureChunkID, SourceDocumentID: testFixtureSourceDocID,
		}},
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if tampered.Status != "provisional" {
		t.Fatalf("tampered proposal status = %q, want provisional", tampered.Status)
	}
	tamperedEvs, err := st.GetEvidenceForKnowledge(ctx, tampered.KnowledgeID)
	if err != nil || len(tamperedEvs) != 1 {
		t.Fatalf("tampered evidence = %+v err=%v", tamperedEvs, err)
	}
	assertVerified(t, tamperedEvs[0], VerificationMismatch)
	if tk := openTicketFor(t, st, tampered.KnowledgeID); !strings.Contains(tk.Reason, "mismatch") {
		t.Fatalf("tampered ticket reason = %q, want mismatch", tk.Reason)
	}

	// 4) A mismatch alongside verified evidence must also fail.
	mixed, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "On-call handover", Summary: "On-call handover notes are posted before each night shift.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.95,
		Evidence: append(testProposalEvidence(), ProposeEvidence{EvidenceType: "doc", Quote: "tampered second quote", ChunkID: testFixtureChunkID}),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if mixed.Status != "provisional" {
		t.Fatalf("mixed verified+mismatch status = %q, want provisional", mixed.Status)
	}
	mixedEvs, err := st.GetEvidenceForKnowledge(ctx, mixed.KnowledgeID)
	if err != nil || len(mixedEvs) != 2 {
		t.Fatalf("mixed evidence = %+v err=%v", mixedEvs, err)
	}
	statuses := map[string]int{}
	for _, ev := range mixedEvs {
		statuses[ev.Verification]++
	}
	if statuses[VerificationVerifiedChunk] != 1 || statuses[VerificationMismatch] != 1 {
		t.Fatalf("mixed verification statuses = %v", statuses)
	}
	if tk := openTicketFor(t, st, mixed.KnowledgeID); !strings.Contains(tk.Reason, "mismatch") {
		t.Fatalf("mixed ticket reason = %q, want mismatch", tk.Reason)
	}

	// 5) Self-attested-only evidence cannot auto-publish even at confidence 1.0,
	// but stays reviewable and can be human-approved.
	self, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Workshop certificates", Summary: "External workshop attendance certificates are tracked in the shared drive.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 1.0,
		Evidence: []ProposeEvidence{{EvidenceType: "manual", RefPath: "notes://external", Quote: "External claim not in SEAN."}},
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if self.Status != "provisional" {
		t.Fatalf("self-attested status = %q, want provisional", self.Status)
	}
	selfEvs, err := st.GetEvidenceForKnowledge(ctx, self.KnowledgeID)
	if err != nil || len(selfEvs) != 1 {
		t.Fatalf("self-attested evidence = %+v err=%v", selfEvs, err)
	}
	assertVerified(t, selfEvs[0], VerificationSelfAttested)
	if selfEvs[0].VerifiedAt != "" {
		t.Fatalf("self-attested evidence fabricated verified_at: %+v", selfEvs[0])
	}
	ticket := openTicketFor(t, st, self.KnowledgeID)
	if !strings.Contains(ticket.Reason, "verified") || !strings.Contains(ticket.Reason, "self-attested") {
		t.Fatalf("self-attested ticket reason = %q, want verified/self-attested guidance", ticket.Reason)
	}
	if err := s.DecideKnowledge(ctx, self.KnowledgeID, ticket.ID, "approve", "admin", "reviewed external claim"); err != nil {
		t.Fatalf("human review approval: %v", err)
	}
	approved, err := st.GetKnowledge(ctx, self.KnowledgeID)
	if err != nil || approved.Status != "active" {
		t.Fatalf("approved self-attested knowledge = %+v err=%v, want active", approved, err)
	}
}

func TestProposeAfterRawFileDeletedStillVerifies(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	content := "Gamma import content that remains verifiable after the raw blob is removed."
	doc, _, chunks, _ := importEvidenceDoc(t, s, st, acl, "gamma.txt", content)
	if err := os.Remove(doc.RawFileRef); err != nil {
		t.Fatalf("remove raw blob: %v", err)
	}
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Verified after raw deletion", Summary: "Proposal backed by a chunk whose raw source file was deleted.",
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual", Confidence: 0.9,
		Evidence: []ProposeEvidence{{EvidenceType: "doc", RefPath: doc.OriginalFilename, Quote: "raw blob is removed", ChunkID: chunks[0].ID, SourceDocumentID: doc.ID}},
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "active" {
		t.Fatalf("proposal after raw deletion status = %q, want active", res.Status)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, res.KnowledgeID)
	if err != nil || len(evs) != 1 {
		t.Fatalf("evidence = %+v err=%v", evs, err)
	}
	assertVerified(t, evs[0], VerificationVerifiedChunk)
	if evs[0].SourceDocumentID != doc.ID || evs[0].ChunkID != chunks[0].ID {
		t.Fatalf("persisted evidence chain = %+v", evs[0])
	}
}

func TestDistillationEvidenceVerifiedDigestSurvivesContentClear(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.LLM = llm.NewClient(llm.Config{APIBase: newReusableLLMServer(t).URL})
	s.MVP.ReusableMinConfidence = 0.7
	insertTestAPIKey(t, st, "key_ev_chat", acl)

	digest := "Weekly deployment checklist prevents rollback"
	if _, err := s.SubmitTurnConclusion(ctx, TurnEventInput{
		SessionID: "sess-ev-distill", TurnSeq: 1, ConclusionDigest: digest,
		Content:   "We learned that the weekly deployment checklist prevents rollbacks after a failed release.",
		ProjectID: "proj", KnowledgeDomain: "delivery",
	}, "key_ev_chat", acl); err != nil {
		t.Fatalf("submit turn: %v", err)
	}
	waitFor(t, "distillation done", func() bool {
		task, err := st.FindDistillationTask(ctx, "sess-ev-distill", 1)
		return err == nil && task.Status == "done"
	})
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("distilled knowledge = %+v err=%v, want 1", all, err)
	}
	if all[0].Status != "active" {
		t.Fatalf("distilled knowledge status = %q, want active", all[0].Status)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, all[0].ID)
	if err != nil || len(evs) != 1 {
		t.Fatalf("distilled evidence = %+v err=%v", evs, err)
	}
	if evs[0].EvidenceType != "chat" || evs[0].RefPath != "session:sess-ev-distill#turn-1" || evs[0].Quote != digest {
		t.Fatalf("distilled evidence ref/quote = %+v", evs[0])
	}
	assertVerified(t, evs[0], VerificationVerifiedDigest)
	// Raw content is cleared after distillation; the digest quote must still
	// re-verify against the retained turn_conclusion row.
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-ev-distill", 1)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Content != "" || turn.ConclusionDigest != digest {
		t.Fatalf("turn after distillation = %+v, want cleared content and preserved digest", turn)
	}
	reverified, err := s.VerifyEvidenceChain(ctx, evs[0], acl)
	if err != nil {
		t.Fatal(err)
	}
	assertVerified(t, reverified, VerificationVerifiedDigest)
	if reverified.ContentHash != evidenceHashForQuote(digest) {
		t.Fatalf("re-verified digest hash = %q, want %q", reverified.ContentHash, evidenceHashForQuote(digest))
	}
}
