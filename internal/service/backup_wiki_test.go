package service

import (
	"context"
	"os"
	"testing"
)

func TestBackupSQLite(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	path, err := s.BackupSQLite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
}

func TestReconcileWiki(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if s.Wiki == nil {
		t.Skip("git wiki unavailable")
	}
	if _, err := s.ReconcileWiki(ctx); err != nil {
		t.Fatal(err)
	}
}
