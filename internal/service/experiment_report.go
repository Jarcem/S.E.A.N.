package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/store"
)

const (
	// ExperimentReportMinFeedbackSearches is the locked G4 sample-sufficiency
	// threshold per arm (detail design §2.1): >=50 feedback searches per arm.
	ExperimentReportMinFeedbackSearches = 50
	// ExperimentReportBootstrapResamples is the locked number of bootstrap
	// resamples for incremental_adoption_lift (detail design §2).
	ExperimentReportBootstrapResamples = 10000
	// ExperimentReportBootstrapSeed makes the session-clustered bootstrap
	// deterministic across repeated report requests.
	ExperimentReportBootstrapSeed int64 = 20261222
)

// ExperimentArmReport is the per-arm section of the experiment A/B report.
// Rates are null when their denominator is zero.
type ExperimentArmReport struct {
	SearchesTotal              int      `json:"searches_total"`
	SearchesWithResults        int      `json:"searches_with_results"`
	SearchesWithActivationOnly int      `json:"searches_with_activation_only"`
	ActivationOnlyExposureRate *float64 `json:"activation_only_exposure_rate"`
	SearchesWithFeedback       int      `json:"searches_with_feedback"`
	FeedbackCoverageRate       *float64 `json:"feedback_coverage_rate"`
	Returned                   int      `json:"returned"`
	Adopted                    int      `json:"adopted"`
	Rejected                   int      `json:"rejected"`
	Unused                     int      `json:"unused"`
	AdoptionRate               *float64 `json:"adoption_rate"`
	SessionClusters            int      `json:"session_clusters"`
	SampleSufficient           bool     `json:"sample_sufficient"`
}

// ExperimentLiftCI is the session-clustered bootstrap 95% CI for
// incremental_adoption_lift, in fraction and percentage-point units.
type ExperimentLiftCI struct {
	Lower   float64 `json:"lower"`
	Upper   float64 `json:"upper"`
	LowerPP float64 `json:"lower_pp"`
	UpperPP float64 `json:"upper_pp"`
}

// ExperimentBootstrapInfo documents the deterministic bootstrap configuration.
type ExperimentBootstrapInfo struct {
	Resamples      int     `json:"resamples"`
	Seed           int64   `json:"seed"`
	ValidResamples int     `json:"valid_resamples"`
	CILevel        float64 `json:"ci_level"`
	Method         string  `json:"method"`
}

// ExperimentSampleSufficiency reports the locked per-arm feedback-search
// minimum. Sufficiency is a flag only: this endpoint never declares G4 passed.
type ExperimentSampleSufficiency struct {
	MinFeedbackSearchesPerArm int  `json:"min_feedback_searches_per_arm"`
	OnSufficient              bool `json:"on_sufficient"`
	OffSufficient             bool `json:"off_sufficient"`
	Sufficient                bool `json:"sufficient"`
}

// ExperimentReport is the response of GET /api/admin/experiments/report.
type ExperimentReport struct {
	ExperimentID                string                         `json:"experiment_id"`
	WindowDays                  int                            `json:"window_days"`
	Since                       string                         `json:"since"`
	GeneratedAt                 string                         `json:"generated_at"`
	Arms                        map[string]ExperimentArmReport `json:"arms"`
	IncrementalAdoptionLift     *float64                       `json:"incremental_adoption_lift"`
	IncrementalAdoptionLiftPP   *float64                       `json:"incremental_adoption_lift_pp"`
	IncrementalAdoptionLiftCI95 *ExperimentLiftCI              `json:"incremental_adoption_lift_ci95"`
	Bootstrap                   ExperimentBootstrapInfo        `json:"bootstrap"`
	SampleSufficiency           ExperimentSampleSufficiency    `json:"sample_sufficiency"`
	Warnings                    []string                       `json:"warnings"`
}

