package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestDeleteKnowledgeByID(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := domain.Now()
	k := domain.Knowledge{ID: "k_del", NodeID: "k_del", Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl", Status: "active", Confidence: 0.8, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "ch_del", KnowledgeID: "k_del", Content: "hello", ContentHash: "h", ACLPolicyID: "acl"}
	ev := domain.Evidence{ID: "ev_del", KnowledgeID: "k_del", EvidenceType: "manual", RefPath: "p", Quote: "q"}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteKnowledgeByID(ctx, "k_del"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetKnowledge(ctx, "k_del"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("knowledge still present after delete: %v", err)
	}
	if chunks, _ := st.GetKnowledgeChunks(ctx, "k_del"); len(chunks) != 0 {
		t.Fatalf("chunks remain: %d", len(chunks))
	}
}

func TestDeleteAuditBeforeAndClearContent(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	old := time.Now().UTC().Add(-200 * 24 * time.Hour).Format(time.RFC3339)
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_old", TS: old, Action: "test", Decision: "allow"})
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_new", TS: domain.Now(), Action: "test", Decision: "allow"})
	n, err := st.DeleteAuditBefore(ctx, time.Now().UTC().Add(-90*24*time.Hour).Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("deleted = %d, want 1", n)
	}

	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "turn_clear", SessionID: "s", TurnSeq: 1, ConclusionDigest: "digest", Content: "raw content", ContentHash: "h", Status: "distilled", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearTurnConclusionContent(ctx, "turn_clear"); err != nil {
		t.Fatal(err)
	}
	tc, err := st.GetTurnConclusionBySessionSeq(ctx, "s", 1)
	if err != nil {
		t.Fatal(err)
	}
	if tc.Content != "" || tc.ContentRef != "" {
		t.Fatalf("content not cleared: %q %q", tc.Content, tc.ContentRef)
	}
}
