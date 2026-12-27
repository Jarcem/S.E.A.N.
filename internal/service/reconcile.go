package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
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
		// R-03 §3.1: promotion is an auto-publish trigger, so detect conflicts
		// before PromoteKnowledge flips the item to active.
		vec64 := s.knowledgeConflictVector(k, chunks)
		openCount, rejected, cerr := s.DetectConflicts(ctx, k, vec64, "system")
		if cerr != nil {
			openCount = 1
			s.auditConflictDetectError(ctx, "system", k, cerr, "promotion conflict detection failed")
		}
		if rejected {
			// applyConflictResolutionNoPublish already set rejected and removed
			// any index rows; clear the observation deadline as well.
			if _, err := s.St.PromoteKnowledge(ctx, k.ID, "rejected"); err != nil {
				return promoted, err
			}
			_ = s.audit(ctx, "system", "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", "rejected by LLM conflict resolution during promotion")
			continue
		}
		if openCount > 0 {
			// Hold for conflict review; clear the elapsed observation deadline
			// so the item exits the promotion queue as provisional.
			if _, err := s.St.PromoteKnowledge(ctx, k.ID, "provisional"); err != nil {
				return promoted, err
			}
			_ = s.audit(ctx, "system", "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("open_conflicts=%d", openCount))
			continue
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
		_ = s.audit(ctx, "system", "knowledge_promoted", "knowledge", k.ID, k.ACLPolicyID, "allow", "observation complete")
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

// ReconcileIndex is the periodic fallback that re-syncs LanceDB with the
// authoritative knowledge table. Indexing is idempotent (upsert by chunk id),
// so this is safe to run on an interval and repairs any drifted rows. It also
// purges stale index entries for knowledge that is no longer searchable
// (rejected/expired/superseded/deleted/observed, expired or invalid valid_to).
func (s *Service) ReconcileIndex(ctx context.Context) (int, error) {
	if s.Search == nil {
		return 0, nil
	}
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	var toIndex []domain.Knowledge
	var stale []string
	for _, k := range all {
		if !knowledgeIndexSearchable(k, now) {
			stale = append(stale, k.ID)
			continue
		}
		// Provisional items are searchable when present, but reconcile still
		// only auto-upserts active knowledge (existing semantics).
		if k.Status == "active" {
			toIndex = append(toIndex, k)
		}
	}
	if len(stale) > 0 {
		if err := s.Search.DeleteKnowledge(ctx, stale); err != nil {
			return 0, err
		}
	}
	indexed := 0
	for _, k := range toIndex {
		chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
		if err != nil || len(chunks) == 0 {
			continue
		}
		idx := make([]backend.IndexChunk, 0, len(chunks))
		for _, c := range chunks {
			vec := make([]float64, len(c.Embedding))
			for i, f := range c.Embedding {
				vec[i] = float64(f)
			}
			idx = append(idx, backend.IndexChunk{ID: c.ID, KnowledgeID: k.ID, Text: c.Content, Embedding: vec, ACLPolicyID: k.ACLPolicyID, Page: c.PageNo, Metadata: map[string]any{"source_session_id": k.SourceSessionID}})
		}
		if err := s.Search.Index(ctx, idx); err != nil {
			return indexed, err
		}
		indexed++
	}
	_ = s.audit(ctx, "system", "index_reconcile", "knowledge", "", "", "allow", fmt.Sprintf("indexed=%d purged=%d", indexed, len(stale)))
	return indexed, nil
}
