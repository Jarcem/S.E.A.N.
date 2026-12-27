package service

import (
	"context"
	"errors"
	"sort"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type activationSeed = activation.Seed

type activationEdgePair struct{ Src, Dst string }

// buildActivationGraph converts persisted edges into the in-memory adjacency
// list. Per SNN-V decision D5, implicit_cooccur and feedback_cooccur edges for
// the same ordered pair are merged into ONE edge carrying the larger weight
// (ties deterministically prefer feedback_cooccur so the result does not
// depend on input order). explicit_link edges are unaffected and remain their
// own parallel edges. Merge happens before BuildAdjacency, so propagation sees
// exactly one implicit/feedback edge per ordered pair instead of double
// counting correlated evidence.
func buildActivationGraph(edges []domain.ActivationEdge) activation.Graph {
	merged := make(map[activationEdgePair]domain.ActivationEdge)
	rest := make([]domain.ActivationEdge, 0, len(edges))
	for _, e := range edges {
		if e.EdgeType != "implicit_cooccur" && e.EdgeType != "feedback_cooccur" {
			rest = append(rest, e)
			continue
		}
		key := activationEdgePair{Src: e.SrcID, Dst: e.DstID}
		cur, ok := merged[key]
		if !ok || e.Weight > cur.Weight || (e.Weight == cur.Weight && e.EdgeType == "feedback_cooccur" && cur.EdgeType != "feedback_cooccur") {
			merged[key] = e
		}
	}
	we := make([]activation.WeightedEdge, 0, len(rest)+len(merged))
	for _, e := range rest {
		we = append(we, activation.WeightedEdge{From: e.SrcID, To: e.DstID, Weight: e.Weight, Type: e.EdgeType})
	}
	keys := make([]activationEdgePair, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Src != keys[j].Src {
			return keys[i].Src < keys[j].Src
		}
		return keys[i].Dst < keys[j].Dst
	})
	for _, k := range keys {
		e := merged[k]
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
