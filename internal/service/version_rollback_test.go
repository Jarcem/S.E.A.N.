package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

func rollbackWrapChunks(s *Service, id, acl, sourcePrefix string, contents ...string) []domain.KnowledgeChunk {
	out := make([]domain.KnowledgeChunk, len(contents))
	for i, content := range contents {
		out[i] = domain.KnowledgeChunk{
			ID: fmt.Sprintf("%s_chunk%d", id, i), KnowledgeID: id, ChunkIndex: i,
			Content: content, ContentHash: sha256Hex([]byte(content)),
			Embedding: testEmbedF32(s, content), ACLPolicyID: acl,
			PageNo: i + 1, SourceDocID: sourcePrefix + id,
		}
	}
	return out
}

// seedRollbackKnowledge inserts an active knowledge item with real embeddings
// and one verified chunk evidence item so edit flows pass the quality gate.
func seedRollbackKnowledge(t *testing.T, s *Service, id, acl, title, summary, status string, contents ...string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id, Title: title, Summary: summary,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
		Status: status, Confidence: 0.9, SourceType: "manual", Version: 1, Owner: "owner",
		CreatedAt: now, UpdatedAt: now,
	}
	chunks := rollbackWrapChunks(s, id, acl, "doc-", contents...)
	var evidence []domain.Evidence
	if len(chunks) > 0 {
		evidence = []domain.Evidence{{
			ID: id + "_ev", KnowledgeID: id, ChunkID: chunks[0].ID, EvidenceType: "doc",
			RefPath: "doc://" + id, PageNo: chunks[0].PageNo, Quote: contents[0],
			SourceDocumentID: chunks[0].SourceDocID, ContentHash: evidenceHashForQuote(contents[0]),
			Verification: VerificationVerifiedChunk, VerifiedAt: now,
		}}
	}
	if err := s.St.SaveKnowledgeBundle(ctx, k, chunks, evidence, "seed"); err != nil {
		t.Fatalf("seed rollback knowledge %s: %v", id, err)
	}
	return k
}

// commitRollbackVersion writes a new knowledge version (with snapshots)
// directly through the store, rewriting chunk 0 when one exists.
func commitRollbackVersion(t *testing.T, s *Service, id, title, summary, status string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		t.Fatalf("get knowledge %s: %v", id, err)
	}
	k.Title = title
	k.Summary = summary
	k.Status = status
	k.Version++
	k.UpdatedAt = domain.Now()
	chunks, err := s.St.GetKnowledgeChunks(ctx, id)
	if err != nil {
		t.Fatalf("get chunks %s: %v", id, err)
	}
	var chunk *domain.KnowledgeChunk
	if len(chunks) > 0 {
		c := chunks[0]
		c.Content = summary
		c.ContentHash = sha256Hex([]byte(summary))
		c.Embedding = testEmbedF32(s, summary)
		chunk = &c
	}
	if err := s.St.UpdateKnowledgeWithChunk(ctx, k, chunk, "test"); err != nil {
		t.Fatalf("commit version %d for %s: %v", k.Version, id, err)
	}
	return k
}

func rollbackAuditEvents(t *testing.T, st *store.Store, knowledgeID string) []domain.AuditEvent {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.AuditEvent{}
	for _, e := range events {
		if e.Action == "knowledge_version_rollback" && e.ResourceID == knowledgeID {
			out = append(out, e)
		}
	}
	return out
}

func assertChunkContentAndEmbedding(t *testing.T, s *Service, c domain.KnowledgeChunk, wantContent, wantID string, wantIndex, wantPage int, wantSource string, wantACL string) {
	t.Helper()
	if c.ID != wantID || c.ChunkIndex != wantIndex {
		t.Fatalf("chunk identity = id %q index %d, want id %q index %d", c.ID, c.ChunkIndex, wantID, wantIndex)
	}
	if c.Content != wantContent {
		t.Fatalf("chunk content = %q, want %q", c.Content, wantContent)
	}
	if c.ContentHash != sha256Hex([]byte(wantContent)) {
		t.Fatalf("chunk hash = %q, want %q", c.ContentHash, sha256Hex([]byte(wantContent)))
	}
	wantEmb := testEmbedF32(s, wantContent)
	if !reflect.DeepEqual(c.Embedding, wantEmb) {
		t.Fatalf("chunk embedding = %v, want %v", c.Embedding, wantEmb)
	}
	if c.PageNo != wantPage || c.SourceDocID != wantSource || c.ACLPolicyID != wantACL {
		t.Fatalf("chunk metadata = page %d source %q acl %q, want page %d source %q acl %q", c.PageNo, c.SourceDocID, c.ACLPolicyID, wantPage, wantSource, wantACL)
	}
}

