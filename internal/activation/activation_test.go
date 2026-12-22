package activation_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/activation"
)

func litByID(nodes []activation.LitNode) map[string]activation.LitNode {
	m := make(map[string]activation.LitNode, len(nodes))
	for _, n := range nodes {
		m[n.ID] = n
	}
	return m
}

func litIDs(nodes []activation.LitNode) []string {
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	return ids
}

func assertIDs(t *testing.T, nodes []activation.LitNode, want ...string) {
	t.Helper()
	got := litIDs(nodes)
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lit node IDs = %v, want %v", got, want)
	}
}

func assertClose(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

// chainGraph builds a directed chain ids[0] -> ids[1] -> ... with the given weight.
func chainGraph(weight float64, ids ...string) activation.Graph {
	g := activation.NewGraph()
	for i := 0; i+1 < len(ids); i++ {
		g.UpsertEdge(ids[i], ids[i+1], weight)
	}
	return g
}

func TestDefaultParams(t *testing.T) {
	p := activation.DefaultParams()
	if p.Alpha != 0.6 {
		t.Errorf("default alpha = %v, want 0.6", p.Alpha)
	}
	if p.MaxHops != 4 {
		t.Errorf("default max hops = %v, want 4", p.MaxHops)
	}
	if p.Threshold != 0.35 {
		t.Errorf("default threshold = %v, want 0.35", p.Threshold)
	}
	if p.EdgeScale != 0.4 {
		t.Errorf("default edge scale = %v, want 0.4", p.EdgeScale)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("DefaultParams().Validate() = %v, want nil", err)
	}
}

func TestDefaultParamsSingleHopReachable(t *testing.T) {
	p := activation.DefaultParams()
	if !p.SingleHopReachable() {
		t.Fatalf("default params must be single-hop reachable: threshold=%v limit=%v", p.Threshold, p.Alpha*activation.NormalizeWeight(activation.DefaultExplicitWeight, p.EdgeScale))
	}
	if p.ReachabilityWarning() != "" {
		t.Fatalf("default params warning = %q, want empty", p.ReachabilityWarning())
	}
	if activation.DefaultThreshold >= activation.DefaultAlpha*activation.NormalizeWeight(activation.DefaultExplicitWeight, activation.DefaultEdgeScale) {
		t.Fatal("invariant violated: DefaultThreshold must be < DefaultAlpha*NormalizeWeight(0.8, DefaultEdgeScale)")
	}
}

func TestReachabilityWarning(t *testing.T) {
	if w := (activation.Params{Alpha: 0.6, Threshold: 0.6, EdgeScale: 0.4}).ReachabilityWarning(); w == "" {
		t.Fatal("threshold >= alpha should warn")
	}
	if w := (activation.Params{Alpha: 0.6, Threshold: 0.5, EdgeScale: 0.4}).ReachabilityWarning(); w == "" {
		t.Fatal("threshold 0.5 should warn (single 0.8 edge contributes 0.40)")
	}
	if w := (activation.Params{Alpha: 0.6, Threshold: 0.35, EdgeScale: 0.4}).ReachabilityWarning(); w != "" {
		t.Fatalf("threshold 0.35 should not warn, got %q", w)
	}
}

func TestParamsValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*activation.Params)
		wantErr bool
	}{
		{name: "defaults"},
		{name: "alpha at upper bound", mutate: func(p *activation.Params) { p.Alpha = 1 }},
		{name: "alpha tiny", mutate: func(p *activation.Params) { p.Alpha = 1e-9 }},
		{name: "hops min", mutate: func(p *activation.Params) { p.MaxHops = 1 }},
		{name: "hops max", mutate: func(p *activation.Params) { p.MaxHops = 6 }},
		{name: "threshold upper bound", mutate: func(p *activation.Params) { p.Threshold = 1 }},
		{name: "edge scale zero", mutate: func(p *activation.Params) { p.EdgeScale = 0 }},
		{name: "alpha zero", mutate: func(p *activation.Params) { p.Alpha = 0 }, wantErr: true},
		{name: "alpha negative", mutate: func(p *activation.Params) { p.Alpha = -0.1 }, wantErr: true},
		{name: "alpha above one", mutate: func(p *activation.Params) { p.Alpha = 1.0001 }, wantErr: true},
		{name: "alpha NaN", mutate: func(p *activation.Params) { p.Alpha = math.NaN() }, wantErr: true},
		{name: "alpha Inf", mutate: func(p *activation.Params) { p.Alpha = math.Inf(1) }, wantErr: true},
		{name: "hops zero", mutate: func(p *activation.Params) { p.MaxHops = 0 }, wantErr: true},
		{name: "hops negative", mutate: func(p *activation.Params) { p.MaxHops = -1 }, wantErr: true},
		{name: "hops above six", mutate: func(p *activation.Params) { p.MaxHops = 7 }, wantErr: true},
		{name: "threshold zero", mutate: func(p *activation.Params) { p.Threshold = 0 }, wantErr: true},
		{name: "threshold negative", mutate: func(p *activation.Params) { p.Threshold = -0.2 }, wantErr: true},
		{name: "threshold above one", mutate: func(p *activation.Params) { p.Threshold = 1.01 }, wantErr: true},
		{name: "threshold NaN", mutate: func(p *activation.Params) { p.Threshold = math.NaN() }, wantErr: true},
		{name: "edge scale negative", mutate: func(p *activation.Params) { p.EdgeScale = -0.01 }, wantErr: true},
		{name: "edge scale one", mutate: func(p *activation.Params) { p.EdgeScale = 1 }, wantErr: true},
		{name: "edge scale above one", mutate: func(p *activation.Params) { p.EdgeScale = 1.5 }, wantErr: true},
		{name: "edge scale NaN", mutate: func(p *activation.Params) { p.EdgeScale = math.NaN() }, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := activation.DefaultParams()
			if tc.mutate != nil {
				tc.mutate(&p)
			}
			err := p.Validate()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, activation.ErrInvalidParams) {
					t.Fatalf("Validate() error = %v, want errors.Is ErrInvalidParams", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}

	if err := (activation.Params{}).Validate(); !errors.Is(err, activation.ErrInvalidParams) {
		t.Fatalf("zero Params Validate() = %v, want ErrInvalidParams", err)
	}
}

func TestNormalizeWeight(t *testing.T) {
	tests := []struct {
		weight, edgeScale, want float64
	}{
		{0.2, 0.4, 0},
		{0.4, 0.4, 0},
		{0.0, 0.4, 0},
		{-0.3, 0.4, 0},
		{0.6, 0.4, 1.0 / 3.0},
		{0.8, 0.4, 2.0 / 3.0},
		{0.7, 0.0, 0.7},
		{0.9, 0.8, 0.5},
		{1.0, 0.4, 1.0},
		{0.5, 0.0, 0.5},
		{0.5, 1.0, 0},
		{0.5, -0.1, 0},
		{math.NaN(), 0.4, 0},
		{0.5, math.NaN(), 0},
	}
	for _, tc := range tests {
		got := activation.NormalizeWeight(tc.weight, tc.edgeScale)
		if math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("NormalizeWeight(%v, %v) = %v, want %v", tc.weight, tc.edgeScale, got, tc.want)
		}
	}
}

