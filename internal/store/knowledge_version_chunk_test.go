package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
)

func snapshotChunk(id, knowledgeID string, index int, content, hash string, emb []float32, acl string, page int, source string) domain.KnowledgeChunk {
	return domain.KnowledgeChunk{
		ID: id, KnowledgeID: knowledgeID, ChunkIndex: index, Content: content, ContentHash: hash,
		Embedding: emb, ACLPolicyID: acl, PageNo: page, SourceDocID: source,
	}
}

func seedSnapshotKnowledge(t *testing.T, s *Store, id, acl string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID: id, NodeID: "node_" + id, Title: "Snapshot title", Summary: "snapshot summary",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
		Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1,
		SourceDocumentID: "doc-" + id, CreatedAt: now, UpdatedAt: now,
	}
	chunks := []domain.KnowledgeChunk{
		snapshotChunk(id+"_chunk0", id, 0, "snapshot summary", "hash-0", []float32{1, 0}, acl, 1, "doc-"+id),
		snapshotChunk(id+"_chunk1", id, 1, "snapshot companion", "hash-1", []float32{0, 1}, acl, 2, "doc-"+id),
	}
	evidence := []domain.Evidence{{
		ID: id + "_ev", KnowledgeID: id, ChunkID: id + "_chunk0", EvidenceType: "doc",
		RefPath: "doc", PageNo: 1, Quote: "snapshot summary", SourceDocumentID: "doc-" + id,
	}}
	if err := s.SaveKnowledgeBundle(ctx, k, chunks, evidence, "alice"); err != nil {
		t.Fatalf("seed snapshot knowledge: %v", err)
	}
	return k
}

