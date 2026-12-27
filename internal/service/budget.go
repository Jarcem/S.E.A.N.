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
//	distill_daily_count_<day>                       global successful reusable distillations
//	distill_daily_tokens_<day>                      tokens charged for ALL LLM attempts
//	distill_daily_project_count_<day>_<project>     per-project count (when configured)
//	distill_daily_domain_count_<day>_<domain>       per-domain count (when configured)
//
// Global limits default to the shipped count limit and 0 (unlimited) tokens.
// Per-project/per-domain maps default to empty; a scope without a configured
// limit falls back to the global limits only. Count budgets keep their shipped
// semantics: only successful reusable distillation completions are counted.
// Token budgets are unified across every LLM purpose and every provider attempt
// (including failures, retries and cache misses) via completeLLM in
// llm_budget.go; a cache hit is recorded in cache_hits and charges nothing.
// Deterministic fallbacks never charge provider tokens.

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

// consumeDailyDistillQuota records one successful reusable distillation and its
// token usage against the global daily totals and matching scope counters. It is
// retained for direct quota callers/tests; the distillation pipeline itself uses
// consumeDailyDistillCount because completeLLM already charges tokens for every
// provider attempt.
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

// consumeDailyDistillCount records one successful reusable distillation against
// the global distillation count and configured per-scope distillation counters.
// Tokens are charged separately by completeLLM for every provider attempt.
func (s *Service) consumeDailyDistillCount(ctx context.Context, scope ...string) {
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
	// Unified LLM accounting (all purposes, all provider attempts).
	Attempts           int                               `json:"attempts"`
	Failures           int                               `json:"failures"`
	Retries            int                               `json:"retries"`
	TokensEstimated    int                               `json:"tokens_estimated"`
	CacheHits          int                               `json:"cache_hits"`
	LLMCallLimit       int                               `json:"llm_call_limit"`
	LLMCallRemaining   int                               `json:"llm_call_remaining"`
	ByPurpose          map[string]LLMPurposeBudgetStatus `json:"by_purpose,omitempty"`
	ByScope            map[string]LLMScopeBudgetStatus   `json:"by_scope,omitempty"`
	ProjectTokenLimits map[string]ScopeTokenBudgetStatus `json:"project_token_limits,omitempty"`
	DomainTokenLimits  map[string]ScopeTokenBudgetStatus `json:"domain_token_limits,omitempty"`
}

// LLMPurposeBudgetStatus is the monitor view of one LLM purpose's daily usage.
type LLMPurposeBudgetStatus struct {
	Attempts        int `json:"attempts"`
	Failures        int `json:"failures"`
	Retries         int `json:"retries"`
	Tokens          int `json:"tokens"`
	TokensEstimated int `json:"tokens_estimated"`
	CacheHits       int `json:"cache_hits"`
}

// LLMScopeBudgetStatus is the monitor view of per-project/per-domain usage.
type LLMScopeBudgetStatus struct {
	Attempts        int `json:"attempts"`
	Tokens          int `json:"tokens"`
	TokensEstimated int `json:"tokens_estimated"`
}

// ScopeTokenBudgetStatus is the daily token usage/limit view for one scope.
type ScopeTokenBudgetStatus struct {
	TokensUsed     int `json:"tokens_used"`
	TokenLimit     int `json:"token_limit"`
	TokenRemaining int `json:"token_remaining"`
	Attempts       int `json:"attempts"`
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
	usage := s.llmDailyUsageSnapshot(ctx, day)
	used := s.settingInt(ctx, distillCountSettingKey(day))
	tokens := s.settingInt(ctx, distillTokenSettingKey(day))
	st := DistillBudgetStatus{
		Date:             day,
		Used:             used,
		Limit:            s.MVP.DailyDistillLimit,
		Remaining:        budgetRemaining(s.MVP.DailyDistillLimit, used),
		Unit:             "distillations",
		TokensUsed:       tokens,
		TokenLimit:       s.MVP.DailyTokenLimit,
		TokenRemaining:   budgetRemaining(s.MVP.DailyTokenLimit, tokens),
		TokenUnit:        "tokens",
		Attempts:         usage.Attempts,
		Failures:         usage.Failures,
		Retries:          usage.Retries,
		TokensEstimated:  usage.TokensEstimated,
		CacheHits:        usage.CacheHits,
		LLMCallLimit:     s.MVP.DailyLLMCallLimit,
		LLMCallRemaining: budgetRemaining(s.MVP.DailyLLMCallLimit, usage.Attempts),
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
	if len(usage.ByPurpose) > 0 {
		st.ByPurpose = make(map[string]LLMPurposeBudgetStatus, len(usage.ByPurpose))
		for purpose, p := range usage.ByPurpose {
			if p == nil {
				continue
			}
			st.ByPurpose[purpose] = LLMPurposeBudgetStatus{Attempts: p.Attempts, Failures: p.Failures, Retries: p.Retries, Tokens: p.Tokens, TokensEstimated: p.TokensEstimated, CacheHits: p.CacheHits}
		}
	}
	if len(usage.ByScope) > 0 {
		st.ByScope = make(map[string]LLMScopeBudgetStatus, len(usage.ByScope))
		for scope, sc := range usage.ByScope {
			if sc == nil {
				continue
			}
			st.ByScope[scope] = LLMScopeBudgetStatus{Attempts: sc.Attempts, Tokens: sc.Tokens, TokensEstimated: sc.TokensEstimated}
		}
	}
	if len(s.MVP.ProjectDailyTokenLimits) > 0 {
		st.ProjectTokenLimits = make(map[string]ScopeTokenBudgetStatus, len(s.MVP.ProjectDailyTokenLimits))
		for project, limit := range s.MVP.ProjectDailyTokenLimits {
			var sc llmScopeUsage
			if v := usage.ByScope[llmScopeKey(distillBudgetProjectKind, project)]; v != nil {
				sc = *v
			}
			st.ProjectTokenLimits[project] = ScopeTokenBudgetStatus{TokensUsed: sc.Tokens, TokenLimit: limit, TokenRemaining: budgetRemaining(limit, sc.Tokens), Attempts: sc.Attempts}
		}
	}
	if len(s.MVP.DomainDailyTokenLimits) > 0 {
		st.DomainTokenLimits = make(map[string]ScopeTokenBudgetStatus, len(s.MVP.DomainDailyTokenLimits))
		for domain, limit := range s.MVP.DomainDailyTokenLimits {
			var sc llmScopeUsage
			if v := usage.ByScope[llmScopeKey(distillBudgetDomainKind, domain)]; v != nil {
				sc = *v
			}
			st.DomainTokenLimits[domain] = ScopeTokenBudgetStatus{TokensUsed: sc.Tokens, TokenLimit: limit, TokenRemaining: budgetRemaining(limit, sc.Tokens), Attempts: sc.Attempts}
		}
	}
	return st
}
