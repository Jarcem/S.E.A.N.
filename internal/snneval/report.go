package snneval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Artifact file names written by the run subcommand.
const (
	CallsFile    = "calls.jsonl"
	ReportFile   = "report.md"
	SummaryFile  = "summary.json"
	ProtocolFile = "protocol.json"
)

// WriteRunArtifacts writes protocol.json, calls.jsonl, summary.json and
// report.md into outDir. calls.jsonl is the only artifact that contains query
// text; summary.json/report.md/protocol.json never contain query text or API
// keys.
func WriteRunArtifacts(outDir string, calls []CallRecord, summary *Summary) error {
	if summary == nil {
		return fmt.Errorf("summary is required")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory %s: %w", outDir, err)
	}
	if err := writeJSONFile(filepath.Join(outDir, ProtocolFile), summary.Protocol); err != nil {
		return err
	}
	if calls == nil {
		calls = []CallRecord{}
	}
	var buf bytes.Buffer
	for _, c := range calls {
		line, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("marshal call record for case %q arm %q: %w", c.CaseID, c.Arm, err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(outDir, CallsFile), buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", CallsFile, err)
	}
	if err := writeJSONFile(filepath.Join(outDir, SummaryFile), summary); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, ReportFile), []byte(RenderReport(summary)), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", ReportFile, err)
	}
	return nil
}

func writeJSONFile(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", filepath.Base(path), err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

func fmtNum(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "null"
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', 6, 64)
}

func formatMetric(m MetricValue) string {
	if m.Value == nil {
		return fmt.Sprintf("null (numerator=%s, denominator=%s)", fmtNum(m.Numerator), fmtNum(m.Denominator))
	}
	return fmt.Sprintf("%.4f (%s/%s)", *m.Value, fmtNum(m.Numerator), fmtNum(m.Denominator))
}

func formatLatency(l LatencyStats) string {
	if l.N == 0 || l.P50MS == nil || l.P95MS == nil {
		return "null (n=0)"
	}
	return fmt.Sprintf("P50=%.2f ms, P95=%.2f ms (n=%d)", *l.P50MS, *l.P95MS, l.N)
}

func formatLatencyCell(v *float64) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf("%.2f", *v)
}

