package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

func newEmbeddingTestEnv(t *testing.T, model string, dim int) (*Service, *store.Store, string, config.Config) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 424242, EmbeddingModel: model, EmbeddingDim: dim, SearchBackend: "embedded"}
	st, err := store.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	acl, err := st.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return s, st, acl.ID, cfg
}

func countChunkMeta(t *testing.T, st *store.Store, table, model string, dim int) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM "+table+" WHERE embedding_model = ? AND embedding_dim = ?", model, dim).Scan(&n); err != nil {
		t.Fatalf("count %s meta: %v", table, err)
	}
	return n
}

func TestEmbeddingStateFirstStartInitializesMetaAndBackfillsChunks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 424242, EmbeddingModel: "model-a", EmbeddingDim: 32, SearchBackend: "embedded"}
	st, err := store.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	acl, err := st.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := domain.Now()
	k := domain.Knowledge{ID: "k_legacy", NodeID: "k_legacy", Title: "Legacy", Summary: "legacy summary", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl.ID, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	chunk := domain.KnowledgeChunk{ID: "k_legacy_chunk0", KnowledgeID: k.ID, ChunkIndex: 0, Content: "legacy summary", ContentHash: sha256Hex([]byte("legacy summary")), Embedding: []float32{0.1, 0.2, 0.3, 0.4}, ACLPolicyID: acl.ID, PageNo: 1}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{chunk}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	// Before the first v5 start both live and snapshot rows carry the unknown
	// defaults ('', 0) and index_meta does not exist.
	if n := countChunkMeta(t, st, "knowledge_chunk", "", 0); n != 1 {
		t.Fatalf("live unknown rows before start = %d, want 1", n)
	}
	if n := countChunkMeta(t, st, "knowledge_version_chunk", "", 0); n != 1 {
		t.Fatalf("version unknown rows before start = %d, want 1", n)
	}
	if _, ok, err := st.GetSetting(ctx, IndexMetaSettingKey); err != nil || ok {
		t.Fatalf("index_meta before start: ok=%t err=%v", ok, err)
	}

	s, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	emb, err := s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required {
		t.Fatalf("first start state = %+v, want ok", emb)
	}
	if emb.CurrentModel != "model-a" || emb.CurrentDim != 32 || emb.IndexModel != "model-a" || emb.IndexDim != 32 || emb.SchemaVersion != IndexMetaSchemaVersion {
		t.Fatalf("first start model/meta = %+v", emb)
	}
	if emb.BuiltAt != "" || emb.Action != "" || emb.LastError != "" {
		t.Fatalf("first start built_at/action/last_error = %+v", emb)
	}
	meta, ok, err := s.loadIndexMeta(ctx)
	if err != nil || !ok || meta.EmbeddingModel != "model-a" || meta.EmbeddingDim != 32 || meta.SchemaVersion != IndexMetaSchemaVersion {
		t.Fatalf("persisted index_meta = %+v ok=%t err=%v", meta, ok, err)
	}
	if err := json.Unmarshal([]byte(mustRawSetting(t, st, IndexMetaSettingKey)), &meta); err != nil {
		t.Fatalf("index_meta is not valid JSON: %v", err)
	}
	if n := countChunkMeta(t, st, "knowledge_chunk", "model-a", 32); n != 1 {
		t.Fatalf("live rows backfilled = %d, want 1", n)
	}
	if n := countChunkMeta(t, st, "knowledge_version_chunk", "model-a", 32); n != 1 {
		t.Fatalf("version rows backfilled = %d, want 1", n)
	}
	if v := mustRawSetting(t, st, EmbeddingStatusSettingKey); v != "ok" {
		t.Fatalf("embedding_status = %q, want ok", v)
	}
	if v := mustRawSetting(t, st, EmbeddingRebuildRequiredSettingKey); v != "false" {
		t.Fatalf("embedding_rebuild_required = %q, want false", v)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 0 {
		t.Fatalf("unexpected rebuild_required audit on clean first start: %d", got)
	}

	// A later store write leaves new chunk rows at the unknown defaults; a
	// restart with the same effective model adopts them instead of raising a
	// false rebuild_required.
	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("second service.New: %v", err)
	}
	seedIndexedKnowledge(t, s2, "k_after_start", acl.ID, "active", "after start summary", "after start chunk")
	if n := countChunkMeta(t, st, "knowledge_chunk", "", 0); n != 1 {
		t.Fatalf("expected the new chunk to carry unknown meta, got %d unknown rows", n)
	}
	if _, err := New(ctx, st, cfg); err != nil {
		t.Fatalf("third service.New: %v", err)
	}
	emb, err = s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Re-read through the newest service instance to observe the persisted
	// state.
	s3, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	emb, err = s3.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required {
		t.Fatalf("restart with unknown chunk rows = %+v, want ok", emb)
	}
	if n := countChunkMeta(t, st, "knowledge_chunk", "model-a", 32); n != 2 {
		t.Fatalf("live rows backfilled after restart = %d, want 2", n)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 0 {
		t.Fatalf("restart with unknown rows wrote rebuild_required audit: %d", got)
	}
}

func mustRawSetting(t *testing.T, st *store.Store, key string) string {
	t.Helper()
	v, ok, err := st.GetSetting(context.Background(), key)
	if err != nil || !ok {
		t.Fatalf("setting %s: ok=%t err=%v", key, ok, err)
	}
	return v
}

func TestEmbeddingStateModelMismatchFailClosedAndRecovery(t *testing.T) {
	ctx := context.Background()
	s, st, acl, cfg := newEmbeddingTestEnv(t, "model-a", 32)
	seedIndexedKnowledge(t, s, "k_model", acl, "active", "mismatch recovery summary", "mismatch recovery summary")

	// Persist a different embedding model (as the admin console / SetModelConfig
	// would) while the running process still uses model-a.
	saved := config.ModelConfig{EmbeddingModel: "model-b", EmbeddingDim: 32}
	if err := st.SetSetting(ctx, modelConfigKey, saved.JSON()); err != nil {
		t.Fatal(err)
	}
	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New with model-b saved: %v", err)
	}
	emb, err := s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusRebuildRequired || !emb.Required {
		t.Fatalf("mismatch state = %+v, want rebuild_required", emb)
	}
	if emb.CurrentModel != "model-b" || emb.CurrentDim != 32 || emb.IndexModel != "model-a" || emb.IndexDim != 32 {
		t.Fatalf("mismatch model fields = %+v", emb)
	}
	if !strings.Contains(emb.Action, "sean maintenance index rebuild --reembed") {
		t.Fatalf("mismatch action = %q", emb.Action)
	}
	reqAudits := indexAuditEvents(t, st, "embedding_rebuild_required")
	if len(reqAudits) != 1 {
		t.Fatalf("embedding_rebuild_required audits = %d, want 1", len(reqAudits))
	}
	if d := reqAudits[0].Detail; !strings.Contains(d, "meta_mismatch=true") || !strings.Contains(d, "chunk_mismatch=false") || !strings.Contains(d, "current_model=model-b") || !strings.Contains(d, "index_model=model-a") {
		t.Fatalf("embedding_rebuild_required detail = %q", d)
	}
	if v := mustRawSetting(t, st, EmbeddingRebuildRequiredSettingKey); v != "true" {
		t.Fatalf("embedding_rebuild_required setting = %q, want true", v)
	}

	// Retrieval is fail-closed even in embedded mode and names the recovery
	// command; no results are returned.
	resp, searchErr := s2.SearchKnowledge(ctx, "mismatch recovery summary", SearchOptions{TopK: 5}, []string{acl})
	if searchErr == nil {
		t.Fatalf("search succeeded in rebuild_required state: %+v", resp)
	}
	if resp != nil {
		t.Fatalf("search returned results while fail-closed: %+v", resp)
	}
	if !strings.Contains(searchErr.Error(), "embedding index is rebuild_required") || !strings.Contains(searchErr.Error(), "sean maintenance index rebuild --reembed") || !strings.Contains(searchErr.Error(), "stop SEAN first") {
		t.Fatalf("search error = %v", searchErr)
	}

	// Repeated starts while still mismatched keep the state and do not spam
	// the audit log.
	if _, err := New(ctx, st, cfg); err != nil {
		t.Fatalf("repeated start: %v", err)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 1 {
		t.Fatalf("repeated start wrote rebuild_required audit: %d", got)
	}

	// Switching the saved config back to the already indexed model restores ok
	// and clears the flag without any index write.
	if err := st.SetSetting(ctx, modelConfigKey, config.ModelConfig{EmbeddingModel: "model-a", EmbeddingDim: 32}.JSON()); err != nil {
		t.Fatal(err)
	}
	s3, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("recovery start: %v", err)
	}
	emb, err = s3.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required || emb.CurrentModel != "model-a" || emb.IndexModel != "model-a" || emb.Action != "" {
		t.Fatalf("recovered state = %+v, want ok", emb)
	}
	if v := mustRawSetting(t, st, EmbeddingRebuildRequiredSettingKey); v != "false" {
		t.Fatalf("embedding_rebuild_required after recovery = %q, want false", v)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 1 {
		t.Fatalf("recovery wrote rebuild_required audit: %d", got)
	}
	// Retrieval works again in embedded mode.
	resp, err = s3.SearchKnowledge(ctx, "mismatch recovery summary", SearchOptions{TopK: 5}, []string{acl})
	if err != nil {
		t.Fatalf("SearchKnowledge after recovery: %v", err)
	}
	found := false
	for _, it := range resp.Results {
		if it.KnowledgeID == "k_model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("recovered search did not return k_model: %+v", resp.Results)
	}
}

func TestEmbeddingStateDimensionMismatch(t *testing.T) {
	ctx := context.Background()
	s, st, _, cfg := newEmbeddingTestEnv(t, "model-a", 32)
	_ = s
	if err := st.SetSetting(ctx, modelConfigKey, config.ModelConfig{EmbeddingModel: "model-a", EmbeddingDim: 16}.JSON()); err != nil {
		t.Fatal(err)
	}
	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New with dim 16 saved: %v", err)
	}
	emb, err := s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusRebuildRequired || emb.CurrentDim != 16 || emb.IndexDim != 32 {
		t.Fatalf("dim mismatch state = %+v", emb)
	}
	audits := indexAuditEvents(t, st, "embedding_rebuild_required")
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "meta_mismatch=true") {
		t.Fatalf("dim mismatch audits = %+v", audits)
	}
	// Restoring the original dimension recovers.
	if err := st.SetSetting(ctx, modelConfigKey, config.ModelConfig{EmbeddingModel: "model-a", EmbeddingDim: 32}.JSON()); err != nil {
		t.Fatal(err)
	}
	s3, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("recovery start: %v", err)
	}
	emb, err = s3.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required || emb.CurrentDim != 32 {
		t.Fatalf("dim recovery state = %+v", emb)
	}
}

