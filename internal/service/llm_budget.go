package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/llm"
)

// R-08 unified LLM budget accounting and optional response cache.
//
// Every provider call in the service layer goes through completeLLM. This file
// owns the accounting rules:
//
//   - daily_distill_limit and project/domain_daily_distill_limits keep their
//     shipped meaning: successful, reusable distillation completions only.
//   - daily_token_limit now covers ALL LLM purposes (distill, conflict, wiki,
//     taxonomy), charging every actual provider attempt. Provider usage is used
//     when present; otherwise prompt+completion tokens are estimated from rune
//     counts and counted in tokens_estimated.
//   - daily_llm_call_limit (default 0 = unlimited) caps all provider attempts,
//     including failed attempts and retries.
//   - project_daily_token_limits / domain_daily_token_limits (default empty)
//     cap daily tokens per scope; an unconfigured scope falls back to the
//     global daily_token_limit only.
//
// Daily records live in the existing settings table without a schema change:
//
//	distill_daily_count_<day>                successful reusable distillations
//	distill_daily_tokens_<day>               tokens charged for ALL LLM attempts
//	distill_daily_project_count_<day>_<p>    per-project distinct distillation count
//	distill_daily_domain_count_<day>_<d>     per-domain distillation count
//	llm_daily_usage_<day>                    JSON: attempts, failures, retries,
//	                                         tokens_estimated, cache_hits,
//	                                         by_purpose and by_scope usage
//	distill_session_breaker_<session>        per-session breaker state
//
// Budget checks run before the provider call (cache lookup runs first because a
// cache hit consumes zero provider tokens/attempts). Exhausted budgets surface
// as ErrLLMBudgetExhausted so callers can fall back deterministically or fail
// closed.

// ErrLLMBudgetExhausted is returned by completeLLM when the daily token, call or
// distillation count budget has no headroom for another provider attempt.
var ErrLLMBudgetExhausted = errors.New("llm: daily budget exhausted")

// LLM call purposes used in budget by_purpose records.
const (
	llmPurposeDistill  = "distill"
	llmPurposeConflict = "conflict"
	llmPurposeWiki     = "wiki"
	llmPurposeTaxonomy = "taxonomy"
)

// llmCallMeta identifies one logical LLM call for budget attribution. Attempt is
// 1-based; attempts greater than 1 are counted as retries.
type llmCallMeta struct {
	Purpose         string
	ProjectID       string
	KnowledgeDomain string
	Attempt         int
}

type llmCallMetaKey struct{}

// withLLMCallMeta attaches scope/attempt metadata to ctx so nested LLM calls
// (taxonomy replan and conflict resolution during distillation) inherit the
// task attempt and scope while overriding only their own purpose.
func withLLMCallMeta(ctx context.Context, meta llmCallMeta) context.Context {
	return context.WithValue(ctx, llmCallMetaKey{}, meta)
}

func llmCallMetaFrom(ctx context.Context) (llmCallMeta, bool) {
	meta, ok := ctx.Value(llmCallMetaKey{}).(llmCallMeta)
	return meta, ok
}

// llmCallMetaFor builds call metadata, inheriting attempt/scope from ctx and
// applying the explicit purpose/scope for this call site.
func llmCallMetaFor(ctx context.Context, purpose, projectID, knowledgeDomain string) llmCallMeta {
	meta, _ := llmCallMetaFrom(ctx)
	if strings.TrimSpace(projectID) == "" {
		projectID = meta.ProjectID
	}
	if strings.TrimSpace(knowledgeDomain) == "" {
		knowledgeDomain = meta.KnowledgeDomain
	}
	meta.Purpose = purpose
	meta.ProjectID = projectID
	meta.KnowledgeDomain = knowledgeDomain
	return meta
}

func normalizeLLMCallMeta(meta llmCallMeta) llmCallMeta {
	if strings.TrimSpace(meta.Purpose) == "" {
		meta.Purpose = "other"
	}
	project, domainName := normalizeBudgetScope(meta.ProjectID, meta.KnowledgeDomain)
	meta.ProjectID, meta.KnowledgeDomain = project, domainName
	if meta.Attempt < 1 {
		meta.Attempt = 1
	}
	return meta
}

// llmPurposeUsage is the per-purpose slice of one daily LLM budget record.
type llmPurposeUsage struct {
	Attempts        int `json:"attempts"`
	Failures        int `json:"failures,omitempty"`
	Retries         int `json:"retries,omitempty"`
	Tokens          int `json:"tokens"`
	TokensEstimated int `json:"tokens_estimated,omitempty"`
	CacheHits       int `json:"cache_hits,omitempty"`
}

