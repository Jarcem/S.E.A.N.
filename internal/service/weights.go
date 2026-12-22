package service

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// ActivationWeightsExport is the portable activation weight snapshot used by
// the admin import/export API (R-12).
type ActivationWeightsExport struct {
	SchemaVersion int                     `json:"schema_version"`
	WeightVersion int                     `json:"weight_version"`
	ExportedAt    string                  `json:"exported_at"`
	Edges         []domain.ActivationEdge `json:"edges"`
}

func (s *Service) ExportActivationWeights(ctx context.Context) (ActivationWeightsExport, error) {
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return ActivationWeightsExport{}, err
	}
	return ActivationWeightsExport{SchemaVersion: 1, WeightVersion: s.activationWeightVersion(ctx), ExportedAt: domain.Now(), Edges: edges}, nil
}

func (s *Service) ImportActivationWeights(ctx context.Context, in ActivationWeightsExport, actor string) (ActivationWeightsExport, error) {
	if in.SchemaVersion != 1 {
		return in, fmt.Errorf("unsupported schema_version %d", in.SchemaVersion)
	}
	for i, e := range in.Edges {
		if strings.TrimSpace(e.EdgeType) == "" {
			return in, fmt.Errorf("edges[%d].edge_type is required", i)
		}
		if e.SrcID == e.DstID {
			return in, fmt.Errorf("edges[%d] src_id == dst_id", i)
		}
		if math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) || e.Weight < 0 || e.Weight > 1 {
			return in, fmt.Errorf("edges[%d].weight must be in [0,1]", i)
		}
	}
	for _, e := range in.Edges {
		if err := s.St.UpsertActivationEdge(ctx, e); err != nil {
			return in, err
		}
	}
	s.invalidateActivation()
	_ = s.audit(ctx, actor, "activation_weights_import", "activation", "weights", "", "allow", fmt.Sprintf("edges=%d", len(in.Edges)))
	return s.ExportActivationWeights(ctx)
}
