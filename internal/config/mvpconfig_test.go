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
	if c := GenerateMVPConfig(20261222); c == a {
		t.Fatal("different seed unexpectedly produced identical config")
	}
}
