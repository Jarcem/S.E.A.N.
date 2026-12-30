package service

import (
	"context"
	"encoding/json"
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
	if cfg.BackupIntervalHours != 24 || cfg.BackupKeep != 7 || cfg.BackupMaxTotalMB != 0 ||
		cfg.LogRetentionDays != 30 || cfg.AuditRetentionDays != 90 || cfg.AlertEvalSeconds != 30 ||
		cfg.SchedulerRetentionDays != 7 || !cfg.SchedulerRunHistoryEnabled || cfg.SchedulerRunRetentionDays != 7 ||
		cfg.VectorMaintenanceIntervalHours != 1 || cfg.VectorVersionRetentionHours != 1 || cfg.VectorMaintenanceWaitSeconds != 30 {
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

func TestOperationsConfigLegacyJSONDefaultsAndNormalization(t *testing.T) {
	// An older client only sends the six original fields.
	legacy := `{"backup_interval_hours":12,"backup_keep":14,"log_retention_days":20,"audit_retention_days":60,"alert_eval_seconds":45,"alert_webhook_url":""}`
	var cfg OperationsConfig
	if err := json.Unmarshal([]byte(legacy), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.BackupKeep != 14 {
		t.Fatalf("persisted backup_keep should not be silently overwritten: %+v", cfg)
	}
	if cfg.BackupMaxTotalMB != 0 || cfg.SchedulerRetentionDays != 7 || !cfg.SchedulerRunHistoryEnabled || cfg.SchedulerRunRetentionDays != 7 ||
		cfg.VectorMaintenanceIntervalHours != 1 || cfg.VectorVersionRetentionHours != 1 || cfg.VectorMaintenanceWaitSeconds != 30 {
		t.Fatalf("legacy JSON did not receive new-field defaults: %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("legacy JSON after defaulting should validate: %v", err)
	}

	// Explicitly disabling run history must survive unmarshalling.
	var disabled OperationsConfig
	if err := json.Unmarshal([]byte(`{"scheduler_run_history_enabled":false}`), &disabled); err != nil {
		t.Fatal(err)
	}
	if disabled.SchedulerRunHistoryEnabled {
		t.Fatal("explicit scheduler_run_history_enabled=false was overridden")
	}

	// Zero values for new numeric knobs normalize to defaults; the unlimited
	// backup cap stays 0.
	zeroes := OperationsConfig{BackupMaxTotalMB: 0, SchedulerRetentionDays: 0, SchedulerRunRetentionDays: 0, VectorMaintenanceIntervalHours: 0, VectorVersionRetentionHours: 0, VectorMaintenanceWaitSeconds: 0}
	normalized := NormalizeOperationsConfig(zeroes)
	if normalized.BackupKeep != 7 || normalized.BackupMaxTotalMB != 0 || normalized.SchedulerRetentionDays != 7 || normalized.SchedulerRunRetentionDays != 7 ||
		normalized.VectorMaintenanceIntervalHours != 1 || normalized.VectorVersionRetentionHours != 1 || normalized.VectorMaintenanceWaitSeconds != 30 {
		t.Fatalf("unexpected normalized config: %+v", normalized)
	}
	if err := normalized.Validate(); err != nil {
		t.Fatalf("normalized config should validate: %v", err)
	}

	// Ranges from the storage remediation design.
	bad := DefaultOperationsConfig()
	bad.BackupMaxTotalMB = 10
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid backup_max_total_mb")
	}
	bad = DefaultOperationsConfig()
	bad.SchedulerRetentionDays = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid scheduler_retention_days")
	}
	bad = DefaultOperationsConfig()
	bad.VectorMaintenanceWaitSeconds = 4
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid vector_maintenance_wait_seconds")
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
