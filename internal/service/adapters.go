package service

import (
	"context"
	"errors"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type activationSeed = activation.Seed

func buildActivationGraph(edges []domain.ActivationEdge) activation.Graph {
	we := make([]activation.WeightedEdge, 0, len(edges))
	for _, e := range edges {
		we = append(we, activation.WeightedEdge{From: e.SrcID, To: e.DstID, Weight: e.Weight, Type: e.EdgeType})
	}
	return activation.BuildAdjacency(we)
}

func propagateActivation(g activation.Graph, seeds []activation.Seed, p activation.Params, allowed func(string) bool) []activation.LitNode {
	return activation.Propagate(g, seeds, p, allowed)
}

func activationParams(c domain.ActivationConfig) activation.Params {
	return activation.Params{Alpha: c.Alpha, MaxHops: c.MaxHops, Threshold: c.Threshold, EdgeScale: c.EdgeScale}
}

func (s *Service) effectiveActivation(ctx context.Context, projectID, domainName string) (domain.ActivationConfig, error) {
	// Priority: knowledge_domain > project > global, as specified by the design.
	type pair struct{ kind, id string }
	candidates := []pair{}
	if domainName != "" {
		candidates = append(candidates, pair{"knowledge_domain", domainName})
	}
	if projectID != "" {
		candidates = append(candidates, pair{"project", projectID})
	}
	candidates = append(candidates, pair{"global", "global"})
	for _, c := range candidates {
		cfg, err := s.St.GetActivationConfig(ctx, c.kind, c.id)
		if err == nil {
			return cfg, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return domain.ActivationConfig{}, err
		}
	}
	return s.St.EnsureActivationConfig(ctx, "global", "global")
}
