package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// Index reconciliation / embedding rebuild settings and batch limits (§5.2,
// §5.2.5). The setting values are part of the operator/CLI contract:
//
//	index_meta                     JSON IndexMeta{embedding_model, embedding_dim, schema_version, built_at, last_rebuild_at}
//	embedding_status               ok | rebuild_required | rebuilding | failed
//	embedding_rebuild_required     "true" | "false"
//	embedding_rebuild_progress     JSON EmbeddingRebuildProgress{phase, done, total, started_at, error}
//	embedding_rebuild_last_success_at  RFC3339Nano timestamp of the last completed baseline
//	index_state_baseline_v1        one-shot marker written after the first full reconcile baseline
//	index_reconcile_last_run_at    RFC3339Nano timestamp of the last reconcile pass
const (
	IndexMetaSettingKey                   = "index_meta"
	EmbeddingStatusSettingKey             = "embedding_status"
	EmbeddingRebuildRequiredSettingKey    = "embedding_rebuild_required"
	EmbeddingRebuildProgressSettingKey    = "embedding_rebuild_progress"
	EmbeddingRebuildLastSuccessSettingKey = "embedding_rebuild_last_success_at"
	EmbeddingRebuildLastErrorSettingKey   = "embedding_rebuild_last_error"
	EmbeddingStatusUpdatedAtSettingKey    = "embedding_status_updated_at"
	IndexStateBaselineMarkerKey           = "index_state_baseline_v1"
	IndexReconcileLastRunSettingKey       = "index_reconcile_last_run_at"

	IndexMetaSchemaVersion = 5

	// maxIndexBatchKnowledge / maxIndexBatchChunks / maxIndexBatchBytes bound
	// one replace batch so a single reconcile pass never sends an unbounded
	// payload to the worker.
	maxIndexBatchKnowledge = 64
	maxIndexBatchChunks    = 256
	maxIndexBatchBytes     = 2 * 1024 * 1024
	// maxIndexStaleBatch bounds DeleteKnowledge calls on the stale path.
	maxIndexStaleBatch = 500
	// maxReconcileBatches / maxReconcileDuration bound the incremental dirty
	// work per pass so a large backlog cannot starve other scheduler jobs.
	// The one-shot baseline is intentionally not capped: it must converge in
	// one pass or fail as a whole (the marker is only written on success).
	maxReconcileBatches  = 8
	maxReconcileDuration = 30 * time.Second

	// indexDeletePendingFingerprint is stored on a state row when an erasure
	// could not delete the derived index entry and no existing indexed
	// fingerprint was available to make the row visible to the stale path. The
	// knowledge row is gone by then, so the next reconcile deletes the residual
	// index rows and removes this state row.
	indexDeletePendingFingerprint = "v1\ndelete-pending"
)

// indexEmbeddingMeta returns the embedding model/dimension the running
// process writes into the derived index. New() already folds the embedder's
// reported dimension into Cfg.EmbeddingDim, so the config is authoritative.
func (s *Service) indexEmbeddingMeta() (string, int) {
	return s.Cfg.EmbeddingModel, s.Cfg.EmbeddingDim
}

// indexFingerprint is the canonical fingerprint of everything the derived
// index stores for one knowledge item (§5.2.3). It intentionally excludes
// title, summary, project, authority and valid_to: those do not change index
// content (valid_to only affects searchability and is handled by the stale
// path).
//
// Encoding (newline-delimited fields, deterministic and unambiguous because
// free-form content only appears through SHA-256 digests):
//
//	v1\n
//	<knowledge.acl_policy_id>\n<knowledge.source_session_id>\n<embedding_model>\n<embedding_dim>\n
//	then for every chunk sorted by (chunk_index, id):
//	<chunk.id>\n<chunk_index>\n<sha256(content)>\n<page_no>\n<chunk.acl_policy_id>\n<sha256(float32 little-endian embedding bytes)>\n
//
// An empty embedding still contributes the SHA-256 of zero bytes, so adding
// or removing a vector changes the fingerprint.
func (s *Service) indexFingerprint(k domain.Knowledge, chunks []domain.KnowledgeChunk) string {
	model, dim := s.indexEmbeddingMeta()
	return indexFingerprintWith(k, chunks, model, dim)
}

