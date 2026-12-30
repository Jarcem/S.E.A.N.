package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// Settings keys for the configuration groups introduced by the R-03 / R-09 /
// Taxonomy Replan / R-12 / Wiki-M detailed designs. Values are stored as JSON
// in the existing settings table (no schema change).
const (
	governanceConfigSetting         = "governance_config"
	taxonomyReplanConfigSetting     = "taxonomy_replan_config"
	distillConsistencyConfigSetting = "distill_consistency_config"
	operationsConfigSetting         = "operations_config"
	wikiMaintenancePlansSetting     = "wiki_maintenance_plans"
)

// GovernanceConfig is the R-03 governance threshold/switch configuration.
type GovernanceConfig struct {
	DedupThreshold           float64          `json:"dedup_threshold"`
	ConflictSimilarity       float64          `json:"conflict_similarity"`
	LowConfidenceThreshold   *float64         `json:"low_confidence_threshold"`
	LowConfidenceFactor      float64          `json:"low_confidence_factor"`
	LLMConflictResolution    bool             `json:"llm_conflict_resolution"`
	LLMConflictMinConfidence float64          `json:"llm_conflict_min_confidence"`
	AuthorityRules           []map[string]any `json:"authority_rules"`
	ExpiryReviewDays         int              `json:"expiry_review_days"`
}

func DefaultGovernanceConfig() GovernanceConfig {
	return GovernanceConfig{DedupThreshold: 0.9, ConflictSimilarity: 0.6, LowConfidenceThreshold: nil, LowConfidenceFactor: 0.5, LLMConflictResolution: true, LLMConflictMinConfidence: 0.6, AuthorityRules: []map[string]any{}, ExpiryReviewDays: 7}
}

func validateUnitInterval(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1 {
		return fmt.Errorf("%s must be in (0,1], got %v", name, v)
	}
	return nil
}

func (c GovernanceConfig) Validate() error {
	if err := validateUnitInterval("dedup_threshold", c.DedupThreshold); err != nil {
		return err
	}
	if err := validateUnitInterval("conflict_similarity", c.ConflictSimilarity); err != nil {
		return err
	}
	if c.LowConfidenceThreshold != nil {
		if err := validateUnitInterval("low_confidence_threshold", *c.LowConfidenceThreshold); err != nil {
			return err
		}
	}
	if err := validateUnitInterval("low_confidence_factor", c.LowConfidenceFactor); err != nil {
		return err
	}
	if err := validateUnitInterval("llm_conflict_min_confidence", c.LLMConflictMinConfidence); err != nil {
		return err
	}
	if c.ExpiryReviewDays < 0 || c.ExpiryReviewDays > 365 {
		return fmt.Errorf("expiry_review_days must be in [0,365], got %d", c.ExpiryReviewDays)
	}
	for i, rule := range c.AuthorityRules {
		if rule == nil {
			return fmt.Errorf("authority_rules[%d] must be an object", i)
		}
		if raw, ok := rule["level"]; ok {
			lv, ok := authorityRuleLevel(raw)
			if !ok || lv < 0 || lv > 5 || lv != math.Trunc(lv) {
				return fmt.Errorf("authority_rules[%d].level must be an integer in [0,5]", i)
			}
		}
	}
	return nil
}

// authorityRuleLevel parses an authority_rules level from JSON-decoded
// float64 or from in-process Go literals (int/int64/json.Number/string). It
// keeps validation tolerant of callers that build rules without a JSON round
// trip while rejecting non-integer or out-of-range values.
func authorityRuleLevel(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, false
		}
		return float64(n), true
	default:
		return 0, false
	}
}

// DistillConsistencyConfig is the R-09 session consistency / gap / retry config.
type DistillConsistencyConfig struct {
	GapPolicy           string `json:"gap_policy"`
	GapWaitTimeoutSec   int    `json:"gap_wait_timeout_sec"`
	SessionLeaseMinutes int    `json:"session_lease_minutes"`
	DistillMaxRetries   int    `json:"distill_max_retries"`
}

