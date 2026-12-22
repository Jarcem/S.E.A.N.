package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/llm"
)

func TestDistillQuotaConsumedOnSuccess(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	s.MVP.DailyDistillLimit = 2

	// Checking must not consume.
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("expected headroom")
	}
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("check must not consume quota")
	}

	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 10})
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("expected headroom after 1/2")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 5})
	if s.canUseDailyDistillQuota(ctx) {
		t.Fatal("expected exhausted after 2/2")
	}

	key := "distill_daily_tokens_" + time.Now().UTC().Format("2006-01-02")
	raw, ok, err := st.GetSetting(ctx, key)
	if err != nil || !ok || raw != "15" {
		t.Fatalf("tokens = %q ok=%v err=%v", raw, ok, err)
	}
}

func TestDistillWithLLMUsage(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"title":"T","summary":"S","confidence":0.9}`}}},
			"usage":   map[string]int{"prompt_tokens": 11, "completion_tokens": 22, "total_tokens": 33},
		})
	}))
	defer srv.Close()
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	r, usage, err := s.distillWithLLM(ctx, "digest", "content")
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "T" || r.Summary != "S" {
		t.Fatalf("result = %+v", r)
	}
	if usage.TotalTokens != 33 {
		t.Fatalf("usage = %+v", usage)
	}
}
