package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// indexFakeBackend is a controllable SearchBackend that also implements the
// optional backend.ReplacingIndexer contract. It records index/delete calls and
// can fail index or delete requests and run a hook while an index request is in
// flight (used to simulate a concurrent edit for the CAS test).
type indexFakeBackend struct {
	mu           sync.Mutex
	indexCalls   int
	replaceCalls int
	indexed      []backend.IndexChunk
	replaceIDs   [][]string
	deleted      []string
	failIndex    bool
	failDelete   bool
	failIndexFor map[string]bool
	result       backend.IndexResult
	onIndex      func()
}

func (f *indexFakeBackend) perform(chunks []backend.IndexChunk) error {
	f.mu.Lock()
	fail := f.failIndex
	for _, c := range chunks {
		if f.failIndexFor != nil && f.failIndexFor[c.KnowledgeID] {
			fail = true
		}
	}
	if !fail {
		f.indexed = append(f.indexed, chunks...)
	}
	hook := f.onIndex
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fail {
		return fmt.Errorf("search index unavailable")
	}
	return nil
}

func (f *indexFakeBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	f.mu.Lock()
	f.indexCalls++
	f.mu.Unlock()
	return f.perform(chunks)
}

func (f *indexFakeBackend) IndexWithReplace(ctx context.Context, chunks []backend.IndexChunk, replaceKnowledgeIDs []string) (backend.IndexResult, error) {
	f.mu.Lock()
	f.replaceCalls++
	f.replaceIDs = append(f.replaceIDs, append([]string(nil), replaceKnowledgeIDs...))
	res := f.result
	f.mu.Unlock()
	if err := f.perform(chunks); err != nil {
		return backend.IndexResult{}, err
	}
	return res, nil
}

func (f *indexFakeBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (f *indexFakeBackend) DeleteKnowledge(ctx context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDelete {
		return fmt.Errorf("search index delete unavailable")
	}
	f.deleted = append(f.deleted, ids...)
	return nil
}

func (f *indexFakeBackend) Health(ctx context.Context) error { return nil }

func (f *indexFakeBackend) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.indexCalls = 0
	f.replaceCalls = 0
	f.indexed = nil
	f.replaceIDs = nil
	f.deleted = nil
	f.failIndex = false
	f.failDelete = false
	f.failIndexFor = nil
	f.result = backend.IndexResult{}
	f.onIndex = nil
}

func (f *indexFakeBackend) indexedKnowledgeIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for _, c := range f.indexed {
		if !seen[c.KnowledgeID] {
			seen[c.KnowledgeID] = true
			out = append(out, c.KnowledgeID)
		}
	}
	return out
}

func (f *indexFakeBackend) deletedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

func (f *indexFakeBackend) replaceCallsSnapshot() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.replaceIDs))
	for i, ids := range f.replaceIDs {
		out[i] = append([]string(nil), ids...)
	}
	return out
}

func (f *indexFakeBackend) indexCallsCount() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.indexCalls, f.replaceCalls
}

// seedIndexedKnowledge creates one knowledge item with real hash embeddings
// through the store (which marks its index state dirty), one chunk per content
// string.
func seedIndexedKnowledge(t *testing.T, s *Service, id, acl, status, summary string, contents ...string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: "node_" + id, Title: "title " + id, Summary: summary,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
		Status: status, Confidence: 0.9, SourceType: "manual", Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if len(contents) == 0 {
		contents = []string{summary}
	}
	chunks := make([]domain.KnowledgeChunk, 0, len(contents))
	for i, content := range contents {
		vec64 := s.Embedder.Embed(content)
		vec := make([]float32, len(vec64))
		for j := range vec64 {
			vec[j] = float32(vec64[j])
		}
		chunks = append(chunks, domain.KnowledgeChunk{
			ID:          fmt.Sprintf("%s_chunk%d", id, i),
			KnowledgeID: id,
			ChunkIndex:  i,
			Content:     content,
			ContentHash: sha256Hex([]byte(content)),
			Embedding:   vec,
			ACLPolicyID: acl,
			PageNo:      i + 1,
			SourceDocID: "doc_" + id,
		})
	}
	if err := s.St.SaveKnowledgeBundle(ctx, k, chunks, nil, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", id, err)
	}
	return k
}

func mustIndexState(t *testing.T, st *store.Store, id string) store.KnowledgeIndexState {
	t.Helper()
	got, err := st.GetKnowledgeIndexState(context.Background(), id)
	if err != nil {
		t.Fatalf("get index state %s: %v", id, err)
	}
	return got
}

