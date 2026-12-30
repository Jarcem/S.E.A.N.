package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
)

func TestErrorCitationReviewUpsertListAndFilters(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := domain.Now()

	first := domain.ErrorCitationReview{
		SearchID: "srch_1", KnowledgeID: "k_a", ActivationOnly: true, Arm: "on",
		Reviewer: "alice", Verdict: "correct", Note: "looks right",
		ReviewedAt: "2026-12-01T10:00:00Z", CreatedAt: now, UpdatedAt: now,
	}
	stored, created, err := s.UpsertErrorCitationReview(ctx, first)
	if err != nil || !created {
		t.Fatalf("insert review: created=%v err=%v", created, err)
	}
	if !strings.HasPrefix(stored.ID, "ecr_") {
		t.Fatalf("generated id = %q, want ecr_ prefix", stored.ID)
	}
	createdAt := stored.CreatedAt

	// Re-submitting the same (search_id, knowledge_id, reviewer) updates the
	// row in place: id and created_at stay, verdict/note/reviewed_at change.
	update := stored
	update.ID = "ecr_should_be_ignored"
	update.CreatedAt = "1999-01-01T00:00:00Z"
	update.Verdict = "wrong"
	update.Note = "actually wrong"
	update.ReviewedAt = "2026-12-02T10:00:00Z"
	update.UpdatedAt = "2026-12-02T10:00:05Z"
	updated, created, err := s.UpsertErrorCitationReview(ctx, update)
	if err != nil || created {
		t.Fatalf("update review: created=%v err=%v", created, err)
	}
	if updated.ID != stored.ID || updated.CreatedAt != createdAt {
		t.Fatalf("update changed identity: id=%q created_at=%q, want %q/%q", updated.ID, updated.CreatedAt, stored.ID, createdAt)
	}
	if updated.Verdict != "wrong" || updated.Note != "actually wrong" || updated.ReviewedAt != "2026-12-02T10:00:00Z" || updated.UpdatedAt != "2026-12-02T10:00:05Z" {
		t.Fatalf("update did not persist fields: %+v", updated)
	}

	// Another reviewer on the same item gets a distinct row.
	bob, created, err := s.UpsertErrorCitationReview(ctx, domain.ErrorCitationReview{
		SearchID: "srch_1", KnowledgeID: "k_a", ActivationOnly: true, Arm: "on",
		Reviewer: "bob", Verdict: "outdated", ReviewedAt: "2026-12-03T10:00:00Z",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created {
		t.Fatalf("second reviewer: created=%v err=%v", created, err)
	}
	if bob.ID == stored.ID {
		t.Fatalf("second reviewer reused id %q", bob.ID)
	}

	// A different search/item lands in the off arm.
	off, created, err := s.UpsertErrorCitationReview(ctx, domain.ErrorCitationReview{
		SearchID: "srch_2", KnowledgeID: "k_b", ActivationOnly: false, Arm: "off",
		Reviewer: "alice", Verdict: "correct", ReviewedAt: "2026-12-04T10:00:00Z",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created {
		t.Fatalf("off-arm review: created=%v err=%v", created, err)
	}

	// Newest reviewed_at first, deterministic.
	all, err := s.ListErrorCitationReviews(ctx, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("list all = %d rows, want 3: %+v", len(all), all)
	}
	wantOrder := []string{off.ID, bob.ID, updated.ID}
	for i, want := range wantOrder {
		if all[i].ID != want {
			t.Fatalf("list order[%d] = %s, want %s (all=%+v)", i, all[i].ID, want, all)
		}
	}

	bySearch, err := s.ListErrorCitationReviews(ctx, "srch_1", "", 10)
	if err != nil || len(bySearch) != 2 {
		t.Fatalf("list by search = %d rows, err=%v", len(bySearch), err)
	}
	for _, r := range bySearch {
		if r.SearchID != "srch_1" {
			t.Fatalf("search filter leaked %+v", r)
		}
	}
	since, err := s.ListErrorCitationReviews(ctx, "", "2026-12-03T00:00:00Z", 10)
	if err != nil || len(since) != 2 {
		t.Fatalf("list since = %d rows, err=%v", len(since), err)
	}
	// since is inclusive on reviewed_at.
	inclusive, err := s.ListErrorCitationReviews(ctx, "", "2026-12-02T10:00:00Z", 10)
	if err != nil || len(inclusive) != 3 {
		t.Fatalf("inclusive since = %d rows, err=%v", len(inclusive), err)
	}
	limited, err := s.ListErrorCitationReviews(ctx, "", "", 1)
	if err != nil || len(limited) != 1 || limited[0].ID != off.ID {
		t.Fatalf("limit 1 = %+v, err=%v", limited, err)
	}

	got, err := s.GetErrorCitationReview(ctx, "srch_1", "k_a", "alice")
	if err != nil || got.Verdict != "wrong" || got.ID != stored.ID {
		t.Fatalf("get review = %+v, err=%v", got, err)
	}
	if _, err := s.GetErrorCitationReview(ctx, "srch_1", "k_a", "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing review err = %v, want ErrNotFound", err)
	}

	// The natural key is enforced at the database level as well.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO error_citation_review(id,search_id,knowledge_id,activation_only,arm,reviewer,verdict,note,reviewed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		"ecr_dup", "srch_1", "k_a", 1, "on", "alice", "correct", "", "2026-12-05T00:00:00Z", now, now); err == nil {
		t.Fatal("duplicate (search_id, knowledge_id, reviewer) insert succeeded, want unique violation")
	}
}

func TestErrorCitationAggregateAnyErrorAndActivationArm(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := domain.Now()

	seedSearch := func(id string, enabled bool, createdAt string, rows []domain.SearchFeedback) {
		t.Helper()
		refs := make([]domain.SearchResultRef, 0, len(rows))
		for _, r := range rows {
			refs = append(refs, domain.SearchResultRef{KnowledgeID: r.KnowledgeID, ActivationOnly: r.ActivationOnly})
		}
		raw := marshalRefs(t, refs)
		if err := s.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, APIKeyID: "k", ActivationEnabled: enabled, ResultCount: len(refs), Results: raw, CreatedAt: createdAt}); err != nil {
			t.Fatal(err)
		}
		for i := range rows {
			rows[i].SearchID = id
			if rows[i].TaskOutcome == "" {
				rows[i].TaskOutcome = "success"
			}
			if rows[i].Actor == "" {
				rows[i].Actor = "k"
			}
			if rows[i].CreatedAt == "" {
				rows[i].CreatedAt = createdAt
			}
			if rows[i].UpdatedAt == "" {
				rows[i].UpdatedAt = now
			}
		}
		if err := s.ReplaceSearchFeedback(ctx, id, rows); err != nil {
			t.Fatal(err)
		}
	}
	review := func(searchID, knowledgeID string, activationOnly bool, arm, reviewer, verdict string) {
		t.Helper()
		if _, _, err := s.UpsertErrorCitationReview(ctx, domain.ErrorCitationReview{
			SearchID: searchID, KnowledgeID: knowledgeID, ActivationOnly: activationOnly, Arm: arm,
			Reviewer: reviewer, Verdict: verdict, ReviewedAt: "2026-12-20T10:00:00Z", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	seedSearch("srch_on", true, "2026-12-20T00:00:00Z", []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", ActivationOnly: true},
		{KnowledgeID: "k_b", Verdict: "adopted"},
		{KnowledgeID: "k_c", Verdict: "rejected"},
		{KnowledgeID: "k_d", Verdict: "unused"},
	})
	seedSearch("srch_off", false, "2026-12-20T00:00:00Z", []domain.SearchFeedback{
		{KnowledgeID: "k_e", Verdict: "adopted"},
	})
	seedSearch("srch_old", true, "2020-01-01T00:00:00Z", []domain.SearchFeedback{
		{KnowledgeID: "k_old", Verdict: "adopted", ActivationOnly: true},
	})

	// Adopted item with two reviewers: one correct, one wrong => error (counted once).
	review("srch_on", "k_a", true, "on", "alice", "correct")
	review("srch_on", "k_a", true, "on", "bob", "wrong")
	// Adopted item with only correct reviews => not an error.
	review("srch_on", "k_b", false, "on", "alice", "correct")
	// Non-adopted feedback items have reviews but must not enter the denominator.
	review("srch_on", "k_c", false, "on", "alice", "wrong")
	review("srch_on", "k_d", false, "on", "alice", "wrong")
	// Off arm: any non-correct verdict (outdated) counts as an error.
	review("srch_off", "k_e", false, "off", "alice", "outdated")
	// Review for a search outside the window.
	review("srch_old", "k_old", true, "on", "alice", "wrong")
	// Orphan review with no search/feedback (legacy or deleted rows).
	review("srch_missing", "k_missing", false, "on", "alice", "wrong")
	review("srch_off", "k_no_feedback", false, "off", "alice", "wrong")

	const since = "2026-12-01T00:00:00Z"
	overall, err := s.ErrorCitationAggregate(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	// Items: on/k_a (error), on/k_b (ok), off/k_e (error).
	if overall.ReviewedAdoptedItems != 3 || overall.Errors != 2 {
		t.Fatalf("overall aggregate = %+v, want reviewed=3 errors=2", overall)
	}
	byArm, err := s.ErrorCitationAggregateByActivation(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if on := byArm["on"]; on.ReviewedAdoptedItems != 2 || on.Errors != 1 {
		t.Fatalf("on arm = %+v, want reviewed=2 errors=1", on)
	}
	if off := byArm["off"]; off.ReviewedAdoptedItems != 1 || off.Errors != 1 {
		t.Fatalf("off arm = %+v, want reviewed=1 errors=1", off)
	}
	// Nothing before the window counts.
	empty, err := s.ErrorCitationAggregate(ctx, "2030-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if empty.ReviewedAdoptedItems != 0 || empty.Errors != 0 {
		t.Fatalf("future since aggregate = %+v, want zero", empty)
	}
	// Legacy-style search_feedback row with no reviews never enters the denominator.
	seedSearch("srch_legacy", false, "2026-12-20T00:00:00Z", []domain.SearchFeedback{
		{KnowledgeID: "k_legacy", Verdict: "adopted"},
	})
	afterLegacy, err := s.ErrorCitationAggregate(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if afterLegacy.ReviewedAdoptedItems != 3 || afterLegacy.Errors != 2 {
		t.Fatalf("legacy feedback without reviews changed aggregate: %+v", afterLegacy)
	}
}

func marshalRefs(t *testing.T, refs []domain.SearchResultRef) string {
	t.Helper()
	if len(refs) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.WriteString("[")
	for i, r := range refs {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"knowledge_id":"`)
		b.WriteString(r.KnowledgeID)
		b.WriteString(`"`)
		if r.ActivationOnly {
			b.WriteString(`,"activation_only":true`)
		}
		b.WriteString("}")
	}
	b.WriteString("]")
	return b.String()
}
