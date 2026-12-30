package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/archive"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

func TestArchiveConfigValidationRedactionAndSecretPreservation(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)

	cfg, err := s.LoadArchiveConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Backend != archive.BackendLocal {
		t.Fatalf("default backend = %q, want local", cfg.Backend)
	}
	view := cfg.View()
	if view.HasSecret {
		t.Fatal("default view must not report a secret")
	}
	if view.SecretWriteOnly != true || view.OSSImplemented != false || view.OSSStatus != "reserved_not_connected" {
		t.Fatalf("unexpected view flags: %+v", view)
	}
	rawView, _ := json.Marshal(view)
	if strings.Contains(string(rawView), "oss_access_key_secret") {
		t.Fatalf("view exposes secret field: %s", rawView)
	}

	// Invalid configurations are rejected and do not persist.
	invalid := []ArchiveConfig{
		{Backend: "s3"},
		{Backend: "oss"},
		{Backend: "oss", OSSEndpoint: "ftp://oss.example.com", OSSBucket: "b", OSSRegion: "r", OSSAccessKeyID: "id", OSSAccessKeySecret: "secret"},
		{Backend: "oss", OSSEndpoint: "https://oss.example.com", OSSBucket: "b", OSSRegion: "r", OSSAccessKeyID: "id"},
		{Backend: "oss", OSSEndpoint: "https://oss.example.com", OSSBucket: "bad/bucket", OSSRegion: "r", OSSAccessKeyID: "id", OSSAccessKeySecret: "secret"},
	}
	for _, in := range invalid {
		if _, err := s.SaveArchiveConfig(ctx, in, "admin"); err == nil {
			t.Fatalf("invalid config %+v was accepted", in)
		}
	}
	// Missing secret for a brand-new oss config must be rejected.
	if _, err := s.SaveArchiveConfig(ctx, ArchiveConfig{Backend: "oss", OSSEndpoint: "https://oss.example.com", OSSBucket: "b", OSSRegion: "r", OSSAccessKeyID: "id"}, "admin"); err == nil {
		t.Fatal("oss config without a secret was accepted")
	}
	loaded, _ := s.LoadArchiveConfig(ctx)
	if loaded.Backend != archive.BackendLocal {
		t.Fatalf("invalid save changed persisted backend to %q", loaded.Backend)
	}

	// A local config is always valid and needs no OSS fields.
	if _, err := s.SaveArchiveConfig(ctx, ArchiveConfig{Backend: "local"}, "admin"); err != nil {
		t.Fatalf("save local: %v", err)
	}

	const secret = "TOP_SECRET_R05_SHOULD_NOT_LEAK"
	ossCfg := ArchiveConfig{
		Backend:            " OSS ",
		OSSEndpoint:        " https://oss-cn-hangzhou.aliyuncs.com ",
		OSSBucket:          " sean-archive ",
		OSSRegion:          " cn-hangzhou ",
		OSSPrefix:          " audit/ ",
		OSSAccessKeyID:     " AKID_R05 ",
		OSSAccessKeySecret: secret,
	}
	saved, err := s.SaveArchiveConfig(ctx, ossCfg, "admin")
	if err != nil {
		t.Fatalf("save oss: %v", err)
	}
	if saved.Backend != archive.BackendOSS || saved.OSSEndpoint != "https://oss-cn-hangzhou.aliyuncs.com" || saved.OSSBucket != "sean-archive" || saved.OSSRegion != "cn-hangzhou" || saved.OSSPrefix != "audit/" || saved.OSSAccessKeyID != "AKID_R05" {
		t.Fatalf("oss config not normalized: %+v", saved)
	}
	loaded, err = s.LoadArchiveConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OSSAccessKeySecret != secret {
		t.Fatalf("stored secret = %q, want persisted secret", loaded.OSSAccessKeySecret)
	}
	view = loaded.View()
	if !view.HasSecret {
		t.Fatal("view has_secret = false, want true")
	}
	rawView, _ = json.Marshal(view)
	if strings.Contains(string(rawView), secret) || strings.Contains(string(rawView), "oss_access_key_secret") {
		t.Fatalf("view leaked secret: %s", rawView)
	}

	// POST with empty secret preserves the stored secret while updating other fields.
	update := ArchiveConfig{Backend: "oss", OSSEndpoint: "https://oss-cn-hangzhou.aliyuncs.com", OSSBucket: "sean-archive-2", OSSRegion: "cn-hangzhou", OSSPrefix: "audit/v2/", OSSAccessKeyID: "AKID_R05", OSSAccessKeySecret: ""}
	updated, err := s.SaveArchiveConfig(ctx, update, "admin")
	if err != nil {
		t.Fatalf("save oss without secret: %v", err)
	}
	loaded, _ = s.LoadArchiveConfig(ctx)
	if loaded.OSSAccessKeySecret != secret {
		t.Fatalf("empty secret did not preserve existing secret: %q", loaded.OSSAccessKeySecret)
	}
	if loaded.OSSBucket != "sean-archive-2" || loaded.OSSPrefix != "audit/v2/" {
		t.Fatalf("config update not persisted: %+v", loaded)
	}
	if !updated.View().HasSecret {
		t.Fatal("updated view has_secret = false, want true")
	}

	// A non-empty secret replaces the stored one.
	update.OSSAccessKeySecret = "ROTATED_SECRET_R05"
	if _, err := s.SaveArchiveConfig(ctx, update, "admin"); err != nil {
		t.Fatalf("rotate secret: %v", err)
	}
	loaded, _ = s.LoadArchiveConfig(ctx)
	if loaded.OSSAccessKeySecret != "ROTATED_SECRET_R05" {
		t.Fatalf("rotated secret = %q", loaded.OSSAccessKeySecret)
	}

	// Audit events record the config change but never any secret material.
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range events {
		if e.Action == "config_change" && e.ResourceType == "archive_config" {
			found++
			if strings.Contains(e.Detail, secret) || strings.Contains(e.Detail, "ROTATED_SECRET_R05") {
				t.Fatalf("audit detail leaked secret: %q", e.Detail)
			}
			if !strings.Contains(e.Detail, "backend=") {
				t.Fatalf("audit detail missing backend: %q", e.Detail)
			}
		}
	}
	if found < 4 {
		t.Fatalf("archive config audit events = %d, want at least 4", found)
	}

	// Invalid save after a valid config leaves the stored config untouched.
	if _, err := s.SaveArchiveConfig(ctx, ArchiveConfig{Backend: "local", OSSEndpoint: "not-a-url"}, "admin"); err == nil {
		t.Fatal("invalid endpoint was accepted")
	}
	loaded, _ = s.LoadArchiveConfig(ctx)
	if loaded.Backend != archive.BackendOSS || loaded.OSSBucket != "sean-archive-2" {
		t.Fatalf("invalid save altered stored config: %+v", loaded)
	}
}