func TestEmbeddingStateKnownChunkRowMismatch(t *testing.T) {
	ctx := context.Background()
	s, st, acl, cfg := newEmbeddingTestEnv(t, "model-a", 32)
	seedIndexedKnowledge(t, s, "k_chunk_meta", acl, "active", "chunk meta summary", "chunk meta summary")
	// A known (non-empty) embedding_model on a live chunk that differs from
	// the effective model must trigger rebuild_required even though index_meta
	// still matches the current config.
	if _, err := st.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model = 'legacy-model' WHERE knowledge_id = ?", "k_chunk_meta"); err != nil {
		t.Fatal(err)
	}
	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	emb, err := s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusRebuildRequired || !emb.Required {
		t.Fatalf("chunk mismatch state = %+v, want rebuild_required", emb)
	}
	if emb.IndexModel != "model-a" || emb.CurrentModel != "model-a" {
		t.Fatalf("chunk mismatch should not rewrite index_meta: %+v", emb)
	}
	audits := indexAuditEvents(t, st, "embedding_rebuild_required")
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "chunk_mismatch=true") || !strings.Contains(audits[0].Detail, "meta_mismatch=false") {
		t.Fatalf("chunk mismatch audits = %+v", audits)
	}
	if _, searchErr := s2.SearchKnowledge(ctx, "chunk meta summary", SearchOptions{TopK: 5}, []string{acl}); searchErr == nil {
		t.Fatal("search succeeded with mismatched chunk embedding metadata")
	}
	// Fixing the row lets the next start restore ok.
	if _, err := st.DB.ExecContext(ctx, "UPDATE knowledge_chunk SET embedding_model = 'model-a' WHERE knowledge_id = ?", "k_chunk_meta"); err != nil {
		t.Fatal(err)
	}
	s3, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("recovery start: %v", err)
	}
	emb, err = s3.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required {
		t.Fatalf("chunk mismatch recovery state = %+v", emb)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 1 {
		t.Fatalf("chunk mismatch recovery wrote audit: %d", got)
	}
}

