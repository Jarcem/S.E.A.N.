package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

// TestMigrateAddsWikiPatchColumnsToLegacySQLite simulates a wiki_draft table
// created before the complete patch model existed. Migrate must add every new
// column idempotently and leave legacy rows readable as Update drafts.
func TestMigrateAddsWikiPatchColumnsToLegacySQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-wiki.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := `CREATE TABLE wiki_draft (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  node_id TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL DEFAULT '',
  base_commit TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft',
  run_id TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);`
	if _, err := raw.Exec(legacyDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO wiki_draft(id,knowledge_id,node_id,content,base_commit,status,run_id,reason,created_at,updated_at) VALUES('wd_legacy','k_legacy','k_legacy','# t\n\nlegacy body\n','','draft','','legacy','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path, ConfigSeed: 1, EmbeddingDim: 32}
	for i := 0; i < 2; i++ {
		st, err := Open(ctx, cfg)
		if err != nil {
			t.Fatalf("open legacy wiki db (pass %d): %v", i, err)
		}
		for _, col := range []string{"patch_type", "evidence_ids", "confidence", "target", "merge_targets", "decision_ticket_id", "before_knowledge_version", "before_knowledge_status", "published_commit", "published_version", "created_by"} {
			ok, herr := st.hasColumn(ctx, "wiki_draft", col)
			if herr != nil || !ok {
				t.Fatalf("pass %d: wiki_draft.%s missing after migration: ok=%v err=%v", i, col, ok, herr)
			}
		}
		d, gerr := st.GetWikiDraft(ctx, "wd_legacy")
		if gerr != nil {
			t.Fatalf("pass %d: get legacy draft: %v", i, gerr)
		}
		if d.Content != `# t\n\nlegacy body\n` || d.Status != "draft" || d.PatchType != "Update" || d.EvidenceIDs != "[]" || d.MergeTargets != "[]" {
			t.Fatalf("pass %d: legacy draft defaults wrong: %+v", i, d)
		}
		if d.Confidence != 0 || d.PatchType != "Update" || d.BeforeKnowledgeVersion != 0 {
			t.Fatalf("pass %d: migrated legacy draft should keep empty confidence/evidence semantics: %+v", i, d)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