func DefaultDistillConsistencyConfig() DistillConsistencyConfig {
	return DistillConsistencyConfig{GapPolicy: "wait", GapWaitTimeoutSec: 300, SessionLeaseMinutes: 10, DistillMaxRetries: 3}
}

func (c DistillConsistencyConfig) Validate() error {
	if c.GapPolicy != "skip" && c.GapPolicy != "wait" {
		return fmt.Errorf("gap_policy must be skip or wait, got %q", c.GapPolicy)
	}
	if c.GapWaitTimeoutSec < 1 || c.GapWaitTimeoutSec > 86400 {
		return fmt.Errorf("gap_wait_timeout_sec must be in [1,86400], got %d", c.GapWaitTimeoutSec)
	}
	if c.SessionLeaseMinutes < 1 || c.SessionLeaseMinutes > 1440 {
		return fmt.Errorf("session_lease_minutes must be in [1,1440], got %d", c.SessionLeaseMinutes)
	}
	if c.DistillMaxRetries < 0 || c.DistillMaxRetries > 10 {
		return fmt.Errorf("distill_max_retries must be in [0,10], got %d", c.DistillMaxRetries)
	}
	return nil
}

// TaxonomyReplanConfig is the LLM-driven project/knowledge_domain replan config.
type TaxonomyReplanConfig struct {
	LLMTaxonomyReplanEnabled bool    `json:"llm_taxonomy_replan_enabled"`
	MinConfidence            float64 `json:"min_confidence"`
	AllowNewProject          bool    `json:"allow_new_project"`
	AllowNewKnowledgeDomain  bool    `json:"allow_new_knowledge_domain"`
	HumanOverrideLocks       bool    `json:"human_override_locks"`
	SNNRelatednessEnabled    bool    `json:"snn_relatedness_enabled"`
	SNNRelatednessWeight     float64 `json:"snn_relatedness_weight"`
}

func DefaultTaxonomyReplanConfig() TaxonomyReplanConfig {
	return TaxonomyReplanConfig{LLMTaxonomyReplanEnabled: true, MinConfidence: 0.6, AllowNewProject: true, AllowNewKnowledgeDomain: true, HumanOverrideLocks: true, SNNRelatednessEnabled: true, SNNRelatednessWeight: 0.37}
}

func (c TaxonomyReplanConfig) Validate() error {
	if err := validateUnitInterval("min_confidence", c.MinConfidence); err != nil {
		return err
	}
	if math.IsNaN(c.SNNRelatednessWeight) || math.IsInf(c.SNNRelatednessWeight, 0) || c.SNNRelatednessWeight < 0 || c.SNNRelatednessWeight > 1 {
		return fmt.Errorf("snn_relatedness_weight must be in [0,1], got %v", c.SNNRelatednessWeight)
	}
	return nil
}

// OperationsConfig is the R-12 backup/log/alert configuration plus the
// storage-governance knobs for scheduler history, vector maintenance and
// backup caps.
type OperationsConfig struct {
	BackupIntervalHours            int    `json:"backup_interval_hours"`
	BackupKeep                     int    `json:"backup_keep"`
	BackupMaxTotalMB               int    `json:"backup_max_total_mb"`
	LogRetentionDays               int    `json:"log_retention_days"`
	AuditRetentionDays             int    `json:"audit_retention_days"`
	AlertEvalSeconds               int    `json:"alert_eval_seconds"`
	AlertWebhookURL                string `json:"alert_webhook_url"`
	SchedulerRetentionDays         int    `json:"scheduler_retention_days"`
	SchedulerRunHistoryEnabled     bool   `json:"scheduler_run_history_enabled"`
	SchedulerRunRetentionDays      int    `json:"scheduler_run_retention_days"`
	VectorMaintenanceIntervalHours int    `json:"vector_maintenance_interval_hours"`
	VectorVersionRetentionHours    int    `json:"vector_version_retention_hours"`
	VectorMaintenanceWaitSeconds   int    `json:"vector_maintenance_wait_seconds"`
}

