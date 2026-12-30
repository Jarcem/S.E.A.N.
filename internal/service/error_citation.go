package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// Human error-citation review vocabulary (SNN-V detail design §2.2.1).
// "correct" is the only non-error verdict; every other verdict class counts
// the reviewed item as an error-citation case.
const (
	ErrorCitationVerdictCorrect    = "correct"
	ErrorCitationVerdictWrong      = "wrong"
	ErrorCitationVerdictOutdated   = "outdated"
	ErrorCitationVerdictConflict   = "conflict"
	ErrorCitationVerdictIrrelevant = "irrelevant"

	ErrorCitationArmOn  = "on"
	ErrorCitationArmOff = "off"
)

const (
	// DefaultErrorCitationReviewLimit is used by GET /api/admin/error-citation/reviews
	// when limit is omitted or non-positive.
	DefaultErrorCitationReviewLimit = 100
	// MaxErrorCitationReviewLimit caps a single list/export request so a full
	// offline review export remains bounded.
	MaxErrorCitationReviewLimit = 5000

	maxErrorCitationReviewerRunes = 200
	maxErrorCitationNoteRunes     = 1000
)

var (
	// ErrErrorCitationInvalid is the base sentinel for review input and query
	// validation errors (mapped to HTTP 400).
	ErrErrorCitationInvalid = errors.New("invalid error citation review")
	// ErrErrorCitationSelfReview is returned when reviewer equals the feedback
	// submitter of the reviewed item.
	ErrErrorCitationSelfReview = errors.New("self-review is not allowed")
	// ErrErrorCitationNotAdopted is returned when the knowledge item has no
	// search_feedback row whose verdict is "adopted".
	ErrErrorCitationNotAdopted = errors.New("only adopted search feedback items can be reviewed")
)

// ErrorCitationReviewInput is the POST /api/admin/error-citation/reviews body.
// Arm and activation_only are intentionally absent: they are derived from
// search_event and search_feedback and never trusted from the caller.
type ErrorCitationReviewInput struct {
	SearchID    string `json:"search_id"`
	KnowledgeID string `json:"knowledge_id"`
	Reviewer    string `json:"reviewer"`
	Verdict     string `json:"verdict"`
	Note        string `json:"note,omitempty"`
	ReviewedAt  string `json:"reviewed_at,omitempty"`
}

// ErrorCitationReviewResult is the POST response. The stored review fields are
// returned flat at the top level alongside a created flag; Created is false
// when an existing (search_id, knowledge_id, reviewer) review was updated in
// place.
type ErrorCitationReviewResult struct {
	Created bool `json:"created"`
	domain.ErrorCitationReview
}

// ErrorCitationArmSummary is one activation arm of the error-citation metric
// (grouped by search_event.activation_enabled).
type ErrorCitationArmSummary struct {
	// ReviewedAdoptedItems counts distinct adopted (search_id, knowledge_id)
	// pairs in this arm with at least one error_citation_review row.
	ReviewedAdoptedItems int `json:"reviewed_adopted_items"`
	// Errors counts reviewed adopted items where ANY review verdict is not
	// "correct" (multiple reviewers: any error makes the item an error).
	Errors int `json:"errors"`
	// ErrorCitationRate is Errors/ReviewedAdoptedItems; null (JSON null) when
	// the denominator is zero.
	ErrorCitationRate *float64 `json:"error_citation_rate"`
}

// ErrorCitationSummary is monitor.feedback.error_citation: the overall
// error-citation metric plus the same counts/rate split by activation arm.
//
// Definitions:
//   - reviewed_adopted_items: distinct adopted (search_id, knowledge_id) pairs
//     that have at least one human review.
//   - errors: reviewed adopted items for which any reviewer verdict is not
//     "correct" (wrong/outdated/conflict/irrelevant).
//   - error_citation_rate: errors / reviewed_adopted_items, null when the
//     denominator is 0. It is NOT rejection_rate.
//   - by_activation_enabled: {"on": ..., "off": ...} using the search's
//     activation_enabled flag; both keys are always present.
type ErrorCitationSummary struct {
	ReviewedAdoptedItems int                                `json:"reviewed_adopted_items"`
	Errors               int                                `json:"errors"`
	ErrorCitationRate    *float64                           `json:"error_citation_rate"`
	ByActivationEnabled  map[string]ErrorCitationArmSummary `json:"by_activation_enabled"`
}

