package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/llm"
)

// R-08 daily LLM distillation budgets.
//
// Budgets are recorded in the existing settings table under UTC-day keys so no
// schema change is required:
//
//	distill_daily_count_<day>                       global successful LLM calls
//	distill_daily_tokens_<day>                      global prompt+completion tokens
//	distill_daily_project_count_<day>_<project>     per-project count (when configured)
//	distill_daily_domain_count_<day>_<domain>       per-domain count (when configured)
//
// Global limits default to the shipped count limit and 0 (unlimited) tokens.
// Per-project/per-domain maps default to empty; a scope without a configured
// limit falls back to the global limits only. Budgets are only charged after a
// successful reusable LLM response (existing semantics); deterministic fallback
// and failed/non-reusable LLM calls are not charged.

const (
	distillBudgetProjectKind = "project"
	distillBudgetDomainKind  = "domain"
)

func normalizeBudgetScope(project, domain string) (string, string) {
	project = strings.TrimSpace(project)
	if project == "" {
		project = "general"
	}
	domain = strings.TrimSpace(domain)
	if domain == "" {
		domain = "general"
	}
	return project, domain
}

func distillBudgetDay() string { return time.Now().UTC().Format("2006-01-02") }

func distillCountSettingKey(day string) string { return "distill_daily_count_" + day }

func distillTokenSettingKey(day string) string { return "distill_daily_tokens_" + day }

func distillScopeCountSettingKey(kind, scope, day string) string {
	return "distill_daily_" + kind + "_count_" + day + "_" + scope
}

func (s *Service) settingInt(ctx context.Context, key string) int {
	raw, ok, err := s.St.GetSetting(ctx, key)
	if err != nil || !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return n
}

func (s *Service) addSettingInt(ctx context.Context, key string, delta int) {
	_ = s.St.SetSetting(ctx, key, strconv.Itoa(s.settingInt(ctx, key)+delta))
}

// canUseDailyDistillQuota reports whether the global count, global token and
// any matching per-project/per-domain daily limits still have headroom. It does
// not consume quota; consumption happens only after a successful LLM
// completion. Optional scope arguments are (projectID, knowledgeDomain); absent
// or empty values normalize to "general" and fall back to the global limits unless
// that default scope is configured.
func (s *Service) canUseDailyDistillQuota(ctx context.Context, scope ...string) bool {
	project, domain := "", ""
	if len(scope) > 0 {
		project = scope[0]
	}
	if len(scope) > 1 {
		domain = scope[1]
	}
	project, domain = normalizeBudgetScope(project, domain)
	day := distillBudgetDay()
	if limit := s.MVP.DailyDistillLimit; limit > 0 && s.settingInt(ctx, distillCountSettingKey(day)) >= limit {
		return false
	}
	if limit := s.MVP.DailyTokenLimit; limit > 0 && s.settingInt(ctx, distillTokenSettingKey(day)) >= limit {
		return false
	}
	if limit, ok := s.MVP.ProjectDailyDistillLimits[project]; ok && limit > 0 {
		if s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, project, day)) >= limit {
			return false
		}
	}
	if limit, ok := s.MVP.DomainDailyDistillLimits[domain]; ok && limit > 0 {
		if s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, domain, day)) >= limit {
			return false
		}
	}
	return true
}

// consumeDailyDistillQuota records one successful LLM distillation call and its
// token usage against the global daily totals and against the matching
// per-project/per-domain counters when those scopes are configured.
func (s *Service) consumeDailyDistillQuota(ctx context.Context, usage llm.Usage, scope ...string) {
	project, domain := "", ""
	if len(scope) > 0 {
		project = scope[0]
	}
	if len(scope) > 1 {
		domain = scope[1]
	}
	project, domain = normalizeBudgetScope(project, domain)
	day := distillBudgetDay()
	s.addSettingInt(ctx, distillCountSettingKey(day), 1)
	s.addSettingInt(ctx, distillTokenSettingKey(day), max(usage.TotalTokens, 0))
	if limit, ok := s.MVP.ProjectDailyDistillLimits[project]; ok && limit > 0 {
		s.addSettingInt(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, project, day), 1)
	}
	if limit, ok := s.MVP.DomainDailyDistillLimits[domain]; ok && limit > 0 {
		s.addSettingInt(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, domain, day), 1)
	}
}

// ScopeBudgetStatus is the daily usage/limit view for one configured budget scope.
type ScopeBudgetStatus struct {
	Used      int `json:"used"`
	Limit     int `json:"limit"`
	Remaining int `json:"remaining"`
}

// DistillBudgetStatus is the monitor-facing view of the R-08 daily budgets.
// Limit 0 means unlimited; Remaining is therefore reported as 0 in that case.
type DistillBudgetStatus struct {
	Date           string                       `json:"date"`
	Used           int                          `json:"used"`
	Limit          int                          `json:"limit"`
	Remaining      int                          `json:"remaining"`
	Unit           string                       `json:"unit"`
	TokensUsed     int                          `json:"tokens_used"`
	TokenLimit     int                          `json:"token_limit"`
	TokenRemaining int                          `json:"token_remaining"`
	TokenUnit      string                       `json:"token_unit"`
	ProjectLimits  map[string]ScopeBudgetStatus `json:"project_limits,omitempty"`
	DomainLimits   map[string]ScopeBudgetStatus `json:"domain_limits,omitempty"`
}

func budgetRemaining(limit, used int) int {
	if limit <= 0 {
		return 0
	}
	if used >= limit {
		return 0
	}
	return limit - used
}

// DistillBudgetStatus returns today's (UTC) global and configured per-scope
// distillation usage and limits for the monitor/API.
func (s *Service) DistillBudgetStatus(ctx context.Context) DistillBudgetStatus {
	day := distillBudgetDay()
	used := s.settingInt(ctx, distillCountSettingKey(day))
	tokens := s.settingInt(ctx, distillTokenSettingKey(day))
	st := DistillBudgetStatus{
		Date:           day,
		Used:           used,
		Limit:          s.MVP.DailyDistillLimit,
		Remaining:      budgetRemaining(s.MVP.DailyDistillLimit, used),
		Unit:           "distillations",
		TokensUsed:     tokens,
		TokenLimit:     s.MVP.DailyTokenLimit,
		TokenRemaining: budgetRemaining(s.MVP.DailyTokenLimit, tokens),
		TokenUnit:      "tokens",
	}
	if len(s.MVP.ProjectDailyDistillLimits) > 0 {
		st.ProjectLimits = make(map[string]ScopeBudgetStatus, len(s.MVP.ProjectDailyDistillLimits))
		for project, limit := range s.MVP.ProjectDailyDistillLimits {
			scopeUsed := s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, project, day))
			st.ProjectLimits[project] = ScopeBudgetStatus{Used: scopeUsed, Limit: limit, Remaining: budgetRemaining(limit, scopeUsed)}
		}
	}
	if len(s.MVP.DomainDailyDistillLimits) > 0 {
		st.DomainLimits = make(map[string]ScopeBudgetStatus, len(s.MVP.DomainDailyDistillLimits))
		for domain, limit := range s.MVP.DomainDailyDistillLimits {
			scopeUsed := s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, domain, day))
			st.DomainLimits[domain] = ScopeBudgetStatus{Used: scopeUsed, Limit: limit, Remaining: budgetRemaining(limit, scopeUsed)}
		}
	}
	return st
}
