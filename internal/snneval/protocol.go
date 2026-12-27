package snneval

import (
	"net/url"
	"strings"
)

// Version identifies the offline eval harness artifact/protocol format.
const Version = "1.0"

// Defaults for the SNN-V4 offline eval harness. The seed is a fixed constant
// (the design date) so paired bootstrap CIs are reproducible across runs.
const (
	DefaultSeed               int64 = 20261222
	DefaultBootstrapResamples       = 10000
	DefaultTopK                     = 10
)

// Thresholds are the locked G1 offline thresholds from the SNN-V detail design
// (§2.1). They are evaluated for informational reporting only: SNN-V is an
// independent value gate and does not block G1/G2/G4.
type Thresholds struct {
	SNNWinMinCases                int     `json:"snn_win_min_cases"`
	TotalMinCases                 int     `json:"total_min_cases"`
	ActivationOnlyExposureRateMin float64 `json:"activation_only_exposure_rate_min"`
	ActivationOnlyGoldHitRateMin  float64 `json:"activation_only_gold_hit_rate_min"`
	IncrementalGoldHitMin         float64 `json:"incremental_gold_hit_min"`
	ActivationOnlyPrecisionMin    float64 `json:"activation_only_precision_min"`
	LatencyP95MaxMS               float64 `json:"latency_p95_max_ms"`
}

// LockedThresholds returns the locked G1 offline thresholds (§2.1).
func LockedThresholds() Thresholds {
	return Thresholds{
		SNNWinMinCases:                30,
		TotalMinCases:                 60,
		ActivationOnlyExposureRateMin: 0.50,
		ActivationOnlyGoldHitRateMin:  0.30,
		IncrementalGoldHitMin:         0.20,
		ActivationOnlyPrecisionMin:    0.50,
		LatencyP95MaxMS:               50,
	}
}

// Protocol is the pre-registered evaluation protocol copied into summary.json
// (and written as protocol.json). It intentionally contains no query text and
// no API key.
type Protocol struct {
	Name                    string            `json:"name"`
	Version                 string            `json:"version"`
	GeneratedAt             string            `json:"generated_at"`
	EvalsetFile             string            `json:"evalset_file"`
	EvalsetSHA256           string            `json:"evalset_sha256"`
	Cases                   int               `json:"cases"`
	BaseURL                 string            `json:"base_url,omitempty"`
	Endpoint                string            `json:"endpoint"`
	Arms                    []string          `json:"arms"`
	CallOrder               string            `json:"call_order"`
	Seed                    int64             `json:"seed"`
	BootstrapResamples      int               `json:"bootstrap_resamples"`
	TopK                    int               `json:"top_k"`
	Thresholds              Thresholds        `json:"thresholds"`
	ThresholdsInformational bool              `json:"thresholds_informational"`
	MetricDefinitions       map[string]string `json:"metric_definitions"`
	StatisticalMethods      map[string]string `json:"statistical_methods"`
	Limitations             []string          `json:"limitations"`
}

// NewProtocol builds the protocol record for one run.
func NewProtocol(baseURL, evalsetFile, evalsetSHA256 string, cases int, seed int64, bootstrap, topK int) Protocol {
	return Protocol{
		Name:                    "snn-v4-offline-eval",
		Version:                 Version,
		GeneratedAt:             nowRFC3339(),
		EvalsetFile:             evalsetFile,
		EvalsetSHA256:           evalsetSHA256,
		Cases:                   cases,
		BaseURL:                 sanitizeBaseURL(baseURL),
		Endpoint:                "POST " + EndpointPath,
		Arms:                    []string{"on", "off"},
		CallOrder:               "balanced within each case; even-indexed cases call on then off, odd-indexed cases call off then on",
		Seed:                    seed,
		BootstrapResamples:      bootstrap,
		TopK:                    topK,
		Thresholds:              LockedThresholds(),
		ThresholdsInformational: true,
		MetricDefinitions: map[string]string{
			"gold_hit_on/off":               "mean over all cases of 1[R_arm(q) ∩ gold_knowledge_ids ≠ ∅]",
			"gold_recall_on/off":            "mean over all cases of |R_arm(q) ∩ gold_knowledge_ids| / |gold_knowledge_ids|",
			"incremental_gold_hit":          "mean over snn_win cases of gold_hit(q,on) − gold_hit(q,off); paired query-level difference (G1 secondary)",
			"activation_only_gold_hit_rate": "over snn_win cases: #{q : AO(q) ∩ gold_knowledge_ids ≠ ∅} / |snn_win| (G1 primary); AO(q) is the set of activation_only items returned by the on arm",
			"activation_only_precision":     "over all cases: Σ_q |AO(q) ∩ (gold ∪ acceptable_extra)| / Σ_q |AO(q)|; null when no activation-only items were returned",
			"activation_only_exposure_rate": "over all cases: #{q : |AO(q)| > 0} / |Q|; per-stratum and snn_win values also reported; the G1 50% check uses the snn_win stratum",
			"must_not_hit_on/off":           "supplementary mean over all cases of 1[R_arm(q) ∩ must_not_ids ≠ ∅]",
			"latency_on/off":                "server-internal retrieval+activation latency in ms (response server_elapsed_ms) when reported, else client-observed HTTP round-trip latency; P50/P95 by linear interpolation over order statistics",
		},
		StatisticalMethods: map[string]string{
			"paired_bootstrap":    "10,000 paired case resamples with replacement over snn_win, fixed seed, percentile 95% CI (2.5th/97.5th) for incremental_gold_hit",
			"mcnemar_exact":       "two-sided exact McNemar test on discordant snn_win pairs (b = on-only gold hit, c = off-only gold hit), binomial(n=b+c, p=0.5); reported as robustness only",
			"latency_percentiles": "linear interpolation between order statistics (numpy default); nearest-rank not used",
			"wilson_ci":           "Wilson score 95% CI (z=1.959963984540054) used for error_citation_rate in review-report",
			"missing_denominator": "a zero denominator yields null (never 0) and both numerator and denominator are always emitted",
		},
		Limitations: []string{
			"Thresholds are informational only: SNN-V is an independent value gate and does not block G1/G2/G4; do not claim SNN value before passing with a sufficient held-out sample.",
			"Sample sufficiency requires at least 30 snn_win cases and at least 60 held-out cases in total; design §1.2 additionally locks at least 10 already_hit and 10 no_relation cases, which are reported as informational notes.",
			"Real R-07 evalset, human error-citation reviews, and the ≥2-week online randomized A/B experiment (G4) remain external inputs; synthetic/smoke data does not constitute evidence.",
			"The harness only issues POST /api/agent/search (no feedback, proposal, config or admin calls). The server may persist normal search telemetry (search_event, activation trace, co-occurrence rows) as part of serving a search.",
			"If a server-side online experiment overrides activation_enabled, the effective arm differs from the requested arm; run offline evaluation with the online experiment disabled for valid paired arms.",
			"Latency uses the server-internal retrieval+activation duration (server_elapsed_ms) when the server reports it; older servers without that field fall back to client-observed HTTP round-trip time, which includes network, auth and HTTP overhead.",
			"Activation-only precision and exposure are computed from the on-arm activation_only items; off-arm activation_only items are expected to be empty.",
		},
	}
}

// sanitizeBaseURL removes credentials and query/fragment from a base URL before
// it is recorded in protocol/summary artifacts.
func sanitizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}
