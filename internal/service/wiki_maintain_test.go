package service

import (
	"context"
	"testing"
)

func TestWikiChangeQueueDrained(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	if err := s.RecordWikiChange(ctx, "k1", "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending change, got %d", len(pending))
	}
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	pending, _ = st.ListPendingWikiChangeEvents(ctx, 10)
	if len(pending) != 0 {
		t.Fatalf("changes not drained: %d", len(pending))
	}
}