func DefaultOperationsConfig() OperationsConfig {
	return OperationsConfig{
		BackupIntervalHours:            24,
		BackupKeep:                     7,
		BackupMaxTotalMB:               0, // 0 means unlimited.
		LogRetentionDays:               30,
		AuditRetentionDays:             90,
		AlertEvalSeconds:               30,
		SchedulerRetentionDays:         7,
		SchedulerRunHistoryEnabled:     true,
		SchedulerRunRetentionDays:      7,
		VectorMaintenanceIntervalHours: 1,
		VectorVersionRetentionHours:    1,
		VectorMaintenanceWaitSeconds:   30,
	}
}

// NormalizeOperationsConfig fills missing/zero values for the newer storage
// governance fields with their documented defaults. backup_max_total_mb keeps
// its 0 ("unlimited") meaning and is never replaced. scheduler_run_history_enabled
// is a boolean; missing fields are defaulted by UnmarshalJSON, while an explicit
// false is preserved.
func NormalizeOperationsConfig(cfg OperationsConfig) OperationsConfig {
	d := DefaultOperationsConfig()
	if cfg.BackupIntervalHours == 0 {
		cfg.BackupIntervalHours = d.BackupIntervalHours
	}
	if cfg.BackupKeep == 0 {
		cfg.BackupKeep = d.BackupKeep
	}
	if cfg.LogRetentionDays == 0 {
		cfg.LogRetentionDays = d.LogRetentionDays
	}
	if cfg.AuditRetentionDays == 0 {
		cfg.AuditRetentionDays = d.AuditRetentionDays
	}
	if cfg.AlertEvalSeconds == 0 {
		cfg.AlertEvalSeconds = d.AlertEvalSeconds
	}
	if cfg.SchedulerRetentionDays == 0 {
		cfg.SchedulerRetentionDays = d.SchedulerRetentionDays
	}
	if cfg.SchedulerRunRetentionDays == 0 {
		cfg.SchedulerRunRetentionDays = d.SchedulerRunRetentionDays
	}
	if cfg.VectorMaintenanceIntervalHours == 0 {
		cfg.VectorMaintenanceIntervalHours = d.VectorMaintenanceIntervalHours
	}
	if cfg.VectorVersionRetentionHours == 0 {
		cfg.VectorVersionRetentionHours = d.VectorVersionRetentionHours
	}
	if cfg.VectorMaintenanceWaitSeconds == 0 {
		cfg.VectorMaintenanceWaitSeconds = d.VectorMaintenanceWaitSeconds
	}
	return cfg
}

// UnmarshalJSON starts from the defaults so an older client that omits the new
// storage governance fields (especially the boolean scheduler_run_history_enabled)
// gets the documented defaults instead of zero values. Explicitly supplied
// values, including false and backup_max_total_mb=0, override the defaults.
func (c *OperationsConfig) UnmarshalJSON(data []byte) error {
	type plain OperationsConfig
	cfg := DefaultOperationsConfig()
	if err := json.Unmarshal(data, (*plain)(&cfg)); err != nil {
		return err
	}
	*c = cfg
	return nil
}

