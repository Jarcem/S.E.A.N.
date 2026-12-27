package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestEditUpdateKnowledgePersistsFieldsAndClearsValidTo(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	vt := "2027-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID:               "k_update_fields",
		NodeID:           "node_update_fields",
		Title:            "old title",
		Summary:          "old summary",
		ProjectID:        "proj-old",
		KnowledgeDomain:  "domain-old",
		PostID:           "post-1",
		ACLPolicyID:      acl.ID,
		Status:           "provisional",
		Confidence:       0.4,
		SourceType:       "manual",
		SourceDocumentID: "doc-old",
		ValidTo:          &vt,
		Version:          1,
		CreatedAt:        "2026-01-01T00:00:00Z",
		UpdatedAt:        "2026-01-01T00:00:00Z",
		Owner:            "alice",
		SourceSessionID:  "sess-1",
	}
	ch := domain.KnowledgeChunk{ID: "chunk_update_fields", KnowledgeID: k.ID, ChunkIndex: 0, Content: "old summary", ContentHash: "oldhash", Embedding: []float32{1, 0}, ACLPolicyID: acl.ID}
	if err := s.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "alice"); err != nil {
		t.Fatal(err)
	}

	newVT := "2028-06-30T12:00:00Z"
	k.Title = "new title"
	k.Summary = "new summary"
	k.ProjectID = "proj-new"
	k.KnowledgeDomain = "domain-new"
	k.ValidTo = &newVT
	k.Confidence = 0.96
	k.Status = "active"
	k.Version = 2
	k.UpdatedAt = "2026-02-03T04:05:06Z"
	if err := s.UpdateKnowledge(ctx, k, "bob"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "new title" || got.Summary != "new summary" {
		t.Fatalf("title/summary not persisted: %+v", got)
	}
	if got.ProjectID != "proj-new" || got.KnowledgeDomain != "domain-new" {
		t.Fatalf("project/domain not persisted: project=%q domain=%q", got.ProjectID, got.KnowledgeDomain)
	}
	if got.ValidTo == nil || *got.ValidTo != newVT {
		t.Fatalf("valid_to not persisted: got %v, want %q", got.ValidTo, newVT)
	}
	if got.Confidence != 0.96 || got.Status != "active" || got.Version != 2 || got.UpdatedAt != "2026-02-03T04:05:06Z" {
		t.Fatalf("confidence/status/version/updated_at not persisted: %+v", got)
	}
	// Untouched columns must survive the edit.
	if got.PostID != "post-1" || got.ACLPolicyID != acl.ID || got.SourceType != "manual" || got.SourceDocumentID != "doc-old" || got.Owner != "alice" || got.SourceSessionID != "sess-1" || got.CreatedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("untouched knowledge fields changed: %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{
		"1|old title|old summary|published|alice",
		"2|new title|new summary|active|bob",
	})

	// Clearing valid_to through a nil pointer must write NULL.
	k.Title = "newer title"
	k.Summary = "newer summary"
	k.ProjectID = "proj-third"
	k.KnowledgeDomain = "domain-third"
	k.ValidTo = nil
	k.Confidence = 0.77
	k.Status = "provisional"
	k.Version = 3
	k.UpdatedAt = "2026-03-04T05:06:07Z"
	if err := s.UpdateKnowledge(ctx, k, "carol"); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ValidTo != nil {
		t.Fatalf("valid_to was not cleared: got %q", *got.ValidTo)
	}
	if got.ProjectID != "proj-third" || got.KnowledgeDomain != "domain-third" {
		t.Fatalf("project/domain not updated on clear: project=%q domain=%q", got.ProjectID, got.KnowledgeDomain)
	}
	if got.Title != "newer title" || got.Summary != "newer summary" || got.Confidence != 0.77 || got.Status != "provisional" || got.Version != 3 || got.UpdatedAt != "2026-03-04T05:06:07Z" {
		t.Fatalf("fields not persisted on second update: %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{
		"1|old title|old summary|published|alice",
		"2|new title|new summary|active|bob",
		"3|newer title|newer summary|provisional|carol",
	})
}

