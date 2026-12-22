package activation

import (
	"math"
	"sort"
)

// Seed is an initial activation injected into the graph (design §5.1).
// The design fixes seed activation at 1.0; Activation is an optional
// extension. Zero, negative or NaN Activation means the default 1.0, and
// values above 1 are clamped to 1.
type Seed struct {
	ID         string
	Activation float64
}

// LitNode is a node whose final activation exceeds Params.Threshold.
type LitNode struct {
	ID         string
	Activation float64
	// Hop is the first hop at which the node received activation; seeds
	// have Hop 0. It is the index of the propagation round (1-based) in
	// which the node first became active, not a shortest-path guarantee
	// computed independently of the sequential propagation.
	Hop int
}

// PathStep records one accepted propagation contribution for trace output.
type PathStep struct {
	From             string  `json:"from"`
	To               string  `json:"to"`
	EdgeType         string  `json:"edge_type,omitempty"`
	Weight           float64 `json:"weight"`
	NormalizedWeight float64 `json:"normalized_weight"`
	Before           float64 `json:"before"`
	After            float64 `json:"after"`
	Hop              int     `json:"hop"`
}

// Propagate runs the §5.6 spreading-activation algorithm on the graph and
// returns every node whose activation is strictly greater than
// params.Threshold, ordered by activation (descending), then hop (ascending)
// and ID (ascending) for deterministic output.
//
// Seeds are injected with a_i = 1.0 (or the optional Seed.Activation).
// Edge weights are normalized with w' = max(0, (w-c)/(1-c)); an edge whose
// normalized weight is zero contributes nothing. Each hop a node u that has
// not propagated yet contributes a_u * w' * alpha to neighbour v, capped at
// 1.0, and only while a_u > a_v (the monotonic-decreasing guard that stops
// cycles from amplifying activation). Nodes denied by allowed are neither
// seeded, traversed, nor returned. A nil allowed predicate permits all nodes.
//
// The frontier of each hop is processed deterministically in descending
// activation order (ties broken by node ID), so the result never depends on
// Go map iteration order. Invalid params make Propagate return nil; callers
// that need the error should use PropagateChecked.
func (g Graph) Propagate(seeds []Seed, params Params, allowed func(id string) bool) []LitNode {
	lit, _ := g.PropagateChecked(seeds, params, allowed)
	return lit
}

// Propagate is the package-level form of Graph.Propagate.
func Propagate(g Graph, seeds []Seed, params Params, allowed func(id string) bool) []LitNode {
	return g.Propagate(seeds, params, allowed)
}

// PropagateChecked is Graph.Propagate with parameter validation errors
// reported to the caller. On an invalid Params it returns (nil, err) where
// errors.Is(err, ErrInvalidParams) is true.
func (g Graph) PropagateChecked(seeds []Seed, params Params, allowed func(id string) bool) ([]LitNode, error) {
	lit, _, err := g.PropagateWithTrace(seeds, params, allowed, false)
	return lit, err
}

// PropagateWithTrace runs the same algorithm as Propagate but optionally
// collects the accepted propagation path for the activation trace.
func (g Graph) PropagateWithTrace(seeds []Seed, params Params, allowed func(id string) bool, record bool) ([]LitNode, []PathStep, error) {
	if err := params.Validate(); err != nil {
		return nil, nil, err
	}

	// Memoize the permission predicate so one node gets one stable answer
	// across seed injection, neighbour checks and final filtering.
	permitCache := make(map[string]bool)
	permit := func(id string) bool {
		if allowed == nil {
			return true
		}
		ok, seen := permitCache[id]
		if !seen {
			ok = allowed(id)
			permitCache[id] = ok
		}
		return ok
	}

	activation := make(map[string]float64)
	firstHop := make(map[string]int)
	for _, seed := range seeds {
		if seed.ID == "" || !permit(seed.ID) {
			continue
		}
		init := seed.Activation
		if math.IsNaN(init) || init <= 0 {
			init = 1.0
		} else if init > 1 {
			init = 1.0
		}
		if init > activation[seed.ID] {
			activation[seed.ID] = init
			if _, ok := firstHop[seed.ID]; !ok {
				firstHop[seed.ID] = 0
			}
		}
	}

	if len(activation) == 0 {
		return []LitNode{}, nil, nil
	}

	var path []PathStep
	propagated := make(map[string]struct{}, len(activation))
	for hop := 1; hop <= params.MaxHops; hop++ {
		// Snapshot the frontier for this hop: every active, not-yet-
		// propagated, permitted node.
		current := make([]string, 0, len(activation))
		for id, value := range activation {
			if value <= 0 {
				continue
			}
			if _, done := propagated[id]; done {
				continue
			}
			if !permit(id) {
				continue
			}
			current = append(current, id)
		}
		if len(current) == 0 {
			break
		}
		sort.Slice(current, func(i, j int) bool {
			ai, aj := activation[current[i]], activation[current[j]]
			if ai != aj {
				return ai > aj
			}
			return current[i] < current[j]
		})

		for _, u := range current {
			au := activation[u]
			for _, edge := range g[u] {
				v := edge.To
				if v == "" || !permit(v) {
					continue
				}
				// Monotonic decreasing guard (§5.6): only a strictly more
				// activated source can contribute to the target.
				if !(au > activation[v]) {
					continue
				}
				w := NormalizeWeight(edge.Weight, params.EdgeScale)
				if w <= 0 {
					continue
				}
				before := activation[v]
				next := before + au*w*params.Alpha
				if next > 1 {
					next = 1
				}
				if next > before {
					if before == 0 {
						firstHop[v] = hop
					}
					activation[v] = next
					if record {
						path = append(path, PathStep{From: u, To: v, EdgeType: edge.Type, Weight: edge.Weight, NormalizedWeight: w, Before: before, After: next, Hop: hop})
					}
				}
			}
			propagated[u] = struct{}{}
		}
	}

	lit := make([]LitNode, 0, len(activation))
	for id, value := range activation {
		if value > params.Threshold {
			lit = append(lit, LitNode{ID: id, Activation: value, Hop: firstHop[id]})
		}
	}
	sort.Slice(lit, func(i, j int) bool {
		if lit[i].Activation != lit[j].Activation {
			return lit[i].Activation > lit[j].Activation
		}
		if lit[i].Hop != lit[j].Hop {
			return lit[i].Hop < lit[j].Hop
		}
		return lit[i].ID < lit[j].ID
	})
	return lit, path, nil
}

// PropagateChecked is the package-level form of Graph.PropagateChecked.
func PropagateChecked(g Graph, seeds []Seed, params Params, allowed func(id string) bool) ([]LitNode, error) {
	return g.PropagateChecked(seeds, params, allowed)
}
