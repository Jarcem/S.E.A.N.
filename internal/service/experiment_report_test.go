package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func addExperimentSearch(t *testing.T, st *store.Store, id, expID, arm, session string, resultCount, aoCount int, verdicts []string, createdAt string) {
	t.Helper()
	ctx := context.Background()
	if createdAt == "" {
		createdAt = domain.Now()
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: id, SessionID: session, APIKeyID: "key", ExperimentID: expID, ExperimentArm: arm,
		AssignmentSource: "hash", ActivationEnabled: arm == "on",
		ResultCount: resultCount, ActivationOnlyCount: aoCount, Results: "[]", CreatedAt: createdAt,
	}); err != nil {
		t.Fatalf("insert search event %s: %v", id, err)
	}
	if len(verdicts) == 0 {
		return
	}
	now := domain.Now()
	rows := make([]domain.SearchFeedback, 0, len(verdicts))
	for i, v := range verdicts {
		rows = append(rows, domain.SearchFeedback{
			SearchID: id, KnowledgeID: fmt.Sprintf("%s-k%d", id, i), Verdict: v, TaskOutcome: "success",
			Actor: "key", CreatedAt: now, UpdatedAt: now,
		})
	}
	if err := st.ReplaceSearchFeedback(ctx, id, rows); err != nil {
		t.Fatalf("replace feedback %s: %v", id, err)
	}
}

func TestExperimentReportMetricsWarningsAndBoostrapDeterminism(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	exp := "exp-svc-1"
	// on arm: 4 searches (3 with AO exposure, 3 with feedback), 2 sessions.
	addExperimentSearch(t, st, "on-1", exp, "on", "on-a", 2, 1, []string{"adopted", "unused"}, "")
	addExperimentSearch(t, st, "on-2", exp, "on", "on-a", 1, 1, []string{"adopted"}, "")
	addExperimentSearch(t, st, "on-3", exp, "on", "on-b", 2, 0, []string{"rejected", "unused"}, "")
	addExperimentSearch(t, st, "on-4", exp, "on", "on-c", 1, 1, nil, "")
	// off arm: 2 searches, 2 sessions, no AO exposure.
	addExperimentSearch(t, st, "off-1", exp, "off", "off-a", 2, 0, []string{"adopted", "rejected"}, "")
	addExperimentSearch(t, st, "off-2", exp, "off", "off-b", 1, 0, []string{"unused"}, "")
	// 45-day-old event with feedback must fall outside the 30-day window.
	old := time.Now().UTC().Add(-45 * 24 * time.Hour).Format(time.RFC3339Nano)
	addExperimentSearch(t, st, "on-old", exp, "on", "on-old", 1, 1, []string{"adopted"}, old)
	// Another experiment must not leak into the report.
	addExperimentSearch(t, st, "other-on", "exp-other", "on", "other", 1, 1, []string{"adopted"}, "")

	rep, err := s.ExperimentReport(ctx, exp, 30)
	if err != nil {
		t.Fatalf("ExperimentReport: %v", err)
	}
	if rep.ExperimentID != exp || rep.WindowDays != 30 || rep.Since == "" || rep.GeneratedAt == "" {
		t.Fatalf("report header = %+v", rep)
	}
	on := rep.Arms["on"]
	if on.SearchesTotal != 4 || on.SearchesWithResults != 4 || on.SearchesWithActivationOnly != 3 {
		t.Fatalf("on searches = %+v", on)
	}
	if on.ActivationOnlyExposureRate == nil || math.Abs(*on.ActivationOnlyExposureRate-0.75) > 1e-9 {
		t.Fatalf("on exposure = %v, want 0.75", on.ActivationOnlyExposureRate)
	}
	if on.SearchesWithFeedback != 3 || on.FeedbackCoverageRate == nil || math.Abs(*on.FeedbackCoverageRate-0.75) > 1e-9 {
		t.Fatalf("on coverage = %+v", on)
	}
	if on.Returned != 5 || on.Adopted != 2 || on.Rejected != 1 || on.Unused != 2 {
		t.Fatalf("on feedback counts = %+v", on)
	}
	if on.AdoptionRate == nil || math.Abs(*on.AdoptionRate-0.4) > 1e-9 {
		t.Fatalf("on adoption = %v, want 0.4", on.AdoptionRate)
	}
	if on.SessionClusters != 2 || on.SampleSufficient {
		t.Fatalf("on clusters/sufficient = %d/%t", on.SessionClusters, on.SampleSufficient)
	}
	off := rep.Arms["off"]
	if off.SearchesTotal != 2 || off.SearchesWithActivationOnly != 0 || off.ActivationOnlyExposureRate == nil || *off.ActivationOnlyExposureRate != 0 {
		t.Fatalf("off searches/exposure = %+v", off)
	}
	if off.SearchesWithFeedback != 2 || off.Returned != 3 || off.Adopted != 1 || off.Rejected != 1 || off.Unused != 1 {
		t.Fatalf("off feedback counts = %+v", off)
	}
	if off.AdoptionRate == nil || math.Abs(*off.AdoptionRate-(1.0/3.0)) > 1e-9 {
		t.Fatalf("off adoption = %v, want 1/3", off.AdoptionRate)
	}
	if off.SessionClusters != 2 || off.SampleSufficient {
		t.Fatalf("off clusters/sufficient = %d/%t", off.SessionClusters, off.SampleSufficient)
	}
	wantLift := 0.4 - 1.0/3.0
	if rep.IncrementalAdoptionLift == nil || math.Abs(*rep.IncrementalAdoptionLift-wantLift) > 1e-9 {
		t.Fatalf("lift = %v, want %v", rep.IncrementalAdoptionLift, wantLift)
	}
	if rep.IncrementalAdoptionLiftPP == nil || math.Abs(*rep.IncrementalAdoptionLiftPP-wantLift*100) > 1e-9 {
		t.Fatalf("lift pp = %v", rep.IncrementalAdoptionLiftPP)
	}
	if rep.IncrementalAdoptionLiftCI95 == nil || rep.Bootstrap.ValidResamples != ExperimentReportBootstrapResamples {
		t.Fatalf("boostrap = %+v ci=%+v", rep.Bootstrap, rep.IncrementalAdoptionLiftCI95)
	}
	ci := rep.IncrementalAdoptionLiftCI95
	if ci.Lower > ci.Upper {
		t.Fatalf("ci lower %v > upper %v", ci.Lower, ci.Upper)
	}
	if rep.Bootstrap.Resamples != ExperimentReportBootstrapResamples || rep.Bootstrap.Seed != ExperimentReportBootstrapSeed || rep.Bootstrap.CILevel != 0.95 {
		t.Fatalf("bootstrap info = %+v", rep.Bootstrap)
	}
	if rep.SampleSufficiency.MinFeedbackSearchesPerArm != 50 || rep.SampleSufficiency.OnSufficient || rep.SampleSufficiency.OffSufficient || rep.SampleSufficiency.Sufficient {
		t.Fatalf("sample sufficiency = %+v", rep.SampleSufficiency)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "insufficient_sample") || strings.Contains(strings.Join(rep.Warnings, ""), "no_exposure") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}

	// Deterministic CI across repeated calls.
	rep2, err := s.ExperimentReport(ctx, exp, 30)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep.IncrementalAdoptionLiftCI95)
	b, _ := json.Marshal(rep2.IncrementalAdoptionLiftCI95)
	if string(a) != string(b) {
		t.Fatalf("bootstrap CI not deterministic:\n%s\n%s", a, b)
	}
	if *rep2.IncrementalAdoptionLift != *rep.IncrementalAdoptionLift {
		t.Fatalf("lift changed: %v vs %v", *rep2.IncrementalAdoptionLift, *rep.IncrementalAdoptionLift)
	}
}

