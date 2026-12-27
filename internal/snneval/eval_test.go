package snneval

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

func testProtocol(cases int) Protocol {
	return NewProtocol("http://user:secret@127.0.0.1:8080/base?token=abc", "evalset.jsonl", "deadbeef", cases, DefaultSeed, 200, DefaultTopK)
}

func mkCall(c EvalCase, arm string, items []SearchResult, latency float64) CallRecord {
	return NewCallRecord(c, arm, arm == "on", 1, SearchResponse{SearchID: "srch_" + c.CaseID + "_" + arm, Results: items}, latency)
}

func mustEvaluate(t *testing.T, cases []EvalCase, calls []CallRecord, opts EvalOptions) *Summary {
	t.Helper()
	if opts.Bootstrap == 0 {
		opts.Bootstrap = 200
	}
	if opts.Seed == 0 {
		opts.Seed = DefaultSeed
	}
	s, err := Evaluate(cases, calls, testProtocol(len(cases)), opts)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return s
}

func assertMetric(t *testing.T, name string, m MetricValue, wantValue float64, wantNum, wantDen float64, wantNull bool) {
	t.Helper()
	if wantNull {
		if m.Value != nil {
			t.Fatalf("%s value = %v, want null", name, *m.Value)
		}
	} else if m.Value == nil {
		t.Fatalf("%s value = null, want %v", name, wantValue)
	} else if math.Abs(*m.Value-wantValue) > 1e-9 {
		t.Fatalf("%s value = %v, want %v", name, *m.Value, wantValue)
	}
	if math.Abs(m.Numerator-wantNum) > 1e-9 || math.Abs(m.Denominator-wantDen) > 1e-9 {
		t.Fatalf("%s numerator/denominator = %v/%v, want %v/%v", name, m.Numerator, m.Denominator, wantNum, wantDen)
	}
}

