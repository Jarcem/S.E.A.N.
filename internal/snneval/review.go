package snneval

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Review artifact file names written by the review-report subcommand.
const (
	ReviewJSONFile     = "review-report.json"
	ReviewMarkdownFile = "review-report.md"
)

// Review verdict vocabulary (SNN-V detail design §2.2.1).
const (
	VerdictCorrect    = "correct"
	VerdictWrong      = "wrong"
	VerdictOutdated   = "outdated"
	VerdictConflict   = "conflict"
	VerdictIrrelevant = "irrelevant"
)

var reviewVerdicts = []string{VerdictCorrect, VerdictWrong, VerdictOutdated, VerdictConflict, VerdictIrrelevant}

func isErrorVerdict(v string) bool {
	switch v {
	case VerdictWrong, VerdictOutdated, VerdictConflict, VerdictIrrelevant:
		return true
	default:
		return false
	}
}

// ReviewRecord is one line of a reviews JSONL file (detail design §2.2.1).
type ReviewRecord struct {
	SearchID       string `json:"search_id"`
	KnowledgeID    string `json:"knowledge_id"`
	Arm            string `json:"arm"`
	ActivationOnly bool   `json:"activation_only"`
	Reviewer       string `json:"reviewer,omitempty"`
	Verdict        string `json:"verdict"`
	Note           string `json:"note,omitempty"`
	ReviewedAt     string `json:"reviewed_at,omitempty"`
}

// ParseReviews parses and validates review JSONL. An empty input yields an
// empty list and no error so review-report can emit null rates explicitly.
func ParseReviews(r io.Reader) ([]ReviewRecord, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	records := make([]ReviewRecord, 0)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec ReviewRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("reviews line %d: invalid JSON: %w", lineNo, err)
		}
		if err := validateReview(&rec); err != nil {
			return nil, fmt.Errorf("reviews line %d: %w", lineNo, err)
		}
		records = append(records, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read reviews: %w", err)
	}
	return records, nil
}

func validateReview(rec *ReviewRecord) error {
	rec.SearchID = strings.TrimSpace(rec.SearchID)
	rec.KnowledgeID = strings.TrimSpace(rec.KnowledgeID)
	rec.Arm = strings.ToLower(strings.TrimSpace(rec.Arm))
	rec.Verdict = strings.ToLower(strings.TrimSpace(rec.Verdict))
	if rec.SearchID == "" {
		return fmt.Errorf("search_id is required")
	}
	if rec.KnowledgeID == "" {
		return fmt.Errorf("knowledge_id is required")
	}
	if rec.Arm != "on" && rec.Arm != "off" {
		return fmt.Errorf("arm must be on or off, got %q", rec.Arm)
	}
	switch rec.Verdict {
	case VerdictCorrect, VerdictWrong, VerdictOutdated, VerdictConflict, VerdictIrrelevant:
	default:
		return fmt.Errorf("verdict must be one of correct, wrong, outdated, conflict, irrelevant; got %q", rec.Verdict)
	}
	return nil
}

// ReadReviewsFile reads and parses a reviews file, returning the raw bytes for
// stable hashing in the protocol record.
func ReadReviewsFile(path string) ([]ReviewRecord, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read reviews %s: %w", path, err)
	}
	records, err := ParseReviews(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	return records, raw, nil
}

// CI95 is a 95% confidence interval.
type CI95 struct {
	Lower float64 `json:"lower"`
	Upper float64 `json:"upper"`
}

// ReviewRate is a Wilson-95%-CI error citation rate. Value and WilsonCI95 are
// null when the denominator is zero.
type ReviewRate struct {
	Value       *float64 `json:"value"`
	Numerator   int      `json:"numerator"`
	Denominator int      `json:"denominator"`
	WilsonCI95  *CI95    `json:"wilson_95_ci"`
}

