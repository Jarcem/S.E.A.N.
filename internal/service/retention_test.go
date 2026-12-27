package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func TestDeleteKnowledgeEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	res, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "To erase", Summary: "Knowledge that should be erasable.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKnowledge(ctx, res.KnowledgeID, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetKnowledge(ctx, res.KnowledgeID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("knowledge still present: %v", err)
	}
}

func TestRunRetentionPrunesAudit(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	old := time.Now().UTC().Add(-200 * 24 * time.Hour).Format(time.RFC3339)
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_old", TS: old, Action: "test", Decision: "allow"})
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_new", TS: domain.Now(), Action: "test", Decision: "allow"})
	if _, err := s.RunRetention(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.ID == "audit_old" {
			t.Fatal("old audit event was not pruned")
		}
	}
}

func assertRetentionRowExists(t *testing.T, st *store.Store, table, id string, want bool) {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+table+" WHERE id = ?", id).Scan(&n); err != nil {
		t.Fatalf("count %s %s: %v", table, id, err)
	}
	if got := n > 0; got != want {
		t.Fatalf("%s row %s exists = %v, want %v", table, id, got, want)
	}
}

func TestRunRetentionAppliesOperationsConfig(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	ops := DefaultOperationsConfig()
	ops.AuditRetentionDays = 10
	ops.LogRetentionDays = 5
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	auditOldTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339Nano)
	auditRecentTS := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339Nano)
	opOldTS := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)
	opRecentTS := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)

	insertAudit := func(id, ts string) {
		t.Helper()
		if err := st.InsertAudit(ctx, domain.AuditEvent{ID: id, TS: ts, Action: "test", Decision: "allow"}); err != nil {
			t.Fatal(err)
		}
	}
	insertAudit("audit_cfg_old", auditOldTS)
	insertAudit("audit_cfg_recent", auditRecentTS)

	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_cfg_old", CreatedAt: opOldTS}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_cfg_recent", CreatedAt: opRecentTS}); err != nil {
		t.Fatal(err)
	}
	insertFeedback := func(id, searchID, ts string) {
		t.Helper()
		rows := []domain.SearchFeedback{{
			ID: id, SearchID: searchID, KnowledgeID: "k1", Verdict: "adopted", TaskOutcome: "success",
			CreatedAt: ts, UpdatedAt: ts,
		}}
		if err := st.ReplaceSearchFeedback(ctx, searchID, rows); err != nil {
			t.Fatal(err)
		}
	}
	insertFeedback("sf_cfg_old", "srch_cfg_old", opOldTS)
	insertFeedback("sf_cfg_recent", "srch_cfg_recent", opRecentTS)
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_cfg_old", SessionID: "s", TurnID: "1", CreatedAt: opOldTS}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_cfg_recent", SessionID: "s", TurnID: "2", CreatedAt: opRecentTS}); err != nil {
		t.Fatal(err)
	}

	n, err := s.RunRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("audit rows archived = %d, want 1 (20d old under configured 10d window)", n)
	}

	events, err := st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	auditIDs := map[string]bool{}
	var cleanupDetail string
	for _, e := range events {
		auditIDs[e.ID] = true
		if e.Action == "retention_cleanup" {
			cleanupDetail = e.Detail
		}
	}
	if auditIDs["audit_cfg_old"] {
		t.Fatal("audit_cfg_old was not pruned under the configured 10d window")
	}
	if !auditIDs["audit_cfg_recent"] {
		t.Fatal("audit_cfg_recent should survive the 10d window")
	}
	matches, err := filepath.Glob(filepath.Join(s.Cfg.DataDir, "audit-archive", "*.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("audit archives = %d, want 1", len(matches))
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "audit_cfg_old") {
		t.Fatalf("archive missing old audit row: %s", raw)
	}
	if strings.Contains(string(raw), "audit_cfg_recent") {
		t.Fatal("archive unexpectedly contains recent audit row")
	}

	if _, err := st.GetSearchEvent(ctx, "srch_cfg_old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("10d old search event still present under 5d window: %v", err)
	}
	if _, err := st.GetSearchEvent(ctx, "srch_cfg_recent"); err != nil {
		t.Fatalf("recent search event missing: %v", err)
	}
	assertRetentionRowExists(t, st, "search_feedback", "sf_cfg_old", false)
	assertRetentionRowExists(t, st, "search_feedback", "sf_cfg_recent", true)
	assertRetentionRowExists(t, st, "wiki_hint_event", "hint_cfg_old", false)
	assertRetentionRowExists(t, st, "wiki_hint_event", "hint_cfg_recent", true)

	for _, want := range []string{
		"audit_retention_days=10", "log_retention_days=5", "audit_deleted=1",
		"search_feedback_deleted=1", "search_event_deleted=1", "wiki_hint_event_deleted=1",
	} {
		if !strings.Contains(cleanupDetail, want) {
			t.Fatalf("retention audit detail = %q, missing %q", cleanupDetail, want)
		}
	}

	// Raising both windows takes effect on the next run: rows between the old
	// and new windows must now survive, while a 50d row is archived under the
	// raised 40d window without overwriting the first run's archive.
	ops.AuditRetentionDays = 40
	ops.LogRetentionDays = 20
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}
	insertAudit("audit_cfg_50d", now.Add(-50*24*time.Hour).Format(time.RFC3339Nano))
	insertAudit("audit_cfg_15d", now.Add(-15*24*time.Hour).Format(time.RFC3339Nano))
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_cfg_8d", CreatedAt: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	n, err = s.RunRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("audit rows archived after raising windows = %d, want 1 (50d old under 40d window)", n)
	}
	matches, err = filepath.Glob(filepath.Join(s.Cfg.DataDir, "audit-archive", "*.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("audit archives after second run = %d, want 2 (archive files must not collide)", len(matches))
	}
	archived := ""
	for _, match := range matches {
		raw, err := os.ReadFile(match)
		if err != nil {
			t.Fatal(err)
		}
		archived += string(raw)
	}
	for _, want := range []string{"audit_cfg_old", "audit_cfg_50d"} {
		if !strings.Contains(archived, want) {
			t.Fatalf("archives missing %q: %s", want, archived)
		}
	}
	if strings.Contains(archived, "audit_cfg_15d") {
		t.Fatal("15d audit row was archived under the raised 40d window")
	}
	events, err = st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	auditIDs = map[string]bool{}
	for _, e := range events {
		auditIDs[e.ID] = true
	}
	if !auditIDs["audit_cfg_15d"] {
		t.Fatal("15d audit row should survive the raised 40d window")
	}
	if auditIDs["audit_cfg_50d"] {
		t.Fatal("50d audit row was not pruned under the raised 40d window")
	}
	if _, err := st.GetSearchEvent(ctx, "srch_cfg_8d"); err != nil {
		t.Fatalf("8d search event should survive the raised 20d window: %v", err)
	}
}

