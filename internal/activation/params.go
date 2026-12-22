// Package activation implements the in-memory spreading-activation core
// described in the knowledge activation layer design (sections 4-5).
//
// The package is dependency-free (Go standard library only) and performs no
// I/O: callers inject the graph, seeds, permission predicate and parameters.
package activation

import (
	"errors"
	"fmt"
	"math"
)

const (
	// DefaultAlpha is the default per-hop decay factor (design §5.7).
	DefaultAlpha = 0.6
	// DefaultMaxHops is the default maximum number of propagation hops.
	DefaultMaxHops = 4
	// DefaultThreshold is the default activation threshold τ_a.
	// R-01 lowers it from 0.6 to 0.35 so a single explicit 0.8 edge lights its
	// neighbor (0.40 > 0.35) instead of leaving a structural single-hop dead zone.
	DefaultThreshold = 0.35
	// DefaultEdgeScale is the default edge-weight normalization factor c.
	DefaultEdgeScale = 0.4

	// DefaultExplicitWeight is the explicit import-similarity edge weight that
	// the single-hop reachability invariant is defined against (design §4.2).
	DefaultExplicitWeight = 0.8

	// MinMaxHops and MaxMaxHops bound Params.MaxHops.
	MinMaxHops = 1
	MaxMaxHops = 6
)

// ErrInvalidParams is wrapped by Params.Validate when a parameter falls
// outside the ranges defined in design §5.7 / §7.4. Use errors.Is to test.
var ErrInvalidParams = errors.New("activation: invalid params")

// Params holds the four tunable spreading-activation parameters.
//
//   - Alpha is the per-hop decay factor, in (0, 1].
//   - MaxHops is the maximum number of hops, in [1, 6].
//   - Threshold is the activation threshold τ_a, in (0, 1].
//   - EdgeScale is the edge-weight normalization factor c, in [0, 1).
//
// The zero value is NOT valid; use DefaultParams instead.
type Params struct {
	Alpha     float64
	MaxHops   int
	Threshold float64
	EdgeScale float64
}

// DefaultParams returns the design defaults: α=0.6, n=4, τ_a=0.35, c=0.4.
func DefaultParams() Params {
	return Params{
		Alpha:     DefaultAlpha,
		MaxHops:   DefaultMaxHops,
		Threshold: DefaultThreshold,
		EdgeScale: DefaultEdgeScale,
	}
}

// Validate checks that every parameter is inside its legal range.
// NaN and infinite values are rejected.
func (p Params) Validate() error {
	if math.IsNaN(p.Alpha) || math.IsInf(p.Alpha, 0) || p.Alpha <= 0 || p.Alpha > 1 {
		return fmt.Errorf("%w: alpha must be in (0,1], got %v", ErrInvalidParams, p.Alpha)
	}
	if p.MaxHops < MinMaxHops || p.MaxHops > MaxMaxHops {
		return fmt.Errorf("%w: max hops must be in [%d,%d], got %d", ErrInvalidParams, MinMaxHops, MaxMaxHops, p.MaxHops)
	}
	if math.IsNaN(p.Threshold) || math.IsInf(p.Threshold, 0) || p.Threshold <= 0 || p.Threshold > 1 {
		return fmt.Errorf("%w: threshold must be in (0,1], got %v", ErrInvalidParams, p.Threshold)
	}
	if math.IsNaN(p.EdgeScale) || math.IsInf(p.EdgeScale, 0) || p.EdgeScale < 0 || p.EdgeScale >= 1 {
		return fmt.Errorf("%w: edge scale must be in [0,1), got %v", ErrInvalidParams, p.EdgeScale)
	}
	return nil
}

// NormalizeWeight applies the linear edge-weight normalization from design
// §5.3: w' = max(0, (w - c) / (1 - c)). Edges with w <= c produce w' = 0 and
// therefore do not propagate.
//
// The helper is called with the validated EdgeScale from Params; an invalid
// edgeScale (outside [0,1) or NaN) or NaN weight yields 0 rather than a
// nonsensical or dangerous weight.
func NormalizeWeight(weight, edgeScale float64) float64 {
	if math.IsNaN(weight) || math.IsNaN(edgeScale) || edgeScale < 0 || edgeScale >= 1 {
		return 0
	}
	w := (weight - edgeScale) / (1 - edgeScale)
	if math.IsNaN(w) || w <= 0 {
		return 0
	}
	return w
}

// SingleHopReachable reports whether one default explicit edge (weight 0.8)
// can light a neighbor under these params. The activation contribution of a
// single edge is α·w', and the threshold must be strictly below it (design §4.2).
func (p Params) SingleHopReachable() bool {
	return p.Threshold < p.Alpha*NormalizeWeight(DefaultExplicitWeight, p.EdgeScale)
}

// ReachabilityWarning returns a human-readable configuration warning when the
// current parameters cannot light a neighbor from a single explicit edge, or
// an empty string when single-hop reachability holds. It is a warning, not a
// hard rejection (design §4.2).
func (p Params) ReachabilityWarning() string {
	if p.Threshold >= p.Alpha {
		return "activation_threshold >= alpha: a single edge can never light a neighbor; only multi-path summation can activate"
	}
	if p.Threshold >= p.Alpha*NormalizeWeight(DefaultExplicitWeight, p.EdgeScale) {
		return "with explicit edge weight 0.8, a single edge cannot light a neighbor (threshold too high)"
	}
	return ""
}