func TestExperimentReportNoExposureAndEmptyArmNulls(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	exp := "exp-empty-off"
	addExperimentSearch(t, st, "on-1", exp, "on", "on-s", 2, 0, []string{"adopted", "unused"}, "")
	rep, err := s.ExperimentReport(ctx, exp, 30)
	if err != nil {
		t.Fatal(err)
	}
	on := rep.Arms["on"]
	if on.SearchesTotal != 1 || on.ActivationOnlyExposureRate == nil || *on.ActivationOnlyExposureRate != 0 {
		t.Fatalf("on = %+v", on)
	}
	if on.AdoptionRate == nil || *on.AdoptionRate != 0.5 {
		t.Fatalf("on adoption = %v", on.AdoptionRate)
	}
	off := rep.Arms["off"]
	if off.SearchesTotal != 0 || off.SearchesWithFeedback != 0 || off.Returned != 0 {
		t.Fatalf("off counts = %+v", off)
	}
	if off.ActivationOnlyExposureRate != nil || off.FeedbackCoverageRate != nil || off.AdoptionRate != nil {
		t.Fatalf("off rates should be null (empty denominator): %+v", off)
	}
	if rep.IncrementalAdoptionLift != nil || rep.IncrementalAdoptionLiftPP != nil || rep.IncrementalAdoptionLiftCI95 != nil {
		t.Fatalf("lift should be null with empty arm: lift=%v pp=%v ci=%+v", rep.IncrementalAdoptionLift, rep.IncrementalAdoptionLiftPP, rep.IncrementalAdoptionLiftCI95)
	}
	if rep.Bootstrap.ValidResamples != 0 {
		t.Fatalf("valid resamples = %d, want 0", rep.Bootstrap.ValidResamples)
	}
	joined := strings.Join(rep.Warnings, " | ")
	if !strings.Contains(joined, "no_exposure") || !strings.Contains(joined, "insufficient_sample") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
	if rep.SampleSufficiency.Sufficient || rep.SampleSufficiency.OffSufficient {
		t.Fatalf("sample sufficiency = %+v", rep.SampleSufficiency)
	}

	// Raw JSON must contain null rates, never zero, for the empty arm.
	raw, _ := json.Marshal(rep)
	if !strings.Contains(string(raw), `"off":{"searches_total":0`) || !strings.Contains(string(raw), `"adoption_rate":null`) {
		t.Fatalf("unexpected JSON for empty arm: %s", raw)
	}
}

