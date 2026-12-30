package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// PromoteObservations finalizes observed knowledge whose observation window has
// elapsed: it becomes active, is indexed and written to the LLM-Wiki. Before
// promotion it runs R-03 conflict detection so an unresolved/rejected conflict
// can never auto-publish; conflicting candidates stay provisional (or rejected)
// with review coverage and are not indexed/published.
func (s *Service) PromoteObservations(ctx context.Context) (int, error) {
	due, err := s.St.ListObservationDue(ctx, domain.Now())
	if err != nil {
		return 0, err
	}
	if !s.MVP.AutoPublishEnabled {
		return 0, nil
	}
	promoted := 0
	for _, k := range due {
		chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
		if err != nil || len(chunks) == 0 {
			continue
		}
		actor := "system"
		// Promotion is attributed to the observation's source session when one
		// exists; without a session id the breaker cannot attribute outcomes and
		// the existing promotion path is unchanged.
		sessionID := strings.TrimSpace(k.SourceSessionID)
		// R-03 §3.1: promotion is an auto-publish trigger, so detect conflicts
		// before PromoteKnowledge flips the item to active.
		vec64 := s.knowledgeConflictVector(k, chunks)
		// R-08 breaker coverage for promotion (session-attributed only): a
		// near-duplicate candidate is recorded as a duplicate bad outcome and
		// held provisional with a review ticket instead of being auto-published.
		if sessionID != "" {
			if dup, derr := s.findNearDuplicate(ctx, k.ProjectID, k.KnowledgeDomain, k.ACLPolicyID, k.Summary, vec64, k.ClaimKey, k.ClaimValue, k.ID); derr == nil && dup != nil {
				s.recordSessionBreakerOutcome(ctx, sessionID, breakerEventDuplicate, actor, fmt.Sprintf("promotion knowledge=%s duplicate_of=%s", k.ID, dup.ID))
				if _, err := s.St.PromoteKnowledge(ctx, k.ID, "provisional"); err != nil {
					return promoted, err
				}
				decision := QualityDecision{Passed: false, Reasons: []string{fmt.Sprintf("duplicate of %s during promotion", dup.ID)}}
				if err := s.createReviewTicket(ctx, k, decision, actor); err != nil {
					return promoted, err
				}
				_ = s.audit(ctx, actor, "knowledge_duplicate", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("duplicate of %s during promotion", dup.ID))
				continue
			}
		}
		// R-08 same-session breaker hold: while the source session's breaker is
		// open, hold the due observation provisional with a review ticket and
		// audit, and never index or publish it. Held promotions short-circuit
		// before conflict detection, consistent with distillation.
		holdDecision := QualityDecision{Passed: true}
		if held, note := s.autoPublishBreakerHold(ctx, sessionID, &holdDecision); held {
			if _, err := s.St.PromoteKnowledge(ctx, k.ID, "provisional"); err != nil {
				return promoted, err
			}
			if err := s.createReviewTicket(ctx, k, holdDecision, actor); err != nil {
				return promoted, err
			}
			s.auditAutoPublishBreakerHold(ctx, actor, k.ID, k.ACLPolicyID, sessionID, note, fmt.Sprintf("promotion=%s", k.ID))
			continue
		}
		openCount, rejected, cerr := s.DetectConflicts(ctx, k, vec64, actor)
		if cerr != nil {
			openCount = 1
			s.auditConflictDetectError(ctx, actor, k, cerr, "promotion conflict detection failed")
			s.recordSessionBreakerOutcome(ctx, sessionID, breakerEventDetectorError, actor, fmt.Sprintf("promotion knowledge=%s error=%s", k.ID, truncateRunes(cerr.Error(), 300)))
		}
		if rejected {
			// applyConflictResolutionNoPublish already set rejected and removed
			// any index rows; clear the observation deadline as well.
			if _, err := s.St.PromoteKnowledge(ctx, k.ID, "rejected"); err != nil {
				return promoted, err
			}
			_ = s.audit(ctx, actor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", "rejected by LLM conflict resolution during promotion")
			s.recordSessionBreakerOutcome(ctx, sessionID, breakerEventConflictRejected, actor, fmt.Sprintf("promotion knowledge=%s", k.ID))
			continue
		}
		if openCount > 0 {
			// Hold for conflict review; clear the elapsed observation deadline
			// so the item exits the promotion queue as provisional.
			if _, err := s.St.PromoteKnowledge(ctx, k.ID, "provisional"); err != nil {
				return promoted, err
			}
			_ = s.audit(ctx, actor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("open_conflicts=%d", openCount))
			s.recordSessionBreakerOutcome(ctx, sessionID, breakerEventOpenConflict, actor, fmt.Sprintf("promotion knowledge=%s open_conflicts=%d", k.ID, openCount))
			continue
		}
		// Conflict auto-resolution may have merged content onto the candidate:
		// reload before promoting/indexing/publishing.
		if fresh, gerr := s.St.GetKnowledge(ctx, k.ID); gerr == nil {
			k = fresh
		}
		if freshChunks, gerr := s.St.GetKnowledgeChunks(ctx, k.ID); gerr == nil && len(freshChunks) > 0 {
			chunks = freshChunks
		}
		if _, err := s.St.PromoteKnowledge(ctx, k.ID, "active"); err != nil {
			return promoted, err
		}
		k.Status = "active"
		if err := s.indexKnowledge(ctx, k, chunks); err != nil {
			return promoted, err
		}
		_ = s.connectKnowledge(ctx, k, chunks)
		if err := s.publishWiki(ctx, k); err != nil {
			return promoted, err
		}
		s.gate.record(true, s.MVP.CircuitBreakerPct)
		_ = s.audit(ctx, actor, "knowledge_promoted", "knowledge", k.ID, k.ACLPolicyID, "allow", "observation complete")
		promoted++
	}
	return promoted, nil
}

// knowledgeIndexSearchable reports whether a knowledge item may legally be
// surfaced by search (mirrors searchGovernanceAllows without ACL/scope
// filtering): only active/provisional items with an absent or still-future
// valid_to are searchable. Everything else has no business remaining in the
// search index.
func knowledgeIndexSearchable(k domain.Knowledge, now time.Time) bool {
	if k.Status != "active" && k.Status != "provisional" {
		return false
	}
	if k.ValidTo != nil {
		validTo, err := time.Parse(time.RFC3339Nano, *k.ValidTo)
		if err != nil || !validTo.After(now) {
			return false
		}
	}
	return true
}

// ReconcileResult reports one reconcile pass for logs/monitoring (§5.2.4).
// Dirty counts the dirty/no-state candidates evaluated this pass, Indexed the
// knowledge items written to the index, Cleaned rows whose dirty flag was
// cleared without an index write, StaleDeleted stale/orphan index entries
// purged, Failed knowledge items whose cleanup/write failed (retried with
// backoff), and Batches the number of worker index requests (including
// bisected retries).
type ReconcileResult struct {
	Dirty        int `json:"dirty"`
	Indexed      int `json:"indexed"`
	Cleaned      int `json:"cleaned"`
	StaleDeleted int `json:"stale_deleted"`
	Failed       int `json:"failed"`
	Batches      int `json:"batches"`
}

// ReconcileIndex keeps the historical signature: it returns the number of
// knowledge items indexed in this pass. New callers should use
// ReconcileIndexReport for the full breakdown.
func (s *Service) ReconcileIndex(ctx context.Context) (int, error) {
	res, err := s.ReconcileIndexReport(ctx)
	return res.Indexed, err
}

// ReconcileIndexReport is the periodic fallback that keeps the derived index
// in sync with the authoritative knowledge table (§5.2.4):
//
//   - Every call writes exactly one `index_reconcile` audit (even when skipped
//     or idle) and the `index_reconcile_last_run_at` setting.
//   - embedding_status ok: a first run without a baseline marker and without
//     any recorded indexed fingerprint performs the one-shot full baseline
//     (active upsert + non-searchable delete, then marker); later runs are
//     incremental over the dirty/stale state table.
//   - embedding_status rebuilding + progress.phase baseline_pending: runs the
//     baseline for the new embedding model/dim, then finalises the rebuild
//     (status ok, index_meta.built_at/last_rebuild_at, audit
//     embedding_rebuild_completed). A failure marks the state failed, writes
//     embedding_rebuild_failed and returns the error.
//   - rebuild_required / failed / rebuilding non-baseline: automatic index
//     writes are skipped (audit records skipped=embedding_status=...) and the
//     call returns 0, nil so the scheduler is not blocked.
//
// Item-level failures during incremental work never abort the pass: batches
// are bisected and failed items get MarkKnowledgeIndexFailed with attempts and
// next_retry_at, so the scheduler keeps its cadence. Only fatal store errors
// and baseline failures are returned as errors.
func (s *Service) ReconcileIndexReport(ctx context.Context) (res ReconcileResult, err error) {
	started := time.Now()
	skipped := ""
	defer func() {
		_ = s.St.SetSetting(ctx, IndexReconcileLastRunSettingKey, domain.Now())
		elapsed := time.Since(started)
		detail := fmt.Sprintf("indexed=%d purged=%d cleaned=%d failed=%d batches=%d dirty=%d duration_ms=%d duration=%s",
			res.Indexed, res.StaleDeleted, res.Cleaned, res.Failed, res.Batches, res.Dirty,
			elapsed.Milliseconds(), elapsed.Round(time.Millisecond))
		if skipped != "" {
			detail += " skipped=" + skipped
		}
		if err != nil {
			detail += " error=" + truncateRunes(err.Error(), 500)
		}
		_ = s.audit(ctx, "system", "index_reconcile", "knowledge", "", "", "allow", detail)
	}()

	emb, eerr := s.EmbeddingState(ctx)
	if eerr != nil {
		return res, eerr
	}
	switch emb.Status {
	case EmbeddingStatusRebuildRequired, EmbeddingStatusFailed:
		skipped = "embedding_status=" + emb.Status
		return res, nil
	case EmbeddingStatusRebuilding:
		if !embeddingBaselinePhase(emb.Progress.Phase) {
			skipped = "embedding_status=rebuilding phase=" + emb.Progress.Phase
			return res, nil
		}
		if s.Search == nil {
			// Embedded mode has no persistent derived index to rebuild; still
			// complete the state transition so retrieval becomes available.
			if e := s.completeEmbeddingBaseline(ctx, &res); e != nil {
				return res, e
			}
			skipped = "no_search_backend"
			return res, nil
		}
		if e := s.reconcileBaseline(ctx, &res, true); e != nil {
			return res, e
		}
		return res, nil
	default:
		if s.Search == nil {
			skipped = "no_search_backend"
			return res, nil
		}
		need, berr := s.indexBaselineNeeded(ctx)
		if berr != nil {
			return res, berr
		}
		if need {
			if e := s.reconcileBaseline(ctx, &res, false); e != nil {
				return res, e
			}
			return res, nil
		}
		if e := s.reconcileIncremental(ctx, &res, started); e != nil {
			return res, e
		}
		return res, nil
	}
}

// embeddingBaselinePhase reports whether a `rebuilding` state is waiting for
// the post-start baseline. The CLI sets baseline_pending; baseline_running (a
// process that died mid-baseline) and an empty phase are treated the same so
// the rebuild can never get stuck after a crash.
func embeddingBaselinePhase(phase string) bool {
	switch strings.TrimSpace(phase) {
	case "", "baseline_pending", "baseline_running":
		return true
	}
	return false
}

// indexBaselineNeeded reports whether the one-shot full baseline still has to
// run. The marker makes it one-shot. "State empty" is evaluated as "no state
// row records an indexed fingerprint": store write paths create dirty state
// rows with an empty fingerprint before the first reconcile, and those carry
// no information about what the legacy index contains, so the full baseline
// (active upsert + non-searchable purge) is still required for them.
func (s *Service) indexBaselineNeeded(ctx context.Context) (bool, error) {
	marker, ok, err := s.St.GetSetting(ctx, IndexStateBaselineMarkerKey)
	if err != nil {
		return false, err
	}
	if ok && strings.TrimSpace(marker) != "" {
		return false, nil
	}
	states, err := s.St.ListKnowledgeIndexStates(ctx, 0)
	if err != nil {
		return false, err
	}
	for _, st := range states {
		if st.IndexedFingerprint != "" {
			return false, nil
		}
	}
	return true, nil
}

// indexCandidate is one knowledge item selected for an index write.
type indexCandidate struct {
	k        domain.Knowledge
	chunks   []domain.KnowledgeChunk
	fp       string
	revision int64
	attempts int
}

// indexStateRetryDue mirrors the store's ListDirtyKnowledgeIndex due check.
func indexStateRetryDue(st store.KnowledgeIndexState, now time.Time) bool {
	if st.NextRetryAt == nil || *st.NextRetryAt == "" {
		return true
	}
	return *st.NextRetryAt <= now.UTC().Format(time.RFC3339Nano)
}

// estimateIndexCandidateBytes approximates the JSON payload size of one
// knowledge item's chunks (text + float64 embedding transport + overhead) so a
// batch stays around 2 MiB.
func estimateIndexCandidateBytes(c indexCandidate) int {
	n := 128
	for _, ch := range c.chunks {
		n += len(ch.Content) + len(ch.Embedding)*8 + 64
	}
	return n
}

// buildIndexBatches groups candidates by knowledge (<=64 knowledge, <=256
// chunks, ~2MiB). A single knowledge item larger than the limits gets its own
// batch so it is never split across replace requests.
func buildIndexBatches(items []indexCandidate) [][]indexCandidate {
	var out [][]indexCandidate
	var cur []indexCandidate
	curChunks, curBytes := 0, 0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
			curChunks, curBytes = 0, 0
		}
	}
	for _, it := range items {
		nChunks := len(it.chunks)
		nBytes := estimateIndexCandidateBytes(it)
		if len(cur) > 0 && (len(cur)+1 > maxIndexBatchKnowledge || curChunks+nChunks > maxIndexBatchChunks || curBytes+nBytes > maxIndexBatchBytes) {
			flush()
		}
		cur = append(cur, it)
		curChunks += nChunks
		curBytes += nBytes
	}
	flush()
	return out
}