func TestRollbackKnowledgeVersionSingleChunkActive(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	k := seedRollbackKnowledge(t, s, "k_rb_single", acl, "Original title", "original summary", "active", "original summary")

	// Real edit flow: each edit bumps the version, rewrites chunk 0, writes a
	// snapshot and publishes the wiki page while the item stays active.
	v2, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Second title", Summary: "second summary"}, "editor")
	if err != nil {
		t.Fatalf("first edit: %v", err)
	}
	if v2.Version != 2 || v2.Status != "active" {
		t.Fatalf("edit v2 = %+v", v2)
	}
	v3, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Third title", Summary: "third summary"}, "editor")
	if err != nil {
		t.Fatalf("second edit: %v", err)
	}
	if v3.Version != 3 || v3.Status != "active" {
		t.Fatalf("edit v3 = %+v", v3)
	}
	beforeContent, beforeTip := wikiNodeContent(t, s, k.NodeID)
	if !strings.Contains(beforeContent, "third summary") {
		t.Fatalf("wiki before rollback = %q, want third summary", beforeContent)
	}
	fake.reset()

	got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
	if err != nil {
		t.Fatalf("rollback to v1: %v", err)
	}
	if got.Version != 1 || got.Title != "Original title" || got.Summary != "original summary" || got.Status != "active" {
		t.Fatalf("rollback result = %+v", got)
	}
	if got.ProjectID != "proj" || got.KnowledgeDomain != "delivery" || got.Confidence != 0.9 {
		t.Fatalf("rollback changed non-versioned fields: %+v", got)
	}
	stored, err := st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "Original title" || stored.Summary != "original summary" || stored.Status != "active" || stored.Version != 1 {
		t.Fatalf("stored knowledge after rollback = %+v", stored)
	}
	if stored.UpdatedAt == v3.UpdatedAt {
		t.Fatalf("updated_at was not refreshed: %q", stored.UpdatedAt)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 1 {
		t.Fatalf("restored chunks = %d, want 1: %+v", len(chunks), chunks)
	}
	assertChunkContentAndEmbedding(t, s, chunks[0], "original summary", k.ID+"_chunk0", 0, 1, "doc-"+k.ID, acl)
	if ev, err := st.GetEvidenceForKnowledge(ctx, k.ID); err != nil || len(ev) != 1 || ev[0].ChunkID != k.ID+"_chunk0" {
		t.Fatalf("evidence after rollback = %+v err=%v", ev, err)
	}
	versions, err := st.ListKnowledgeVersions(ctx, k.ID)
	if err != nil || len(versions) != 1 || versions[0].Version != 1 {
		t.Fatalf("versions after rollback = %+v err=%v", versions, err)
	}
	for _, v := range []int{2, 3} {
		if n, err := st.CountKnowledgeVersionChunks(ctx, k.ID, v); err != nil || n != 0 {
			t.Fatalf("snapshot rows for trimmed version %d = %d err=%v", v, n, err)
		}
	}

	// Index: stale rows removed first, then the restored chunk is indexed.
	indexed, deleted := fake.snapshot()
	if !containsStringValue(deleted, k.ID) {
		t.Fatalf("rollback did not delete stale index rows: deleted=%v", deleted)
	}
	if len(indexed) != 1 || indexed[0].ID != k.ID+"_chunk0" || indexed[0].KnowledgeID != k.ID || indexed[0].Text != "original summary" {
		t.Fatalf("rollback index chunks = %+v", indexed)
	}
	if len(indexed[0].Embedding) != len(testEmbedF32(s, "original summary")) {
		t.Fatalf("reindexed embedding len = %d, want %d", len(indexed[0].Embedding), len(testEmbedF32(s, "original summary")))
	}
	for i, want := range testEmbedF32(s, "original summary") {
		if float32(indexed[0].Embedding[i]) != want {
			t.Fatalf("reindexed embedding[%d] = %v, want %v", i, indexed[0].Embedding[i], want)
		}
	}

	// Wiki republished with the restored title/summary.
	afterContent, afterTip := wikiNodeContent(t, s, k.NodeID)
	if afterTip == beforeTip || afterTip == "" {
		t.Fatalf("wiki was not republished on rollback: before=%s after=%s", beforeTip, afterTip)
	}
	if !strings.Contains(afterContent, "# Original title") || !strings.Contains(afterContent, "original summary") {
		t.Fatalf("wiki after rollback = %q", afterContent)
	}

	// Audit records actor, from/to versions and restored status.
	audits := rollbackAuditEvents(t, st, k.ID)
	if len(audits) != 1 {
		t.Fatalf("rollback audit events = %d, want 1: %+v", len(audits), audits)
	}
	a := audits[0]
	if a.Actor != "admin" || a.ResourceType != "knowledge" || a.ACLPolicyID != acl || a.Decision != "allow" {
		t.Fatalf("rollback audit event = %+v", a)
	}
	for _, want := range []string{"from_version=3", "to_version=1", "restored_status=active", "snapshot=true"} {
		if !strings.Contains(a.Detail, want) {
			t.Fatalf("rollback audit detail = %q, want %q", a.Detail, want)
		}
	}

	// The restored chain is contiguous: a later edit appends version 2 without
	// colliding on UNIQUE(knowledge_id, version).
	next, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "After rollback", Summary: "after rollback summary"}, "editor")
	if err != nil {
		t.Fatalf("edit after rollback: %v", err)
	}
	if next.Version != 2 {
		t.Fatalf("edit after rollback version = %d, want 2", next.Version)
	}
	if n, err := st.CountKnowledgeVersionChunks(ctx, k.ID, 2); err != nil || n != 1 {
		t.Fatalf("new version 2 snapshot rows = %d err=%v, want 1", n, err)
	}
}