func (c OperationsConfig) Validate() error {
	if c.BackupIntervalHours < 1 || c.BackupIntervalHours > 168 {
		return fmt.Errorf("backup_interval_hours must be in [1,168], got %d", c.BackupIntervalHours)
	}
	if c.BackupKeep < 1 || c.BackupKeep > 365 {
		return fmt.Errorf("backup_keep must be in [1,365], got %d", c.BackupKeep)
	}
	if c.BackupMaxTotalMB != 0 && (c.BackupMaxTotalMB < 64 || c.BackupMaxTotalMB > 102400) {
		return fmt.Errorf("backup_max_total_mb must be 0 (unlimited) or in [64,102400], got %d", c.BackupMaxTotalMB)
	}
	if c.LogRetentionDays < 1 || c.LogRetentionDays > 3650 {
		return fmt.Errorf("log_retention_days must be in [1,3650], got %d", c.LogRetentionDays)
	}
	if c.AuditRetentionDays < 1 || c.AuditRetentionDays > 3650 {
		return fmt.Errorf("audit_retention_days must be in [1,3650], got %d", c.AuditRetentionDays)
	}
	if c.AlertEvalSeconds < 30 || c.AlertEvalSeconds > 60 {
		return fmt.Errorf("alert_eval_seconds must be in [30,60], got %d", c.AlertEvalSeconds)
	}
	if c.AlertWebhookURL != "" {
		u, err := url.Parse(c.AlertWebhookURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("alert_webhook_url must be an http(s) URL")
		}
	}
	if c.SchedulerRetentionDays < 1 || c.SchedulerRetentionDays > 365 {
		return fmt.Errorf("scheduler_retention_days must be in [1,365], got %d", c.SchedulerRetentionDays)
	}
	if c.SchedulerRunRetentionDays < 1 || c.SchedulerRunRetentionDays > 365 {
		return fmt.Errorf("scheduler_run_retention_days must be in [1,365], got %d", c.SchedulerRunRetentionDays)
	}
	if c.VectorMaintenanceIntervalHours < 1 || c.VectorMaintenanceIntervalHours > 168 {
		return fmt.Errorf("vector_maintenance_interval_hours must be in [1,168], got %d", c.VectorMaintenanceIntervalHours)
	}
	if c.VectorVersionRetentionHours < 1 || c.VectorVersionRetentionHours > 720 {
		return fmt.Errorf("vector_version_retention_hours must be in [1,720], got %d", c.VectorVersionRetentionHours)
	}
	if c.VectorMaintenanceWaitSeconds < 5 || c.VectorMaintenanceWaitSeconds > 600 {
		return fmt.Errorf("vector_maintenance_wait_seconds must be in [5,600], got %d", c.VectorMaintenanceWaitSeconds)
	}
	return nil
}

// WikiRiskPolicy is the configurable risk policy for one Wiki-M plan.
type WikiRiskPolicy struct {
	AutoPublish        bool     `json:"auto_publish"`
	HighRiskCategories []string `json:"high_risk_categories"`
	Keywords           []string `json:"keywords"`
	Regex              string   `json:"regex,omitempty"`
	RequireEvidence    bool     `json:"require_evidence"`
	MinConfidence      float64  `json:"min_confidence"`
}

// WikiMaintenancePlanConfig is one Wiki-M maintenance plan (per knowledge_domain).
type WikiMaintenancePlanConfig struct {
	KnowledgeDomain    string         `json:"knowledge_domain"`
	Enabled            bool           `json:"enabled"`
	IntervalMinutes    int            `json:"interval_minutes"`
	MergeWindowSeconds int            `json:"merge_window_seconds"`
	LLMEnabled         bool           `json:"llm_enabled"`
	RiskPolicy         WikiRiskPolicy `json:"risk_policy"`
}

func DefaultWikiRiskPolicy() WikiRiskPolicy {
	return WikiRiskPolicy{AutoPublish: true, HighRiskCategories: []string{"合同", "金额", "客户承诺", "安全操作", "权限", "隐私"}, Keywords: []string{}, RequireEvidence: true, MinConfidence: 0.7}
}

func DefaultWikiMaintenancePlan(domain string) WikiMaintenancePlanConfig {
	return WikiMaintenancePlanConfig{KnowledgeDomain: domain, Enabled: true, IntervalMinutes: 60, MergeWindowSeconds: 60, LLMEnabled: true, RiskPolicy: DefaultWikiRiskPolicy()}
}

func (p WikiMaintenancePlanConfig) Validate() error {
	if strings.TrimSpace(p.KnowledgeDomain) == "" {
		return fmt.Errorf("knowledge_domain is required")
	}
	if p.IntervalMinutes < 1 || p.IntervalMinutes > 10080 {
		return fmt.Errorf("interval_minutes must be in [1,10080], got %d", p.IntervalMinutes)
	}
	if p.MergeWindowSeconds < 30 || p.MergeWindowSeconds > 120 {
		return fmt.Errorf("merge_window_seconds must be in [30,120], got %d", p.MergeWindowSeconds)
	}
	if err := validateUnitInterval("risk_policy.min_confidence", p.RiskPolicy.MinConfidence); err != nil {
		return err
	}
	return nil
}