// llmScopeUsage is the per-project/per-domain slice of one daily LLM budget
// record. Scopes are keyed "project:<id>" and "domain:<name>".
type llmScopeUsage struct {
	Attempts        int `json:"attempts"`
	Tokens          int `json:"tokens"`
	TokensEstimated int `json:"tokens_estimated,omitempty"`
}

// llmDailyUsage is the JSON record stored under llm_daily_usage_<day>. The
// authoritative total token counter remains distill_daily_tokens_<day> so the
// token limit and existing operators stay backward compatible.
type llmDailyUsage struct {
	Attempts        int                         `json:"attempts"`
	Failures        int                         `json:"failures"`
	Retries         int                         `json:"retries"`
	TokensEstimated int                         `json:"tokens_estimated"`
	CacheHits       int                         `json:"cache_hits"`
	ByPurpose       map[string]*llmPurposeUsage `json:"by_purpose,omitempty"`
	ByScope         map[string]*llmScopeUsage   `json:"by_scope,omitempty"`
}

func llmDailyUsageKey(day string) string { return "llm_daily_usage_" + day }

func llmScopeKey(kind, scope string) string { return kind + ":" + scope }

// llmDailyUsageSnapshot loads the day's LLM budget record under the budget lock.
func (s *Service) llmDailyUsageSnapshot(ctx context.Context, day string) llmDailyUsage {
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	return s.loadLLMDailyUsage(ctx, day)
}

// loadLLMDailyUsage must be called with budgetMu held (or from a read-only
// snapshot helper). Malformed records are treated as empty so they never block
// LLM calls.
func (s *Service) loadLLMDailyUsage(ctx context.Context, day string) llmDailyUsage {
	var u llmDailyUsage
	raw, ok, err := s.St.GetSetting(ctx, llmDailyUsageKey(day))
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return u
	}
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		return llmDailyUsage{}
	}
	return u
}

func (s *Service) saveLLMDailyUsage(ctx context.Context, day string, u llmDailyUsage) {
	raw, err := json.Marshal(u)
	if err != nil {
		return
	}
	_ = s.St.SetSetting(ctx, llmDailyUsageKey(day), string(raw))
}

func llmPurposeUsageFor(u *llmDailyUsage, purpose string) *llmPurposeUsage {
	if u.ByPurpose == nil {
		u.ByPurpose = map[string]*llmPurposeUsage{}
	}
	p := u.ByPurpose[purpose]
	if p == nil {
		p = &llmPurposeUsage{}
		u.ByPurpose[purpose] = p
	}
	return p
}

func llmScopeUsageFor(u *llmDailyUsage, key string) *llmScopeUsage {
	if u.ByScope == nil {
		u.ByScope = map[string]*llmScopeUsage{}
	}
	sc := u.ByScope[key]
	if sc == nil {
		sc = &llmScopeUsage{}
		u.ByScope[key] = sc
	}
	return sc
}

// canUseLLMBudget reports whether another provider attempt is within all daily
// limits that apply to meta. It does not consume anything. The cached snapshot
// is read under the budget lock; the subsequent charge is a separate lock, so a
// burst of concurrent calls may overshoot by at most the in-flight count.
func (s *Service) canUseLLMBudget(ctx context.Context, meta llmCallMeta) bool {
	meta = normalizeLLMCallMeta(meta)
	day := distillBudgetDay()
	usage := s.llmDailyUsageSnapshot(ctx, day)
	if limit := s.MVP.DailyTokenLimit; limit > 0 && s.settingInt(ctx, distillTokenSettingKey(day)) >= limit {
		return false
	}
	if limit, ok := s.MVP.ProjectDailyTokenLimits[meta.ProjectID]; ok && limit > 0 {
		if sc := usage.ByScope[llmScopeKey(distillBudgetProjectKind, meta.ProjectID)]; sc != nil && sc.Tokens >= limit {
			return false
		}
	}
	if limit, ok := s.MVP.DomainDailyTokenLimits[meta.KnowledgeDomain]; ok && limit > 0 {
		if sc := usage.ByScope[llmScopeKey(distillBudgetDomainKind, meta.KnowledgeDomain)]; sc != nil && sc.Tokens >= limit {
			return false
		}
	}
	if limit := s.MVP.DailyLLMCallLimit; limit > 0 && usage.Attempts >= limit {
		return false
	}
	// Distillation count limits only apply to distillation calls; conflict,
	// wiki and taxonomy calls are bounded by token/call limits instead.
	if meta.Purpose == llmPurposeDistill {
		if limit := s.MVP.DailyDistillLimit; limit > 0 && s.settingInt(ctx, distillCountSettingKey(day)) >= limit {
			return false
		}
		if limit, ok := s.MVP.ProjectDailyDistillLimits[meta.ProjectID]; ok && limit > 0 {
			if s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, meta.ProjectID, day)) >= limit {
				return false
			}
		}
		if limit, ok := s.MVP.DomainDailyDistillLimits[meta.KnowledgeDomain]; ok && limit > 0 {
			if s.settingInt(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, meta.KnowledgeDomain, day)) >= limit {
				return false
			}
		}
	}
	return true
}

