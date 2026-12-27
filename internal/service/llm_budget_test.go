package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/llm"
)

// budgetFakeLLM is a controllable OpenAI-compatible server for the R-08 unified
// budget tests. The handler receives the call kind (derived from the system
// prompt) and the 1-based call count.
type budgetFakeLLM struct {
	mu      sync.Mutex
	calls   []string
	respond func(kind string, call int) (status int, content string, usage map[string]int)
}

func (f *budgetFakeLLM) callKinds() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *budgetFakeLLM) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == kind {
			n++
		}
	}
	return n
}

func budgetLLMKind(system string) string {
	switch {
	case strings.Contains(system, "You distill an agent turn"):
		return "distill"
	case strings.Contains(system, "You decide whether two shared-memory"):
		return "conflict"
	case strings.Contains(system, "You refine a shared-memory"):
		return "wiki"
	case strings.Contains(system, "You classify a knowledge item"):
		return "taxonomy"
	default:
		return "other"
	}
}

func budgetLLMContent(kind string) string {
	switch kind {
	case "distill":
		return `{"reusable":true,"reusable_confidence":0.95,"reason":"ok","title":"Budget title","summary":"Budget summary","confidence":0.9}`
	case "conflict":
		return `{"conflict":false,"resolution":"","confidence":0,"reason":"no contradiction"}`
	case "wiki":
		return `{"summary":"Budget refined summary for the wiki draft."}`
	case "taxonomy":
		return `{"project_id":"proj","knowledge_domain":"delivery","confidence":0.9,"reason":"existing scope","is_new_project":false,"is_new_knowledge_domain":false}`
	default:
		return `{"ok":true}`
	}
}

func newBudgetFakeLLM(t *testing.T, respond func(kind string, call int) (int, string, map[string]int)) (*budgetFakeLLM, *llm.Client) {
	t.Helper()
	f := &budgetFakeLLM{respond: respond}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		system := ""
		if len(req.Messages) > 0 {
			system = req.Messages[0].Content
		}
		kind := budgetLLMKind(system)
		f.mu.Lock()
		f.calls = append(f.calls, kind)
		call := len(f.calls)
		f.mu.Unlock()
		status, content, usage := 200, "", map[string]int(nil)
		if f.respond != nil {
			status, content, usage = f.respond(kind, call)
		}
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("budget fake failure"))
			return
		}
		if content == "" {
			content = budgetLLMContent(kind)
		}
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
		}
		if usage != nil {
			payload["usage"] = usage
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)
	return f, llm.NewClient(llm.Config{APIBase: srv.URL})
}

func successUsage(tokens int) func(kind string, call int) (int, string, map[string]int) {
	return func(kind string, call int) (int, string, map[string]int) {
		return 200, budgetLLMContent(kind), map[string]int{"total_tokens": tokens}
	}
}

