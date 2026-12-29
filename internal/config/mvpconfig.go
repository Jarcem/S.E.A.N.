package config

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
)

// Safe defaults for the R-08 same-session auto-publish circuit breaker. The
// breaker is a rolling window over bad distillation outcomes (open conflict,
// rejected, detector error, duplicate hit) and holds later candidates for
// review once the threshold is reached for the configured cooldown.
const (
	DefaultAutoPublishBreakerThreshold       = 3
	DefaultAutoPublishBreakerWindowMinutes   = 60
	DefaultAutoPublishBreakerCooldownMinutes = 60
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
	DailyTokenLimit int `json:"daily_token_limit"`
	// DailyLLMCallLimit caps ALL provider LLM attempts per UTC day across every
	// purpose (distillation, conflict resolution, Wiki refinement, taxonomy
	// replanning), including failed attempts and retries. 0 means unlimited.
	DailyLLMCallLimit int `json:"daily_llm_call_limit"`
	// Optional in-process LLM response cache TTL in seconds (0 = disabled).
	// LLM_CACHE_TTL_SECONDS remains an environment fallback while this is 0.
	LLMCacheTTLSeconds        int            `json:"llm_cache_ttl_seconds"`
	ProjectDailyDistillLimits map[string]int `json:"project_daily_distill_limits"`
	DomainDailyDistillLimits  map[string]int `json:"domain_daily_distill_limits"`
	// Optional per-scope daily token budgets. Token usage is charged for every
	// LLM call in the matching project/domain; an unconfigured scope falls back
	// to the global daily_token_limit only.
	ProjectDailyTokenLimits map[string]int `json:"project_daily_token_limits"`
	DomainDailyTokenLimits  map[string]int `json:"domain_daily_token_limits"`
	CircuitBreakerPct       float64        `json:"circuit_breaker_failure_rate"`
	AutoPublishEnabled      bool           `json:"auto_publish_enabled"`
	// R-08 same-session auto-publish circuit breaker. A rolling window counts
	// bad auto-publish outcomes across distillation, propose_knowledge and
	// observation promotion (open conflict, rejected, detector error, duplicate
	// hit); reaching the threshold opens the breaker for the session for the
	// cooldown period. Clean auto-publish candidates neither count nor reset the
	// window.
	AutoPublishBreakerEnabled         bool `json:"auto_publish_breaker_enabled"`
	AutoPublishBreakerThreshold       int  `json:"auto_publish_breaker_threshold"`
	AutoPublishBreakerWindowMinutes   int  `json:"auto_publish_breaker_window_minutes"`
	AutoPublishBreakerCooldownMinutes int  `json:"auto_publish_breaker_cooldown_minutes"`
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
		Seed:                              seed,
		SearchVector:                      round3(sv),
		SearchBM25:                        round3(sb),
		SearchActivation:                  round3(1 - round3(sv) - round3(sb)),
		ConfidencePublish:                 round3(0.55 + r.Float64()*0.30),
		ObservationHours:                  1 + r.IntN(72),
		MergeWindowSec:                    30 + r.IntN(271),
		DailyDistillLimit:                 20 + r.IntN(181),
		DailyTokenLimit:                   0,
		DailyLLMCallLimit:                 0,
		LLMCacheTTLSeconds:                0,
		ProjectDailyDistillLimits:         map[string]int{},
		DomainDailyDistillLimits:          map[string]int{},
		ProjectDailyTokenLimits:           map[string]int{},
		DomainDailyTokenLimits:            map[string]int{},
		CircuitBreakerPct:                 round3(0.15 + r.Float64()*0.30),
		AutoPublishEnabled:                true,
		AutoPublishBreakerEnabled:         true,
		AutoPublishBreakerThreshold:       DefaultAutoPublishBreakerThreshold,
		AutoPublishBreakerWindowMinutes:   DefaultAutoPublishBreakerWindowMinutes,
		AutoPublishBreakerCooldownMinutes: DefaultAutoPublishBreakerCooldownMinutes,
		WikiHintEnabled:                   true,
		WikiHintLimit:                     3,
		WikiHintSummaryChars:              120,
		ReusableMinConfidence:             0.7,
		HybridDefaultValidDays:            30,
		M1ConfigVersion:                   1,
	}
}

func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

