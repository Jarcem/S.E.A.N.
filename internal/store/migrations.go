package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Jarcem/SEAN/internal/activation"
	"github.com/Jarcem/SEAN/internal/domain"
)

// hasColumn reports whether a table already has the given column.
func (s *Store) hasColumn(ctx context.Context, table, column string) (bool, error) {
	if s.Backend == "postgres" {
		var n int
		err := s.queryRow(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = ? AND column_name = ?", table, column).Scan(&n)
		return n > 0, err
	}
	rows, err := s.query(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ensureColumn adds a missing column to an existing table. CREATE TABLE IF NOT
// EXISTS cannot evolve an already-created table, so older SQLite databases
// need an explicit ALTER TABLE for columns added after their creation.
func (s *Store) ensureColumn(ctx context.Context, table, column, definition string) error {
	ok, err := s.hasColumn(ctx, table, column)
	if err != nil {
		return fmt.Errorf("inspect %s.%s: %w", table, column, err)
	}
	if ok {
		return nil
	}
	if _, err := s.exec(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+definition); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// applyDataMigrations applies additive migrations to databases created by
// earlier builds. New databases get the same columns from schema.sql, so these
// checks are idempotent no-ops for fresh installations.
func (s *Store) applyDataMigrations(ctx context.Context) error {
	columns := []struct {
		table string
		name  string
		def   string
	}{
		{"knowledge", "owner", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "source_session_id", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "observation_until", "TEXT"},
		// R-03 governance facts: persisted authority, structured claims and
		// conflict/supersession state. Legacy rows default to unknown/empty/none.
		{"knowledge", "authority_level", "INTEGER NOT NULL DEFAULT 0"},
		{"knowledge", "authority_reason", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "claim_key", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "claim_value", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "conflict_state", "TEXT NOT NULL DEFAULT 'none'"},
		{"knowledge", "superseded_by", "TEXT NOT NULL DEFAULT ''"},
		{"activation_config", "trace_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"activation_trace", "path", "TEXT NOT NULL DEFAULT '[]'"},
		{"activation_trace", "duration_ms", "INTEGER NOT NULL DEFAULT 0"},
		{"activation_trace", "weight_version", "INTEGER NOT NULL DEFAULT 0"},
		{"search_event", "experiment_id", "TEXT NOT NULL DEFAULT ''"},
		{"search_event", "experiment_arm", "TEXT NOT NULL DEFAULT ''"},
		{"search_event", "assignment_source", "TEXT NOT NULL DEFAULT ''"},
		{"search_event", "hint_id", "TEXT NOT NULL DEFAULT ''"},
		{"search_event", "contract_version", "TEXT NOT NULL DEFAULT ''"},
		{"search_event", "entry_source", "TEXT NOT NULL DEFAULT ''"},
		{"distillation_task", "attempt", "INTEGER NOT NULL DEFAULT 0"},
		{"turn_conclusion", "acl_policy_id", "TEXT NOT NULL DEFAULT ''"},
		{"distillation_task", "acl_policy_id", "TEXT NOT NULL DEFAULT ''"},
		{"evidence", "source_document_id", "TEXT NOT NULL DEFAULT ''"},
		{"evidence", "content_hash", "TEXT NOT NULL DEFAULT ''"},
		{"evidence", "verification", "TEXT NOT NULL DEFAULT ''"},
		{"evidence", "verified_at", "TEXT NOT NULL DEFAULT ''"},
		// Wiki-M complete patch model. Legacy wiki_draft rows default to an
		// Update patch with no evidence/confidence recorded.
		{"wiki_draft", "patch_type", "TEXT NOT NULL DEFAULT 'Update'"},
		{"wiki_draft", "evidence_ids", "TEXT NOT NULL DEFAULT '[]'"},
		{"wiki_draft", "confidence", "REAL NOT NULL DEFAULT 0"},
		{"wiki_draft", "target", "TEXT NOT NULL DEFAULT ''"},
		{"wiki_draft", "merge_targets", "TEXT NOT NULL DEFAULT '[]'"},
		{"wiki_draft", "decision_ticket_id", "TEXT NOT NULL DEFAULT ''"},
		{"wiki_draft", "before_knowledge_version", "INTEGER NOT NULL DEFAULT 0"},
		{"wiki_draft", "before_knowledge_status", "TEXT NOT NULL DEFAULT ''"},
		{"wiki_draft", "published_commit", "TEXT NOT NULL DEFAULT ''"},
		{"wiki_draft", "published_version", "INTEGER NOT NULL DEFAULT 0"},
		{"wiki_draft", "created_by", "TEXT NOT NULL DEFAULT ''"},
		// §5.2.5 embedding model/dimension metadata on live chunks and version
		// snapshots. Existing rows default to unknown ('' / 0) and are
		// backfilled by BackfillChunkEmbeddingMeta on first v5 start.
		{"knowledge_chunk", "embedding_model", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge_chunk", "embedding_dim", "INTEGER NOT NULL DEFAULT 0"},
		{"knowledge_version_chunk", "embedding_model", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge_version_chunk", "embedding_dim", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range columns {
		if err := s.ensureColumn(ctx, c.table, c.name, c.def); err != nil {
			return err
		}
	}
	if err := s.applySessionACLBackfill(ctx); err != nil {
		return err
	}
	if err := s.applyActivationDefaultsMigration(ctx); err != nil {
		return err
	}
	return nil
}

// applySessionACLBackfill records the owning ACL policy on legacy turn and
// distillation rows that predate the acl_policy_id columns. Distillation task
// ACLs are taken from their API key; turn ACLs are taken from the matching
// distillation task, but only when every matching task with a recorded ACL
// agrees (ambiguous legacy data is left unresolved). Rows whose owner cannot be
// established are left as an empty ACL; the store and service treat an empty
// ACL as unowned and reject any cross-ACL or legacy reuse instead of merging
// content.
//
// The migration is additive and idempotent: it only touches rows whose
// acl_policy_id is still empty. It never rebuilds tables or alters the
// UNIQUE(session_id, turn_seq) constraint.
func (s *Store) applySessionACLBackfill(ctx context.Context) error {
	if _, err := s.exec(ctx, `UPDATE distillation_task
SET acl_policy_id = (SELECT a.acl_policy_id FROM api_key a WHERE a.id = distillation_task.api_key_id)
WHERE acl_policy_id = ''
  AND api_key_id <> ''
  AND EXISTS (SELECT 1 FROM api_key a WHERE a.id = distillation_task.api_key_id AND a.acl_policy_id <> '')`); err != nil {
		return fmt.Errorf("backfill distillation_task acl_policy_id: %w", err)
	}
	if _, err := s.exec(ctx, `UPDATE turn_conclusion
SET acl_policy_id = (
  SELECT MAX(t.acl_policy_id) FROM distillation_task t
  WHERE t.session_id = turn_conclusion.session_id
    AND t.turn_seq = turn_conclusion.turn_seq
    AND t.acl_policy_id <> ''
)
WHERE acl_policy_id = ''
  AND (
    SELECT COUNT(DISTINCT t.acl_policy_id) FROM distillation_task t
    WHERE t.session_id = turn_conclusion.session_id
      AND t.turn_seq = turn_conclusion.turn_seq
      AND t.acl_policy_id <> ''
  ) = 1`); err != nil {
		return fmt.Errorf("backfill turn_conclusion acl_policy_id: %w", err)
	}
	return nil
}

// applyActivationDefaultsMigration lowers the shipped activation threshold from
// the pre-R-01 default tau_a=0.6 to 0.35 for rows that were never manually
// edited (version = 1 and the exact old default tuple). It is idempotent via
// the activation_defaults_version setting; custom scopes are left untouched.
func (s *Store) applyActivationDefaultsMigration(ctx context.Context) error {
	const key = "activation_defaults_version"
	v, ok, err := s.GetSetting(ctx, key)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	if ok && v == "2" {
		return nil
	}
	rows, err := s.query(ctx, "SELECT scope_type,scope_id FROM activation_config WHERE alpha = ? AND max_hops = ? AND activation_threshold = ? AND edge_weight_scale = ? AND version = 1", 0.6, 4, 0.6, 0.4)
	if err != nil {
		return fmt.Errorf("select legacy activation configs: %w", err)
	}
	type scope struct{ t, id string }
	var scopes []scope
	for rows.Next() {
		var sc scope
		if err := rows.Scan(&sc.t, &sc.id); err != nil {
			rows.Close()
			return err
		}
		scopes = append(scopes, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, sc := range scopes {
		if _, err := s.exec(ctx, "UPDATE activation_config SET activation_threshold = ?, version = version + 1, updated_by = 'system:migration', updated_at = ? WHERE scope_type = ? AND scope_id = ? AND version = 1", activation.DefaultThreshold, domain.Now(), sc.t, sc.id); err != nil {
			return fmt.Errorf("migrate activation config %s:%s: %w", sc.t, sc.id, err)
		}
		_ = s.InsertAudit(ctx, domain.AuditEvent{Actor: "system:migration", ActorType: "system", Action: "config_change", ResourceType: "activation_config", ResourceID: sc.t + ":" + sc.id, Decision: "allow", Detail: "migration: activation_threshold 0.6 -> 0.35 (single-hop reachability)"})
	}
	return s.SetSetting(ctx, key, "2")
}