type reconcileBudget struct {
	batches  int
	deadline time.Time
}

func (b *reconcileBudget) allow() bool {
	if b.batches >= maxReconcileBatches {
		return false
	}
	return time.Now().Before(b.deadline)
}

// reconcileBaseline executes the full baseline: purge every non-searchable
// knowledge item and every orphaned state row (batches of <=500), then upsert
// all searchable active knowledge in bounded replace batches and record state.
// The baseline is one-shot and must converge: it is not subject to the
// incremental 8-batch/30s budget. The baseline marker and index_meta.built_at
// are only written after every batch succeeds.
func (s *Service) reconcileBaseline(ctx context.Context, res *ReconcileResult, rebuilding bool) error {
	now := time.Now().UTC()
	fail := func(cause error) error {
		if !rebuilding {
			return cause
		}
		if e := s.failEmbeddingBaseline(ctx, cause); e != nil {
			return errors.Join(cause, e)
		}
		return cause
	}

	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return fail(err)
	}
	states, err := s.St.ListKnowledgeIndexStates(ctx, 0)
	if err != nil {
		return fail(err)
	}
	byID := make(map[string]domain.Knowledge, len(all))
	for _, k := range all {
		byID[k.ID] = k
	}
	stateByID := make(map[string]store.KnowledgeIndexState, len(states))
	for _, st := range states {
		stateByID[st.KnowledgeID] = st
	}
	model, dim := s.indexEmbeddingMeta()

	// 1. Purge non-searchable knowledge and orphaned state rows in <=500
	// knowledge batches (old full-reconcile semantics plus new orphans).
	purgeSet := make(map[string]struct{})
	for _, k := range all {
		if !knowledgeIndexSearchable(k, now) {
			purgeSet[k.ID] = struct{}{}
		}
	}
	for _, st := range states {
		if _, ok := byID[st.KnowledgeID]; !ok {
			purgeSet[st.KnowledgeID] = struct{}{}
		}
	}
	purgeIDs := make([]string, 0, len(purgeSet))
	for id := range purgeSet {
		purgeIDs = append(purgeIDs, id)
	}
	sort.Strings(purgeIDs)
	for i := 0; i < len(purgeIDs); i += maxIndexStaleBatch {
		end := min(i+maxIndexStaleBatch, len(purgeIDs))
		batch := purgeIDs[i:end]
		if derr := s.deleteIndexedKnowledge(ctx, batch); derr != nil {
			res.Failed += len(batch)
			return fail(fmt.Errorf("baseline purge stale index entries: %w", derr))
		}
		res.StaleDeleted += len(batch)
		for _, id := range batch {
			delete(stateByID, id)
		}
	}

	// 2. Collect the active searchable knowledge to upsert; clean provisional
	// rows that have no indexed state so they are not rewritten needlessly.
	var pending []indexCandidate
	for _, k := range all {
		if !knowledgeIndexSearchable(k, now) {
			continue
		}
		st, hasState := stateByID[k.ID]
		if k.Status != "active" {
			// Provisional items keep existing semantics: only refresh when a
			// state row already records indexed content. A provisional row
			// with no indexed fingerprint only has its dirty flag cleared.
			if hasState && st.IndexedFingerprint == "" && st.Dirty {
				if ok, merr := s.St.MarkKnowledgeIndexed(ctx, k.ID, st.Revision, "", model, dim); merr != nil {
					return fail(merr)
				} else if ok {
					res.Cleaned++
				}
			}
			continue
		}
		chunks, cerr := s.St.GetKnowledgeChunks(ctx, k.ID)
		if cerr != nil {
			return fail(cerr)
		}
		rev, att := int64(1), 0
		if hasState {
			rev, att = st.Revision, st.Attempts
		}
		if len(chunks) == 0 {
			if hasState {
				if ok, merr := s.St.MarkKnowledgeIndexed(ctx, k.ID, rev, "", model, dim); merr != nil {
					return fail(merr)
				} else if ok {
					res.Cleaned++
				}
			}
			continue
		}
		pending = append(pending, indexCandidate{
			k: k, chunks: chunks,
			fp:       indexFingerprintWith(k, chunks, model, dim),
			revision: rev, attempts: att,
		})
	}
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].k.ID < pending[j].k.ID })

	// 3. Upsert active knowledge in bounded replace batches.
	for _, batch := range buildIndexBatches(pending) {
		res.Batches++
		chunks := make([]backend.IndexChunk, 0)
		replaceIDs := make([]string, 0, len(batch))
		for _, c := range batch {
			chunks = append(chunks, s.buildIndexChunks(c.k, c.chunks)...)
			replaceIDs = append(replaceIDs, c.k.ID)
		}
		if _, ierr := s.indexBatchReplace(ctx, chunks, replaceIDs); ierr != nil {
			for _, c := range batch {
				s.markCandidateIndexFailed(ctx, c, ierr, now)
			}
			res.Failed += len(batch)
			return fail(fmt.Errorf("baseline index batch (%d knowledge): %w", len(batch), ierr))
		}
		for _, c := range batch {
			ok, merr := s.St.MarkKnowledgeIndexed(ctx, c.k.ID, c.revision, c.fp, model, dim)
			if merr != nil {
				return fail(merr)
			}
			if ok {
				res.Indexed++
			}
			// A lost CAS means the knowledge was edited while the baseline was
			// running; its state stays dirty and incremental reconcile heals it.
		}
	}

	// 4. Only now is the baseline complete: record built_at and set the marker.
	if rebuilding {
		if cerr := s.completeEmbeddingBaseline(ctx, res); cerr != nil {
			return cerr
		}
	} else {
		if terr := s.touchIndexMetaBuiltAt(ctx, now.Format(time.RFC3339Nano)); terr != nil {
			return fail(terr)
		}
	}
	if merr := s.St.SetSetting(ctx, IndexStateBaselineMarkerKey, "done"); merr != nil {
		return fail(merr)
	}
	return nil
}