func TestExperimentReportSufficientSampleAndDeterministicCI(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	exp := "exp-suff"
	// 50 feedback searches per arm; on arm all adopted, off arm all unused.
	for i := 0; i < 10; i++ {
		for j := 0; j < 5; j++ {
			addExperimentSearch(t, st, fmt.Sprintf("on-%d-%d", i, j), exp, "on", fmt.Sprintf("on-s%d", i), 1, 1, []string{"adopted"}, "")
			addExperimentSearch(t, st, fmt.Sprintf("off-%d-%d", i, j), exp, "off", fmt.Sprintf("off-s%d", i), 1, 0, []string{"unused"}, "")
		}
	}
	rep, err := s.ExperimentReport(ctx, exp, 30)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Arms["on"].SearchesWithFeedback != 50 || rep.Arms["off"].SearchesWithFeedback != 50 {
		t.Fatalf("feedback searches = on:%d off:%d", rep.Arms["on"].SearchesWithFeedback, rep.Arms["off"].SearchesWithFeedback)
	}
	if rep.Arms["on"].SessionClusters != 10 || rep.Arms["off"].SessionClusters != 10 {
		t.Fatalf("clusters = on:%d off:%d", rep.Arms["on"].SessionClusters, rep.Arms["off"].SessionClusters)
	}
	if !rep.SampleSufficiency.Sufficient || !rep.SampleSufficiency.OnSufficient || !rep.SampleSufficiency.OffSufficient || !rep.Arms["on"].SampleSufficient || !rep.Arms["off"].SampleSufficient {
		t.Fatalf("sample sufficiency = %+v arms=%+v/%+v", rep.SampleSufficiency, rep.Arms["on"], rep.Arms["off"])
	}
	if len(rep.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", rep.Warnings)
	}
	if rep.IncrementalAdoptionLift == nil || *rep.IncrementalAdoptionLift != 1 {
		t.Fatalf("lift = %v, want 1", rep.IncrementalAdoptionLift)
	}
	if rep.IncrementalAdoptionLiftCI95 == nil || rep.IncrementalAdoptionLiftCI95.Lower != 1 || rep.IncrementalAdoptionLiftCI95.Upper != 1 {
		t.Fatalf("ci = %+v, want [1,1]", rep.IncrementalAdoptionLiftCI95)
	}
	if rep.Bootstrap.ValidResamples != ExperimentReportBootstrapResamples {
		t.Fatalf("valid resamples = %d", rep.Bootstrap.ValidResamples)
	}
}

func TestExperimentReportValidationAndClamping(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if _, err := s.ExperimentReport(ctx, "  ", 30); err == nil || !strings.Contains(err.Error(), "experiment_id is required") {
		t.Fatalf("empty exp err = %v", err)
	}
	rep, err := s.ExperimentReport(ctx, "exp-none", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.WindowDays != 30 {
		t.Fatalf("days 0 -> %d, want 30", rep.WindowDays)
	}
	rep, err = s.ExperimentReport(ctx, "exp-none", 999)
	if err != nil {
		t.Fatal(err)
	}
	if rep.WindowDays != 365 {
		t.Fatalf("days 999 -> %d, want 365", rep.WindowDays)
	}
	if len(rep.Warnings) != 2 || !strings.Contains(strings.Join(rep.Warnings, " "), "no_exposure") || !strings.Contains(strings.Join(rep.Warnings, " "), "insufficient_sample") {
		t.Fatalf("empty experiment warnings = %v", rep.Warnings)
	}
}

func TestExperimentClusterBootstrapEdgeCases(t *testing.T) {
	if _, _, _, ok := experimentClusterBootstrap(nil, nil, 10, 1); ok {
		t.Fatal("empty clusters should not produce CI")
	}
	on := []store.ExperimentCluster{{Key: "on", Searches: 1, Returned: 2, Adopted: 2}}
	off := []store.ExperimentCluster{{Key: "off", Searches: 1, Returned: 2, Adopted: 0}}
	lo1, hi1, valid1, ok1 := experimentClusterBootstrap(on, off, 100, 5)
	lo2, hi2, valid2, ok2 := experimentClusterBootstrap(on, off, 100, 5)
	if !ok1 || !ok2 || lo1 != lo2 || hi1 != hi2 || valid1 != 100 || valid2 != 100 {
		t.Fatalf("bootstrap not deterministic: (%v,%v,%d,%t) vs (%v,%v,%d,%t)", lo1, hi1, valid1, ok1, lo2, hi2, valid2, ok2)
	}
	if lo1 != 1 || hi1 != 1 {
		t.Fatalf("all-adopted vs none CI = [%v,%v], want [1,1]", lo1, hi1)
	}
}
