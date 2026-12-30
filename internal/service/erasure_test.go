package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/wiki"
)

func r05Exec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func r05Count(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func r05WantCount(t *testing.T, st *store.Store, want int, query string, args ...any) {
	t.Helper()
	if got := r05Count(t, st, query, args...); got != want {
		t.Fatalf("count for %q args=%v = %d, want %d", query, args, got, want)
	}
}

// TestDeleteKnowledgeErasesAllResiduals seeds every table/artifact that can
// reference a knowledge item, then proves a single DeleteKnowledge removes all
// of them, scrubs search/hint payloads, unlinks the wiki page, deletes the
// orphaned source document/raw file/import job, and leaves another knowledge
// item untouched.
func TestDeleteKnowledgeErasesAllResiduals(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if s.Wiki == nil {
		t.Fatal("wiki store unavailable: git is required for wiki erasure coverage")
	}
	now := domain.Now()

	// Source document + raw file + import job owned only by k_r05.
	rawDir := filepath.Join(s.Cfg.DataDir, "sources")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawPath := filepath.Join(rawDir, "src_r05.blob")
	if err := os.WriteFile(rawPath, []byte("raw source bytes that must be erased"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := domain.SourceDocument{ID: "src_r05", OriginalFilename: "r05.txt", SourceType: "upload", ContentHash: "hash-src-r05", MimeType: "text/plain", SizeBytes: 36, RawFileRef: rawPath, ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", CreatedBy: "test", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertSourceDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertImportJob(ctx, domain.SourceImportJob{ID: "job_r05", SourceDocumentID: "src_r05", Status: "ready", TriggeredBy: "test", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	k := domain.Knowledge{ID: "k_r05", NodeID: "k_r05", Title: "R05 erase title", Summary: "R05 erase summary secret body", ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "doc", SourceDocumentID: "src_r05", Version: 1, SourceSessionID: "sess-r05", CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "chunk_r05", KnowledgeID: "k_r05", ChunkIndex: 0, Content: "R05 erase chunk body", ContentHash: "h-r05", ACLPolicyID: acl, PageNo: 1, SourceDocID: "src_r05"}
	ev := domain.Evidence{ID: "ev_r05", KnowledgeID: "k_r05", ChunkID: "chunk_r05", EvidenceType: "doc", RefPath: "r05.txt", PageNo: 1, Quote: "R05 erase chunk body", SourceDocumentID: "src_r05", ContentHash: "h-r05", Verification: VerificationVerifiedChunk, VerifiedAt: now}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "admin"); err != nil {
		t.Fatal(err)
	}
	kKeep := domain.Knowledge{ID: "k_keep", NodeID: "k_keep", Title: "Keep title", Summary: "Keep summary", ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	kKeepChunk := domain.KnowledgeChunk{ID: "chunk_keep", KnowledgeID: "k_keep", ChunkIndex: 0, Content: "Keep chunk", ContentHash: "h-keep", ACLPolicyID: acl}
	if err := st.SaveKnowledgeBundle(ctx, kKeep, []domain.KnowledgeChunk{kKeepChunk}, nil, "admin"); err != nil {
		t.Fatal(err)
	}

	// R-04 version chunk snapshot (the table r04 adds; erased here).
	r05Exec(t, st, `INSERT INTO knowledge_version_chunk(knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"k_r05", 1, "chunk_r05", 0, "R05 erase chunk body", "h-r05", nil, acl, 1, "src_r05")
	r05Exec(t, st, `INSERT INTO knowledge_version_chunk(knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"k_keep", 1, "chunk_keep", 0, "Keep chunk", "h-keep", nil, acl, 0, "")

	// Wiki read models, drafts and change events.
	if err := st.UpsertWikiSummaryCard(ctx, k); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertWikiSummaryCard(ctx, kKeep); err != nil {
		t.Fatal(err)
	}
	r05Exec(t, st, `INSERT INTO wiki_draft(id,knowledge_id,node_id,content,base_commit,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, "wd_r05", "k_r05", "k_r05", "draft body", "", "draft", now, now)
	r05Exec(t, st, `INSERT INTO wiki_draft(id,knowledge_id,node_id,content,base_commit,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, "wd_keep", "k_keep", "k_keep", "keep draft", "", "draft", now, now)
	if err := st.InsertWikiChangeEvent(ctx, store.WikiChangeEvent{ID: "wce_r05", KnowledgeID: "k_r05", Kind: "update", ProjectID: "proj", KnowledgeDomain: "notes", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiChangeEvent(ctx, store.WikiChangeEvent{ID: "wce_keep", KnowledgeID: "k_keep", Kind: "update", ProjectID: "proj", KnowledgeDomain: "notes", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Classification and conflicts (both sides of the relation).
	if err := st.InsertKnowledgeClassification(ctx, domain.KnowledgeClassification{ID: "kc_r05", KnowledgeID: "k_r05", ProjectID: "proj", KnowledgeDomain: "notes", Source: "test", Confidence: 0.9, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertKnowledgeClassification(ctx, domain.KnowledgeClassification{ID: "kc_keep", KnowledgeID: "k_keep", ProjectID: "proj", KnowledgeDomain: "notes", Source: "test", Confidence: 0.9, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []domain.KnowledgeConflict{
		{ID: "cf_r05_a", KnowledgeID: "k_r05", OtherKnowledgeID: "k_keep", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", CreatedAt: now},
		{ID: "cf_r05_b", KnowledgeID: "k_keep", OtherKnowledgeID: "k_r05", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", CreatedAt: now},
		{ID: "cf_keep", KnowledgeID: "k_keep", OtherKnowledgeID: "k_keep", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", CreatedAt: now},
	} {
		if err := st.InsertKnowledgeConflict(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	// Decision tickets.
	if err := st.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: "ticket_r05", KnowledgeID: "k_r05", Kind: "quality_gate", Reason: "erase me", Status: "open", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: "ticket_keep", KnowledgeID: "k_keep", Kind: "quality_gate", Reason: "keep me", Status: "open", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Activation graph state (node, edges, co-occurrence in both directions).
	if err := st.UpsertActivationNode(ctx, "k_r05", "knowledge"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationNode(ctx, "k_keep", "knowledge"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{ID: "edge_r05", SrcID: "k_r05", DstID: "k_keep", EdgeType: "explicit_link", Weight: 0.8, Source: "explicit", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.IncrementActivationCooccurrence(ctx, "k_r05", "k_keep"); err != nil {
		t.Fatal(err)
	}
	if err := st.IncrementActivationCooccurrence(ctx, "k_keep", "k_r05"); err != nil {
		t.Fatal(err)
	}

	// Search payloads and feedback: one valid event, one invalid-JSON event, one
	// unrelated event that must remain byte-for-byte untouched.
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_r05", SessionID: "sess-other", APIKeyID: "key", Results: `[{"knowledge_id":"k_r05","activation_only":true},{"knowledge_id":"k_keep"}]`, ResultCount: 2, ActivationOnlyCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_r05_invalid", SessionID: "sess-other", Results: `not-json k_r05`, ResultCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_keep", SessionID: "sess-other", Results: `[{"knowledge_id":"k_keep"}]`, ResultCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_r05", []domain.SearchFeedback{
		{ID: "sf_r05", SearchID: "srch_r05", KnowledgeID: "k_r05", Verdict: "adopted", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
		{ID: "sf_r05_keep", SearchID: "srch_r05", KnowledgeID: "k_keep", Verdict: "unused", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}

	// Hint payloads (valid + invalid JSON) with derived title/summary text.
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_r05", SessionID: "sess-other", TurnID: "t1", Query: "q", Hints: `[{"knowledge_id":"k_r05","title":"R05 erase title","summary_short":"secret"},{"knowledge_id":"k_keep","title":"Keep title","summary_short":"keep"}]`, HintCount: 2, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_r05_invalid", SessionID: "sess-other", TurnID: "t2", Hints: `{bad k_r05`, HintCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Wiki pages.
	if _, err := s.Wiki.Write("k_r05", "wiki page secret body", map[string]string{"title": "R05 erase title"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Wiki.Write("k_keep", "keep wiki page", map[string]string{"title": "Keep title"}); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteKnowledge(ctx, "k_r05", "admin"); err != nil {
		t.Fatalf("DeleteKnowledge: %v", err)
	}

	// Knowledge + directly derived rows are gone, kept item remains.
	if _, err := st.GetKnowledge(ctx, "k_r05"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("knowledge row still present: %v", err)
	}
	if _, err := st.GetKnowledge(ctx, "k_keep"); err != nil {
		t.Fatalf("other knowledge removed: %v", err)
	}
	for _, tc := range []struct {
		query string
		args  []any
	}{
		{"SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM wiki_draft WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM wiki_change_event WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM knowledge_classification WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM knowledge_conflict WHERE knowledge_id = ? OR other_knowledge_id = ?", []any{"k_r05", "k_r05"}},
		{"SELECT COUNT(*) FROM search_feedback WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM decision_ticket WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM activation_edge WHERE src_id = ? OR dst_id = ?", []any{"k_r05", "k_r05"}},
		{"SELECT COUNT(*) FROM activation_node WHERE node_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM activation_cooccurrence WHERE src_id = ? OR dst_id = ?", []any{"k_r05", "k_r05"}},
		{"SELECT COUNT(*) FROM knowledge_version WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM knowledge_chunk WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM evidence WHERE knowledge_id = ?", []any{"k_r05"}},
		{"SELECT COUNT(*) FROM knowledge WHERE id = ?", []any{"k_r05"}},
	} {
		r05WantCount(t, st, 0, tc.query, tc.args...)
	}
	// Kept rows are untouched.
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM wiki_draft WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM wiki_change_event WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM knowledge_classification WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM decision_ticket WHERE knowledge_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM activation_node WHERE node_id = ?", "k_keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM knowledge_chunk WHERE knowledge_id = ?", "k_keep")

	// search_event.results scrubbed and counts decremented; invalid JSON skipped.
	evAfter, err := st.GetSearchEvent(ctx, "srch_r05")
	if err != nil {
		t.Fatal(err)
	}
	var refs []domain.SearchResultRef
	if err := json.Unmarshal([]byte(evAfter.Results), &refs); err != nil {
		t.Fatalf("scrubbed results invalid JSON: %v (%q)", err, evAfter.Results)
	}
	if len(refs) != 1 || refs[0].KnowledgeID != "k_keep" {
		t.Fatalf("scrubbed results = %+v, want only k_keep", refs)
	}
	if evAfter.ResultCount != 1 || evAfter.ActivationOnlyCount != 0 {
		t.Fatalf("scrubbed counts = result_count:%d activation_only_count:%d, want 1/0", evAfter.ResultCount, evAfter.ActivationOnlyCount)
	}
	if strings.Contains(evAfter.Results, "k_r05") {
		t.Fatalf("scrubbed results still mention erased id: %q", evAfter.Results)
	}
	invalidEv, err := st.GetSearchEvent(ctx, "srch_r05_invalid")
	if err != nil {
		t.Fatal(err)
	}
	if invalidEv.Results != `not-json k_r05` || invalidEv.ResultCount != 1 {
		t.Fatalf("invalid-JSON search event was modified: %+v", invalidEv)
	}
	keepEv, err := st.GetSearchEvent(ctx, "srch_keep")
	if err != nil {
		t.Fatal(err)
	}
	if keepEv.Results != `[{"knowledge_id":"k_keep"}]` || keepEv.ResultCount != 1 {
		t.Fatalf("unrelated search event was modified: %+v", keepEv)
	}
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM search_feedback WHERE search_id = ?", "srch_r05")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM search_feedback WHERE id = ?", "sf_r05_keep")

	// wiki_hint_event payload scrubbed; invalid JSON skipped.
	hintEv, err := st.GetWikiHintEvent(ctx, "hint_r05")
	if err != nil {
		t.Fatal(err)
	}
	hints, err := store.HintsDecode(hintEv.Hints)
	if err != nil {
		t.Fatalf("scrubbed hints invalid JSON: %v (%q)", err, hintEv.Hints)
	}
	if len(hints) != 1 || hints[0].KnowledgeID != "k_keep" || hintEv.HintCount != 1 {
		t.Fatalf("scrubbed hints = %+v hint_count=%d, want only k_keep/1", hints, hintEv.HintCount)
	}
	if strings.Contains(hintEv.Hints, "k_r05") || strings.Contains(hintEv.Hints, "secret") {
		t.Fatalf("scrubbed hints still contain erased data: %q", hintEv.Hints)
	}
	invalidHint, err := st.GetWikiHintEvent(ctx, "hint_r05_invalid")
	if err != nil {
		t.Fatal(err)
	}
	if invalidHint.Hints != `{bad k_r05` || invalidHint.HintCount != 1 {
		t.Fatalf("invalid-JSON hint event was modified: %+v", invalidHint)
	}

	// Wiki page unlinked, kept page remains.
	if _, _, err := s.Wiki.Read("k_r05"); !errors.Is(err, wiki.ErrNotFound) {
		t.Fatalf("wiki page for erased knowledge still readable: %v", err)
	}
	if content, _, err := s.Wiki.Read("k_keep"); err != nil || content != "keep wiki page" {
		t.Fatalf("kept wiki page = %q err=%v, want keep wiki page", content, err)
	}
	nodes, err := s.Wiki.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.NodeID == "k_r05" {
			t.Fatal("erased node still listed in wiki")
		}
	}

	// Source document, its raw file and import jobs are removed when no other
	// knowledge references the source document.
	if _, err := st.GetSourceDocument(ctx, "src_r05"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("source document still present: %v", err)
	}
	if _, err := st.GetImportJob(ctx, "job_r05"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("source import job still present: %v", err)
	}
	if _, err := os.Stat(rawPath); !os.IsNotExist(err) {
		t.Fatalf("raw source file still exists: %v", err)
	}

	// Audit records the erase with cleanup details.
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	var eraseDetail string
	for _, e := range events {
		if e.Action == "knowledge_delete" && e.ResourceID == "k_r05" {
			eraseDetail = e.Detail
		}
	}
	if eraseDetail == "" {
		t.Fatal("missing knowledge_delete audit event")
	}
	for _, want := range []string{"source_document_deleted=true", "source_file_removed=true", "wiki_page_deleted=true", "search_refs_scrubbed=1", "hint_refs_scrubbed=1"} {
		if !strings.Contains(eraseDetail, want) {
			t.Fatalf("audit detail %q missing %q", eraseDetail, want)
		}
	}
	// No surviving row or payload should still mention the erased knowledge id.
	for _, query := range []string{
		"SELECT COUNT(*) FROM wiki_draft WHERE content LIKE '%k_r05%' OR node_id = 'k_r05'",
		"SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = 'k_r05' OR summary LIKE '%R05 erase%'",
		"SELECT COUNT(*) FROM wiki_hint_event WHERE hints LIKE '%R05 erase%'",
		"SELECT COUNT(*) FROM search_event WHERE results LIKE '%k_r05%' AND id <> 'srch_r05_invalid'",
	} {
		r05WantCount(t, st, 0, query)
	}
}

func TestDeleteKnowledgeKeepsSharedSourceUntilLastReference(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := domain.Now()
	rawDir := filepath.Join(s.Cfg.DataDir, "sources")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawPath := filepath.Join(rawDir, "src_shared.blob")
	if err := os.WriteFile(rawPath, []byte("shared source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSourceDocument(ctx, domain.SourceDocument{ID: "src_shared", OriginalFilename: "shared.txt", SourceType: "upload", ContentHash: "hash-shared", MimeType: "text/plain", SizeBytes: 13, RawFileRef: rawPath, ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", CreatedBy: "test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertImportJob(ctx, domain.SourceImportJob{ID: "job_shared", SourceDocumentID: "src_shared", Status: "ready", TriggeredBy: "test", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"k_shared_a", "k_shared_b"} {
		k := domain.Knowledge{ID: id, NodeID: id, Title: "Shared " + id, Summary: "summary", ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "doc", SourceDocumentID: "src_shared", Version: 1, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_chunk", KnowledgeID: id, ChunkIndex: i, Content: "shared chunk", ContentHash: "h", ACLPolicyID: acl, SourceDocID: "src_shared"}
		ev := domain.Evidence{ID: id + "_ev", KnowledgeID: id, ChunkID: ch.ID, EvidenceType: "doc", RefPath: "shared.txt", Quote: "shared chunk", SourceDocumentID: "src_shared", Verification: VerificationVerifiedChunk, VerifiedAt: now}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "admin"); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.DeleteKnowledge(ctx, "k_shared_a", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSourceDocument(ctx, "src_shared"); err != nil {
		t.Fatalf("shared source removed while another knowledge references it: %v", err)
	}
	if _, err := st.GetImportJob(ctx, "job_shared"); err != nil {
		t.Fatalf("shared import job removed while another knowledge references it: %v", err)
	}
	if _, err := os.Stat(rawPath); err != nil {
		t.Fatalf("shared raw file removed while another knowledge references it: %v", err)
	}

	if err := s.DeleteKnowledge(ctx, "k_shared_b", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSourceDocument(ctx, "src_shared"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("source document survived last reference erase: %v", err)
	}
	if _, err := st.GetImportJob(ctx, "job_shared"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("import job survived last reference erase: %v", err)
	}
	if _, err := os.Stat(rawPath); !os.IsNotExist(err) {
		t.Fatalf("raw source file survived last reference erase: %v", err)
	}
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM knowledge WHERE source_document_id = ?", "src_shared")
}

func TestDeleteKnowledgeRemovesFromSearchIndex(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	res, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "ZephyrR05 index marker", Summary: "ZephyrR05 erasure marker ensures the knowledge item is indexed before deletion and gone afterwards.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence(),
	}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	find := func() bool {
		resp, err := s.SearchKnowledge(ctx, "ZephyrR05 erasure marker", SearchOptions{TopK: 10}, []string{acl})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range resp.Results {
			if item.KnowledgeID == res.KnowledgeID {
				return true
			}
		}
		return false
	}
	if !find() {
		t.Fatalf("proposed knowledge %s not found in search index before erase", res.KnowledgeID)
	}
	if err := s.DeleteKnowledge(ctx, res.KnowledgeID, "admin"); err != nil {
		t.Fatal(err)
	}
	if find() {
		t.Fatalf("erased knowledge %s still returned by search", res.KnowledgeID)
	}
}

func TestDeleteSessionCountsAndIdempotency(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if s.Wiki == nil {
		t.Fatal("wiki store unavailable: git is required for session erase coverage")
	}
	now := domain.Now()

	kSess := domain.Knowledge{ID: "k_sess_r05", NodeID: "k_sess_r05", Title: "Session knowledge", Summary: "session knowledge summary", ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "hybrid", Version: 1, SourceSessionID: "sess-r05", CreatedAt: now, UpdatedAt: now}
	kSessChunk := domain.KnowledgeChunk{ID: "chunk_sess_r05", KnowledgeID: "k_sess_r05", ChunkIndex: 0, Content: "session knowledge chunk", ContentHash: "h-sess", ACLPolicyID: acl}
	if err := st.SaveKnowledgeBundle(ctx, kSess, []domain.KnowledgeChunk{kSessChunk}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	kKeep := domain.Knowledge{ID: "k_other_r05", NodeID: "k_other_r05", Title: "Other session knowledge", Summary: "other summary", ProjectID: "proj", KnowledgeDomain: "notes", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "hybrid", Version: 1, SourceSessionID: "sess-keep", CreatedAt: now, UpdatedAt: now}
	kKeepChunk := domain.KnowledgeChunk{ID: "chunk_other_r05", KnowledgeID: "k_other_r05", ChunkIndex: 0, Content: "other chunk", ContentHash: "h-other", ACLPolicyID: acl}
	if err := st.SaveKnowledgeBundle(ctx, kKeep, []domain.KnowledgeChunk{kKeepChunk}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertWikiSummaryCard(ctx, kSess); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertWikiSummaryCard(ctx, kKeep); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Wiki.Write("k_sess_r05", "session wiki page", map[string]string{"title": "Session knowledge"}); err != nil {
		t.Fatal(err)
	}

	// Session artifacts for the session being deleted.
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "tc_sess_r05", SessionID: "sess-r05", TurnSeq: 1, ConclusionDigest: "digest", Content: "raw content", ContentHash: "h-tc", Status: "distilled", CreatedAt: now, ACLPolicyID: acl}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDistillationTask(ctx, domain.DistillationTask{ID: "dt_sess_r05", SessionID: "sess-r05", TurnSeq: 1, Status: "done", CreatedAt: now, UpdatedAt: now, ACLPolicyID: acl}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionState(ctx, "sess-r05", 1); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_sess_r05", SessionID: "sess-r05", APIKeyID: "key", Results: `[{"knowledge_id":"k_sess_r05"},{"knowledge_id":"k_other_r05"}]`, ResultCount: 2, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_sess_r05", []domain.SearchFeedback{
		{ID: "sf_sess_r05_erased", SearchID: "srch_sess_r05", KnowledgeID: "k_sess_r05", Verdict: "adopted", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
		{ID: "sf_sess_r05_other", SearchID: "srch_sess_r05", KnowledgeID: "k_other_r05", Verdict: "unused", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_sess_r05", SessionID: "sess-r05", TurnID: "t1", Hints: `[{"knowledge_id":"k_sess_r05","title":"Session knowledge","summary_short":"session"}]`, HintCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "sess-r05", TurnID: "t1", Platform: "test", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: "ticket_sess_r05", KnowledgeID: "k_sess_r05", Kind: "quality_gate", Status: "open", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Control session artifacts that must survive.
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "tc_keep_r05", SessionID: "sess-keep", TurnSeq: 1, ConclusionDigest: "keep digest", Content: "keep content", ContentHash: "h-tc-keep", Status: "distilled", CreatedAt: now, ACLPolicyID: acl}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDistillationTask(ctx, domain.DistillationTask{ID: "dt_keep_r05", SessionID: "sess-keep", TurnSeq: 1, Status: "done", CreatedAt: now, UpdatedAt: now, ACLPolicyID: acl}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionState(ctx, "sess-keep", 1); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_keep_r05", SessionID: "sess-keep", APIKeyID: "key", Results: `[{"knowledge_id":"k_other_r05"}]`, ResultCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_keep_r05", []domain.SearchFeedback{{ID: "sf_keep_r05", SearchID: "srch_keep_r05", KnowledgeID: "k_other_r05", Verdict: "adopted", TaskOutcome: "success", CreatedAt: now, UpdatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_keep_r05", SessionID: "sess-keep", TurnID: "t1", Hints: `[{"knowledge_id":"k_other_r05","title":"Other session knowledge","summary_short":"other"}]`, HintCount: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentTurn(ctx, domain.AgentTurn{SessionID: "sess-keep", TurnID: "t1", Platform: "test", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	res, err := s.DeleteSession(ctx, "sess-r05", "admin")
	if err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	want := SessionDeleteCounts{Knowledge: 1, TurnConclusions: 1, DistillationTasks: 1, SessionState: 1, SearchEvents: 1, SearchFeedback: 1, WikiHintEvents: 1, AgentTurns: 1}
	if res.SessionID != "sess-r05" || res.Deleted != want {
		t.Fatalf("DeleteSession result = %+v, want deleted=%+v", res, want)
	}
	// Erased session's knowledge and artifacts are gone.
	if _, err := st.GetKnowledge(ctx, "k_sess_r05"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session knowledge survived: %v", err)
	}
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = ?", "k_sess_r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM decision_ticket WHERE knowledge_id = ?", "k_sess_r05")
	if _, _, err := s.Wiki.Read("k_sess_r05"); !errors.Is(err, wiki.ErrNotFound) {
		t.Fatalf("session wiki page survived: %v", err)
	}
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM turn_conclusion WHERE session_id = ?", "sess-r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM distillation_task WHERE session_id = ?", "sess-r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM session_state WHERE session_id = ?", "sess-r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM search_event WHERE session_id = ?", "sess-r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM search_feedback WHERE search_id = ?", "srch_sess_r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM wiki_hint_event WHERE session_id = ?", "sess-r05")
	r05WantCount(t, st, 0, "SELECT COUNT(*) FROM agent_turn WHERE session_id = ?", "sess-r05")

	// Control session and knowledge/artifacts are untouched.
	if _, err := st.GetKnowledge(ctx, "k_other_r05"); err != nil {
		t.Fatalf("other session knowledge removed: %v", err)
	}
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM wiki_summary_card WHERE knowledge_id = ?", "k_other_r05")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM turn_conclusion WHERE session_id = ?", "sess-keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM distillation_task WHERE session_id = ?", "sess-keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM session_state WHERE session_id = ?", "sess-keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM search_event WHERE session_id = ?", "sess-keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM search_feedback WHERE search_id = ?", "srch_keep_r05")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM wiki_hint_event WHERE session_id = ?", "sess-keep")
	r05WantCount(t, st, 1, "SELECT COUNT(*) FROM agent_turn WHERE session_id = ?", "sess-keep")

	// Audit has a session_delete event for the first call.
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	firstDetail := ""
	for _, e := range events {
		if e.Action == "session_delete" && e.ResourceID == "sess-r05" {
			firstDetail = e.Detail
		}
	}
	if !strings.Contains(firstDetail, "knowledge=1") || !strings.Contains(firstDetail, "search_events=1") || !strings.Contains(firstDetail, "search_feedback=1") {
		t.Fatalf("session_delete audit detail = %q", firstDetail)
	}

	// Second call is idempotent: zero counts and no error.
	res2, err := s.DeleteSession(ctx, "sess-r05", "admin")
	if err != nil {
		t.Fatalf("second DeleteSession: %v", err)
	}
	if res2.Deleted != (SessionDeleteCounts{}) {
		t.Fatalf("second DeleteSession counts = %+v, want zero", res2.Deleted)
	}
	// Unknown session is also a zero-count success.
	res3, err := s.DeleteSession(ctx, "sess-never-existed", "admin")
	if err != nil {
		t.Fatalf("unknown DeleteSession: %v", err)
	}
	if res3.Deleted != (SessionDeleteCounts{}) {
		t.Fatalf("unknown DeleteSession counts = %+v, want zero", res3.Deleted)
	}
}
