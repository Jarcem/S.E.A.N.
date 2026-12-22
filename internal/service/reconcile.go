package service

import (
	"context"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// PromoteObservations finalizes observed knowledge whose observation window has
// elapsed: it becomes active, is indexed and written to the LLM-Wiki.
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

// ReconcileIndex is the periodic fallback that re-syncs LanceDB with the
// authoritative knowledge table. Indexing is idempotent (upsert by chunk id),
// so this is safe to run on an interval and repairs any drifted rows.
func (s *Service) ReconcileIndex(ctx context.Context) (int, error) {
	if s.Search == nil {
		return 0, nil
	}
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return 0, err
	}
	indexed := 0
	for _, k := range all {
		if k.Status != "active" {
			continue
		}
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
	_ = s.audit(ctx, "system", "index_reconcile", "knowledge", "", "", "allow", "")
	return indexed, nil
}