// TestUnifiedLLMBudgetChargesFailedAttemptsAndRetries verifies that every actual
// provider attempt is charged to tokens/attempts/failures/retries, including
// failed attempts with estimated tokens, and that retries (Attempt > 1) are
// tracked separately from first attempts.
func TestUnifiedLLMBudgetChargesFailedAttemptsAndRetries(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.DailyDistillLimit = 0
	s.MVP.DailyTokenLimit = 0
	fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
		return http.StatusBadGateway, "", nil
	})
	s.LLM = client

	meta1 := llmCallMeta{ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}
	callCtx := withLLMCallMeta(ctx, meta1)
	if _, _, err := s.completeLLM(callCtx, llmCallMetaFor(callCtx, llmPurposeDistill, "", ""), "system failure prompt", "user failure prompt"); err == nil {
		t.Fatal("expected provider failure")
	}

	st1 := s.DistillBudgetStatus(ctx)
	if st1.Attempts != 1 || st1.Failures != 1 || st1.Retries != 0 {
		t.Fatalf("after failure: attempts=%d failures=%d retries=%d, want 1/1/0", st1.Attempts, st1.Failures, st1.Retries)
	}
	if st1.TokensUsed <= 0 || st1.TokensEstimated != st1.TokensUsed {
		t.Fatalf("failed attempt tokens used=%d estimated=%d, want positive estimated tokens", st1.TokensUsed, st1.TokensEstimated)
	}
	p := st1.ByPurpose[llmPurposeDistill]
	if p.Attempts != 1 || p.Failures != 1 || p.Tokens != st1.TokensUsed || p.TokensEstimated != st1.TokensUsed {
		t.Fatalf("failed attempt by_purpose = %+v", p)
	}
	if sc := st1.ByScope[llmScopeKey(distillBudgetProjectKind, "proj-a")]; sc.Attempts != 1 || sc.Tokens != st1.TokensUsed {
		t.Fatalf("failed attempt by_scope project = %+v", sc)
	}
	if sc := st1.ByScope[llmScopeKey(distillBudgetDomainKind, "delivery")]; sc.Attempts != 1 || sc.Tokens != st1.TokensUsed {
		t.Fatalf("failed attempt by_scope domain = %+v", sc)
	}

	// Attempt 2 is a retry: it is a separate attempt and is charged again.
	meta2 := llmCallMeta{ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 2}
	retryCtx := withLLMCallMeta(ctx, meta2)
	if _, _, err := s.completeLLM(retryCtx, llmCallMetaFor(retryCtx, llmPurposeDistill, "", ""), "system retry prompt", "user retry prompt"); err == nil {
		t.Fatal("expected provider failure on retry")
	}
	st2 := s.DistillBudgetStatus(ctx)
	if st2.Attempts != 2 || st2.Failures != 2 || st2.Retries != 1 {
		t.Fatalf("after retry: attempts=%d failures=%d retries=%d, want 2/2/1", st2.Attempts, st2.Failures, st2.Retries)
	}
	if st2.TokensUsed <= st1.TokensUsed {
		t.Fatalf("retry must add charged tokens: before=%d after=%d", st1.TokensUsed, st2.TokensUsed)
	}
	if p := st2.ByPurpose[llmPurposeDistill]; p.Attempts != 2 || p.Failures != 2 || p.Retries != 1 {
		t.Fatalf("retry by_purpose = %+v", p)
	}
	if got := len(fake.callKinds()); got != 2 {
		t.Fatalf("provider calls = %d, want 2", got)
	}
	// The authoritative total token counter remains distill_daily_tokens_<day>.
	if raw := s.settingInt(ctx, distillTokenSettingKey(distillBudgetDay())); raw != st2.TokensUsed {
		t.Fatalf("distill_daily_tokens = %d, want %d", raw, st2.TokensUsed)
	}
}

// TestUnifiedLLMBudgetDistillationFailureCharged verifies the integration path:
// a failed distillation attempt is charged even though the deterministic
// fallback publishes no reusable distillation count.
func TestUnifiedLLMBudgetDistillationFailureCharged(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.MVP.DailyDistillLimit = 0
	tax := DefaultTaxonomyReplanConfig()
	tax.LLMTaxonomyReplanEnabled = false
	if _, err := s.SaveTaxonomyReplanConfig(ctx, tax, "test"); err != nil {
		t.Fatal(err)
	}
	fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
		return http.StatusBadGateway, "", nil
	})
	s.LLM = client
	insertTestAPIKey(t, st, "key_budget_fail", acl)
	task := insertDistillTaskForTest(t, st, "sess-budget-fail", 1, "key_budget_fail", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask with failing LLM: %v", err)
	}
	if got := len(fake.callKinds()); got != 1 {
		t.Fatalf("distill provider calls = %d, want 1", got)
	}
	stt := s.DistillBudgetStatus(ctx)
	if stt.Attempts != 1 || stt.Failures != 1 || stt.TokensUsed <= 0 || stt.TokensEstimated != stt.TokensUsed {
		t.Fatalf("distill failure budget = %+v", stt)
	}
	if got := stt.Used; got != 0 {
		t.Fatalf("failed distillation must not count as a successful reusable distillation, used=%d", got)
	}
	day := distillBudgetDay()
	if raw := s.settingInt(ctx, distillCountSettingKey(day)); raw != 0 {
		t.Fatalf("distill count = %d, want 0", raw)
	}
}