// governanceForSearch returns the effective low-confidence down-weight factor and
// the low-confidence threshold used when ranking/marking search results.
func (s *Service) governanceForSearch(ctx context.Context) (lowFactor, lowThreshold float64) {
	cfg, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		cfg = DefaultGovernanceConfig()
	}
	lowFactor = cfg.LowConfidenceFactor
	if lowFactor <= 0 || lowFactor > 1 {
		lowFactor = 0.5
	}
	lowThreshold = s.MVP.ConfidencePublish
	if cfg.LowConfidenceThreshold != nil && *cfg.LowConfidenceThreshold > 0 && *cfg.LowConfidenceThreshold <= 1 {
		lowThreshold = *cfg.LowConfidenceThreshold
	}
	return
}
func (s *Service) LoadGovernanceConfig(ctx context.Context) (GovernanceConfig, error) {
	cfg := DefaultGovernanceConfig()
	raw, ok, err := s.St.GetSetting(ctx, governanceConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", governanceConfigSetting, err)
		}
	}
	if cfg.AuthorityRules == nil {
		cfg.AuthorityRules = []map[string]any{}
	}
	return cfg, nil
}

func (s *Service) SaveGovernanceConfig(ctx context.Context, cfg GovernanceConfig, actor string) (GovernanceConfig, error) {
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, governanceConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	_ = s.audit(ctx, actor, "config_change", "governance_config", "default", "", "allow", fmt.Sprintf("dedup_threshold=%v conflict_similarity=%v llm_conflict_resolution=%t", cfg.DedupThreshold, cfg.ConflictSimilarity, cfg.LLMConflictResolution))
	return cfg, nil
}

func (s *Service) LoadDistillConsistencyConfig(ctx context.Context) (DistillConsistencyConfig, error) {
	cfg := DefaultDistillConsistencyConfig()
	raw, ok, err := s.St.GetSetting(ctx, distillConsistencyConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", distillConsistencyConfigSetting, err)
		}
	}
	return cfg, nil
}

func (s *Service) SaveDistillConsistencyConfig(ctx context.Context, cfg DistillConsistencyConfig, actor string) (DistillConsistencyConfig, error) {
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, distillConsistencyConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	_ = s.audit(ctx, actor, "config_change", "distill_consistency_config", "default", "", "allow", fmt.Sprintf("gap_policy=%s lease_min=%d max_retries=%d", cfg.GapPolicy, cfg.SessionLeaseMinutes, cfg.DistillMaxRetries))
	return cfg, nil
}

func (s *Service) LoadTaxonomyReplanConfig(ctx context.Context) (TaxonomyReplanConfig, error) {
	cfg := DefaultTaxonomyReplanConfig()
	raw, ok, err := s.St.GetSetting(ctx, taxonomyReplanConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", taxonomyReplanConfigSetting, err)
		}
	}
	return cfg, nil
}

func (s *Service) SaveTaxonomyReplanConfig(ctx context.Context, cfg TaxonomyReplanConfig, actor string) (TaxonomyReplanConfig, error) {
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, taxonomyReplanConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	_ = s.audit(ctx, actor, "config_change", "taxonomy_replan_config", "default", "", "allow", fmt.Sprintf("enabled=%t min_confidence=%v", cfg.LLMTaxonomyReplanEnabled, cfg.MinConfidence))
	return cfg, nil
}

func (s *Service) LoadOperationsConfig(ctx context.Context) (OperationsConfig, error) {
	cfg := DefaultOperationsConfig()
	raw, ok, err := s.St.GetSetting(ctx, operationsConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", operationsConfigSetting, err)
		}
		cfg = NormalizeOperationsConfig(cfg)
	}
	return cfg, nil
}

