package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// GraphEdgeCounts summarizes activation_edge rows grouped by type and source.
type GraphEdgeCounts struct {
	Total        int                       `json:"total"`
	ByType       map[string]int            `json:"by_type"`
	BySource     map[string]int            `json:"by_source"`
	ByTypeSource map[string]map[string]int `json:"by_type_source"`
}

// GraphDegreeStats describes undirected (distinct neighbour) and out-degree
// distributions over knowledge nodes.
type GraphDegreeStats struct {
	Distribution          map[string]int `json:"distribution"`
	OutDegreeDistribution map[string]int `json:"out_degree_distribution"`
	Max                   int            `json:"max"`
	MaxOut                int            `json:"max_out"`
	Average               float64        `json:"average"`
}

// GraphCapViolation is one knowledge node above an explicit-link cap.
type GraphCapViolation struct {
	KnowledgeID         string         `json:"knowledge_id"`
	ExplicitNeighbors   int            `json:"explicit_neighbors"`
	Cap                 int            `json:"cap"`
	ViolatedSourceCaps  map[string]int `json:"violated_source_caps,omitempty"`
	SourceExplicitCount map[string]int `json:"source_explicit_counts,omitempty"`
}

// ActivationGraphABPrecheck mirrors the SNN-V §4.3 pre-A/B checks that can be
// computed from graph health plus the 30-day search feedback summary.
type ActivationGraphABPrecheck struct {
	WindowDays                      int      `json:"window_days"`
	ActivationOnlyExposureRate      *float64 `json:"activation_only_exposure_rate"`
	ActivationOnlyExposureThreshold float64  `json:"activation_only_exposure_threshold"`
	ActivationOnlyExposedSearches   int      `json:"activation_only_exposed_searches"`
	ActivationOnlyEligibleSearches  int      `json:"activation_only_eligible_searches"`
	SearchesTotal                   int      `json:"searches_total"`
	SearchesWithFeedback            int      `json:"searches_with_feedback"`
	ActivationOnlyItems             int      `json:"activation_only_items"`
	ActivationOnlyAdopted           int      `json:"activation_only_adopted"`
	ActivationOnlyAdoptionRate      *float64 `json:"activation_only_adoption_rate"`
	NoiseRate                       *float64 `json:"noise_rate"`
	Ready                           bool     `json:"ready"`
	Warning                         string   `json:"warning"`
	Warnings                        []string `json:"warnings"`
}

// ActivationGraphHealth is the SNN-V2 graph health / A/B precheck report.
type ActivationGraphHealth struct {
	GeneratedAt                           string                    `json:"generated_at"`
	KnowledgeNodes                        int                       `json:"knowledge_nodes"`
	ActivationNodes                       int                       `json:"activation_nodes"`
	EdgeCounts                            GraphEdgeCounts           `json:"edge_counts"`
	EdgesTotal                            int                       `json:"edges_total"`
	EdgeCountsByType                      map[string]int            `json:"edge_counts_by_type"`
	EdgeCountsBySource                    map[string]int            `json:"edge_counts_by_source"`
	FeedbackEdgeCount                     int                       `json:"feedback_edge_count"`
	FeedbackEdgeRows                      int                       `json:"feedback_edge_rows"`
	FeedbackEdgeShare                     float64                   `json:"feedback_edge_share"`
	FeedbackPairCount                     int                       `json:"feedback_pair_count"`
	FeedbackPairShare                     float64                   `json:"feedback_pair_share"`
	IsolatedKnowledgeCount                int                       `json:"isolated_knowledge_count"`
	IsolatedKnowledge                     []string                  `json:"isolated_knowledge"`
	DegreeDistribution                    map[string]int            `json:"degree_distribution"`
	Degree                                GraphDegreeStats          `json:"degree"`
	EdgeScale                             float64                   `json:"edge_scale"`
	PropagatableKnowledgeCount            int                       `json:"propagatable_knowledge_count"`
	KnowledgeWithoutPropagatableEdgeCount int                       `json:"knowledge_without_propagatable_edge_count"`
	PropagatableKnowledgeShare            float64                   `json:"propagatable_knowledge_share"`
	ExplicitNeighborCap                   int                       `json:"explicit_neighbor_cap"`
	ExplicitNeighborCapViolations         int                       `json:"explicit_neighbor_cap_violations"`
	ExplicitNeighborCapViolationNodes     []GraphCapViolation       `json:"explicit_neighbor_cap_violation_nodes"`
	ExplicitSourceCapViolations           int                       `json:"explicit_source_cap_violations"`
	ExplicitSourceCapViolationNodes       []GraphCapViolation       `json:"explicit_source_cap_violation_nodes"`
	ABPrecheck                            ActivationGraphABPrecheck `json:"ab_precheck"`
	FeedbackLearning                      ActivationFeedbackConfig  `json:"feedback_learning"`
	PrunedExplicitLinks                   int                       `json:"pruned_explicit_links"`
	Ready                                 bool                      `json:"ready"`
	Warning                               string                    `json:"warning"`
	Warnings                              []string                  `json:"warnings"`
}

