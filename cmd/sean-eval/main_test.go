package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/snneval"
)

type capturedSearch struct {
	Body       snneval.SearchRequest
	Auth       string
	SessionHdr string
}

func TestRunCLIEndToEndWithMockServer(t *testing.T) {
	var mu sync.Mutex
	var got []capturedSearch
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/search" {
			http.NotFound(w, r)
			return
		}
		var body snneval.SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		mu.Lock()
		got = append(got, capturedSearch{Body: body, Auth: r.Header.Get("Authorization"), SessionHdr: r.Header.Get("X-SEAN-Session-Id")})
		mu.Unlock()
		arm := "off"
		if body.ActivationEnabled {
			arm = "on"
		}
		// Derive the case suffix from "query-<n>".
		suffix := strings.TrimPrefix(body.Query, "query-")
		results := []map[string]any{{"knowledge_id": "seed-" + suffix, "activation_only": false, "score": 0.9}}
		if body.ActivationEnabled {
			results = append(results, map[string]any{"knowledge_id": "gold-" + suffix, "activation_only": true, "activation_score": 0.7, "score": 0.5})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"search_id": "srch-" + suffix + "-" + arm,
			"results":   results,
		})
	})
	ts := httptest.NewServer(handler)
	defer ts.Close()

	dir := t.TempDir()
	evalset := filepath.Join(dir, "evalset.jsonl")
	lines := strings.Join([]string{
		`{"case_id":"c1","query":"query-1","project_id":"p1","knowledge_domain":"d1","context":{"session_id":"sess-1"},"gold_knowledge_ids":["gold-1"],"acceptable_extra_ids":["extra-1"],"must_not_ids":["bad-1"],"stratum":"snn_win","reason":"r","reviewed_by":"owner"}`,
		`{"case_id":"c2","query":"query-2","project_id":"p1","knowledge_domain":"d1","context":{"session_id":"sess-2"},"gold_knowledge_ids":["gold-2"],"stratum":"snn_win","reason":"r","reviewed_by":"owner"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(evalset, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "run1")
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"run",
		"-base-url", ts.URL,
		"-api-key", "test-secret-key",
		"-evalset", evalset,
		"-out", outDir,
		"-seed", "123",
		"-bootstrap", "100",
		"-top-k", "5",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runCLI: %v\nstderr: %s", err, stderr.String())
	}

	// Four real HTTP calls: two per case, one on and one off.
	if len(got) != 4 {
		t.Fatalf("server calls = %d, want 4", len(got))
	}
	onByQuery := map[string]capturedSearch{}
	offByQuery := map[string]capturedSearch{}
	for _, c := range got {
		if c.Auth != "Bearer test-secret-key" {
			t.Fatalf("Authorization = %q", c.Auth)
		}
		if c.SessionHdr == "" || c.SessionHdr != c.Body.SessionID {
			t.Fatalf("session header %q != body session %q", c.SessionHdr, c.Body.SessionID)
		}
		if c.Body.TopK != 5 {
			t.Fatalf("top_k = %d, want 5", c.Body.TopK)
		}
		if c.Body.ProjectID != "p1" || c.Body.KnowledgeDomain != "d1" {
			t.Fatalf("scope not forwarded: %+v", c.Body)
		}
		if c.Body.ActivationEnabled {
			onByQuery[c.Body.Query] = c
		} else {
			offByQuery[c.Body.Query] = c
		}
	}
	for _, q := range []string{"query-1", "query-2"} {
		if _, ok := onByQuery[q]; !ok {
			t.Fatalf("missing on call for %s", q)
		}
		if _, ok := offByQuery[q]; !ok {
			t.Fatalf("missing off call for %s", q)
		}
	}
	if onByQuery["query-1"].SessionHdr != "sess-1" || onByQuery["query-2"].SessionHdr != "sess-2" {
		t.Fatalf("unexpected sessions: %+v %+v", onByQuery["query-1"], onByQuery["query-2"])
	}

	// Artifacts exist and calls.jsonl records both arms with balanced order.
	for _, name := range []string{snneval.ProtocolFile, snneval.CallsFile, snneval.SummaryFile, snneval.ReportFile} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("missing artifact %s: %v", name, err)
		}
	}
	callsRaw, err := os.ReadFile(filepath.Join(outDir, snneval.CallsFile))
	if err != nil {
		t.Fatal(err)
	}
	callLines := strings.Split(strings.TrimSpace(string(callsRaw)), "\n")
	if len(callLines) != 4 {
		t.Fatalf("calls.jsonl lines = %d, want 4", len(callLines))
	}
	calls := make([]snneval.CallRecord, 0, 4)
	for _, line := range callLines {
		var rec snneval.CallRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode call line: %v", err)
		}
		calls = append(calls, rec)
	}
	// c1 even -> on(order1), off(order2); c2 odd -> off(order1), on(order2).
	if calls[0].CaseID != "c1" || calls[0].Arm != "on" || calls[0].CallOrder != 1 || calls[1].CaseID != "c1" || calls[1].Arm != "off" || calls[1].CallOrder != 2 {
		t.Fatalf("c1 call order not balanced: %+v %+v", calls[0], calls[1])
	}
	if calls[2].CaseID != "c2" || calls[2].Arm != "off" || calls[2].CallOrder != 1 || calls[3].CaseID != "c2" || calls[3].Arm != "on" || calls[3].CallOrder != 2 {
		t.Fatalf("c2 call order not balanced: %+v %+v", calls[2], calls[3])
	}
	onC1 := calls[0]
	if onC1.SearchID != "srch-1-on" || onC1.Query != "query-1" || onC1.SessionID != "sess-1" || !onC1.ActivationEnabled {
		t.Fatalf("on call record = %+v", onC1)
	}
	if len(onC1.ActivationOnlyIDs) != 1 || onC1.ActivationOnlyIDs[0] != "gold-1" {
		t.Fatalf("activation_only_ids = %+v", onC1.ActivationOnlyIDs)
	}
	if len(onC1.Results) != 2 || onC1.Results[0].KnowledgeID != "seed-1" || onC1.Results[1].KnowledgeID != "gold-1" || !onC1.Results[1].ActivationOnly {
		t.Fatalf("results = %+v", onC1.Results)
	}
	if onC1.LatencyMS < 0 {
		t.Fatalf("latency = %v", onC1.LatencyMS)
	}
	if calls[1].SearchID != "srch-1-off" || calls[1].ActivationEnabled || len(calls[1].ActivationOnlyIDs) != 0 {
		t.Fatalf("off call record = %+v", calls[1])
	}

	// Summary JSON: protocol fields copied, metrics computed, no secrets/queries.
	summaryRaw, err := os.ReadFile(filepath.Join(outDir, snneval.SummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	var summary snneval.Summary
	if err := json.Unmarshal(summaryRaw, &summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if summary.Protocol.Seed != 123 || summary.Protocol.BootstrapResamples != 100 || summary.Protocol.TopK != 5 {
		t.Fatalf("protocol run fields = %+v", summary.Protocol)
	}
	if summary.Protocol.Endpoint != "POST /api/agent/search" || summary.Protocol.EvalsetSHA256 == "" || summary.Protocol.EvalsetFile != "evalset.jsonl" {
		t.Fatalf("protocol identity fields = %+v", summary.Protocol)
	}
	if summary.Protocol.Thresholds != snneval.LockedThresholds() || !summary.Protocol.ThresholdsInformational {
		t.Fatalf("protocol thresholds = %+v", summary.Protocol.Thresholds)
	}
	if summary.Sample.TotalCases != 2 || summary.Sample.ByStratum[snneval.StratumSNNWin] != 2 {
		t.Fatalf("sample = %+v", summary.Sample)
	}
	if summary.Metrics.IncrementalGoldHit.Value == nil || *summary.Metrics.IncrementalGoldHit.Value != 1 {
		t.Fatalf("incremental = %+v", summary.Metrics.IncrementalGoldHit)
	}
	if summary.Metrics.ActivationOnlyGoldHitRate.Value == nil || *summary.Metrics.ActivationOnlyGoldHitRate.Value != 1 {
		t.Fatalf("ao gold hit = %+v", summary.Metrics.ActivationOnlyGoldHitRate)
	}
	if summary.Metrics.ActivationOnlyPrecision.Value == nil || *summary.Metrics.ActivationOnlyPrecision.Value != 1 {
		t.Fatalf("ao precision = %+v", summary.Metrics.ActivationOnlyPrecision)
	}
	if summary.Metrics.ActivationOnlyExposureRate.Value == nil || *summary.Metrics.ActivationOnlyExposureRate.Value != 1 {
		t.Fatalf("ao exposure = %+v", summary.Metrics.ActivationOnlyExposureRate)
	}
	te := summary.ThresholdEvaluation
	if te.Status != snneval.CheckStatusInsufficient || te.Pass || !te.InsufficientData || !te.Informational {
		t.Fatalf("threshold eval = %+v", te)
	}

	reportRaw, err := os.ReadFile(filepath.Join(outDir, snneval.ReportFile))
	if err != nil {
		t.Fatal(err)
	}
	protocolRaw, err := os.ReadFile(filepath.Join(outDir, snneval.ProtocolFile))
	if err != nil {
		t.Fatal(err)
	}
	report := string(reportRaw)
	for _, want := range []string{"Thresholds are informational only", "Sample sufficiency requires at least 30 `snn_win` cases and at least 60 held-out cases", "INSUFFICIENT_DATA", "activation_only_precision"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q", want)
		}
	}
	// Query text and API key appear only in calls.jsonl, never in report,
	// summary or protocol artifacts.
	for _, artifact := range []struct {
		name string
		raw  string
	}{{"summary.json", string(summaryRaw)}, {"report.md", report}, {"protocol.json", string(protocolRaw)}} {
		for _, secret := range []string{"query-1", "query-2", "test-secret-key"} {
			if strings.Contains(artifact.raw, secret) {
				t.Fatalf("%s leaked %q", artifact.name, secret)
			}
		}
	}
	if strings.Contains(string(callsRaw), "test-secret-key") {
		t.Fatal("calls.jsonl leaked API key")
	}
	if !strings.Contains(string(callsRaw), "query-1") {
		t.Fatal("calls.jsonl should record query text")
	}

	// Deterministic bootstrap: a second run with the same seed produces the
	// same statistics.
	outDir2 := filepath.Join(dir, "run2")
	if err := runCLI([]string{
		"run", "-base-url", ts.URL, "-api-key", "test-secret-key", "-evalset", evalset,
		"-out", outDir2, "-seed", "123", "-bootstrap", "100", "-top-k", "5",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("second runCLI: %v", err)
	}
	summaryRaw2, err := os.ReadFile(filepath.Join(outDir2, snneval.SummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	var summary2 snneval.Summary
	if err := json.Unmarshal(summaryRaw2, &summary2); err != nil {
		t.Fatal(err)
	}
	s1, _ := json.Marshal(summary.Statistics)
	s2, _ := json.Marshal(summary2.Statistics)
	if string(s1) != string(s2) {
		t.Fatalf("bootstrap statistics not deterministic:\n%s\n%s", s1, s2)
	}
}

func TestRunCLIReviewReportAndErrors(t *testing.T) {
	dir := t.TempDir()
	reviews := filepath.Join(dir, "reviews.jsonl")
	rows := strings.Join([]string{
		`{"search_id":"s1","knowledge_id":"k1","arm":"on","activation_only":false,"reviewer":"r1","verdict":"correct","note":"","reviewed_at":"2026-12-22T00:00:00Z"}`,
		`{"search_id":"s1","knowledge_id":"k2","arm":"on","activation_only":true,"reviewer":"r1","verdict":"wrong","note":"","reviewed_at":"2026-12-22T00:00:00Z"}`,
		`{"search_id":"s2","knowledge_id":"k1","arm":"off","activation_only":false,"reviewer":"r2","verdict":"correct","note":"","reviewed_at":"2026-12-22T00:00:00Z"}`,
		`{"search_id":"s2","knowledge_id":"k2","arm":"off","activation_only":false,"reviewer":"r2","verdict":"correct","note":"","reviewed_at":"2026-12-22T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(reviews, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "review-out")
	var stdout, stderr bytes.Buffer
	if err := runCLI([]string{"review-report", "-reviews", reviews, "-out", outDir}, &stdout, &stderr); err != nil {
		t.Fatalf("review-report: %v\nstderr: %s", err, stderr.String())
	}
	raw, err := os.ReadFile(filepath.Join(outDir, snneval.ReviewJSONFile))
	if err != nil {
		t.Fatal(err)
	}
	var summary snneval.ReviewSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	on := summary.ByArm["on"]
	if on.ReviewedRows != 2 || on.Errors != 1 || on.ErrorCitationRate.Value == nil || *on.ErrorCitationRate.Value != 0.5 {
		t.Fatalf("on arm = %+v", on)
	}
	if on.ErrorCitationRate.WilsonCI95 == nil {
		t.Fatal("missing Wilson CI")
	}
	off := summary.ByArm["off"]
	if off.ReviewedRows != 2 || off.Errors != 0 || off.ErrorCitationRate.Value == nil || *off.ErrorCitationRate.Value != 0 {
		t.Fatalf("off arm = %+v", off)
	}
	if off.ErrorCitationRate.WilsonCI95 == nil {
		t.Fatal("missing off Wilson CI")
	}
	if summary.G4ErrorCitationCheck.Status != snneval.CheckStatusFail {
		t.Fatalf("g4 = %+v", summary.G4ErrorCitationCheck)
	}
	md, err := os.ReadFile(filepath.Join(outDir, snneval.ReviewMarkdownFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Error-Citation Review Report", "External data notice", "0.5000", "Wilson 95% CI"} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("review markdown missing %q:\n%s", want, md)
		}
	}

	// Empty reviews file produces null rates rather than an error.
	emptyReviews := filepath.Join(dir, "empty-reviews.jsonl")
	if err := os.WriteFile(emptyReviews, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyOut := filepath.Join(dir, "empty-out")
	if err := runCLI([]string{"review-report", "-reviews", emptyReviews, "-out", emptyOut}, &stdout, &stderr); err != nil {
		t.Fatalf("empty review-report: %v", err)
	}
	emptyRaw, err := os.ReadFile(filepath.Join(emptyOut, snneval.ReviewJSONFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(emptyRaw), `"value": null`) {
		t.Fatalf("empty review report should emit null values: %s", emptyRaw)
	}

	// Subcommand/flag validation.
	if err := runCLI(nil, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "subcommand is required") {
		t.Fatalf("no args err = %v", err)
	}
	if err := runCLI([]string{"nope"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "unknown subcommand") {
		t.Fatalf("unknown subcommand err = %v", err)
	}
	if err := runCLI([]string{"help"}, &stdout, &stderr); err != nil {
		t.Fatalf("help err = %v", err)
	}
	evalset := filepath.Join(dir, "evalset.jsonl")
	if err := os.WriteFile(evalset, []byte(`{"case_id":"c1","query":"q","gold_knowledge_ids":["k"],"stratum":"snn_win"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEAN_API_KEY", "")
	if err := runCLI([]string{"run", "-evalset", evalset, "-out", filepath.Join(dir, "no-key")}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "API key is required") {
		t.Fatalf("missing key err = %v", err)
	}
	if err := runCLI([]string{"run", "-api-key", "k", "-evalset", evalset, "-out", filepath.Join(dir, "bad-boot"), "-bootstrap", "0"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "bootstrap") {
		t.Fatalf("bad bootstrap err = %v", err)
	}
	t.Setenv("SEAN_API_KEY", "env-key")
	// Verify env fallback reaches the API even when -api-key is omitted.
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"search_id": "srch-env", "results": []any{}})
	}))
	defer ts.Close()
	if err := runCLI([]string{"run", "-base-url", ts.URL, "-evalset", evalset, "-out", filepath.Join(dir, "env-out"), "-bootstrap", "10", "-seed", "1"}, &stdout, &stderr); err != nil {
		t.Fatalf("env key run: %v", err)
	}
	if gotAuth != "Bearer env-key" {
		t.Fatalf("env key Authorization = %q", gotAuth)
	}
	// The env key must not appear in artifacts.
	envSummary, _ := os.ReadFile(filepath.Join(dir, "env-out", snneval.SummaryFile))
	if strings.Contains(string(envSummary), "env-key") {
		t.Fatal("summary leaked env API key")
	}
}

func TestRunCLIPropagatesServerErrorWithoutLeakingKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer ts.Close()
	dir := t.TempDir()
	evalset := filepath.Join(dir, "evalset.jsonl")
	if err := os.WriteFile(evalset, []byte(`{"case_id":"c1","query":"q","gold_knowledge_ids":["k"],"stratum":"snn_win"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"run", "-base-url", ts.URL, "-api-key", "super-secret", "-evalset", evalset, "-out", filepath.Join(dir, "out"), "-bootstrap", "10"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("err = %v, want HTTP 502", err)
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("error leaked API key: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "out", snneval.SummaryFile)); statErr == nil {
		t.Fatal("no summary should be written on server failure")
	}
}
