package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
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
	if err := s.St.UpdateKnowledge(ctx, k, actor); err != nil {
		return domain.Knowledge{}, err
	}
	// Re-embed the first chunk so retrieval reflects the corrected text.
	if len(chunks) > 0 {
		vec64 := s.Embedder.Embed(k.Summary)
		vec := make([]float32, len(vec64))
		for i := range vec64 {
			vec[i] = float32(vec64[i])
		}
		chunks[0].Content = k.Summary
		chunks[0].ContentHash = sha256Hex([]byte(k.Summary))
		chunks[0].Embedding = vec
		if err := s.St.UpdateKnowledgeChunk(ctx, chunks[0]); err != nil {
			return domain.Knowledge{}, err
		}
		if k.Status == "active" {
			if err := s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{chunks[0]}); err != nil {
				return domain.Knowledge{}, err
			}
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
// on approval, and resolves its open decision ticket when one is supplied.
func (s *Service) DecideKnowledge(ctx context.Context, knowledgeID, ticketID, decision, actor, note string) error {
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
	target := "active"
	if decision == "reject" {
		target = "rejected"
	}
	if _, err := s.St.UpdateKnowledgeStatus(ctx, knowledgeID, target); err != nil {
		return err
	}
	if decision == "approve" {
		k.Status = "active"
		if err := s.indexKnowledge(ctx, k, chunks); err != nil {
			return err
		}
		if err := s.publishWiki(ctx, k); err != nil {
			return err
		}
		s.gate.record(true, s.MVP.CircuitBreakerPct)
	}
	if ticketID != "" {
		if _, _, err := s.St.DecideDecisionTicket(ctx, ticketID, decision+"d", actor, note); err != nil {
			return err
		}
	}
	return s.audit(ctx, actor, "knowledge_"+decision, "knowledge", knowledgeID, k.ACLPolicyID, "allow", note)
}