func newReviewRate(errors, reviewed int) ReviewRate {
	rr := ReviewRate{Numerator: errors, Denominator: reviewed}
	if reviewed <= 0 {
		return rr
	}
	v := float64(errors) / float64(reviewed)
	rr.Value = &v
	if lo, hi, ok := wilsonCI95(errors, reviewed); ok {
		rr.WilsonCI95 = &CI95{Lower: lo, Upper: hi}
	}
	return rr
}

// ReviewProtocol is the pre-registered aggregation protocol for review-report.
type ReviewProtocol struct {
	Name             string            `json:"name"`
	Version          string            `json:"version"`
	GeneratedAt      string            `json:"generated_at"`
	ReviewsFile      string            `json:"reviews_file"`
	ReviewsSHA256    string            `json:"reviews_sha256"`
	Rows             int               `json:"rows"`
	Verdicts         []string          `json:"verdicts"`
	ErrorVerdicts    []string          `json:"error_verdicts"`
	Thresholds       map[string]string `json:"thresholds"`
	Definitions      map[string]string `json:"definitions"`
	ExternalDataNote string            `json:"external_data_note"`
	Limitations      []string          `json:"limitations"`
}

// NewReviewProtocol builds the review report protocol record.
func NewReviewProtocol(reviewsFile, reviewsSHA256 string, rows int) ReviewProtocol {
	return ReviewProtocol{
		Name:          "snn-v4-error-citation-review",
		Version:       Version,
		GeneratedAt:   nowRFC3339(),
		ReviewsFile:   reviewsFile,
		ReviewsSHA256: reviewsSHA256,
		Rows:          rows,
		Verdicts:      append([]string(nil), reviewVerdicts...),
		ErrorVerdicts: []string{VerdictWrong, VerdictOutdated, VerdictConflict, VerdictIrrelevant},
		Thresholds: map[string]string{
			"G4_error_citation_rate": "on-arm error_citation_rate <= off-arm error_citation_rate + 0.02 (2 percentage points), reported with Wilson 95% CI; informational only",
			"G4_sample_sufficiency":  ">=50 feedback searches per arm and >=2-week online randomized A/B; not verifiable from a reviews file alone",
		},
		Definitions: map[string]string{
			"error_citation_rate":       "reviewed adopted items judged wrong, outdated, conflict or irrelevant / reviewed adopted items, by arm; Wilson 95% CI",
			"unit":                      "one review row; duplicate rows for the same (search_id, knowledge_id) are counted as rows and flagged; conflicting verdict classes are flagged as unadjudicated disagreements",
			"missing_denominator":       "zero reviewed rows yields null, never 0; numerator and denominator are always emitted",
			"activation_only_breakdown": "optional secondary error citation rate limited to review rows with activation_only=true",
		},
		ExternalDataNote: "Real human review data (blind/independent reviewers, sampling frame, adjudication) is an external R-07/G4 input. This tool only aggregates review JSONL supplied by the caller; it does not collect reviews or prove G4. Real R-07 evalset, human reviews and the >=2-week online randomized A/B experiment remain external.",
		Limitations: []string{
			"Reviews are assumed to have been sampled from adopted search_feedback items per the locked §2.2.1 sampling plan; this tool cannot verify the sampling frame or blindness.",
			"G4 also requires >=50 feedback searches per arm, a >=2-week randomized A/B, activation_only adoption/noise, task outcomes and cross-agent adoption; those are outside this report.",
			"Error verdicts are wrong, outdated, conflict and irrelevant; correct is the only non-error verdict. rejection_rate is a different metric and is not a substitute.",
			"Review verdicts must be treated as external data; synthetic reviews do not constitute evidence.",
		},
	}
}

// ReviewTotals summarizes all review rows.
type ReviewTotals struct {
	ReviewRows     int `json:"review_rows"`
	ReviewedItems  int `json:"reviewed_items"`
	Errors         int `json:"errors"`
	Correct        int `json:"correct"`
	DuplicateItems int `json:"duplicate_items"`
	Disagreements  int `json:"disagreements"`
}

