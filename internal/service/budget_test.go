package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/llm"
)

func TestDailyDistillTokenBudget(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	s.MVP.DailyDistillLimit = 0 // count budget unlimited; token budget still applies
	s.MVP.DailyTokenLimit = 10
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("empty token budget usage should allow distillation")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 6})
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("6/10 tokens should still allow distillation")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 4})
	if s.canUseDailyDistillQuota(ctx) {
		t.Fatal("10/10 tokens must block further LLM distillation")
	}
	day := time.Now().UTC().Format("2006-01-02")
	raw, ok, err := st.GetSetting(ctx, distillTokenSettingKey(day))
	if err != nil || !ok || raw != "10" {
		t.Fatalf("token usage setting = %q ok=%v err=%v, want 10", raw, ok, err)
	}
}

func TestDailyDistillScopeBudgets(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	s.MVP.DailyDistillLimit = 0
	s.MVP.DailyTokenLimit = 0
	s.MVP.ProjectDailyDistillLimits = map[string]int{"proj-a": 1}
	s.MVP.DomainDailyDistillLimits = map[string]int{"delivery": 2}

	if !s.canUseDailyDistillQuota(ctx, "proj-a", "delivery") {
		t.Fatal("fresh scoped budget should allow")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 3}, "proj-a", "delivery")
	if s.canUseDailyDistillQuota(ctx, "proj-a", "delivery") {
		t.Fatal("proj-a reached its per-project daily limit (1)")
	}
	// A project with no configured limit falls back to the global limits only.
	if !s.canUseDailyDistillQuota(ctx, "proj-b", "delivery") {
		t.Fatal("unmatched project should only be constrained by global/domain limits")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 3}, "proj-b", "delivery")
	if s.canUseDailyDistillQuota(ctx, "proj-b", "delivery") {
		t.Fatal("delivery reached its per-domain daily limit (2)")
	}
	// Neither project nor domain matches: falls back to the (unlimited) globals.
	if !s.canUseDailyDistillQuota(ctx, "proj-b", "other-domain") {
		t.Fatal("unmatched project and domain should fall back to global limits")
	}

	day := time.Now().UTC().Format("2006-01-02")
	if got, ok, err := st.GetSetting(ctx, distillCountSettingKey(day)); err != nil || !ok || got != "2" {
		t.Fatalf("global count setting = %q ok=%v err=%v, want 2", got, ok, err)
	}
	if got, ok, err := st.GetSetting(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, "proj-a", day)); err != nil || !ok || got != "1" {
		t.Fatalf("proj-a quota key = %q ok=%v err=%v, want 1", got, ok, err)
	}
	if got, ok, err := st.GetSetting(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, "delivery", day)); err != nil || !ok || got != "2" {
		t.Fatalf("delivery quota key = %q ok=%v err=%v, want 2", got, ok, err)
	}
	// Unconfigured scopes are not given quota keys of their own.
	if _, ok, err := st.GetSetting(ctx, distillScopeCountSettingKey(distillBudgetProjectKind, "proj-b", day)); err != nil || ok {
		t.Fatalf("unconfigured project must not get a quota key: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.GetSetting(ctx, distillScopeCountSettingKey(distillBudgetDomainKind, "other-domain", day)); err != nil || ok {
		t.Fatalf("unconfigured domain must not get a quota key: ok=%v err=%v", ok, err)
	}

	snap := s.DistillBudgetStatus(ctx)
	if snap.Used != 2 || snap.TokensUsed != 6 || snap.Limit != 0 || snap.TokenLimit != 0 || snap.TokenRemaining != 0 {
		t.Fatalf("budget snapshot global fields = %+v", snap)
	}
	pa := snap.ProjectLimits["proj-a"]
	if pa.Used != 1 || pa.Limit != 1 || pa.Remaining != 0 {
		t.Fatalf("proj-a snapshot = %+v, want used=1 limit=1 remaining=0", pa)
	}
	if _, ok := snap.ProjectLimits["proj-b"]; ok {
		t.Fatalf("unconfigured proj-b should not appear in project_limits: %+v", snap.ProjectLimits)
	}
	dl := snap.DomainLimits["delivery"]
	if dl.Used != 2 || dl.Limit != 2 || dl.Remaining != 0 {
		t.Fatalf("delivery snapshot = %+v, want used=2 limit=2 remaining=0", dl)
	}

	// Global count remains an outer cap for unmatched scopes.
	s.MVP.DailyDistillLimit = 2
	if s.canUseDailyDistillQuota(ctx, "proj-b", "other-domain") {
		t.Fatal("global count limit must still block unmatched scopes")
	}
}

func TestDistillSkipsLLMWhenTokenBudgetExhausted(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"reusable":true,"reusable_confidence":0.95,"reason":"ok","title":"T","summary":"S","confidence":0.9}`}}},
			"usage":   map[string]int{"total_tokens": 20},
		})
	}))
	defer srv.Close()
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	// Taxonomy replan is a separate LLM feature; disable it so this test only
	// observes the distillation call guarded by the R-08 quota check.
	tax := DefaultTaxonomyReplanConfig()
	tax.LLMTaxonomyReplanEnabled = false
	if _, err := s.SaveTaxonomyReplanConfig(ctx, tax, "test"); err != nil {
		t.Fatal(err)
	}
	s.MVP.DailyTokenLimit = 5
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 5})
	insertTestAPIKey(t, st, "key_budget", acl)
	task := insertDistillTaskForTest(t, st, "sess-budget", 1, "key_budget", acl, "pending")

	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("process with exhausted token budget: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("LLM called %d times despite exhausted token budget", got)
	}
	got, err := st.GetDistillationTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "done" || got.Attempt != 1 {
		t.Fatalf("task after deterministic fallback = %+v, want done/attempt 1", got)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("expected one deterministic-fallback knowledge row: rows=%d err=%v", len(all), err)
	}
	if all[0].SourceType != "hybrid" || all[0].Status != "provisional" {
		t.Fatalf("fallback knowledge = %+v, want provisional hybrid held for review", all[0])
	}
	// The blocked call must not consume another count.
	day := time.Now().UTC().Format("2006-01-02")
	if raw, _, _ := st.GetSetting(ctx, distillCountSettingKey(day)); raw != "1" {
		t.Fatalf("count after blocked LLM = %q, want 1 (only the pre-seeded consume)", raw)
	}
	if raw, _, _ := st.GetSetting(ctx, distillTokenSettingKey(day)); raw != strconv.Itoa(5) {
		t.Fatalf("tokens after blocked LLM = %q, want 5", raw)
	}
}
