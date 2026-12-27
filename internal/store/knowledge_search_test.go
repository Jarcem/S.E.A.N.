package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestListSearchableChunksFiltersExpired(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := domain.Now()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	save := func(id string, validTo *string) {
		k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", ACLPolicyID: "acl", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: "acl"}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	save("k1", nil)
	save("k2", &past)

	rows, err := st.ListSearchableChunks(ctx, []string{"acl"}, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Knowledge.ID != "k1" {
		t.Fatalf("expired knowledge should be filtered out: got %d rows", len(rows))
	}
}

func TestListSearchableChunksFiltersPostAndInvalidValidity(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := domain.Now()
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"
	save := func(id, post string, validTo *string) {
		k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", PostID: post, ACLPolicyID: "acl", Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: now, UpdatedAt: now}
		ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: "acl"}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	save("post_one", "post-one", nil)
	save("post_two", "post-two", nil)
	save("post_one_future", "post-one", &future)
	save("post_one_invalid", "post-one", &badTime)

	rows, err := st.ListSearchableChunks(ctx, []string{"acl"}, "", "", "post-one")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.Knowledge.ID] = true
	}
	if len(got) != 2 || !got["post_one"] || !got["post_one_future"] {
		t.Fatalf("post-one rows = %v, want post_one and post_one_future only", got)
	}

	all, err := st.ListSearchableChunks(ctx, []string{"acl"}, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	allGot := map[string]bool{}
	for _, r := range all {
		allGot[r.Knowledge.ID] = true
	}
	if len(allGot) != 3 || !allGot["post_one"] || !allGot["post_two"] || !allGot["post_one_future"] {
		t.Fatalf("unfiltered rows = %v, want all valid rows (invalid valid_to excluded)", allGot)
	}
}