// ReviewArmSummary aggregates review verdicts for one arm.
type ReviewArmSummary struct {
	ReviewedRows                    int            `json:"reviewed_rows"`
	ReviewedItems                   int            `json:"reviewed_items"`
	Errors                          int            `json:"errors"`
	Correct                         int            `json:"correct"`
	ErrorCitationRate               ReviewRate     `json:"error_citation_rate"`
	ByVerdict                       map[string]int `json:"by_verdict"`
	ActivationOnlyReviewed          int            `json:"activation_only_reviewed"`
	ActivationOnlyErrors            int            `json:"activation_only_errors"`
	ActivationOnlyErrorCitationRate ReviewRate     `json:"activation_only_error_citation_rate"`
}

// ReviewG4Check is the informational G4 error-citation comparison.
type ReviewG4Check struct {
	Informational bool     `json:"informational"`
	Requirement   string   `json:"requirement"`
	ThresholdPP   float64  `json:"threshold_pp"`
	OnRate        *float64 `json:"on_rate"`
	OffRate       *float64 `json:"off_rate"`
	OnMinusOffPP  *float64 `json:"on_minus_off_pp"`
	Status        string   `json:"status"`
	Note          string   `json:"note"`
}

// ReviewSummary is the machine-readable review-report.json artifact.
type ReviewSummary struct {
	Protocol             ReviewProtocol              `json:"protocol"`
	Totals               ReviewTotals                `json:"totals"`
	ByArm                map[string]ReviewArmSummary `json:"by_arm"`
	G4ErrorCitationCheck ReviewG4Check               `json:"g4_error_citation_check"`
	Warnings             []string                    `json:"warnings"`
}

