package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// Search feedback vocabulary (documented in docs and surfaced by the admin monitor).
const (
	SearchVerdictAdopted  = "adopted"
	SearchVerdictRejected = "rejected"
	SearchVerdictUnused   = "unused"

	TaskOutcomeSuccess = "success"
	TaskOutcomePartial = "partial"
	TaskOutcomeFailed  = "failed"
	TaskOutcomeUnknown = "unknown"
)

// ErrSearchFeedbackForbidden is returned when an API key tries to give feedback
// for a search_id created by a different key.
var ErrSearchFeedbackForbidden = errors.New("search_feedback_forbidden")

// SearchFeedbackItemInput is one per-item verdict of a search_feedback call.
type SearchFeedbackItemInput struct {
	KnowledgeID string `json:"knowledge_id"`
	Verdict     string `json:"verdict"`
}

// SearchFeedbackInput is the payload of the search_feedback MCP tool and the
// POST /api/search/feedback endpoint.
type SearchFeedbackInput struct {
	SearchID    string                    `json:"search_id"`
	TaskOutcome string                    `json:"task_outcome,omitempty"`
	Items       []SearchFeedbackItemInput `json:"items"`
	Note        string                    `json:"note,omitempty"`
}

// SearchFeedbackResult is returned after feedback has been stored.
type SearchFeedbackResult struct {
	SearchID      string `json:"search_id"`
	TaskOutcome   string `json:"task_outcome"`
	ReturnedItems int    `json:"returned_items"`
	Adopted       int    `json:"adopted"`
	Rejected      int    `json:"rejected"`
	Unused        int    `json:"unused"`
}

// SearchFeedbackSummary is the adoption/noise statistics shown in the admin
// monitor. Rates are null when their denominator is zero.
type SearchFeedbackSummary struct {
	WindowDays                 int      `json:"window_days"`
	Since                      string   `json:"since"`
	SearchesTotal              int      `json:"searches_total"`
	SearchesWithFeedback       int      `json:"searches_with_feedback"`
	FeedbackCoverageRate       *float64 `json:"feedback_coverage_rate"`
	ReturnedItems              int      `json:"returned_items"`
	Adopted                    int      `json:"adopted"`
	Rejected                   int      `json:"rejected"`
	Unused                     int      `json:"unused"`
	AdoptionRate               *float64 `json:"adoption_rate"`
	RejectionRate              *float64 `json:"rejection_rate"`
	ActivationOnlyItems        int      `json:"activation_only_items"`
	ActivationOnlyAdopted      int      `json:"activation_only_adopted"`
	ActivationOnlyRejected     int      `json:"activation_only_rejected"`
	ActivationOnlyUnused       int      `json:"activation_only_unused"`
	ActivationOnlyAdoptionRate *float64 `json:"activation_only_adoption_rate"`
	NoiseRate                  *float64 `json:"noise_rate"`
	// ActivationOnlyExposureRate is the SNN-V A/B precheck metric:
	// searches with >=1 activation-only item / searches with activation
	// enabled and result_count>0. Nil when there is no eligible search.
	ActivationOnlyExposedSearches  int                                 `json:"activation_only_exposed_searches"`
	ActivationOnlyEligibleSearches int                                 `json:"activation_only_eligible_searches"`
	ActivationOnlyExposureRate     *float64                            `json:"activation_only_exposure_rate"`
	TaskOutcomes                   map[string]int                      `json:"task_outcomes"`
	ByActivationEnabled            map[string]SearchFeedbackArmSummary `json:"by_activation_enabled"`
	// ErrorCitation is the human-review error-citation metric over adopted
	// feedback items in the same 30-day search window. reviewed_adopted_items
	// counts distinct adopted (search_id, knowledge_id) pairs with >=1 review;
	// an item is an error when ANY reviewer verdict is not "correct"; the rate
	// is errors/reviewed_adopted_items (null when the denominator is 0) and is
	// split by activation arm in by_activation_enabled.
	ErrorCitation ErrorCitationSummary `json:"error_citation"`
}

// SearchFeedbackArmSummary is the item-level feedback view for one activation
// arm (on/off), used for the SNN A/B adoption comparison.
type SearchFeedbackArmSummary struct {
	SearchesTotal                  int      `json:"searches_total"`
	SearchesWithFeedback           int      `json:"searches_with_feedback"`
	ReturnedItems                  int      `json:"returned_items"`
	Adopted                        int      `json:"adopted"`
	Rejected                       int      `json:"rejected"`
	Unused                         int      `json:"unused"`
	AdoptionRate                   *float64 `json:"adoption_rate"`
	ActivationOnlyItems            int      `json:"activation_only_items"`
	ActivationOnlyAdopted          int      `json:"activation_only_adopted"`
	ActivationOnlyAdoptionRate     *float64 `json:"activation_only_adoption_rate"`
	NoiseRate                      *float64 `json:"noise_rate"`
	ActivationOnlyExposedSearches  int      `json:"activation_only_exposed_searches"`
	ActivationOnlyEligibleSearches int      `json:"activation_only_eligible_searches"`
	ActivationOnlyExposureRate     *float64 `json:"activation_only_exposure_rate"`
}