func (s *Service) SaveOperationsConfig(ctx context.Context, cfg OperationsConfig, actor string) (OperationsConfig, error) {
	cfg = NormalizeOperationsConfig(cfg)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, operationsConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	_ = s.audit(ctx, actor, "config_change", "operations_config", "default", "", "allow", fmt.Sprintf("backup_interval_hours=%d backup_keep=%d backup_max_total_mb=%d log_retention_days=%d audit_retention_days=%d scheduler_retention_days=%d scheduler_run_history_enabled=%t scheduler_run_retention_days=%d vector_maintenance_interval_hours=%d vector_version_retention_hours=%d vector_maintenance_wait_seconds=%d", cfg.BackupIntervalHours, cfg.BackupKeep, cfg.BackupMaxTotalMB, cfg.LogRetentionDays, cfg.AuditRetentionDays, cfg.SchedulerRetentionDays, cfg.SchedulerRunHistoryEnabled, cfg.SchedulerRunRetentionDays, cfg.VectorMaintenanceIntervalHours, cfg.VectorVersionRetentionHours, cfg.VectorMaintenanceWaitSeconds))
	// Apply changed backup/alert cadences immediately to already-queued jobs.
	_ = s.RescheduleOperationsJobs(ctx)
	// Lowering backup_keep or backup_max_total_mb takes effect immediately:
	// prune old managed archives now (and write a backup_prune audit entry when
	// anything is removed). The pruner reads the just-persisted configuration.
	if err := s.PruneBackups(ctx, actor); err != nil {
		return cfg, fmt.Errorf("prune backups: %w", err)
	}
	return cfg, nil
}

func (s *Service) LoadWikiMaintenancePlans(ctx context.Context) ([]WikiMaintenancePlanConfig, error) {
	plans := []WikiMaintenancePlanConfig{}
	raw, ok, err := s.St.GetSetting(ctx, wikiMaintenancePlansSetting)
	if err != nil {
		return plans, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &plans); err != nil {
			return []WikiMaintenancePlanConfig{}, fmt.Errorf("parse %s: %w", wikiMaintenancePlansSetting, err)
		}
	}
	if plans == nil {
		plans = []WikiMaintenancePlanConfig{}
	}
	return plans, nil
}

func (s *Service) SaveWikiMaintenancePlan(ctx context.Context, plan WikiMaintenancePlanConfig, actor string) ([]WikiMaintenancePlanConfig, error) {
	plan.KnowledgeDomain = strings.TrimSpace(plan.KnowledgeDomain)
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		return nil, err
	}
	replaced := false
	for i := range plans {
		if plans[i].KnowledgeDomain == plan.KnowledgeDomain {
			plans[i] = plan
			replaced = true
			break
		}
	}
	if !replaced {
		plans = append(plans, plan)
	}
	raw, err := json.Marshal(plans)
	if err != nil {
		return nil, err
	}
	if err := s.St.SetSetting(ctx, wikiMaintenancePlansSetting, string(raw)); err != nil {
		return nil, err
	}
	_ = s.audit(ctx, actor, "config_change", "wiki_maintenance_plan", plan.KnowledgeDomain, "", "allow", fmt.Sprintf("enabled=%t interval_minutes=%d merge_window_seconds=%d llm_enabled=%t", plan.Enabled, plan.IntervalMinutes, plan.MergeWindowSeconds, plan.LLMEnabled))
	_ = s.RescheduleWikiMaintenance(ctx)
	return plans, nil
}

func (s *Service) DeleteWikiMaintenancePlan(ctx context.Context, domain, actor string) ([]WikiMaintenancePlanConfig, error) {
	domain = strings.TrimSpace(domain)
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]WikiMaintenancePlanConfig, 0, len(plans))
	for _, p := range plans {
		if p.KnowledgeDomain != domain {
			out = append(out, p)
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if err := s.St.SetSetting(ctx, wikiMaintenancePlansSetting, string(raw)); err != nil {
		return nil, err
	}
	_ = s.audit(ctx, actor, "config_change", "wiki_maintenance_plan", domain, "", "allow", "deleted")
	_ = s.RescheduleWikiMaintenance(ctx)
	return out, nil
}