// recordLLMAttempt charges one actual provider attempt: attempts (and failures /
// retries when applicable), tokens charged, and the per-purpose/per-scope views.
func (s *Service) recordLLMAttempt(ctx context.Context, meta llmCallMeta, usage llm.Usage, estimated, failed bool) {
	meta = normalizeLLMCallMeta(meta)
	day := distillBudgetDay()
	tokens := max(usage.TotalTokens, 0)
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	u := s.loadLLMDailyUsage(ctx, day)
	u.Attempts++
	if failed {
		u.Failures++
	}
	if meta.Attempt > 1 {
		u.Retries++
	}
	if estimated {
		u.TokensEstimated += tokens
	}
	p := llmPurposeUsageFor(&u, meta.Purpose)
	p.Attempts++
	if failed {
		p.Failures++
	}
	if meta.Attempt > 1 {
		p.Retries++
	}
	p.Tokens += tokens
	if estimated {
		p.TokensEstimated += tokens
	}
	for _, key := range []string{
		llmScopeKey(distillBudgetProjectKind, meta.ProjectID),
		llmScopeKey(distillBudgetDomainKind, meta.KnowledgeDomain),
	} {
		sc := llmScopeUsageFor(&u, key)
		sc.Attempts++
		sc.Tokens += tokens
		if estimated {
			sc.TokensEstimated += tokens
		}
	}
	s.saveLLMDailyUsage(ctx, day, u)
	s.addSettingInt(ctx, distillTokenSettingKey(day), tokens)
}

// recordLLMCacheHit records a served cache response. Cache hits never count as
// attempts and never charge provider tokens.
func (s *Service) recordLLMCacheHit(ctx context.Context, meta llmCallMeta) {
	meta = normalizeLLMCallMeta(meta)
	day := distillBudgetDay()
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	u := s.loadLLMDailyUsage(ctx, day)
	u.CacheHits++
	llmPurposeUsageFor(&u, meta.Purpose).CacheHits++
	s.saveLLMDailyUsage(ctx, day, u)
}

// llmChargeUsage determines the tokens to charge for one provider attempt.
// Failed attempts charge estimated prompt tokens when the provider returned no
// usage; successful attempts fall back to the shared rune-based estimate.
func llmChargeUsage(usage llm.Usage, system, user, out string, cause error) (llm.Usage, bool) {
	if cause != nil {
		if usage.TotalTokens <= 0 {
			est := llm.EstimateUsage(system, user, "")
			est.CompletionTokens = 0
			est.TotalTokens = est.PromptTokens
			usage = est
			return usage, true
		}
		// A failed attempt that still reported provider usage is charged as
		// actual usage, not as an estimate.
		return usage, usage.Estimated
	}
	if usage.TotalTokens <= 0 {
		usage = llm.EstimateUsage(system, user, out)
	}
	if usage.TotalTokens < 0 {
		usage.TotalTokens = 0
	}
	return usage, usage.Estimated
}

// --- optional in-memory response cache -------------------------------------

const (
	llmCacheTTLEnv            = "LLM_CACHE_TTL_SECONDS"
	defaultLLMCacheMaxEntries = 256
	maxLLMCacheResponseBytes  = 1 << 20
)

type llmCacheEntry struct {
	response   string
	expiresAt  time.Time
	insertedAt time.Time
}

// llmResponseCache is a bounded TTL cache of successful LLM responses. It is
// opt-in: LLM_CACHE_TTL_SECONDS default 0 disables caching entirely.
type llmResponseCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]llmCacheEntry
}