func TestRollbackKnowledgeVersionMultiChunk(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	k := seedRollbackKnowledge(t, s, "k_rb_multi", acl, "Multi v1", "v1 first", "active", "v1 first", "v1 companion")

	// v2 via the real edit flow (rewrites chunk 0 only; chunk 1 preserved).
	if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Multi v2", Summary: "v2 first"}, "editor"); err != nil {
		t.Fatalf("edit v2: %v", err)
	}
	v2Chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	// v3: also rewrite chunk 1, then commit a new version whose snapshot holds
	// both changed chunks.
	v3Chunk1 := v2Chunks[1]
	v3Chunk1.Content = "v3 companion"
	v3Chunk1.ContentHash = sha256Hex([]byte("v3 companion"))
	v3Chunk1.Embedding = testEmbedF32(s, "v3 companion")
	v3Chunk1.PageNo = 7
	v3Chunk1.SourceDocID = "doc-v3"
	if err := st.UpdateKnowledgeChunk(ctx, v3Chunk1); err != nil {
		t.Fatalf("update chunk1: %v", err)
	}
	v3 := commitRollbackVersion(t, s, k.ID, "Multi v3", "v3 first", "active")
	if err := s.publishWiki(ctx, v3); err != nil {
		t.Fatalf("publish wiki v3: %v", err)
	}
	v3Snap, err := st.GetKnowledgeVersionChunks(ctx, k.ID, 3)
	if err != nil || len(v3Snap) != 2 || v3Snap[1].Content != "v3 companion" {
		t.Fatalf("v3 snapshot = %+v err=%v", v3Snap, err)
	}
	fake.reset()

	got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
	if err != nil {
		t.Fatalf("rollback to v1: %v", err)
	}
	if got.Version != 1 || got.Title != "Multi v1" || got.Summary != "v1 first" || got.Status != "active" {
		t.Fatalf("rollback result = %+v", got)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("restored chunks = %d, want 2: %+v", len(chunks), chunks)
	}
	assertChunkContentAndEmbedding(t, s, chunks[0], "v1 first", k.ID+"_chunk0", 0, 1, "doc-"+k.ID, acl)
	assertChunkContentAndEmbedding(t, s, chunks[1], "v1 companion", k.ID+"_chunk1", 1, 2, "doc-"+k.ID, acl)

	// Both restored chunks are re-indexed after clearing stale rows.
	indexed, deleted := fake.snapshot()
	if !containsStringValue(deleted, k.ID) {
		t.Fatalf("rollback did not delete stale index rows: deleted=%v", deleted)
	}
	if len(indexed) != 2 {
		t.Fatalf("reindexed chunks = %d, want 2: %+v", len(indexed), indexed)
	}
	if indexed[0].ID != k.ID+"_chunk0" || indexed[0].Text != "v1 first" || indexed[1].ID != k.ID+"_chunk1" || indexed[1].Text != "v1 companion" {
		t.Fatalf("reindexed multi-chunk payload = %+v", indexed)
	}
	content, _ := wikiNodeContent(t, s, k.NodeID)
	if !strings.Contains(content, "# Multi v1") || !strings.Contains(content, "v1 first") || strings.Contains(content, "v3 companion") {
		t.Fatalf("wiki after multi-chunk rollback = %q", content)
	}
	versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
	if len(versions) != 1 || versions[0].Version != 1 {
		t.Fatalf("versions after multi-chunk rollback = %+v", versions)
	}
	for _, v := range []int{2, 3} {
		if n, _ := st.CountKnowledgeVersionChunks(ctx, k.ID, v); n != 0 {
			t.Fatalf("snapshot rows for trimmed version %d = %d, want 0", v, n)
		}
	}
	audits := rollbackAuditEvents(t, st, k.ID)
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "from_version=3") || !strings.Contains(audits[0].Detail, "to_version=1") {
		t.Fatalf("multi-chunk rollback audits = %+v", audits)
	}
}