func TestRunRetentionPreservesLineageAndMetadata(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	ops := DefaultOperationsConfig()
	ops.AuditRetentionDays = 1
	ops.LogRetentionDays = 1
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := now.Add(-5 * 24 * time.Hour).Format(time.RFC3339Nano)

	// Knowledge lineage: knowledge + knowledge_version + chunk + evidence.
	k := domain.Knowledge{ID: "k_lineage", NodeID: "k_lineage", Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: old, UpdatedAt: old}
	ch := domain.KnowledgeChunk{ID: "k_lineage_c", KnowledgeID: "k_lineage", Content: "content", ContentHash: "h", ACLPolicyID: acl}
	ev := domain.Evidence{ID: "k_lineage_ev", KnowledgeID: "k_lineage", EvidenceType: "manual", RefPath: "p", Quote: "q"}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "admin"); err != nil {
		t.Fatal(err)
	}
	// Turn-conclusion metadata/digest (raw content is only cleared by distillation).
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "tc_lineage", SessionID: "s", TurnSeq: 1, ConclusionDigest: "digest", Content: "raw content", ContentHash: "h", Status: "distilled", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}
	// Activation traces keep their fixed 7-day TTL: this one is older than the 1d
	// log window but still inside the trace TTL and must not be pruned here.
	if err := st.InsertActivationTrace(ctx, domain.ActivationTrace{ID: "trace_lineage", TraceID: "tr", Query: "q", CreatedAt: now.Add(-3 * 24 * time.Hour).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	// Control: old operational telemetry is still cleaned under the 1d window.
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_lineage_old", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.RunRetention(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := st.GetKnowledge(ctx, "k_lineage"); err != nil {
		t.Fatalf("knowledge row removed by retention: %v", err)
	}
	if chunks, err := st.GetKnowledgeChunks(ctx, "k_lineage"); err != nil || len(chunks) != 1 {
		t.Fatalf("chunks after retention = %d, err=%v, want 1", len(chunks), err)
	}
	if evidence, err := st.GetEvidenceForKnowledge(ctx, "k_lineage"); err != nil || len(evidence) != 1 {
		t.Fatalf("evidence after retention = %d, err=%v, want 1", len(evidence), err)
	}
	var versions int
	if err := st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM knowledge_version WHERE knowledge_id = ?", "k_lineage").Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 1 {
		t.Fatalf("knowledge_version rows after retention = %d, want 1", versions)
	}
	tc, err := st.GetTurnConclusionBySessionSeq(ctx, "s", 1)
	if err != nil {
		t.Fatalf("turn_conclusion removed by retention: %v", err)
	}
	if tc.ConclusionDigest != "digest" || tc.Content != "raw content" || tc.Status != "distilled" {
		t.Fatalf("turn_conclusion metadata changed by retention: %+v", tc)
	}
	traces, err := st.ListActivationTraces(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundTrace := false
	for _, tr := range traces {
		if tr.ID == "trace_lineage" {
			foundTrace = true
		}
	}
	if !foundTrace {
		t.Fatal("activation_trace was pruned by RunRetention despite its fixed 7-day TTL")
	}
	if _, err := st.GetSearchEvent(ctx, "srch_lineage_old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old search event should be cleaned under the 1d window: %v", err)
	}
}