func TestEvaluateMetricsFormulas(t *testing.T) {
	cases := []EvalCase{
		{CaseID: "s1", Stratum: StratumSNNWin, Query: "SECRET_QUERY_ONE", GoldKnowledgeIDs: []string{"g1", "g2"}, AcceptableExtraIDs: []string{"a1"}, MustNotIDs: []string{"m1"}},
		{CaseID: "s2", Stratum: StratumSNNWin, Query: "SECRET_QUERY_TWO", GoldKnowledgeIDs: []string{"g3"}},
		{CaseID: "s3", Stratum: StratumAlreadyHit, Query: "SECRET_QUERY_THREE", GoldKnowledgeIDs: []string{"g4"}},
	}
	calls := []CallRecord{
		mkCall(cases[0], "on", []SearchResult{{KnowledgeID: "b1", Score: 0.9}, {KnowledgeID: "g1", ActivationOnly: true}, {KnowledgeID: "a1", ActivationOnly: true}}, 10),
		mkCall(cases[0], "off", []SearchResult{{KnowledgeID: "b1", Score: 0.9}, {KnowledgeID: "m1"}}, 20),
		mkCall(cases[1], "on", []SearchResult{{KnowledgeID: "g3", Score: 0.8}}, 30),
		mkCall(cases[1], "off", nil, 40),
		mkCall(cases[2], "on", []SearchResult{{KnowledgeID: "b4", Score: 0.7}, {KnowledgeID: "a2", ActivationOnly: true}}, 50),
		mkCall(cases[2], "off", []SearchResult{{KnowledgeID: "g4", Score: 0.6}}, 60),
	}
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: 7, Bootstrap: 200})

	assertMetric(t, "gold_hit_on", s.Metrics.GoldHitOn, 2.0/3.0, 2, 3, false)
	assertMetric(t, "gold_hit_off", s.Metrics.GoldHitOff, 1.0/3.0, 1, 3, false)
	assertMetric(t, "gold_recall_on", s.Metrics.GoldRecallOn, 0.5, 1.5, 3, false)
	assertMetric(t, "gold_recall_off", s.Metrics.GoldRecallOff, 1.0/3.0, 1, 3, false)
	assertMetric(t, "incremental_gold_hit", s.Metrics.IncrementalGoldHit, 1.0, 2, 2, false)
	assertMetric(t, "activation_only_gold_hit_rate", s.Metrics.ActivationOnlyGoldHitRate, 0.5, 1, 2, false)
	assertMetric(t, "activation_only_precision", s.Metrics.ActivationOnlyPrecision, 2.0/3.0, 2, 3, false)
	assertMetric(t, "activation_only_exposure_rate", s.Metrics.ActivationOnlyExposureRate, 2.0/3.0, 2, 3, false)
	assertMetric(t, "must_not_hit_on", s.Metrics.MustNotHitOn, 0, 0, 3, false)
	assertMetric(t, "must_not_hit_off", s.Metrics.MustNotHitOff, 1.0/3.0, 1, 3, false)

	if s.Metrics.LatencyOn.N != 3 || *s.Metrics.LatencyOn.P50MS != 30 || math.Abs(*s.Metrics.LatencyOn.P95MS-48) > 1e-9 {
		t.Fatalf("latency on = %+v, want n=3 p50=30 p95=48", s.Metrics.LatencyOn)
	}
	if s.Metrics.LatencyOff.N != 3 || *s.Metrics.LatencyOff.P50MS != 40 || math.Abs(*s.Metrics.LatencyOff.P95MS-58) > 1e-9 {
		t.Fatalf("latency off = %+v, want n=3 p50=40 p95=58", s.Metrics.LatencyOff)
	}

	// snn_win stratum.
	snn := s.ByStratum[StratumSNNWin]
	if snn.Cases != 2 {
		t.Fatalf("snn_win cases = %d", snn.Cases)
	}
	assertMetric(t, "snn.gold_hit_on", snn.GoldHitOn, 1, 2, 2, false)
	assertMetric(t, "snn.gold_hit_off", snn.GoldHitOff, 0, 0, 2, false)
	assertMetric(t, "snn.incremental", snn.IncrementalGoldHit, 1, 2, 2, false)
	assertMetric(t, "snn.ao_gold_hit", snn.ActivationOnlyGoldHitRate, 0.5, 1, 2, false)
	assertMetric(t, "snn.ao_precision", snn.ActivationOnlyPrecision, 1, 2, 2, false)
	assertMetric(t, "snn.exposure", snn.ActivationOnlyExposureRate, 0.5, 1, 2, false)
	ah := s.ByStratum[StratumAlreadyHit]
	assertMetric(t, "already_hit.incremental", ah.IncrementalGoldHit, -1, -1, 1, false)
	assertMetric(t, "already_hit.ao_precision", ah.ActivationOnlyPrecision, 0, 0, 1, false)

	// Paired bootstrap over [1,1] is exactly [1,1]; McNemar b=2,c=0 => p=0.5.
	boot := s.Statistics.IncrementalGoldHitBootstrap
	if boot.Lower == nil || boot.Upper == nil || *boot.Lower != 1 || *boot.Upper != 1 || boot.ValidResamples != 200 {
		t.Fatalf("bootstrap = %+v", boot)
	}
	if s.Statistics.McNemarExact.BOnOnly != 2 || s.Statistics.McNemarExact.COffOnly != 0 || s.Statistics.McNemarExact.PValue != 0.5 {
		t.Fatalf("mcnemar = %+v", s.Statistics.McNemarExact)
	}

	// Sample is below the locked minimums, so thresholds are insufficient even
	// though every metric threshold passes.
	te := s.ThresholdEvaluation
	if !te.Informational || te.Pass || !te.InsufficientData || te.Status != CheckStatusInsufficient {
		t.Fatalf("threshold eval = %+v", te)
	}
	if len(te.FailedChecks) != 0 {
		t.Fatalf("failed checks = %v, want none", te.FailedChecks)
	}
	joinedInsuff := strings.Join(te.InsufficientChecks, ",")
	if !strings.Contains(joinedInsuff, "sample_sufficiency_snn_win") || !strings.Contains(joinedInsuff, "sample_sufficiency_total") {
		t.Fatalf("insufficient checks = %v", te.InsufficientChecks)
	}

	// Query text must never appear in the report or serialized summary.
	report := RenderReport(s)
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRET_QUERY_ONE", "SECRET_QUERY_TWO", "SECRET_QUERY_THREE"} {
		if strings.Contains(report, secret) {
			t.Fatalf("report leaked query %q", secret)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatalf("summary leaked query %q", secret)
		}
	}
}