func TestRollbackKnowledgeVersionSyncsIndexAndWikiByTargetStatus(t *testing.T) {
	ctx := context.Background()

	t.Run("active target reindexes and republishes wiki", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedRollbackKnowledge(t, s, "k_rb_active", acl, "Active v1", "active v1 summary", "active", "active v1 summary")
		if err := s.publishWiki(ctx, k); err != nil {
			t.Fatalf("publish wiki v1: %v", err)
		}
		// v2 is provisional, so it never rewrites the wiki page.
		commitRollbackVersion(t, s, k.ID, "Provisional v2", "provisional v2 summary", "provisional")
		contentBefore, tipBefore := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(contentBefore, "active v1 summary") {
			t.Fatalf("wiki before rollback = %q", contentBefore)
		}
		fake.reset()

		got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
		if err != nil {
			t.Fatalf("rollback v1: %v", err)
		}
		if got.Status != "active" || got.Version != 1 {
			t.Fatalf("rollback result = %+v", got)
		}
		indexed, deleted := fake.snapshot()
		if !containsStringValue(deleted, k.ID) || len(indexed) != 1 || indexed[0].Text != "active v1 summary" {
			t.Fatalf("index sync: indexed=%+v deleted=%v", indexed, deleted)
		}
		contentAfter, tipAfter := wikiNodeContent(t, s, k.NodeID)
		if tipAfter == tipBefore || !strings.Contains(contentAfter, "active v1 summary") {
			t.Fatalf("wiki republish: before=%s after=%s content=%q", tipBefore, tipAfter, contentAfter)
		}
		audits := rollbackAuditEvents(t, st, k.ID)
		if len(audits) != 1 || !strings.Contains(audits[0].Detail, "restored_status=active") || !strings.Contains(audits[0].Detail, "snapshot=true") {
			t.Fatalf("rollback audits = %+v", audits)
		}
	})

	t.Run("provisional target removes from index without republishing wiki", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedRollbackKnowledge(t, s, "k_rb_prov", acl, "Active v1", "active v1 summary", "active", "active v1 summary")
		// v2 provisional, v3 active (publishes wiki v3).
		commitRollbackVersion(t, s, k.ID, "Provisional v2", "provisional v2 summary", "provisional")
		v3 := commitRollbackVersion(t, s, k.ID, "Active v3", "active v3 summary", "active")
		if err := s.publishWiki(ctx, v3); err != nil {
			t.Fatalf("publish wiki v3: %v", err)
		}
		contentBefore, tipBefore := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(contentBefore, "active v3 summary") {
			t.Fatalf("wiki before rollback = %q", contentBefore)
		}
		fake.reset()

		got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 2, "admin")
		if err != nil {
			t.Fatalf("rollback v2: %v", err)
		}
		if got.Status != "provisional" || got.Version != 2 || got.Title != "Provisional v2" || got.Summary != "provisional v2 summary" {
			t.Fatalf("rollback result = %+v", got)
		}
		chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
		if err != nil || len(chunks) != 1 || chunks[0].Content != "provisional v2 summary" {
			t.Fatalf("restored chunks = %+v err=%v", chunks, err)
		}
		indexed, deleted := fake.snapshot()
		if len(indexed) != 0 {
			t.Fatalf("non-active rollback must not reindex: %+v", indexed)
		}
		if !containsStringValue(deleted, k.ID) {
			t.Fatalf("non-active rollback did not remove index rows: deleted=%v", deleted)
		}
		contentAfter, tipAfter := wikiNodeContent(t, s, k.NodeID)
		if tipAfter != tipBefore || contentAfter != contentBefore {
			t.Fatalf("non-active rollback changed wiki: before=%s/%q after=%s/%q", tipBefore, contentBefore, tipAfter, contentAfter)
		}
		audits := rollbackAuditEvents(t, st, k.ID)
		if len(audits) != 1 || !strings.Contains(audits[0].Detail, "restored_status=provisional") || !strings.Contains(audits[0].Detail, "previous_status=active") {
			t.Fatalf("rollback audits = %+v", audits)
		}
	})

	for _, targetStatus := range []string{"rejected", "expired"} {
		t.Run("target "+targetStatus+" restores as provisional", func(t *testing.T) {
			s, st, acl := testService(t)
			fake := &wikiSearchRecorder{}
			s.Search = fake
			id := "k_rb_" + targetStatus
			k := seedRollbackKnowledge(t, s, id, acl, "Original", "original summary", "active", "original summary")
			// v2 records the rejected/expired status; v3 is current and active.
			commitRollbackVersion(t, s, k.ID, "Target "+targetStatus, targetStatus+" target summary", targetStatus)
			commitRollbackVersion(t, s, k.ID, "Current active", "current active summary", "active")
			fake.reset()

			got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 2, "admin")
			if err != nil {
				t.Fatalf("rollback: %v", err)
			}
			if got.Status != "provisional" || got.Version != 2 || got.Summary != targetStatus+" target summary" {
				t.Fatalf("rollback result = %+v", got)
			}
			chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
			if len(chunks) != 1 || chunks[0].Content != targetStatus+" target summary" {
				t.Fatalf("restored chunks = %+v", chunks)
			}
			indexed, deleted := fake.snapshot()
			if len(indexed) != 0 || !containsStringValue(deleted, k.ID) {
				t.Fatalf("index sync for provisional target: indexed=%+v deleted=%v", indexed, deleted)
			}
			audits := rollbackAuditEvents(t, st, k.ID)
			if len(audits) != 1 || !strings.Contains(audits[0].Detail, "restored_status=provisional") {
				t.Fatalf("rollback audits = %+v", audits)
			}
		})
	}
}

func TestRollbackKnowledgeVersionLegacyFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("rebuilds chunk0 from summary and preserves other chunks", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedRollbackKnowledge(t, s, "k_rb_legacy", acl, "Legacy title", "legacy original summary", "active", "legacy original summary", "legacy companion")
		// v2 via the real edit flow, then pretend v1 predates snapshots.
		if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Legacy v2", Summary: "legacy v2 summary"}, "editor"); err != nil {
			t.Fatalf("edit v2: %v", err)
		}
		if _, err := st.DB.ExecContext(ctx, "DELETE FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = 1", k.ID); err != nil {
			t.Fatalf("remove legacy snapshot: %v", err)
		}
		if n, _ := st.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 0 {
			t.Fatalf("legacy v1 snapshot rows = %d, want 0", n)
		}
		fake.reset()

		got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
		if err != nil {
			t.Fatalf("legacy rollback: %v", err)
		}
		if got.Version != 1 || got.Title != "Legacy title" || got.Summary != "legacy original summary" || got.Status != "active" {
			t.Fatalf("legacy rollback result = %+v", got)
		}
		chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(chunks) != 2 {
			t.Fatalf("legacy restored chunks = %d, want 2: %+v", len(chunks), chunks)
		}
		// chunk0: same id, content rebuilt from the restored summary, re-embedded.
		assertChunkContentAndEmbedding(t, s, chunks[0], "legacy original summary", k.ID+"_chunk0", 0, 1, "doc-"+k.ID, acl)
		// chunk1: untouched current sibling.
		assertChunkContentAndEmbedding(t, s, chunks[1], "legacy companion", k.ID+"_chunk1", 1, 2, "doc-"+k.ID, acl)
		// No snapshot is fabricated for the legacy version; v2's is trimmed.
		if n, _ := st.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 0 {
			t.Fatalf("legacy rollback fabricated snapshot rows: %d", n)
		}
		if n, _ := st.CountKnowledgeVersionChunks(ctx, k.ID, 2); n != 0 {
			t.Fatalf("legacy rollback did not trim v2 snapshot rows: %d", n)
		}
		indexed, deleted := fake.snapshot()
		if !containsStringValue(deleted, k.ID) {
			t.Fatalf("legacy rollback did not clear index rows: %v", deleted)
		}
		if len(indexed) != 2 || indexed[0].Text != "legacy original summary" || indexed[1].Text != "legacy companion" {
			t.Fatalf("legacy reindexed chunks = %+v", indexed)
		}
		content, _ := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(content, "# Legacy title") || !strings.Contains(content, "legacy original summary") {
			t.Fatalf("wiki after legacy rollback = %q", content)
		}
		audits := rollbackAuditEvents(t, st, k.ID)
		if len(audits) != 1 || !strings.Contains(audits[0].Detail, "snapshot=false") || !strings.Contains(audits[0].Detail, "from_version=2") || !strings.Contains(audits[0].Detail, "to_version=1") {
			t.Fatalf("legacy rollback audits = %+v", audits)
		}
	})

	t.Run("chunkless legacy target rebuilds a new chunk0", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		id := "k_rb_chunkless"
		k := seedRollbackKnowledge(t, s, id, acl, "Chunkless v1", "chunkless original summary", "active")
		// metadata-only edit to v2 keeps zero chunks; v1 has no snapshot rows.
		commitRollbackVersion(t, s, k.ID, "Chunkless v2", "chunkless v2 summary", "active")
		fake.reset()

		got, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
		if err != nil {
			t.Fatalf("chunkless legacy rollback: %v", err)
		}
		if got.Version != 1 || got.Status != "active" {
			t.Fatalf("chunkless rollback result = %+v", got)
		}
		chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(chunks) != 1 {
			t.Fatalf("chunkless rollback chunks = %d, want 1: %+v", len(chunks), chunks)
		}
		assertChunkContentAndEmbedding(t, s, chunks[0], "chunkless original summary", chunks[0].ID, 0, 0, "", acl)
		indexed, deleted := fake.snapshot()
		if !containsStringValue(deleted, k.ID) || len(indexed) != 1 || indexed[0].Text != "chunkless original summary" {
			t.Fatalf("chunkless index sync: indexed=%+v deleted=%v", indexed, deleted)
		}
	})

	t.Run("embedding failure aborts before any mutation", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedRollbackKnowledge(t, s, "k_rb_embed_fail", acl, "Embed v1", "embed original summary", "active", "embed original summary")
		if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Embed v2", Summary: "embed v2 summary"}, "editor"); err != nil {
			t.Fatalf("edit v2: %v", err)
		}
		if _, err := st.DB.ExecContext(ctx, "DELETE FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = 1", k.ID); err != nil {
			t.Fatalf("remove legacy snapshot: %v", err)
		}
		s.Embedder = emptyEmbedder{}
		fake.reset()

		_, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
		if err == nil || !strings.Contains(err.Error(), "embedding") {
			t.Fatalf("legacy rollback with empty embedding error = %v, want embedding error", err)
		}
		stored, _ := st.GetKnowledge(ctx, k.ID)
		if stored.Version != 2 || stored.Summary != "embed v2 summary" {
			t.Fatalf("failed rollback changed knowledge: %+v", stored)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
		if len(chunks) != 1 || chunks[0].Content != "embed v2 summary" {
			t.Fatalf("failed rollback changed chunks: %+v", chunks)
		}
		versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
		if len(versions) != 2 {
			t.Fatalf("failed rollback changed versions: %+v", versions)
		}
		indexed, deleted := fake.snapshot()
		if len(indexed) != 0 || len(deleted) != 0 {
			t.Fatalf("failed rollback touched the index: indexed=%+v deleted=%v", indexed, deleted)
		}
		if audits := rollbackAuditEvents(t, st, k.ID); len(audits) != 0 {
			t.Fatalf("failed rollback wrote audit events: %+v", audits)
		}
	})

	t.Run("snapshot target with empty embedding fails before any mutation", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		now := domain.Now()
		id := "k_rb_empty_emb"
		// Seed v1 active with a chunk that has no embedding, then commit a v2
		// (with a real embedding) so v1 has a snapshot but cannot be indexed.
		k := domain.Knowledge{
			ID: id, NodeID: id, Title: "Empty emb v1", Summary: "empty emb original", ProjectID: "proj", KnowledgeDomain: "delivery",
			ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		ch := domain.KnowledgeChunk{ID: id + "_chunk0", KnowledgeID: id, ChunkIndex: 0, Content: "empty emb original", ContentHash: sha256Hex([]byte("empty emb original")), ACLPolicyID: acl, PageNo: 1, SourceDocID: "doc-" + id}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "seed"); err != nil {
			t.Fatalf("seed: %v", err)
		}
		commitRollbackVersion(t, s, id, "Empty emb v2", "empty emb v2", "active")
		fake.reset()

		_, err := s.RollbackKnowledgeVersion(ctx, id, 1, "admin")
		if err == nil || !strings.Contains(err.Error(), "no embedding") {
			t.Fatalf("rollback with empty snapshot embedding error = %v, want no-embedding error", err)
		}
		stored, _ := st.GetKnowledge(ctx, id)
		if stored.Version != 2 || stored.Summary != "empty emb v2" {
			t.Fatalf("failed rollback changed knowledge: %+v", stored)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, id)
		if len(chunks) != 1 || chunks[0].Content != "empty emb v2" {
			t.Fatalf("failed rollback changed chunks: %+v", chunks)
		}
		indexed, deleted := fake.snapshot()
		if len(indexed) != 0 || len(deleted) != 0 {
			t.Fatalf("failed rollback touched the index: indexed=%+v deleted=%v", indexed, deleted)
		}
		if audits := rollbackAuditEvents(t, st, id); len(audits) != 0 {
			t.Fatalf("failed rollback wrote audit events: %+v", audits)
		}
	})
}