func normalizeSearchVerdict(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SearchVerdictAdopted:
		return SearchVerdictAdopted, nil
	case SearchVerdictRejected:
		return SearchVerdictRejected, nil
	case SearchVerdictUnused:
		return SearchVerdictUnused, nil
	default:
		return "", fmt.Errorf("verdict must be adopted, rejected or unused, got %q", v)
	}
}

func normalizeTaskOutcome(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return TaskOutcomeUnknown, nil
	}
	switch v {
	case TaskOutcomeSuccess, TaskOutcomePartial, TaskOutcomeFailed, TaskOutcomeUnknown:
		return v, nil
	default:
		return "", fmt.Errorf("task_outcome must be success, partial, failed or unknown, got %q", v)
	}
}

// recordSearchEvent stores the result manifest of one search_knowledge call.
// It is best-effort: failure to persist the event must not break the search.
func (s *Service) recordSearchEvent(ctx context.Context, opts SearchOptions, resp *SearchResponse) {
	if resp == nil || resp.SearchID == "" {
		return
	}
	refs := make([]domain.SearchResultRef, 0, len(resp.Results))
	activationOnly := 0
	for _, item := range resp.Results {
		refs = append(refs, domain.SearchResultRef{KnowledgeID: item.KnowledgeID, ActivationOnly: item.ActivationOnly, ActivationScore: item.ActivationScore})
		if item.ActivationOnly {
			activationOnly++
		}
	}
	results, err := json.Marshal(refs)
	if err != nil {
		return
	}
	_ = s.St.InsertSearchEvent(ctx, domain.SearchEvent{
		ID:                  resp.SearchID,
		SessionID:           opts.SessionID,
		APIKeyID:            opts.APIKeyID,
		ProjectID:           opts.ProjectID,
		KnowledgeDomain:     opts.KnowledgeDomain,
		ExperimentID:        opts.ExperimentID,
		ExperimentArm:       opts.ExperimentArm,
		AssignmentSource:    opts.AssignmentSource,
		HintID:              opts.HintID,
		ContractVersion:     opts.ContractVersion,
		EntrySource:         opts.EntrySource,
		ActivationEnabled:   resp.ActivationEnabled,
		ResultCount:         len(refs),
		ActivationOnlyCount: activationOnly,
		Results:             string(results),
		CreatedAt:           domain.Now(),
	})
}

