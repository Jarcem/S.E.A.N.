package service

import (
	"context"
	"fmt"
	"math"
	"strings"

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

// snnRelatednessMetric is the raw SNN relatedness score histogram. The HTTP
// metrics registry prefixes it with "sean_" (sean_snn_relatedness_score).
const snnRelatednessMetric = "snn_relatedness_score"

// taxonomyRelatedness is the weighted relatedness context passed to taxonomy
// classification: the raw SNN score, the configured weighted score, the weight
// and the activation weight version that produced the score.
type taxonomyRelatedness struct {
	Raw      float64
	Weighted float64
	Weight   float64
	Version  int
}

// computeTaxonomyRelatedness computes the SNN relatedness score when
// snn_relatedness_enabled is set, applies snn_relatedness_weight and records
// the raw score in sean_snn_relatedness_score. Weight 0 therefore sends a zero
// weighted score to the classifier while still allowing observability of the
// computed raw score. Disabled or failed computation yields zeros and no
// histogram observation.
func (s *Service) computeTaxonomyRelatedness(ctx context.Context, cfg TaxonomyReplanConfig, candidateVec []float64, aclID, knowledgeDomain string) taxonomyRelatedness {
	rel := taxonomyRelatedness{Weight: cfg.SNNRelatednessWeight, Version: s.activationWeightVersion(ctx)}
	if !cfg.SNNRelatednessEnabled || len(candidateVec) == 0 {
		return rel
	}
	raw, err := s.activationRelatedness(ctx, candidateVec, aclID, knowledgeDomain)
	if err != nil {
		return rel
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < 0 {
		raw = 0
	}
	if raw > 1 {
		raw = 1
	}
	rel.Raw = raw
	rel.Weighted = raw * rel.Weight
	if s.Metrics != nil {
		s.Metrics.ObserveHistogram(snnRelatednessMetric, map[string]string{}, raw)
	}
	return rel
}

// relatednessAnnotation formats the weight/raw/weighted/version audit trail
// recorded in classification reasons and audits.
func relatednessAnnotation(rel taxonomyRelatedness) string {
	return fmt.Sprintf("snn_relatedness raw=%.4f weighted=%.4f weight=%.4f version=%d", rel.Raw, rel.Weighted, rel.Weight, rel.Version)
}

// withRelatednessAnnotation appends the relatedness audit trail to a
// classification reason without dropping the LLM's own reason text.
func withRelatednessAnnotation(reason string, rel taxonomyRelatedness) string {
	reason = strings.TrimSpace(reason)
	note := relatednessAnnotation(rel)
	if reason == "" {
		return note
	}
	return reason + " | " + note
}
