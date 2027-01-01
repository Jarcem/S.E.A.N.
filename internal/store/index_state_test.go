package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
)

func indexTestNow() string { return "2026-06-01T12:00:00Z" }

func seedIndexKnowledge(t *testing.T, s *Store, id, aclID, status string, validTo *string, sourceDocID string) domain.Knowledge {
	t.Helper()
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID: id, NodeID: "node_" + id, Title: "title " + id, Summary: "summary " + id,
		ProjectID: "proj", KnowledgeDomain: "domain", ACLPolicyID: aclID, Status: status,
		Confidence: 0.9, SourceType: "manual", SourceDocumentID: sourceDocID,
		ValidTo: validTo, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	chunks := []domain.KnowledgeChunk{
		{ID: id + "_c0", KnowledgeID: id, ChunkIndex: 0, Content: "content 0 " + id, ContentHash: "h0", Embedding: []float32{1, 0}, ACLPolicyID: aclID, PageNo: 1, SourceDocID: sourceDocID},
		{ID: id + "_c1", KnowledgeID: id, ChunkIndex: 1, Content: "content 1 " + id, ContentHash: "h1", Embedding: []float32{0, 1}, ACLPolicyID: aclID, PageNo: 2, SourceDocID: sourceDocID},
	}
	if err := s.SaveKnowledgeBundle(context.Background(), k, chunks, nil, "alice"); err != nil {
		t.Fatalf("seed knowledge %s: %v", id, err)
	}
	return k
}

func markIndexedFixture(t *testing.T, s *Store, id, fingerprint, model string, dim int) KnowledgeIndexState {
	t.Helper()
	ctx := context.Background()
	st, err := s.GetKnowledgeIndexState(ctx, id)
	if err != nil {
		t.Fatalf("get state %s: %v", id, err)
	}
	ok, err := s.MarkKnowledgeIndexed(ctx, id, st.Revision, fingerprint, model, dim)
	if err != nil || !ok {
		t.Fatalf("mark indexed %s: ok=%v err=%v", id, ok, err)
	}
	st, err = s.GetKnowledgeIndexState(ctx, id)
	if err != nil {
		t.Fatalf("reload state %s: %v", id, err)
	}
	return st
}

func seedIndexedKnowledge(t *testing.T, s *Store, id, aclID, status string, validTo *string) (domain.Knowledge, KnowledgeIndexState) {
	t.Helper()
	k := seedIndexKnowledge(t, s, id, aclID, status, validTo, "")
	st := markIndexedFixture(t, s, id, "fp-"+id, "model-a", 8)
	return k, st
}

func assertStateInvalidated(t *testing.T, s *Store, id string, before KnowledgeIndexState) KnowledgeIndexState {
	t.Helper()
	after, err := s.GetKnowledgeIndexState(context.Background(), id)
	if err != nil {
		t.Fatalf("get state after invalidation %s: %v", id, err)
	}
	if !after.Dirty {
		t.Fatalf("%s: state not dirty after write: %+v", id, after)
	}
	if after.Revision != before.Revision+1 {
		t.Fatalf("%s: revision = %d, want %d", id, after.Revision, before.Revision+1)
	}
	if after.LastError != "" {
		t.Fatalf("%s: last_error = %q, want cleared", id, after.LastError)
	}
	if after.NextRetryAt != nil {
		t.Fatalf("%s: next_retry_at = %q, want cleared", id, *after.NextRetryAt)
	}
	if after.IndexedFingerprint != before.IndexedFingerprint {
		t.Fatalf("%s: indexed_fingerprint = %q, want preserved %q", id, after.IndexedFingerprint, before.IndexedFingerprint)
	}
	if after.EmbeddingModel != before.EmbeddingModel || after.EmbeddingDim != before.EmbeddingDim {
		t.Fatalf("%s: embedding meta changed: %+v", id, after)
	}
	return after
}