// TestUnifiedLLMBudgetChargesAllPurposes verifies taxonomy, conflict and wiki
// LLM calls are charged to the unified token/attempt/purpose/scope records.
func TestUnifiedLLMBudgetChargesAllPurposes(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	s.MVP.DailyDistillLimit = 0
	s.MVP.DailyTokenLimit = 0
	fake, client := newBudgetFakeLLM(t, successUsage(12))
	s.LLM = client
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_budget_tax", Title: "Budget taxonomy item", Summary: "Budget taxonomy summary for classification.", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_budget_wiki", Title: "Budget wiki item", Summary: "Old wiki summary before refinement.", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})

	if _, err := s.ReclassifyKnowledge(ctx, "k_budget_tax", false, "test"); err != nil {
		t.Fatalf("ReclassifyKnowledge: %v", err)
	}
	a := domain.Knowledge{ID: "k_conflict_a", Title: "A", Summary: "Summary A", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, SourceType: "manual"}
	b := domain.Knowledge{ID: "k_conflict_b", Title: "B", Summary: "Summary B", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, SourceType: "manual"}
	if _, err := s.classifyConflict(ctx, a, b); err != nil {
		t.Fatalf("classifyConflict: %v", err)
	}
	if _, err := s.GenerateWikiDraft(ctx, "k_budget_wiki", "test"); err != nil {
		t.Fatalf("GenerateWikiDraft: %v", err)
	}
	if got := len(fake.callKinds()); got != 3 {
		t.Fatalf("LLM calls = %v, want 3 (taxonomy, conflict, wiki)", fake.callKinds())
	}
	snap := s.DistillBudgetStatus(ctx)
	if snap.Attempts != 3 || snap.Failures != 0 || snap.TokensUsed != 36 {
		t.Fatalf("unified budget = %+v, want attempts=3 failures=0 tokens=36", snap)
	}
	for _, purpose := range []string{llmPurposeTaxonomy, llmPurposeConflict, llmPurposeWiki} {
		p := snap.ByPurpose[purpose]
		if p.Attempts != 1 || p.Tokens != 12 || p.Failures != 0 {
			t.Fatalf("by_purpose[%s] = %+v, want attempts=1 tokens=12", purpose, p)
		}
	}
	if _, ok := snap.ByPurpose[llmPurposeDistill]; ok {
		t.Fatalf("unexpected distill by_purpose entry: %+v", snap.ByPurpose)
	}
	for _, key := range []string{llmScopeKey(distillBudgetProjectKind, "proj"), llmScopeKey(distillBudgetDomainKind, "delivery")} {
		sc, ok := snap.ByScope[key]
		if !ok || sc.Attempts != 3 || sc.Tokens != 36 {
			t.Fatalf("by_scope[%s] = %+v ok=%v, want attempts=3 tokens=36", key, sc, ok)
		}
	}
	if snap.Used != 0 {
		t.Fatalf("non-distill calls must not increment the successful distillation count, used=%d", snap.Used)
	}
}