func TestSetModelConfigMarksEmbeddingRebuildOnlyOnModelChange(t *testing.T) {
	ctx := context.Background()
	s, st, acl, cfg := newEmbeddingTestEnv(t, "model-a", 32)
	seedIndexedKnowledge(t, s, "k_setcfg", acl, "active", "set model config summary", "set model config summary")

	// LLM-only change: embedding state stays ok and no rebuild audit is written.
	m, err := s.SavedModelConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m.LLMAPIBase = "http://127.0.0.1:9"
	m.LLMModel = "gpt-test"
	if err := s.SetModelConfig(ctx, m, "admin"); err != nil {
		t.Fatalf("SetModelConfig llm-only: %v", err)
	}
	emb, err := s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required {
		t.Fatalf("llm-only change altered embedding state: %+v", emb)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 0 {
		t.Fatalf("llm-only change wrote rebuild_required audit: %d", got)
	}

	// Embedding model change: persisted config differs from the active
	// process, so rebuild_required is recorded before the self-restart and the
	// running process already fails retrieval closed.
	m.EmbeddingModel = "model-b"
	if err := s.SetModelConfig(ctx, m, "admin"); err != nil {
		t.Fatalf("SetModelConfig embedding change: %v", err)
	}
	emb, err = s.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusRebuildRequired || !emb.Required || emb.CurrentModel != "model-a" {
		t.Fatalf("state after SetModelConfig model change = %+v", emb)
	}
	if v := mustRawSetting(t, st, EmbeddingRebuildRequiredSettingKey); v != "true" {
		t.Fatalf("embedding_rebuild_required setting = %q, want true", v)
	}
	audits := indexAuditEvents(t, st, "embedding_rebuild_required")
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "target_model=model-b") || !strings.Contains(audits[0].Detail, "reason=model_config_change") {
		t.Fatalf("SetModelConfig rebuild audits = %+v", audits)
	}
	if _, searchErr := s.SearchKnowledge(ctx, "set model config summary", SearchOptions{TopK: 5}, []string{acl}); searchErr == nil || !strings.Contains(searchErr.Error(), "embedding index is rebuild_required") {
		t.Fatalf("search after SetModelConfig model change = %v", searchErr)
	}

	// The next start applies the saved model and keeps rebuild_required (the
	// persisted status is preserved; no duplicate audit).
	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("restart after model change: %v", err)
	}
	emb, err = s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusRebuildRequired || !emb.Required || emb.CurrentModel != "model-b" || emb.IndexModel != "model-a" {
		t.Fatalf("state after restart = %+v", emb)
	}
	if got := len(indexAuditEvents(t, st, "embedding_rebuild_required")); got != 1 {
		t.Fatalf("restart duplicated rebuild_required audit: %d", got)
	}

	// Saving the active config back (no embedding change) before a restart lets
	// startup detection recover to ok.
	m2 := config.ModelConfig{EmbeddingModel: "model-a", EmbeddingDim: 32}
	if err := st.SetSetting(ctx, modelConfigKey, m2.JSON()); err != nil {
		t.Fatal(err)
	}
	s3, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("recovery restart: %v", err)
	}
	emb, err = s3.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusOK || emb.Required {
		t.Fatalf("state after restoring config = %+v", emb)
	}
	if _, err := s3.SearchKnowledge(ctx, "set model config summary", SearchOptions{TopK: 5}, []string{acl}); err != nil {
		t.Fatalf("SearchKnowledge after restoring config: %v", err)
	}
}

