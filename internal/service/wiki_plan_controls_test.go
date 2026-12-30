package service

import (
	"context"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
)

func TestWikiPlanDisabledLeavesEventsPendingAndSkipsReconcile(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) {
		p.Enabled = false
		p.LLMEnabled = false
	})
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_plan_disabled", Title: "Plan disabled", Summary: "disabled plan summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	if err := s.RecordWikiChange(ctx, k.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("RunWikiMaintenance (disabled): %v", err)
	}
	pending, _ := st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 1 {
		t.Fatalf("disabled plan consumed event: pending=%d, want 1", len(pending))
	}
	if _, exists := s.wikiCurrentContent(k.NodeID); exists {
		t.Fatal("disabled plan still reconciled a missing Wiki node")
	}

	// Enabling the plan makes the same pending event eligible again.
	plan := DefaultWikiMaintenancePlan("delivery")
	plan.LLMEnabled = false
	if _, err := s.SaveWikiMaintenancePlan(ctx, plan, "admin"); err != nil {
		t.Fatalf("enable plan: %v", err)
	}
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("RunWikiMaintenance (enabled): %v", err)
	}
	pending, _ = st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 0 {
		t.Fatalf("enabled plan did not consume event: pending=%d", len(pending))
	}
}

func TestWikiPlanMergeWindowDelaysYoungEvents(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) {
		p.LLMEnabled = false
		p.MergeWindowSeconds = 60
	})
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_plan_window", Title: "Plan window", Summary: "window summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, k.NodeID, "# Plan window\n\nwindow page\n")
	if err := s.RecordWikiChange(ctx, k.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	// Event is younger than the 60s merge window: it must stay pending.
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("RunWikiMaintenance (young event): %v", err)
	}
	pending, _ := st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 1 {
		t.Fatalf("young event processed before merge window: pending=%d, want 1", len(pending))
	}
	// Once the window has elapsed the event is processed.
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("RunWikiMaintenance (aged event): %v", err)
	}
	pending, _ = st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 0 {
		t.Fatalf("aged event was not processed: pending=%d", len(pending))
	}
}

func TestWikiPlanIntervalDelaysNextRunForDomain(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) {
		p.LLMEnabled = false
		p.IntervalMinutes = 60
		p.MergeWindowSeconds = 30
	})
	first := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_plan_interval_1", Title: "Plan interval 1", Summary: "interval one", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, first.NodeID, "# Plan interval 1\n\ninterval one page\n")
	if err := s.RecordWikiChange(ctx, first.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("first RunWikiMaintenance: %v", err)
	}

	// A second event in the same domain arrives immediately: the per-domain
	// interval_minutes gate leaves it pending even though the merge window has
	// elapsed.
	second := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_plan_interval_2", Title: "Plan interval 2", Summary: "interval two", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, second.NodeID, "# Plan interval 2\n\ninterval two page\n")
	if err := s.RecordWikiChange(ctx, second.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("second RunWikiMaintenance: %v", err)
	}
	pending, _ := st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 1 {
		t.Fatalf("second event not gated by interval_minutes: pending=%d, want 1", len(pending))
	}

	// Pretend the previous domain run is older than the interval: the pending
	// event becomes eligible without restarting the service.
	if err := st.SetSetting(ctx, wikiPlanLastRunSetting, `{"delivery":"2020-01-01T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("third RunWikiMaintenance: %v", err)
	}
	pending, _ = st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 0 {
		t.Fatalf("event not processed after interval elapsed: pending=%d", len(pending))
	}
}