// ActivationGraphHealth builds the SNN-V2 graph health report and A/B precheck.
// Edge counts are activation_edge row counts (symmetric edges are two rows);
// feedback_edge_share is feedback_cooccur rows divided by all edge rows.
// Isolated knowledge means a knowledge node with no incident activation edge.
func (s *Service) ActivationGraphHealth(ctx context.Context) (ActivationGraphHealth, error) {
	now := time.Now().UTC()
	out := ActivationGraphHealth{
		GeneratedAt:                       now.Format(time.RFC3339),
		EdgeCounts:                        GraphEdgeCounts{ByType: map[string]int{}, BySource: map[string]int{}, ByTypeSource: map[string]map[string]int{}},
		EdgeCountsByType:                  map[string]int{},
		EdgeCountsBySource:                map[string]int{},
		IsolatedKnowledge:                 []string{},
		DegreeDistribution:                map[string]int{},
		Degree:                            GraphDegreeStats{Distribution: map[string]int{}, OutDegreeDistribution: map[string]int{}},
		ExplicitNeighborCap:               explicitNeighborCap,
		ExplicitNeighborCapViolationNodes: []GraphCapViolation{},
		ExplicitSourceCapViolationNodes:   []GraphCapViolation{},
		ABPrecheck:                        ActivationGraphABPrecheck{WindowDays: 30, ActivationOnlyExposureThreshold: 0.5, Warnings: []string{}},
		Warnings:                          []string{},
	}
	knowledge, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return out, err
	}
	activationNodes, err := s.St.CountActivationNodes(ctx)
	if err != nil {
		return out, err
	}
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return out, err
	}
	acfg, err := s.effectiveActivation(ctx, "", "")
	if err != nil {
		return out, err
	}
	fbCfg, err := s.LoadActivationFeedbackConfig(ctx)
	if err != nil {
		return out, err
	}
	out.ActivationNodes = activationNodes
	out.KnowledgeNodes = len(knowledge)
	out.EdgeScale = acfg.EdgeScale
	out.FeedbackLearning = fbCfg

	// Node sets and edge aggregation.
	knowledgeIDs := make([]string, 0, len(knowledge))
	knowledgeSet := make(map[string]bool, len(knowledge))
	for _, k := range knowledge {
		knowledgeIDs = append(knowledgeIDs, k.ID)
		knowledgeSet[k.ID] = true
	}
	sort.Strings(knowledgeIDs)
	incident := make(map[string]map[string]bool) // knowledge -> undirected neighbours
	propagatable := make(map[string]bool)        // knowledge with any incident edge weight > c
	outDegree := make(map[string]int)
	explicitOut := make(map[string][]domain.ActivationEdge)
	feedbackPairs := map[feedbackPair]bool{}
	allPairs := map[feedbackPair]bool{}
	for _, e := range edges {
		allPairs[newFeedbackPair(e.SrcID, e.DstID)] = true
		out.EdgeCounts.Total++
		out.EdgeCountsByType[e.EdgeType]++
		out.EdgeCountsBySource[e.Source]++
		if out.EdgeCounts.ByTypeSource[e.EdgeType] == nil {
			out.EdgeCounts.ByTypeSource[e.EdgeType] = map[string]int{}
		}
		out.EdgeCounts.ByTypeSource[e.EdgeType][e.Source]++
		if e.EdgeType == "explicit_link" {
			explicitOut[e.SrcID] = append(explicitOut[e.SrcID], e)
		}
		if e.EdgeType == "feedback_cooccur" {
			out.FeedbackEdgeRows++
			feedbackPairs[newFeedbackPair(e.SrcID, e.DstID)] = true
		}
		if knowledgeSet[e.SrcID] {
			outDegree[e.SrcID]++
			if incident[e.SrcID] == nil {
				incident[e.SrcID] = map[string]bool{}
			}
			incident[e.SrcID][e.DstID] = true
			if e.Weight > acfg.EdgeScale {
				propagatable[e.SrcID] = true
			}
		}
		if knowledgeSet[e.DstID] {
			if incident[e.DstID] == nil {
				incident[e.DstID] = map[string]bool{}
			}
			incident[e.DstID][e.SrcID] = true
			if e.Weight > acfg.EdgeScale {
				propagatable[e.DstID] = true
			}
		}
	}
	out.EdgesTotal = out.EdgeCounts.Total
	out.FeedbackEdgeCount = out.FeedbackEdgeRows
	out.FeedbackPairCount = len(feedbackPairs)
	if out.EdgeCounts.Total > 0 {
		out.FeedbackEdgeShare = float64(out.FeedbackEdgeRows) / float64(out.EdgeCounts.Total)
	}
	if len(allPairs) > 0 {
		out.FeedbackPairShare = float64(len(feedbackPairs)) / float64(len(allPairs))
	}

	// Degree distribution and isolated / propagatable knowledge.
	degreeSum := 0
	for _, id := range knowledgeIDs {
		deg := len(incident[id])
		out.DegreeDistribution[fmt.Sprintf("%d", deg)]++
		out.Degree.Distribution[fmt.Sprintf("%d", deg)]++
		out.Degree.OutDegreeDistribution[fmt.Sprintf("%d", outDegree[id])]++
		if deg > out.Degree.Max {
			out.Degree.Max = deg
		}
		if outDegree[id] > out.Degree.MaxOut {
			out.Degree.MaxOut = outDegree[id]
		}
		degreeSum += deg
		if deg == 0 {
			out.IsolatedKnowledge = append(out.IsolatedKnowledge, id)
		}
		if propagatable[id] {
			out.PropagatableKnowledgeCount++
		}
	}
	out.IsolatedKnowledgeCount = len(out.IsolatedKnowledge)
	out.KnowledgeWithoutPropagatableEdgeCount = len(knowledgeIDs) - out.PropagatableKnowledgeCount
	if len(knowledgeIDs) > 0 {
		out.Degree.Average = float64(degreeSum) / float64(len(knowledgeIDs))
		out.PropagatableKnowledgeShare = float64(out.PropagatableKnowledgeCount) / float64(len(knowledgeIDs))
	}

	// Explicit neighbour cap violations (total 20 and per-source caps). Our
	// write paths reconcile caps, so a non-zero value here indicates legacy or
	// externally written edges that need pruning.
	for _, id := range knowledgeIDs {
		outgoing := explicitOut[id]
		if len(outgoing) == 0 {
			continue
		}
		sourceCounts := map[string]int{}
		for _, e := range outgoing {
			sourceCounts[e.Source]++
		}
		if len(outgoing) > explicitNeighborCap {
			out.ExplicitNeighborCapViolations++
			out.ExplicitNeighborCapViolationNodes = append(out.ExplicitNeighborCapViolationNodes, GraphCapViolation{
				KnowledgeID: id, ExplicitNeighbors: len(outgoing), Cap: explicitNeighborCap, SourceExplicitCount: sourceCounts,
			})
		}
		violated := map[string]int{}
		for source, count := range sourceCounts {
			if cap := explicitSourceCap(source); cap > 0 && count > cap {
				violated[source] = count
			}
		}
		if len(violated) > 0 {
			out.ExplicitSourceCapViolations++
			out.ExplicitSourceCapViolationNodes = append(out.ExplicitSourceCapViolationNodes, GraphCapViolation{
				KnowledgeID: id, ExplicitNeighbors: len(outgoing), Cap: explicitNeighborCap, ViolatedSourceCaps: violated, SourceExplicitCount: sourceCounts,
			})
		}
	}

	// A/B precheck from the 30-day feedback summary.
	summary, err := s.SearchFeedbackSummary(ctx, out.ABPrecheck.WindowDays)
	if err != nil {
		return out, err
	}
	pre := &out.ABPrecheck
	pre.ActivationOnlyExposureRate = summary.ActivationOnlyExposureRate
	pre.ActivationOnlyExposedSearches = summary.ActivationOnlyExposedSearches
	pre.ActivationOnlyEligibleSearches = summary.ActivationOnlyEligibleSearches
	pre.SearchesTotal = summary.SearchesTotal
	pre.SearchesWithFeedback = summary.SearchesWithFeedback
	pre.ActivationOnlyItems = summary.ActivationOnlyItems
	pre.ActivationOnlyAdopted = summary.ActivationOnlyAdopted
	pre.ActivationOnlyAdoptionRate = summary.ActivationOnlyAdoptionRate
	pre.NoiseRate = summary.NoiseRate
	exposureOK := false
	if pre.ActivationOnlyEligibleSearches == 0 || pre.ActivationOnlyExposureRate == nil {
		pre.Warnings = append(pre.Warnings, "insufficient_data: no activation-enabled search with results in the 30-day window; activation_only_exposure_rate is null")
	} else if *pre.ActivationOnlyExposureRate < pre.ActivationOnlyExposureThreshold {
		pre.Warnings = append(pre.Warnings, fmt.Sprintf("activation_only_exposure_rate %.3f is below the %.2f A/B precheck threshold; add edges or revisit R-01 before running A/B", *pre.ActivationOnlyExposureRate, pre.ActivationOnlyExposureThreshold))
	} else {
		exposureOK = true
	}

	// Graph-level warnings (informational; cap violations block ready).
	if out.ExplicitNeighborCapViolations > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d knowledge nodes exceed the explicit neighbor cap of %d", out.ExplicitNeighborCapViolations, explicitNeighborCap))
	}
	if out.ExplicitSourceCapViolations > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d knowledge nodes exceed a per-source explicit cap", out.ExplicitSourceCapViolations))
	}
	if out.IsolatedKnowledgeCount > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d knowledge nodes are isolated (no activation edges)", out.IsolatedKnowledgeCount))
	}
	if out.EdgeCounts.Total == 0 {
		out.Warnings = append(out.Warnings, "activation graph has no edges")
	}
	pre.Ready = exposureOK && out.ExplicitNeighborCapViolations == 0 && out.ExplicitSourceCapViolations == 0
	out.Ready = pre.Ready
	out.Warnings = append(out.Warnings, pre.Warnings...)
	pre.Warning = ""
	if len(pre.Warnings) > 0 {
		pre.Warning = pre.Warnings[0]
	}
	if len(out.Warnings) > 0 {
		out.Warning = out.Warnings[0]
	}
	return out, nil
}
