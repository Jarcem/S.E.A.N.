package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean-test.db")}
	s, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStoreAPIKeyAndAudit(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, err := s.EnsureDefaultACL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := domain.APIKey{ID: domain.NewID("key"), KeyHash: "fp:phc", Name: "test", Role: "admin", ACLPolicyID: acl.ID, Status: "active", Scopes: []string{"*"}, CreatedAt: domain.Now()}
	if err := s.InsertAPIKey(ctx, k); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAPIKey(ctx, k.ID)
	if err != nil || got.Name != "test" || len(got.Scopes) != 1 {
		t.Fatalf("get key: %+v %v", got, err)
	}
	keys, err := s.FindAPIKeysByFingerprint(ctx, "fp")
	if err != nil || len(keys) != 1 {
		t.Fatalf("find by fp: %v %v", keys, err)
	}
	ok, err := s.RevokeAPIKey(ctx, k.ID)
	if err != nil || !ok {
		t.Fatalf("revoke: %v %v", ok, err)
	}
	if err := s.InsertAudit(ctx, domain.AuditEvent{Actor: "key:" + k.ID, ActorType: "api_key", Action: "test"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListAudit(ctx, 10, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("audit: %v %v", events, err)
	}
}

func TestStoreKnowledgeAndSearchRows(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	acl, _ := s.EnsureDefaultACL(ctx)
	now := domain.Now()
	k := domain.Knowledge{ID: domain.NewID("k"), NodeID: domain.NewID("node"), Title: "T", Summary: "about vectors", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: acl.ID, Status: "active", Confidence: 0.9, SourceType: "rag", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := []domain.KnowledgeChunk{{ID: domain.NewID("chunk"), KnowledgeID: k.ID, ChunkIndex: 0, Content: "hello world", ContentHash: "h", Embedding: []float32{1, 0}, ACLPolicyID: acl.ID}}
	ev := []domain.Evidence{{ID: domain.NewID("ev"), KnowledgeID: k.ID, ChunkID: ch[0].ID, EvidenceType: "doc", Quote: "hello"}}
	if err := s.SaveKnowledgeBundle(ctx, k, ch, ev, "key:x"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetKnowledge(ctx, k.ID)
	if err != nil || got.Title != "T" {
		t.Fatalf("get knowledge: %v %v", got, err)
	}
	rows, err := s.ListSearchableChunks(ctx, []string{acl.ID}, "", "", "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("search rows: %v %v", rows, err)
	}
	if rows[0].Chunk.Embedding[0] != 1 {
		t.Fatalf("embedding roundtrip failed: %v", rows[0].Chunk.Embedding)
	}
	if other, err := s.ListSearchableChunks(ctx, []string{"other-acl"}, "", "", ""); err != nil || len(other) != 0 {
		t.Fatalf("ACL filter leaked rows: %v %v", other, err)
	}
}

func TestPostgresDDLRewrite(t *testing.T) {
	pg := rewriteDDL("postgres", schemaSQL)
	if strings.Contains(pg, "BLOB") {
		t.Fatal("postgres DDL must not contain BLOB")
	}
	if !strings.Contains(pg, "BYTEA") {
		t.Fatal("postgres DDL must rewrite BLOB to BYTEA")
	}
	sqlite := rewriteDDL("sqlite", schemaSQL)
	if !strings.Contains(sqlite, "BLOB") {
		t.Fatal("sqlite DDL must keep BLOB")
	}
}

func TestTurnConclusionIdempotencyAndConflict(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	tc := domain.TurnConclusion{ID: domain.NewID("turn"), SessionID: "sess", TurnSeq: 1, ConclusionDigest: "d", Content: "c", ContentHash: "h1", ACLPolicyID: "acl-a", ArtifactRefs: []string{"a"}, Status: "submitted", CreatedAt: domain.Now()}
	got, created, err := s.InsertTurnConclusionIfAbsent(ctx, tc)
	if err != nil || !created || got.ID != tc.ID {
		t.Fatalf("insert: %v %v %v", got, created, err)
	}
	dup, created, err := s.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: domain.NewID("turn"), SessionID: "sess", TurnSeq: 1, ContentHash: "h1", ACLPolicyID: "acl-a", Status: "submitted", CreatedAt: domain.Now()})
	if err != nil || created || dup.ID != tc.ID {
		t.Fatalf("dup: %v %v %v", dup, created, err)
	}
	_, _, err = s.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: domain.NewID("turn"), SessionID: "sess", TurnSeq: 1, ContentHash: "h2", ACLPolicyID: "acl-a", Status: "submitted", CreatedAt: domain.Now()})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
}