func TestPropagateNormalizationSingleHop(t *testing.T) {
	g := activation.NewGraph()
	g.UpsertEdge("A", "B", 0.8) // w' = (0.8-0.4)/0.6 = 2/3
	g.UpsertEdge("A", "C", 0.6) // w' = 1/3
	g.UpsertEdge("A", "D", 0.4) // w = c -> 0, does not propagate
	g.UpsertEdge("A", "E", 0.2) // below c -> 0, does not propagate
	g.UpsertEdge("A", "G", 1.0) // w' = 1
	params := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.01, EdgeScale: 0.4}
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "G", "B", "C")
	m := litByID(nodes)
	assertClose(t, "A", m["A"].Activation, 1)
	assertClose(t, "G", m["G"].Activation, 1)
	assertClose(t, "B", m["B"].Activation, 2.0/3.0)
	assertClose(t, "C", m["C"].Activation, 1.0/3.0)
	if _, ok := m["D"]; ok {
		t.Errorf("edge with weight equal to edge scale must not propagate: D=%v", m["D"])
	}
	if _, ok := m["E"]; ok {
		t.Errorf("edge below edge scale must not propagate: E=%v", m["E"])
	}
	if m["A"].Hop != 0 || m["B"].Hop != 1 || m["C"].Hop != 1 || m["G"].Hop != 1 {
		t.Errorf("unexpected hops: %+v", m)
	}
}

