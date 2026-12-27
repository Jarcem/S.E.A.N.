package snneval

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func reviewRecord(searchID, knowledgeID, arm, verdict string, ao bool) ReviewRecord {
	return ReviewRecord{SearchID: searchID, KnowledgeID: knowledgeID, Arm: arm, ActivationOnly: ao, Reviewer: "reviewer-1", Verdict: verdict}
}

func testReviewProtocol(rows int) ReviewProtocol {
	return NewReviewProtocol("reviews.jsonl", "abc123", rows)
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-4 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestParseReviewsValidAndValidation(t *testing.T) {
	input := strings.Join([]string{
		``,
		`{"search_id":"s1","knowledge_id":"k1","arm":"on","activation_only":true,"reviewer":"r1","verdict":"Wrong","note":"n","reviewed_at":"2026-12-22T00:00:00Z","extra":"ignored"}`,
		`{"search_id":"s2","knowledge_id":"k2","arm":"off","verdict":"correct"}`,
		``,
	}, "\n")
	recs, err := ParseReviews(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseReviews: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("records = %d", len(recs))
	}
	if recs[0].Arm != "on" || recs[0].Verdict != VerdictWrong || !recs[0].ActivationOnly || recs[0].Reviewer != "r1" {
		t.Fatalf("record = %+v", recs[0])
	}
	if recs[1].Arm != "off" || recs[1].Verdict != VerdictCorrect {
		t.Fatalf("record = %+v", recs[1])
	}
}

func TestParseReviewsErrors(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
	}{
		{"bad json", `{`, "invalid JSON"},
		{"missing search", `{"knowledge_id":"k","arm":"on","verdict":"correct"}`, "search_id is required"},
		{"missing knowledge", `{"search_id":"s","arm":"on","verdict":"correct"}`, "knowledge_id is required"},
		{"bad arm", `{"search_id":"s","knowledge_id":"k","arm":"maybe","verdict":"correct"}`, "arm must be on or off"},
		{"bad verdict", `{"search_id":"s","knowledge_id":"k","arm":"on","verdict":"adopted"}`, "verdict must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseReviews(strings.NewReader(tc.line))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	recs, err := ParseReviews(strings.NewReader("\n \n"))
	if err != nil || len(recs) != 0 {
		t.Fatalf("empty reviews: len=%d err=%v", len(recs), err)
	}
}

func TestEvaluateReviewsByArmWilsonAndG4(t *testing.T) {
	recs := []ReviewRecord{
		reviewRecord("s1", "k1", "on", VerdictCorrect, false),
		reviewRecord("s1", "k2", "on", VerdictCorrect, false),
		reviewRecord("s2", "k1", "on", VerdictWrong, false),
		reviewRecord("s2", "k2", "on", VerdictOutdated, false),
		reviewRecord("s3", "k1", "on", VerdictConflict, true),
		reviewRecord("o1", "k1", "off", VerdictCorrect, false),
		reviewRecord("o1", "k2", "off", VerdictCorrect, false),
		reviewRecord("o2", "k1", "off", VerdictCorrect, false),
		reviewRecord("o2", "k2", "off", VerdictCorrect, false),
		reviewRecord("o3", "k1", "off", VerdictCorrect, false),
		reviewRecord("o3", "k2", "off", VerdictCorrect, false),
		reviewRecord("o4", "k1", "off", VerdictCorrect, false),
		reviewRecord("o4", "k2", "off", VerdictCorrect, false),
		reviewRecord("o5", "k1", "off", VerdictCorrect, false),
		reviewRecord("o5", "k2", "off", VerdictCorrect, false),
	}
	s := EvaluateReviews(recs, testReviewProtocol(len(recs)))
	if s.Totals.ReviewRows != 15 || s.Totals.ReviewedItems != 15 || s.Totals.Errors != 3 || s.Totals.Correct != 12 {
		t.Fatalf("totals = %+v", s.Totals)
	}
	on := s.ByArm["on"]
	if on.ReviewedRows != 5 || on.ReviewedItems != 5 || on.Errors != 3 || on.Correct != 2 {
		t.Fatalf("on arm = %+v", on)
	}
	if on.ErrorCitationRate.Value == nil || math.Abs(*on.ErrorCitationRate.Value-0.6) > 1e-9 || on.ErrorCitationRate.Numerator != 3 || on.ErrorCitationRate.Denominator != 5 {
		t.Fatalf("on rate = %+v", on.ErrorCitationRate)
	}
	if on.ErrorCitationRate.WilsonCI95 == nil {
		t.Fatal("on Wilson CI missing")
	}
	approx(t, "on ci lower", on.ErrorCitationRate.WilsonCI95.Lower, 0.2307242812760128)
	approx(t, "on ci upper", on.ErrorCitationRate.WilsonCI95.Upper, 0.882379225767352)
	if on.ByVerdict[VerdictCorrect] != 2 || on.ByVerdict[VerdictWrong] != 1 || on.ByVerdict[VerdictOutdated] != 1 || on.ByVerdict[VerdictConflict] != 1 || on.ByVerdict[VerdictIrrelevant] != 0 {
		t.Fatalf("on by_verdict = %+v", on.ByVerdict)
	}
	if on.ActivationOnlyReviewed != 1 || on.ActivationOnlyErrors != 1 || on.ActivationOnlyErrorCitationRate.Value == nil || *on.ActivationOnlyErrorCitationRate.Value != 1 {
		t.Fatalf("on AO = %+v", on)
	}
	off := s.ByArm["off"]
	if off.ReviewedRows != 10 || off.Errors != 0 || off.ErrorCitationRate.Value == nil || *off.ErrorCitationRate.Value != 0 {
		t.Fatalf("off arm = %+v", off)
	}
	if off.ErrorCitationRate.WilsonCI95 == nil {
		t.Fatal("off Wilson CI missing")
	}
	approx(t, "off ci lower", off.ErrorCitationRate.WilsonCI95.Lower, 0)
	approx(t, "off ci upper", off.ErrorCitationRate.WilsonCI95.Upper, 0.2775327998628892)

	g := s.G4ErrorCitationCheck
	if !g.Informational || g.Status != CheckStatusFail || g.OnRate == nil || g.OffRate == nil || g.OnMinusOffPP == nil {
		t.Fatalf("g4 check = %+v", g)
	}
	if math.Abs(*g.OnMinusOffPP-60) > 1e-9 {
		t.Fatalf("on-minus-off = %v, want 60pp", *g.OnMinusOffPP)
	}
	// verdict classification: all four non-correct verdicts are errors.
	allErr := []ReviewRecord{
		reviewRecord("a", "k", "on", VerdictWrong, false),
		reviewRecord("b", "k", "on", VerdictOutdated, false),
		reviewRecord("c", "k", "on", VerdictConflict, false),
		reviewRecord("d", "k", "on", VerdictIrrelevant, false),
		reviewRecord("e", "k", "on", VerdictCorrect, false),
		reviewRecord("f", "k", "off", VerdictCorrect, false),
	}
	s2 := EvaluateReviews(allErr, testReviewProtocol(len(allErr)))
	if s2.ByArm["on"].Errors != 4 || s2.ByArm["on"].Correct != 1 || s2.ByArm["on"].ReviewedRows != 5 {
		t.Fatalf("verdict classification = %+v", s2.ByArm["on"])
	}
}

func TestEvaluateReviewsEmptyHandling(t *testing.T) {
	s := EvaluateReviews(nil, testReviewProtocol(0))
	if s.Totals.ReviewRows != 0 || s.Totals.ReviewedItems != 0 {
		t.Fatalf("totals = %+v", s.Totals)
	}
	for _, arm := range []string{"on", "off"} {
		a := s.ByArm[arm]
		if a.ReviewedRows != 0 || a.ErrorCitationRate.Value != nil || a.ErrorCitationRate.Numerator != 0 || a.ErrorCitationRate.Denominator != 0 {
			t.Fatalf("%s arm = %+v", arm, a)
		}
		if a.ErrorCitationRate.WilsonCI95 != nil {
			t.Fatalf("%s arm CI = %+v, want null", arm, a.ErrorCitationRate.WilsonCI95)
		}
		if len(a.ByVerdict) != len(reviewVerdicts) {
			t.Fatalf("%s by_verdict = %+v", arm, a.ByVerdict)
		}
	}
	if s.G4ErrorCitationCheck.Status != CheckStatusInsufficient {
		t.Fatalf("g4 status = %s", s.G4ErrorCitationCheck.Status)
	}
	joined := strings.Join(s.Warnings, "; ")
	if !strings.Contains(joined, "no_reviews") {
		t.Fatalf("warnings = %v", s.Warnings)
	}
	report := RenderReviewReport(s)
	for _, want := range []string{"External data notice", "null (numerator=0, denominator=0)", "INSUFFICIENT_DATA", "no_reviews"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
	dir := t.TempDir()
	if err := WriteReviewArtifacts(dir, s); err != nil {
		t.Fatalf("WriteReviewArtifacts: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ReviewJSONFile))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	arms, ok := decoded["by_arm"].(map[string]any)
	if !ok {
		t.Fatalf("by_arm missing: %s", raw)
	}
	for _, arm := range []string{"on", "off"} {
		armObj, ok := arms[arm].(map[string]any)
		if !ok {
			t.Fatalf("%s arm missing: %s", arm, raw)
		}
		rate, ok := armObj["error_citation_rate"].(map[string]any)
		if !ok || rate["value"] != nil || rate["wilson_95_ci"] != nil || rate["denominator"].(float64) != 0 {
			t.Fatalf("%s error_citation_rate should be explicit null with denominator 0: %+v", arm, armObj["error_citation_rate"])
		}
	}
	md, err := os.ReadFile(filepath.Join(dir, ReviewMarkdownFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "Error-Citation Review Report") {
		t.Fatalf("markdown missing title:\n%s", md)
	}
}

func TestEvaluateReviewsG4PassAndMissingArm(t *testing.T) {
	// on 1/10 error, off 1/10 error -> difference 0pp <= 2pp.
	recs := make([]ReviewRecord, 0, 20)
	for i := 0; i < 10; i++ {
		v := VerdictCorrect
		if i == 0 {
			v = VerdictWrong
		}
		recs = append(recs, reviewRecord("on-"+string(rune('a'+i)), "k", "on", v, false))
		recs = append(recs, reviewRecord("off-"+string(rune('a'+i)), "k", "off", v, false))
	}
	s := EvaluateReviews(recs, testReviewProtocol(len(recs)))
	if s.G4ErrorCitationCheck.Status != CheckStatusPass {
		t.Fatalf("g4 status = %s, want pass; check=%+v", s.G4ErrorCitationCheck.Status, s.G4ErrorCitationCheck)
	}
	if s.G4ErrorCitationCheck.OnMinusOffPP == nil || *s.G4ErrorCitationCheck.OnMinusOffPP != 0 {
		t.Fatalf("diff = %+v", s.G4ErrorCitationCheck.OnMinusOffPP)
	}

	// Only on arm present -> insufficient + missing_arm_reviews warning.
	onlyOn := []ReviewRecord{reviewRecord("s1", "k", "on", VerdictCorrect, false)}
	s2 := EvaluateReviews(onlyOn, testReviewProtocol(1))
	if s2.G4ErrorCitationCheck.Status != CheckStatusInsufficient {
		t.Fatalf("missing off status = %s", s2.G4ErrorCitationCheck.Status)
	}
	if !strings.Contains(strings.Join(s2.Warnings, "; "), "missing_arm_reviews") {
		t.Fatalf("warnings = %v", s2.Warnings)
	}
	if s2.ByArm["off"].ErrorCitationRate.Value != nil {
		t.Fatal("off rate should be null when no off rows")
	}
}

func TestEvaluateReviewsDisagreementsAndDuplicates(t *testing.T) {
	recs := []ReviewRecord{
		reviewRecord("s1", "k1", "on", VerdictCorrect, false),
		reviewRecord("s1", "k1", "on", VerdictWrong, false),
		reviewRecord("s2", "k1", "on", VerdictCorrect, false),
		reviewRecord("s2", "k1", "on", VerdictCorrect, false),
		reviewRecord("o1", "k1", "off", VerdictCorrect, false),
	}
	s := EvaluateReviews(recs, testReviewProtocol(len(recs)))
	if s.Totals.ReviewRows != 5 || s.Totals.ReviewedItems != 3 {
		t.Fatalf("totals = %+v", s.Totals)
	}
	if s.Totals.Disagreements != 1 || s.Totals.DuplicateItems != 2 {
		t.Fatalf("disagreements=%d duplicates=%d, want 1/2", s.Totals.Disagreements, s.Totals.DuplicateItems)
	}
	if s.G4ErrorCitationCheck.Status != CheckStatusInsufficient {
		t.Fatalf("g4 status with disagreement = %s, want insufficient_data", s.G4ErrorCitationCheck.Status)
	}
	joined := strings.Join(s.Warnings, "; ")
	if !strings.Contains(joined, "unadjudicated_disagreements") {
		t.Fatalf("warnings = %v", s.Warnings)
	}
}

func TestWilsonCIKnownValues(t *testing.T) {
	lo, hi, ok := wilsonCI95(1, 4)
	if !ok {
		t.Fatal("wilson not ok")
	}
	approx(t, "1/4 lower", lo, 0.04558726080970055)
	approx(t, "1/4 upper", hi, 0.6993581574175981)
	lo, hi, ok = wilsonCI95(0, 10)
	if !ok || lo != 0 {
		t.Fatalf("0/10 = [%v,%v] ok=%t", lo, hi, ok)
	}
	approx(t, "0/10 upper", hi, 0.2775327998628892)
	if _, _, ok := wilsonCI95(0, 0); ok {
		t.Fatal("wilson with n=0 should not be ok")
	}
}