// reconcileIncremental processes one incremental pass over the dirty/stale
// state table (§5.2.4).
func (s *Service) reconcileIncremental(ctx context.Context, res *ReconcileResult, started time.Time) error {
	now := time.Now().UTC()
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return err
	}
	states, err := s.St.ListKnowledgeIndexStates(ctx, 0)
	if err != nil {
		return err
	}
	byID := make(map[string]domain.Knowledge, len(all))
	for _, k := range all {
		byID[k.ID] = k
	}
	stateByID := make(map[string]store.KnowledgeIndexState, len(states))
	for _, st := range states {
		stateByID[st.KnowledgeID] = st
	}

	// 1. Stale: state rows whose knowledge is gone or no longer searchable.
	// Rows that record a fingerprint are removed from the derived index in
	// <=500 batches; the state rows are only deleted after the backend
	// confirms success, so a failed delete is retried next pass. Rows without
	// a fingerprint never corresponded to a known index write and are simply
	// cleared.
	var staleIDs, emptyStateIDs []string
	for id, st := range stateByID {
		k, exists := byID[id]
		if exists && knowledgeIndexSearchable(k, now) {
			continue
		}
		if st.IndexedFingerprint == "" {
			emptyStateIDs = append(emptyStateIDs, id)
			continue
		}
		staleIDs = append(staleIDs, id)
	}
	sort.Strings(emptyStateIDs)
	for _, id := range emptyStateIDs {
		removed, derr := s.St.DeleteKnowledgeIndexState(ctx, id)
		if derr != nil {
			return derr
		}
		if removed {
			res.Cleaned++
		}
		delete(stateByID, id)
	}
	sort.Strings(staleIDs)
	for i := 0; i < len(staleIDs); i += maxIndexStaleBatch {
		end := min(i+maxIndexStaleBatch, len(staleIDs))
		batch := staleIDs[i:end]
		if derr := s.deleteIndexedKnowledge(ctx, batch); derr != nil {
			// Keep the state rows; the next reconcile pass retries them.
			res.Failed += len(batch)
			break
		}
		res.StaleDeleted += len(batch)
		for _, id := range batch {
			delete(stateByID, id)
		}
	}

	// 2. Dirty candidates: dirty=1 due rows plus active knowledge that has no
	// state row at all. Provisional items without an indexed state are never
	// built proactively.
	ids := make([]string, 0)
	for id, st := range stateByID {
		if !st.Dirty || !indexStateRetryDue(st, now) {
			continue
		}
		k, exists := byID[id]
		if !exists || !knowledgeIndexSearchable(k, now) {
			// Non-searchable rows with a fingerprint were handled by the stale
			// path (and left here only when its delete failed).
			continue
		}
		ids = append(ids, id)
	}
	for _, k := range all {
		if _, exists := stateByID[k.ID]; exists {
			continue
		}
		if k.Status != "active" || !knowledgeIndexSearchable(k, now) {
			continue
		}
		ids = append(ids, k.ID)
	}
	sort.Strings(ids)
	res.Dirty = len(ids)

	model, dim := s.indexEmbeddingMeta()
	var pending []indexCandidate
	for _, id := range ids {
		k := byID[id]
		st, hasState := stateByID[id]
		chunks, cerr := s.St.GetKnowledgeChunks(ctx, id)
		if cerr != nil {
			return cerr
		}
		fp := indexFingerprintWith(k, chunks, model, dim)
		if hasState && st.IndexedFingerprint != "" && st.IndexedFingerprint == fp && st.EmbeddingModel == model && st.EmbeddingDim == dim {
			// Content unchanged: clear dirty without touching the index.
			ok, merr := s.St.MarkKnowledgeIndexed(ctx, id, st.Revision, fp, model, dim)
			if merr != nil {
				return merr
			}
			if ok {
				res.Cleaned++
			}
			continue
		}
		if k.Status != "active" {
			// Provisional with an indexed fingerprint is refreshed; without one
			// it is only cleared for now (approval invalidates and indexes it).
			if st.IndexedFingerprint == "" {
				if hasState {
					ok, merr := s.St.MarkKnowledgeIndexed(ctx, id, st.Revision, "", model, dim)
					if merr != nil {
						return merr
					}
					if ok {
						res.Cleaned++
					}
				}
				continue
			}
		}
		if len(chunks) == 0 {
			// Active knowledge whose chunk set became empty: clear any known
			// index rows, or just clean the empty state.
			if hasState && st.IndexedFingerprint != "" {
				if derr := s.deleteIndexedKnowledge(ctx, []string{id}); derr != nil {
					res.Failed++
					continue
				}
				res.StaleDeleted++
				delete(stateByID, id)
			} else if hasState {
				ok, merr := s.St.MarkKnowledgeIndexed(ctx, id, st.Revision, "", model, dim)
				if merr != nil {
					return merr
				}
				if ok {
					res.Cleaned++
				}
			}
			continue
		}
		rev, att := int64(1), 0
		if hasState {
			rev, att = st.Revision, st.Attempts
		}
		pending = append(pending, indexCandidate{k: k, chunks: chunks, fp: fp, revision: rev, attempts: att})
	}

	// 3. Batched writes within the per-pass budget (8 batches / 30s). Items not
	// reached this pass remain dirty for the next one.
	budget := &reconcileBudget{deadline: started.Add(maxReconcileDuration)}
	for _, batch := range buildIndexBatches(pending) {
		if !budget.allow() {
			break
		}
		s.processIndexBatch(ctx, batch, res, model, dim, now, budget)
	}
	return nil
}

