package store

import (
	"context"
	"os"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// TestPostgresBackend is an opt-in integration test that runs against a real
// PostgreSQL instance when POSTGRES_DSN is set (used by PG CI).
func TestPostgresBackend(t *testing.T) {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_DSN not set")
	}
	cfg := config.Config{DBBackend: "postgres", PostgresDSN: dsn, ConfigSeed: 1, EmbeddingDim: 32, SQLitePath: ":memory:"}
	st, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{ID: "k_pg", NodeID: "k_pg", Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "k_pg_c", KnowledgeID: "k_pg", Content: "s", ContentHash: "h", ACLPolicyID: "acl"}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetKnowledge(ctx, "k_pg")
	if err != nil || got.Title != "t" {
		t.Fatalf("postgres roundtrip failed: %+v %v", got, err)
	}
}