func newLLMResponseCache(ttl time.Duration, maxEntries int) *llmResponseCache {
	if maxEntries < 1 {
		maxEntries = defaultLLMCacheMaxEntries
	}
	return &llmResponseCache{ttl: ttl, maxEntries: maxEntries, entries: map[string]llmCacheEntry{}}
}

// llmResponseCacheTTL resolves the effective cache TTL: the persisted MVP
// setting (Web UI / API) wins when positive; LLM_CACHE_TTL_SECONDS remains an
// environment fallback for configs that leave it at 0.
func (s *Service) llmResponseCacheTTL() time.Duration {
	if s.MVP.LLMCacheTTLSeconds > 0 {
		return time.Duration(s.MVP.LLMCacheTTLSeconds) * time.Second
	}
	seconds := 0
	if raw := strings.TrimSpace(os.Getenv(llmCacheTTLEnv)); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			seconds = v
		}
	}
	return time.Duration(seconds) * time.Second
}

// llmResponseCacheStore returns the service cache for the current effective
// TTL, recreating it when the setting changes, and nil when caching is off.
func (s *Service) llmResponseCacheStore() *llmResponseCache {
	ttl := s.llmResponseCacheTTL()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if ttl <= 0 {
		s.llmCache = nil
		s.llmCacheTTL = 0
		return nil
	}
	if s.llmCache == nil || s.llmCacheTTL != ttl {
		s.llmCache = newLLMResponseCache(ttl, defaultLLMCacheMaxEntries)
		s.llmCacheTTL = ttl
	}
	return s.llmCache
}

func (c *llmResponseCache) get(key string, now time.Time) (string, bool) {
	if c == nil || c.ttl <= 0 {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if !now.Before(e.expiresAt) {
		delete(c.entries, key)
		return "", false
	}
	return e.response, true
}

func (c *llmResponseCache) put(key, response string, now time.Time) {
	if c == nil || c.ttl <= 0 || len(response) > maxLLMCacheResponseBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Drop expired entries before inserting so stale responses never consume the
	// bounded capacity.
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		oldestKey := ""
		var oldest time.Time
		for k, e := range c.entries {
			if oldestKey == "" || e.insertedAt.Before(oldest) {
				oldestKey, oldest = k, e.insertedAt
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = llmCacheEntry{response: response, expiresAt: now.Add(c.ttl), insertedAt: now}
}

func llmCacheKey(meta llmCallMeta, model, system, user string) string {
	h := sha256.New()
	for _, part := range []string{meta.Purpose, model, system, user} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// llmCacheableResponse reports whether out contains a complete JSON object. All
// service LLM prompts request JSON; malformed completions are treated as caller
// errors and never cached, alongside provider errors.
func llmCacheableResponse(out string) bool {
	t := strings.TrimSpace(out)
	i := strings.Index(t, "{")
	j := strings.LastIndex(t, "}")
	if i < 0 || j <= i {
		return false
	}
	return json.Valid([]byte(t[i : j+1]))
}

// completeLLM is the single accounting gateway for every provider LLM call in
// the service layer. Order: cache lookup (hit = zero provider cost) -> budget
// check -> provider attempt -> charge. Successful JSON responses are cached only
// when the opt-in cache is enabled; errors are never cached.
func (s *Service) completeLLM(ctx context.Context, meta llmCallMeta, system, user string) (string, llm.Usage, error) {
	if s.LLM == nil {
		return "", llm.Usage{}, errors.New("llm unavailable")
	}
	meta = normalizeLLMCallMeta(meta)
	cache := s.llmResponseCacheStore()
	var cacheKey string
	if cache != nil {
		cacheKey = llmCacheKey(meta, s.Cfg.LLMModel, system, user)
		if cached, ok := cache.get(cacheKey, time.Now().UTC()); ok {
			s.recordLLMCacheHit(ctx, meta)
			return cached, llm.Usage{}, nil
		}
	}
	if !s.canUseLLMBudget(ctx, meta) {
		return "", llm.Usage{}, ErrLLMBudgetExhausted
	}
	out, usage, err := s.LLM.Complete(ctx, system, user)
	charged, estimated := llmChargeUsage(usage, system, user, out, err)
	s.recordLLMAttempt(ctx, meta, charged, estimated, err != nil)
	if err != nil {
		return out, usage, err
	}
	if cache != nil && llmCacheableResponse(out) {
		cache.put(cacheKey, out, time.Now().UTC())
	}
	return out, usage, nil
}