// EvaluateReviews aggregates review verdicts by arm with Wilson 95% CIs.
func EvaluateReviews(records []ReviewRecord, protocol ReviewProtocol) *ReviewSummary {
	armOrder := []string{"on", "off"}
	arms := make(map[string]*ReviewArmSummary, 2)
	for _, arm := range armOrder {
		byVerdict := make(map[string]int, len(reviewVerdicts))
		for _, v := range reviewVerdicts {
			byVerdict[v] = 0
		}
		arms[arm] = &ReviewArmSummary{ByVerdict: byVerdict}
	}
	armItems := map[string]map[string]bool{"on": {}, "off": {}}
	itemClasses := map[string]map[bool]bool{}
	reviewedItems := map[string]bool{}
	totals := ReviewTotals{}
	aoReviewed := map[string]int{}
	aoErrors := map[string]int{}

	for _, rec := range records {
		arm := arms[rec.Arm]
		arm.ReviewedRows++
		arm.ByVerdict[rec.Verdict]++
		totals.ReviewRows++
		errClass := isErrorVerdict(rec.Verdict)
		if errClass {
			arm.Errors++
			totals.Errors++
		} else {
			arm.Correct++
			totals.Correct++
		}
		if rec.ActivationOnly {
			aoReviewed[rec.Arm]++
			if errClass {
				aoErrors[rec.Arm]++
			}
		}
		itemKey := rec.SearchID + "|" + rec.KnowledgeID
		reviewedItems[itemKey] = true
		armItems[rec.Arm][itemKey] = true
		if _, ok := itemClasses[itemKey]; !ok {
			itemClasses[itemKey] = map[bool]bool{}
		}
		itemClasses[itemKey][errClass] = true
	}
	totals.ReviewedItems = len(reviewedItems)
	for _, classes := range itemClasses {
		if len(classes) > 1 {
			totals.Disagreements++
		}
	}
	// Count items seen more than once across rows.
	seenCounts := map[string]int{}
	for _, rec := range records {
		seenCounts[rec.SearchID+"|"+rec.KnowledgeID]++
	}
	for _, n := range seenCounts {
		if n > 1 {
			totals.DuplicateItems++
		}
	}

	byArm := make(map[string]ReviewArmSummary, 2)
	for _, armName := range armOrder {
		a := arms[armName]
		a.ReviewedItems = len(armItems[armName])
		a.ErrorCitationRate = newReviewRate(a.Errors, a.ReviewedRows)
		a.ActivationOnlyReviewed = aoReviewed[armName]
		a.ActivationOnlyErrors = aoErrors[armName]
		a.ActivationOnlyErrorCitationRate = newReviewRate(aoErrors[armName], aoReviewed[armName])
		byArm[armName] = *a
	}

	warnings := make([]string, 0)
	if totals.ReviewRows == 0 {
		warnings = append(warnings, "no_reviews: reviews file contained no review rows; all rates are null")
	}
	if totals.Disagreements > 0 {
		warnings = append(warnings, fmt.Sprintf("unadjudicated_disagreements: %d item(s) have conflicting error/non-error verdicts across review rows; adjudicate before drawing conclusions", totals.Disagreements))
	}

	check := ReviewG4Check{
		Informational: true,
		Requirement:   "error_citation_rate(on) <= error_citation_rate(off) + 2pp (Wilson 95% CI); external R-07/G4 review input",
		ThresholdPP:   2,
		Note:          "Informational point-estimate comparison only. Real G4 also requires blinded/adjudicated sampling, >=50 feedback searches per arm and a >=2-week online randomized A/B; those remain external.",
	}
	onRate := byArm["on"].ErrorCitationRate.Value
	offRate := byArm["off"].ErrorCitationRate.Value
	if onRate != nil {
		check.OnRate = onRate
	}
	if offRate != nil {
		check.OffRate = offRate
	}
	switch {
	case onRate == nil || offRate == nil:
		check.Status = CheckStatusInsufficient
		check.Note = "Both arms need at least one review row before comparing error citation rates. " + check.Note
		if totals.ReviewRows == 0 {
			// no_reviews warning already emitted
		} else if byArm["on"].ReviewedRows == 0 || byArm["off"].ReviewedRows == 0 {
			warnings = append(warnings, "missing_arm_reviews: both on and off arms need review rows for the G4 comparison")
		}
	case totals.Disagreements > 0:
		check.Status = CheckStatusInsufficient
		check.Note = "Conflicting review verdicts for the same item were found (not adjudicated); no G4 conclusion. " + check.Note
	default:
		diffPP := (*onRate - *offRate) * 100
		check.OnMinusOffPP = &diffPP
		if *onRate <= *offRate+0.02+floatEpsilon {
			check.Status = CheckStatusPass
		} else {
			check.Status = CheckStatusFail
		}
	}

	return &ReviewSummary{
		Protocol:             protocol,
		Totals:               totals,
		ByArm:                byArm,
		G4ErrorCitationCheck: check,
		Warnings:             warnings,
	}
}

// WriteReviewArtifacts writes review-report.json and review-report.md into
// outDir.
func WriteReviewArtifacts(outDir string, summary *ReviewSummary) error {
	if summary == nil {
		return fmt.Errorf("review summary is required")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory %s: %w", outDir, err)
	}
	if err := writeJSONFile(filepath.Join(outDir, ReviewJSONFile), summary); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, ReviewMarkdownFile), []byte(RenderReviewReport(summary)), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", ReviewMarkdownFile, err)
	}
	return nil
}

func formatReviewRate(r ReviewRate) string {
	if r.Value == nil {
		return fmt.Sprintf("null (numerator=%d, denominator=%d)", r.Numerator, r.Denominator)
	}
	ci := "null"
	if r.WilsonCI95 != nil {
		ci = fmt.Sprintf("[%.4f, %.4f]", r.WilsonCI95.Lower, r.WilsonCI95.Upper)
	}
	return fmt.Sprintf("%.4f (n=%d) Wilson 95%% CI %s", *r.Value, r.Denominator, ci)
}

