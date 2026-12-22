package service

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/llm"
)

func TestCanUseDailyDistillQuota(t *testing.T) {
	s, _, _ := testService(t)
	ctx := context.Background()
	s.MVP.DailyDistillLimit = 2
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("first check should be allowed")
	}
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("checks must not consume the quota")
	}
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 1})
	s.consumeDailyDistillQuota(ctx, llm.Usage{TotalTokens: 1})
	if s.canUseDailyDistillQuota(ctx) {
		t.Fatal("exhausted after two consumes")
	}
}

func TestWithinMergeWindow(t *testing.T) {
	a := "2026-12-22T00:00:00Z"
	close := "2026-12-22T00:00:10Z"
	far := "2026-12-22T00:05:00Z"
	if !withinMergeWindow(a, close, 30*time.Second) {
		t.Fatal("10s should be within 30s window")
	}
	if withinMergeWindow(a, far, 30*time.Second) {
		t.Fatal("5m should be outside 30s window")
	}
}