func TestRunRetentionLocalArchiveThroughArchiver(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	ops := DefaultOperationsConfig()
	ops.AuditRetentionDays = 10
	ops.LogRetentionDays = 5
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	oldTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339Nano)
	recentTS := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)
	if err := st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_r05_local_old", TS: oldTS, Action: "test", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_r05_local_recent", TS: recentTS, Action: "test", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.RunRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("archived audit rows = %d, want 1", n)
	}
	matches, err := filepath.Glob(filepath.Join(s.Cfg.DataDir, "audit-archive", "audit-*.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("audit archives = %d, want 1 under <dataDir>/audit-archive", len(matches))
	}
	if filepath.Dir(matches[0]) != filepath.Join(s.Cfg.DataDir, "audit-archive") {
		t.Fatalf("archive dir = %q", filepath.Dir(matches[0]))
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "audit_r05_local_old") || strings.Contains(string(raw), "audit_r05_local_recent") {
		t.Fatalf("unexpected archive content: %s", raw)
	}
	// Every archive line must be valid NDJSON.
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var ev domain.AuditEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("archive line is not valid JSON: %v (%q)", err, line)
		}
	}
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.ID == "audit_r05_local_old" {
			t.Fatal("old audit row survived after local archiving")
		}
	}
}

func TestRunRetentionOSSFailureKeepsRowsAndLocalRecovery(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	ops := DefaultOperationsConfig()
	ops.AuditRetentionDays = 10
	ops.LogRetentionDays = 5
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveArchiveConfig(ctx, ArchiveConfig{
		Backend:            "oss",
		OSSEndpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
		OSSBucket:          "sean-archive",
		OSSRegion:          "cn-hangzhou",
		OSSPrefix:          "audit/",
		OSSAccessKeyID:     "AKID_R05",
		OSSAccessKeySecret: "OSS_SECRET_R05",
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	oldTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339Nano)
	recentTS := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)
	if err := st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_r05_oss_old", TS: oldTS, Action: "test", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_r05_oss_recent", TS: recentTS, Action: "test", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_r05_oss_old", CreatedAt: oldTS}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSearchFeedback(ctx, "srch_r05_oss_old", []domain.SearchFeedback{{
		ID: "sf_r05_oss_old", SearchID: "srch_r05_oss_old", KnowledgeID: "k1", Verdict: "adopted", TaskOutcome: "success",
		CreatedAt: oldTS, UpdatedAt: oldTS,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_r05_oss_old", SessionID: "s", TurnID: "1", CreatedAt: oldTS}); err != nil {
		t.Fatal(err)
	}

	n, err := s.RunRetention(ctx)
	if err == nil {
		t.Fatal("RunRetention with OSS backend succeeded, want explicit not-connected error")
	}
	if n != 0 {
		t.Fatalf("archived count on OSS failure = %d, want 0", n)
	}
	if !errors.Is(err, archive.ErrOSSNotConnected) {
		t.Fatalf("error = %v, want ErrOSSNotConnected", err)
	}
	if !strings.Contains(err.Error(), "OSS 归档未对接") {
		t.Fatalf("error message missing explicit OSS not-connected text: %v", err)
	}
	// The audit rows must still exist (archive failed before any delete).
	pending, err := st.ListAuditBefore(ctx, now.Add(-10*24*time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		t.Fatal(err)
	}
	foundOld := false
	for _, e := range pending {
		if e.ID == "audit_r05_oss_old" {
			foundOld = true
		}
	}
	if !foundOld {
		t.Fatal("old audit row was deleted despite OSS archive failure")
	}
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundRecent := false
	for _, e := range events {
		if e.ID == "audit_r05_oss_recent" {
			foundRecent = true
		}
	}
	if !foundRecent {
		t.Fatal("recent audit row disappeared after OSS archive failure")
	}
	// Operational logs must not be pruned either when the audit archive failed.
	if _, err := st.GetSearchEvent(ctx, "srch_r05_oss_old"); err != nil {
		t.Fatalf("old search event deleted despite OSS archive failure: %v", err)
	}
	assertRetentionRowExists(t, st, "search_feedback", "sf_r05_oss_old", true)
	assertRetentionRowExists(t, st, "wiki_hint_event", "hint_r05_oss_old", true)
	if matches, _ := filepath.Glob(filepath.Join(s.Cfg.DataDir, "audit-archive", "*.ndjson")); len(matches) != 0 {
		t.Fatalf("OSS failure wrote local archive files: %v", matches)
	}

	// Switching back to local recovers: the preserved rows archive and delete.
	if _, err := s.SaveArchiveConfig(ctx, ArchiveConfig{Backend: "local"}, "admin"); err != nil {
		t.Fatal(err)
	}
	n, err = s.RunRetention(ctx)
	if err != nil {
		t.Fatalf("local retention after OSS failure: %v", err)
	}
	if n != 1 {
		t.Fatalf("archived audit rows after switching local = %d, want 1", n)
	}
	matches, err := filepath.Glob(filepath.Join(s.Cfg.DataDir, "audit-archive", "audit-*.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("local archives after recovery = %d, want 1", len(matches))
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "audit_r05_oss_old") {
		t.Fatalf("recovered archive missing old audit row: %s", raw)
	}
	if _, err := st.GetSearchEvent(ctx, "srch_r05_oss_old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old search event survived recovered local retention: %v", err)
	}
	assertRetentionRowExists(t, st, "search_feedback", "sf_r05_oss_old", false)
	assertRetentionRowExists(t, st, "wiki_hint_event", "hint_r05_oss_old", false)
}
