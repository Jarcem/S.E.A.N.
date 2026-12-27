package service

import (
	"context"
	"math"

	"github.com/Jarcem/S.E.A.N/internal/search"
)

// activationRelatedness computes an SNN vector-weight relatedness score between a
// candidate embedding and the knowledge items of one knowledge_domain. It combines
// cosine similarity (vector) with each item's inbound activation edge weight (SNN).
// The result is clamped to [0,1]. This is the first implementation behind the
// snn_relatedness_enabled config; offline validation gates enabling it in ranking.
func (s *Service) activationRelatedness(ctx context.Context, candidateVec []float64, aclID, knowledgeDomain string) (float64, error) {
	if len(candidateVec) == 0 {
		return 0, nil
	}
	rows, err := s.St.ListSearchableChunks(ctx, []string{aclID}, "", knowledgeDomain, "")
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return 0, err
	}
	inDegree := map[string]float64{}
	for _, e := range edges {
		inDegree[e.DstID] += e.Weight
	}
	total := 0.0
	count := 0
	for _, r := range rows {
		if len(r.Chunk.Embedding) == 0 || len(r.Chunk.Embedding) != len(candidateVec) {
			continue
		}
		ov := make([]float64, len(r.Chunk.Embedding))
		for i, f := range r.Chunk.Embedding {
			ov[i] = float64(f)
		}
		sim := search.CosineSimilarity(candidateVec, ov)
		total += sim * (1 + inDegree[r.Knowledge.ID])
		count++
	}
	if count == 0 {
		return 0, nil
	}
	score := total / float64(count)
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 {
		return 0, nil
	}
	if score > 1 {
		score = 1
	}
	return score, nil
}
