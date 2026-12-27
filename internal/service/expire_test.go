package service

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func TestExpireKnowledge(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := domain.Now()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	save := func(id string, validTo *string) {
		k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: acl}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	save("k_expired", &past)
	save("k_active", nil)

	n, err := s.ExpireKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expired = %d, want 1", n)
	}
	k1, _ := st.GetKnowledge(ctx, "k_expired")
	if k1.Status != "expired" {
		t.Fatalf("k_expired status = %q", k1.Status)
	}
	k2, _ := st.GetKnowledge(ctx, "k_active")
	if k2.Status != "active" {
		t.Fatalf("k_active status = %q", k2.Status)
	}
}

func saveExpiryFixture(t *testing.T, st *store.Store, acl, id, status string, validTo *string) {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", ACLPolicyID: acl, Status: status, Confidence: 0.9, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: acl}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
}

func TestExpireKnowledgeCreatesExpiryReviewTickets(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	within := now.Add(3 * 24 * time.Hour).Format(time.RFC3339Nano)
	near := now.Add(time.Hour).Format(time.RFC3339Nano)
	outside := now.Add(10 * 24 * time.Hour).Format(time.RFC3339Nano)
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	invalid := now.Add(24*time.Hour).Format("2006-01-02") + "T99:99:99Z"

	saveExpiryFixture(t, st, acl, "k_review_active", "active", &within)
	saveExpiryFixture(t, st, acl, "k_review_provisional", "provisional", &near)
	saveExpiryFixture(t, st, acl, "k_review_outside", "active", &outside)
	saveExpiryFixture(t, st, acl, "k_review_due", "active", &past)
	saveExpiryFixture(t, st, acl, "k_review_archived", "archived", &within)
	saveExpiryFixture(t, st, acl, "k_review_no_valid", "active", nil)
	saveExpiryFixture(t, st, acl, "k_review_invalid", "active", &invalid)

	n, err := s.ExpireKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expired = %d, want 1", n)
	}
	due, err := st.GetKnowledge(ctx, "k_review_due")
	if err != nil {
		t.Fatal(err)
	}
	if due.Status != "expired" {
		t.Fatalf("due knowledge status = %q, want expired", due.Status)
	}

	openTickets := func() map[string]domain.DecisionTicket {
		t.Helper()
		tickets, err := st.ListDecisionTickets(ctx, "open", 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]domain.DecisionTicket{}
		for _, tk := range tickets {
			if tk.Kind != "expiry_review" {
				t.Fatalf("unexpected open ticket kind %q: %+v", tk.Kind, tk)
			}
			if _, dup := out[tk.KnowledgeID]; dup {
				t.Fatalf("duplicate open expiry_review ticket for %s", tk.KnowledgeID)
			}
			out[tk.KnowledgeID] = tk
		}
		return out
	}

	got := openTickets()
	wantIDs := []string{"k_review_active", "k_review_provisional"}
	if len(got) != len(wantIDs) {
		t.Fatalf("open expiry_review tickets = %+v, want %v", got, wantIDs)
	}
	for _, id := range wantIDs {
		tk, ok := got[id]
		if !ok {
			t.Fatalf("missing expiry_review ticket for %s", id)
		}
		if tk.Status != "open" || tk.CreatedBy != "system" || tk.Reason == "" || tk.CreatedAt == "" {
			t.Fatalf("unexpected expiry_review ticket for %s: %+v", id, tk)
		}
	}
	for _, id := range []string{"k_review_outside", "k_review_due", "k_review_archived", "k_review_no_valid", "k_review_invalid"} {
		if _, ok := got[id]; ok {
			t.Fatalf("unexpected expiry_review ticket for %s", id)
		}
	}

	// Re-running the expiry job is idempotent: existing open tickets are not duplicated.
	if n, err := s.ExpireKnowledge(ctx); err != nil || n != 0 {
		t.Fatalf("second expiry run = (%d, %v), want (0, nil)", n, err)
	}
	if again := openTickets(); len(again) != len(wantIDs) {
		t.Fatalf("open tickets after re-run = %d, want %d: %+v", len(again), len(wantIDs), again)
	}
}

func TestExpiryReviewRespectsConfiguredDays(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	gov, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gov.ExpiryReviewDays = 2
	if _, err := s.SaveGovernanceConfig(ctx, gov, "test"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	fiveDays := now.Add(5 * 24 * time.Hour).Format(time.RFC3339Nano)
	oneDay := now.Add(24 * time.Hour).Format(time.RFC3339Nano)
	soon := now.Add(30 * time.Minute).Format(time.RFC3339Nano)
	saveExpiryFixture(t, st, acl, "k_cfg_five", "active", &fiveDays)
	saveExpiryFixture(t, st, acl, "k_cfg_one", "active", &oneDay)

	openIDs := func() map[string]bool {
		t.Helper()
		tickets, err := st.ListDecisionTickets(ctx, "open", 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, tk := range tickets {
			out[tk.KnowledgeID] = true
		}
		return out
	}
	assertOpen := func(want ...string) {
		t.Helper()
		got := openIDs()
		if len(got) != len(want) {
			t.Fatalf("open ticket knowledges = %v, want %v", got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("open ticket knowledges = %v, want %v", got, want)
			}
		}
	}

	if _, err := s.ExpireKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	assertOpen("k_cfg_one")

	// 0 disables expiry-review ticket generation.
	gov.ExpiryReviewDays = 0
	if _, err := s.SaveGovernanceConfig(ctx, gov, "test"); err != nil {
		t.Fatal(err)
	}
	saveExpiryFixture(t, st, acl, "k_cfg_disabled", "active", &soon)
	if _, err := s.ExpireKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	assertOpen("k_cfg_one")

	// Widening the window takes effect on the next run.
	gov.ExpiryReviewDays = 10
	if _, err := s.SaveGovernanceConfig(ctx, gov, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	assertOpen("k_cfg_one", "k_cfg_five", "k_cfg_disabled")
}

func TestExpiryReviewSkipsKnowledgeWithOpenTicket(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	soon := time.Now().UTC().Add(3 * 24 * time.Hour).Format(time.RFC3339Nano)
	saveExpiryFixture(t, st, acl, "k_open_ticket", "active", &soon)
	existing := domain.DecisionTicket{ID: "ticket_existing", KnowledgeID: "k_open_ticket", Kind: "conflict", Reason: "existing review", Status: "open", CreatedBy: "admin", CreatedAt: domain.Now()}
	if err := st.CreateDecisionTicket(ctx, existing); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	open, err := st.ListDecisionTickets(ctx, "open", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != "ticket_existing" {
		t.Fatalf("open tickets = %+v, want only existing ticket", open)
	}

	// Once the existing ticket is decided, a later expiry run can open the
	// expiry_review ticket for the still-active item.
	if _, _, err := st.DecideDecisionTicket(ctx, "ticket_existing", "rejected", "admin", "handled"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	open, err = st.ListDecisionTickets(ctx, "open", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Kind != "expiry_review" || open[0].KnowledgeID != "k_open_ticket" {
		t.Fatalf("open tickets after closing existing = %+v, want one expiry_review", open)
	}
}
