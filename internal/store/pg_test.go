package store

import (
	"context"
	"os"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
)

// TestPostgresBackend is an opt-in integration test that runs against a real
// PostgreSQL instance when POSTGRES_DSN is set (used by PG CI).
func TestPostgresBackend(t *testing.T) {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_DSN not set")
	}
	cfg := config.Config{DBBackend: "postgres", PostgresDSN: dsn, ConfigSeed: 1, EmbeddingDim: 32, SQLitePath: ":memory:"}
	st, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{ID: "k_pg", NodeID: "k_pg", Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "k_pg_c", KnowledgeID: "k_pg", Content: "s", ContentHash: "h", ACLPolicyID: "acl"}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetKnowledge(ctx, "k_pg")
	if err != nil || got.Title != "t" {
		t.Fatalf("postgres roundtrip failed: %+v %v", got, err)
	}
}

// TestPostgresIndexState exercises the schema v5 index state and embedding
// rebuild helpers against PostgreSQL when POSTGRES_DSN is set (PG CI). It uses
// a unique knowledge id and checks only its own rows because the test database
// may be shared with other opt-in tests.
func TestPostgresIndexState(t *testing.T) {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_DSN not set")
	}
	ctx := context.Background()
	cfg := config.Config{DBBackend: "postgres", PostgresDSN: dsn, ConfigSeed: 1, EmbeddingDim: 32, SQLitePath: ":memory:"}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id := domain.NewID("k_pg_idx")
	now := domain.Now()
	k := domain.Knowledge{ID: id, NodeID: id, Title: "pg index", Summary: "pg index summary", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl-pg-idx", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	chunks := []domain.KnowledgeChunk{
		{ID: id + "_c0", KnowledgeID: id, ChunkIndex: 0, Content: "first", ContentHash: "h0", Embedding: []float32{1, 2, 3, 4}, ACLPolicyID: "acl-pg-idx"},
		{ID: id + "_c1", KnowledgeID: id, ChunkIndex: 1, Content: "second", ContentHash: "h1", Embedding: []float32{5, 6, 7, 8}, ACLPolicyID: "acl-pg-idx"},
	}
	if err := st.SaveKnowledgeBundle(ctx, k, chunks, nil, "admin"); err != nil {
		t.Fatalf("save bundle: %v", err)
	}
	state, err := st.GetKnowledgeIndexState(ctx, id)
	if err != nil {
		t.Fatalf("get state after save: %v", err)
	}
	if !state.Dirty || state.Revision != 1 {
		t.Fatalf("state after save = %+v", state)
	}
	if ok, err := st.MarkKnowledgeIndexed(ctx, id, state.Revision, "fp-pg", "model-pg", 4); err != nil || !ok {
		t.Fatalf("mark indexed: ok=%v err=%v", ok, err)
	}
	if ok, err := st.UpdateKnowledgeStatus(ctx, id, "rejected"); err != nil || !ok {
		t.Fatalf("update status: ok=%v err=%v", ok, err)
	}
	state, err = st.GetKnowledgeIndexState(ctx, id)
	if err != nil || !state.Dirty || state.Revision != 2 || state.IndexedFingerprint != "fp-pg" {
		t.Fatalf("state after status change = %+v err=%v", state, err)
	}
	if ok, err := st.MarkKnowledgeIndexed(ctx, id, 1, "fp-stale", "model-pg", 4); err != nil || ok {
		t.Fatalf("stale CAS: ok=%v err=%v", ok, err)
	}
	if ok, err := st.MarkKnowledgeIndexFailed(ctx, id, state.Revision, "pg failure", "2999-01-01T00:00:00Z"); err != nil || !ok {
		t.Fatalf("mark failed: ok=%v err=%v", ok, err)
	}
	state, err = st.GetKnowledgeIndexState(ctx, id)
	if err != nil || !state.Dirty || state.Attempts != 1 || state.LastError != "pg failure" || state.NextRetryAt == nil {
		t.Fatalf("state after failure = %+v err=%v", state, err)
	}
	// The stale/not-searchable row must be found by both the dirty deadline
	// query and the stale query (rejected status), including their LIMIT and
	// q()-converted placeholders on PostgreSQL.
	dirty, err := st.ListDirtyKnowledgeIndex(ctx, "2000-01-01T00:00:00Z", 5000)
	if err != nil {
		t.Fatalf("list dirty before deadline: %v", err)
	}
	for _, d := range dirty {
		if d.KnowledgeID == id {
			t.Fatalf("row returned before next_retry_at: %+v", d)
		}
	}
	dirty, err = st.ListDirtyKnowledgeIndex(ctx, "2999-06-01T00:00:00Z", 5000)
	if err != nil {
		t.Fatalf("list dirty after deadline: %v", err)
	}
	found := false
	for _, d := range dirty {
		if d.KnowledgeID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("dirty row %s missing after retry deadline", id)
	}
	stale, err := st.ListStaleKnowledgeIndex(ctx, domain.Now(), 5000)
	if err != nil {
		t.Fatalf("list stale: %v", err)
	}
	found = false
	for _, s := range stale {
		if s.KnowledgeID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("rejected indexed row %s missing from stale list", id)
	}

	// Chunk meta backfill and the rebuild read/update helpers.
	if _, err := st.BackfillChunkEmbeddingMeta(ctx, "model-pg", 4); err != nil {
		t.Fatalf("backfill meta: %v", err)
	}
	var model string
	var dim int
	if err := st.queryRow(ctx, "SELECT embedding_model,embedding_dim FROM knowledge_chunk WHERE id = ?", id+"_c0").Scan(&model, &dim); err != nil || model != "model-pg" || dim != 4 {
		t.Fatalf("live chunk meta = %q/%d err=%v", model, dim, err)
	}
	liveRows, err := st.ListLiveChunksNeedingEmbedding(ctx, "other-model", 8, 1000)
	if err != nil {
		t.Fatalf("list live rebuild: %v", err)
	}
	found = false
	for _, r := range liveRows {
		if r.ID == id+"_c0" {
			found = true
		}
	}
	if !found {
		t.Fatalf("live chunk %s missing from rebuild query", id+"_c0")
	}
	if err := st.UpdateLiveChunkEmbedding(ctx, id+"_c0", []float32{1, 1, 1, 1}, "other-model", 8); err != nil {
		t.Fatalf("update live embedding: %v", err)
	}
	versionRows, err := st.ListVersionChunksNeedingEmbedding(ctx, "other-model", 8, 1000)
	if err != nil {
		t.Fatalf("list version rebuild: %v", err)
	}
	found = false
	for _, r := range versionRows {
		if r.KnowledgeID == id && r.Version == 1 && r.ChunkIndex == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("version snapshot %s missing from rebuild query", id)
	}
	if err := st.UpdateVersionChunkEmbedding(ctx, id, 1, 0, []float32{2, 2, 2, 2}, "other-model", 8); err != nil {
		t.Fatalf("update version embedding: %v", err)
	}

	// Cleanup helpers. Erase retains the existing state row.
	beforeErase, err := st.GetKnowledgeIndexState(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EraseKnowledge(ctx, id); err != nil {
		t.Fatalf("erase: %v", err)
	}
	afterErase, err := st.GetKnowledgeIndexState(ctx, id)
	if err != nil {
		t.Fatalf("state after erase: %v", err)
	}
	if afterErase.Dirty != beforeErase.Dirty || afterErase.Revision != beforeErase.Revision || afterErase.IndexedFingerprint != beforeErase.IndexedFingerprint {
		t.Fatalf("erase modified state: before=%+v after=%+v", beforeErase, afterErase)
	}
	if ok, err := st.DeleteKnowledgeIndexState(ctx, id); err != nil || !ok {
		t.Fatalf("delete state: ok=%v err=%v", ok, err)
	}
}