func TestEmbeddingStateValueMapping(t *testing.T) {
	s, _, _, _ := newEmbeddingTestEnv(t, "model-a", 32)
	cases := []struct {
		status string
		want   int
	}{
		{EmbeddingStatusOK, 0},
		{EmbeddingStatusRebuildRequired, 1},
		{EmbeddingStatusRebuilding, 2},
		{EmbeddingStatusFailed, 3},
		{"unexpected", 0},
	}
	for _, tc := range cases {
		if got := s.EmbeddingStatusValue(EmbeddingState{Status: tc.status}); got != tc.want {
			t.Fatalf("EmbeddingStatusValue(%q) = %d, want %d", tc.status, got, tc.want)
		}
	}
}

func TestEmbeddingStateFailedRebuildKeepsUnknownRowsForReembed(t *testing.T) {
	ctx := context.Background()
	s, st, acl, cfg := newEmbeddingTestEnv(t, "model-a", 32)
	// Rows written by the store after first start carry the unknown defaults.
	seedIndexedKnowledge(t, s, "k_failed_reembed", acl, "active", "failed reembed summary", "failed reembed chunk")
	if n := countChunkMeta(t, st, "knowledge_chunk", "", 0); n != 1 {
		t.Fatalf("unknown live rows before failed restart = %d, want 1", n)
	}
	// Simulate an offline --reembed that failed mid-way: failure metadata is
	// persisted and the remaining unknown row still holds the old vector.
	progress := EmbeddingRebuildProgress{Phase: "db", Done: 0, Total: 2, StartedAt: domain.Now(), Error: "embedding provider unavailable"}
	if err := st.SetSetting(ctx, EmbeddingRebuildProgressSettingKey, mustIndexJSON(t, progress)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingRebuildLastErrorSettingKey, progress.Error); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingRebuildRequiredSettingKey, "true"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, EmbeddingStatusSettingKey, EmbeddingStatusFailed); err != nil {
		t.Fatal(err)
	}

	s2, err := New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New after failed rebuild: %v", err)
	}
	emb, err := s2.EmbeddingState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Status != EmbeddingStatusFailed || !emb.Required || emb.LastError != progress.Error {
		t.Fatalf("failed rebuild state = %+v", emb)
	}
	// The unknown row must not be stamped as current: a resume of --reembed
	// has to discover and recompute it.
	if n := countChunkMeta(t, st, "knowledge_chunk", "", 0); n != 1 {
		t.Fatalf("failed rebuild startup backfilled unknown rows: %d unknown rows remain, want 1", n)
	}
	rows, err := st.ListLiveChunksNeedingEmbedding(ctx, "model-a", 32, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].KnowledgeID != "k_failed_reembed" {
		t.Fatalf("resume --reembed candidates = %+v, want the unknown row", rows)
	}
	// Retrieval remains fail-closed with the stored error.
	if _, searchErr := s2.SearchKnowledge(ctx, "failed reembed summary", SearchOptions{TopK: 5}, []string{acl}); searchErr == nil || !strings.Contains(searchErr.Error(), "embedding index is failed") {
		t.Fatalf("search in failed state = %v", searchErr)
	}
}