// DefaultMVPConfig returns the tuned defaults shipped with the first official
// release (snapshot of the reference deployment configuration).
func DefaultMVPConfig() MVPConfig {
	return MVPConfig{
		Seed:                              7525682805043780142,
		SearchVector:                      0.411,
		SearchBM25:                        0.393,
		SearchActivation:                  0.196,
		ConfidencePublish:                 0.6,
		ObservationHours:                  1,
		MergeWindowSec:                    600,
		DailyDistillLimit:                 160,
		DailyTokenLimit:                   0,
		DailyLLMCallLimit:                 0,
		LLMCacheTTLSeconds:                0,
		ProjectDailyDistillLimits:         map[string]int{},
		DomainDailyDistillLimits:          map[string]int{},
		ProjectDailyTokenLimits:           map[string]int{},
		DomainDailyTokenLimits:            map[string]int{},
		CircuitBreakerPct:                 0.5,
		AutoPublishEnabled:                true,
		AutoPublishBreakerEnabled:         true,
		AutoPublishBreakerThreshold:       DefaultAutoPublishBreakerThreshold,
		AutoPublishBreakerWindowMinutes:   DefaultAutoPublishBreakerWindowMinutes,
		AutoPublishBreakerCooldownMinutes: DefaultAutoPublishBreakerCooldownMinutes,
		WikiHintEnabled:                   true,
		WikiHintLimit:                     3,
		WikiHintSummaryChars:              120,
		ReusableMinConfidence:             0.7,
		HybridDefaultValidDays:            30,
		M1ConfigVersion:                   1,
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
	if c.DailyLLMCallLimit < 0 {
		return fmt.Errorf("daily_llm_call_limit must be non-negative")
	}
	if c.LLMCacheTTLSeconds < 0 || c.LLMCacheTTLSeconds > 86400 {
		return fmt.Errorf("llm_cache_ttl_seconds must be in [0,86400]")
	}
	if err := validateScopeLimits("project_daily_distill_limits", c.ProjectDailyDistillLimits); err != nil {
		return err
	}
	if err := validateScopeLimits("domain_daily_distill_limits", c.DomainDailyDistillLimits); err != nil {
		return err
	}
	if err := validateScopeLimits("project_daily_token_limits", c.ProjectDailyTokenLimits); err != nil {
		return err
	}
	if err := validateScopeLimits("domain_daily_token_limits", c.DomainDailyTokenLimits); err != nil {
		return err
	}
	if c.CircuitBreakerPct <= 0 || c.CircuitBreakerPct > 1 {
		return fmt.Errorf("circuit_breaker_failure_rate must be in (0,1]")
	}
	if c.AutoPublishBreakerThreshold < 1 || c.AutoPublishBreakerThreshold > 100 {
		return fmt.Errorf("auto_publish_breaker_threshold must be in [1,100]")
	}
	if c.AutoPublishBreakerWindowMinutes < 1 || c.AutoPublishBreakerWindowMinutes > 1440 {
		return fmt.Errorf("auto_publish_breaker_window_minutes must be in [1,1440]")
	}
	if c.AutoPublishBreakerCooldownMinutes < 1 || c.AutoPublishBreakerCooldownMinutes > 1440 {
		return fmt.Errorf("auto_publish_breaker_cooldown_minutes must be in [1,1440]")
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
// and a non-negative daily limit (count or token). A zero limit is equivalent
// to leaving that scope uncapped.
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
	if c.ProjectDailyTokenLimits == nil {
		c.ProjectDailyTokenLimits = map[string]int{}
	}
	if c.DomainDailyTokenLimits == nil {
		c.DomainDailyTokenLimits = map[string]int{}
	}
	// Legacy configs stored an estimated token budget (daily_token_budget).
	// It is migrated to the real daily distillation-count limit: old tokens were
	// generated in the 50k..200k range, so /1000 maps to a sensible 50..200 daily
	// limits while keeping the same configured "scale" for existing installs.
	var rawMap map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &rawMap) == nil {
		// Legacy configs predate the same-session auto-publish breaker; default
		// it on with safe thresholds while preserving explicit values.
		applyMVPConfigBreakerDefaults(&c, rawMap)
		// Legacy configs predate the auto-publish kill switch; default it on to
		// preserve the previous behavior.
		if _, ok := rawMap["auto_publish_enabled"]; !ok {
			c.AutoPublishEnabled = true
		}
		if _, ok := rawMap["wiki_hint_enabled"]; !ok {
			c.WikiHintEnabled = true
		}
		// Apply defaults only when the field is absent. Explicit zeros are
		// meaningful (e.g. reusable_min_confidence=0 disables the confidence
		// floor, hybrid_default_valid_days=0 means no default expiry, and zero
		// Wiki-Hint values disable/limit hints), so they must survive a reload.
		if _, ok := rawMap["wiki_hint_limit"]; !ok {
			c.WikiHintLimit = 3
		}
		if _, ok := rawMap["wiki_hint_summary_chars"]; !ok {
			c.WikiHintSummaryChars = 120
		}
		if _, ok := rawMap["reusable_min_confidence"]; !ok {
			c.ReusableMinConfidence = 0.7
		}
		if _, ok := rawMap["hybrid_default_valid_days"]; !ok {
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

// ApplyMVPConfigBreakerDefaults fills the R-08 session auto-publish breaker
// fields with safe defaults when they are absent from raw JSON. It is used for
// stored legacy configs (ParseMVPConfig) and legacy API clients that do not
// send the new fields. Explicit values, including
// auto_publish_breaker_enabled:false, are preserved.
func ApplyMVPConfigBreakerDefaults(raw []byte, c *MVPConfig) {
	if c == nil {
		return
	}
	var rawMap map[string]json.RawMessage
	if json.Unmarshal(raw, &rawMap) != nil {
		return
	}
	applyMVPConfigBreakerDefaults(c, rawMap)
}

func applyMVPConfigBreakerDefaults(c *MVPConfig, rawMap map[string]json.RawMessage) {
	if _, ok := rawMap["auto_publish_breaker_enabled"]; !ok {
		c.AutoPublishBreakerEnabled = true
	}
	if _, ok := rawMap["auto_publish_breaker_threshold"]; !ok {
		c.AutoPublishBreakerThreshold = DefaultAutoPublishBreakerThreshold
	}
	if _, ok := rawMap["auto_publish_breaker_window_minutes"]; !ok {
		c.AutoPublishBreakerWindowMinutes = DefaultAutoPublishBreakerWindowMinutes
	}
	if _, ok := rawMap["auto_publish_breaker_cooldown_minutes"]; !ok {
		c.AutoPublishBreakerCooldownMinutes = DefaultAutoPublishBreakerCooldownMinutes
	}
}