func TestKnowledgeVersionChunkSnapshotsOnSaveAndEdit(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := seedSnapshotKnowledge(t, s, "k_snap", acl.ID)

	// Initial save snapshots every chunk at version 1.
	v1, err := s.GetKnowledgeVersionChunks(ctx, k.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(v1) != 2 {
		t.Fatalf("version 1 snapshot chunks = %d, want 2: %+v", len(v1), v1)
	}
	if v1[0].ID != k.ID+"_chunk0" || v1[0].ChunkIndex != 0 || v1[0].Content != "snapshot summary" || v1[0].ContentHash != "hash-0" || v1[0].ACLPolicyID != acl.ID || v1[0].PageNo != 1 || v1[0].SourceDocID != "doc-"+k.ID {
		t.Fatalf("version 1 chunk0 snapshot = %+v", v1[0])
	}
	if v1[1].ID != k.ID+"_chunk1" || v1[1].ChunkIndex != 1 || v1[1].Content != "snapshot companion" || v1[1].ContentHash != "hash-1" || v1[1].PageNo != 2 {
		t.Fatalf("version 1 chunk1 snapshot = %+v", v1[1])
	}
	if !reflect.DeepEqual(v1[0].Embedding, []float32{1, 0}) || !reflect.DeepEqual(v1[1].Embedding, []float32{0, 1}) {
		t.Fatalf("version 1 snapshot embeddings = %v / %v", v1[0].Embedding, v1[1].Embedding)
	}
	if n, err := s.CountKnowledgeVersionChunks(ctx, k.ID, 1); err != nil || n != 2 {
		t.Fatalf("CountKnowledgeVersionChunks(v1) = %d, err=%v", n, err)
	}

	// An edit that rewrites chunk 0 snapshots the post-edit chunk set at v2,
	// leaving the v1 snapshot immutable.
	k2 := k
	k2.Title = "Edited title"
	k2.Summary = "edited summary"
	k2.Status = "provisional"
	k2.Version = 2
	k2.UpdatedAt = "2026-02-01T00:00:00Z"
	edited := snapshotChunk(k.ID+"_chunk0", k.ID, 0, "edited summary", "hash-0-v2", []float32{0.5, 0.5}, acl.ID, 5, "doc-v2")
	if err := s.UpdateKnowledgeWithChunk(ctx, k2, &edited, "bob"); err != nil {
		t.Fatalf("edit knowledge: %v", err)
	}
	v1Again, err := s.GetKnowledgeVersionChunks(ctx, k.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(v1Again) != 2 || v1Again[0].Content != "snapshot summary" || v1Again[0].ContentHash != "hash-0" {
		t.Fatalf("v1 snapshot mutated by edit: %+v", v1Again)
	}
	v2, err := s.GetKnowledgeVersionChunks(ctx, k.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(v2) != 2 {
		t.Fatalf("version 2 snapshot chunks = %d, want 2: %+v", len(v2), v2)
	}
	if v2[0].ID != k.ID+"_chunk0" || v2[0].Content != "edited summary" || v2[0].ContentHash != "hash-0-v2" || v2[0].PageNo != 5 || v2[0].SourceDocID != "doc-v2" || !reflect.DeepEqual(v2[0].Embedding, []float32{0.5, 0.5}) {
		t.Fatalf("version 2 chunk0 snapshot = %+v", v2[0])
	}
	if v2[1].ID != k.ID+"_chunk1" || v2[1].Content != "snapshot companion" || !reflect.DeepEqual(v2[1].Embedding, []float32{0, 1}) {
		t.Fatalf("version 2 chunk1 snapshot (untouched sibling) = %+v", v2[1])
	}
	// Stored version row still records the edit metadata.
	ver, err := s.GetKnowledgeVersion(ctx, k.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if ver.Title != "Edited title" || ver.Summary != "edited summary" || ver.Status != "provisional" || ver.CreatedBy != "bob" {
		t.Fatalf("version 2 row = %+v", ver)
	}

	// A metadata-only edit snapshots the unchanged current chunk set at v3.
	k3 := k2
	k3.Version = 3
	k3.Status = "active"
	k3.UpdatedAt = "2026-03-01T00:00:00Z"
	if err := s.UpdateKnowledge(ctx, k3, "carol"); err != nil {
		t.Fatalf("metadata-only update: %v", err)
	}
	v3, err := s.GetKnowledgeVersionChunks(ctx, k.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(v3) != 2 || v3[0].Content != "edited summary" || v3[1].Content != "snapshot companion" {
		t.Fatalf("version 3 snapshot = %+v", v3)
	}
}

func TestRestoreKnowledgeVersionUsesSnapshot(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := seedSnapshotKnowledge(t, s, "k_restore", acl.ID)

	// v2: edit chunk 0.
	k2 := k
	k2.Title = "V2 title"
	k2.Summary = "v2 summary"
	k2.Status = "provisional"
	k2.Version = 2
	k2.UpdatedAt = "2026-02-01T00:00:00Z"
	v2chunk0 := snapshotChunk(k.ID+"_chunk0", k.ID, 0, "v2 summary", "hash-0-v2", []float32{0.5, 0.5}, acl.ID, 3, "doc-v2")
	if err := s.UpdateKnowledgeWithChunk(ctx, k2, &v2chunk0, "bob"); err != nil {
		t.Fatal(err)
	}
	// v3: edit chunk 1 as well, then commit a new version so the snapshot has
	// two chunks that differ from both v1 and v2.
	chunks, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	c1 := chunks[1]
	c1.Content = "v3 companion"
	c1.ContentHash = "hash-1-v3"
	c1.Embedding = []float32{0.25, 0.75}
	c1.PageNo = 9
	c1.SourceDocID = "doc-v3"
	if err := s.UpdateKnowledgeChunk(ctx, c1); err != nil {
		t.Fatal(err)
	}
	k3 := k2
	k3.Title = "V3 title"
	k3.Summary = "v3 summary"
	k3.Status = "active"
	k3.Version = 3
	k3.UpdatedAt = "2026-03-01T00:00:00Z"
	v3chunk0 := snapshotChunk(k.ID+"_chunk0", k.ID, 0, "v3 summary", "hash-0-v3", []float32{0.9, 0.1}, acl.ID, 4, "doc-v3")
	if err := s.UpdateKnowledgeWithChunk(ctx, k3, &v3chunk0, "carol"); err != nil {
		t.Fatal(err)
	}
	v3snap, _ := s.GetKnowledgeVersionChunks(ctx, k.ID, 3)
	if len(v3snap) != 2 || v3snap[1].Content != "v3 companion" {
		t.Fatalf("v3 snapshot = %+v", v3snap)
	}
	// Simulate a historical snapshot recording a different ACL: restoring must
	// keep the knowledge item's current ACL on the live chunk rows (ACL
	// ownership is not versioned), so a rollback can never move content across
	// ACL domains.
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_version_chunk SET acl_policy_id = 'acl-historical' WHERE knowledge_id = ? AND version = 1", k.ID); err != nil {
		t.Fatal(err)
	}

	// Restore to v1 using only the snapshot. The chunk argument is nil: the
	// snapshot must replace both chunks, preserving original chunk ids so the
	// evidence row still resolves, and keep current project/domain/valid_to/
	// confidence (not recorded in knowledge_version).
	restored := k
	restored.Title = "restored title"
	restored.Summary = "restored summary"
	restored.Status = "active"
	restored.Version = 1
	restored.UpdatedAt = "2026-04-01T00:00:00Z"
	restored.ProjectID = "proj-current"
	restored.KnowledgeDomain = "domain-current"
	vt := "2030-01-01T00:00:00Z"
	restored.ValidTo = &vt
	restored.Confidence = 0.77
	if err := s.RestoreKnowledgeVersion(ctx, restored, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "restored title" || got.Summary != "restored summary" || got.Status != "active" || got.Version != 1 || got.UpdatedAt != "2026-04-01T00:00:00Z" {
		t.Fatalf("restored knowledge metadata = %+v", got)
	}
	if got.ProjectID != "proj-current" || got.KnowledgeDomain != "domain-current" || got.ValidTo == nil || *got.ValidTo != vt || got.Confidence != 0.77 {
		t.Fatalf("non-versioned fields changed: %+v", got)
	}
	gotChunks, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotChunks) != 2 {
		t.Fatalf("restored chunks = %d, want 2: %+v", len(gotChunks), gotChunks)
	}
	if gotChunks[0].ID != k.ID+"_chunk0" || gotChunks[0].Content != "snapshot summary" || gotChunks[0].ContentHash != "hash-0" || gotChunks[0].PageNo != 1 || gotChunks[0].SourceDocID != "doc-"+k.ID || gotChunks[0].ACLPolicyID != acl.ID || !reflect.DeepEqual(gotChunks[0].Embedding, []float32{1, 0}) {
		t.Fatalf("restored chunk0 = %+v", gotChunks[0])
	}
	if gotChunks[1].ID != k.ID+"_chunk1" || gotChunks[1].Content != "snapshot companion" || gotChunks[1].ContentHash != "hash-1" || gotChunks[1].PageNo != 2 || gotChunks[1].SourceDocID != "doc-"+k.ID || gotChunks[1].ACLPolicyID != acl.ID || !reflect.DeepEqual(gotChunks[1].Embedding, []float32{0, 1}) {
		t.Fatalf("restored chunk1 = %+v", gotChunks[1])
	}
	// Evidence still resolves to the restored chunk id.
	ev, err := s.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil || len(ev) != 1 || ev[0].ChunkID != k.ID+"_chunk0" {
		t.Fatalf("evidence after restore = %+v err=%v", ev, err)
	}
	if _, err := s.GetKnowledgeChunk(ctx, ev[0].ChunkID); err != nil {
		t.Fatalf("evidence chunk link broken after restore: %v", err)
	}
	// Versions and snapshots newer than the restored version are trimmed.
	versions, err := s.ListKnowledgeVersions(ctx, k.ID)
	if err != nil || len(versions) != 1 || versions[0].Version != 1 {
		t.Fatalf("versions after restore = %+v err=%v", versions, err)
	}
	for _, v := range []int{2, 3} {
		if n, err := s.CountKnowledgeVersionChunks(ctx, k.ID, v); err != nil || n != 0 {
			t.Fatalf("snapshot rows for trimmed version %d = %d, err=%v", v, n, err)
		}
	}
	if n, _ := s.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 2 {
		t.Fatalf("snapshot rows for restored version 1 = %d, want 2", n)
	}
}

func TestRestoreKnowledgeVersionLegacyFallback(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := seedSnapshotKnowledge(t, s, "k_legacy", acl.ID)

	// Create v2, then remove the v1 snapshot to simulate a pre-R-04 legacy
	// version row that has no knowledge_version_chunk rows.
	k2 := k
	k2.Title = "Legacy v2"
	k2.Summary = "legacy v2 summary"
	k2.Version = 2
	k2.UpdatedAt = "2026-02-01T00:00:00Z"
	v2chunk0 := snapshotChunk(k.ID+"_chunk0", k.ID, 0, "legacy v2 summary", "hash-v2", []float32{0.4, 0.6}, acl.ID, 6, "doc-v2")
	if err := s.UpdateKnowledgeWithChunk(ctx, k2, &v2chunk0, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "DELETE FROM knowledge_version_chunk WHERE knowledge_id=? AND version=1", k.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 0 {
		t.Fatalf("legacy v1 snapshot rows = %d, want 0", n)
	}

	// Legacy fallback: caller rebuilds chunk 0 from the restored summary and
	// preserves sibling chunks; only the supplied chunk row is updated.
	restored := k
	restored.Title = "legacy restored title"
	restored.Summary = "legacy restored summary"
	restored.Status = "active"
	restored.Version = 1
	restored.UpdatedAt = "2026-03-01T00:00:00Z"
	rebuild := snapshotChunk(k.ID+"_chunk0", k.ID, 0, "legacy restored summary", "hash-restored", []float32{9, 9}, acl.ID, 6, "doc-v2")
	if err := s.RestoreKnowledgeVersion(ctx, restored, &rebuild); err != nil {
		t.Fatalf("legacy restore: %v", err)
	}
	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "legacy restored title" || got.Summary != "legacy restored summary" || got.Version != 1 || got.Status != "active" {
		t.Fatalf("legacy restored knowledge = %+v", got)
	}
	chunks, err := s.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("legacy restored chunks = %d, want 2: %+v", len(chunks), chunks)
	}
	if chunks[0].ID != k.ID+"_chunk0" || chunks[0].Content != "legacy restored summary" || chunks[0].ContentHash != "hash-restored" || !reflect.DeepEqual(chunks[0].Embedding, []float32{9, 9}) {
		t.Fatalf("legacy restored chunk0 = %+v", chunks[0])
	}
	if chunks[1].ID != k.ID+"_chunk1" || chunks[1].Content != "snapshot companion" || !reflect.DeepEqual(chunks[1].Embedding, []float32{0, 1}) {
		t.Fatalf("legacy restore changed sibling chunk: %+v", chunks[1])
	}
	// No hidden snapshot is fabricated for the legacy version; v2's is trimmed.
	if n, _ := s.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 0 {
		t.Fatalf("legacy restore fabricated snapshot rows: %d", n)
	}
	if n, _ := s.CountKnowledgeVersionChunks(ctx, k.ID, 2); n != 0 {
		t.Fatalf("legacy restore did not trim v2 snapshot rows: %d", n)
	}

	t.Run("legacy version with no existing chunks creates chunk 0", func(t *testing.T) {
		now := "2026-01-01T00:00:00Z"
		empty := domain.Knowledge{
			ID: "k_legacy_empty", NodeID: "node_k_legacy_empty", Title: "Empty", Summary: "empty summary",
			ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl.ID,
			Status: "provisional", Confidence: 0.5, SourceType: "manual", Version: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := s.SaveKnowledgeBundle(ctx, empty, nil, nil, "alice"); err != nil {
			t.Fatal(err)
		}
		empty2 := empty
		empty2.Title = "Empty v2"
		empty2.Summary = "empty v2 summary"
		empty2.Version = 2
		empty2.UpdatedAt = "2026-02-01T00:00:00Z"
		if err := s.UpdateKnowledgeWithChunk(ctx, empty2, nil, "bob"); err != nil {
			t.Fatal(err)
		}
		// Legacy v1 had no chunk snapshot; rebuild a chunk 0.
		rebuildEmpty := snapshotChunk("k_legacy_empty_chunk0", empty.ID, 0, "empty summary", "hash-empty", []float32{1, 1}, acl.ID, 0, "")
		restoredEmpty := empty
		restoredEmpty.Version = 1
		restoredEmpty.Title = "Empty restored"
		restoredEmpty.Summary = "empty restored summary"
		restoredEmpty.Status = "active"
		restoredEmpty.UpdatedAt = "2026-03-01T00:00:00Z"
		if err := s.RestoreKnowledgeVersion(ctx, restoredEmpty, &rebuildEmpty); err != nil {
			t.Fatalf("restore chunkless legacy knowledge: %v", err)
		}
		gotChunks, err := s.GetKnowledgeChunks(ctx, empty.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(gotChunks) != 1 || gotChunks[0].Content != "empty summary" || gotChunks[0].ID != "k_legacy_empty_chunk0" {
			t.Fatalf("restored chunkless legacy chunks = %+v", gotChunks)
		}
	})
}

func TestMigrateRecreatesKnowledgeVersionChunkTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "DROP TABLE knowledge_version_chunk"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("reopen upgraded db: %v", err)
	}
	defer reopened.Close()
	if _, err := reopened.DB.ExecContext(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk"); err != nil {
		t.Fatalf("knowledge_version_chunk missing after upgrade migration: %v", err)
	}
}

func TestDeleteKnowledgeCleansVersionChunkSnapshots(t *testing.T) {
	ctx := context.Background()

	t.Run("DeleteKnowledgeByID", func(t *testing.T) {
		s := testStore(t)
		acl, err := s.EnsureDefaultACL(ctx)
		if err != nil {
			t.Fatal(err)
		}
		k := seedSnapshotKnowledge(t, s, "k_del_id", acl.ID)
		if err := s.DeleteKnowledgeByID(ctx, k.ID); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id = ?", k.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("knowledge_version_chunk rows after DeleteKnowledgeByID = %d, want 0", n)
		}
	})

	t.Run("DeleteKnowledgeBySource", func(t *testing.T) {
		s := testStore(t)
		acl, err := s.EnsureDefaultACL(ctx)
		if err != nil {
			t.Fatal(err)
		}
		k := seedSnapshotKnowledge(t, s, "k_del_src", acl.ID)
		if err := s.DeleteKnowledgeBySource(ctx, k.SourceDocumentID); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id = ?", k.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("knowledge_version_chunk rows after DeleteKnowledgeBySource = %d, want 0", n)
		}
	})
}
