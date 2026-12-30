package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
)

// indexKnowledge pushes one knowledge item's chunks into the LanceDB backend.
func (s *Service) indexKnowledge(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk) error {
	if s.Search == nil {
		return nil
	}
	idx := make([]backend.IndexChunk, 0, len(chunks))
	for _, c := range chunks {
		vec := make([]float64, len(c.Embedding))
		for i, f := range c.Embedding {
			vec[i] = float64(f)
		}
		idx = append(idx, backend.IndexChunk{ID: c.ID, KnowledgeID: k.ID, Text: c.Content, Embedding: vec, ACLPolicyID: k.ACLPolicyID, Page: c.PageNo, Metadata: map[string]any{"source_session_id": k.SourceSessionID}})
	}
	return s.Search.Index(ctx, idx)
}

func (s *Service) createReviewTicket(ctx context.Context, k domain.Knowledge, decision QualityDecision, actor string) error {
	if decision.Passed {
		return nil
	}
	return s.St.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: k.ID, Kind: "quality_gate", Reason: strings.Join(decision.Reasons, "; "), Status: "open", CreatedBy: actor, CreatedAt: domain.Now()})
}

// rollbackPublish reverts a failed auto-publish attempt: the knowledge returns to
// provisional, its LanceDB rows are removed, and the circuit breaker records the
// failure so repeated publish faults open the circuit.
func (s *Service) rollbackPublish(ctx context.Context, knowledgeID string) {
	_, _ = s.St.UpdateKnowledgeStatus(ctx, knowledgeID, "provisional")
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{knowledgeID})
	}
	s.gate.record(false, s.MVP.CircuitBreakerPct)
}

// CorrectKnowledge applies a correction to an existing knowledge item, bumps its
// version, re-runs the quality gate, updates its LanceDB chunk and writes a new
// LLM-Wiki commit (version chain) when it stays active.
func (s *Service) CorrectKnowledge(ctx context.Context, knowledgeID, title, summary, actor string) (domain.Knowledge, error) {
	k, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return domain.Knowledge{}, err
	}
	title = strings.TrimSpace(title)
	summary = strings.TrimSpace(summary)
	if title == "" || summary == "" {
		return domain.Knowledge{}, errors.New("title and summary are required")
	}
	chunks, err := s.St.GetKnowledgeChunks(ctx, knowledgeID)
	if err != nil {
		return domain.Knowledge{}, err
	}
	ev, err := s.St.GetEvidenceForKnowledge(ctx, knowledgeID)
	if err != nil {
		return domain.Knowledge{}, err
	}
	k.Title = truncateRunes(title, 200)
	k.Summary = truncateRunes(summary, 8000)
	k.Version++
	k.UpdatedAt = domain.Now()
	decision := EvaluateQualityGate(k, ev, s.MVP.ConfidencePublish)
	if decision.Passed {
		k.Status = "active"
	} else {
		k.Status = "provisional"
	}
	// Re-embed and commit knowledge + version + chunk 0 atomically. Chunk 0 is
	// prepared (including the embedding) before the transaction, so an empty
	// vector aborts the edit without persisting anything.
	s.refreshAuthority(ctx, &k)
	chunk, err := s.persistKnowledgeEdit(ctx, k, chunks, actor)
	if err != nil {
		return domain.Knowledge{}, err
	}
	if chunk != nil && k.Status == "active" {
		if err := s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{*chunk}); err != nil {
			return domain.Knowledge{}, err
		}
	}
	if k.Status == "active" {
		if err := s.publishWiki(ctx, k); err != nil {
			return domain.Knowledge{}, err
		}
	} else if err := s.createReviewTicket(ctx, k, decision, actor); err != nil {
		return domain.Knowledge{}, err
	}
	_ = s.audit(ctx, actor, "knowledge_correct", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("version=%d", k.Version))
	return k, nil
}

// ListReviewTickets returns open (or all) human-review decision tickets.
func (s *Service) ListReviewTickets(ctx context.Context, status string, limit int) ([]domain.DecisionTicket, error) {
	return s.St.ListDecisionTickets(ctx, status, limit)
}