// ErrorCitationReviewQuery is the GET /api/admin/error-citation/reviews filter.
// Since is an inclusive lower bound on reviewed_at.
type ErrorCitationReviewQuery struct {
	SearchID string
	Since    string
	Limit    int
}

func normalizeErrorCitationVerdict(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case ErrorCitationVerdictCorrect, ErrorCitationVerdictWrong, ErrorCitationVerdictOutdated,
		ErrorCitationVerdictConflict, ErrorCitationVerdictIrrelevant:
		return v, nil
	default:
		return "", fmt.Errorf("%w: verdict must be one of correct, wrong, outdated, conflict or irrelevant, got %q", ErrErrorCitationInvalid, v)
	}
}

func normalizeErrorCitationReviewedAt(v, now string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return now, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return "", fmt.Errorf("%w: reviewed_at must be an RFC3339 timestamp, got %q", ErrErrorCitationInvalid, v)
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}

func normalizeErrorCitationSince(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return "", fmt.Errorf("%w: since must be an RFC3339 timestamp, got %q", ErrErrorCitationInvalid, v)
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}

// SubmitErrorCitationReview creates or updates (same search_id, knowledge_id,
// reviewer) one human review of an adopted search feedback item.
//
// Validation:
//   - search_id must exist (store.ErrNotFound);
//   - knowledge_id must be one of the items returned by that search;
//   - the item's current search_feedback verdict must be "adopted";
//   - reviewer is required, <= 200 runes, and must not equal the feedback
//     submitter (case-insensitive; self-review is rejected);
//   - verdict is one of correct|wrong|outdated|conflict|irrelevant;
//   - reviewed_at, when given, must be RFC3339 (normalized to UTC); defaults
//     to now;
//   - note is trimmed and truncated to 1000 runes with an ellipsis.
//
// Arm is derived from search_event.activation_enabled ("on"/"off") and
// activation_only from the persisted search_feedback row; neither is read from
// the caller. actor is the authenticated admin used for the audit trail.
func (s *Service) SubmitErrorCitationReview(ctx context.Context, in ErrorCitationReviewInput, actor string) (*ErrorCitationReviewResult, error) {
	searchID := strings.TrimSpace(in.SearchID)
	knowledgeID := strings.TrimSpace(in.KnowledgeID)
	reviewer := strings.TrimSpace(in.Reviewer)
	if searchID == "" {
		return nil, fmt.Errorf("%w: search_id is required", ErrErrorCitationInvalid)
	}
	if knowledgeID == "" {
		return nil, fmt.Errorf("%w: knowledge_id is required", ErrErrorCitationInvalid)
	}
	if reviewer == "" {
		return nil, fmt.Errorf("%w: reviewer is required", ErrErrorCitationInvalid)
	}
	if len([]rune(reviewer)) > maxErrorCitationReviewerRunes {
		return nil, fmt.Errorf("%w: reviewer must be at most %d characters", ErrErrorCitationInvalid, maxErrorCitationReviewerRunes)
	}
	verdict, err := normalizeErrorCitationVerdict(in.Verdict)
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	reviewedAt, err := normalizeErrorCitationReviewedAt(in.ReviewedAt, now)
	if err != nil {
		return nil, err
	}
	note := truncateRunes(strings.TrimSpace(in.Note), maxErrorCitationNoteRunes)

	ev, err := s.St.GetSearchEvent(ctx, searchID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var refs []domain.SearchResultRef
	if err := json.Unmarshal([]byte(ev.Results), &refs); err != nil {
		return nil, fmt.Errorf("stored search results are invalid: %w", err)
	}
	found := false
	for _, ref := range refs {
		if ref.KnowledgeID == knowledgeID {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: knowledge_id %q was not returned by search %s", ErrErrorCitationInvalid, knowledgeID, searchID)
	}

	fb, err := s.St.GetSearchFeedback(ctx, searchID, knowledgeID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: %w: knowledge_id %q has no feedback for search %s", ErrErrorCitationInvalid, ErrErrorCitationNotAdopted, knowledgeID, searchID)
		}
		return nil, err
	}
	if fb.Verdict != SearchVerdictAdopted {
		return nil, fmt.Errorf("%w: %w: knowledge_id %q has verdict %q for search %s", ErrErrorCitationInvalid, ErrErrorCitationNotAdopted, knowledgeID, fb.Verdict, searchID)
	}
	if fb.Actor != "" && strings.EqualFold(reviewer, strings.TrimSpace(fb.Actor)) {
		return nil, fmt.Errorf("%w: %w: reviewer %q is the feedback submitter", ErrErrorCitationInvalid, ErrErrorCitationSelfReview, reviewer)
	}

	arm := ErrorCitationArmOff
	if ev.ActivationEnabled {
		arm = ErrorCitationArmOn
	}
	review := domain.ErrorCitationReview{
		ID:             domain.NewID("ecr"),
		SearchID:       ev.ID,
		KnowledgeID:    knowledgeID,
		ActivationOnly: fb.ActivationOnly,
		Arm:            arm,
		Reviewer:       reviewer,
		Verdict:        verdict,
		Note:           note,
		ReviewedAt:     reviewedAt,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	stored, created, err := s.St.UpsertErrorCitationReview(ctx, review)
	if err != nil {
		return nil, err
	}
	_ = s.audit(ctx, actor, "error_citation_review", "search", ev.ID, "", "allow",
		fmt.Sprintf("knowledge_id=%s reviewer=%s verdict=%s arm=%s activation_only=%t reviewed_at=%s created=%t",
			stored.KnowledgeID, stored.Reviewer, stored.Verdict, stored.Arm, stored.ActivationOnly, stored.ReviewedAt, created))
	return &ErrorCitationReviewResult{Created: created, ErrorCitationReview: stored}, nil
}

// ListErrorCitationReviews validates the query and returns reviews newest-first
// for the admin list and offline JSONL export. Since (reviewed_at lower bound,
// inclusive) is validated as RFC3339; an invalid value returns
// ErrErrorCitationInvalid. Limit is defaulted to
// DefaultErrorCitationReviewLimit and capped at MaxErrorCitationReviewLimit.
func (s *Service) ListErrorCitationReviews(ctx context.Context, q ErrorCitationReviewQuery) ([]domain.ErrorCitationReview, error) {
	since, err := normalizeErrorCitationSince(q.Since)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultErrorCitationReviewLimit
	}
	if limit > MaxErrorCitationReviewLimit {
		limit = MaxErrorCitationReviewLimit
	}
	return s.St.ListErrorCitationReviews(ctx, strings.TrimSpace(q.SearchID), since, limit)
}

// ErrorCitationSummary computes the monitor error-citation block for the last
// days (UTC window), mirroring SearchFeedbackSummary's window semantics: only
// searches created at/after since are counted, and the denominator is the
// distinct adopted feedback items of those searches that have >=1 review.
func (s *Service) ErrorCitationSummary(ctx context.Context, days int) (*ErrorCitationSummary, error) {
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339Nano)
	return s.errorCitationSummaryAt(ctx, since)
}

func (s *Service) errorCitationSummaryAt(ctx context.Context, since string) (*ErrorCitationSummary, error) {
	overall, err := s.St.ErrorCitationAggregate(ctx, since)
	if err != nil {
		return nil, err
	}
	byArm, err := s.St.ErrorCitationAggregateByActivation(ctx, since)
	if err != nil {
		return nil, err
	}
	out := &ErrorCitationSummary{
		ReviewedAdoptedItems: overall.ReviewedAdoptedItems,
		Errors:               overall.Errors,
		ErrorCitationRate:    ratioValue(overall.Errors, overall.ReviewedAdoptedItems),
		ByActivationEnabled:  map[string]ErrorCitationArmSummary{},
	}
	for _, arm := range []string{ErrorCitationArmOn, ErrorCitationArmOff} {
		a := byArm[arm]
		out.ByActivationEnabled[arm] = ErrorCitationArmSummary{
			ReviewedAdoptedItems: a.ReviewedAdoptedItems,
			Errors:               a.Errors,
			ErrorCitationRate:    ratioValue(a.Errors, a.ReviewedAdoptedItems),
		}
	}
	return out, nil
}
