package service

import (
	"context"
	"math"
	"testing"
)

func TestGovernanceConfigDefaultsAndSave(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	cfg, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DedupThreshold != 0.9 || cfg.ConflictSimilarity != 0.6 || cfg.LowConfidenceFactor != 0.5 || !cfg.LLMConflictResolution || cfg.LLMConflictMinConfidence != 0.6 || cfg.ExpiryReviewDays != 7 {
		t.Fatalf("unexpected governance defaults: %+v", cfg)
	}
	if cfg.LowConfidenceThreshold != nil || cfg.AuthorityRules == nil {
		t.Fatalf("expected nil low_confidence_threshold and empty authority_rules: %+v", cfg)
	}
	cfg.DedupThreshold = 0.85
	if _, err := s.SaveGovernanceConfig(ctx, cfg, "test"); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.DedupThreshold != 0.85 {
		t.Fatalf("dedup threshold not persisted: %+v", got)
	}
}

func TestGovernanceConfigValidation(t *testing.T) {
	c := DefaultGovernanceConfig()
	c.DedupThreshold = 1.5
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid dedup_threshold error")
	}
	c = DefaultGovernanceConfig()
	c.AuthorityRules = []map[string]any{{"level": float64(6)}}
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid authority level error")
	}
}

func TestDistillConsistencyConfig(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	cfg, err := s.LoadDistillConsistencyConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GapPolicy != "wait" || cfg.GapWaitTimeoutSec != 300 || cfg.SessionLeaseMinutes != 10 || cfg.DistillMaxRetries != 3 {
		t.Fatalf("unexpected distill consistency defaults: %+v", cfg)
	}
	// Existing stored configs keep their stored gap_policy (an install that
	// explicitly saved skip must not silently switch to wait on upgrade).
	if err := s.St.SetSetting(ctx, distillConsistencyConfigSetting, `{"gap_policy":"skip","gap_wait_timeout_sec":120,"session_lease_minutes":10,"distill_max_retries":3}`); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadDistillConsistencyConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.GapPolicy != "skip" || loaded.GapWaitTimeoutSec != 120 {
		t.Fatalf("stored skip config was not preserved: %+v", loaded)
	}
	cfg.GapPolicy = "skip"
	cfg.SessionLeaseMinutes = 20
	if _, err := s.SaveDistillConsistencyConfig(ctx, cfg, "test"); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.LoadDistillConsistencyConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.GapPolicy != "skip" || loaded.SessionLeaseMinutes != 20 {
		t.Fatalf("explicit skip config was not persisted: %+v", loaded)
	}
	cfg.GapPolicy = "bogus"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid gap_policy error")
	}
}

func TestTaxonomyReplanConfig(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	cfg, err := s.LoadTaxonomyReplanConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.LLMTaxonomyReplanEnabled || cfg.MinConfidence != 0.6 || !cfg.AllowNewProject || !cfg.AllowNewKnowledgeDomain || !cfg.HumanOverrideLocks || !cfg.SNNRelatednessEnabled || cfg.SNNRelatednessWeight != 0.37 {
		t.Fatalf("unexpected taxonomy replan defaults: %+v", cfg)
	}
	cfg.SNNRelatednessEnabled = true
	cfg.SNNRelatednessWeight = 0.2
	if _, err := s.SaveTaxonomyReplanConfig(ctx, cfg, "test"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []float64{2, -0.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		cfg.SNNRelatednessWeight = bad
		if err := cfg.Validate(); err == nil {
			t.Fatalf("expected invalid snn_relatedness_weight error for %v", bad)
		}
	}
	for _, good := range []float64{0, 0.25, 1} {
		cfg.SNNRelatednessWeight = good
		if err := cfg.Validate(); err != nil {
			t.Fatalf("snn_relatedness_weight %v rejected: %v", good, err)
		}
	}
}

func TestOperationsConfig(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	cfg, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BackupIntervalHours != 24 || cfg.BackupKeep != 14 || cfg.LogRetentionDays != 30 || cfg.AuditRetentionDays != 90 || cfg.AlertEvalSeconds != 30 {
		t.Fatalf("unexpected operations defaults: %+v", cfg)
	}
	cfg.AlertEvalSeconds = 10
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid alert_eval_seconds error")
	}
	cfg.AlertEvalSeconds = 60
	cfg.AlertWebhookURL = "https://example.invalid/hook"
	if _, err := s.SaveOperationsConfig(ctx, cfg, "test"); err != nil {
		t.Fatal(err)
	}
}

func TestWikiMaintenancePlans(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 0 {
		t.Fatalf("expected no plans, got %d", len(plans))
	}
	p := DefaultWikiMaintenancePlan("domain-a")
	if _, err := s.SaveWikiMaintenancePlan(ctx, p, "test"); err != nil {
		t.Fatal(err)
	}
	p.IntervalMinutes = 90
	if _, err := s.SaveWikiMaintenancePlan(ctx, p, "test"); err != nil {
		t.Fatal(err)
	}
	plans, err = s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].IntervalMinutes != 90 {
		t.Fatalf("plan upsert failed: %+v", plans)
	}
	bad := DefaultWikiMaintenancePlan("domain-b")
	bad.MergeWindowSeconds = 5
	if _, err := s.SaveWikiMaintenancePlan(ctx, bad, "test"); err == nil {
		t.Fatal("expected merge_window_seconds range error")
	}
	plans, err = s.DeleteWikiMaintenancePlan(ctx, "domain-a", "test")
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 0 {
		t.Fatalf("delete did not remove plan: %+v", plans)
	}
}
