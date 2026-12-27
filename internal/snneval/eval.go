package snneval

import (
	"fmt"
	"math"
	"sort"
)

const floatEpsilon = 1e-9

// EvalOptions controls the statistical evaluation.
type EvalOptions struct {
	Seed      int64
	Bootstrap int
}

// MetricValue is a ratio with an explicit numerator and denominator. Value is
// null whenever Denominator is zero: an empty denominator is never turned into
// 0. For gold_recall and incremental_gold_hit the numerator is a sum (of
// per-case recalls / signed hit differences) and the denominator is the case
// count; for other metrics they are item or case counts.
type MetricValue struct {
	Value       *float64 `json:"value"`
	Numerator   float64  `json:"numerator"`
	Denominator float64  `json:"denominator"`
}

func newMetric(numerator, denominator float64) MetricValue {
	if denominator == 0 {
		return MetricValue{Value: nil, Numerator: numerator, Denominator: denominator}
	}
	v := numerator / denominator
	return MetricValue{Value: &v, Numerator: numerator, Denominator: denominator}
}

// LatencyStats are per-arm latency percentiles (ms). They are null when no
// calls were recorded for the arm.
type LatencyStats struct {
	N     int      `json:"n"`
	P50MS *float64 `json:"p50_ms"`
	P95MS *float64 `json:"p95_ms"`
}

// MetricSet is the design §2 metric set for one population (all cases or one
// stratum). The primary summary (Summary.Metrics) mixes populations exactly as
// the locked metric definitions require: gold hit/recall, precision, exposure,
// must-not and latency over all cases; incremental gold hit and activation-only
// gold hit rate over snn_win. Per-stratum MetricSet values are computed within
// that stratum.
type MetricSet struct {
	Cases                      int          `json:"cases"`
	GoldHitOn                  MetricValue  `json:"gold_hit_on"`
	GoldHitOff                 MetricValue  `json:"gold_hit_off"`
	GoldRecallOn               MetricValue  `json:"gold_recall_on"`
	GoldRecallOff              MetricValue  `json:"gold_recall_off"`
	IncrementalGoldHit         MetricValue  `json:"incremental_gold_hit"`
	ActivationOnlyGoldHitRate  MetricValue  `json:"activation_only_gold_hit_rate"`
	ActivationOnlyPrecision    MetricValue  `json:"activation_only_precision"`
	ActivationOnlyExposureRate MetricValue  `json:"activation_only_exposure_rate"`
	MustNotHitOn               MetricValue  `json:"must_not_hit_on"`
	MustNotHitOff              MetricValue  `json:"must_not_hit_off"`
	LatencyOn                  LatencyStats `json:"latency_on"`
	LatencyOff                 LatencyStats `json:"latency_off"`
}

// SampleSummary reports the sample size and gating sufficiency.
type SampleSummary struct {
	TotalCases       int            `json:"total_cases"`
	ByStratum        map[string]int `json:"by_stratum"`
	SampleSufficient bool           `json:"sample_sufficient"`
}

// BootstrapCI is the paired bootstrap 95% CI for incremental_gold_hit.
type BootstrapCI struct {
	Lower          *float64 `json:"lower"`
	Upper          *float64 `json:"upper"`
	Resamples      int      `json:"resamples"`
	Seed           int64    `json:"seed"`
	ValidResamples int      `json:"valid_resamples"`
	Method         string   `json:"method"`
}

// McNemarExact is the exact McNemar robustness result.
type McNemarExact struct {
	BOnOnly    int     `json:"b_on_only"`
	COffOnly   int     `json:"c_off_only"`
	Discordant int     `json:"discordant"`
	PValue     float64 `json:"p_value"`
	Alpha      float64 `json:"alpha"`
	RejectNull bool    `json:"reject_null_at_alpha"`
	Method     string  `json:"method"`
}

// Statistics holds the inferential results.
type Statistics struct {
	IncrementalGoldHitBootstrap BootstrapCI  `json:"incremental_gold_hit_bootstrap"`
	McNemarExact                McNemarExact `json:"mcnemar_exact"`
}

