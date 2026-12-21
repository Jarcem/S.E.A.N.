package activation

// Edge is a single outgoing weighted, directed edge in an adjacency list.
// Type is optional metadata mirroring activation_edge.edge_type
// (explicit_link / implicit_cooccur); propagation uses Weight only.
type Edge struct {
	To     string  `json:"to"`
	Weight float64 `json:"weight"`
	Type   string  `json:"type,omitempty"`
}

// WeightedEdge is a flat directed edge used to build or update a Graph.
type WeightedEdge struct {
	From   string  `json:"from"`
	To     string  `json:"to"`
	Weight float64 `json:"weight"`
	Type   string  `json:"type,omitempty"`
}

// Graph is the in-memory weighted directed adjacency list from design §5:
// node ID -> outgoing edges. A nil Graph is an empty graph for reads;
// mutating helpers are no-ops on a nil map.
type Graph map[string][]Edge

// NewGraph returns an empty, non-nil Graph.
func NewGraph() Graph {
	return make(Graph)
}

// BuildAdjacency converts a flat edge list into an adjacency list.
// Duplicate edges with the same (From, To, Type) are upserted (last wins).
// Both endpoints are registered as node keys, even when they have no
// outgoing edges.
func BuildAdjacency(edges []WeightedEdge) Graph {
	g := make(Graph, len(edges)*2)
	for _, e := range edges {
		g.UpsertTypedEdge(e.From, e.To, e.Type, e.Weight)
	}
	return g
}

// UpsertEdge inserts or replaces the untyped (Type == "") edge from -> to.
// It is the convenience form of UpsertTypedEdge for callers that do not
// track edge types in memory.
func (g Graph) UpsertEdge(from, to string, weight float64) {
	g.UpsertTypedEdge(from, to, "", weight)
}

// UpsertTypedEdge inserts a new weighted edge or replaces the Weight of an
// existing edge with the same (from, to, edgeType) identity. Distinct edge
// types between the same pair are kept as parallel edges, mirroring the
// (src_id, dst_id, edge_type) uniqueness constraint of activation_edge.
//
// Both endpoints are added as node keys. Mutating a nil Graph is a no-op.
func (g Graph) UpsertTypedEdge(from, to, edgeType string, weight float64) {
	if g == nil {
		return
	}
	if _, ok := g[from]; !ok {
		g[from] = nil
	}
	if _, ok := g[to]; !ok {
		g[to] = nil
	}
	edges := g[from]
	for i := range edges {
		if edges[i].To == to && edges[i].Type == edgeType {
			edges[i].Weight = weight
			return
		}
	}
	g[from] = append(edges, Edge{To: to, Weight: weight, Type: edgeType})
}

// Upsert applies a flat WeightedEdge using the same (From, To, Type)
// identity rules as UpsertTypedEdge.
func (g Graph) Upsert(edge WeightedEdge) {
	g.UpsertTypedEdge(edge.From, edge.To, edge.Type, edge.Weight)
}