func TestEvaluateUsesServerElapsedMSWhenReported(t *testing.T) {
	cases := []EvalCase{{CaseID: "s1", Stratum: StratumSNNWin, Query: "q", GoldKnowledgeIDs: []string{"g1"}}}
	onResp := SearchResponse{SearchID: "srch_on", Results: []SearchResult{{KnowledgeID: "g1"}}, ServerElapsedMS: 7.5}
	offResp := SearchResponse{SearchID: "srch_off", Results: []SearchResult{{KnowledgeID: "g1"}}}
	calls := []CallRecord{
		NewCallRecord(cases[0], "on", true, 1, onResp, 100),   // server timing preferred over client RTT
		NewCallRecord(cases[0], "off", false, 2, offResp, 20), // fallback to client RTT when absent
	}
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: 7, Bootstrap: 200})
	if s.Metrics.LatencyOn.N != 1 || s.Metrics.LatencyOn.P50MS == nil || *s.Metrics.LatencyOn.P50MS != 7.5 {
		t.Fatalf("on latency = %+v, want server 7.5", s.Metrics.LatencyOn)
	}
	if s.Metrics.LatencyOff.N != 1 || s.Metrics.LatencyOff.P50MS == nil || *s.Metrics.LatencyOff.P50MS != 20 {
		t.Fatalf("off latency = %+v, want client fallback 20", s.Metrics.LatencyOff)
	}
}

func TestThresholdEvaluationPassesWithSufficientSample(t *testing.T) {
	cases, calls := thresholdFixture(t, 30, 30, 15)
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: DefaultSeed, Bootstrap: 500})
	te := s.ThresholdEvaluation
	if !te.Pass || te.InsufficientData || te.Status != CheckStatusPass || !te.SampleSufficient {
		t.Fatalf("threshold eval = pass:%t insuff:%t status:%s sample:%t failed:%v insuffChecks:%v", te.Pass, te.InsufficientData, te.Status, te.SampleSufficient, te.FailedChecks, te.InsufficientChecks)
	}
	if len(te.FailedChecks) != 0 || len(te.InsufficientChecks) != 0 {
		t.Fatalf("failed=%v insufficient=%v", te.FailedChecks, te.InsufficientChecks)
	}
	// 15/30 snn_win AO items, 30 already_hit cases, 10ms latency everywhere.
	if got := *s.Metrics.IncrementalGoldHit.Value; math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("incremental = %v, want 0.5", got)
	}
	if got := *s.ByStratum[StratumSNNWin].ActivationOnlyExposureRate.Value; math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("snn_win exposure = %v, want 0.5", got)
	}
	// no_relation is missing; design §1.2 minimum is reported as an
	// informational note but does not fail the SNN-V4 gating rule.
	if len(te.AdditionalNotes) != 1 || !strings.Contains(te.AdditionalNotes[0], "no_relation") {
		t.Fatalf("additional notes = %v", te.AdditionalNotes)
	}
	report := RenderReport(s)
	for _, want := range []string{"Thresholds are informational only", "Sample sufficiency requires at least 30 `snn_win` cases and at least 60 held-out cases", "Result: **PASS**"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q", want)
		}
	}
}

func TestThresholdEvaluationFailsBelowExposure(t *testing.T) {
	cases, calls := thresholdFixture(t, 30, 30, 14)
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: DefaultSeed, Bootstrap: 500})
	te := s.ThresholdEvaluation
	if te.Pass || te.InsufficientData || te.Status != CheckStatusFail {
		t.Fatalf("threshold eval = pass:%t insuff:%t status:%s", te.Pass, te.InsufficientData, te.Status)
	}
	if len(te.FailedChecks) != 1 || te.FailedChecks[0] != "activation_only_exposure_rate" {
		t.Fatalf("failed checks = %v, want [activation_only_exposure_rate]", te.FailedChecks)
	}
}

