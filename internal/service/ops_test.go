package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestActivationWeightsExportImport(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	out, err := s.ExportActivationWeights(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if out.SchemaVersion != 1 || len(out.Edges) != 0 {
		t.Fatalf("unexpected export: %+v", out)
	}
	in := ActivationWeightsExport{SchemaVersion: 1, Edges: []domain.ActivationEdge{{ID: "e1", SrcID: "a", DstID: "b", EdgeType: "explicit_link", Weight: 0.8}}}
	if _, err := s.ImportActivationWeights(ctx, in, "admin"); err != nil {
		t.Fatal(err)
	}
	edges, _ := st.ListActivationEdges(ctx)
	if len(edges) != 1 || edges[0].Weight != 0.8 {
		t.Fatalf("import did not persist edges: %+v", edges)
	}
}

func TestRunScheduledBackupAndAlerts(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	if ev, _ := s.EvaluateAlerts(ctx); len(ev) != 1 || ev[0].Rule != "backup_stale" {
		t.Fatalf("expected backup_stale before any backup: %+v", ev)
	}
	path, err := s.RunScheduledBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("empty backup path")
	}
	if raw, ok, _ := st.GetSetting(ctx, "backup_last_success_at"); !ok || raw == "" {
		t.Fatal("backup_last_success_at not recorded")
	}
	if ev, _ := s.EvaluateAlerts(ctx); len(ev) != 0 {
		t.Fatalf("backup should clear the stale alert: %+v", ev)
	}
}

func TestAlertWebhook(t *testing.T) {
	var got []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer ts.Close()
	s, _, _ := testService(t)
	if err := s.sendAlertWebhook(ts.URL, []AlertEvent{{Rule: "x", Severity: "P1", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("webhook body not received")
	}
}