// SubmitSearchFeedback stores a complete verdict set for one search. Items
// omitted from in.Items are recorded as unused; any returned item not present
// in the search manifest is rejected. Re-submitting replaces prior feedback.
func (s *Service) SubmitSearchFeedback(ctx context.Context, in SearchFeedbackInput, apiKeyID, actor string) (*SearchFeedbackResult, error) {
	in.SearchID = strings.TrimSpace(in.SearchID)
	if in.SearchID == "" {
		return nil, errors.New("search_id is required")
	}
	taskOutcome, err := normalizeTaskOutcome(in.TaskOutcome)
	if err != nil {
		return nil, err
	}
	ev, err := s.St.GetSearchEvent(ctx, in.SearchID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	if ev.APIKeyID != "" && apiKeyID != "" && ev.APIKeyID != apiKeyID {
		return nil, ErrSearchFeedbackForbidden
	}
	var refs []domain.SearchResultRef
	if err := json.Unmarshal([]byte(ev.Results), &refs); err != nil {
		return nil, fmt.Errorf("stored search results are invalid: %w", err)
	}
	if len(refs) == 0 {
		return nil, errors.New("search has no returned items to provide feedback for")
	}
	allowed := make(map[string]bool, len(refs))
	for _, ref := range refs {
		allowed[ref.KnowledgeID] = true
	}
	verdicts := make(map[string]string, len(in.Items))
	for _, item := range in.Items {
		kid := strings.TrimSpace(item.KnowledgeID)
		if kid == "" {
			return nil, errors.New("items[].knowledge_id is required")
		}
		if !allowed[kid] {
			return nil, fmt.Errorf("knowledge_id %q was not returned by search %s", kid, in.SearchID)
		}
		if _, dup := verdicts[kid]; dup {
			return nil, fmt.Errorf("duplicate knowledge_id %q in items", kid)
		}
		v, err := normalizeSearchVerdict(item.Verdict)
		if err != nil {
			return nil, fmt.Errorf("knowledge_id %q: %w", kid, err)
		}
		verdicts[kid] = v
	}
	now := domain.Now()
	note := truncateRunes(strings.TrimSpace(in.Note), 1000)
	rows := make([]domain.SearchFeedback, 0, len(refs))
	counts := map[string]int{SearchVerdictAdopted: 0, SearchVerdictRejected: 0, SearchVerdictUnused: 0}
	for _, ref := range refs {
		v := verdicts[ref.KnowledgeID]
		if v == "" {
			v = SearchVerdictUnused
		}
		counts[v]++
		rows = append(rows, domain.SearchFeedback{
			SearchID: ev.ID, KnowledgeID: ref.KnowledgeID, Verdict: v, TaskOutcome: taskOutcome,
			ActivationOnly: ref.ActivationOnly, Note: note, Actor: actor, CreatedAt: now, UpdatedAt: now,
		})
	}
	if err := s.St.ReplaceSearchFeedback(ctx, ev.ID, rows); err != nil {
		return nil, err
	}
	if s.Metrics != nil {
		// Count submitted verdict rows by verdict and activation_only flag.
		// Re-submitting feedback replaces stored state but is a new feedback
		// event, so the counter is monotonic like other *_total metrics.
		for _, row := range rows {
			s.Metrics.IncLabeled("search_feedback_total", map[string]string{
				"verdict":         row.Verdict,
				"activation_only": strconv.FormatBool(row.ActivationOnly),
			})
		}
	}
	_ = s.audit(ctx, actor, "search_feedback", "search", ev.ID, "", "allow",
		fmt.Sprintf("task_outcome=%s returned=%d adopted=%d rejected=%d unused=%d", taskOutcome, len(rows), counts[SearchVerdictAdopted], counts[SearchVerdictRejected], counts[SearchVerdictUnused]))
	return &SearchFeedbackResult{SearchID: ev.ID, TaskOutcome: taskOutcome, ReturnedItems: len(rows), Adopted: counts[SearchVerdictAdopted], Rejected: counts[SearchVerdictRejected], Unused: counts[SearchVerdictUnused]}, nil
}

func ratioValue(num, den int) *float64 {
	if den <= 0 {
		return nil
	}
	v := float64(num) / float64(den)
	return &v
}

// SearchFeedbackSummary computes the adoption / noise rates for the last days
// (UTC window). Definitions are documented in the search feedback design doc.
func (s *Service) SearchFeedbackSummary(ctx context.Context, days int) (*SearchFeedbackSummary, error) {
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339Nano)
	agg, err := s.St.SearchFeedbackAggregate(ctx, since)
	if err != nil {
		return nil, err
	}
	out := &SearchFeedbackSummary{
		WindowDays:                     days,
		Since:                          since,
		SearchesTotal:                  agg.SearchesTotal,
		SearchesWithFeedback:           agg.FeedbackSearches,
		FeedbackCoverageRate:           ratioValue(agg.FeedbackSearches, agg.SearchesTotal),
		ReturnedItems:                  agg.ReturnedItems,
		Adopted:                        agg.Adopted,
		Rejected:                       agg.Rejected,
		Unused:                         agg.Unused,
		AdoptionRate:                   ratioValue(agg.Adopted, agg.ReturnedItems),
		RejectionRate:                  ratioValue(agg.Rejected, agg.ReturnedItems),
		ActivationOnlyItems:            agg.ActivationOnlyItems,
		ActivationOnlyAdopted:          agg.ActivationOnlyAdopted,
		ActivationOnlyRejected:         agg.ActivationOnlyRejected,
		ActivationOnlyUnused:           agg.ActivationOnlyUnused,
		ActivationOnlyAdoptionRate:     ratioValue(agg.ActivationOnlyAdopted, agg.ActivationOnlyItems),
		NoiseRate:                      ratioValue(agg.ActivationOnlyItems-agg.ActivationOnlyAdopted, agg.ActivationOnlyItems),
		ActivationOnlyExposedSearches:  agg.ActivationExposed,
		ActivationOnlyEligibleSearches: agg.ActivationEligible,
		ActivationOnlyExposureRate:     ratioValue(agg.ActivationExposed, agg.ActivationEligible),
		TaskOutcomes:                   agg.TaskOutcomes,
	}
	if out.TaskOutcomes == nil {
		out.TaskOutcomes = map[string]int{}
	}
	if byArm, err := s.St.SearchFeedbackAggregateByActivation(ctx, since); err == nil {
		out.ByActivationEnabled = map[string]SearchFeedbackArmSummary{}
		for arm, a := range byArm {
			out.ByActivationEnabled[arm] = SearchFeedbackArmSummary{
				SearchesTotal:                  a.SearchesTotal,
				SearchesWithFeedback:           a.FeedbackSearches,
				ReturnedItems:                  a.ReturnedItems,
				Adopted:                        a.Adopted,
				Rejected:                       a.Rejected,
				Unused:                         a.Unused,
				AdoptionRate:                   ratioValue(a.Adopted, a.ReturnedItems),
				ActivationOnlyItems:            a.ActivationOnlyItems,
				ActivationOnlyAdopted:          a.ActivationOnlyAdopted,
				ActivationOnlyAdoptionRate:     ratioValue(a.ActivationOnlyAdopted, a.ActivationOnlyItems),
				NoiseRate:                      ratioValue(a.ActivationOnlyItems-a.ActivationOnlyAdopted, a.ActivationOnlyItems),
				ActivationOnlyExposedSearches:  a.ActivationExposed,
				ActivationOnlyEligibleSearches: a.ActivationEligible,
				ActivationOnlyExposureRate:     ratioValue(a.ActivationExposed, a.ActivationEligible),
			}
		}
	}
	errorCitation, err := s.errorCitationSummaryAt(ctx, since)
	if err != nil {
		return nil, err
	}
	out.ErrorCitation = *errorCitation
	return out, nil
}
