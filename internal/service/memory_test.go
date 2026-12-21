package service

import (
	"testing"
	"time"
)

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
