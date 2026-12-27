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

// ActivationFeedbackSignal is one search_feedback row joined to its
// search_event, used by SNN-V3 feedback→Hebbian recomputation. CreatedAt is
// the parent search_event.created_at (the window is defined on the search),
// and SessionID comes from the search event so feedback without a session can
// be excluded from learning.
type ActivationFeedbackSignal struct {
	SessionID   string `json:"session_id"`
	SearchID    string `json:"search_id"`
	Verdict     string `json:"verdict"`
	TaskOutcome string `json:"task_outcome"`
	KnowledgeID string `json:"knowledge_id"`
	CreatedAt   string `json:"created_at"`
}