func TestRollbackKnowledgeVersionValidation(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	k := seedRollbackKnowledge(t, s, "k_rb_validate", acl, "Validate", "validate summary", "active", "validate summary")
	commitRollbackVersion(t, s, k.ID, "Validate v2", "validate v2 summary", "active")
	commitRollbackVersion(t, s, k.ID, "Validate v3", "validate v3 summary", "active")
	fake.reset()

	// Missing knowledge.
	if _, err := s.RollbackKnowledgeVersion(ctx, "k_missing", 1, "admin"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing knowledge error = %v, want ErrNotFound", err)
	}
	// Non-positive target.
	for _, v := range []int{0, -1} {
		if _, err := s.RollbackKnowledgeVersion(ctx, k.ID, v, "admin"); err == nil {
			t.Fatalf("rollback to version %d succeeded, want error", v)
		}
	}
	// Equal to current version: no-op is rejected.
	if _, err := s.RollbackKnowledgeVersion(ctx, k.ID, 3, "admin"); err == nil || !strings.Contains(err.Error(), "already at version 3") {
		t.Fatalf("rollback to current version error = %v, want already-at-version", err)
	}
	// Newer than current version.
	if _, err := s.RollbackKnowledgeVersion(ctx, k.ID, 4, "admin"); err == nil || !strings.Contains(err.Error(), "newer than current") {
		t.Fatalf("rollback to newer version error = %v, want newer-than-current", err)
	}
	// Missing target version row (gap in the recorded chain).
	if _, err := st.DB.ExecContext(ctx, "DELETE FROM knowledge_version WHERE knowledge_id = ? AND version = 2", k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackKnowledgeVersion(ctx, k.ID, 2, "admin"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rollback to missing version error = %v, want ErrNotFound", err)
	}
	// None of the rejected calls mutated the item or the index.
	stored, _ := st.GetKnowledge(ctx, k.ID)
	if stored.Version != 3 || stored.Summary != "validate v3 summary" {
		t.Fatalf("rejected rollbacks changed knowledge: %+v", stored)
	}
	versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
	if len(versions) != 2 {
		t.Fatalf("rejected rollbacks changed versions: %+v", versions)
	}
	indexed, deleted := fake.snapshot()
	if len(indexed) != 0 || len(deleted) != 0 {
		t.Fatalf("rejected rollbacks touched the index: indexed=%+v deleted=%v", indexed, deleted)
	}
	if audits := rollbackAuditEvents(t, st, k.ID); len(audits) != 0 {
		t.Fatalf("rejected rollbacks wrote audit events: %+v", audits)
	}
}

func TestRollbackKnowledgeVersionUpdatesEmbeddedSearchResults(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// Embedded mode: s.Search stays nil and search reads the restored SQL rows.
	k := seedRollbackKnowledge(t, s, "k_rb_search", acl, "Legacy budget policy", "alpha legacy budget policy", "active", "alpha legacy budget policy")
	if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Modern budget policy", Summary: "omega modern budget policy"}, "editor"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	off := false
	opts := SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-rb", ActivationEnabled: &off}
	res, err := s.SearchKnowledge(ctx, "omega", opts, []string{acl})
	if err != nil {
		t.Fatalf("search before rollback: %v", err)
	}
	if len(res.Results) == 0 || res.Results[0].KnowledgeID != k.ID || res.Results[0].Summary != "omega modern budget policy" {
		t.Fatalf("search before rollback = %+v", res.Results)
	}

	if _, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin"); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	// The newer wording must no longer be served by the search path: results
	// rehydrate from the restored SQL rows, so the stale summary/title can never
	// appear (a vector hit on the restored row is fine).
	res, err = s.SearchKnowledge(ctx, "omega", opts, []string{acl})
	if err != nil {
		t.Fatalf("search after rollback (omega): %v", err)
	}
	for _, it := range res.Results {
		if it.KnowledgeID == k.ID && (strings.Contains(strings.ToLower(it.Summary), "omega") || strings.Contains(strings.ToLower(it.Title), "omega")) {
			t.Fatalf("stale newer content still served after rollback: %+v", it)
		}
	}
	restoredChunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil || len(restoredChunks) != 1 || strings.Contains(restoredChunks[0].Content, "omega") {
		t.Fatalf("restored chunks still contain newer content: %+v err=%v", restoredChunks, err)
	}
	// The restored wording is searchable and carries the restored metadata.
	res, err = s.SearchKnowledge(ctx, "alpha", opts, []string{acl})
	if err != nil {
		t.Fatalf("search after rollback (alpha): %v", err)
	}
	found := false
	for _, it := range res.Results {
		if it.KnowledgeID == k.ID {
			found = true
			if it.Title != "Legacy budget policy" || it.Summary != "alpha legacy budget policy" || it.Status != "active" {
				t.Fatalf("search result after rollback = %+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("restored knowledge missing from search results: %+v", res.Results)
	}
	stored, _ := st.GetKnowledge(ctx, k.ID)
	if stored.Version != 1 {
		t.Fatalf("knowledge version after rollback = %d, want 1", stored.Version)
	}
}
