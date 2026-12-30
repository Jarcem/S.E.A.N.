package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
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
