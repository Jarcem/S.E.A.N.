package config

import (
	"encoding/json"
	"reflect"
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
	if !reflect.DeepEqual(a, b) {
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
	if c := GenerateMVPConfig(20261222); reflect.DeepEqual(c, a) {
		t.Fatal("different seed unexpectedly produced identical config")
	}
}

func TestMVPConfigTokenAndScopeBudgets(t *testing.T) {
	c := DefaultMVPConfig()
	if c.DailyTokenLimit != 0 || len(c.ProjectDailyDistillLimits) != 0 || len(c.DomainDailyDistillLimits) != 0 {
		t.Fatalf("budget defaults must be unlimited/empty: %+v", c)
	}
	raw := `{"seed":1,"search_vector_weight":0.5,"search_bm25_weight":0.3,"search_activation_weight":0.2,"confidence_publish_threshold":0.6,"observation_window_hours":1,"merge_window_seconds":60,"daily_distill_limit":10,"daily_token_limit":50000,"project_daily_distill_limits":{"proj-a":5,"proj-b":0},"domain_daily_distill_limits":{"delivery":3},"circuit_breaker_failure_rate":0.2,"version":1}`
	parsed, err := ParseMVPConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.DailyTokenLimit != 50000 || parsed.ProjectDailyDistillLimits["proj-a"] != 5 || parsed.ProjectDailyDistillLimits["proj-b"] != 0 || parsed.DomainDailyDistillLimits["delivery"] != 3 {
		t.Fatalf("parsed budgets = %+v", parsed)
	}
	out := parsed.JSON()
	for _, want := range []string{`"daily_token_limit":50000`, `"project_daily_distill_limits":{"proj-a":5,"proj-b":0}`, `"domain_daily_distill_limits":{"delivery":3}`} {
		if !strings.Contains(out, want) {
			t.Fatalf("serialized MVP config missing %s: %s", want, out)
		}
	}
	// Legacy configs without budget maps deserialize to empty maps, not nil.
	legacy, err := ParseMVPConfig(`{"seed":1,"search_vector_weight":0.5,"search_bm25_weight":0.3,"search_activation_weight":0.2,"confidence_publish_threshold":0.6,"observation_window_hours":1,"merge_window_seconds":60,"daily_distill_limit":10,"circuit_breaker_failure_rate":0.2,"version":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.ProjectDailyDistillLimits == nil || legacy.DomainDailyDistillLimits == nil || legacy.DailyTokenLimit != 0 {
		t.Fatalf("legacy budget defaults = %+v", legacy)
	}
}

func TestMVPConfigRejectsInvalidBudgets(t *testing.T) {
	cases := []string{
		`{"daily_token_limit":-1}`,
		`{"project_daily_distill_limits":{"proj":-2}}`,
		`{"domain_daily_distill_limits":{"delivery":-1}}`,
		`{"project_daily_distill_limits":{"":5}}`,
		`{"project_daily_distill_limits":{" proj ":5}}`,
	}
	for _, raw := range cases {
		c := DefaultMVPConfig()
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if err := c.Validate(); err == nil {
			t.Fatalf("expected invalid budget to fail validation: %s", raw)
		}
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
