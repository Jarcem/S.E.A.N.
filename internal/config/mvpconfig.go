package config

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
)

// MVPConfig is the persisted, tunable M1 configuration. The seed is stored with
// the generated values so a restart does not silently re-roll them.
type MVPConfig struct {
	Seed              int64   `json:"seed"`
	SearchVector      float64 `json:"search_vector_weight"`
	SearchBM25        float64 `json:"search_bm25_weight"`
	SearchActivation  float64 `json:"search_activation_weight"`
	ConfidencePublish float64 `json:"confidence_publish_threshold"`
	ObservationHours  int     `json:"observation_window_hours"`
	MergeWindowSec    int     `json:"merge_window_seconds"`
	DailyDistillLimit int     `json:"daily_distill_limit"`
	// Optional R-08 budgets. Zero/empty means unlimited/not configured so the
	// shipped defaults do not silently change existing behaviour.
	DailyTokenLimit           int            `json:"daily_token_limit"`
	ProjectDailyDistillLimits map[string]int `json:"project_daily_distill_limits"`
	DomainDailyDistillLimits  map[string]int `json:"domain_daily_distill_limits"`
	CircuitBreakerPct         float64        `json:"circuit_breaker_failure_rate"`
	AutoPublishEnabled        bool           `json:"auto_publish_enabled"`
	// Wiki-Hint narrow exception (Owner 2026-12-23): default on, only non-citable
	// Wiki summary hints are injected; search remains agent-initiated.
	WikiHintEnabled      bool `json:"wiki_hint_enabled"`
	WikiHintLimit        int  `json:"wiki_hint_limit"`
	WikiHintSummaryChars int  `json:"wiki_hint_summary_chars"`
	// Knowledge-QC (Owner 2026-12-23): reusability gate + default validity for
	// auto-distilled (hybrid) knowledge.
	ReusableMinConfidence  float64 `json:"reusable_min_confidence"`
	HybridDefaultValidDays int     `json:"hybrid_default_valid_days"`
	M1ConfigVersion        int     `json:"version"`
}

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }

// GenerateMVPConfig derives an initial configuration from a fixed seed. Safety
// and permission constraints are never generated.
func GenerateMVPConfig(seed int64) MVPConfig {
	// PCG's two seeds are stable across runs and architectures.
	r := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9e3779b97f4a7c15))
	// Draw vector and BM25 weights, derive activation as the remainder so they sum to 1.
	sv := 0.25 + r.Float64()*0.35
	var sb float64 = 0.20 + r.Float64()*0.30
	if sv+sb > 0.85 {
		scale := 0.85 / (sv + sb)
		sv, sb = sv*scale, sb*scale
	}
	return MVPConfig{
		Seed:                      seed,
		SearchVector:              round3(sv),
		SearchBM25:                round3(sb),
		SearchActivation:          round3(1 - round3(sv) - round3(sb)),
		ConfidencePublish:         round3(0.55 + r.Float64()*0.30),
		ObservationHours:          1 + r.IntN(72),
		MergeWindowSec:            30 + r.IntN(271),
		DailyDistillLimit:         20 + r.IntN(181),
		DailyTokenLimit:           0,
		ProjectDailyDistillLimits: map[string]int{},
		DomainDailyDistillLimits:  map[string]int{},
		CircuitBreakerPct:         round3(0.15 + r.Float64()*0.30),
		AutoPublishEnabled:        true,
		WikiHintEnabled:           true,
		WikiHintLimit:             3,
		WikiHintSummaryChars:      120,
		ReusableMinConfidence:     0.7,
		HybridDefaultValidDays:    30,
		M1ConfigVersion:           1,
	}
}

func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

// DefaultMVPConfig returns the tuned defaults shipped with the first official
// release (snapshot of the reference deployment configuration).
func DefaultMVPConfig() MVPConfig {
	return MVPConfig{
		Seed:                      7525682805043780142,
		SearchVector:              0.411,
		SearchBM25:                0.393,
		SearchActivation:          0.196,
		ConfidencePublish:         0.6,
		ObservationHours:          1,
		MergeWindowSec:            600,
		DailyDistillLimit:         160,
		DailyTokenLimit:           0,
		ProjectDailyDistillLimits: map[string]int{},
		DomainDailyDistillLimits:  map[string]int{},
		CircuitBreakerPct:         0.5,
		AutoPublishEnabled:        true,
		WikiHintEnabled:           true,
		WikiHintLimit:             3,
		WikiHintSummaryChars:      120,
		ReusableMinConfidence:     0.7,
		HybridDefaultValidDays:    30,
		M1ConfigVersion:           1,
	}
}