func TestPropagateWithTraceRecordsAcceptedPath(t *testing.T) {
	g := activation.NewGraph()
	g.UpsertTypedEdge("a", "b", "explicit_link", 0.8)
	p := activation.Params{Alpha: 1.0, MaxHops: 2, Threshold: 0.1, EdgeScale: 0.4}
	lit, path, err := g.PropagateWithTrace([]activation.Seed{{ID: "a"}}, p, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(lit) != 2 { // a (seed) and b (activated)
		t.Fatalf("lit = %+v", lit)
	}
	if len(path) != 1 || path[0].From != "a" || path[0].To != "b" || path[0].EdgeType != "explicit_link" || path[0].After <= 0 {
		t.Fatalf("path = %+v", path)
	}
	// Without trace recording the same propagation still works.
	lit2, _, err := g.PropagateWithTrace([]activation.Seed{{ID: "a"}}, p, nil, false)
	if err != nil || len(lit2) != len(lit) {
		t.Fatalf("untraced propagate = %+v, %v", lit2, err)
	}
}

func TestPropagateThresholdIsStrictGreaterThan(t *testing.T) {
	g := chainGraph(1.0, "A", "B")
	// Alpha 0.6, weight 1.0 -> B == 0.6 exactly; threshold is strict > so B
	// must not be lit while the seed A (1.0) is.
	params := activation.Params{Alpha: 0.6, MaxHops: 1, Threshold: 0.6, EdgeScale: 0.4}
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A")
	assertClose(t, "A", nodes[0].Activation, 1.0)

	// Threshold 1 is legal, but no node has activation strictly above 1.
	params.Threshold = 1.0
	if got := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil); len(got) != 0 {
		t.Fatalf("threshold=1 should light nothing (strict >), got %+v", got)
	}

	// Just below the threshold: the 0.6 node is lit.
	params.Threshold = 0.5999
	nodes = g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B")
	assertClose(t, "B", nodes[1].Activation, 0.6)

	// With alpha 1 and weight 1 both seed and neighbour reach 1.0 and are lit
	// for any threshold below 1.
	params = activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.999, EdgeScale: 0}
	nodes = g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B")
}

func TestPropagateMultiHop(t *testing.T) {
	g := chainGraph(1.0, "A", "B", "C", "D", "E", "F", "G")
	params := activation.Params{Alpha: 0.5, MaxHops: 4, Threshold: 0.01, EdgeScale: 0}
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B", "C", "D", "E")
	m := litByID(nodes)
	for id, want := range map[string]float64{"A": 1, "B": 0.5, "C": 0.25, "D": 0.125, "E": 0.0625} {
		assertClose(t, id, m[id].Activation, want)
	}
	for id, want := range map[string]int{"A": 0, "B": 1, "C": 2, "D": 3, "E": 4} {
		if m[id].Hop != want {
			t.Errorf("%s hop = %d, want %d", id, m[id].Hop, want)
		}
	}
	if _, ok := m["F"]; ok {
		t.Errorf("hop 5 node F must not be reached with MaxHops=4")
	}

	// MaxHops=6 is the legal upper bound and reaches F (hop 5) and G (hop 6).
	params.MaxHops = 6
	nodes = g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B", "C", "D", "E", "F", "G")
	m = litByID(nodes)
	assertClose(t, "F", m["F"].Activation, 0.03125)
	assertClose(t, "G", m["G"].Activation, 0.015625)
	if m["F"].Hop != 5 || m["G"].Hop != 6 {
		t.Errorf("F/G hops = %d/%d, want 5/6", m["F"].Hop, m["G"].Hop)
	}

	// A higher threshold keeps only the nodes above it: 4-hop activation is
	// 0.0625, far below the default threshold, while 1..3 hops pass.
	params.Threshold = 0.1
	nodes = g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B", "C", "D")
}