func indexFingerprintWith(k domain.Knowledge, chunks []domain.KnowledgeChunk, model string, dim int) string {
	sorted := make([]domain.KnowledgeChunk, len(chunks))
	copy(sorted, chunks)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ChunkIndex != sorted[j].ChunkIndex {
			return sorted[i].ChunkIndex < sorted[j].ChunkIndex
		}
		return sorted[i].ID < sorted[j].ID
	})
	h := sha256.New()
	writeField := func(v string) {
		_, _ = h.Write([]byte(v))
		_, _ = h.Write([]byte{'\n'})
	}
	writeField("v1")
	writeField(k.ACLPolicyID)
	writeField(k.SourceSessionID)
	writeField(model)
	writeField(strconv.Itoa(dim))
	for _, c := range sorted {
		writeField(c.ID)
		writeField(strconv.Itoa(c.ChunkIndex))
		writeField(sha256Hex([]byte(c.Content)))
		writeField(strconv.Itoa(c.PageNo))
		writeField(c.ACLPolicyID)
		writeField(sha256EmbeddingBytes(c.Embedding))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sha256EmbeddingBytes hashes the float32 little-endian representation of an
// embedding vector. Empty or nil embeddings hash the empty byte string.
func sha256EmbeddingBytes(vec []float32) string {
	buf := make([]byte, len(vec)*4)
	for i, f := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

// buildIndexChunks converts persisted chunks into the worker payload. It is
// the single mapping used by event, baseline, import and rollback index
// writes so the fingerprint and the indexed content can never drift.
func (s *Service) buildIndexChunks(k domain.Knowledge, chunks []domain.KnowledgeChunk) []backend.IndexChunk {
	out := make([]backend.IndexChunk, 0, len(chunks))
	for _, c := range chunks {
		vec := make([]float64, len(c.Embedding))
		for i, f := range c.Embedding {
			vec[i] = float64(f)
		}
		out = append(out, backend.IndexChunk{
			ID:          c.ID,
			KnowledgeID: k.ID,
			Text:        c.Content,
			Embedding:   vec,
			ACLPolicyID: k.ACLPolicyID,
			Page:        c.PageNo,
			Metadata:    map[string]any{"source_session_id": k.SourceSessionID},
		})
	}
	return out
}

// indexKnowledge is the unified event-path index write (§5.2.4): it records
// the current state revision, writes the chunks, then compare-and-swaps the
// state row clean. A concurrent edit bumps the revision, so a stale success
// cannot clear the dirty flag. Failures keep the row dirty and schedule an
// exponential retry.
//
// Single-chunk edit / approval callers pass only the chunks they changed and
// never use replace_knowledge_ids, so sibling chunks of the same knowledge
// item are never removed.
//
// No Search backend (embedded mode) keeps the historical no-op behaviour. When
// the embedding state is not ok (rebuild required/failed or baseline running)
// the write is skipped and the row stays dirty for the rebuild baseline.
func (s *Service) indexKnowledge(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk) error {
	if s.Search == nil {
		return nil
	}
	allowed, err := s.embeddingIndexWritesAllowed(ctx)
	if err != nil {
		return err
	}
	if !allowed {
		return nil
	}
	model, dim := s.indexEmbeddingMeta()
	fp := indexFingerprintWith(k, chunks, model, dim)
	revision := int64(1)
	attempts := 0
	if st, gerr := s.St.GetKnowledgeIndexState(ctx, k.ID); gerr == nil {
		revision, attempts = st.Revision, st.Attempts
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return gerr
	}
	idx := s.buildIndexChunks(k, chunks)
	if ierr := s.Search.Index(ctx, idx); ierr != nil {
		next := store.NextIndexRetryAt(time.Now().UTC(), attempts+1)
		if _, merr := s.St.MarkKnowledgeIndexFailed(ctx, k.ID, revision, truncateRunes(ierr.Error(), 500), next); merr != nil {
			return errors.Join(ierr, merr)
		}
		return ierr
	}
	_, merr := s.St.MarkKnowledgeIndexed(ctx, k.ID, revision, fp, model, dim)
	return merr
}

// indexBatchReplace indexes one complete chunk batch. When replaceIDs is
// non-empty and the backend implements backend.ReplacingIndexer, stale chunks
// of those knowledge items are removed by the same worker commit
// (replace_knowledge_ids). Backends without the optional interface fall back to
// the plain Index call. A successful replace whose response reports
// replaced_knowledge_ids or removed_chunks writes an index_replace audit
// record for traceability (§5.2.4 / §10.9).
func (s *Service) indexBatchReplace(ctx context.Context, chunks []backend.IndexChunk, replaceIDs []string) (backend.IndexResult, error) {
	if s.Search == nil {
		return backend.IndexResult{}, nil
	}
	if len(replaceIDs) > 0 {
		if ri, ok := s.Search.(backend.ReplacingIndexer); ok {
			res, err := ri.IndexWithReplace(ctx, chunks, replaceIDs)
			if err != nil {
				return res, err
			}
			s.auditIndexReplace(ctx, replaceIDs, res, len(chunks))
			return res, nil
		}
	}
	if err := s.Search.Index(ctx, chunks); err != nil {
		return backend.IndexResult{}, err
	}
	return backend.IndexResult{}, nil
}

// auditIndexReplace records a successful replace batch when the worker
// answered with replaced_knowledge_ids or removed_chunks. The audit detail is
// key=value so existing audit parsing/rendering keeps working:
//
//	batch_id=<id> knowledge_ids=<csv> chunks=<n> removed_chunks=<n> at=<ts>
func (s *Service) auditIndexReplace(ctx context.Context, requested []string, res backend.IndexResult, chunkCount int) {
	if len(res.ReplacedKnowledgeIDs) == 0 && res.RemovedChunks == 0 {
		return
	}
	ids := res.ReplacedKnowledgeIDs
	if len(ids) == 0 {
		ids = requested
	}
	detail := fmt.Sprintf("batch_id=%s knowledge_ids=%s chunks=%d removed_chunks=%d at=%s",
		domain.NewID("idx"), strings.Join(ids, ","), chunkCount, res.RemovedChunks, domain.Now())
	_ = s.audit(ctx, "system", "index_replace", "knowledge", "", "", "allow", detail)
}

// replaceIndexKnowledge writes the complete chunk set of one knowledge item
// (used by version rollback). With a ReplacingIndexer the old rows are
// replaced in one worker commit. Without it the historical delete-then-index
// sequence is kept so chunks dropped by the restored version cannot linger.
func (s *Service) replaceIndexKnowledge(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk) error {
	if s.Search == nil {
		return nil
	}
	model, dim := s.indexEmbeddingMeta()
	fp := indexFingerprintWith(k, chunks, model, dim)
	revision := int64(1)
	attempts := 0
	if st, gerr := s.St.GetKnowledgeIndexState(ctx, k.ID); gerr == nil {
		revision, attempts = st.Revision, st.Attempts
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return gerr
	}
	idx := s.buildIndexChunks(k, chunks)
	var ierr error
	if _, ok := s.Search.(backend.ReplacingIndexer); ok {
		_, ierr = s.indexBatchReplace(ctx, idx, []string{k.ID})
	} else {
		if derr := s.deleteIndexedKnowledge(ctx, []string{k.ID}); derr != nil {
			return derr
		}
		// The helper removed the state row; a fresh row is inserted by the
		// mark below (clean on success, dirty on failure).
		revision, attempts = 1, 0
		_, ierr = s.indexBatchReplace(ctx, idx, nil)
	}
	if ierr != nil {
		next := store.NextIndexRetryAt(time.Now().UTC(), attempts+1)
		if _, merr := s.St.MarkKnowledgeIndexFailed(ctx, k.ID, revision, truncateRunes(ierr.Error(), 500), next); merr != nil {
			return errors.Join(ierr, merr)
		}
		return ierr
	}
	_, merr := s.St.MarkKnowledgeIndexed(ctx, k.ID, revision, fp, model, dim)
	return merr
}

// deleteIndexedKnowledge removes knowledge ids from the derived search index
// and, only after the backend confirms success, deletes their state rows. A
// failed delete leaves the state rows intact so reconcile can retry them as
// stale (or orphans when the knowledge row is gone). In embedded mode there is
// no persistent derived index, so the rows are cleared directly.
func (s *Service) deleteIndexedKnowledge(ctx context.Context, ids []string) error {
	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	if len(cleaned) == 0 {
		return nil
	}
	if s.Search != nil {
		if err := s.Search.DeleteKnowledge(ctx, cleaned); err != nil {
			return err
		}
	}
	var firstErr error
	for _, id := range cleaned {
		if _, err := s.St.DeleteKnowledgeIndexState(ctx, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ensureIndexDeleteRetryState makes a failed erasure's residual index rows
// discoverable by reconcile. If the state row already records an indexed
// fingerprint it is left untouched (the stale path retries non-searchable or
// missing knowledge). Otherwise the row is stamped with a non-empty
// delete-pending fingerprint so the now-missing knowledge is treated as stale
// and the residual index rows are deleted on the next pass.
func (s *Service) ensureIndexDeleteRetryState(ctx context.Context, id string) {
	model, dim := s.indexEmbeddingMeta()
	for attempt := 0; attempt < 3; attempt++ {
		revision := int64(1)
		st, err := s.St.GetKnowledgeIndexState(ctx, id)
		switch {
		case err == nil:
			if st.IndexedFingerprint != "" {
				return
			}
			revision = st.Revision
		case errors.Is(err, store.ErrNotFound):
			revision = 1
		default:
			return
		}
		ok, err := s.St.MarkKnowledgeIndexed(ctx, id, revision, indexDeletePendingFingerprint, model, dim)
		if err == nil && ok {
			return
		}
		if err != nil {
			return
		}
	}
}
