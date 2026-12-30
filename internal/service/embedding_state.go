package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/domain"
)

// Embedding status values (§5.2.5). The same strings are persisted in the
// embedding_status setting and exposed by EmbeddingState / admin status APIs.
const (
	EmbeddingStatusOK              = "ok"
	EmbeddingStatusRebuildRequired = "rebuild_required"
	EmbeddingStatusRebuilding      = "rebuilding"
	EmbeddingStatusFailed          = "failed"
)

// IndexMeta is the persisted description of what the derived index was built
// for (setting `index_meta`, JSON). The offline maintenance command
// `sean maintenance index rebuild [--reembed]` owns writes to it; the service
// initialises it on first v5 start and refreshes built_at/last_rebuild_at when
// a baseline completes.
type IndexMeta struct {
	EmbeddingModel string `json:"embedding_model"`
	EmbeddingDim   int    `json:"embedding_dim"`
	SchemaVersion  int    `json:"schema_version"`
	BuiltAt        string `json:"built_at"`
	LastRebuildAt  string `json:"last_rebuild_at"`
}

// EmbeddingRebuildProgress is the persisted progress of an offline/online
// embedding rebuild (setting `embedding_rebuild_progress`, JSON). Phases:
//
//	db               offline DB re-embedding in progress (CLI, service stopped)
//	baseline_pending CLI finished and the next service start must run the baseline
//	baseline_running the baseline is executing in this process
//	done             the baseline completed and the index is ok
type EmbeddingRebuildProgress struct {
	Phase     string `json:"phase"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	StartedAt string `json:"started_at"`
	Error     string `json:"error"`
}

// EmbeddingState is the operator/observability view of the embedding index
// state (§5.2.5). It is consumed by admin monitoring, system status banners,
// metrics and alerts. The zero settings state is ok with the current effective
// model/dim and an empty index model/dim.
type EmbeddingState struct {
	Status        string                   `json:"embedding_status"`
	Required      bool                     `json:"rebuild_required"`
	CurrentModel  string                   `json:"current_model"`
	CurrentDim    int                      `json:"current_dim"`
	IndexModel    string                   `json:"index_model"`
	IndexDim      int                      `json:"index_dim"`
	SchemaVersion int                      `json:"schema_version"`
	BuiltAt       string                   `json:"built_at"`
	LastRebuildAt string                   `json:"last_rebuild_at"`
	LastError     string                   `json:"last_error"`
	Progress      EmbeddingRebuildProgress `json:"progress"`
	Action        string                   `json:"action"`
	UpdatedAt     string                   `json:"updated_at,omitempty"`
}

// EmbeddingStatusValue maps the status to the gauge encoding used by
// /metrics: 0=ok, 1=required, 2=rebuilding, 3=failed.
func (s *Service) EmbeddingStatusValue(st EmbeddingState) int {
	switch st.Status {
	case EmbeddingStatusRebuildRequired:
		return 1
	case EmbeddingStatusRebuilding:
		return 2
	case EmbeddingStatusFailed:
		return 3
	default:
		return 0
	}
}

func normalizeEmbeddingStatus(v string) string {
	switch strings.TrimSpace(v) {
	case "", EmbeddingStatusOK:
		return EmbeddingStatusOK
	case EmbeddingStatusRebuildRequired:
		return EmbeddingStatusRebuildRequired
	case EmbeddingStatusRebuilding:
		return EmbeddingStatusRebuilding
	case EmbeddingStatusFailed:
		return EmbeddingStatusFailed
	default:
		// Unknown values fail closed: force the operator/CLI rebuild path.
		return EmbeddingStatusRebuildRequired
	}
}

func boolSetting(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func (s *Service) loadIndexMeta(ctx context.Context) (IndexMeta, bool, error) {
	raw, ok, err := s.St.GetSetting(ctx, IndexMetaSettingKey)
	if err != nil {
		return IndexMeta{}, false, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return IndexMeta{}, false, nil
	}
	var meta IndexMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		// A corrupt meta is treated as absent so the next start re-seeds it
		// from the effective configuration instead of bricking the service.
		return IndexMeta{}, false, nil
	}
	return meta, true, nil
}

func (s *Service) saveIndexMeta(ctx context.Context, meta IndexMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return s.St.SetSetting(ctx, IndexMetaSettingKey, string(b))
}

func (s *Service) loadEmbeddingProgress(ctx context.Context) EmbeddingRebuildProgress {
	raw, ok, err := s.St.GetSetting(ctx, EmbeddingRebuildProgressSettingKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return EmbeddingRebuildProgress{}
	}
	var p EmbeddingRebuildProgress
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return EmbeddingRebuildProgress{}
	}
	return p
}

func (s *Service) setEmbeddingStatus(ctx context.Context, status string, required bool, updatedAt string) error {
	if err := s.St.SetSetting(ctx, EmbeddingRebuildRequiredSettingKey, boolSetting(required)); err != nil {
		return err
	}
	if err := s.St.SetSetting(ctx, EmbeddingStatusSettingKey, status); err != nil {
		return err
	}
	return s.St.SetSetting(ctx, EmbeddingStatusUpdatedAtSettingKey, updatedAt)
}

func embeddingAction(st EmbeddingState) string {
	switch st.Status {
	case EmbeddingStatusOK:
		return ""
	case EmbeddingStatusRebuilding:
		return "start SEAN to complete the index baseline; if it fails, stop SEAN and run 'sean maintenance index rebuild --reembed'"
	default:
		return "stop SEAN and run 'sean maintenance index rebuild --reembed', then restart SEAN"
	}
}

// EmbeddingState loads the embedding index state from settings and compares
// it with the running configuration. It performs no writes.
func (s *Service) EmbeddingState(ctx context.Context) (EmbeddingState, error) {
	model, dim := s.indexEmbeddingMeta()
	st := EmbeddingState{
		Status:       EmbeddingStatusOK,
		CurrentModel: model,
		CurrentDim:   dim,
	}
	rawStatus, ok, err := s.St.GetSetting(ctx, EmbeddingStatusSettingKey)
	if err != nil {
		return st, err
	}
	if ok && strings.TrimSpace(rawStatus) != "" {
		st.Status = normalizeEmbeddingStatus(rawStatus)
	}
	flag, _, err := s.St.GetSetting(ctx, EmbeddingRebuildRequiredSettingKey)
	if err != nil {
		return st, err
	}
	st.Required = strings.EqualFold(strings.TrimSpace(flag), "true") || st.Status != EmbeddingStatusOK

	meta, metaOK, err := s.loadIndexMeta(ctx)
	if err != nil {
		return st, err
	}
	if metaOK {
		st.IndexModel = meta.EmbeddingModel
		st.IndexDim = meta.EmbeddingDim
		st.SchemaVersion = meta.SchemaVersion
		st.BuiltAt = meta.BuiltAt
		st.LastRebuildAt = meta.LastRebuildAt
	}
	progress, _, err := s.St.GetSetting(ctx, EmbeddingRebuildProgressSettingKey)
	if err != nil {
		return st, err
	}
	if progress != "" {
		var p EmbeddingRebuildProgress
		if jerr := json.Unmarshal([]byte(progress), &p); jerr == nil {
			st.Progress = p
		}
	}
	lastError, _, err := s.St.GetSetting(ctx, EmbeddingRebuildLastErrorSettingKey)
	if err != nil {
		return st, err
	}
	st.LastError = lastError
	if st.LastError == "" {
		st.LastError = st.Progress.Error
	}
	rawSuccess, ok, err := s.St.GetSetting(ctx, EmbeddingRebuildLastSuccessSettingKey)
	if err != nil {
		return st, err
	}
	if ok && st.LastRebuildAt == "" {
		st.LastRebuildAt = rawSuccess
	}
	rawUpdated, _, err := s.St.GetSetting(ctx, EmbeddingStatusUpdatedAtSettingKey)
	if err != nil {
		return st, err
	}
	st.UpdatedAt = rawUpdated
	st.Action = embeddingAction(st)
	return st, nil
}

// chunkEmbeddingMetaMismatch reports whether any live chunk or version
// snapshot recorded an embedding model/dim that differs from the current
// effective configuration. Unknown rows (empty model / zero dim) are ignored:
// they are adopted by BackfillChunkEmbeddingMeta while index_meta matches the
// effective config. Embedding NULL alone is not treated as a model mismatch
// (legacy fixtures and text-only rows may legitimately have no vector); the
// offline rebuild's --reembed preflight still counts them.
func (s *Service) chunkEmbeddingMetaMismatch(ctx context.Context, model string, dim int) (bool, error) {
	const where = " WHERE (embedding_model <> '' AND embedding_model <> ?) OR (embedding_dim <> 0 AND embedding_dim <> ?)"
	for _, table := range []string{"knowledge_chunk", "knowledge_version_chunk"} {
		q := rebindServiceQuery(s.St.Backend, "SELECT COUNT(*) FROM "+table+where)
		var n int
		if err := s.St.DB.QueryRowContext(ctx, q, model, dim).Scan(&n); err != nil {
			return false, fmt.Errorf("check %s embedding metadata: %w", table, err)
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// rebindServiceQuery converts ? placeholders to PostgreSQL positional
// parameters for the small read-only metadata checks performed by the service
// layer (the store layer owns all business writes).
func rebindServiceQuery(backendName, query string) string {
	if backendName != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	arg := 1
	for _, r := range query {
		if r == '?' {
			fmt.Fprintf(&b, "$%d", arg)
			arg++
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// initEmbeddingState runs during service.New. It implements the startup
// detection contract (§5.2.5):
//
//   - first v5 start without index_meta: initialise index_meta with the
//     effective model/dim (schema_version 5) and backfill chunk embedding
//     model/dim rows that are still unknown (”, 0);
//   - later starts while the effective model still matches index_meta adopt
//     unknown (”, 0) rows written since the last start (store write paths do
//     not stamp embedding metadata). When index_meta differs, or a rebuild
//     failed/is still in the DB phase, unknown rows are left untouched so
//     `sean maintenance index rebuild --reembed` recomputes them;
//   - index_meta model/dim mismatch with the effective config, or known chunk
//     rows carrying a different model/dim, transitions the state to
//     rebuild_required (the transition writes one embedding_rebuild_required
//     audit; repeated starts do not spam);
//   - an existing `failed` or `rebuilding` state is preserved (the offline CLI
//     owns those states and the following baseline);
//   - rebuild_required without any mismatch (for example switching back to the
//     previously indexed model) restores ok and clears the flag.
func (s *Service) initEmbeddingState(ctx context.Context) error {
	model, dim := s.indexEmbeddingMeta()
	rawStatus, statusOK, err := s.St.GetSetting(ctx, EmbeddingStatusSettingKey)
	if err != nil {
		return err
	}
	status := normalizeEmbeddingStatus(rawStatus)
	progress := s.loadEmbeddingProgress(ctx)
	// Backfill unknown rows only when doing so cannot hide old vectors from a
	// rebuild: a failed rebuild or an in-progress DB re-embed (phase=db) may
	// have unknown rows that still carry the previous model's vectors, so they
	// must keep their unknown marker for `--reembed` to recompute them.
	allowBackfill := status != EmbeddingStatusFailed && strings.TrimSpace(progress.Phase) != "db"
	meta, metaOK, err := s.loadIndexMeta(ctx)
	if err != nil {
		return err
	}
	if !metaOK {
		meta = IndexMeta{EmbeddingModel: model, EmbeddingDim: dim, SchemaVersion: IndexMetaSchemaVersion}
		if err := s.saveIndexMeta(ctx, meta); err != nil {
			return err
		}
		// First upgrade to schema v5: assume the running service has been using
		// the effective configuration and adopt unknown chunk metadata.
		if allowBackfill {
			if _, err := s.St.BackfillChunkEmbeddingMeta(ctx, model, dim); err != nil {
				return err
			}
		}
	} else if meta.EmbeddingModel == model && meta.EmbeddingDim == dim && allowBackfill {
		// The store write paths keep embedding_model/embedding_dim at their
		// defaults for newly written chunks. While index_meta still matches the
		// effective config those unknown rows were written by this config, so
		// adopt them. When index_meta differs we deliberately do NOT backfill:
		// the rows must keep their unknown marker so `index rebuild --reembed`
		// recomputes them.
		if _, err := s.St.BackfillChunkEmbeddingMeta(ctx, model, dim); err != nil {
			return err
		}
	}
	metaMismatch := meta.EmbeddingModel != model || meta.EmbeddingDim != dim
	chunkMismatch, err := s.chunkEmbeddingMetaMismatch(ctx, model, dim)
	if err != nil {
		return err
	}
	mismatch := metaMismatch || chunkMismatch

	flagRaw, _, err := s.St.GetSetting(ctx, EmbeddingRebuildRequiredSettingKey)
	if err != nil {
		return err
	}
	now := domain.Now()
	desired := status
	switch status {
	case EmbeddingStatusFailed, EmbeddingStatusRebuilding:
		// Preserve the offline rebuild state across restarts.
		desired = status
	case EmbeddingStatusRebuildRequired:
		if mismatch {
			desired = EmbeddingStatusRebuildRequired
		} else {
			desired = EmbeddingStatusOK
		}
	default:
		if mismatch {
			desired = EmbeddingStatusRebuildRequired
		} else {
			desired = EmbeddingStatusOK
		}
	}
	required := desired != EmbeddingStatusOK
	if !statusOK || rawStatus != desired {
		if err := s.setEmbeddingStatus(ctx, desired, required, now); err != nil {
			return err
		}
	} else if (strings.EqualFold(strings.TrimSpace(flagRaw), "true")) != required {
		if err := s.St.SetSetting(ctx, EmbeddingRebuildRequiredSettingKey, boolSetting(required)); err != nil {
			return err
		}
	}
	if desired == EmbeddingStatusOK {
		// Recovering to ok (for example switching the configured model back to
		// the already indexed one) clears any stale last error.
		if err := s.St.SetSetting(ctx, EmbeddingRebuildLastErrorSettingKey, ""); err != nil {
			return err
		}
	}
	// Audit only the transition into rebuild_required. A state already
	// persisted by SetModelConfig/CLI has its own audit record; repeated
	// restarts while still mismatched must not add one per start.
	if mismatch && desired == EmbeddingStatusRebuildRequired && !(statusOK && status == EmbeddingStatusRebuildRequired) {
		detail := fmt.Sprintf("current_model=%s current_dim=%d index_model=%s index_dim=%d meta_mismatch=%t chunk_mismatch=%t",
			model, dim, meta.EmbeddingModel, meta.EmbeddingDim, metaMismatch, chunkMismatch)
		_ = s.audit(ctx, "system", "embedding_rebuild_required", "system", "", "", "allow", detail)
	}
	return nil
}

// markEmbeddingRebuildRequired records that the persisted model config now
// targets a different embedding model/dim than the running process. Called by
// SetModelConfig after persistence and before the self-restart.
func (s *Service) markEmbeddingRebuildRequired(ctx context.Context, actor, targetModel string, targetDim int) error {
	now := domain.Now()
	if err := s.setEmbeddingStatus(ctx, EmbeddingStatusRebuildRequired, true, now); err != nil {
		return err
	}
	activeModel, activeDim := s.indexEmbeddingMeta()
	detail := fmt.Sprintf("target_model=%s target_dim=%d active_model=%s active_dim=%d reason=model_config_change",
		targetModel, targetDim, activeModel, activeDim)
	return s.audit(ctx, actor, "embedding_rebuild_required", "system", "", "", "allow", detail)
}

// embeddingIndexWritesAllowed reports whether event-path index writes may run.
// While a rebuild is required/failed or a baseline is pending the write is
// skipped and the state row stays dirty for the baseline/rebuild path.
func (s *Service) embeddingIndexWritesAllowed(ctx context.Context) (bool, error) {
	st, err := s.EmbeddingState(ctx)
	if err != nil {
		return false, err
	}
	return st.Status == EmbeddingStatusOK, nil
}

// embeddingIndexUnavailableError builds the fail-closed retrieval error. It
// names the state and the concrete recovery action and always mentions
// `sean maintenance index rebuild --reembed`.
func embeddingIndexUnavailableError(st EmbeddingState) error {
	switch st.Status {
	case EmbeddingStatusRebuildRequired:
		return fmt.Errorf("embedding index is rebuild_required: run 'sean maintenance index rebuild --reembed' (stop SEAN first) then restart (current_model=%s current_dim=%d index_model=%s index_dim=%s)",
			st.CurrentModel, st.CurrentDim, st.IndexModel, indexDimText(st.IndexDim))
	case EmbeddingStatusFailed:
		if msg := strings.TrimSpace(st.LastError); msg != "" {
			return fmt.Errorf("embedding index is failed: %s; run 'sean maintenance index rebuild --reembed' (stop SEAN first) then restart", msg)
		}
		return fmt.Errorf("embedding index is failed: run 'sean maintenance index rebuild --reembed' (stop SEAN first) then restart")
	case EmbeddingStatusRebuilding:
		phase := strings.TrimSpace(st.Progress.Phase)
		if phase == "" {
			phase = "baseline_pending"
		}
		return fmt.Errorf("embedding index is rebuilding (phase=%s): start SEAN to complete the index baseline; if it fails, run 'sean maintenance index rebuild --reembed' (stop SEAN first) then restart", phase)
	default:
		return fmt.Errorf("embedding index is %s: run 'sean maintenance index rebuild --reembed' (stop SEAN first) then restart", st.Status)
	}
}

func indexDimText(dim int) string {
	return fmt.Sprintf("%d", dim)
}

// checkEmbeddingSearchReady enforces fail-closed retrieval (§5.2.5). It runs
// before any hybrid/vector/embedded retrieval and records no search event.
func (s *Service) checkEmbeddingSearchReady(ctx context.Context) error {
	st, err := s.EmbeddingState(ctx)
	if err != nil {
		return err
	}
	if st.Status == EmbeddingStatusOK {
		return nil
	}
	return embeddingIndexUnavailableError(st)
}

// completeEmbeddingBaseline finalises a `rebuilding` baseline: it records the
// built index in index_meta, marks progress done, flips the status to ok and
// clears the rebuild flag. It is used by both the vector backend baseline and
// the embedded fallback (where no persistent index exists).
func (s *Service) completeEmbeddingBaseline(ctx context.Context, res *ReconcileResult) error {
	now := domain.Now()
	model, dim := s.indexEmbeddingMeta()
	meta, _, _ := s.loadIndexMeta(ctx)
	meta.EmbeddingModel = model
	meta.EmbeddingDim = dim
	if meta.SchemaVersion == 0 {
		meta.SchemaVersion = IndexMetaSchemaVersion
	}
	meta.BuiltAt = now
	if meta.LastRebuildAt == "" {
		// The offline CLI records last_rebuild_at when it stages the rebuild;
		// only fill it here when the state was created some other way.
		meta.LastRebuildAt = now
	}
	if err := s.saveIndexMeta(ctx, meta); err != nil {
		return err
	}
	progress := s.loadEmbeddingProgress(ctx)
	progress.Phase = "done"
	progress.Error = ""
	indexed, purged, batches := 0, 0, 0
	if res != nil {
		indexed, purged, batches = res.Indexed, res.StaleDeleted, res.Batches
		if progress.Total < indexed {
			progress.Total = indexed
		}
	}
	progress.Done = progress.Total
	pJSON, _ := json.Marshal(progress)
	var firstErr error
	set := func(key, value string) {
		if err := s.St.SetSetting(ctx, key, value); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	set(EmbeddingRebuildProgressSettingKey, string(pJSON))
	set(EmbeddingRebuildLastErrorSettingKey, "")
	set(EmbeddingRebuildLastSuccessSettingKey, now)
	set(EmbeddingRebuildRequiredSettingKey, boolSetting(false))
	set(EmbeddingStatusSettingKey, EmbeddingStatusOK)
	set(EmbeddingStatusUpdatedAtSettingKey, now)
	detail := fmt.Sprintf("model=%s dim=%d indexed=%d purged=%d batches=%d", model, dim, indexed, purged, batches)
	_ = s.audit(ctx, "system", "embedding_rebuild_completed", "system", "", "", "allow", detail)
	return firstErr
}

// failEmbeddingBaseline records a failed `rebuilding` baseline: status becomes
// failed (retrieval stays fail-closed), the error is stored in progress and an
// embedding_rebuild_failed audit event is written.
func (s *Service) failEmbeddingBaseline(ctx context.Context, cause error) error {
	now := domain.Now()
	model, dim := s.indexEmbeddingMeta()
	progress := s.loadEmbeddingProgress(ctx)
	if strings.TrimSpace(progress.Phase) == "" {
		progress.Phase = "baseline_pending"
	}
	progress.Error = truncateRunes(cause.Error(), 1000)
	pJSON, _ := json.Marshal(progress)
	var firstErr error
	set := func(key, value string) {
		if err := s.St.SetSetting(ctx, key, value); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	set(EmbeddingRebuildProgressSettingKey, string(pJSON))
	set(EmbeddingRebuildLastErrorSettingKey, truncateRunes(cause.Error(), 1000))
	set(EmbeddingRebuildRequiredSettingKey, boolSetting(true))
	set(EmbeddingStatusSettingKey, EmbeddingStatusFailed)
	set(EmbeddingStatusUpdatedAtSettingKey, now)
	detail := fmt.Sprintf("model=%s dim=%d error=%s", model, dim, truncateRunes(cause.Error(), 500))
	_ = s.audit(ctx, "system", "embedding_rebuild_failed", "system", "", "", "allow", detail)
	return firstErr
}

// touchIndexMetaBuiltAt refreshes index_meta.built_at after a regular (non
// rebuild) reconcile baseline completes.
func (s *Service) touchIndexMetaBuiltAt(ctx context.Context, builtAt string) error {
	model, dim := s.indexEmbeddingMeta()
	meta, ok, err := s.loadIndexMeta(ctx)
	if err != nil {
		return err
	}
	if !ok {
		meta = IndexMeta{EmbeddingModel: model, EmbeddingDim: dim, SchemaVersion: IndexMetaSchemaVersion}
	}
	if meta.SchemaVersion == 0 {
		meta.SchemaVersion = IndexMetaSchemaVersion
	}
	meta.BuiltAt = builtAt
	return s.saveIndexMeta(ctx, meta)
}