// TestKnowledgeIndexInvalidationAcrossWritePaths exercises every store write
// path that mutates a knowledge row or its live chunks (and the erase paths)
// to prove each one marks knowledge_index_state dirty in the same transaction.
func TestKnowledgeIndexInvalidationAcrossWritePaths(t *testing.T) {
	ctx := context.Background()

	t.Run("save creates dirty state", func(t *testing.T) {
		s := testStore(t)
		acl, _ := s.EnsureDefaultACL(ctx)
		seedIndexKnowledge(t, s, "k_save", acl.ID, "active", nil, "")
		st, err := s.GetKnowledgeIndexState(ctx, "k_save")
		if err != nil {
			t.Fatalf("state after save: %v", err)
		}
		if !st.Dirty || st.Revision != 1 || st.IndexedFingerprint != "" || st.Attempts != 0 || st.LastError != "" || st.NextRetryAt != nil {
			t.Fatalf("state after save = %+v", st)
		}
	})

	// Each case seeds an active indexed item, performs one write, then checks
	// that revision advanced and dirty/error/retry fields were set as expected.
	cases := []struct {
		name string
		run  func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState)
	}{}
	addCase := func(name string, run func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState)) {
		cases = append(cases, struct {
			name string
			run  func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState)
		}{name, run})
	}

	addCase("UpdateKnowledge metadata", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		upd := k
		upd.Title = "updated title"
		upd.Version = 2
		upd.UpdatedAt = "2026-02-01T00:00:00Z"
		if err := s.UpdateKnowledge(ctx, upd, "bob"); err != nil {
			t.Fatal(err)
		}
	})
	addCase("UpdateKnowledgeWithChunk", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		upd := k
		upd.Title = "updated title"
		upd.Version = 2
		upd.UpdatedAt = "2026-02-01T00:00:00Z"
		ch := domain.KnowledgeChunk{ID: k.ID + "_c0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "edited", ContentHash: "he", Embedding: []float32{3, 4}, ACLPolicyID: aclID, PageNo: 3}
		if err := s.UpdateKnowledgeWithChunk(ctx, upd, &ch, "bob"); err != nil {
			t.Fatal(err)
		}
	})
	addCase("UpdateKnowledgeChunk", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		ch := domain.KnowledgeChunk{ID: k.ID + "_c0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "edited chunk", ContentHash: "hc", Embedding: []float32{5, 6}, ACLPolicyID: aclID, PageNo: 4}
		if err := s.UpdateKnowledgeChunk(ctx, ch); err != nil {
			t.Fatal(err)
		}
	})
	addCase("InsertKnowledgeChunk", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		ch := domain.KnowledgeChunk{ID: k.ID + "_c2", KnowledgeID: k.ID, ChunkIndex: 2, Content: "extra", ContentHash: "h2", Embedding: []float32{7, 8}, ACLPolicyID: aclID}
		if err := s.InsertKnowledgeChunk(ctx, ch); err != nil {
			t.Fatal(err)
		}
	})
	addCase("UpdateKnowledgeStatus", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		ok, err := s.UpdateKnowledgeStatus(ctx, k.ID, "rejected")
		if err != nil || !ok {
			t.Fatalf("UpdateKnowledgeStatus: ok=%v err=%v", ok, err)
		}
	})
	addCase("PromoteKnowledge", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		ok, err := s.PromoteKnowledge(ctx, k.ID, "active")
		if err != nil || !ok {
			t.Fatalf("PromoteKnowledge: ok=%v err=%v", ok, err)
		}
	})
	addCase("UpdateKnowledgeAuthority", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		ok, err := s.UpdateKnowledgeAuthority(ctx, k.ID, 2, "official")
		if err != nil || !ok {
			t.Fatalf("UpdateKnowledgeAuthority: ok=%v err=%v", ok, err)
		}
	})
	addCase("SetKnowledgeConflictState", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		if err := s.SetKnowledgeConflictState(ctx, k.ID, "open"); err != nil {
			t.Fatal(err)
		}
	})
	addCase("SupersedeKnowledge", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		if err := s.SupersedeKnowledge(ctx, k.ID, "k_survivor"); err != nil {
			t.Fatal(err)
		}
	})
	addCase("UpdateKnowledgeClassification", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		if err := s.UpdateKnowledgeClassification(ctx, k.ID, "proj-new", "domain-new"); err != nil {
			t.Fatal(err)
		}
	})
	addCase("RestoreKnowledgeVersion", func(t *testing.T, s *Store, aclID string, k domain.Knowledge, before KnowledgeIndexState) {
		restored := k
		restored.Title = "restored title"
		restored.UpdatedAt = "2026-02-02T00:00:00Z"
		if err := s.RestoreKnowledgeVersion(ctx, restored, nil); err != nil {
			t.Fatal(err)
		}
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			acl, err := s.EnsureDefaultACL(ctx)
			if err != nil {
				t.Fatal(err)
			}
			status := "active"
			if tc.name == "PromoteKnowledge" {
				status = "observed"
			}
			k, before := seedIndexedKnowledge(t, s, "k_path", acl.ID, status, nil)
			if before.Dirty {
				t.Fatalf("fixture not clean before write: %+v", before)
			}
			tc.run(t, s, acl.ID, k, before)
			assertStateInvalidated(t, s, k.ID, before)
		})
	}

	t.Run("EraseKnowledge retains dirty state", func(t *testing.T) {
		s := testStore(t)
		acl, _ := s.EnsureDefaultACL(ctx)
		k, before := seedIndexedKnowledge(t, s, "k_erase", acl.ID, "active", nil)
		if _, err := s.EraseKnowledge(ctx, k.ID); err != nil {
			t.Fatal(err)
		}
		after, err := s.GetKnowledgeIndexState(ctx, k.ID)
		if err != nil {
			t.Fatalf("erase deleted state row: %v", err)
		}
		if after.Dirty != before.Dirty || after.Revision != before.Revision || after.IndexedFingerprint != "fp-k_erase" || after.UpdatedAt != before.UpdatedAt {
			t.Fatalf("erase modified existing state: before=%+v after=%+v", before, after)
		}
		stale, err := s.ListStaleKnowledgeIndex(ctx, indexTestNow(), 10)
		if err != nil || len(stale) != 1 || stale[0].KnowledgeID != k.ID {
			t.Fatalf("erased knowledge not stale: %+v err=%v", stale, err)
		}
		// Deleting the state row after the derived index entry is removed is a
		// separate explicit operation.
		ok, err := s.DeleteKnowledgeIndexState(ctx, k.ID)
		if err != nil || !ok {
			t.Fatalf("delete state: ok=%v err=%v", ok, err)
		}
	})

	t.Run("EraseKnowledge leaves absent state absent", func(t *testing.T) {
		s := testStore(t)
		acl, _ := s.EnsureDefaultACL(ctx)
		k := seedIndexKnowledge(t, s, "k_erase_noindex", acl.ID, "active", nil, "")
		if _, err := s.DeleteKnowledgeIndexState(ctx, k.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EraseKnowledge(ctx, k.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetKnowledgeIndexState(ctx, k.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("erase created state row: err=%v", err)
		}
	})

	t.Run("DeleteKnowledgeBySource retains dirty state", func(t *testing.T) {
		s := testStore(t)
		acl, _ := s.EnsureDefaultACL(ctx)
		k, before := seedIndexedKnowledge(t, s, "k_bysource", acl.ID, "active", nil)
		// seedIndexedKnowledge uses an empty source doc; attach the id and
		// snapshot it before the source cleanup.
		if _, err := s.exec(ctx, "UPDATE knowledge SET source_document_id = ? WHERE id = ?", "src-reindex", k.ID); err != nil {
			t.Fatal(err)
		}
		before, err := s.GetKnowledgeIndexState(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteKnowledgeBySource(ctx, "src-reindex"); err != nil {
			t.Fatal(err)
		}
		after, err := s.GetKnowledgeIndexState(ctx, k.ID)
		if err != nil {
			t.Fatalf("source cleanup deleted state row: %v", err)
		}
		if after.Dirty != before.Dirty || after.Revision != before.Revision || after.IndexedFingerprint != before.IndexedFingerprint || after.UpdatedAt != before.UpdatedAt {
			t.Fatalf("source cleanup modified existing state: before=%+v after=%+v", before, after)
		}
		stale, err := s.ListStaleKnowledgeIndex(ctx, indexTestNow(), 10)
		if err != nil || len(stale) != 1 || stale[0].KnowledgeID != k.ID {
			t.Fatalf("source-cleaned knowledge not stale: %+v err=%v", stale, err)
		}
	})

	t.Run("UpdateKnowledgeWithChunk rollback does not invalidate", func(t *testing.T) {
		s := testStore(t)
		acl, _ := s.EnsureDefaultACL(ctx)
		k, before := seedIndexedKnowledge(t, s, "k_rollback", acl.ID, "active", nil)
		if _, err := s.DB.ExecContext(ctx, "CREATE TRIGGER fail_index_chunk BEFORE UPDATE ON knowledge_chunk WHEN OLD.id = 'k_rollback_c0' BEGIN SELECT RAISE(ABORT, 'forced chunk failure'); END"); err != nil {
			t.Fatal(err)
		}
		upd := k
		upd.Version = 2
		upd.UpdatedAt = "2026-02-01T00:00:00Z"
		ch := domain.KnowledgeChunk{ID: k.ID + "_c0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "edited", ContentHash: "he", Embedding: []float32{3, 4}, ACLPolicyID: acl.ID}
		err := s.UpdateKnowledgeWithChunk(ctx, upd, &ch, "bob")
		if err == nil || !strings.Contains(err.Error(), "forced chunk failure") {
			t.Fatalf("error = %v, want forced failure", err)
		}
		st, err := s.GetKnowledgeIndexState(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Dirty || st.Revision != before.Revision || st.IndexedFingerprint != before.IndexedFingerprint {
			t.Fatalf("rolled-back edit changed state: %+v", st)
		}
		if _, err := s.DB.ExecContext(ctx, "DROP TRIGGER fail_index_chunk"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("missing rows do not create or dirty state", func(t *testing.T) {
		s := testStore(t)
		if ok, err := s.UpdateKnowledgeStatus(ctx, "no_such", "active"); err != nil || ok {
			t.Fatalf("UpdateKnowledgeStatus missing: ok=%v err=%v", ok, err)
		}
		if err := s.SetKnowledgeConflictState(ctx, "no_such", "open"); err != nil {
			t.Fatal(err)
		}
		if err := s.SupersedeKnowledge(ctx, "no_such", "other"); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateKnowledgeClassification(ctx, "no_such", "p", "d"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetKnowledgeIndexState(ctx, "no_such"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("state for missing knowledge = %v, want ErrNotFound", err)
		}
	})
}

func TestKnowledgeIndexStateCASAndFailure(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := seedIndexKnowledge(t, s, "k_cas", acl.ID, "active", nil, "")

	// A failed attempt keeps dirty, increments attempts, records error/retry
	// and leaves revision untouched.
	retryAt := "2026-06-01T13:00:00Z"
	ok, err := s.MarkKnowledgeIndexFailed(ctx, k.ID, 1, "provider timeout", retryAt)
	if err != nil || !ok {
		t.Fatalf("mark failed: ok=%v err=%v", ok, err)
	}
	st, err := s.GetKnowledgeIndexState(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Dirty || st.Revision != 1 || st.Attempts != 1 || st.LastError != "provider timeout" || st.NextRetryAt == nil || *st.NextRetryAt != retryAt {
		t.Fatalf("state after failure = %+v", st)
	}

	// A successful index write at the matching revision clears dirty/error/
	// attempts and records fingerprint/model/dim/indexed_at.
	ok, err = s.MarkKnowledgeIndexed(ctx, k.ID, st.Revision, "fp-1", "model-a", 16)
	if err != nil || !ok {
		t.Fatalf("mark indexed: ok=%v err=%v", ok, err)
	}
	st, err = s.GetKnowledgeIndexState(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Dirty || st.Revision != 1 || st.IndexedFingerprint != "fp-1" || st.EmbeddingModel != "model-a" || st.EmbeddingDim != 16 {
		t.Fatalf("state after index = %+v", st)
	}
	if st.IndexedAt == nil || *st.IndexedAt == "" || st.Attempts != 0 || st.LastError != "" || st.NextRetryAt != nil {
		t.Fatalf("index success did not clear error state: %+v", st)
	}

	// Wrong revision on a clean row is rejected and leaves the row untouched.
	if ok, err := s.MarkKnowledgeIndexed(ctx, k.ID, 99, "fp-stale", "model-x", 32); err != nil || ok {
		t.Fatalf("mismatched CAS: ok=%v err=%v", ok, err)
	}
	st2, _ := s.GetKnowledgeIndexState(ctx, k.ID)
	if st2.Dirty != st.Dirty || st2.Revision != st.Revision || st2.IndexedFingerprint != st.IndexedFingerprint || st2.EmbeddingModel != st.EmbeddingModel || st2.EmbeddingDim != st.EmbeddingDim {
		t.Fatalf("mismatched CAS changed state: %+v -> %+v", st, st2)
	}

	// An edit invalidates the row (revision 2) while an old index write is in
	// flight. The old CAS must fail and must not clear dirty.
	upd := k
	upd.Title = "edited during index"
	upd.Version = 2
	upd.UpdatedAt = "2026-02-01T00:00:00Z"
	if err := s.UpdateKnowledge(ctx, upd, "bob"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkKnowledgeIndexed(ctx, k.ID, 1, "fp-old-inflight", "model-a", 16); err != nil || ok {
		t.Fatalf("stale CAS after edit: ok=%v err=%v", ok, err)
	}
	st, err = s.GetKnowledgeIndexState(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Dirty || st.Revision != 2 || st.IndexedFingerprint != "fp-1" || st.EmbeddingModel != "model-a" || st.EmbeddingDim != 16 {
		t.Fatalf("stale CAS changed dirty/newer state: %+v", st)
	}
	// A stale failure for revision 1 must not bump attempts or overwrite error.
	if ok, err := s.MarkKnowledgeIndexFailed(ctx, k.ID, 1, "late failure", "2026-06-01T14:00:00Z"); err != nil || ok {
		t.Fatalf("stale failure: ok=%v err=%v", ok, err)
	}
	st, _ = s.GetKnowledgeIndexState(ctx, k.ID)
	if st.Attempts != 0 || st.LastError != "" || st.NextRetryAt != nil {
		t.Fatalf("stale failure modified state: %+v", st)
	}
	// The current revision succeeds and stores the new fingerprint.
	if ok, err := s.MarkKnowledgeIndexed(ctx, k.ID, 2, "fp-2", "model-b", 32); err != nil || !ok {
		t.Fatalf("current CAS: ok=%v err=%v", ok, err)
	}
	st, _ = s.GetKnowledgeIndexState(ctx, k.ID)
	if st.Dirty || st.Revision != 2 || st.IndexedFingerprint != "fp-2" || st.EmbeddingModel != "model-b" || st.EmbeddingDim != 32 {
		t.Fatalf("state after current CAS = %+v", st)
	}

	// New import paths may mark an item indexed before any state row exists.
	if ok, err := s.MarkKnowledgeIndexed(ctx, "k_import_only", 1, "fp-import", "model-b", 32); err != nil || !ok {
		t.Fatalf("insert-on-missing CAS: ok=%v err=%v", ok, err)
	}
	im, err := s.GetKnowledgeIndexState(ctx, "k_import_only")
	if err != nil {
		t.Fatal(err)
	}
	if im.Dirty || im.Revision != 1 || im.IndexedFingerprint != "fp-import" || im.EmbeddingModel != "model-b" || im.EmbeddingDim != 32 || im.IndexedAt == nil {
		t.Fatalf("inserted state = %+v", im)
	}
	if ok, err := s.MarkKnowledgeIndexed(ctx, "k_import_only", 1, "fp-import-2", "model-b", 32); err != nil || !ok {
		t.Fatalf("update same revision: ok=%v err=%v", ok, err)
	}
	if ok, err := s.MarkKnowledgeIndexed(ctx, "k_import_only", 2, "fp-import-3", "model-b", 32); err != nil || ok {
		t.Fatalf("mismatched insert path CAS: ok=%v err=%v", ok, err)
	}

	// Failure without an existing state row creates a dirty row.
	if ok, err := s.MarkKnowledgeIndexFailed(ctx, "k_fail_only", 1, "first failure", ""); err != nil || !ok {
		t.Fatalf("insert-on-missing failure: ok=%v err=%v", ok, err)
	}
	fm, err := s.GetKnowledgeIndexState(ctx, "k_fail_only")
	if err != nil {
		t.Fatal(err)
	}
	if !fm.Dirty || fm.Revision != 1 || fm.Attempts != 1 || fm.LastError != "first failure" || fm.NextRetryAt != nil {
		t.Fatalf("inserted failure state = %+v", fm)
	}
	if ok, err := s.MarkKnowledgeIndexFailed(ctx, "k_fail_only", 1, "second failure", "2026-06-01T15:00:00Z"); err != nil || !ok {
		t.Fatalf("second failure: ok=%v err=%v", ok, err)
	}
	fm, _ = s.GetKnowledgeIndexState(ctx, "k_fail_only")
	if !fm.Dirty || fm.Revision != 1 || fm.Attempts != 2 || fm.LastError != "second failure" || fm.NextRetryAt == nil || *fm.NextRetryAt != "2026-06-01T15:00:00Z" {
		t.Fatalf("second failure state = %+v", fm)
	}
}

func TestNextIndexRetryAtBackoff(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		attempts int
		want     time.Duration
	}{
		{0, 30 * time.Second},
		{1, 30 * time.Second},
		{2, time.Minute},
		{3, 2 * time.Minute},
		{4, 4 * time.Minute},
		{8, 64 * time.Minute}, // capped at 1h
		{20, 60 * time.Minute},
	}
	for _, tc := range cases {
		got, err := time.Parse(time.RFC3339Nano, NextIndexRetryAt(base, tc.attempts))
		if err != nil {
			t.Fatalf("attempts %d: parse: %v", tc.attempts, err)
		}
		if !got.Equal(base.Add(tc.want)) && !(tc.want > time.Hour && got.Equal(base.Add(time.Hour))) {
			t.Fatalf("attempts %d: retry at %v, want +%v", tc.attempts, got, tc.want)
		}
	}
}

func TestDirtyKnowledgeIndexQuery(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, _ := s.EnsureDefaultACL(ctx)
	now := indexTestNow()

	due, _ := seedIndexedKnowledge(t, s, "k_due", acl.ID, "active", nil)
	future, futureState := seedIndexedKnowledge(t, s, "k_future", acl.ID, "active", nil)
	retryDue, _ := seedIndexedKnowledge(t, s, "k_retry_due", acl.ID, "active", nil)
	_, _ = seedIndexedKnowledge(t, s, "k_clean", acl.ID, "active", nil)
	orphan, _ := seedIndexedKnowledge(t, s, "k_orphan", acl.ID, "active", nil)
	if _, err := s.EraseKnowledge(ctx, orphan.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateKnowledgeIndex(ctx, due.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateKnowledgeIndex(ctx, retryDue.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkKnowledgeIndexFailed(ctx, future.ID, futureState.Revision, "retry later", "2030-01-01T00:00:00Z"); err != nil || !ok {
		t.Fatalf("mark future failure: ok=%v err=%v", ok, err)
	}

	idsOf := func(states []KnowledgeIndexState) map[string]KnowledgeIndexState {
		out := map[string]KnowledgeIndexState{}
		for _, st := range states {
			out[st.KnowledgeID] = st
		}
		return out
	}

	got, err := s.ListDirtyKnowledgeIndex(ctx, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	gotMap := idsOf(got)
	if len(gotMap) != 2 || gotMap[due.ID].KnowledgeID == "" || gotMap[retryDue.ID].KnowledgeID == "" {
		t.Fatalf("dirty due = %+v, want %s and %s", got, due.ID, retryDue.ID)
	}
	if _, ok := gotMap[future.ID]; ok {
		t.Fatalf("future retry returned as due: %+v", got)
	}
	if _, ok := gotMap["k_clean"]; ok {
		t.Fatalf("clean row returned as dirty: %+v", got)
	}
	if _, ok := gotMap[orphan.ID]; ok {
		t.Fatalf("orphan state returned by dirty query: %+v", got)
	}

	limited, err := s.ListDirtyKnowledgeIndex(ctx, now, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited dirty = %+v err=%v, want 1", limited, err)
	}

	later, err := s.ListDirtyKnowledgeIndex(ctx, "2030-06-01T00:00:00Z", 10)
	if err != nil {
		t.Fatal(err)
	}
	if m := idsOf(later); len(m) != 3 || m[future.ID].KnowledgeID == "" {
		t.Fatalf("dirty after retry deadline = %+v, want 3 including future", later)
	}

	count, err := s.CountDirtyKnowledgeIndex(ctx)
	if err != nil || count != 3 {
		t.Fatalf("CountDirty = %d err=%v, want 3", count, err)
	}
}

func TestStaleKnowledgeIndexQuery(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, _ := s.EnsureDefaultACL(ctx)
	now := indexTestNow()

	// Stale cases.
	orphan, _ := seedIndexedKnowledge(t, s, "k_stale_orphan", acl.ID, "active", nil)
	if _, err := s.EraseKnowledge(ctx, orphan.ID); err != nil {
		t.Fatal(err)
	}
	rejected := seedIndexKnowledge(t, s, "k_stale_rejected", acl.ID, "active", nil, "")
	markIndexedFixture(t, s, rejected.ID, "fp-rejected", "model-a", 8)
	if _, err := s.UpdateKnowledgeStatus(ctx, rejected.ID, "rejected"); err != nil {
		t.Fatal(err)
	}
	past := "2025-01-01T00:00:00Z"
	expired := seedIndexKnowledge(t, s, "k_stale_expired", acl.ID, "active", &past, "")
	markIndexedFixture(t, s, expired.ID, "fp-expired", "model-a", 8)
	malformed := "not-a-timestamp"
	malformedK := seedIndexKnowledge(t, s, "k_stale_malformed", acl.ID, "active", &malformed, "")
	markIndexedFixture(t, s, malformedK.ID, "fp-malformed", "model-a", 8)
	observed := seedIndexKnowledge(t, s, "k_stale_observed", acl.ID, "observed", nil, "")
	markIndexedFixture(t, s, observed.ID, "fp-observed", "model-a", 8)

	// Not stale: searchable rows or rows without a recorded fingerprint.
	_, _ = seedIndexedKnowledge(t, s, "k_ok_active", acl.ID, "active", nil)
	futureVT := "2030-01-01T00:00:00Z"
	_, _ = seedIndexedKnowledge(t, s, "k_ok_provisional", acl.ID, "provisional", &futureVT)
	noFP := seedIndexKnowledge(t, s, "k_no_fp_rejected", acl.ID, "active", nil, "")
	if _, err := s.UpdateKnowledgeStatus(ctx, noFP.ID, "rejected"); err != nil {
		t.Fatal(err)
	}
	erasedNoFP := seedIndexKnowledge(t, s, "k_no_fp_erased", acl.ID, "active", nil, "")
	if _, err := s.EraseKnowledge(ctx, erasedNoFP.ID); err != nil {
		t.Fatal(err)
	}

	stale, err := s.ListStaleKnowledgeIndex(ctx, now, 20)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, st := range stale {
		got[st.KnowledgeID] = true
	}
	want := []string{orphan.ID, rejected.ID, expired.ID, malformedK.ID, observed.ID}
	if len(got) != len(want) {
		t.Fatalf("stale = %+v, want %v", stale, want)
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("stale missing %s: %+v", id, stale)
		}
	}
	for _, id := range []string{"k_ok_active", "k_ok_provisional", noFP.ID, erasedNoFP.ID} {
		if got[id] {
			t.Fatalf("non-stale %s reported stale: %+v", id, stale)
		}
	}

	count, err := s.CountStaleKnowledgeIndex(ctx, now)
	if err != nil || count != len(want) {
		t.Fatalf("CountStale = %d err=%v, want %d", count, err, len(want))
	}
	limited, err := s.ListStaleKnowledgeIndex(ctx, now, 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limited stale = %+v err=%v, want 2", limited, err)
	}
	// A time before valid_to expiry makes the expired item searchable again.
	early, err := s.ListStaleKnowledgeIndex(ctx, "2024-01-01T00:00:00Z", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range early {
		if st.KnowledgeID == expired.ID {
			t.Fatalf("expired item reported stale before expiry: %+v", early)
		}
	}
}

func TestKnowledgeIndexStateGetListDeleteClear(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, _ := s.EnsureDefaultACL(ctx)
	_, _ = seedIndexedKnowledge(t, s, "k_state_a", acl.ID, "active", nil)
	_, _ = seedIndexedKnowledge(t, s, "k_state_b", acl.ID, "active", nil)

	all, err := s.ListKnowledgeIndexStates(ctx, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("list states = %+v err=%v, want 2", all, err)
	}
	if all[0].KnowledgeID != "k_state_a" || all[1].KnowledgeID != "k_state_b" {
		t.Fatalf("states not ordered by id: %+v", all)
	}
	limited, err := s.ListKnowledgeIndexStates(ctx, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited list = %+v err=%v", limited, err)
	}

	ok, err := s.DeleteKnowledgeIndexState(ctx, "k_state_a")
	if err != nil || !ok {
		t.Fatalf("delete state: ok=%v err=%v", ok, err)
	}
	if ok, err := s.DeleteKnowledgeIndexState(ctx, "k_state_a"); err != nil || ok {
		t.Fatalf("second delete: ok=%v err=%v", ok, err)
	}
	if _, err := s.GetKnowledgeIndexState(ctx, "k_state_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted state = %v, want ErrNotFound", err)
	}

	removed, err := s.ClearKnowledgeIndexState(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("clear removed=%d err=%v, want 1", removed, err)
	}
	if _, err := s.GetKnowledgeIndexState(ctx, "k_state_b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("state after clear = %v, want ErrNotFound", err)
	}
	if n, err := s.CountDirtyKnowledgeIndex(ctx); err != nil || n != 0 {
		t.Fatalf("dirty count after clear = %d err=%v", n, err)
	}
	if n, err := s.CountStaleKnowledgeIndex(ctx, indexTestNow()); err != nil || n != 0 {
		t.Fatalf("stale count after clear = %d err=%v", n, err)
	}
}

func TestMigrateV4ToV5AddsIndexStateAndChunkMetaColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v4.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := []string{
		`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`,
		`INSERT INTO schema_migrations(version,applied_at) VALUES('1','2026-01-01T00:00:00Z'),('2','2026-01-01T00:00:00Z'),('3','2026-01-01T00:00:00Z'),('4','2026-01-01T00:00:00Z')`,
		`CREATE TABLE knowledge_chunk (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  chunk_index INTEGER NOT NULL,
  content TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  embedding BLOB,
  acl_policy_id TEXT NOT NULL,
  page_no INTEGER NOT NULL DEFAULT 0,
  source_doc_id TEXT NOT NULL DEFAULT ''
)`,
		`CREATE TABLE knowledge_version_chunk (
  knowledge_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  chunk_id TEXT NOT NULL,
  chunk_index INTEGER NOT NULL,
  content TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  embedding BLOB,
  acl_policy_id TEXT NOT NULL DEFAULT '',
  page_no INTEGER NOT NULL DEFAULT 0,
  source_doc_id TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (knowledge_id, version, chunk_index)
)`,
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES('legacy_c0','legacy_k',0,'legacy content','legacy_hash',X'0000803F00000040','acl',3,'doc')`,
		`INSERT INTO knowledge_version_chunk(knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES('legacy_k',1,'legacy_c0',0,'legacy content','legacy_hash',X'0000803F00000040','acl',3,'doc')`,
	}
	for _, ddl := range legacyDDL {
		if _, err := raw.Exec(ddl); err != nil {
			t.Fatalf("seed legacy v4: %v", err)
		}
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open legacy v4 db: %v", err)
	}
	defer st.Close()

	for _, col := range []string{"embedding_model", "embedding_dim"} {
		for _, table := range []string{"knowledge_chunk", "knowledge_version_chunk"} {
			ok, err := st.hasColumn(ctx, table, col)
			if err != nil || !ok {
				t.Fatalf("%s.%s not added: ok=%v err=%v", table, col, ok, err)
			}
		}
	}
	var name string
	if err := st.queryRow(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='knowledge_index_state'").Scan(&name); err != nil {
		t.Fatalf("knowledge_index_state table not created: %v", err)
	}
	if err := st.queryRow(ctx, "SELECT name FROM sqlite_master WHERE type='index' AND name='idx_knowledge_index_dirty'").Scan(&name); err != nil {
		t.Fatalf("idx_knowledge_index_dirty not created: %v", err)
	}
	v, err := st.SchemaVersion(ctx)
	if err != nil || v != "6" {
		t.Fatalf("schema version = %q err=%v, want 6", v, err)
	}
	var versions int
	if err := st.queryRow(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&versions); err != nil || versions != 6 {
		t.Fatalf("schema_migrations count = %d err=%v, want 6", versions, err)
	}

	// Legacy rows and embeddings survive the upgrade with default metadata.
	var emb []byte
	var model string
	var dim int
	if err := st.queryRow(ctx, "SELECT embedding,embedding_model,embedding_dim FROM knowledge_chunk WHERE id='legacy_c0'").Scan(&emb, &model, &dim); err != nil {
		t.Fatal(err)
	}
	if string(emb) != string([]byte{0x00, 0x00, 0x80, 0x3F, 0x00, 0x00, 0x00, 0x40}) || model != "" || dim != 0 {
		t.Fatalf("legacy live chunk = emb=%x model=%q dim=%d", emb, model, dim)
	}
	if err := st.queryRow(ctx, "SELECT embedding,embedding_model,embedding_dim FROM knowledge_version_chunk WHERE knowledge_id='legacy_k' AND version=1 AND chunk_index=0").Scan(&emb, &model, &dim); err != nil {
		t.Fatal(err)
	}
	if len(emb) != 8 || model != "" || dim != 0 {
		t.Fatalf("legacy version chunk = emb=%x model=%q dim=%d", emb, model, dim)
	}

	// Backfill fills unknown model/dim on both tables and returns touched rows.
	touched, err := st.BackfillChunkEmbeddingMeta(ctx, "model-v5", 32)
	if err != nil || touched != 2 {
		t.Fatalf("backfill touched=%d err=%v, want 2", touched, err)
	}
	if err := st.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_chunk WHERE id='legacy_c0'").Scan(&model, &dim); err != nil || model != "model-v5" || dim != 32 {
		t.Fatalf("live chunk meta after backfill = %q/%d err=%v", model, dim, err)
	}
	if err := st.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_version_chunk WHERE knowledge_id='legacy_k' AND version=1 AND chunk_index=0").Scan(&model, &dim); err != nil || model != "model-v5" || dim != 32 {
		t.Fatalf("version chunk meta after backfill = %q/%d err=%v", model, dim, err)
	}
	// Existing values are never overwritten; partial rows keep their known half.
	for _, q := range []string{
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id,embedding_model,embedding_dim) VALUES('keep','k',0,'c','h',NULL,'acl',0,'','keep-model',0)`,
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id,embedding_model,embedding_dim) VALUES('keepdim','k',1,'c','h',NULL,'acl',0,'','',64)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	touched, err = st.BackfillChunkEmbeddingMeta(ctx, "model-v5", 32)
	if err != nil || touched != 2 {
		t.Fatalf("partial backfill touched=%d err=%v, want 2", touched, err)
	}
	if err := st.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_chunk WHERE id='keep'").Scan(&model, &dim); err != nil || model != "keep-model" || dim != 32 {
		t.Fatalf("partial row keep = %q/%d err=%v", model, dim, err)
	}
	if err := st.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_chunk WHERE id='keepdim'").Scan(&model, &dim); err != nil || model != "model-v5" || dim != 64 {
		t.Fatalf("partial row keepdim = %q/%d err=%v", model, dim, err)
	}
	if touched, err := st.BackfillChunkEmbeddingMeta(ctx, "model-v5", 32); err != nil || touched != 0 {
		t.Fatalf("idempotent backfill touched=%d err=%v, want 0", touched, err)
	}

	// Reopen keeps the migration idempotent and the schema at v6.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("reopen migrated db: %v", err)
	}
	defer st2.Close()
	if v, err := st2.SchemaVersion(ctx); err != nil || v != "6" {
		t.Fatalf("schema version after reopen = %q err=%v, want 6", v, err)
	}
	var migrationRows int
	if err := st2.queryRow(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&migrationRows); err != nil {
		t.Fatal(err)
	} else if migrationRows != 6 {
		t.Fatalf("schema_migrations rows after reopen = %d, want 6", migrationRows)
	}
}

func TestFreshSchemaHasV5IndexStateAndChunkMeta(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if v, err := s.SchemaVersion(ctx); err != nil || v != "6" {
		t.Fatalf("schema version = %q err=%v, want 6", v, err)
	}
	var n int
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_knowledge_index_dirty'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("dirty index missing: n=%d err=%v", n, err)
	}
	for _, table := range []string{"knowledge_chunk", "knowledge_version_chunk"} {
		for _, col := range []string{"embedding_model", "embedding_dim"} {
			ok, err := s.hasColumn(ctx, table, col)
			if err != nil || !ok {
				t.Fatalf("fresh schema missing %s.%s: ok=%v err=%v", table, col, ok, err)
			}
		}
	}
}

func TestEmbeddingRebuildReadAndUpdate(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID: "k_rebuild", NodeID: "node_rebuild", Title: "rebuild", Summary: "rebuild summary",
		ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: acl.ID, Status: "active",
		Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	chunks := []domain.KnowledgeChunk{
		{ID: "rb_c0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "already current", ContentHash: "h0", Embedding: []float32{1, 2, 3, 4}, ACLPolicyID: acl.ID},
		{ID: "rb_c1", KnowledgeID: k.ID, ChunkIndex: 1, Content: "old model", ContentHash: "h1", Embedding: []float32{9, 8}, ACLPolicyID: acl.ID},
		{ID: "rb_c2", KnowledgeID: k.ID, ChunkIndex: 2, Content: "wrong dim", ContentHash: "h2", Embedding: []float32{5, 6}, ACLPolicyID: acl.ID},
		{ID: "rb_c3", KnowledgeID: k.ID, ChunkIndex: 3, Content: "null embedding", ContentHash: "h3", Embedding: []float32{7}, ACLPolicyID: acl.ID},
	}
	if err := s.SaveKnowledgeBundle(ctx, k, chunks, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	// Mark live c0 current, leave c1 old model/dim, c2 current model with wrong
	// dim, c3 NULL embedding with current metadata. Version snapshot v1 c0 is
	// current; v1 c1 stays unknown.
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model='target', embedding_dim=4 WHERE id='rb_c0'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model='old-model', embedding_dim=2 WHERE id='rb_c1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model='target', embedding_dim=2 WHERE id='rb_c2'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model='target', embedding_dim=4, embedding=NULL WHERE id='rb_c3'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_version_chunk SET embedding_model='target', embedding_dim=4 WHERE knowledge_id='k_rebuild' AND version=1 AND chunk_index IN (0,2,3)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE knowledge_version_chunk SET embedding_model='old-model', embedding_dim=2 WHERE knowledge_id='k_rebuild' AND version=1 AND chunk_index=1"); err != nil {
		t.Fatal(err)
	}

	live, version, err := s.CountChunksNeedingEmbedding(ctx, "target", 4)
	if err != nil || live != 3 || version != 1 {
		t.Fatalf("count needing embedding = live %d version %d err=%v, want 3/1", live, version, err)
	}

	// Batch read returns every row needing rebuild, with keys and content.
	batch, err := s.ListLiveChunksNeedingEmbedding(ctx, "target", 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 3 {
		t.Fatalf("live rebuild rows = %d, want 3: %+v", len(batch), batch)
	}
	byID := map[string]ChunkEmbeddingRebuildRow{}
	for _, r := range batch {
		byID[r.ID] = r
	}
	if r, ok := byID["rb_c1"]; !ok || r.KnowledgeID != k.ID || r.ChunkIndex != 1 || r.Content != "old model" || r.ContentHash != "h1" || r.EmbeddingModel != "old-model" || r.EmbeddingDim != 2 || !r.HasEmbedding || len(r.Embedding) != 2 || r.Embedding[0] != 9 {
		t.Fatalf("rb_c1 row = %+v", r)
	}
	if r, ok := byID["rb_c2"]; !ok || r.EmbeddingDim != 2 || !r.HasEmbedding {
		t.Fatalf("rb_c2 row = %+v", r)
	}
	if r, ok := byID["rb_c3"]; !ok || r.HasEmbedding || r.EmbeddingModel != "target" || r.EmbeddingDim != 4 {
		t.Fatalf("rb_c3 row = %+v", r)
	}
	if _, ok := byID["rb_c0"]; ok {
		t.Fatalf("already current row listed for rebuild: %+v", batch)
	}
	// Limit is respected and ordering is deterministic.
	one, err := s.ListLiveChunksNeedingEmbedding(ctx, "target", 4, 1)
	if err != nil || len(one) != 1 || one[0].ID != "rb_c1" {
		t.Fatalf("limited live rebuild = %+v err=%v", one, err)
	}

	// Recompute live rows one by one; each update also stores model/dim so the
	// next batch query naturally advances (resumable without a cursor).
	if err := s.UpdateLiveChunkEmbedding(ctx, "rb_c1", []float32{1.5, 2.5, 3.5, 4.5}, "target", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLiveChunkEmbedding(ctx, "rb_c2", []float32{2, 2, 2, 2}, "target", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLiveChunkEmbedding(ctx, "rb_c3", []float32{3, 3, 3, 3}, "target", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLiveChunkEmbedding(ctx, "no_such_chunk", []float32{1}, "target", 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing live chunk update = %v, want ErrNotFound", err)
	}
	remaining, err := s.ListLiveChunksNeedingEmbedding(ctx, "target", 4, 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining live rebuild rows = %+v err=%v, want 0", remaining, err)
	}
	// The recomputed live c1 BLOB and metadata persisted; the version snapshot
	// c1 (still old model) was not touched by the live update.
	var emb []byte
	var model string
	var dim int
	if err := s.queryRow(ctx, "SELECT embedding,embedding_model,embedding_dim FROM knowledge_chunk WHERE id='rb_c1'").Scan(&emb, &model, &dim); err != nil {
		t.Fatal(err)
	}
	gotEmb := decodeEmbedding(emb)
	if model != "target" || dim != 4 || len(gotEmb) != 4 || gotEmb[0] != 1.5 || gotEmb[3] != 4.5 {
		t.Fatalf("rb_c1 after update = model=%q dim=%d emb=%v", model, dim, gotEmb)
	}
	if err := s.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_version_chunk WHERE knowledge_id='k_rebuild' AND version=1 AND chunk_index=1").Scan(&model, &dim); err != nil || model != "old-model" || dim != 2 {
		t.Fatalf("version c1 changed by live update = %q/%d err=%v", model, dim, err)
	}

	// Version snapshot rows are keyed by (knowledge_id, version, chunk_index).
	vrows, err := s.ListVersionChunksNeedingEmbedding(ctx, "target", 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(vrows) != 1 {
		t.Fatalf("version rebuild rows = %d, want 1: %+v", len(vrows), vrows)
	}
	vr := vrows[0]
	if vr.KnowledgeID != k.ID || vr.Version != 1 || vr.ChunkIndex != 1 || vr.ID != "rb_c1" || vr.Content != "old model" || vr.ContentHash != "h1" || !vr.HasEmbedding || vr.EmbeddingModel != "old-model" || vr.EmbeddingDim != 2 {
		t.Fatalf("version rebuild row = %+v", vr)
	}
	if err := s.UpdateVersionChunkEmbedding(ctx, k.ID, 1, 1, []float32{6, 7, 8, 9}, "target", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateVersionChunkEmbedding(ctx, k.ID, 99, 1, []float32{1}, "target", 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version chunk update = %v, want ErrNotFound", err)
	}
	live, version, err = s.CountChunksNeedingEmbedding(ctx, "target", 4)
	if err != nil || live != 0 || version != 0 {
		t.Fatalf("count after rebuild = live %d version %d err=%v, want 0/0", live, version, err)
	}
	if err := s.queryRow(ctx, "SELECT embedding,embedding_model,embedding_dim FROM knowledge_version_chunk WHERE knowledge_id='k_rebuild' AND version=1 AND chunk_index=1").Scan(&emb, &model, &dim); err != nil {
		t.Fatal(err)
	}
	gotEmb = decodeEmbedding(emb)
	if model != "target" || dim != 4 || len(gotEmb) != 4 || gotEmb[0] != 6 || gotEmb[3] != 9 {
		t.Fatalf("version c1 after update = model=%q dim=%d emb=%v", model, dim, gotEmb)
	}

	// C1 is explicitly not in scope: every live and version snapshot row still
	// exists with an embedding after the rebuild.
	var liveCount, versionCount, nullEmb int
	if err := s.queryRow(ctx, "SELECT COUNT(*), SUM(CASE WHEN embedding IS NULL THEN 1 ELSE 0 END) FROM knowledge_chunk WHERE knowledge_id='k_rebuild'").Scan(&liveCount, &nullEmb); err != nil {
		t.Fatal(err)
	}
	if liveCount != 4 || nullEmb != 0 {
		t.Fatalf("live rows after rebuild = count %d null-embedding %d, want 4/0", liveCount, nullEmb)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge_version_chunk WHERE knowledge_id='k_rebuild' AND version=1").Scan(&versionCount); err != nil || versionCount != 4 {
		t.Fatalf("version rows after rebuild = %d err=%v, want 4", versionCount, err)
	}
}