func (c MVPConfig) Validate() error {
	if c.SearchVector < 0 || c.SearchBM25 < 0 || c.SearchActivation < 0 {
		return fmt.Errorf("search weights must be non-negative")
	}
	if sum := c.SearchVector + c.SearchBM25 + c.SearchActivation; sum < 0.99 || sum > 1.01 {
		return fmt.Errorf("search weights must sum to 1 (got %.3f)", sum)
	}
	if c.ConfidencePublish <= 0 || c.ConfidencePublish > 1 {
		return fmt.Errorf("confidence_publish_threshold must be in (0,1]")
	}
	if c.ObservationHours < 0 || c.MergeWindowSec < 0 || c.DailyDistillLimit < 0 {
		return fmt.Errorf("windows and budgets must be non-negative")
	}
	if c.DailyTokenLimit < 0 {
		return fmt.Errorf("daily_token_limit must be non-negative")
	}
	if err := validateScopeLimits("project_daily_distill_limits", c.ProjectDailyDistillLimits); err != nil {
		return err
	}
	if err := validateScopeLimits("domain_daily_distill_limits", c.DomainDailyDistillLimits); err != nil {
		return err
	}
	if c.CircuitBreakerPct <= 0 || c.CircuitBreakerPct > 1 {
		return fmt.Errorf("circuit_breaker_failure_rate must be in (0,1]")
	}
	if c.WikiHintLimit < 0 || c.WikiHintLimit > 50 {
		return fmt.Errorf("wiki_hint_limit must be in [0,50]")
	}
	if c.WikiHintSummaryChars < 0 || c.WikiHintSummaryChars > 1000 {
		return fmt.Errorf("wiki_hint_summary_chars must be in [0,1000]")
	}
	if c.ReusableMinConfidence < 0 || c.ReusableMinConfidence > 1 {
		return fmt.Errorf("reusable_min_confidence must be in [0,1]")
	}
	if c.HybridDefaultValidDays < 0 {
		return fmt.Errorf("hybrid_default_valid_days must be non-negative")
	}
	return nil
}

// validateScopeLimits validates an optional project/domain budget map. Entries
// are optional; each configured scope must have a non-empty (edge-trimmed) key
// and a non-negative daily distillation limit. A zero limit is equivalent to
// leaving that scope uncapped.
func validateScopeLimits(field string, limits map[string]int) error {
	for scope, limit := range limits {
		if strings.TrimSpace(scope) == "" || strings.TrimSpace(scope) != scope {
			return fmt.Errorf("%s scope keys must be non-empty and have no surrounding whitespace", field)
		}
		if limit < 0 {
			return fmt.Errorf("%s[%q] must be non-negative", field, scope)
		}
	}
	return nil
}

func (c MVPConfig) JSON() string { b, _ := json.Marshal(c); return string(b) }

func ParseMVPConfig(raw string) (MVPConfig, error) {
	var c MVPConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, fmt.Errorf("parse mvp config: %w", err)
	}
	if c.ProjectDailyDistillLimits == nil {
		c.ProjectDailyDistillLimits = map[string]int{}
	}
	if c.DomainDailyDistillLimits == nil {
		c.DomainDailyDistillLimits = map[string]int{}
	}
	// Legacy configs stored an estimated token budget (daily_token_budget).
	// It is migrated to the real daily distillation-count limit: old tokens were
	// generated in the 50k..200k range, so /1000 maps to a sensible 50..200 daily
	// limits while keeping the same configured "scale" for existing installs.
	var rawMap map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &rawMap) == nil {
		// Legacy configs predate the auto-publish kill switch; default it on to
		// preserve the previous behavior.
		if _, ok := rawMap["auto_publish_enabled"]; !ok {
			c.AutoPublishEnabled = true
		}
		if _, ok := rawMap["wiki_hint_enabled"]; !ok {
			c.WikiHintEnabled = true
		}
		if c.WikiHintLimit == 0 {
			c.WikiHintLimit = 3
		}
		if c.WikiHintSummaryChars == 0 {
			c.WikiHintSummaryChars = 120
		}
		if c.ReusableMinConfidence == 0 {
			c.ReusableMinConfidence = 0.7
		}
		if c.HybridDefaultValidDays == 0 {
			c.HybridDefaultValidDays = 30
		}
		if c.DailyDistillLimit == 0 {
			if v, ok := rawMap["daily_token_budget"]; ok {
				var old int
				if json.Unmarshal(v, &old) == nil && old > 0 {
					c.DailyDistillLimit = old / 1000
					if c.DailyDistillLimit < 1 {
						c.DailyDistillLimit = 1
					}
				}
			}
		}
	}
	if err := c.Validate(); err != nil {
		return c, err
	}
	return c, nil
}