// ExperimentReport computes the paired online A/B report for one experiment
// from recorded search_event/search_feedback rows. The report is descriptive:
// it does not verify randomization, assignment_source, scope validity, or the
// >=2-week duration, and it does not declare G4 passed.
func (s *Service) ExperimentReport(ctx context.Context, experimentID string, days int) (*ExperimentReport, error) {
	experimentID = strings.TrimSpace(experimentID)
	if experimentID == "" {
		return nil, errors.New("experiment_id is required")
	}
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	now := time.Now().UTC()
	since := now.Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339Nano)
	data, err := s.St.ExperimentReportData(ctx, experimentID, since)
	if err != nil {
		return nil, err
	}
	arms := make(map[string]ExperimentArmReport, 2)
	for _, arm := range []string{"on", "off"} {
		d := data[arm]
		rep := ExperimentArmReport{
			SearchesTotal:              d.SearchesTotal,
			SearchesWithResults:        d.SearchesWithResults,
			SearchesWithActivationOnly: d.SearchesWithActivationOnly,
			ActivationOnlyExposureRate: ratioValue(d.SearchesWithActivationOnly, d.SearchesWithResults),
			SearchesWithFeedback:       d.SearchesWithFeedback,
			FeedbackCoverageRate:       ratioValue(d.SearchesWithFeedback, d.SearchesTotal),
			Returned:                   d.Returned,
			Adopted:                    d.Adopted,
			Rejected:                   d.Rejected,
			Unused:                     d.Unused,
			AdoptionRate:               ratioValue(d.Adopted, d.Returned),
			SessionClusters:            len(d.Clusters),
			SampleSufficient:           d.SearchesWithFeedback >= ExperimentReportMinFeedbackSearches,
		}
		arms[arm] = rep
	}

	onData, offData := data["on"], data["off"]
	var lift, liftPP *float64
	var ci *ExperimentLiftCI
	validResamples := 0
	if arms["on"].AdoptionRate != nil && arms["off"].AdoptionRate != nil {
		v := *arms["on"].AdoptionRate - *arms["off"].AdoptionRate
		lift = &v
		pp := v * 100
		liftPP = &pp
		if lo, hi, valid, ok := experimentClusterBootstrap(onData.Clusters, offData.Clusters, ExperimentReportBootstrapResamples, ExperimentReportBootstrapSeed); ok {
			ci = &ExperimentLiftCI{Lower: lo, Upper: hi, LowerPP: lo * 100, UpperPP: hi * 100}
			validResamples = valid
		}
	}

	on := arms["on"]
	off := arms["off"]
	warnings := make([]string, 0, 2)
	if on.SearchesWithActivationOnly == 0 {
		if on.SearchesTotal == 0 {
			warnings = append(warnings, "no_exposure: on arm has no searches in the window")
		} else {
			warnings = append(warnings, fmt.Sprintf("no_exposure: on arm has 0 of %d searches with activation-only results; fix graph/edges or exposure before running A/B", on.SearchesTotal))
		}
	}
	if !on.SampleSufficient || !off.SampleSufficient {
		warnings = append(warnings, fmt.Sprintf("insufficient_sample: on=%d, off=%d feedback searches; need >=%d per arm",
			on.SearchesWithFeedback, off.SearchesWithFeedback, ExperimentReportMinFeedbackSearches))
	}

	return &ExperimentReport{
		ExperimentID:                experimentID,
		WindowDays:                  days,
		Since:                       since,
		GeneratedAt:                 now.Format(time.RFC3339),
		Arms:                        arms,
		IncrementalAdoptionLift:     lift,
		IncrementalAdoptionLiftPP:   liftPP,
		IncrementalAdoptionLiftCI95: ci,
		Bootstrap: ExperimentBootstrapInfo{
			Resamples:      ExperimentReportBootstrapResamples,
			Seed:           ExperimentReportBootstrapSeed,
			ValidResamples: validResamples,
			CILevel:        0.95,
			Method:         "session-clustered percentile bootstrap, stratified by arm (resample session clusters with replacement within each arm; empty session_id searches are their own cluster)",
		},
		SampleSufficiency: ExperimentSampleSufficiency{
			MinFeedbackSearchesPerArm: ExperimentReportMinFeedbackSearches,
			OnSufficient:              on.SampleSufficient,
			OffSufficient:             off.SampleSufficient,
			Sufficient:                on.SampleSufficient && off.SampleSufficient,
		},
		Warnings: warnings,
	}, nil
}

// experimentClusterBootstrap resamples session clusters with replacement within
// each arm and returns the percentile 95% CI of
// adoption_rate(on) − adoption_rate(off). Resampling within arm keeps both arms
// non-empty even when a session never spans arms (the expected randomized
// design) and preserves the session-level correlation of adoption within an arm.
func experimentClusterBootstrap(on, off []store.ExperimentCluster, resamples int, seed int64) (lower, upper float64, valid int, ok bool) {
	if len(on) == 0 || len(off) == 0 || resamples <= 0 {
		return 0, 0, 0, false
	}
	onClusters := append([]store.ExperimentCluster(nil), on...)
	offClusters := append([]store.ExperimentCluster(nil), off...)
	sort.Slice(onClusters, func(i, j int) bool { return onClusters[i].Key < onClusters[j].Key })
	sort.Slice(offClusters, func(i, j int) bool { return offClusters[i].Key < offClusters[j].Key })
	rng := rand.New(rand.NewSource(seed))
	lifts := make([]float64, 0, resamples)
	for b := 0; b < resamples; b++ {
		onAdopted, onReturned := resampleClusterTotals(rng, onClusters)
		offAdopted, offReturned := resampleClusterTotals(rng, offClusters)
		if onReturned == 0 || offReturned == 0 {
			continue
		}
		lifts = append(lifts, float64(onAdopted)/float64(onReturned)-float64(offAdopted)/float64(offReturned))
	}
	if len(lifts) == 0 {
		return 0, 0, 0, false
	}
	sort.Float64s(lifts)
	valid = len(lifts)
	return bootstrapPercentile(lifts, 0.025), bootstrapPercentile(lifts, 0.975), valid, true
}

func resampleClusterTotals(rng *rand.Rand, clusters []store.ExperimentCluster) (adopted, returned int) {
	n := len(clusters)
	for i := 0; i < n; i++ {
		c := clusters[rng.Intn(n)]
		adopted += c.Adopted
		returned += c.Returned
	}
	return adopted, returned
}

// bootstrapPercentile linearly interpolates between order statistics. sorted
// must be ascending and non-empty.
func bootstrapPercentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(pos)
	hi := lo + 1
	if hi >= len(sorted) {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}