func TestPropagateCycleDoesNotAmplify(t *testing.T) {
	g := activation.NewGraph()
	g.UpsertEdge("A", "B", 0.9)
	g.UpsertEdge("B", "A", 0.9)
	g.UpsertEdge("B", "C", 0.9)
	g.UpsertEdge("C", "B", 0.9)
	g.UpsertEdge("A", "A", 1.0) // self-loop must never re-add activation

	params := activation.Params{Alpha: 0.6, MaxHops: 6, Threshold: 0.01, EdgeScale: 0}
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B", "C")
	m := litByID(nodes)
	assertClose(t, "A", m["A"].Activation, 1.0)
	assertClose(t, "B", m["B"].Activation, 0.54)
	assertClose(t, "C", m["C"].Activation, 0.2916)
	if m["A"].Hop != 0 || m["B"].Hop != 1 || m["C"].Hop != 2 {
		t.Errorf("unexpected hops: A=%d B=%d C=%d", m["A"].Hop, m["B"].Hop, m["C"].Hop)
	}

	// Running more hops must not change anything: the cycle is blocked by the
	// monotonic guard (a_u > a_v) and the self-loop can never fire.
	params.MaxHops = 2
	short := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	if !reflect.DeepEqual(short, nodes) {
		t.Fatalf("extra hops changed activation:\nhops=2: %+v\nhops=6: %+v", short, nodes)
	}
	for _, n := range nodes {
		if n.Activation > 1 || n.Activation < 0 {
			t.Errorf("activation out of [0,1]: %+v", n)
		}
	}
}

func TestPropagateMonotonicGuardAndSaturation(t *testing.T) {
	// S1 and S2 (both 1.0) each push .8 into X: the second contribution is
	// allowed (1.0 > 0.8) and must saturate at 1.0, never exceed it.
	g := activation.NewGraph()
	g.UpsertEdge("S1", "X", 0.8)
	g.UpsertEdge("S2", "X", 0.8)
	params := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.5, EdgeScale: 0}
	nodes := g.Propagate([]activation.Seed{{ID: "S1"}, {ID: "S2"}}, params, nil)
	assertIDs(t, nodes, "S1", "S2", "X")
	m := litByID(nodes)
	assertClose(t, "X", m["X"].Activation, 1.0)
	if m["X"].Hop != 1 {
		t.Errorf("X hop = %d, want 1", m["X"].Hop)
	}

	// A lower-activated node C must not add to a node B that is already more
	// activated: A -> B(.9) and A -> C(.3) -> B(.9). Without the monotonic
	// guard C would push .27 into B on hop 2.
	g = activation.NewGraph()
	g.UpsertEdge("A", "B", 0.9)
	g.UpsertEdge("A", "C", 0.3)
	g.UpsertEdge("C", "B", 0.9)
	params = activation.Params{Alpha: 1, MaxHops: 3, Threshold: 0.01, EdgeScale: 0}
	nodes = g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A", "B", "C")
	m = litByID(nodes)
	assertClose(t, "A", m["A"].Activation, 1.0)
	assertClose(t, "B", m["B"].Activation, 0.9)
	assertClose(t, "C", m["C"].Activation, 0.3)
	if m["B"].Hop != 1 {
		t.Errorf("B hop = %d, want 1", m["B"].Hop)
	}
}