// DecideKnowledge approves or rejects a provisional knowledge item, indexes it
// on approval, removes it from the index on rejection, and resolves its open
// decision ticket when one is supplied. Approval runs R-03 conflict detection
// first; a rejected or open-conflict candidate is held/kept out of the index
// instead of being auto-published, without duplicating existing conflict
// tickets.
func (s *Service) DecideKnowledge(ctx context.Context, knowledgeID, ticketID, decision, actor, note string) error {
	return s.decideKnowledge(ctx, knowledgeID, ticketID, decision, actor, note, true)
}

// decideKnowledge implements DecideKnowledge. enforceConflicts is false only
// when ResolveConflict is itself approving a candidate as keep_new, so the very
// conflict being resolved does not block the approval it authorizes.
func (s *Service) decideKnowledge(ctx context.Context, knowledgeID, ticketID, decision, actor, note string, enforceConflicts bool) error {
	decision = strings.ToLower(strings.TrimSpace(decision))
	if decision != "approve" && decision != "reject" {
		return errors.New("decision must be approve or reject")
	}
	k, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return err
	}
	chunks, err := s.St.GetKnowledgeChunks(ctx, knowledgeID)
	if err != nil {
		return err
	}
	if decision == "reject" {
		if _, err := s.St.UpdateKnowledgeStatus(ctx, knowledgeID, "rejected"); err != nil {
			return err
		}
		// Index hygiene: a rejected item must not keep stale LanceDB rows that
		// could still surface or waste storage until the next reconcile pass.
		if s.Search != nil {
			if err := s.Search.DeleteKnowledge(ctx, []string{knowledgeID}); err != nil {
				return fmt.Errorf("remove rejected knowledge %s from search index: %w", knowledgeID, err)
			}
		}
		if ticketID != "" {
			if _, _, err := s.St.DecideDecisionTicket(ctx, ticketID, "rejected", actor, note); err != nil {
				return err
			}
		}
		return s.audit(ctx, actor, "knowledge_reject", "knowledge", knowledgeID, k.ACLPolicyID, "allow", note)
	}
	if enforceConflicts {
		vec64 := s.knowledgeConflictVector(k, chunks)
		openCount, rejected, cerr := s.DetectConflicts(ctx, k, vec64, actor)
		if cerr != nil {
			// Fail closed: a detector error holds the candidate provisional with
			// conflict review coverage rather than publishing it.
			openCount = 1
			s.auditConflictDetectError(ctx, actor, k, cerr, "approval conflict detection failed")
		}
		if rejected {
			_ = s.audit(ctx, actor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", "approval rejected by LLM conflict resolution")
			return nil
		}
		if openCount > 0 {
			if _, err := s.St.UpdateKnowledgeStatus(ctx, knowledgeID, "provisional"); err != nil {
				return err
			}
			_ = s.audit(ctx, actor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("approve held: open_conflicts=%d", openCount))
			return nil
		}
	}
	// Conflict auto-resolution may have merged content onto the candidate:
	// reload the persisted row/chunk so index and Wiki use the merged summary.
	if fresh, gerr := s.St.GetKnowledge(ctx, knowledgeID); gerr == nil {
		k = fresh
	}
	if freshChunks, gerr := s.St.GetKnowledgeChunks(ctx, knowledgeID); gerr == nil && len(freshChunks) > 0 {
		chunks = freshChunks
	}
	if _, err := s.St.UpdateKnowledgeStatus(ctx, knowledgeID, "active"); err != nil {
		return err
	}
	k.Status = "active"
	if err := s.indexKnowledge(ctx, k, chunks); err != nil {
		return err
	}
	if err := s.publishWiki(ctx, k); err != nil {
		return err
	}
	s.gate.record(true, s.MVP.CircuitBreakerPct)
	if ticketID != "" {
		if _, _, err := s.St.DecideDecisionTicket(ctx, ticketID, "approved", actor, note); err != nil {
			return err
		}
	}
	return s.audit(ctx, actor, "knowledge_approve", "knowledge", knowledgeID, k.ACLPolicyID, "allow", note)
}