func TestThresholdEvaluationInsufficientSample(t *testing.T) {
	cases, calls := thresholdFixture(t, 29, 30, 15) // total 59, snn_win 29
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: DefaultSeed, Bootstrap: 500})
	te := s.ThresholdEvaluation
	if te.Pass || !te.InsufficientData || te.Status != CheckStatusInsufficient || te.SampleSufficient {
		t.Fatalf("threshold eval = pass:%t insuff:%t status:%s sample:%t", te.Pass, te.InsufficientData, te.Status, te.SampleSufficient)
	}
	joined := strings.Join(te.InsufficientChecks, ",")
	if !strings.Contains(joined, "sample_sufficiency_snn_win") || !strings.Contains(joined, "sample_sufficiency_total") {
		t.Fatalf("insufficient checks = %v", te.InsufficientChecks)
	}
	if len(te.FailedChecks) != 0 {
		t.Fatalf("failed checks = %v, want none", te.FailedChecks)
	}
}

func TestEmptyDenominatorsEmitNullAndShowDenominator(t *testing.T) {
	cases := []EvalCase{
		{CaseID: "a1", Stratum: StratumAlreadyHit, Query: "q", GoldKnowledgeIDs: []string{"g1"}},
	}
	calls := []CallRecord{
		mkCall(cases[0], "on", []SearchResult{{KnowledgeID: "g1"}}, 5),
		mkCall(cases[0], "off", []SearchResult{{KnowledgeID: "g1"}}, 7),
	}
	s := mustEvaluate(t, cases, calls, EvalOptions{Seed: 3, Bootstrap: 100})
	assertMetric(t, "incremental_gold_hit", s.Metrics.IncrementalGoldHit, 0, 0, 0, true)
	assertMetric(t, "activation_only_gold_hit_rate", s.Metrics.ActivationOnlyGoldHitRate, 0, 0, 0, true)
	assertMetric(t, "activation_only_precision", s.Metrics.ActivationOnlyPrecision, 0, 0, 0, true)
	assertMetric(t, "exposure", s.Metrics.ActivationOnlyExposureRate, 0, 0, 1, false)
	assertMetric(t, "gold_hit_on", s.Metrics.GoldHitOn, 1, 1, 1, false)
	if s.Metrics.LatencyOn.N != 1 || *s.Metrics.LatencyOn.P95MS != 5 {
		t.Fatalf("latency on = %+v", s.Metrics.LatencyOn)
	}
	if s.Statistics.IncrementalGoldHitBootstrap.Lower != nil || s.Statistics.IncrementalGoldHitBootstrap.Upper != nil {
		t.Fatalf("bootstrap CI should be null: %+v", s.Statistics.IncrementalGoldHitBootstrap)
	}
	if s.Statistics.McNemarExact.PValue != 1 || s.Statistics.McNemarExact.Discordant != 0 {
		t.Fatalf("mcnemar = %+v", s.Statistics.McNemarExact)
	}
	// Exposure uses snn_win stratum (zero cases) -> null / insufficient, not 0.
	te := s.ThresholdEvaluation
	if te.Pass || !te.InsufficientData {
		t.Fatalf("threshold eval = %+v", te)
	}
	for _, name := range []string{"activation_only_exposure_rate", "activation_only_gold_hit_rate", "incremental_gold_hit", "activation_only_precision"} {
		found := false
		for _, c := range te.Checks {
			if c.Name == name {
				found = true
				if c.Status != CheckStatusInsufficient || c.Actual != nil {
					t.Fatalf("check %s = %+v, want insufficient with null actual", name, c)
				}
			}
		}
		if !found {
			t.Fatalf("missing check %s", name)
		}
	}
	report := RenderReport(s)
	for _, want := range []string{"null (numerator=0, denominator=0)", "P50=5.00 ms, P95=5.00 ms (n=1)"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"incremental_gold_hit":{"value":null,"numerator":0,"denominator":0}`) {
		t.Fatalf("summary should emit explicit null metric: %s", raw)
	}
}

func TestEvaluateEmptyInputs(t *testing.T) {
	s := mustEvaluate(t, nil, nil, EvalOptions{Seed: 1, Bootstrap: 50})
	if s.Sample.TotalCases != 0 {
		t.Fatalf("total = %d", s.Sample.TotalCases)
	}
	if s.Metrics.Cases != 0 || s.Metrics.GoldHitOn.Value != nil || s.Metrics.LatencyOn.N != 0 || s.Metrics.LatencyOn.P50MS != nil {
		t.Fatalf("metrics = %+v", s.Metrics)
	}
	if s.Sample.SampleSufficient || s.ThresholdEvaluation.Pass || !s.ThresholdEvaluation.InsufficientData {
		t.Fatalf("sample/threshold = %+v / %+v", s.Sample, s.ThresholdEvaluation)
	}
	report := RenderReport(s)
	if !strings.Contains(report, "INSUFFICIENT_DATA") {
		t.Fatalf("report should render insufficient status:\n%s", report)
	}
}

func thresholdFixture(t *testing.T, snnWin, alreadyHit, aoCases int) ([]EvalCase, []CallRecord) {
	t.Helper()
	if aoCases > snnWin {
		t.Fatalf("aoCases %d > snnWin %d", aoCases, snnWin)
	}
	cases := make([]EvalCase, 0, snnWin+alreadyHit)
	calls := make([]CallRecord, 0, (snnWin+alreadyHit)*2)
	for i := 0; i < snnWin; i++ {
		c := EvalCase{CaseID: fmt.Sprintf("win-%d", i), Stratum: StratumSNNWin, Query: "q", GoldKnowledgeIDs: []string{fmt.Sprintf("gold-%d", i)}}
		cases = append(cases, c)
		on := []SearchResult{{KnowledgeID: fmt.Sprintf("seed-%d", i), Score: 0.9}}
		if i < aoCases {
			on = append(on, SearchResult{KnowledgeID: fmt.Sprintf("gold-%d", i), ActivationOnly: true, ActivationScore: 0.5})
		}
		calls = append(calls,
			mkCall(c, "on", on, 10),
			mkCall(c, "off", []SearchResult{{KnowledgeID: fmt.Sprintf("seed-%d", i), Score: 0.9}}, 10),
		)
	}
	for i := 0; i < alreadyHit; i++ {
		c := EvalCase{CaseID: fmt.Sprintf("hit-%d", i), Stratum: StratumAlreadyHit, Query: "q", GoldKnowledgeIDs: []string{fmt.Sprintf("ah-%d", i)}}
		cases = append(cases, c)
		items := []SearchResult{{KnowledgeID: fmt.Sprintf("ah-%d", i), Score: 0.9}}
		calls = append(calls, mkCall(c, "on", items, 10), mkCall(c, "off", items, 10))
	}
	return cases, calls
}

func TestEvaluateValidatesCalls(t *testing.T) {
	cases := []EvalCase{{CaseID: "c1", Stratum: StratumSNNWin, Query: "q", GoldKnowledgeIDs: []string{"g"}}}
	on := mkCall(cases[0], "on", nil, 1)
	off := mkCall(cases[0], "off", nil, 1)

	if _, err := Evaluate(cases, []CallRecord{on}, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 10}); err == nil || !strings.Contains(err.Error(), "missing the off-arm") {
		t.Fatalf("missing off err = %v", err)
	}
	dup := append([]CallRecord{on, on, off}, []CallRecord{}...)
	if _, err := Evaluate(cases, dup, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 10}); err == nil || !strings.Contains(err.Error(), "duplicate on-arm") {
		t.Fatalf("duplicate on err = %v", err)
	}
	badFlag := on
	badFlag.ActivationEnabled = false
	if _, err := Evaluate(cases, []CallRecord{badFlag, off}, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 10}); err == nil || !strings.Contains(err.Error(), "activation_enabled=true") {
		t.Fatalf("bad flag err = %v", err)
	}
	unknown := on
	unknown.CaseID = "ghost"
	if _, err := Evaluate(cases, []CallRecord{unknown, off}, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 10}); err == nil || !strings.Contains(err.Error(), "unknown case_id") {
		t.Fatalf("unknown case err = %v", err)
	}
	badArm := on
	badArm.Arm = "maybe"
	if _, err := Evaluate(cases, []CallRecord{badArm, off}, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 10}); err == nil || !strings.Contains(err.Error(), "invalid arm") {
		t.Fatalf("bad arm err = %v", err)
	}
	if _, err := Evaluate(cases, []CallRecord{on, off}, testProtocol(1), EvalOptions{Seed: 1, Bootstrap: 0}); err == nil || !strings.Contains(err.Error(), "bootstrap") {
		t.Fatalf("bootstrap 0 err = %v", err)
	}
}

func TestBootstrapDeterministicAndAllOnes(t *testing.T) {
	values := []float64{1, 0, 1, 1, 0, 0, 1, 0, 0, 1, 0, 1, 1, 0, 1, 0, 0, 1, 0, 1}
	lo1, hi1, ok := pairedBootstrapCI(values, 42, 500)
	lo2, hi2, ok2 := pairedBootstrapCI(values, 42, 500)
	if !ok || !ok2 || lo1 != lo2 || hi1 != hi2 {
		t.Fatalf("bootstrap not deterministic: (%v,%v) vs (%v,%v)", lo1, hi1, lo2, hi2)
	}
	if lo1 > 0.5 || hi1 < 0.5 {
		t.Fatalf("CI [%v,%v] should cover point estimate 0.5", lo1, hi1)
	}
	lo, hi, ok := pairedBootstrapCI([]float64{1, 1, 1}, 42, 100)
	if !ok || lo != 1 || hi != 1 {
		t.Fatalf("all-ones bootstrap = [%v,%v] ok=%t", lo, hi, ok)
	}
	if _, _, ok := pairedBootstrapCI(nil, 1, 10); ok {
		t.Fatal("empty bootstrap should not be ok")
	}
}

func TestBootstrapDeterministicInEvaluate(t *testing.T) {
	cases, calls := thresholdFixture(t, 30, 0, 15)
	opts := EvalOptions{Seed: DefaultSeed, Bootstrap: 2000}
	s1 := mustEvaluate(t, cases, calls, opts)
	s2 := mustEvaluate(t, cases, calls, opts)
	if !reflect.DeepEqual(s1.Statistics, s2.Statistics) {
		t.Fatalf("statistics not deterministic:\n%+v\n%+v", s1.Statistics, s2.Statistics)
	}
	if !reflect.DeepEqual(s1.Metrics, s2.Metrics) {
		t.Fatalf("metrics not deterministic")
	}
}

func TestMcNemarExact(t *testing.T) {
	cases := []struct {
		b, c int
		want float64
	}{
		{0, 0, 1},
		{1, 0, 1},
		{2, 0, 0.5},
		{5, 0, 0.0625},
		{6, 0, 0.03125},
		{1, 1, 1},
	}
	for _, tc := range cases {
		if got := mcnemarExactP(tc.b, tc.c); math.Abs(got-tc.want) > 1e-12 {
			t.Fatalf("mcnemarExactP(%d,%d) = %v, want %v", tc.b, tc.c, got, tc.want)
		}
	}
	if a, b := mcnemarExactP(6, 1), mcnemarExactP(1, 6); math.Abs(a-b) > 1e-12 {
		t.Fatalf("mcnemar not symmetric: %v vs %v", a, b)
	}
}

func TestPercentileLinearInterpolation(t *testing.T) {
	vals := []float64{10, 20, 30, 40}
	if got := percentile(vals, 0.50); got != 25 {
		t.Fatalf("p50 = %v, want 25", got)
	}
	if got := percentile(vals, 0.95); math.Abs(got-38.5) > 1e-9 {
		t.Fatalf("p95 = %v, want 38.5", got)
	}
	if got := percentile([]float64{7}, 0.95); got != 7 {
		t.Fatalf("single p95 = %v", got)
	}
	if !math.IsNaN(percentile(nil, 0.5)) {
		t.Fatal("empty percentile should be NaN")
	}
}

func TestProtocolSanitizationAndThresholdsCopied(t *testing.T) {
	p := testProtocol(60)
	if strings.Contains(p.BaseURL, "secret") || strings.Contains(p.BaseURL, "token") || strings.Contains(p.BaseURL, "user") {
		t.Fatalf("base URL not sanitized: %q", p.BaseURL)
	}
	if p.BaseURL != "http://127.0.0.1:8080/base" {
		t.Fatalf("base URL = %q", p.BaseURL)
	}
	if p.Thresholds != LockedThresholds() {
		t.Fatalf("thresholds = %+v", p.Thresholds)
	}
	if !p.ThresholdsInformational || p.Endpoint != "POST /api/agent/search" {
		t.Fatalf("protocol = %+v", p)
	}
	if p.Seed != DefaultSeed || p.BootstrapResamples != 200 || p.TopK != DefaultTopK {
		t.Fatalf("protocol run fields = %+v", p)
	}
}