func indexAuditEvents(t *testing.T, st *store.Store, action string) []domain.AuditEvent {
	t.Helper()
	rows, err := st.DB.QueryContext(context.Background(),
		"SELECT id,ts,actor,actor_type,action,resource_type,resource_id,acl_policy_id,decision,detail,ip FROM audit_log WHERE action = ? ORDER BY ts, id", action)
	if err != nil {
		t.Fatalf("query audit %s: %v", action, err)
	}
	defer rows.Close()
	out := []domain.AuditEvent{}
	for rows.Next() {
		var e domain.AuditEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.ActorType, &e.Action, &e.ResourceType, &e.ResourceID, &e.ACLPolicyID, &e.Decision, &e.Detail, &e.IP); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func containsAllStrings(got []string, want ...string) bool {
	set := map[string]bool{}
	for _, v := range got {
		set[v] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

func TestIndexFingerprintStableAndSensitive(t *testing.T) {
	s, _, acl := testService(t)
	k := domain.Knowledge{ID: "k_fp", ACLPolicyID: acl, SourceSessionID: "sess-a", Status: "active", Title: "Title", Summary: "Summary", ProjectID: "proj", AuthorityLevel: 2}
	chunks := []domain.KnowledgeChunk{
		{ID: "c0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "first chunk", PageNo: 1, ACLPolicyID: acl, Embedding: []float32{0.5, -1.25, 3}},
		{ID: "c1", KnowledgeID: k.ID, ChunkIndex: 1, Content: "second chunk", PageNo: 4, ACLPolicyID: acl, Embedding: []float32{}},
	}
	base := s.indexFingerprint(k, chunks)

	// Fields that do not affect index content must not change the fingerprint.
	metadataOnly := k
	metadataOnly.Title = "Other title"
	metadataOnly.Summary = "Other summary"
	metadataOnly.ProjectID = "other-project"
	metadataOnly.AuthorityLevel = 9
	metadataOnly.AuthorityReason = "changed"
	future := "2030-01-01T00:00:00Z"
	metadataOnly.ValidTo = &future
	if got := s.indexFingerprint(metadataOnly, chunks); got != base {
		t.Fatalf("metadata-only change changed fingerprint: %s != %s", got, base)
	}
	// Chunk order is normalized by (chunk_index, id).
	reordered := []domain.KnowledgeChunk{chunks[1], chunks[0]}
	if got := s.indexFingerprint(k, reordered); got != base {
		t.Fatalf("chunk order changed fingerprint: %s != %s", got, base)
	}

	clone := func() []domain.KnowledgeChunk {
		out := make([]domain.KnowledgeChunk, len(chunks))
		copy(out, chunks)
		for i := range out {
			out[i].Embedding = append([]float32(nil), chunks[i].Embedding...)
		}
		return out
	}
	if got := s.indexFingerprint(k, clone()[:1]); got == base {
		t.Fatal("chunk removal did not change fingerprint")
	}
	changed := clone()
	changed[0].Content = "first chunk edited"
	if got := s.indexFingerprint(k, changed); got == base {
		t.Fatal("chunk content change did not change fingerprint")
	}
	changed = clone()
	changed[0].PageNo = 2
	if got := s.indexFingerprint(k, changed); got == base {
		t.Fatal("page_no change did not change fingerprint")
	}
	changed = clone()
	changed[0].ACLPolicyID = "acl-other"
	if got := s.indexFingerprint(k, changed); got == base {
		t.Fatal("chunk ACL change did not change fingerprint")
	}
	changed = clone()
	changed[0].Embedding[1] = -2.5
	if got := s.indexFingerprint(k, changed); got == base {
		t.Fatal("embedding change did not change fingerprint")
	}
	changed = clone()
	changed[1].Embedding = []float32{1}
	if got := s.indexFingerprint(k, changed); got == base {
		t.Fatal("empty vs non-empty embedding did not change fingerprint")
	}
	// Knowledge-level ACL, source session and the effective model/dim are part
	// of the fingerprint.
	kACL := k
	kACL.ACLPolicyID = "acl-other"
	if got := s.indexFingerprint(kACL, chunks); got == base {
		t.Fatal("knowledge ACL change did not change fingerprint")
	}
	kSession := k
	kSession.SourceSessionID = "sess-b"
	if got := s.indexFingerprint(kSession, chunks); got == base {
		t.Fatal("source session change did not change fingerprint")
	}
	oldModel, oldDim := s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim
	defer func() { s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim = oldModel, oldDim }()
	s.Cfg.EmbeddingModel = "other-model"
	if got := s.indexFingerprint(k, chunks); got == base {
		t.Fatal("embedding model change did not change fingerprint")
	}
	s.Cfg.EmbeddingModel = oldModel
	s.Cfg.EmbeddingDim = oldDim + 8
	if got := s.indexFingerprint(k, chunks); got == base {
		t.Fatal("embedding dim change did not change fingerprint")
	}
}

func TestIndexKnowledgeSuccessFailureAndCAS(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	k := seedIndexedKnowledge(t, s, "k_event", acl, "active", "event summary", "event chunk")
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Success: dirty cleared, fingerprint/model/dim recorded, attempts reset.
	if err := s.indexKnowledge(ctx, k, chunks); err != nil {
		t.Fatalf("indexKnowledge: %v", err)
	}
	if calls, _ := fake.indexCallsCount(); calls != 1 {
		t.Fatalf("index calls = %d, want 1", calls)
	}
	wantFP := s.indexFingerprint(k, chunks)
	stt := mustIndexState(t, st, k.ID)
	if stt.Dirty || stt.IndexedFingerprint != wantFP || stt.EmbeddingModel != s.Cfg.EmbeddingModel || stt.EmbeddingDim != s.Cfg.EmbeddingDim {
		t.Fatalf("state after success = %+v, want clean fp=%s", stt, wantFP)
	}
	if stt.Attempts != 0 || stt.LastError != "" || stt.NextRetryAt != nil {
		t.Fatalf("state retry fields after success = %+v", stt)
	}

	// Failure: keeps dirty, records error/attempts/next_retry_at.
	if err := st.InvalidateKnowledgeIndex(ctx, k.ID); err != nil {
		t.Fatal(err)
	}
	fake.failIndex = true
	if err := s.indexKnowledge(ctx, k, chunks); err == nil {
		t.Fatal("indexKnowledge succeeded despite backend failure")
	}
	failed := mustIndexState(t, st, k.ID)
	if !failed.Dirty {
		t.Fatal("failed index write cleared dirty")
	}
	if failed.Attempts != 1 || !strings.Contains(failed.LastError, "search index unavailable") || failed.NextRetryAt == nil {
		t.Fatalf("state after failure = %+v", failed)
	}
	if failed.IndexedFingerprint != wantFP {
		t.Fatalf("failed write overwrote indexed fingerprint: %q", failed.IndexedFingerprint)
	}

	// Concurrent edit while the index request is in flight: the CAS must fail
	// and the row must stay dirty for the newer revision.
	fake.failIndex = false
	edited := false
	fake.onIndex = func() {
		if !edited {
			edited = true
			if ierr := st.InvalidateKnowledgeIndex(ctx, k.ID); ierr != nil {
				t.Errorf("concurrent invalidate: %v", ierr)
			}
		}
	}
	if err := s.indexKnowledge(ctx, k, chunks); err != nil {
		t.Fatalf("indexKnowledge with concurrent edit: %v", err)
	}
	afterCAS := mustIndexState(t, st, k.ID)
	if !afterCAS.Dirty {
		t.Fatalf("stale index success cleared dirty despite concurrent edit: %+v", afterCAS)
	}
	if afterCAS.Revision <= failed.Revision {
		t.Fatalf("revision did not advance under concurrent edit: %+v", afterCAS)
	}
}

func TestReconcileIndexBaselineAndIdleAudit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	active := seedIndexedKnowledge(t, s, "k_base_active", acl, "active", "baseline active summary", "baseline active summary")
	provisional := seedIndexedKnowledge(t, s, "k_base_prov", acl, "provisional", "baseline provisional summary", "baseline provisional summary")
	rejected := seedIndexedKnowledge(t, s, "k_base_rejected", acl, "rejected", "baseline rejected summary", "baseline rejected summary")

	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if res.Indexed != 1 || res.StaleDeleted != 1 || res.Batches != 1 || res.Failed != 0 {
		t.Fatalf("baseline result = %+v, want indexed=1 stale=1 batches=1", res)
	}
	if got := fake.indexedKnowledgeIDs(); len(got) != 1 || got[0] != active.ID {
		t.Fatalf("baseline indexed ids = %v, want [%s]", got, active.ID)
	}
	if !containsAllStrings(fake.deletedIDs(), rejected.ID) {
		t.Fatalf("baseline did not purge rejected knowledge: %v", fake.deletedIDs())
	}
	if containsAllStrings(fake.deletedIDs(), provisional.ID) || containsAllStrings(fake.deletedIDs(), active.ID) {
		t.Fatalf("baseline purged searchable knowledge: %v", fake.deletedIDs())
	}
	marker, ok, err := st.GetSetting(ctx, IndexStateBaselineMarkerKey)
	if err != nil || !ok || marker != "done" {
		t.Fatalf("baseline marker = %q ok=%t err=%v, want done", marker, ok, err)
	}
	emb, err := s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.BuiltAt == "" {
		t.Fatal("baseline did not set index_meta.built_at")
	}
	activeState := mustIndexState(t, st, active.ID)
	if activeState.Dirty || activeState.IndexedFingerprint == "" {
		t.Fatalf("active state after baseline = %+v", activeState)
	}
	provState := mustIndexState(t, st, provisional.ID)
	if provState.Dirty || provState.IndexedFingerprint != "" {
		t.Fatalf("provisional state after baseline = %+v, want clean empty", provState)
	}
	if _, err := st.GetKnowledgeIndexState(ctx, rejected.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected state row still present: %v", err)
	}
	firstAudits := indexAuditEvents(t, st, "index_reconcile")
	if len(firstAudits) != 1 {
		t.Fatalf("index_reconcile audits = %d, want 1", len(firstAudits))
	}
	if d := firstAudits[0].Detail; !strings.Contains(d, "indexed=1") || !strings.Contains(d, "purged=1") || !strings.Contains(d, "batches=1") || !strings.Contains(d, "duration_ms=") {
		t.Fatalf("index_reconcile audit detail = %q", d)
	}

	// Idle pass: zero index/delete calls, still one index_reconcile audit and
	// the last-run setting.
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("idle reconcile: %v", err)
	}
	if res.Indexed != 0 || res.Cleaned != 0 || res.Batches != 0 || res.Dirty != 0 || res.Failed != 0 {
		t.Fatalf("idle result = %+v, want zero", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 0 {
		t.Fatalf("idle reconcile called index backend: index=%d replace=%d", ic, rc)
	}
	if len(fake.deletedIDs()) != 0 {
		t.Fatalf("idle reconcile deleted %v", fake.deletedIDs())
	}
	if got := len(indexAuditEvents(t, st, "index_reconcile")); got != 2 {
		t.Fatalf("index_reconcile audits after idle pass = %d, want 2", got)
	}
	if v, ok, err := st.GetSetting(ctx, IndexReconcileLastRunSettingKey); err != nil || !ok || v == "" {
		t.Fatalf("index_reconcile_last_run_at = %q ok=%t err=%v", v, ok, err)
	}
}

func TestReconcileIndexWritesOnlyChangedKnowledge(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	a := seedIndexedKnowledge(t, s, "k_chg_a", acl, "active", "alpha summary", "alpha chunk")
	b := seedIndexedKnowledge(t, s, "k_chg_b", acl, "active", "beta summary", "beta chunk")
	if _, err := s.ReconcileIndexReport(ctx); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if got := len(fake.indexedKnowledgeIDs()); got != 2 {
		t.Fatalf("baseline indexed %d knowledge, want 2", got)
	}

	// Edit only A's chunk directly in the store (as if the event path never
	// ran): reconcile must send a single replace batch containing only A.
	chunksA, err := st.GetKnowledgeChunks(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated := chunksA[0]
	updated.Content = "alpha chunk edited in store"
	updated.ContentHash = sha256Hex([]byte(updated.Content))
	updated.Embedding = testEmbedF32(s, updated.Content)
	if err := st.UpdateKnowledgeChunk(ctx, updated); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	fake.result = backend.IndexResult{Indexed: 1, ReplacedKnowledgeIDs: []string{a.ID}, RemovedChunks: 2}
	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("changed reconcile: %v", err)
	}
	if res.Dirty != 1 || res.Indexed != 1 || res.Cleaned != 0 || res.Batches != 1 || res.Failed != 0 {
		t.Fatalf("changed result = %+v", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 1 {
		t.Fatalf("changed reconcile calls index=%d replace=%d, want only 1 replace", ic, rc)
	}
	replaceIDs := fake.replaceCallsSnapshot()
	if len(replaceIDs) != 1 || len(replaceIDs[0]) != 1 || replaceIDs[0][0] != a.ID {
		t.Fatalf("replace ids = %v, want [[%s]]", replaceIDs, a.ID)
	}
	if got := fake.indexedKnowledgeIDs(); len(got) != 1 || got[0] != a.ID {
		t.Fatalf("changed reconcile indexed ids = %v, want [%s]", got, a.ID)
	}
	updatedChunks, err := st.GetKnowledgeChunks(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	stateA := mustIndexState(t, st, a.ID)
	if stateA.Dirty || stateA.IndexedFingerprint != s.indexFingerprint(a, updatedChunks) {
		t.Fatalf("state A after changed reconcile = %+v", stateA)
	}
	stateB := mustIndexState(t, st, b.ID)
	if stateB.Dirty || stateB.IndexedFingerprint == "" {
		t.Fatalf("state B changed unexpectedly: %+v", stateB)
	}
	replaceAudits := indexAuditEvents(t, st, "index_replace")
	if len(replaceAudits) != 1 {
		t.Fatalf("index_replace audits = %d, want 1", len(replaceAudits))
	}
	detail := replaceAudits[0].Detail
	for _, want := range []string{"batch_id=", "knowledge_ids=" + a.ID, "chunks=1", "removed_chunks=2", "at="} {
		if !strings.Contains(detail, want) {
			t.Fatalf("index_replace detail = %q, missing %q", detail, want)
		}
	}

	// Metadata-only change (authority) invalidates the state row but leaves the
	// fingerprint identical: reconcile clears dirty without an index write.
	if _, err := st.UpdateKnowledgeAuthority(ctx, a.ID, 3, "metadata only"); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("metadata-only reconcile: %v", err)
	}
	if res.Dirty != 1 || res.Indexed != 0 || res.Cleaned != 1 || res.Batches != 0 {
		t.Fatalf("metadata-only result = %+v, want cleaned=1 no batches", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 0 {
		t.Fatalf("metadata-only reconcile wrote index: index=%d replace=%d", ic, rc)
	}
	stateA = mustIndexState(t, st, a.ID)
	if stateA.Dirty || stateA.IndexedFingerprint != s.indexFingerprint(a, updatedChunks) {
		t.Fatalf("metadata-only reconcile left state %+v", stateA)
	}
}

func TestReconcileIndexStaleAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	rejected := seedIndexedKnowledge(t, s, "k_stale_rejected", acl, "active", "stale summary", "stale chunk")
	orphan := seedIndexedKnowledge(t, s, "k_stale_orphan", acl, "active", "orphan summary", "orphan chunk")
	if _, err := s.ReconcileIndexReport(ctx); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	// Rejected: becomes non-searchable through the store (state row keeps its
	// recorded fingerprint). Orphan: the knowledge row is hard-deleted behind
	// the service's back, leaving the state row with a fingerprint.
	if _, err := st.UpdateKnowledgeStatus(ctx, rejected.ID, "rejected"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EraseKnowledge(ctx, orphan.ID); err != nil {
		t.Fatal(err)
	}
	// A state row without any recorded fingerprint only needs clearing.
	if err := st.InvalidateKnowledgeIndex(ctx, "k_ghost_empty"); err != nil {
		t.Fatal(err)
	}

	// Failed delete keeps the state rows and retries next pass.
	fake.reset()
	fake.failDelete = true
	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("failing stale reconcile returned error: %v", err)
	}
	if res.StaleDeleted != 0 || res.Failed != 2 || res.Cleaned != 1 {
		t.Fatalf("failed stale result = %+v, want stale=0 failed=2 cleaned=1", res)
	}
	if len(fake.deletedIDs()) != 0 {
		t.Fatalf("failed delete recorded as success: %v", fake.deletedIDs())
	}
	for _, id := range []string{rejected.ID, orphan.ID} {
		if stt := mustIndexState(t, st, id); stt.IndexedFingerprint == "" {
			t.Fatalf("state row %s lost its fingerprint after failed delete: %+v", id, stt)
		}
	}
	if _, err := st.GetKnowledgeIndexState(ctx, "k_ghost_empty"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty ghost state row not cleared: %v", err)
	}

	// Next pass succeeds: index rows and state rows are removed.
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("stale retry reconcile: %v", err)
	}
	if res.StaleDeleted != 2 || res.Failed != 0 {
		t.Fatalf("stale retry result = %+v, want stale=2", res)
	}
	if got := fake.deletedIDs(); !containsAllStrings(got, rejected.ID, orphan.ID) {
		t.Fatalf("stale delete ids = %v, want %s and %s", got, rejected.ID, orphan.ID)
	}
	for _, id := range []string{rejected.ID, orphan.ID} {
		if _, err := st.GetKnowledgeIndexState(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("state row %s still present after successful stale delete: %v", id, err)
		}
	}
}

func TestReconcileIndexProvisionalSemantics(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	p := seedIndexedKnowledge(t, s, "k_prov_sem", acl, "provisional", "provisional summary", "provisional chunk")

	// Baseline: provisional with no indexed state is not built and only its
	// dirty flag is cleared.
	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if res.Indexed != 0 || len(fake.indexedKnowledgeIDs()) != 0 {
		t.Fatalf("provisional was indexed during baseline: res=%+v indexed=%v", res, fake.indexedKnowledgeIDs())
	}
	stP := mustIndexState(t, st, p.ID)
	if stP.Dirty || stP.IndexedFingerprint != "" {
		t.Fatalf("provisional state = %+v, want clean empty", stP)
	}
	if res.Cleaned != 1 {
		t.Fatalf("baseline cleaned = %d, want 1", res.Cleaned)
	}

	// Approved (active) -> reconcile builds it.
	if _, err := st.UpdateKnowledgeStatus(ctx, p.ID, "active"); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("active reconcile: %v", err)
	}
	if res.Indexed != 1 || len(fake.indexedKnowledgeIDs()) != 1 || fake.indexedKnowledgeIDs()[0] != p.ID {
		t.Fatalf("active reconcile res=%+v indexed=%v", res, fake.indexedKnowledgeIDs())
	}
	stP = mustIndexState(t, st, p.ID)
	chunks, _ := st.GetKnowledgeChunks(ctx, p.ID)
	if stP.Dirty || stP.IndexedFingerprint != s.indexFingerprint(p, chunks) {
		t.Fatalf("active state = %+v", stP)
	}

	// Back to provisional with unchanged content: keep the indexed entry and
	// just clear dirty (no index write).
	if _, err := st.UpdateKnowledgeStatus(ctx, p.ID, "provisional"); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("provisional hold reconcile: %v", err)
	}
	if res.Indexed != 0 || res.Cleaned != 1 || res.Batches != 0 {
		t.Fatalf("provisional hold result = %+v, want cleaned=1 no write", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 0 {
		t.Fatalf("provisional hold wrote index: index=%d replace=%d", ic, rc)
	}
	stP = mustIndexState(t, st, p.ID)
	if stP.Dirty || stP.IndexedFingerprint != s.indexFingerprint(p, chunks) {
		t.Fatalf("provisional hold state = %+v", stP)
	}

	// Provisional with a recorded indexed state whose content changed is
	// refreshed (existing presence preserved) with a replace batch.
	edited := chunks[0]
	edited.Content = "provisional chunk edited"
	edited.ContentHash = sha256Hex([]byte(edited.Content))
	edited.Embedding = testEmbedF32(s, edited.Content)
	if err := st.UpdateKnowledgeChunk(ctx, edited); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	fake.result = backend.IndexResult{ReplacedKnowledgeIDs: []string{p.ID}, RemovedChunks: 1}
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("provisional refresh reconcile: %v", err)
	}
	if res.Indexed != 1 || res.Batches != 1 || len(fake.indexedKnowledgeIDs()) != 1 {
		t.Fatalf("provisional refresh res=%+v indexed=%v", res, fake.indexedKnowledgeIDs())
	}
	replaceIDs := fake.replaceCallsSnapshot()
	if len(replaceIDs) != 1 || len(replaceIDs[0]) != 1 || replaceIDs[0][0] != p.ID {
		t.Fatalf("provisional refresh replace ids = %v", replaceIDs)
	}
}

func TestDeleteIndexedKnowledgeStateCleanupAndFailureRetention(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	a := seedIndexedKnowledge(t, s, "k_del_ok", acl, "active", "delete ok summary", "delete ok chunk")
	b := seedIndexedKnowledge(t, s, "k_del_fail", acl, "active", "delete fail summary", "delete fail chunk")
	c := seedIndexedKnowledge(t, s, "k_del_pending", acl, "active", "delete pending summary", "delete pending chunk")
	if _, err := s.ReconcileIndexReport(ctx); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	fake.reset()

	// Successful erasure: index deleted first, then state row removed.
	if err := s.DeleteKnowledge(ctx, a.ID, "admin"); err != nil {
		t.Fatalf("DeleteKnowledge(a): %v", err)
	}
	if !containsAllStrings(fake.deletedIDs(), a.ID) {
		t.Fatalf("successful erasure did not delete index rows: %v", fake.deletedIDs())
	}
	if _, err := st.GetKnowledgeIndexState(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("state row %s not removed after successful index delete: %v", a.ID, err)
	}

	// Failed index delete: erasure still completes (old tolerance), the state
	// row stays behind as an orphan and reconcile retries the deletion.
	fake.reset()
	fake.failDelete = true
	if err := s.DeleteKnowledge(ctx, b.ID, "admin"); err != nil {
		t.Fatalf("DeleteKnowledge(b) with index failure: %v", err)
	}
	if _, err := st.GetKnowledge(ctx, b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("knowledge b not erased: %v", err)
	}
	stateB := mustIndexState(t, st, b.ID)
	if stateB.IndexedFingerprint == "" {
		t.Fatalf("failed erasure lost the orphan fingerprint: %+v", stateB)
	}

	// Failed index delete with no existing state row: a delete-pending state
	// row is recorded so the next reconcile still discovers the residual rows.
	if _, err := st.DeleteKnowledgeIndexState(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKnowledge(ctx, c.ID, "admin"); err != nil {
		t.Fatalf("DeleteKnowledge(c) with index failure: %v", err)
	}
	stateC := mustIndexState(t, st, c.ID)
	if stateC.IndexedFingerprint != indexDeletePendingFingerprint {
		t.Fatalf("delete-pending state = %+v, want fingerprint %q", stateC, indexDeletePendingFingerprint)
	}

	fake.reset()
	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("orphan reconcile: %v", err)
	}
	if res.StaleDeleted != 2 || res.Failed != 0 {
		t.Fatalf("orphan reconcile result = %+v, want stale=2", res)
	}
	if got := fake.deletedIDs(); !containsAllStrings(got, b.ID, c.ID) {
		t.Fatalf("orphan reconcile deleted %v, want %s and %s", got, b.ID, c.ID)
	}
	for _, id := range []string{b.ID, c.ID} {
		if _, err := st.GetKnowledgeIndexState(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("orphan state row %s still present: %v", id, err)
		}
	}
}

func TestVersionRollbackUsesReplace(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	k := seedRollbackKnowledge(t, s, "k_rb_replace", acl, "Replace v1", "v1 first", "active", "v1 first", "v1 companion")
	if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Replace v2", Summary: "v2 first"}, "editor"); err != nil {
		t.Fatalf("edit v2: %v", err)
	}
	fake.reset()
	restored, err := s.RollbackKnowledgeVersion(ctx, k.ID, 1, "admin")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if restored.Version != 1 || restored.Status != "active" {
		t.Fatalf("restored = %+v", restored)
	}
	if calls, _ := fake.indexCallsCount(); calls != 0 {
		t.Fatalf("rollback used plain Index %d times, want replace only", calls)
	}
	if len(fake.deletedIDs()) != 0 {
		t.Fatalf("replace-capable rollback issued a separate delete: %v", fake.deletedIDs())
	}
	replaceIDs := fake.replaceCallsSnapshot()
	if len(replaceIDs) != 1 || len(replaceIDs[0]) != 1 || replaceIDs[0][0] != k.ID {
		t.Fatalf("rollback replace ids = %v, want [[%s]]", replaceIDs, k.ID)
	}
	got := fake.indexedKnowledgeIDs()
	if len(got) != 1 || got[0] != k.ID {
		t.Fatalf("rollback indexed ids = %v, want [%s]", got, k.ID)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	state := mustIndexState(t, st, k.ID)
	if state.Dirty || state.IndexedFingerprint != s.indexFingerprint(restored, chunks) {
		t.Fatalf("rollback state = %+v, want clean fingerprint of restored chunks", state)
	}
}

func TestImportUsesReplaceAndMarksState(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	fake.result = backend.IndexResult{Indexed: 2, RemovedChunks: 3}
	s.Search = fake
	parser := &fakeDoclingParser{}
	parser.set(backend.ParseResult{Text: "handbook text", Items: pageItems(1, 2)})
	s.Parse = parser
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "handbook.pdf", Data: []byte("%PDF-fake-index"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, job.ID)
	ks := knowledgeBySource(t, st, doc.ID)
	if len(ks) != 2 {
		t.Fatalf("import knowledge rows = %d, want 2", len(ks))
	}
	wantIDs := []string{}
	for _, k := range ks {
		wantIDs = append(wantIDs, k.ID)
	}
	replaceIDs := fake.replaceCallsSnapshot()
	if len(replaceIDs) == 0 {
		t.Fatal("import did not use IndexWithReplace")
	}
	found := false
	for _, ids := range replaceIDs {
		if containsAllStrings(ids, wantIDs...) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("import replace ids = %v, want all of %v", replaceIDs, wantIDs)
	}
	if got := fake.indexedKnowledgeIDs(); len(got) != 2 {
		t.Fatalf("import indexed knowledge = %v, want the two bundles", got)
	}
	replaceAudits := indexAuditEvents(t, st, "index_replace")
	if len(replaceAudits) != 1 || !strings.Contains(replaceAudits[0].Detail, "removed_chunks=3") || !strings.Contains(replaceAudits[0].Detail, "chunks=2") {
		t.Fatalf("import index_replace audits = %+v", replaceAudits)
	}
	for _, id := range wantIDs {
		if !strings.Contains(replaceAudits[0].Detail, "knowledge_ids="+id) && !strings.Contains(replaceAudits[0].Detail, ","+id) {
			t.Fatalf("import index_replace detail %q missing knowledge %s", replaceAudits[0].Detail, id)
		}
	}
	for _, k := range ks {
		chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		state := mustIndexState(t, st, k.ID)
		if state.Dirty {
			t.Fatalf("import state for %s still dirty", k.ID)
		}
		if want := s.indexFingerprint(k, chunks); state.IndexedFingerprint != want {
			t.Fatalf("import state fingerprint for %s = %q, want %q", k.ID, state.IndexedFingerprint, want)
		}
		if state.EmbeddingModel != s.Cfg.EmbeddingModel || state.EmbeddingDim != s.Cfg.EmbeddingDim {
			t.Fatalf("import state model/dim for %s = %s/%d", k.ID, state.EmbeddingModel, state.EmbeddingDim)
		}
	}
}

func TestReconcileSkipsWhileEmbeddingRebuildRequired(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	seedIndexedKnowledge(t, s, "k_skip_rebuild", acl, "active", "skip summary", "skip chunk")
	if err := st.SetSetting(ctx, EmbeddingStatusSettingKey, EmbeddingStatusRebuildRequired); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingRebuildRequiredSettingKey, "true"); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("reconcile while rebuild_required returned error: %v", err)
	}
	if res.Indexed != 0 || res.Batches != 0 || res.StaleDeleted != 0 {
		t.Fatalf("reconcile while required did work: %+v", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 0 {
		t.Fatalf("reconcile while required wrote index: index=%d replace=%d", ic, rc)
	}
	if len(fake.deletedIDs()) != 0 {
		t.Fatalf("reconcile while required deleted %v", fake.deletedIDs())
	}
	audits := indexAuditEvents(t, st, "index_reconcile")
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "skipped=embedding_status=rebuild_required") {
		t.Fatalf("index_reconcile audit while required = %+v", audits)
	}
	if marker, ok, _ := st.GetSetting(ctx, IndexStateBaselineMarkerKey); ok && marker != "" {
		t.Fatalf("baseline marker written while required: %q", marker)
	}
	if _, ok, _ := st.GetSetting(ctx, IndexReconcileLastRunSettingKey); !ok {
		t.Fatal("index_reconcile_last_run_at not written for skipped pass")
	}
}

// stageEmbeddingRebuild mimics the offline CLI: clear index state, drop the
// baseline marker, write the target index_meta and stage a rebuilding state
// with phase=baseline_pending for the next service start.
func stageEmbeddingRebuild(t *testing.T, st *store.Store, model string, dim int) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.ClearKnowledgeIndexState(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", IndexStateBaselineMarkerKey); err != nil {
		t.Fatal(err)
	}
	now := domain.Now()
	meta := IndexMeta{EmbeddingModel: model, EmbeddingDim: dim, SchemaVersion: IndexMetaSchemaVersion, BuiltAt: "", LastRebuildAt: now}
	if err := st.SetSetting(ctx, IndexMetaSettingKey, mustIndexJSON(t, meta)); err != nil {
		t.Fatal(err)
	}
	progress := EmbeddingRebuildProgress{Phase: "db", Done: 1, Total: 1, StartedAt: now}
	progress.Phase = "baseline_pending"
	if err := st.SetSetting(ctx, EmbeddingRebuildProgressSettingKey, mustIndexJSON(t, progress)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingRebuildRequiredSettingKey, "true"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingRebuildLastErrorSettingKey, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingStatusSettingKey, EmbeddingStatusRebuilding); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingStatusUpdatedAtSettingKey, now); err != nil {
		t.Fatal(err)
	}
}

func mustIndexJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return string(b)
}

func TestReconcileEmbeddingBaselinePendingSuccess(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	active := seedIndexedKnowledge(t, s, "k_rebuild_active", acl, "active", "rebuild active summary", "rebuild active chunk")
	rejected := seedIndexedKnowledge(t, s, "k_rebuild_rejected", acl, "rejected", "rebuild rejected summary", "rebuild rejected chunk")
	stageEmbeddingRebuild(t, st, s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim)
	fake.reset()

	res, err := s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("baseline_pending reconcile: %v", err)
	}
	if res.Indexed != 1 || res.StaleDeleted != 1 || res.Failed != 0 {
		t.Fatalf("rebuild baseline result = %+v, want indexed=1 purged=1", res)
	}
	if got := fake.indexedKnowledgeIDs(); len(got) != 1 || got[0] != active.ID {
		t.Fatalf("rebuild baseline indexed = %v, want [%s]", got, active.ID)
	}
	if !containsAllStrings(fake.deletedIDs(), rejected.ID) {
		t.Fatalf("rebuild baseline did not purge rejected: %v", fake.deletedIDs())
	}
	emb, err := s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required || emb.IndexModel != s.Cfg.EmbeddingModel || emb.IndexDim != s.Cfg.EmbeddingDim {
		t.Fatalf("embedding state after baseline = %+v", emb)
	}
	if emb.BuiltAt == "" || emb.LastRebuildAt == "" || emb.SchemaVersion != IndexMetaSchemaVersion {
		t.Fatalf("index_meta after baseline = %+v", emb)
	}
	if emb.Progress.Phase != "done" || emb.Progress.Error != "" || emb.LastError != "" {
		t.Fatalf("progress after baseline = %+v last_error=%q", emb.Progress, emb.LastError)
	}
	if v, _, _ := st.GetSetting(ctx, EmbeddingRebuildRequiredSettingKey); v != "false" {
		t.Fatalf("embedding_rebuild_required = %q, want false", v)
	}
	if v, _, _ := st.GetSetting(ctx, EmbeddingRebuildLastSuccessSettingKey); v == "" {
		t.Fatal("embedding_rebuild_last_success_at not written")
	}
	if v, ok, _ := st.GetSetting(ctx, IndexStateBaselineMarkerKey); !ok || v != "done" {
		t.Fatalf("baseline marker = %q ok=%t, want done", v, ok)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_completed")); got != 1 {
		t.Fatalf("embedding_rebuild_completed audits = %d, want 1", got)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_failed")); got != 0 {
		t.Fatalf("unexpected embedding_rebuild_failed audits = %d", got)
	}
	if got := len(indexAuditEvents(t, st, "index_reconcile")); got != 1 {
		t.Fatalf("index_reconcile audits = %d, want 1", got)
	}
	// Retrieval works again after the rebuild completed.
	if _, err := s.SearchKnowledge(ctx, "rebuild active summary", SearchOptions{TopK: 5}, []string{acl}); err != nil {
		t.Fatalf("SearchKnowledge after baseline: %v", err)
	}
}

