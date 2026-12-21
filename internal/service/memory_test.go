package service

import (
	"context"
	"testing"
	"time"
)

func TestCanUseDailyDistillQuota(t *testing.T) {
	s, _, _ := testService(t)
	ctx := context.Background()
	s.MVP.DailyDistillLimit = 2
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("first call should be allowed")
	}
	if !s.canUseDailyDistillQuota(ctx) {
		t.Fatal("second call should be allowed")
	}
	if s.canUseDailyDistillQuota(ctx) {
		t.Fatal("third call should be rejected after limit of 2")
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
