package service

import (
	"context"

	"github.com/Jarcem/S.E.A.N/internal/backend"
)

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