func TestReconcileEmbeddingBaselinePendingFailureAndRecovery(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &indexFakeBackend{}
	s.Search = fake
	seedIndexedKnowledge(t, s, "k_rebuild_fail", acl, "active", "rebuild failure summary", "rebuild failure chunk")
	stageEmbeddingRebuild(t, st, s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim)
	fake.reset()
	fake.failIndex = true

	res, err := s.ReconcileIndexReport(ctx)
	if err == nil {
		t.Fatal("baseline failure returned nil error")
	}
	if res.Failed == 0 {
		t.Fatalf("baseline failure result = %+v, want failed>0", res)
	}
	if marker, ok, _ := st.GetSetting(ctx, IndexStateBaselineMarkerKey); ok && marker != "" {
		t.Fatalf("failed baseline wrote marker: %q", marker)
	}
	emb, serr := s.EmbeddingState(ctx)
	if serr != nil {
		t.Fatal(serr)
	}
	if emb.Status != EmbeddingStatusFailed || !emb.Required || emb.LastError == "" || emb.Progress.Error == "" {
		t.Fatalf("embedding state after failed baseline = %+v", emb)
	}
	if v, _, _ := st.GetSetting(ctx, EmbeddingRebuildRequiredSettingKey); v != "true" {
		t.Fatalf("embedding_rebuild_required = %q, want true", v)
	}
	if v, _, _ := st.GetSetting(ctx, EmbeddingRebuildLastErrorSettingKey); v == "" {
		t.Fatal("embedding_rebuild_last_error not written on baseline failure")
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_failed")); got != 1 {
		t.Fatalf("embedding_rebuild_failed audits = %d, want 1", got)
	}
	reconcileAudits := indexAuditEvents(t, st, "index_reconcile")
	if len(reconcileAudits) != 1 || !strings.Contains(reconcileAudits[0].Detail, "error=") {
		t.Fatalf("index_reconcile audit after failed baseline = %+v", reconcileAudits)
	}
	// Retrieval fails closed with the failed state and the recovery command.
	_, searchErr := s.SearchKnowledge(ctx, "rebuild failure summary", SearchOptions{TopK: 5}, []string{acl})
	if searchErr == nil || !strings.Contains(searchErr.Error(), "embedding index is failed") || !strings.Contains(searchErr.Error(), "sean maintenance index rebuild --reembed") {
		t.Fatalf("search error in failed state = %v", searchErr)
	}

	// While failed, reconcile passes are skipped (no writes, no error, audit
	// each round) and do not block the scheduler.
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("reconcile while failed returned error: %v", err)
	}
	if res.Indexed != 0 || res.Batches != 0 {
		t.Fatalf("reconcile while failed did work: %+v", res)
	}
	if ic, rc := fake.indexCallsCount(); ic != 0 || rc != 0 {
		t.Fatalf("reconcile while failed wrote index: index=%d replace=%d", ic, rc)
	}
	reconcileAudits = indexAuditEvents(t, st, "index_reconcile")
	if len(reconcileAudits) != 2 || !strings.Contains(reconcileAudits[1].Detail, "skipped=embedding_status=failed") {
		t.Fatalf("skipped reconcile audit = %+v", reconcileAudits)
	}

	// Re-running the offline rebuild and starting the baseline again recovers.
	stageEmbeddingRebuild(t, st, s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim)
	fake.reset()
	res, err = s.ReconcileIndexReport(ctx)
	if err != nil {
		t.Fatalf("recovery baseline: %v", err)
	}
	if res.Indexed != 1 || res.Failed != 0 {
		t.Fatalf("recovery baseline result = %+v", res)
	}
	emb, err = s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required || emb.LastError != "" || emb.Progress.Phase != "done" {
		t.Fatalf("embedding state after recovery = %+v", emb)
	}
	if _, err := s.SearchKnowledge(ctx, "rebuild failure summary", SearchOptions{TopK: 5}, []string{acl}); err != nil {
		t.Fatalf("SearchKnowledge after recovery: %v", err)
	}
}