// TestUnifiedLLMBudgetEnforcesCallAndTokenLimits verifies pre-call enforcement of
// the global call limit, global token limit and per-scope token limits.
func TestUnifiedLLMBudgetEnforcesCallAndTokenLimits(t *testing.T) {
	t.Setenv("LLM_CACHE_TTL_SECONDS", "")
	ctx := context.Background()
	callMeta := func(project, domain string) llmCallMeta {
		return llmCallMeta{Purpose: llmPurposeConflict, ProjectID: project, KnowledgeDomain: domain, Attempt: 1}
	}

	t.Run("daily llm call limit", func(t *testing.T) {
		s, _, _ := testService(t)
		s.MVP.DailyTokenLimit = 0
		s.MVP.DailyLLMCallLimit = 2
		fake, client := newBudgetFakeLLM(t, successUsage(5))
		s.LLM = client
		for i := 0; i < 2; i++ {
			if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); err != nil {
				t.Fatalf("call %d should be allowed: %v", i+1, err)
			}
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); !errors.Is(err, ErrLLMBudgetExhausted) {
			t.Fatalf("call 3 error = %v, want ErrLLMBudgetExhausted", err)
		}
		if got := len(fake.callKinds()); got != 2 {
			t.Fatalf("provider calls = %d, want 2 (budget check must precede call)", got)
		}
		snap := s.DistillBudgetStatus(ctx)
		if snap.Attempts != 2 || snap.LLMCallLimit != 2 || snap.LLMCallRemaining != 0 {
			t.Fatalf("call limit snapshot = %+v", snap)
		}
	})

	t.Run("global daily token limit", func(t *testing.T) {
		s, _, _ := testService(t)
		s.MVP.DailyTokenLimit = 10
		s.MVP.DailyLLMCallLimit = 0
		fake, client := newBudgetFakeLLM(t, successUsage(6))
		s.LLM = client
		for i := 0; i < 2; i++ {
			if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); err != nil {
				t.Fatalf("call %d should be allowed: %v", i+1, err)
			}
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); !errors.Is(err, ErrLLMBudgetExhausted) {
			t.Fatalf("call 3 error = %v, want ErrLLMBudgetExhausted", err)
		}
		if got := len(fake.callKinds()); got != 2 {
			t.Fatalf("provider calls = %d, want 2", got)
		}
		snap := s.DistillBudgetStatus(ctx)
		if snap.TokensUsed != 12 || snap.TokenLimit != 10 || snap.TokenRemaining != 0 || snap.Attempts != 2 {
			t.Fatalf("token limit snapshot = %+v", snap)
		}
	})

	t.Run("per-scope token limits", func(t *testing.T) {
		s, _, _ := testService(t)
		s.MVP.DailyTokenLimit = 0
		s.MVP.DailyLLMCallLimit = 0
		s.MVP.ProjectDailyTokenLimits = map[string]int{"proj-a": 5}
		s.MVP.DomainDailyTokenLimits = map[string]int{"delivery": 10}
		fake, client := newBudgetFakeLLM(t, successUsage(6))
		s.LLM = client

		if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); err != nil {
			t.Fatalf("first proj-a call should be allowed: %v", err)
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-a", "delivery"), "sys", "usr"); !errors.Is(err, ErrLLMBudgetExhausted) {
			t.Fatalf("proj-a second call error = %v, want ErrLLMBudgetExhausted", err)
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-b", "delivery"), "sys", "usr"); err != nil {
			t.Fatalf("unconfigured project should fall back to global/domain limits: %v", err)
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-b", "delivery"), "sys", "usr"); !errors.Is(err, ErrLLMBudgetExhausted) {
			t.Fatalf("domain delivery second call error = %v, want ErrLLMBudgetExhausted", err)
		}
		if _, _, err := s.completeLLM(ctx, callMeta("proj-b", "other-domain"), "sys", "usr"); err != nil {
			t.Fatalf("unconfigured project and domain should be unlimited: %v", err)
		}
		if got := len(fake.callKinds()); got != 3 {
			t.Fatalf("provider calls = %d, want 3", got)
		}
		snap := s.DistillBudgetStatus(ctx)
		pa := snap.ProjectTokenLimits["proj-a"]
		if pa.TokensUsed != 6 || pa.TokenLimit != 5 || pa.TokenRemaining != 0 || pa.Attempts != 1 {
			t.Fatalf("project_token_limits[proj-a] = %+v, want used=6 limit=5 remaining=0 attempts=1", pa)
		}
		dl := snap.DomainTokenLimits["delivery"]
		if dl.TokensUsed != 12 || dl.TokenLimit != 10 || dl.TokenRemaining != 0 || dl.Attempts != 2 {
			t.Fatalf("domain_token_limits[delivery] = %+v, want used=12 limit=10 remaining=0 attempts=2", dl)
		}
		if _, ok := snap.ProjectTokenLimits["proj-b"]; ok {
			t.Fatalf("unconfigured proj-b should not appear in project_token_limits: %+v", snap.ProjectTokenLimits)
		}
	})
}