// ThresholdCheck is one locked-threshold comparison.
type ThresholdCheck struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Threshold   string   `json:"threshold"`
	Actual      *float64 `json:"actual"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
}

const (
	CheckStatusPass         = "pass"
	CheckStatusFail         = "fail"
	CheckStatusInsufficient = "insufficient_data"
)

// ThresholdEvaluation reports informational G1 threshold comparisons.
type ThresholdEvaluation struct {
	Informational      bool             `json:"informational"`
	Note               string           `json:"note"`
	Pass               bool             `json:"pass"`
	InsufficientData   bool             `json:"insufficient_data"`
	SampleSufficient   bool             `json:"sample_sufficient"`
	Status             string           `json:"status"`
	Checks             []ThresholdCheck `json:"checks"`
	FailedChecks       []string         `json:"failed_checks"`
	InsufficientChecks []string         `json:"insufficient_checks"`
	AdditionalNotes    []string         `json:"additional_notes"`
}

// Summary is the machine-readable summary.json artifact.
type Summary struct {
	Protocol            Protocol             `json:"protocol"`
	Sample              SampleSummary        `json:"sample"`
	Metrics             MetricSet            `json:"metrics"`
	ByStratum           map[string]MetricSet `json:"by_stratum"`
	Statistics          Statistics           `json:"statistics"`
	ThresholdEvaluation ThresholdEvaluation  `json:"threshold_evaluation"`
}

type caseOutcome struct {
	onIDs, offIDs       map[string]bool
	aoIDs               []string
	onHit, offHit       bool
	onRecall, offRecall float64
	aoGoldHit           bool
	aoRelevant          int
	mustOn, mustOff     bool
	latencyOn           float64
	latencyOff          float64
}

// Evaluate joins the per-case on/off calls and computes the summary. Every case
// must have exactly one on call and one off call. Calls for unknown cases or
// with mismatched arm/activation flags are rejected.
func Evaluate(cases []EvalCase, calls []CallRecord, protocol Protocol, opts EvalOptions) (*Summary, error) {
	if opts.Bootstrap <= 0 {
		return nil, fmt.Errorf("bootstrap resamples must be > 0, got %d", opts.Bootstrap)
	}
	byCase := make(map[string]int, len(cases))
	for i, c := range cases {
		if _, dup := byCase[c.CaseID]; dup {
			return nil, fmt.Errorf("duplicate case_id %q", c.CaseID)
		}
		byCase[c.CaseID] = i
	}
	type armCall struct {
		rec CallRecord
		ok  bool
	}
	onCalls := make([]armCall, len(cases))
	offCalls := make([]armCall, len(cases))
	for _, rec := range calls {
		idx, ok := byCase[rec.CaseID]
		if !ok {
			return nil, fmt.Errorf("call references unknown case_id %q", rec.CaseID)
		}
		if rec.Stratum != "" && rec.Stratum != cases[idx].Stratum {
			return nil, fmt.Errorf("case_id %q: call stratum %q does not match evalset stratum %q", rec.CaseID, rec.Stratum, cases[idx].Stratum)
		}
		if math.IsNaN(rec.LatencyMS) || math.IsInf(rec.LatencyMS, 0) || rec.LatencyMS < 0 {
			return nil, fmt.Errorf("case_id %q arm %q: invalid latency_ms %v", rec.CaseID, rec.Arm, rec.LatencyMS)
		}
		if math.IsNaN(rec.ServerElapsedMS) || math.IsInf(rec.ServerElapsedMS, 0) || rec.ServerElapsedMS < 0 {
			return nil, fmt.Errorf("case_id %q arm %q: invalid server_elapsed_ms %v", rec.CaseID, rec.Arm, rec.ServerElapsedMS)
		}
		switch rec.Arm {
		case "on":
			if onCalls[idx].ok {
				return nil, fmt.Errorf("case_id %q has duplicate on-arm calls", rec.CaseID)
			}
			if !rec.ActivationEnabled {
				return nil, fmt.Errorf("case_id %q on-arm call must have activation_enabled=true", rec.CaseID)
			}
			onCalls[idx] = armCall{rec: rec, ok: true}
		case "off":
			if offCalls[idx].ok {
				return nil, fmt.Errorf("case_id %q has duplicate off-arm calls", rec.CaseID)
			}
			if rec.ActivationEnabled {
				return nil, fmt.Errorf("case_id %q off-arm call must have activation_enabled=false", rec.CaseID)
			}
			offCalls[idx] = armCall{rec: rec, ok: true}
		default:
			return nil, fmt.Errorf("case_id %q has invalid arm %q (want on or off)", rec.CaseID, rec.Arm)
		}
	}
	outcomes := make([]caseOutcome, 0, len(cases))
	for i, c := range cases {
		if !onCalls[i].ok {
			return nil, fmt.Errorf("case_id %q is missing the on-arm call", c.CaseID)
		}
		if !offCalls[i].ok {
			return nil, fmt.Errorf("case_id %q is missing the off-arm call", c.CaseID)
		}
		outcomes = append(outcomes, buildCaseOutcome(c, onCalls[i].rec, offCalls[i].rec))
	}

	byStratumCounts := map[string]int{
		StratumSNNWin:     0,
		StratumAlreadyHit: 0,
		StratumNoRelation: 0,
		StratumAmbiguous:  0,
	}
	for _, c := range cases {
		byStratumCounts[c.Stratum]++
	}
	snnWinCount := byStratumCounts[StratumSNNWin]
	total := len(cases)
	sampleSufficient := snnWinCount >= LockedThresholds().SNNWinMinCases && total >= LockedThresholds().TotalMinCases

	snnWinOutcomes := make([]caseOutcome, 0, snnWinCount)
	byStratumOutcomes := make(map[string][]caseOutcome)
	for i, c := range cases {
		byStratumOutcomes[c.Stratum] = append(byStratumOutcomes[c.Stratum], outcomes[i])
		if c.Stratum == StratumSNNWin {
			snnWinOutcomes = append(snnWinOutcomes, outcomes[i])
		}
	}

	metrics := aggregateOutcomes(outcomes)
	snnWinMetrics := aggregateOutcomes(snnWinOutcomes)
	// Design §2 primary definitions: incremental_gold_hit and
	// activation_only_gold_hit_rate are computed on Q_snnwin.
	metrics.IncrementalGoldHit = snnWinMetrics.IncrementalGoldHit
	metrics.ActivationOnlyGoldHitRate = snnWinMetrics.ActivationOnlyGoldHitRate

	byStratum := make(map[string]MetricSet)
	for stratum, stratumOutcomes := range byStratumOutcomes {
		byStratum[stratum] = aggregateOutcomes(stratumOutcomes)
	}

	diffs := make([]float64, 0, len(snnWinOutcomes))
	b, c := 0, 0
	for _, o := range snnWinOutcomes {
		switch {
		case o.onHit && !o.offHit:
			diffs = append(diffs, 1)
			b++
		case !o.onHit && o.offHit:
			diffs = append(diffs, -1)
			c++
		default:
			diffs = append(diffs, 0)
		}
	}
	bootCI := BootstrapCI{
		Resamples: opts.Bootstrap,
		Seed:      opts.Seed,
		Method:    "paired case bootstrap over snn_win; percentile 95% CI (2.5th/97.5th) of the mean paired gold-hit difference",
	}
	if len(diffs) > 0 {
		if lo, hi, ok := pairedBootstrapCI(diffs, opts.Seed, opts.Bootstrap); ok {
			bootCI.Lower = &lo
			bootCI.Upper = &hi
			bootCI.ValidResamples = opts.Bootstrap
		}
	}
	p := mcnemarExactP(b, c)
	stats := Statistics{
		IncrementalGoldHitBootstrap: bootCI,
		McNemarExact: McNemarExact{
			BOnOnly:    b,
			COffOnly:   c,
			Discordant: b + c,
			PValue:     p,
			Alpha:      0.05,
			RejectNull: p < 0.05,
			Method:     "two-sided exact McNemar test on discordant snn_win pairs (binomial n=b+c, p=0.5)",
		},
	}

	sample := SampleSummary{
		TotalCases:       total,
		ByStratum:        byStratumCounts,
		SampleSufficient: sampleSufficient,
	}
	thresholdEval := evaluateThresholds(metrics, snnWinMetrics, stats, sample)
	return &Summary{
		Protocol:            protocol,
		Sample:              sample,
		Metrics:             metrics,
		ByStratum:           byStratum,
		Statistics:          stats,
		ThresholdEvaluation: thresholdEval,
	}, nil
}

func buildCaseOutcome(c EvalCase, on, off CallRecord) caseOutcome {
	gold := make(map[string]bool, len(c.GoldKnowledgeIDs))
	for _, id := range c.GoldKnowledgeIDs {
		gold[id] = true
	}
	relevant := make(map[string]bool, len(c.GoldKnowledgeIDs)+len(c.AcceptableExtraIDs))
	for _, id := range c.GoldKnowledgeIDs {
		relevant[id] = true
	}
	for _, id := range c.AcceptableExtraIDs {
		relevant[id] = true
	}
	mustNot := make(map[string]bool, len(c.MustNotIDs))
	for _, id := range c.MustNotIDs {
		mustNot[id] = true
	}
	onIDs := make(map[string]bool, len(on.Results))
	for _, r := range on.Results {
		onIDs[r.KnowledgeID] = true
	}
	offIDs := make(map[string]bool, len(off.Results))
	for _, r := range off.Results {
		offIDs[r.KnowledgeID] = true
	}
	o := caseOutcome{
		onIDs:      onIDs,
		offIDs:     offIDs,
		latencyOn:  observedLatencyMS(on),
		latencyOff: observedLatencyMS(off),
	}
	aoSeen := map[string]bool{}
	for _, r := range on.Results {
		if !r.ActivationOnly {
			continue
		}
		if aoSeen[r.KnowledgeID] {
			continue
		}
		aoSeen[r.KnowledgeID] = true
		o.aoIDs = append(o.aoIDs, r.KnowledgeID)
		if gold[r.KnowledgeID] {
			o.aoGoldHit = true
		}
		if relevant[r.KnowledgeID] {
			o.aoRelevant++
		}
	}
	onGold, offGold := 0, 0
	for id := range gold {
		if onIDs[id] {
			onGold++
		}
		if offIDs[id] {
			offGold++
		}
	}
	o.onHit = onGold > 0
	o.offHit = offGold > 0
	o.onRecall = float64(onGold) / float64(len(gold))
	o.offRecall = float64(offGold) / float64(len(gold))
	for id := range mustNot {
		if onIDs[id] {
			o.mustOn = true
		}
		if offIDs[id] {
			o.mustOff = true
		}
	}
	return o
}

func aggregateOutcomes(outcomes []caseOutcome) MetricSet {
	ms := MetricSet{Cases: len(outcomes)}
	var onHits, offHits, onRecallSum, offRecallSum, diffs float64
	var aoGoldHits, aoTotal, aoRelevant, exposed, mustOn, mustOff float64
	latOn := make([]float64, 0, len(outcomes))
	latOff := make([]float64, 0, len(outcomes))
	for _, o := range outcomes {
		if o.onHit {
			onHits++
		}
		if o.offHit {
			offHits++
		}
		onRecallSum += o.onRecall
		offRecallSum += o.offRecall
		switch {
		case o.onHit && !o.offHit:
			diffs++
		case !o.onHit && o.offHit:
			diffs--
		}
		if o.aoGoldHit {
			aoGoldHits++
		}
		aoTotal += float64(len(o.aoIDs))
		aoRelevant += float64(o.aoRelevant)
		if len(o.aoIDs) > 0 {
			exposed++
		}
		if o.mustOn {
			mustOn++
		}
		if o.mustOff {
			mustOff++
		}
		latOn = append(latOn, o.latencyOn)
		latOff = append(latOff, o.latencyOff)
	}
	n := float64(len(outcomes))
	ms.GoldHitOn = newMetric(onHits, n)
	ms.GoldHitOff = newMetric(offHits, n)
	ms.GoldRecallOn = newMetric(onRecallSum, n)
	ms.GoldRecallOff = newMetric(offRecallSum, n)
	ms.IncrementalGoldHit = newMetric(diffs, n)
	ms.ActivationOnlyGoldHitRate = newMetric(aoGoldHits, n)
	ms.ActivationOnlyPrecision = newMetric(aoRelevant, aoTotal)
	ms.ActivationOnlyExposureRate = newMetric(exposed, n)
	ms.MustNotHitOn = newMetric(mustOn, n)
	ms.MustNotHitOff = newMetric(mustOff, n)
	ms.LatencyOn = latencyStats(latOn)
	ms.LatencyOff = latencyStats(latOff)
	return ms
}

func latencyStats(values []float64) LatencyStats {
	if len(values) == 0 {
		return LatencyStats{N: 0}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	p50 := percentile(sorted, 0.50)
	p95 := percentile(sorted, 0.95)
	return LatencyStats{N: len(sorted), P50MS: &p50, P95MS: &p95}
}

// observedLatencyMS picks the server-internal retrieval+activation duration
// when the API reports it (SNN-V design latency metric), falling back to the
// client-observed HTTP round trip for older servers or replayed call files.
func observedLatencyMS(rec CallRecord) float64 {
	if rec.ServerElapsedMS > 0 {
		return rec.ServerElapsedMS
	}
	return rec.LatencyMS
}

func evaluateThresholds(metrics, snnWin MetricSet, stats Statistics, sample SampleSummary) ThresholdEvaluation {
	th := LockedThresholds()
	checks := make([]ThresholdCheck, 0, 7)
	addSampleCheck := func(name, desc, threshold string, actual, minimum int) {
		status := CheckStatusPass
		reason := ""
		if actual < minimum {
			status = CheckStatusInsufficient
			reason = fmt.Sprintf("sample size %d is below the required minimum %d", actual, minimum)
		}
		v := float64(actual)
		checks = append(checks, ThresholdCheck{Name: name, Description: desc, Threshold: threshold, Actual: &v, Status: status, Reason: reason})
	}
	addSampleCheck("sample_sufficiency_snn_win", "Minimum number of held-out snn_win cases", ">= 30 cases", snnWin.Cases, th.SNNWinMinCases)
	addSampleCheck("sample_sufficiency_total", "Minimum total number of held-out cases", ">= 60 cases", sample.TotalCases, th.TotalMinCases)

	addValueCheck := func(name, desc, threshold string, actual *float64, passWhen func(float64) bool) {
		chk := ThresholdCheck{Name: name, Description: desc, Threshold: threshold, Actual: actual}
		if actual == nil {
			chk.Status = CheckStatusInsufficient
			chk.Reason = "denominator is zero (null metric); no conclusion can be drawn from empty data"
		} else if passWhen(*actual) {
			chk.Status = CheckStatusPass
		} else {
			chk.Status = CheckStatusFail
			chk.Reason = fmt.Sprintf("observed %.4f does not satisfy %s", *actual, threshold)
		}
		checks = append(checks, chk)
	}
	addValueCheck("activation_only_exposure_rate", "snn_win activation-only exposure rate (G1)", ">= 0.50", snnWin.ActivationOnlyExposureRate.Value, func(v float64) bool {
		return v+floatEpsilon >= th.ActivationOnlyExposureRateMin
	})
	addValueCheck("activation_only_gold_hit_rate", "snn_win activation-only gold hit rate (G1 primary)", ">= 0.30", snnWin.ActivationOnlyGoldHitRate.Value, func(v float64) bool {
		return v+floatEpsilon >= th.ActivationOnlyGoldHitRateMin
	})

	// incremental_gold_hit needs both the point estimate and the bootstrap CI
	// lower bound.
	inc := ThresholdCheck{
		Name:        "incremental_gold_hit",
		Description: "Paired incremental gold hit on snn_win with paired bootstrap 95% CI",
		Threshold:   ">= 0.20 and 95% CI lower > 0",
		Actual:      metrics.IncrementalGoldHit.Value,
	}
	switch {
	case metrics.IncrementalGoldHit.Value == nil:
		inc.Status = CheckStatusInsufficient
		inc.Reason = "no snn_win cases or no paired gold-hit data (null metric)"
	case stats.IncrementalGoldHitBootstrap.Lower == nil:
		inc.Status = CheckStatusInsufficient
		inc.Reason = "bootstrap 95% CI unavailable"
	case *metrics.IncrementalGoldHit.Value+floatEpsilon >= th.IncrementalGoldHitMin && *stats.IncrementalGoldHitBootstrap.Lower > 0:
		inc.Status = CheckStatusPass
	default:
		inc.Status = CheckStatusFail
		inc.Reason = fmt.Sprintf("observed %.4f with 95%% CI lower %.4f does not satisfy >= 0.20 and lower > 0", *metrics.IncrementalGoldHit.Value, *stats.IncrementalGoldHitBootstrap.Lower)
	}
	checks = append(checks, inc)

	addValueCheck("activation_only_precision", "Activation-only precision over all activation-only on-arm items (G1)", ">= 0.50", metrics.ActivationOnlyPrecision.Value, func(v float64) bool {
		return v+floatEpsilon >= th.ActivationOnlyPrecisionMin
	})
	addValueCheck("latency_p95_on_ms", "Activation-on latency P95 observed by the client (G1)", "<= 50 ms", metrics.LatencyOn.P95MS, func(v float64) bool {
		return v <= th.LatencyP95MaxMS+floatEpsilon
	})

	pass := true
	failed := make([]string, 0)
	insufficient := make([]string, 0)
	for _, c := range checks {
		switch c.Status {
		case CheckStatusPass:
		case CheckStatusFail:
			pass = false
			failed = append(failed, c.Name)
		case CheckStatusInsufficient:
			pass = false
			insufficient = append(insufficient, c.Name)
		}
	}
	status := CheckStatusFail
	if pass {
		status = CheckStatusPass
	} else if len(insufficient) > 0 && len(failed) == 0 {
		status = CheckStatusInsufficient
	}
	notes := make([]string, 0)
	if sample.ByStratum[StratumAlreadyHit] < 10 {
		notes = append(notes, fmt.Sprintf("design §1.2 also locks a held-out minimum of >=10 already_hit cases; this run has %d (informational, not part of the SNN-V4 gating rule)", sample.ByStratum[StratumAlreadyHit]))
	}
	if sample.ByStratum[StratumNoRelation] < 10 {
		notes = append(notes, fmt.Sprintf("design §1.2 also locks a held-out minimum of >=10 no_relation cases; this run has %d (informational, not part of the SNN-V4 gating rule)", sample.ByStratum[StratumNoRelation]))
	}
	return ThresholdEvaluation{
		Informational:      true,
		Note:               "Locked G1 thresholds are informational only: SNN-V is an independent value gate and does not block G1/G2/G4. Sample sufficiency requires at least 30 snn_win and at least 60 total held-out cases. Thresholds are not a substitute for real R-07 data or the online A/B.",
		Pass:               pass,
		InsufficientData:   len(insufficient) > 0,
		SampleSufficient:   sample.SampleSufficient,
		Status:             status,
		Checks:             checks,
		FailedChecks:       failed,
		InsufficientChecks: insufficient,
		AdditionalNotes:    notes,
	}
}
