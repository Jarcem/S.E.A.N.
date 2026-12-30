package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

func seedCitationSearch(t *testing.T, st *store.Store, id string, activationEnabled bool, createdAt string, rows []domain.SearchFeedback) {
	t.Helper()
	ctx := context.Background()
	refs := make([]domain.SearchResultRef, 0, len(rows))
	for _, r := range rows {
		refs = append(refs, domain.SearchResultRef{KnowledgeID: r.KnowledgeID, ActivationOnly: r.ActivationOnly})
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	if createdAt == "" {
		createdAt = domain.Now()
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: id, APIKeyID: "key_agent", ActivationEnabled: activationEnabled,
		ResultCount: len(refs), ActivationOnlyCount: countActivationOnly(refs),
		Results: string(raw), CreatedAt: createdAt,
	}); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].SearchID = id
		if rows[i].TaskOutcome == "" {
			rows[i].TaskOutcome = "success"
		}
		if rows[i].Actor == "" {
			rows[i].Actor = "key:submitter"
		}
		if rows[i].CreatedAt == "" {
			rows[i].CreatedAt = createdAt
		}
		if rows[i].UpdatedAt == "" {
			rows[i].UpdatedAt = createdAt
		}
	}
	if err := st.ReplaceSearchFeedback(ctx, id, rows); err != nil {
		t.Fatal(err)
	}
}

func countActivationOnly(refs []domain.SearchResultRef) int {
	n := 0
	for _, r := range refs {
		if r.ActivationOnly {
			n++
		}
	}
	return n
}

