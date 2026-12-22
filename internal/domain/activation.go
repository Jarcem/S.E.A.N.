package domain

type ActivationConfig struct {
	ScopeType              string  `json:"scope_type"`
	ScopeID                string  `json:"scope_id"`
	Enabled                bool    `json:"enabled"`
	Alpha                  float64 `json:"alpha"`
	MaxHops                int     `json:"max_hops"`
	Threshold              float64 `json:"activation_threshold"`
	EdgeScale              float64 `json:"edge_weight_scale"`
	SingleHopReachable     bool    `json:"single_hop_reachable"`
	ReachabilityWarning    string  `json:"reachability_warning,omitempty"`
	SelfReinforcementGuard bool    `json:"self_reinforcement_guard"`
	TraceEnabled           bool    `json:"trace_enabled"`
	Params                 string  `json:"params"`
	Version                int     `json:"version"`
	UpdatedBy              string  `json:"updated_by"`
	UpdatedAt              string  `json:"updated_at"`
}
