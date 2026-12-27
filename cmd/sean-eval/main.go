// Command sean-eval implements the SNN-V4 offline evaluation harness:
//
//	sean-eval run           paired on/off gold evaluation over a real SEAN API
//	sean-eval review-report error-citation aggregation over review JSONL
//
// The harness never submits feedback, proposes knowledge or calls admin/config
// routes. It writes local artifacts only; API keys are never written to output.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/snneval"
)

const usageText = `Usage:
  sean-eval run -base-url URL -evalset FILE -out DIR [-api-key KEY] [-seed N] [-bootstrap 10000] [-top-k 10]
  sean-eval review-report -reviews FILE -out DIR

Subcommands:
  run            Call POST /api/agent/search twice per evalset case (activation on and off),
                 compute SNN-V gold/activation-only metrics and write calls.jsonl, report.md,
                 summary.json and protocol.json.
  review-report  Aggregate human review verdicts into error_citation_rate by arm with Wilson
                 95% CIs and write review-report.json and review-report.md.

Secrets:
  Prefer -api-key or the SEAN_API_KEY environment variable; the key is never written to outputs.
  The harness only calls POST /api/agent/search. It does not mutate production data or submit
  feedback; the server may persist normal search telemetry while serving search requests.

External data:
  A real R-07 evalset, real human reviews, and the >=2-week online randomized A/B experiment are
  external inputs and are not produced by this tool. Threshold results are informational only.
`

func main() {
	if err := runCLI(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "sean-eval: %v\n", err)
		os.Exit(1)
	}
}

func runCLI(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usageText)
		return errors.New("subcommand is required (run or review-report)")
	}
	switch args[0] {
	case "run":
		return runEval(args[1:], stdout, stderr)
	case "review-report":
		return runReviewReport(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		_, _ = io.WriteString(stdout, usageText)
		return nil
	default:
		_, _ = io.WriteString(stderr, usageText)
		return fmt.Errorf("unknown subcommand %q (want run or review-report)", args[0])
	}
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func resolveAPIKey(flagValue string) string {
	key := strings.TrimSpace(flagValue)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("SEAN_API_KEY"))
	}
	return key
}

func runEval(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("run", stderr)
	baseURL := fs.String("base-url", "http://127.0.0.1:8080", "SEAN server base URL (http/https)")
	apiKeyFlag := fs.String("api-key", "", "SEAN API key (falls back to SEAN_API_KEY); never written to outputs")
	evalsetPath := fs.String("evalset", "", "path to evalset.jsonl")
	outDir := fs.String("out", "", "output directory for calls.jsonl, report.md, summary.json, protocol.json")
	seed := fs.Int64("seed", snneval.DefaultSeed, "fixed seed for paired bootstrap and reproducibility")
	bootstrap := fs.Int("bootstrap", snneval.DefaultBootstrapResamples, "number of paired bootstrap resamples")
	topK := fs.Int("top-k", snneval.DefaultTopK, "top_k sent to POST /api/agent/search (1-50)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(*evalsetPath) == "" {
		return errors.New("-evalset is required")
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("-out is required")
	}
	if *bootstrap <= 0 {
		return fmt.Errorf("-bootstrap must be > 0, got %d", *bootstrap)
	}
	if *topK < 1 || *topK > 50 {
		return fmt.Errorf("-top-k must be between 1 and 50, got %d", *topK)
	}
	apiKey := resolveAPIKey(*apiKeyFlag)
	if apiKey == "" {
		return errors.New("API key is required: pass -api-key or set SEAN_API_KEY")
	}

	cases, raw, err := snneval.ReadEvalsetFile(*evalsetPath)
	if err != nil {
		return err
	}
	if len(cases) == 0 {
		return fmt.Errorf("evalset %s contains no cases", *evalsetPath)
	}
	client, err := snneval.NewClient(*baseURL, apiKey, *topK, 30*time.Second)
	if err != nil {
		return err
	}
	protocol := snneval.NewProtocol(*baseURL, filepath.Base(*evalsetPath), sha256Hex(raw), len(cases), *seed, *bootstrap, *topK)
	ctx := context.Background()
	calls := make([]snneval.CallRecord, 0, len(cases)*2)
	for i, c := range cases {
		armOrder := []string{"on", "off"}
		if i%2 == 1 {
			// Balance answer order: even-index cases call on then off, odd-index
			// cases call off then on (design §3.2).
			armOrder = []string{"off", "on"}
		}
		for order, arm := range armOrder {
			activationEnabled := arm == "on"
			req := snneval.SearchRequest{
				Query:             c.Query,
				ProjectID:         c.ProjectID,
				KnowledgeDomain:   c.KnowledgeDomain,
				PostID:            c.Context.PostID,
				SessionID:         c.Context.SessionID,
				TopK:              *topK,
				ActivationEnabled: activationEnabled,
			}
			resp, latencyMS, err := client.Search(ctx, req)
			if err != nil {
				return fmt.Errorf("case %s arm %s: %w", c.CaseID, arm, err)
			}
			calls = append(calls, snneval.NewCallRecord(c, arm, activationEnabled, order+1, resp, latencyMS))
		}
	}
	summary, err := snneval.Evaluate(cases, calls, protocol, snneval.EvalOptions{Seed: *seed, Bootstrap: *bootstrap})
	if err != nil {
		return err
	}
	if err := snneval.WriteRunArtifacts(*outDir, calls, summary); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s\n", filepath.Join(*outDir, snneval.ProtocolFile))
	fmt.Fprintf(stdout, "wrote %s (%d calls)\n", filepath.Join(*outDir, snneval.CallsFile), len(calls))
	fmt.Fprintf(stdout, "wrote %s\n", filepath.Join(*outDir, snneval.SummaryFile))
	fmt.Fprintf(stdout, "wrote %s\n", filepath.Join(*outDir, snneval.ReportFile))
	fmt.Fprintf(stdout, "threshold evaluation: status=%s pass=%t insufficient_data=%t (informational)\n",
		summary.ThresholdEvaluation.Status, summary.ThresholdEvaluation.Pass, summary.ThresholdEvaluation.InsufficientData)
	return nil
}

func runReviewReport(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("review-report", stderr)
	reviewsPath := fs.String("reviews", "", "path to reviews.jsonl")
	outDir := fs.String("out", "", "output directory for review-report.json and review-report.md")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(*reviewsPath) == "" {
		return errors.New("-reviews is required")
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("-out is required")
	}
	records, raw, err := snneval.ReadReviewsFile(*reviewsPath)
	if err != nil {
		return err
	}
	protocol := snneval.NewReviewProtocol(filepath.Base(*reviewsPath), sha256Hex(raw), len(records))
	summary := snneval.EvaluateReviews(records, protocol)
	if err := snneval.WriteReviewArtifacts(*outDir, summary); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s\n", filepath.Join(*outDir, snneval.ReviewJSONFile))
	fmt.Fprintf(stdout, "wrote %s (%d review rows)\n", filepath.Join(*outDir, snneval.ReviewMarkdownFile), summary.Totals.ReviewRows)
	fmt.Fprintf(stdout, "G4 error-citation comparison (informational): status=%s\n", summary.G4ErrorCitationCheck.Status)
	if len(summary.Warnings) > 0 {
		fmt.Fprintf(stdout, "warnings: %s\n", strings.Join(summary.Warnings, "; "))
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