// TestUnifiedLLMBudgetDistillCountOnlyGatesDistillation keeps the backward
// compatible count semantics: daily_distill_limit blocks only distillation
// calls, while conflict/wiki/taxonomy calls remain bounded by token/call limits.
func TestUnifiedLLMBudgetDistillCountOnlyGatesDistillation(t *testing.T) {
	t.Setenv("LLM_CACHE_TTL_SECONDS", "")
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.DailyDistillLimit = 1
	s.MVP.DailyTokenLimit = 0
	s.MVP.DailyLLMCallLimit = 0
	fake, client := newBudgetFakeLLM(t, successUsage(5))
	s.LLM = client
	s.consumeDailyDistillCount(ctx, "proj-a", "delivery")

	meta := llmCallMeta{Purpose: llmPurposeDistill, ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}
	if _, _, err := s.completeLLM(ctx, meta, "sys", "usr"); !errors.Is(err, ErrLLMBudgetExhausted) {
		t.Fatalf("distill call error = %v, want ErrLLMBudgetExhausted", err)
	}
	if got := len(fake.callKinds()); got != 0 {
		t.Fatalf("provider calls after exhausted distill count = %d, want 0", got)
	}
	conflictMeta := llmCallMeta{Purpose: llmPurposeConflict, ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}
	if _, _, err := s.completeLLM(ctx, conflictMeta, "sys", "usr"); err != nil {
		t.Fatalf("conflict call must not be gated by distill count limit: %v", err)
	}
	if got := s.DistillBudgetStatus(ctx).Attempts; got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

// TestUnifiedLLMBudgetCacheHitNotCharged verifies the opt-in response cache: a
// hit returns the cached response, records cache_hits and consumes zero provider
// tokens/attempts; provider errors are never cached.
func TestUnifiedLLMBudgetCacheHitNotCharged(t *testing.T) {
	t.Setenv("LLM_CACHE_TTL_SECONDS", "60")
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.DailyTokenLimit = 0
	s.MVP.DailyLLMCallLimit = 0
	fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
		if call == 1 {
			return http.StatusBadGateway, "", nil
		}
		return 200, `{"conflict":false,"reason":"cached success"}`, map[string]int{"total_tokens": 12}
	})
	s.LLM = client
	meta := llmCallMeta{Purpose: llmPurposeConflict, ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}

	// Provider errors are attempts/failures and are never cached.
	if _, _, err := s.completeLLM(ctx, meta, "cache system prompt", "cache user prompt"); err == nil {
		t.Fatal("expected first provider call to fail")
	}
	snap := s.DistillBudgetStatus(ctx)
	if snap.Attempts != 1 || snap.Failures != 1 || snap.CacheHits != 0 {
		t.Fatalf("after provider error: attempts=%d failures=%d cache_hits=%d, want 1/1/0", snap.Attempts, snap.Failures, snap.CacheHits)
	}
	failedTokens := snap.TokensUsed

	// Second call hits the provider, succeeds and is cached/charged.
	out, _, err := s.completeLLM(ctx, meta, "cache system prompt", "cache user prompt")
	if err != nil || !strings.Contains(out, "cached success") {
		t.Fatalf("second call = %q, %v", out, err)
	}
	snap = s.DistillBudgetStatus(ctx)
	tokensBefore := snap.TokensUsed
	if snap.Attempts != 2 || snap.Failures != 1 || snap.TokensUsed != failedTokens+12 || snap.CacheHits != 0 {
		t.Fatalf("after success: %+v", snap)
	}

	// Third identical call is served from cache: zero provider calls/tokens.
	out, usage, err := s.completeLLM(ctx, meta, "cache system prompt", "cache user prompt")
	if err != nil || !strings.Contains(out, "cached success") {
		t.Fatalf("cached call = %q, %v", out, err)
	}
	if usage.TotalTokens != 0 {
		t.Fatalf("cache hit usage = %+v, want zero tokens", usage)
	}
	if got := len(fake.callKinds()); got != 2 {
		t.Fatalf("provider calls after cache hit = %d, want 2", got)
	}
	snap = s.DistillBudgetStatus(ctx)
	if snap.Attempts != 2 || snap.TokensUsed != tokensBefore || snap.CacheHits != 1 {
		t.Fatalf("after cache hit: attempts=%d tokens=%d cache_hits=%d, want 2/%d/1", snap.Attempts, snap.TokensUsed, snap.CacheHits, tokensBefore)
	}
	if p := snap.ByPurpose[llmPurposeConflict]; p.Attempts != 2 || p.CacheHits != 1 || p.Tokens != tokensBefore {
		t.Fatalf("cache hit by_purpose = %+v", p)
	}
}