func TestPropagatePermissionCallback(t *testing.T) {
	g := chainGraph(1.0, "A", "B", "C", "D", "E")
	params := activation.Params{Alpha: 0.5, MaxHops: 5, Threshold: 0.05, EdgeScale: 0}

	t.Run("deny intermediate node blocks downstream", func(t *testing.T) {
		allowed := func(id string) bool { return id != "B" }
		nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, allowed)
		assertIDs(t, nodes, "A")
	})

	t.Run("deny later node blocks only downstream", func(t *testing.T) {
		allowed := func(id string) bool { return id != "C" }
		nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, allowed)
		assertIDs(t, nodes, "A", "B")
		m := litByID(nodes)
		assertClose(t, "B", m["B"].Activation, 0.5)
	})

	t.Run("denied seed is not injected", func(t *testing.T) {
		allowed := func(id string) bool { return id != "A" }
		nodes := g.Propagate([]activation.Seed{{ID: "A"}, {ID: "D"}}, params, allowed)
		assertIDs(t, nodes, "D", "E")
		m := litByID(nodes)
		assertClose(t, "D", m["D"].Activation, 1.0)
		assertClose(t, "E", m["E"].Activation, 0.5)
	})

	t.Run("deny leaf", func(t *testing.T) {
		allowed := func(id string) bool { return id != "E" }
		nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, allowed)
		assertIDs(t, nodes, "A", "B", "C", "D")
		for _, n := range nodes {
			if n.ID == "E" {
				t.Fatalf("denied node E was returned")
			}
		}
	})

	t.Run("nil callback allows everything", func(t *testing.T) {
		nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
		assertIDs(t, nodes, "A", "B", "C", "D", "E")
	})

	t.Run("all denied", func(t *testing.T) {
		allowed := func(string) bool { return false }
		if nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, allowed); len(nodes) != 0 {
			t.Fatalf("all-denied result = %+v, want empty", nodes)
		}
	})
}

func TestPropagateSeedActivationAndDefaults(t *testing.T) {
	g := activation.NewGraph()
	g.UpsertEdge("A", "C", 1.0)
	g.UpsertEdge("B", "C", 1.0)
	params := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.3, EdgeScale: 0}

	// A uses an explicit initial activation; B defaults to 1.0. Since B is
	// processed first (higher activation), C is saturated at 1.0 and A (.35)
	// must not contribute further.
	nodes := g.Propagate([]activation.Seed{{ID: "A", Activation: 0.35}, {ID: "B"}}, params, nil)
	assertIDs(t, nodes, "B", "C", "A")
	m := litByID(nodes)
	assertClose(t, "A", m["A"].Activation, 0.35)
	assertClose(t, "B", m["B"].Activation, 1.0)
	assertClose(t, "C", m["C"].Activation, 1.0)
	if m["C"].Hop != 1 {
		t.Errorf("C hop = %d, want 1", m["C"].Hop)
	}

	// Duplicate seeds keep the maximum initial activation, not the sum.
	empty := activation.NewGraph()
	dup := empty.Propagate([]activation.Seed{{ID: "A", Activation: 0.4}, {ID: "A", Activation: 0.8}}, params, nil)
	assertIDs(t, dup, "A")
	assertClose(t, "A duplicate", dup[0].Activation, 0.8)

	// Values above 1 and NaN are handled: clamp to 1, default to 1.
	g2 := activation.NewGraph()
	params2 := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.99, EdgeScale: 0}
	nodes = g2.Propagate([]activation.Seed{{ID: "big", Activation: 5}, {ID: "nan", Activation: math.NaN()}}, params2, nil)
	assertIDs(t, nodes, "big", "nan")
	for _, n := range nodes {
		assertClose(t, n.ID, n.Activation, 1.0)
	}

	// A seed below the threshold still propagates.
	g3 := chainGraph(1.0, "low", "next")
	params3 := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.25, EdgeScale: 0}
	nodes = g3.Propagate([]activation.Seed{{ID: "low", Activation: 0.3}}, params3, nil)
	assertIDs(t, nodes, "low", "next")
	assertClose(t, "next", litByID(nodes)["next"].Activation, 0.3)

	// Empty seed IDs are ignored; no seeds yields an empty result, not a panic.
	if nodes := g3.Propagate([]activation.Seed{{ID: "", Activation: 1}}, params3, nil); len(nodes) != 0 {
		t.Fatalf("empty seed ID must be ignored, got %+v", nodes)
	}
	if nodes := g3.Propagate(nil, params3, nil); len(nodes) != 0 {
		t.Fatalf("nil seeds must yield an empty result, got %+v", nodes)
	}
}