func assertKnowledgeVersions(t *testing.T, s *Store, knowledgeID string, want []string) {
	t.Helper()
	rows, err := s.DB.QueryContext(context.Background(), "SELECT version,title,summary,status,created_by FROM knowledge_version WHERE knowledge_id=? ORDER BY version", knowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var version int
		var title, summary, status, createdBy string
		if err := rows.Scan(&version, &title, &summary, &status, &createdBy); err != nil {
			t.Fatal(err)
		}
		got = append(got, strconv.Itoa(version)+"|"+title+"|"+summary+"|"+status+"|"+createdBy)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("knowledge_version rows = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("knowledge_version[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestEditUpdateKnowledgeChunkPersistsFieldsAndErrorsOnMissingRow(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := domain.Now()
	k := domain.Knowledge{ID: "k_update_chunk", NodeID: "node_update_chunk", Title: "T", Summary: "S", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: acl.ID, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	chunks := []domain.KnowledgeChunk{
		{ID: "chunk_0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "old content", ContentHash: "oldhash", Embedding: []float32{1, 2, 3}, ACLPolicyID: acl.ID, PageNo: 2, SourceDocID: "doc-old"},
		{ID: "chunk_1", KnowledgeID: k.ID, ChunkIndex: 1, Content: "untouched chunk", ContentHash: "otherhash", Embedding: []float32{9, 9}, ACLPolicyID: acl.ID, PageNo: 8, SourceDocID: "doc-other"},
	}
	if err := s.SaveKnowledgeBundle(ctx, k, chunks, nil, "alice"); err != nil {
		t.Fatal(err)
	}

	// Missing id and mismatched knowledge_id must fail and leave rows untouched.
	missingID := domain.KnowledgeChunk{ID: "no_such_chunk", KnowledgeID: k.ID, Content: "x", ContentHash: "y", ACLPolicyID: acl.ID}
	if err := s.UpdateKnowledgeChunk(ctx, missingID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing chunk id error = %v, want ErrNotFound", err)
	}
	wrongOwner := domain.KnowledgeChunk{ID: "chunk_0", KnowledgeID: "other_knowledge", Content: "hijack", ContentHash: "hijack", ACLPolicyID: acl.ID}
	if err := s.UpdateKnowledgeChunk(ctx, wrongOwner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched knowledge_id error = %v, want ErrNotFound", err)
	}
	got, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Content != "old content" || got[0].ContentHash != "oldhash" {
		t.Fatalf("failed updates modified chunk rows: %+v", got)
	}

	newEmbedding := []float32{4.5, -2, 0, 9}
	upd := domain.KnowledgeChunk{
		ID:          "chunk_0",
		KnowledgeID: k.ID,
		ChunkIndex:  0,
		Content:     "new content",
		ContentHash: "newhash",
		Embedding:   newEmbedding,
		ACLPolicyID: "acl-updated",
		PageNo:      7,
		SourceDocID: "doc-new",
	}
	if err := s.UpdateKnowledgeChunk(ctx, upd); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(got))
	}
	c0 := got[0]
	if c0.ID != "chunk_0" || c0.KnowledgeID != k.ID || c0.ChunkIndex != 0 {
		t.Fatalf("chunk identity changed: %+v", c0)
	}
	if c0.Content != "new content" || c0.ContentHash != "newhash" {
		t.Fatalf("content/content_hash not persisted: %+v", c0)
	}
	if len(c0.Embedding) != len(newEmbedding) {
		t.Fatalf("embedding len = %d, want %d", len(c0.Embedding), len(newEmbedding))
	}
	for i := range newEmbedding {
		if c0.Embedding[i] != newEmbedding[i] {
			t.Fatalf("embedding[%d] = %v, want %v (full=%v)", i, c0.Embedding[i], newEmbedding[i], c0.Embedding)
		}
	}
	if c0.ACLPolicyID != "acl-updated" || c0.PageNo != 7 || c0.SourceDocID != "doc-new" {
		t.Fatalf("acl/page/source_doc not persisted: %+v", c0)
	}
	// Re-writing identical values must still be treated as a successful update.
	if err := s.UpdateKnowledgeChunk(ctx, upd); err != nil {
		t.Fatalf("idempotent UpdateKnowledgeChunk error = %v", err)
	}
	// The sibling chunk must remain untouched.
	c1 := got[1]
	if c1.ID != "chunk_1" || c1.Content != "untouched chunk" || c1.ContentHash != "otherhash" || c1.ACLPolicyID != acl.ID || c1.PageNo != 8 || c1.SourceDocID != "doc-other" {
		t.Fatalf("sibling chunk changed: %+v", c1)
	}
}

// chunkUpdateFixture stores one active knowledge item with two chunks so
// atomic-edit tests can assert that both knowledge and chunk rows either move
// together or stay untouched.
func chunkUpdateFixture(t *testing.T, s *Store) (domain.Knowledge, []domain.KnowledgeChunk, string) {
	t.Helper()
	ctx := context.Background()
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID: "k_tx", NodeID: "node_tx", Title: "old title", Summary: "old summary",
		ProjectID: "proj-old", KnowledgeDomain: "domain-old", PostID: "post-1",
		ACLPolicyID: acl.ID, Status: "active", Confidence: 0.9, SourceType: "manual",
		SourceDocumentID: "doc-old", Version: 1, CreatedAt: now, UpdatedAt: now, Owner: "alice",
	}
	chunks := []domain.KnowledgeChunk{
		{ID: "chunk_tx_0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "old summary", ContentHash: "oldhash", Embedding: []float32{1, 2, 3}, ACLPolicyID: acl.ID, PageNo: 2, SourceDocID: "doc-old"},
		{ID: "chunk_tx_1", KnowledgeID: k.ID, ChunkIndex: 1, Content: "untouched chunk", ContentHash: "otherhash", Embedding: []float32{9, 9}, ACLPolicyID: acl.ID, PageNo: 8, SourceDocID: "doc-other"},
	}
	if err := s.SaveKnowledgeBundle(ctx, k, chunks, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	return k, chunks, acl.ID
}

func TestUpdateKnowledgeWithChunkRollsBackOnForcedChunkFailure(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	k, chunks, aclID := chunkUpdateFixture(t, s)

	upd := k
	upd.Title = "new title"
	upd.Summary = "new summary"
	upd.ProjectID = "proj-new"
	upd.KnowledgeDomain = "domain-new"
	newVT := "2028-06-30T12:00:00Z"
	upd.ValidTo = &newVT
	upd.Confidence = 0.77
	upd.Status = "provisional"
	upd.Version = 2
	upd.UpdatedAt = "2026-02-03T04:05:06Z"
	updChunk := chunks[0]
	updChunk.Content = "new summary"
	updChunk.ContentHash = "newhash"
	updChunk.Embedding = []float32{4.5, -2, 0, 9}
	updChunk.ACLPolicyID = "acl-updated"
	updChunk.PageNo = 7
	updChunk.SourceDocID = "doc-new"

	// Force the chunk UPDATE inside the transaction to fail after knowledge and
	// knowledge_version have already been written.
	if _, err := s.DB.ExecContext(ctx, "CREATE TRIGGER fail_chunk_update BEFORE UPDATE ON knowledge_chunk WHEN OLD.id = 'chunk_tx_0' BEGIN SELECT RAISE(ABORT, 'forced chunk update failure'); END"); err != nil {
		t.Fatal(err)
	}
	err := s.UpdateKnowledgeWithChunk(ctx, upd, &updChunk, "bob")
	if err == nil {
		t.Fatal("expected forced chunk update failure")
	}
	if !strings.Contains(err.Error(), "forced chunk update failure") {
		t.Fatalf("error = %v, want forced chunk update failure", err)
	}

	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "old title" || got.Summary != "old summary" || got.ProjectID != "proj-old" || got.KnowledgeDomain != "domain-old" || got.ValidTo != nil || got.Confidence != 0.9 || got.Status != "active" || got.Version != 1 || got.UpdatedAt != k.UpdatedAt {
		t.Fatalf("failed transaction leaked knowledge changes: %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{"1|old title|old summary|published|alice"})
	gotChunks, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotChunks) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(gotChunks))
	}
	if c := gotChunks[0]; c.Content != "old summary" || c.ContentHash != "oldhash" || len(c.Embedding) != 3 || c.Embedding[0] != 1 || c.Embedding[1] != 2 || c.Embedding[2] != 3 || c.ACLPolicyID != aclID || c.PageNo != 2 || c.SourceDocID != "doc-old" {
		t.Fatalf("failed transaction leaked chunk changes: %+v", c)
	}
	if c := gotChunks[1]; c.Content != "untouched chunk" || c.ContentHash != "otherhash" || len(c.Embedding) != 2 || c.Embedding[0] != 9 || c.Embedding[1] != 9 || c.ACLPolicyID != aclID || c.PageNo != 8 || c.SourceDocID != "doc-other" {
		t.Fatalf("failed transaction changed sibling chunk: %+v", c)
	}

	// Once the forced failure is gone the same edit commits knowledge, version
	// and chunk 0 together.
	if _, err := s.DB.ExecContext(ctx, "DROP TRIGGER fail_chunk_update"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateKnowledgeWithChunk(ctx, upd, &updChunk, "bob"); err != nil {
		t.Fatalf("retry after removing trigger: %v", err)
	}
	got, err = s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "new title" || got.Summary != "new summary" || got.ProjectID != "proj-new" || got.KnowledgeDomain != "domain-new" || got.ValidTo == nil || *got.ValidTo != newVT || got.Confidence != 0.77 || got.Status != "provisional" || got.Version != 2 || got.UpdatedAt != "2026-02-03T04:05:06Z" {
		t.Fatalf("committed knowledge edit not persisted: %+v", got)
	}
	if got.PostID != "post-1" || got.ACLPolicyID != aclID || got.SourceType != "manual" || got.SourceDocumentID != "doc-old" || got.Owner != "alice" || got.CreatedAt != k.CreatedAt {
		t.Fatalf("untouched knowledge fields changed: %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{
		"1|old title|old summary|published|alice",
		"2|new title|new summary|provisional|bob",
	})
	gotChunks, err = s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	c0 := gotChunks[0]
	if c0.ID != "chunk_tx_0" || c0.KnowledgeID != k.ID || c0.ChunkIndex != 0 || c0.Content != "new summary" || c0.ContentHash != "newhash" {
		t.Fatalf("committed chunk identity/content not persisted: %+v", c0)
	}
	if len(c0.Embedding) != 4 || c0.Embedding[0] != 4.5 || c0.Embedding[1] != -2 || c0.Embedding[2] != 0 || c0.Embedding[3] != 9 {
		t.Fatalf("committed chunk embedding = %v", c0.Embedding)
	}
	if c0.ACLPolicyID != "acl-updated" || c0.PageNo != 7 || c0.SourceDocID != "doc-new" {
		t.Fatalf("committed chunk metadata not persisted: %+v", c0)
	}
	if c1 := gotChunks[1]; c1.Content != "untouched chunk" || c1.ContentHash != "otherhash" || c1.PageNo != 8 || c1.SourceDocID != "doc-other" || c1.ACLPolicyID != aclID {
		t.Fatalf("committed edit changed sibling chunk: %+v", c1)
	}
}

func TestUpdateKnowledgeWithChunkRejectsMissingRowsAndAllowsMetadataOnlyEdit(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	k, chunks, aclID := chunkUpdateFixture(t, s)

	// A chunk id that does not match the knowledge item must roll back the
	// already-written knowledge and version rows.
	bad := k
	bad.Title = "must not persist"
	bad.Version = 2
	bad.UpdatedAt = "2026-02-03T04:05:06Z"
	badChunk := domain.KnowledgeChunk{ID: "no_such_chunk", KnowledgeID: k.ID, Content: "x", ContentHash: "y", Embedding: []float32{1}, ACLPolicyID: aclID}
	if err := s.UpdateKnowledgeWithChunk(ctx, bad, &badChunk, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing chunk error = %v, want ErrNotFound", err)
	}
	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "old title" || got.Version != 1 || got.UpdatedAt != k.UpdatedAt {
		t.Fatalf("missing chunk rolled back knowledge? got %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{"1|old title|old summary|published|alice"})

	// A chunk that claims to belong to another knowledge item must not rewrite
	// this item's chunk or leak knowledge/version changes.
	wrongOwner := domain.KnowledgeChunk{ID: "chunk_tx_0", KnowledgeID: "other_knowledge", Content: "hijack", ContentHash: "hijack", Embedding: []float32{7}, ACLPolicyID: aclID}
	if err := s.UpdateKnowledgeWithChunk(ctx, bad, &wrongOwner, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched chunk owner error = %v, want ErrNotFound", err)
	}
	got, err = s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "old title" || got.Version != 1 {
		t.Fatalf("mismatched chunk owner leaked knowledge changes: %+v", got)
	}
	gotChunks, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotChunks[0].Content != "old summary" || gotChunks[0].ContentHash != "oldhash" || len(gotChunks[0].Embedding) != 3 || gotChunks[0].Embedding[0] != 1 {
		t.Fatalf("mismatched chunk owner changed chunk 0: %+v", gotChunks[0])
	}
	assertKnowledgeVersions(t, s, k.ID, []string{"1|old title|old summary|published|alice"})

	// A knowledge id that does not exist must not append a knowledge_version row.
	missing := k
	missing.ID = "no_such_knowledge"
	missing.NodeID = "node_missing"
	missing.Version = 2
	if err := s.UpdateKnowledgeWithChunk(ctx, missing, nil, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing knowledge error = %v, want ErrNotFound", err)
	}
	var orphanVersions int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM knowledge_version WHERE knowledge_id=?", missing.ID).Scan(&orphanVersions); err != nil {
		t.Fatal(err)
	}
	if orphanVersions != 0 {
		t.Fatalf("missing knowledge appended %d knowledge_version rows", orphanVersions)
	}

	// Nil chunk is the metadata-only edit allowed when no chunk needs rewriting:
	// knowledge and version move while chunks stay byte-for-byte unchanged.
	meta := k
	meta.Title = "metadata title"
	meta.Summary = "metadata summary"
	meta.Version = 2
	meta.UpdatedAt = "2026-03-04T05:06:07Z"
	if err := s.UpdateKnowledgeWithChunk(ctx, meta, nil, "carol"); err != nil {
		t.Fatalf("metadata-only edit: %v", err)
	}
	got, err = s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "metadata title" || got.Summary != "metadata summary" || got.Version != 2 || got.UpdatedAt != "2026-03-04T05:06:07Z" {
		t.Fatalf("metadata-only edit not persisted: %+v", got)
	}
	assertKnowledgeVersions(t, s, k.ID, []string{
		"1|old title|old summary|published|alice",
		"2|metadata title|metadata summary|active|carol",
	})
	gotChunks, err = s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotChunks) != 2 || gotChunks[0].Content != "old summary" || gotChunks[0].ContentHash != "oldhash" || gotChunks[0].PageNo != 2 || gotChunks[0].SourceDocID != "doc-old" {
		t.Fatalf("metadata-only edit changed chunk 0: %+v", gotChunks)
	}
	if len(gotChunks[0].Embedding) != 3 || gotChunks[0].Embedding[0] != 1 || gotChunks[0].Embedding[1] != 2 || gotChunks[0].Embedding[2] != 3 {
		t.Fatalf("metadata-only edit changed chunk embedding: %v", gotChunks[0].Embedding)
	}
	if chunks[0].Content != "old summary" {
		t.Fatalf("test fixture mutated: %+v", chunks[0])
	}
}
