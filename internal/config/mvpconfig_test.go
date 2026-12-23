package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseLegacyTokenBudgetMigratesToDistillLimit(t *testing.T) {
	raw := "{\"seed\":7,\"search_vector_weight\":0.5,\"search_bm25_weight\":0.3,\"search_activation_weight\":0.2,\"confidence_publish_threshold\":0.7,\"observation_window_hours\":1,\"merge_window_seconds\":60,\"daily_token_budget\":160933,\"circuit_breaker_failure_rate\":0.2,\"version\":1}"
	c, err := ParseMVPConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.DailyDistillLimit != 160 {
		t.Fatalf("DailyDistillLimit = %d, want 160", c.DailyDistillLimit)
	}
	out := c.JSON()
	if strings.Contains(out, "daily_token_budget") || !strings.Contains(out, "daily_distill_limit") {
		t.Fatalf("migrated JSON should use daily_distill_limit: %s", out)
	}
	// New configs stay unchanged and zero means unlimited.
	var zero MVPConfig
	_ = json.Unmarshal([]byte("{\"seed\":1,\"search_vector_weight\":1,\"search_bm25_weight\":0,\"search_activation_weight\":0,\"confidence_publish_threshold\":0.5,\"circuit_breaker_failure_rate\":0.2,\"version\":1,\"daily_distill_limit\":0}"), &zero)
	if err := zero.Validate(); err != nil {
		t.Fatalf("zero distill limit (unlimited) should validate: %v", err)
	}
}

func TestGenerateMVPConfigDeterministicAndValid(t *testing.T) {
	a := GenerateMVPConfig(20261221)
	b := GenerateMVPConfig(20261221)
	if a != b {
		t.Fatalf("same seed produced different config: %+v vs %+v", a, b)
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("generated config invalid: %v", err)
	}
	sum := a.SearchVector + a.SearchBM25 + a.SearchActivation
	if sum < 0.99 || sum > 1.01 {
		t.Fatalf("weights do not sum to one: %v", sum)
	}
	if a.SearchActivation < 0 {
		t.Fatalf("negative activation weight: %v", a.SearchActivation)
	}
	if a.ObservationHours < 1 {
		t.Fatalf("observation window must default >= 1h, got %d", a.ObservationHours)
	}
	if !a.AutoPublishEnabled {
		t.Fatal("auto-publish should default enabled")
	}
	if c := GenerateMVPConfig(20261222); c == a {
		t.Fatal("different seed unexpectedly produced identical config")
	}
}

func TestParseMVPConfigAutoPublishDefault(t *testing.T) {
	// Legacy configs without the field keep auto-publish on (backward compatible).
	legacy := `{"seed":1,"search_vector_weight":0.5,"search_bm25_weight":0.3,"search_activation_weight":0.2,"confidence_publish_threshold":0.6,"observation_window_hours":1,"merge_window_seconds":60,"daily_distill_limit":10,"circuit_breaker_failure_rate":0.2,"version":1}`
	c, err := ParseMVPConfig(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !c.AutoPublishEnabled {
		t.Fatal("legacy config without auto_publish_enabled should default true")
	}
	// An explicit false is preserved.
	c, err = ParseMVPConfig(`{"seed":1,"search_vector_weight":0.5,"search_bm25_weight":0.3,"search_activation_weight":0.2,"confidence_publish_threshold":0.6,"observation_window_hours":1,"merge_window_seconds":60,"daily_distill_limit":10,"circuit_breaker_failure_rate":0.2,"auto_publish_enabled":false,"version":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.AutoPublishEnabled {
		t.Fatal("explicit auto_publish_enabled:false should be preserved")
	}
}

func TestDefaultMVPConfigIsValid(t *testing.T) {
	c := DefaultMVPConfig()
	if err := c.Validate(); err != nil {
		t.Fatalf("DefaultMVPConfig invalid: %v", err)
	}
	if c.SearchVector != 0.411 || c.SearchBM25 != 0.393 || c.SearchActivation != 0.196 {
		t.Fatalf("unexpected default weights: %+v", c)
	}
	if !c.AutoPublishEnabled || c.ConfidencePublish != 0.6 || c.ObservationHours != 1 || c.MergeWindowSec != 600 || c.DailyDistillLimit != 160 || c.CircuitBreakerPct != 0.5 {
		t.Fatalf("unexpected default values: %+v", c)
	}
	if c.JSON() == "" {
		t.Fatal("empty JSON")
	}
}