// RenderReport renders the human-readable SNN-V4 offline eval report. It only
// consumes the summary (which contains no query text).
func RenderReport(s *Summary) string {
	var b strings.Builder
	p := s.Protocol
	te := s.ThresholdEvaluation
	fmt.Fprintf(&b, "# SNN-V4 Offline Paired Evaluation Report\n\n")
	fmt.Fprintf(&b, "- Generated: %s\n", p.GeneratedAt)
	fmt.Fprintf(&b, "- Evalset: `%s` (sha256 `%s`, %d cases)\n", p.EvalsetFile, p.EvalsetSHA256, p.Cases)
	fmt.Fprintf(&b, "- Endpoint: `POST /api/agent/search`; base URL `%s`\n", p.BaseURL)
	fmt.Fprintf(&b, "- Arms: activation on vs off; %s\n", p.CallOrder)
	fmt.Fprintf(&b, "- Top-k: %d; seed: %d; bootstrap resamples: %d\n\n", p.TopK, p.Seed, p.BootstrapResamples)

	fmt.Fprintf(&b, "> **Thresholds are informational only.** SNN-V is an independent value gate and does not block G1/G2/G4. Do not claim SNN value before passing with a sufficient held-out sample; real R-07 evalset, human reviews and the >=2-week online A/B remain external.\n>\n")
	fmt.Fprintf(&b, "> **Sample sufficiency requires at least 30 `snn_win` cases and at least 60 held-out cases in total.**\n\n")

	fmt.Fprintf(&b, "## Threshold evaluation (G1, informational)\n\n")
	fmt.Fprintf(&b, "- Result: **%s** (`pass=%t`, `insufficient_data=%t`, `sample_sufficient=%t`)\n", strings.ToUpper(te.Status), te.Pass, te.InsufficientData, te.SampleSufficient)
	fmt.Fprintf(&b, "- %s\n\n", te.Note)
	fmt.Fprintf(&b, "| Check | Threshold | Observed | Status |\n| --- | --- | --- | --- |\n")
	for _, c := range te.Checks {
		obs := "null"
		if c.Actual != nil {
			obs = fmtNum(*c.Actual)
		}
		status := c.Status
		if c.Reason != "" && c.Status != CheckStatusPass {
			status += " — " + c.Reason
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", c.Name, c.Threshold, obs, status)
	}
	b.WriteString("\n")
	if len(te.FailedChecks) > 0 {
		fmt.Fprintf(&b, "- Failed checks: %s\n", "`"+strings.Join(te.FailedChecks, "`, `")+"`")
	} else {
		b.WriteString("- Failed checks: (none)\n")
	}
	if len(te.InsufficientChecks) > 0 {
		fmt.Fprintf(&b, "- Insufficient-data checks: %s\n", "`"+strings.Join(te.InsufficientChecks, "`, `")+"`")
	} else {
		b.WriteString("- Insufficient-data checks: (none)\n")
	}
	for _, n := range te.AdditionalNotes {
		fmt.Fprintf(&b, "- Note: %s\n", n)
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "## Sample\n\n")
	fmt.Fprintf(&b, "| Stratum | Cases |\n| --- | --- |\n")
	strataOrder := []string{StratumSNNWin, StratumAlreadyHit, StratumNoRelation, StratumAmbiguous}
	for _, st := range strataOrder {
		fmt.Fprintf(&b, "| `%s` | %d |\n", st, s.Sample.ByStratum[st])
	}
	fmt.Fprintf(&b, "| **Total** | **%d** |\n\n", s.Sample.TotalCases)

	fmt.Fprintf(&b, "## Primary metrics (design §2)\n\n")
	fmt.Fprintf(&b, "Rates are fractions (multiply by 100 for percent). `(numerator/denominator)` shows the effective sample; a zero denominator yields `null`, never 0.\n\n")
	fmt.Fprintf(&b, "| Metric | Value |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| `gold_hit_on` (all cases) | %s |\n", formatMetric(s.Metrics.GoldHitOn))
	fmt.Fprintf(&b, "| `gold_hit_off` (all cases) | %s |\n", formatMetric(s.Metrics.GoldHitOff))
	fmt.Fprintf(&b, "| `gold_recall_on` (all cases) | %s |\n", formatMetric(s.Metrics.GoldRecallOn))
	fmt.Fprintf(&b, "| `gold_recall_off` (all cases) | %s |\n", formatMetric(s.Metrics.GoldRecallOff))
	fmt.Fprintf(&b, "| `incremental_gold_hit` (snn_win, on-off) | %s |\n", formatMetric(s.Metrics.IncrementalGoldHit))
	fmt.Fprintf(&b, "| `activation_only_gold_hit_rate` (snn_win) | %s |\n", formatMetric(s.Metrics.ActivationOnlyGoldHitRate))
	fmt.Fprintf(&b, "| `activation_only_precision` (all AO items) | %s |\n", formatMetric(s.Metrics.ActivationOnlyPrecision))
	fmt.Fprintf(&b, "| `activation_only_exposure_rate` (all cases) | %s |\n", formatMetric(s.Metrics.ActivationOnlyExposureRate))
	if snn, ok := s.ByStratum[StratumSNNWin]; ok {
		fmt.Fprintf(&b, "| `activation_only_exposure_rate` (snn_win, G1 check) | %s |\n", formatMetric(snn.ActivationOnlyExposureRate))
	} else {
		fmt.Fprintf(&b, "| `activation_only_exposure_rate` (snn_win, G1 check) | null (numerator=0, denominator=0) |\n")
	}
	fmt.Fprintf(&b, "| `must_not_hit_on` (all cases, supplementary) | %s |\n", formatMetric(s.Metrics.MustNotHitOn))
	fmt.Fprintf(&b, "| `must_not_hit_off` (all cases, supplementary) | %s |\n", formatMetric(s.Metrics.MustNotHitOff))
	b.WriteString("\n")

	fmt.Fprintf(&b, "### Latency (server-internal when reported, else client-observed, all cases)\n\n")
	fmt.Fprintf(&b, "| Arm | n | P50 (ms) | P95 (ms) |\n| --- | --- | --- | --- |\n")
	fmt.Fprintf(&b, "| on | %d | %s | %s |\n", s.Metrics.LatencyOn.N, formatLatencyCell(s.Metrics.LatencyOn.P50MS), formatLatencyCell(s.Metrics.LatencyOn.P95MS))
	fmt.Fprintf(&b, "| off | %d | %s | %s |\n\n", s.Metrics.LatencyOff.N, formatLatencyCell(s.Metrics.LatencyOff.P50MS), formatLatencyCell(s.Metrics.LatencyOff.P95MS))

	fmt.Fprintf(&b, "## Paired incremental gold hit (snn_win)\n\n")
	st := s.Statistics
	fmt.Fprintf(&b, "- Cases (n): %d\n", s.Sample.ByStratum[StratumSNNWin])
	fmt.Fprintf(&b, "- Incremental gold hit: %s\n", formatMetric(s.Metrics.IncrementalGoldHit))
	if st.IncrementalGoldHitBootstrap.Lower != nil && st.IncrementalGoldHitBootstrap.Upper != nil {
		fmt.Fprintf(&b, "- Paired bootstrap 95%% CI: [%.4f, %.4f] (resamples=%d, valid=%d, seed=%d)\n",
			*st.IncrementalGoldHitBootstrap.Lower, *st.IncrementalGoldHitBootstrap.Upper,
			st.IncrementalGoldHitBootstrap.Resamples, st.IncrementalGoldHitBootstrap.ValidResamples, st.IncrementalGoldHitBootstrap.Seed)
	} else {
		fmt.Fprintf(&b, "- Paired bootstrap 95%% CI: null (insufficient data; resamples=%d, seed=%d)\n", st.IncrementalGoldHitBootstrap.Resamples, st.IncrementalGoldHitBootstrap.Seed)
	}
	fmt.Fprintf(&b, "- McNemar exact (robustness): b(on-only)=%d, c(off-only)=%d, discordant=%d, two-sided p=%.6g (alpha=0.05, reject_null=%t)\n\n",
		st.McNemarExact.BOnOnly, st.McNemarExact.COffOnly, st.McNemarExact.Discordant, st.McNemarExact.PValue, st.McNemarExact.RejectNull)

	fmt.Fprintf(&b, "## Per-stratum breakdown\n\n")
	present := make([]string, 0, len(s.ByStratum))
	for _, name := range strataOrder {
		if _, ok := s.ByStratum[name]; ok {
			present = append(present, name)
		}
	}
	for _, name := range present {
		m := s.ByStratum[name]
		fmt.Fprintf(&b, "### `%s` (%d cases)\n\n", name, m.Cases)
		fmt.Fprintf(&b, "| Metric | Value |\n| --- | --- |\n")
		fmt.Fprintf(&b, "| `gold_hit_on` | %s |\n", formatMetric(m.GoldHitOn))
		fmt.Fprintf(&b, "| `gold_hit_off` | %s |\n", formatMetric(m.GoldHitOff))
		fmt.Fprintf(&b, "| `gold_recall_on` | %s |\n", formatMetric(m.GoldRecallOn))
		fmt.Fprintf(&b, "| `gold_recall_off` | %s |\n", formatMetric(m.GoldRecallOff))
		fmt.Fprintf(&b, "| `incremental_gold_hit` | %s |\n", formatMetric(m.IncrementalGoldHit))
		fmt.Fprintf(&b, "| `activation_only_gold_hit_rate` | %s |\n", formatMetric(m.ActivationOnlyGoldHitRate))
		fmt.Fprintf(&b, "| `activation_only_precision` | %s |\n", formatMetric(m.ActivationOnlyPrecision))
		fmt.Fprintf(&b, "| `activation_only_exposure_rate` | %s |\n", formatMetric(m.ActivationOnlyExposureRate))
		fmt.Fprintf(&b, "| `must_not_hit_on` | %s |\n", formatMetric(m.MustNotHitOn))
		fmt.Fprintf(&b, "| `must_not_hit_off` | %s |\n", formatMetric(m.MustNotHitOff))
		fmt.Fprintf(&b, "| latency on | %s |\n", formatLatency(m.LatencyOn))
		fmt.Fprintf(&b, "| latency off | %s |\n\n", formatLatency(m.LatencyOff))
	}

	fmt.Fprintf(&b, "## Notes and limitations\n\n")
	for _, lim := range p.Limitations {
		fmt.Fprintf(&b, "- %s\n", lim)
	}
	return b.String()
}