func TestPropagateInvalidParamsAndChecked(t *testing.T) {
	g := chainGraph(1.0, "A", "B")
	if got := g.Propagate([]activation.Seed{{ID: "A"}}, activation.Params{}, nil); got != nil {
		t.Fatalf("Propagate with invalid params = %+v, want nil", got)
	}
	got, err := g.PropagateChecked([]activation.Seed{{ID: "A"}}, activation.Params{Alpha: 0.6, MaxHops: 2, Threshold: 0.5, EdgeScale: 0.4}, nil)
	if err != nil {
		t.Fatalf("PropagateChecked valid params error = %v", err)
	}
	assertIDs(t, got, "A", "B")

	got, err = g.PropagateChecked([]activation.Seed{{ID: "A"}}, activation.Params{Alpha: -1, MaxHops: 2, Threshold: 0.5, EdgeScale: 0.4}, nil)
	if !errors.Is(err, activation.ErrInvalidParams) {
		t.Fatalf("PropagateChecked invalid params error = %v, want ErrInvalidParams", err)
	}
	if got != nil {
		t.Fatalf("PropagateChecked invalid params nodes = %+v, want nil", got)
	}

	// Package-level wrappers behave the same as the methods.
	if got = activation.Propagate(g, []activation.Seed{{ID: "A"}}, activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.5, EdgeScale: 0}, nil); len(got) != 2 {
		t.Fatalf("package-level Propagate returned %+v, want 2 nodes", got)
	}
	if _, err = activation.PropagateChecked(g, nil, activation.Params{}, nil); !errors.Is(err, activation.ErrInvalidParams) {
		t.Fatalf("package-level PropagateChecked error = %v, want ErrInvalidParams", err)
	}
}

func TestPropagateNilAndIsolatedGraph(t *testing.T) {
	var g activation.Graph
	params := activation.DefaultParams()
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	assertIDs(t, nodes, "A")
	assertClose(t, "A", nodes[0].Activation, 1.0)

	// A seed with no outgoing edges is still lit even though the graph is nil;
	// the nil map must not be mutated by reads.
	if len(g) != 0 {
		t.Fatalf("nil graph must stay empty, got %d nodes", len(g))
	}
}