func TestSubmitErrorCitationReviewValidationAndDerivation(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	seedCitationSearch(t, st, "srch_on", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", ActivationOnly: true},
		{KnowledgeID: "k_b", Verdict: "rejected"},
		{KnowledgeID: "k_unused", Verdict: "unused"},
		{KnowledgeID: "k_self", Verdict: "adopted", Actor: "key:submitter"},
	})
	seedCitationSearch(t, st, "srch_off", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_c", Verdict: "adopted"},
	})

	valid := func() ErrorCitationReviewInput {
		return ErrorCitationReviewInput{
			SearchID: "srch_on", KnowledgeID: "k_a", Reviewer: "alice",
			Verdict: "correct", Note: "looks right", ReviewedAt: "2026-12-20T12:00:00+08:00",
		}
	}

	badCases := []struct {
		name string
		in   ErrorCitationReviewInput
		want error
	}{
		{"missing search_id", ErrorCitationReviewInput{KnowledgeID: "k_a", Reviewer: "alice", Verdict: "correct"}, ErrErrorCitationInvalid},
		{"missing knowledge_id", ErrorCitationReviewInput{SearchID: "srch_on", Reviewer: "alice", Verdict: "correct"}, ErrErrorCitationInvalid},
		{"missing reviewer", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_a", Verdict: "correct"}, ErrErrorCitationInvalid},
		{"invalid verdict", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_a", Reviewer: "alice", Verdict: "maybe"}, ErrErrorCitationInvalid},
		{"invalid reviewed_at", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_a", Reviewer: "alice", Verdict: "correct", ReviewedAt: "yesterday"}, ErrErrorCitationInvalid},
		{"reviewer too long", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_a", Reviewer: strings.Repeat("r", 201), Verdict: "correct"}, ErrErrorCitationInvalid},
		{"knowledge not returned", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_zzz", Reviewer: "alice", Verdict: "correct"}, ErrErrorCitationInvalid},
		{"rejected item", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_b", Reviewer: "alice", Verdict: "correct"}, ErrErrorCitationNotAdopted},
		{"unused item", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_unused", Reviewer: "alice", Verdict: "correct"}, ErrErrorCitationNotAdopted},
		{"self review", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_self", Reviewer: "key:submitter", Verdict: "correct"}, ErrErrorCitationSelfReview},
		{"self review case-insensitive", ErrorCitationReviewInput{SearchID: "srch_on", KnowledgeID: "k_self", Reviewer: " KEY:Submitter ", Verdict: "correct"}, ErrErrorCitationSelfReview},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.SubmitErrorCitationReview(ctx, tc.in, "admin:test"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == ErrErrorCitationNotAdopted || tc.want == ErrErrorCitationSelfReview {
				if _, err := s.SubmitErrorCitationReview(ctx, tc.in, "admin:test"); !errors.Is(err, ErrErrorCitationInvalid) {
					t.Fatalf("err = %v, want it to also match ErrErrorCitationInvalid", err)
				}
			}
		})
	}

	// Missing search surfaces as store.ErrNotFound (HTTP 404), not a validation error.
	missing := valid()
	missing.SearchID = "srch_missing"
	if _, err := s.SubmitErrorCitationReview(ctx, missing, "admin:test"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing search err = %v, want store.ErrNotFound", err)
	}
	// A returned item with no feedback row is not adopted either.
	seedCitationSearch(t, st, "srch_nofb", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_present", Verdict: "adopted"},
		{KnowledgeID: "k_absent", Verdict: "adopted"},
	})
	if err := st.ReplaceSearchFeedback(ctx, "srch_nofb", []domain.SearchFeedback{
		{SearchID: "srch_nofb", KnowledgeID: "k_present", Verdict: "adopted", TaskOutcome: "success", Actor: "key:submitter", CreatedAt: domain.Now(), UpdatedAt: domain.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitErrorCitationReview(ctx, ErrorCitationReviewInput{SearchID: "srch_nofb", KnowledgeID: "k_absent", Reviewer: "alice", Verdict: "correct"}, "admin:test"); !errors.Is(err, ErrErrorCitationNotAdopted) {
		t.Fatalf("returned item without feedback row err = %v, want ErrErrorCitationNotAdopted", err)
	}

	// Valid on-arm submission: verdict is normalized, note truncated, reviewed_at
	// normalized to UTC and activation_only comes from the feedback row.
	longNote := strings.Repeat("x", 1200)
	in := valid()
	in.Verdict = "WRONG"
	in.Note = "  " + longNote + "  "
	first, err := s.SubmitErrorCitationReview(ctx, in, "admin:test")
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created {
		t.Fatal("first submission should create a review")
	}
	rev := first.ErrorCitationReview
	if !strings.HasPrefix(rev.ID, "ecr_") || rev.Arm != "on" || !rev.ActivationOnly {
		t.Fatalf("derived fields wrong: %+v", rev)
	}
	if rev.Verdict != "wrong" || rev.Reviewer != "alice" || rev.SearchID != "srch_on" || rev.KnowledgeID != "k_a" {
		t.Fatalf("normalized fields wrong: %+v", rev)
	}
	if rev.ReviewedAt != "2026-12-20T04:00:00Z" {
		t.Fatalf("reviewed_at = %q, want 2026-12-20T04:00:00Z", rev.ReviewedAt)
	}
	if got := utf8.RuneCountInString(rev.Note); got != 1001 || !strings.HasSuffix(rev.Note, "…") {
		t.Fatalf("note not truncated with ellipsis: runes=%d suffix=%q", got, rev.Note[max(0, len(rev.Note)-3):])
	}
	if rev.CreatedAt == "" || rev.UpdatedAt == "" {
		t.Fatalf("timestamps missing: %+v", rev)
	}

	// Re-submitting the same reviewer updates the row in place.
	update := valid()
	update.Verdict = "correct"
	update.Note = "fixed"
	update.ReviewedAt = ""
	second, err := s.SubmitErrorCitationReview(ctx, update, "admin:test")
	if err != nil {
		t.Fatal(err)
	}
	if second.Created {
		t.Fatal("re-submission should update, not create")
	}
	if second.ID != rev.ID || second.CreatedAt != rev.CreatedAt {
		t.Fatalf("update changed identity: %+v vs %+v", second.ErrorCitationReview, rev)
	}
	if second.Verdict != "correct" || second.Note != "fixed" || second.ReviewedAt == "" {
		t.Fatalf("update not persisted: %+v", second.ErrorCitationReview)
	}

	// A different reviewer creates a second row for the same item.
	other := valid()
	other.Reviewer = "bob"
	other.Verdict = "outdated"
	other.ReviewedAt = "2026-12-21T00:00:00Z"
	third, err := s.SubmitErrorCitationReview(ctx, other, "admin:test")
	if err != nil {
		t.Fatal(err)
	}
	if !third.Created || third.ID == rev.ID {
		t.Fatalf("second reviewer should create a distinct row: %+v", third)
	}

	// Off-arm item: arm and activation_only both derive from server state.
	offIn := ErrorCitationReviewInput{SearchID: "srch_off", KnowledgeID: "k_c", Reviewer: "alice", Verdict: "irrelevant", ReviewedAt: "2026-12-22T00:00:00Z"}
	off, err := s.SubmitErrorCitationReview(ctx, offIn, "admin:test")
	if err != nil {
		t.Fatal(err)
	}
	if off.Arm != "off" || off.ActivationOnly {
		t.Fatalf("off-arm derivation wrong: %+v", off.ErrorCitationReview)
	}

	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	audited := 0
	for _, e := range events {
		if e.Action == "error_citation_review" {
			audited++
			if e.ResourceType != "search" || e.ResourceID == "" || !strings.Contains(e.Detail, "reviewer=") {
				t.Fatalf("unexpected review audit event: %+v", e)
			}
		}
	}
	if audited != 4 {
		t.Fatalf("error_citation_review audit events = %d, want 4", audited)
	}
}

func TestErrorCitationSummaryAndMultipleReviewers(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)

	// Empty state: both arms present, rates null.
	empty, err := s.ErrorCitationSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if empty.ReviewedAdoptedItems != 0 || empty.Errors != 0 || empty.ErrorCitationRate != nil {
		t.Fatalf("empty summary = %+v, want 0/0/null", empty)
	}
	for _, arm := range []string{"on", "off"} {
		a, ok := empty.ByActivationEnabled[arm]
		if !ok {
			t.Fatalf("empty summary missing arm %q", arm)
		}
		if a.ReviewedAdoptedItems != 0 || a.Errors != 0 || a.ErrorCitationRate != nil {
			t.Fatalf("empty %s arm = %+v, want 0/0/null", arm, a)
		}
	}

	seedCitationSearch(t, st, "srch_on", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", ActivationOnly: true, Actor: "key:agent"},
		{KnowledgeID: "k_b", Verdict: "adopted", Actor: "key:agent"},
		{KnowledgeID: "k_c", Verdict: "adopted", Actor: "key:agent"},
		{KnowledgeID: "k_d", Verdict: "rejected", Actor: "key:agent"},
		{KnowledgeID: "k_e", Verdict: "unused", Actor: "key:agent"},
	})
	seedCitationSearch(t, st, "srch_off", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_f", Verdict: "adopted", Actor: "key:agent"},
		{KnowledgeID: "k_g", Verdict: "adopted", Actor: "key:agent"},
		{KnowledgeID: "k_h", Verdict: "adopted", Actor: "key:agent"}, // adopted, never reviewed
	})
	seedCitationSearch(t, st, "srch_old", true, "2020-01-01T00:00:00Z", []domain.SearchFeedback{
		{KnowledgeID: "k_old", Verdict: "adopted", ActivationOnly: true, Actor: "key:agent"},
	})

	submit := func(searchID, knowledgeID, reviewer, verdict string) {
		t.Helper()
		if _, err := s.SubmitErrorCitationReview(ctx, ErrorCitationReviewInput{
			SearchID: searchID, KnowledgeID: knowledgeID, Reviewer: reviewer, Verdict: verdict,
		}, "admin:test"); err != nil {
			t.Fatalf("submit %s/%s/%s: %v", searchID, knowledgeID, reviewer, err)
		}
	}
	// On arm: k_a has conflicting reviewers (correct + wrong) => error, counted once;
	// k_b is correct; k_c is outdated => error.
	submit("srch_on", "k_a", "alice", "correct")
	submit("srch_on", "k_a", "bob", "wrong")
	submit("srch_on", "k_b", "alice", "correct")
	submit("srch_on", "k_c", "alice", "outdated")
	// Off arm: k_f wrong => error; k_g two correct reviewers => not an error.
	submit("srch_off", "k_f", "alice", "wrong")
	submit("srch_off", "k_g", "alice", "correct")
	submit("srch_off", "k_g", "bob", "correct")

	// Direct store rows model legacy/orphan data: reviews for rejected/unused
	// feedback, for an out-of-window search, and for a missing search. None
	// may affect the monitor aggregate.
	upsertRaw := func(searchID, knowledgeID string, activationOnly bool, arm, verdict string) {
		t.Helper()
		now := domain.Now()
		if _, _, err := st.UpsertErrorCitationReview(ctx, domain.ErrorCitationReview{
			SearchID: searchID, KnowledgeID: knowledgeID, ActivationOnly: activationOnly, Arm: arm,
			Reviewer: "legacy-reviewer", Verdict: verdict, ReviewedAt: now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	upsertRaw("srch_on", "k_d", false, "on", "wrong")
	upsertRaw("srch_on", "k_e", false, "on", "wrong")
	upsertRaw("srch_old", "k_old", true, "on", "wrong")
	upsertRaw("srch_missing", "k_missing", false, "on", "wrong")

	ec, err := s.ErrorCitationSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	// Reviewed adopted items: on/k_a(5), on/k_b(ok), on/k_c(5), off/k_f(5), off/k_g(ok) = 5 items, 3 errors.
	if ec.ReviewedAdoptedItems != 5 || ec.Errors != 3 || !near(ec.ErrorCitationRate, 0.6) {
		t.Fatalf("overall error citation = %+v, want reviewed=5 errors=3 rate=0.6", ec)
	}
	on := ec.ByActivationEnabled["on"]
	if on.ReviewedAdoptedItems != 3 || on.Errors != 2 || !near(on.ErrorCitationRate, 2.0/3.0) {
		t.Fatalf("on arm = %+v, want reviewed=3 errors=2 rate=2/3", on)
	}
	off := ec.ByActivationEnabled["off"]
	if off.ReviewedAdoptedItems != 2 || off.Errors != 1 || !near(off.ErrorCitationRate, 0.5) {
		t.Fatalf("off arm = %+v, want reviewed=2 errors=1 rate=0.5", off)
	}

	// monitor.feedback carries the block and keeps by_activation_enabled intact.
	sum, err := s.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if sum.ErrorCitation.ReviewedAdoptedItems != 5 || sum.ErrorCitation.Errors != 3 || !near(sum.ErrorCitation.ErrorCitationRate, 0.6) {
		t.Fatalf("SearchFeedbackSummary error_citation = %+v", sum.ErrorCitation)
	}
	if got := sum.ErrorCitation.ByActivationEnabled["on"]; got.ReviewedAdoptedItems != 3 || got.Errors != 2 {
		t.Fatalf("SearchFeedbackSummary on arm = %+v", got)
	}
	if got := sum.ErrorCitation.ByActivationEnabled["off"]; got.ReviewedAdoptedItems != 2 || got.Errors != 1 {
		t.Fatalf("SearchFeedbackSummary off arm = %+v", got)
	}
	if sum.ByActivationEnabled == nil {
		t.Fatal("SearchFeedbackSummary by_activation_enabled missing")
	}
	if onFb := sum.ByActivationEnabled["on"]; onFb.SearchesTotal != 1 || onFb.Adopted != 3 {
		t.Fatalf("feedback on arm = %+v", onFb)
	}
	if offFb := sum.ByActivationEnabled["off"]; offFb.SearchesTotal != 1 || offFb.Adopted != 3 {
		t.Fatalf("feedback off arm = %+v", offFb)
	}
}

func TestListErrorCitationReviewsQuery(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	seedCitationSearch(t, st, "srch_q1", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", Actor: "key:agent"},
		{KnowledgeID: "k_b", Verdict: "adopted", Actor: "key:agent"},
	})
	seedCitationSearch(t, st, "srch_q2", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_c", Verdict: "adopted", Actor: "key:agent"},
	})
	for _, in := range []ErrorCitationReviewInput{
		{SearchID: "srch_q1", KnowledgeID: "k_a", Reviewer: "alice", Verdict: "wrong", ReviewedAt: "2026-12-10T00:00:00Z"},
		{SearchID: "srch_q1", KnowledgeID: "k_b", Reviewer: "alice", Verdict: "correct", ReviewedAt: "2026-12-12T00:00:00Z"},
		{SearchID: "srch_q2", KnowledgeID: "k_c", Reviewer: "alice", Verdict: "conflict", ReviewedAt: "2026-12-14T00:00:00Z"},
	} {
		if _, err := s.SubmitErrorCitationReview(ctx, in, "admin:test"); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.ListErrorCitationReviews(ctx, ErrorCitationReviewQuery{})
	if err != nil || len(all) != 3 {
		t.Fatalf("list all = %d rows, err=%v", len(all), err)
	}
	// Default order is newest reviewed_at first.
	if all[0].SearchID != "srch_q2" || all[1].KnowledgeID != "k_b" || all[2].KnowledgeID != "k_a" {
		t.Fatalf("unexpected order: %+v", all)
	}
	bySearch, err := s.ListErrorCitationReviews(ctx, ErrorCitationReviewQuery{SearchID: "srch_q1", Limit: 10})
	if err != nil || len(bySearch) != 2 {
		t.Fatalf("search filter = %d rows, err=%v", len(bySearch), err)
	}
	since, err := s.ListErrorCitationReviews(ctx, ErrorCitationReviewQuery{Since: "2026-12-12T00:00:00+00:00", Limit: 10})
	if err != nil || len(since) != 2 {
		t.Fatalf("since filter = %d rows, err=%v", len(since), err)
	}
	limited, err := s.ListErrorCitationReviews(ctx, ErrorCitationReviewQuery{Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].SearchID != "srch_q2" {
		t.Fatalf("limit 1 = %+v, err=%v", limited, err)
	}
	if _, err := s.ListErrorCitationReviews(ctx, ErrorCitationReviewQuery{Since: "not-a-time"}); !errors.Is(err, ErrErrorCitationInvalid) {
		t.Fatalf("invalid since err = %v, want ErrErrorCitationInvalid", err)
	}
}