// processIndexBatch writes one batch and, on failure, bisects by knowledge
// until the failing item is isolated. A single failed knowledge item is
// recorded with MarkKnowledgeIndexFailed (dirty stays set, attempts+1 and an
// exponential next_retry_at) so it is retried with backoff; a batch split is
// only attempted while the round budget allows, otherwise the untouched
// remainder stays dirty for the next pass.
func (s *Service) processIndexBatch(ctx context.Context, batch []indexCandidate, res *ReconcileResult, model string, dim int, now time.Time, budget *reconcileBudget) {
	if len(batch) == 0 || !budget.allow() || ctx.Err() != nil {
		return
	}
	budget.batches++
	res.Batches++
	chunks := make([]backend.IndexChunk, 0)
	replaceIDs := make([]string, 0, len(batch))
	for _, c := range batch {
		chunks = append(chunks, s.buildIndexChunks(c.k, c.chunks)...)
		replaceIDs = append(replaceIDs, c.k.ID)
	}
	if _, ierr := s.indexBatchReplace(ctx, chunks, replaceIDs); ierr != nil {
		if len(batch) == 1 {
			s.markCandidateIndexFailed(ctx, batch[0], ierr, now)
			res.Failed++
			return
		}
		mid := len(batch) / 2
		s.processIndexBatch(ctx, batch[:mid], res, model, dim, now, budget)
		s.processIndexBatch(ctx, batch[mid:], res, model, dim, now, budget)
		return
	}
	for _, c := range batch {
		ok, merr := s.St.MarkKnowledgeIndexed(ctx, c.k.ID, c.revision, c.fp, model, dim)
		if merr != nil {
			// The index write succeeded but the state could not be cleared;
			// leave it dirty and count it as failed so it is retried.
			res.Failed++
			continue
		}
		if ok {
			res.Indexed++
		}
		// A lost CAS means a concurrent edit bumped the revision; dirty stays
		// set and the next pass indexes the newer content.
	}
}

// markCandidateIndexFailed records a failed write while keeping the item
// dirty, with attempts incremented and an exponential retry deadline.
func (s *Service) markCandidateIndexFailed(ctx context.Context, c indexCandidate, cause error, now time.Time) {
	next := store.NextIndexRetryAt(now, c.attempts+1)
	_, _ = s.St.MarkKnowledgeIndexFailed(ctx, c.k.ID, c.revision, truncateRunes(cause.Error(), 500), next)
}