func TestBuildAdjacencyAndUpsert(t *testing.T) {
	edges := []activation.WeightedEdge{
		{From: "A", To: "B", Weight: 0.8},
		{From: "B", To: "C", Weight: 0.9},
		{From: "A", To: "C", Weight: 0.6, Type: "implicit_cooccur"},
	}
	g := activation.BuildAdjacency(edges)
	if len(g["A"]) != 2 {
		t.Fatalf("len(g[A]) = %d, want 2", len(g["A"]))
	}
	for _, node := range []string{"A", "B", "C"} {
		if _, ok := g[node]; !ok {
			t.Errorf("node key %q missing from adjacency", node)
		}
	}
	if len(g["B"]) != 1 || g["B"][0].To != "C" || g["B"][0].Weight != 0.9 {
		t.Errorf("g[B] = %+v, want edge to C with weight .9", g["B"])
	}

	// Duplicate (From, To, Type) entries are upserted: last weight wins.
	dup := activation.BuildAdjacency([]activation.WeightedEdge{
		{From: "A", To: "B", Weight: 0.8},
		{From: "A", To: "B", Weight: 0.9},
	})
	if len(dup["A"]) != 1 || dup["A"][0].Weight != 0.9 {
		t.Fatalf("duplicate flat edges did not upsert: %+v", dup["A"])
	}

	// UpsertEdge replaces the weight for the (from, to) untyped edge.
	g2 := activation.NewGraph()
	g2.UpsertEdge("A", "B", 0.5)
	g2.UpsertEdge("A", "B", 0.7)
	if len(g2["A"]) != 1 {
		t.Fatalf("UpsertEdge appended instead of replacing: %+v", g2["A"])
	}
	if len(g2["B"]) != 0 {
		t.Errorf("target node B should be registered with no outgoing edges: %+v", g2["B"])
	}
	assertClose(t, "upserted weight", g2["A"][0].Weight, 0.7)

	// Typed edges are distinct identities, mirroring activation_edge's
	// (src_id, dst_id, edge_type) uniqueness; upserting one type leaves the
	// other intact.
	g3 := activation.NewGraph()
	g3.UpsertTypedEdge("A", "B", "explicit_link", 0.8)
	g3.UpsertTypedEdge("A", "B", "implicit_cooccur", 0.2)
	g3.UpsertTypedEdge("A", "B", "implicit_cooccur", 0.3)
	if len(g3["A"]) != 2 {
		t.Fatalf("typed upsert produced %d edges, want 2", len(g3["A"]))
	}
	weights := map[string]float64{}
	for _, e := range g3["A"] {
		weights[e.Type] = e.Weight
	}
	if weights["explicit_link"] != 0.8 || weights["implicit_cooccur"] != 0.3 {
		t.Errorf("typed weights = %v, want explicit .8 implicit .3", weights)
	}
	g3.Upsert(activation.WeightedEdge{From: "A", To: "B", Type: "explicit_link", Weight: 0.9})
	if len(g3["A"]) != 2 {
		t.Fatalf("Upsert changed edge count to %d, want 2", len(g3["A"]))
	}

	// Propagation over the built adjacency honours normalized weights.
	params := activation.Params{Alpha: 1, MaxHops: 1, Threshold: 0.01, EdgeScale: 0.4}
	nodes := g.Propagate([]activation.Seed{{ID: "A"}}, params, nil)
	m := litByID(nodes)
	// A -> B explicit .8 => 2/3; A -> C implicit .6 => 1/3.
	assertClose(t, "B", m["B"].Activation, 2.0/3.0)
	assertClose(t, "C", m["C"].Activation, 1.0/3.0)
}

func TestPropagateDeterministicOrder(t *testing.T) {
	g := activation.BuildAdjacency([]activation.WeightedEdge{
		{From: "s1", To: "m1", Weight: 0.8},
		{From: "s1", To: "m2", Weight: 0.5},
		{From: "s2", To: "m2", Weight: 0.7},
		{From: "m1", To: "leaf", Weight: 0.9},
		{From: "m2", To: "leaf", Weight: 0.9},
		{From: "s1", To: "m3", Weight: 0.41},
		{From: "m3", To: "leaf", Weight: 0.9},
	})
	params := activation.Params{Alpha: 0.6, MaxHops: 4, Threshold: 0.1, EdgeScale: 0.4}
	seeds := []activation.Seed{{ID: "s1"}, {ID: "s2"}}
	want := g.Propagate(seeds, params, nil)
	if len(want) == 0 {
		t.Fatal("expected at least one lit node")
	}
	for i := 0; i < 50; i++ {
		got := g.Propagate(seeds, params, nil)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %d: non-deterministic result\ngot:  %+v\nwant: %+v", i, got, want)
		}
	}
	for i := 1; i < len(want); i++ {
		if want[i-1].Activation < want[i].Activation {
			t.Errorf("result not sorted by activation desc: %+v", want)
		}
	}
}