// RenderReviewReport renders the error-citation review markdown report.
func RenderReviewReport(s *ReviewSummary) string {
	var b strings.Builder
	p := s.Protocol
	fmt.Fprintf(&b, "# SNN-V4 Error-Citation Review Report (G4 input)\n\n")
	fmt.Fprintf(&b, "- Generated: %s\n", p.GeneratedAt)
	fmt.Fprintf(&b, "- Reviews file: `%s` (sha256 `%s`, %d rows)\n", p.ReviewsFile, p.ReviewsSHA256, p.Rows)
	fmt.Fprintf(&b, "- Error verdicts: `wrong`, `outdated`, `conflict`, `irrelevant`; non-error: `correct`\n\n")
	fmt.Fprintf(&b, "> **External data notice.** %s\n\n", p.ExternalDataNote)

	fmt.Fprintf(&b, "## Totals\n\n")
	fmt.Fprintf(&b, "- Review rows: %d\n", s.Totals.ReviewRows)
	fmt.Fprintf(&b, "- Unique reviewed items: %d\n", s.Totals.ReviewedItems)
	fmt.Fprintf(&b, "- Errors: %d; correct: %d\n", s.Totals.Errors, s.Totals.Correct)
	fmt.Fprintf(&b, "- Duplicate items: %d; unadjudicated disagreements: %d\n\n", s.Totals.DuplicateItems, s.Totals.Disagreements)

	fmt.Fprintf(&b, "## Error citation rate by arm\n\n")
	fmt.Fprintf(&b, "| Arm | Reviewed rows | Reviewed items | Errors | Correct | `error_citation_rate` |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, arm := range []string{"on", "off"} {
		a := s.ByArm[arm]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n", arm, a.ReviewedRows, a.ReviewedItems, a.Errors, a.Correct, formatReviewRate(a.ErrorCitationRate))
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "### Verdict counts by arm\n\n")
	fmt.Fprintf(&b, "| Verdict | on | off |\n| --- | --- | --- |\n")
	for _, v := range reviewVerdicts {
		fmt.Fprintf(&b, "| `%s` | %d | %d |\n", v, s.ByArm["on"].ByVerdict[v], s.ByArm["off"].ByVerdict[v])
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "### Activation-only subset\n\n")
	fmt.Fprintf(&b, "| Arm | Activation-only reviewed | Activation-only errors | `activation_only_error_citation_rate` |\n| --- | --- | --- | --- |\n")
	for _, arm := range []string{"on", "off"} {
		a := s.ByArm[arm]
		fmt.Fprintf(&b, "| %s | %d | %d | %s |\n", arm, a.ActivationOnlyReviewed, a.ActivationOnlyErrors, formatReviewRate(a.ActivationOnlyErrorCitationRate))
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "## G4 error-citation comparison (informational)\n\n")
	g := s.G4ErrorCitationCheck
	fmt.Fprintf(&b, "- Requirement: %s\n", g.Requirement)
	fmt.Fprintf(&b, "- Status: **%s** (informational=%t)\n", strings.ToUpper(g.Status), g.Informational)
	if g.OnRate != nil {
		fmt.Fprintf(&b, "- On-arm rate: %.4f\n", *g.OnRate)
	} else {
		b.WriteString("- On-arm rate: null\n")
	}
	if g.OffRate != nil {
		fmt.Fprintf(&b, "- Off-arm rate: %.4f\n", *g.OffRate)
	} else {
		b.WriteString("- Off-arm rate: null\n")
	}
	if g.OnMinusOffPP != nil {
		fmt.Fprintf(&b, "- On − off: %+.2f pp (threshold +2.00 pp)\n", *g.OnMinusOffPP)
	} else {
		b.WriteString("- On − off: null\n")
	}
	fmt.Fprintf(&b, "- Note: %s\n\n", g.Note)

	if len(s.Warnings) > 0 {
		fmt.Fprintf(&b, "## Warnings\n\n")
		for _, w := range s.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "## Definitions and limitations\n\n")
	for _, k := range []string{"error_citation_rate", "unit", "missing_denominator", "activation_only_breakdown"} {
		fmt.Fprintf(&b, "- `%s`: %s\n", k, p.Definitions[k])
	}
	for _, lim := range p.Limitations {
		fmt.Fprintf(&b, "- %s\n", lim)
	}
	return b.String()
}
