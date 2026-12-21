package service

import (
	"context"
	"errors"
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
	}
	if ticketID != "" {
		if _, _, err := s.St.DecideDecisionTicket(ctx, ticketID, decision+"d", actor, note); err != nil {
			return err
		}
	}
	return s.audit(ctx, actor, "knowledge_"+decision, "knowledge", knowledgeID, k.ACLPolicyID, "allow", note)
}