// TestUnifiedLLMBudgetCacheDisabledByDefault verifies caching is off unless
// LLM_CACHE_TTL_SECONDS is positive: identical calls hit the provider twice.
func TestUnifiedLLMBudgetCacheDisabledByDefault(t *testing.T) {
	t.Setenv("LLM_CACHE_TTL_SECONDS", "")
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.DailyTokenLimit = 0
	fake, client := newBudgetFakeLLM(t, successUsage(12))
	s.LLM = client
	meta := llmCallMeta{Purpose: llmPurposeConflict, ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}
	for i := 0; i < 2; i++ {
		if _, _, err := s.completeLLM(ctx, meta, "same system", "same user"); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	if got := len(fake.callKinds()); got != 2 {
		t.Fatalf("provider calls = %d, want 2 when cache disabled", got)
	}
	snap := s.DistillBudgetStatus(ctx)
	if snap.Attempts != 2 || snap.TokensUsed != 24 || snap.CacheHits != 0 {
		t.Fatalf("disabled cache budget = %+v, want attempts=2 tokens=24 cache_hits=0", snap)
	}
}

// TestUnifiedLLMBudgetCacheTTLViaMVPConfig verifies the Web-UI/API-managed
// llm_cache_ttl_seconds setting enables the same opt-in cache without the
// LLM_CACHE_TTL_SECONDS environment variable.
func TestUnifiedLLMBudgetCacheTTLViaMVPConfig(t *testing.T) {
	t.Setenv("LLM_CACHE_TTL_SECONDS", "")
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.DailyTokenLimit = 0
	s.MVP.DailyLLMCallLimit = 0
	s.MVP.LLMCacheTTLSeconds = 60
	fake, client := newBudgetFakeLLM(t, successUsage(11))
	s.LLM = client
	meta := llmCallMeta{Purpose: llmPurposeConflict, ProjectID: "proj-a", KnowledgeDomain: "delivery", Attempt: 1}
	if _, _, err := s.completeLLM(ctx, meta, "sys", "usr"); err != nil {
		t.Fatalf("first call: %v", err)
	}
	out, usage, err := s.completeLLM(ctx, meta, "sys", "usr")
	if err != nil || usage.TotalTokens != 0 {
		t.Fatalf("cached call = %q usage=%+v err=%v", out, usage, err)
	}
	if got := len(fake.callKinds()); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	if snap := s.DistillBudgetStatus(ctx); snap.CacheHits != 1 || snap.Attempts != 1 {
		t.Fatalf("budget after MVP cache hit = %+v", snap)
	}
	// Dynamic setting change: disabling recreates/no-longer-uses the cache.
	s.MVP.LLMCacheTTLSeconds = 0
	if _, _, err := s.completeLLM(ctx, meta, "sys", "usr"); err != nil {
		t.Fatalf("call after disabling cache: %v", err)
	}
	if got := len(fake.callKinds()); got != 2 {
		t.Fatalf("provider calls after disabling cache = %d, want 2", got)
	}
}
