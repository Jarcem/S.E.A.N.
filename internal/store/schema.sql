CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS acl_policy (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS api_key (
  id TEXT PRIMARY KEY,
  key_hash TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  owner TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL DEFAULT 'rd-agent',
  acl_policy_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  scopes TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL,
  expires_at TEXT,
  last_used_at TEXT
);

CREATE TABLE IF NOT EXISTS role_binding (
  id TEXT PRIMARY KEY,
  subject TEXT NOT NULL,
  role TEXT NOT NULL,
  acl_policy_id TEXT NOT NULL,
  UNIQUE(subject, role, acl_policy_id)
);

CREATE TABLE IF NOT EXISTS source_document (
  id TEXT PRIMARY KEY,
  original_filename TEXT NOT NULL,
  source_url TEXT NOT NULL DEFAULT '',
  source_type TEXT NOT NULL DEFAULT 'upload',
  content_hash TEXT NOT NULL,
  mime_type TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0,
  raw_file_ref TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  acl_policy_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS source_import_job (
  id TEXT PRIMARY KEY,
  source_document_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued',
  attempt INTEGER NOT NULL DEFAULT 0,
  error_message TEXT NOT NULL DEFAULT '',
  triggered_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  started_at TEXT,
  finished_at TEXT
);

CREATE TABLE IF NOT EXISTS knowledge (
  id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  post_id TEXT NOT NULL DEFAULT '',
  acl_policy_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'provisional',
  confidence REAL NOT NULL DEFAULT 0.5,
  source_type TEXT NOT NULL DEFAULT 'rag',
  source_document_id TEXT NOT NULL DEFAULT '',
  valid_from TEXT,
  valid_to TEXT,
  version INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  owner TEXT NOT NULL DEFAULT '',
  source_session_id TEXT NOT NULL DEFAULT '',
  observation_until TEXT,
  authority_level INTEGER NOT NULL DEFAULT 0,
  authority_reason TEXT NOT NULL DEFAULT '',
  claim_key TEXT NOT NULL DEFAULT '',
  claim_value TEXT NOT NULL DEFAULT '',
  conflict_state TEXT NOT NULL DEFAULT 'none',
  superseded_by TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS knowledge_version (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'published',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  UNIQUE(knowledge_id, version)
);

CREATE TABLE IF NOT EXISTS knowledge_chunk (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  chunk_index INTEGER NOT NULL,
  content TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  embedding BLOB,
  acl_policy_id TEXT NOT NULL,
  page_no INTEGER NOT NULL DEFAULT 0,
  source_doc_id TEXT NOT NULL DEFAULT '',
  embedding_model TEXT NOT NULL DEFAULT '',
  embedding_dim INTEGER NOT NULL DEFAULT 0
);

-- Immutable per-version chunk snapshots (R-04). One row per chunk captured
-- when its knowledge_version is written, so rolling back to a version can
-- restore every chunk (content/hash/embedding/page/source) without re-reading
-- the live chunk rows. chunk_id is the original chunk id so evidence links
-- survive a rollback. The snapshot ACL is recorded for audit while restored
-- chunks keep the current knowledge ACL (ACL ownership is not versioned).
CREATE TABLE IF NOT EXISTS knowledge_version_chunk (
  knowledge_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  chunk_id TEXT NOT NULL,
  chunk_index INTEGER NOT NULL,
  content TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  embedding BLOB,
  acl_policy_id TEXT NOT NULL DEFAULT '',
  page_no INTEGER NOT NULL DEFAULT 0,
  source_doc_id TEXT NOT NULL DEFAULT '',
  embedding_model TEXT NOT NULL DEFAULT '',
  embedding_dim INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (knowledge_id, version, chunk_index)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_version_chunk_version ON knowledge_version_chunk(knowledge_id, version);

-- Index reconciliation state (§5.2.1). One row per knowledge item tracks
-- whether the derived vector index matches the authoritative SQL chunks.
-- A missing row means "unknown / not yet indexed". dirty=1 means the item must
-- be reconciled, dirty=0 means it matches indexed_fingerprint. revision is
-- incremented on every invalidation so an in-flight index write can only clear
-- dirty via compare-and-swap when no edit landed meanwhile.
CREATE TABLE IF NOT EXISTS knowledge_index_state (
  knowledge_id TEXT PRIMARY KEY,
  dirty INTEGER NOT NULL DEFAULT 1,
  revision INTEGER NOT NULL DEFAULT 1,
  indexed_fingerprint TEXT NOT NULL DEFAULT '',
  embedding_model TEXT NOT NULL DEFAULT '',
  embedding_dim INTEGER NOT NULL DEFAULT 0,
  indexed_at TEXT,
  last_error TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  next_retry_at TEXT,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS evidence (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  chunk_id TEXT NOT NULL DEFAULT '',
  evidence_type TEXT NOT NULL DEFAULT 'doc',
  ref_path TEXT NOT NULL DEFAULT '',
  page_no INTEGER NOT NULL DEFAULT 0,
  quote TEXT NOT NULL DEFAULT '',
  source_document_id TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL DEFAULT '',
  verification TEXT NOT NULL DEFAULT '',
  verified_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS turn_conclusion (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  turn_seq INTEGER NOT NULL,
  conclusion_digest TEXT NOT NULL,
  content TEXT NOT NULL DEFAULT '',
  content_ref TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  post_id TEXT NOT NULL DEFAULT '',
  tool_call_summary TEXT NOT NULL DEFAULT '',
  artifact_refs TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'submitted',
  created_at TEXT NOT NULL,
  acl_policy_id TEXT NOT NULL DEFAULT '',
  UNIQUE(session_id, turn_seq)
);

-- One row per platform turn reported through POST /api/agent/turn. It is the
-- denominator for wiki_hint_turn_coverage: a hint is only "covering" a turn
-- when the platform hook also reported that turn. Unique(session_id, turn_id)
-- makes hook retries idempotent.
CREATE TABLE IF NOT EXISTS agent_turn (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  UNIQUE(session_id, turn_id)
);
CREATE INDEX IF NOT EXISTS idx_agent_turn_created ON agent_turn(created_at);
CREATE INDEX IF NOT EXISTS idx_agent_turn_session ON agent_turn(session_id, created_at);

CREATE TABLE IF NOT EXISTS session_state (
  session_id TEXT PRIMARY KEY,
  last_distilled_turn INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS distillation_task (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  turn_seq INTEGER NOT NULL,
  api_key_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  attempt INTEGER NOT NULL DEFAULT 0,
  error_message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  acl_policy_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS activation_node (
  node_id TEXT PRIMARY KEY,
  node_type TEXT NOT NULL DEFAULT 'knowledge',
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS activation_edge (
  id TEXT PRIMARY KEY,
  src_id TEXT NOT NULL,
  dst_id TEXT NOT NULL,
  edge_type TEXT NOT NULL DEFAULT 'explicit_link',
  weight REAL NOT NULL DEFAULT 0.8,
  source TEXT NOT NULL DEFAULT 'explicit',
  updated_at TEXT NOT NULL,
  UNIQUE(src_id, dst_id, edge_type)
);

CREATE TABLE IF NOT EXISTS activation_config (
  scope_type TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  alpha REAL NOT NULL DEFAULT 0.6,
  max_hops INTEGER NOT NULL DEFAULT 4,
  activation_threshold REAL NOT NULL DEFAULT 0.6,
  edge_weight_scale REAL NOT NULL DEFAULT 0.4,
  self_reinforcement_guard INTEGER NOT NULL DEFAULT 1,
  trace_enabled INTEGER NOT NULL DEFAULT 0,
  params TEXT NOT NULL DEFAULT '{}',
  version INTEGER NOT NULL DEFAULT 1,
  updated_by TEXT NOT NULL DEFAULT 'system',
  updated_at TEXT NOT NULL,
  PRIMARY KEY(scope_type, scope_id)
);

CREATE TABLE IF NOT EXISTS audit_log (
  id TEXT PRIMARY KEY,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  actor_type TEXT NOT NULL DEFAULT 'system',
  action TEXT NOT NULL,
  resource_type TEXT NOT NULL DEFAULT '',
  resource_id TEXT NOT NULL DEFAULT '',
  acl_policy_id TEXT NOT NULL DEFAULT '',
  decision TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_source_document_hash ON source_document(content_hash);
CREATE INDEX IF NOT EXISTS idx_import_job_source ON source_import_job(source_document_id, created_at);
CREATE INDEX IF NOT EXISTS idx_knowledge_acl_status ON knowledge(acl_policy_id, status);
CREATE INDEX IF NOT EXISTS idx_knowledge_project_domain ON knowledge(project_id, knowledge_domain);
CREATE TABLE IF NOT EXISTS wiki_change_event (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'update',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  consumed_at TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wiki_change_pending ON wiki_change_event(consumed_at, created_at);
CREATE TABLE IF NOT EXISTS wiki_draft (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  node_id TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL DEFAULT '',
  base_commit TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft',
  run_id TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  patch_type TEXT NOT NULL DEFAULT 'Update',
  evidence_ids TEXT NOT NULL DEFAULT '[]',
  confidence REAL NOT NULL DEFAULT 0,
  target TEXT NOT NULL DEFAULT '',
  merge_targets TEXT NOT NULL DEFAULT '[]',
  decision_ticket_id TEXT NOT NULL DEFAULT '',
  before_knowledge_version INTEGER NOT NULL DEFAULT 0,
  before_knowledge_status TEXT NOT NULL DEFAULT '',
  published_commit TEXT NOT NULL DEFAULT '',
  published_version INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wiki_draft_status ON wiki_draft(status, created_at);
CREATE TABLE IF NOT EXISTS knowledge_classification (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT 'default',
  confidence REAL NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  changed_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_classification_knowledge ON knowledge_classification(knowledge_id, created_at);
CREATE TABLE IF NOT EXISTS knowledge_conflict (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  other_knowledge_id TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  conflict_type TEXT NOT NULL DEFAULT 'contradiction',
  detected_by TEXT NOT NULL DEFAULT 'rule',
  status TEXT NOT NULL DEFAULT 'open',
  resolution TEXT NOT NULL DEFAULT '',
  decision_ticket_id TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  resolved_by TEXT NOT NULL DEFAULT '',
  resolved_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_conflict_knowledge ON knowledge_conflict(knowledge_id, status);
CREATE TABLE IF NOT EXISTS decision_ticket (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'quality_gate',
  reason TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  decided_at TEXT,
  decided_by TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_knowledge_chunk_knowledge ON knowledge_chunk(knowledge_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_version_chunk_version ON knowledge_version_chunk(knowledge_id, version);
CREATE INDEX IF NOT EXISTS idx_knowledge_index_dirty ON knowledge_index_state(dirty, next_retry_at);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_log(ts);
CREATE TABLE IF NOT EXISTS activation_trace (
  id TEXT PRIMARY KEY,
  trace_id TEXT NOT NULL,
  query TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  seed_ids TEXT NOT NULL DEFAULT '[]',
  lit_ids TEXT NOT NULL DEFAULT '[]',
  params TEXT NOT NULL DEFAULT '{}',
  path TEXT NOT NULL DEFAULT '[]',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  weight_version INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS activation_cooccurrence (
  src_id TEXT NOT NULL,
  dst_id TEXT NOT NULL,
  pending INTEGER NOT NULL DEFAULT 0,
  last_seen_at TEXT NOT NULL,
  PRIMARY KEY(src_id, dst_id)
);

CREATE TABLE IF NOT EXISTS schema_migrations (
  version TEXT PRIMARY KEY,
  applied_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_activation_edge_src ON activation_edge(src_id);

CREATE TABLE IF NOT EXISTS search_event (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL DEFAULT '',
  api_key_id TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  experiment_id TEXT NOT NULL DEFAULT '',
  experiment_arm TEXT NOT NULL DEFAULT '',
  assignment_source TEXT NOT NULL DEFAULT '',
  hint_id TEXT NOT NULL DEFAULT '',
  contract_version TEXT NOT NULL DEFAULT '',
  entry_source TEXT NOT NULL DEFAULT '',
  activation_enabled INTEGER NOT NULL DEFAULT 0,
  result_count INTEGER NOT NULL DEFAULT 0,
  activation_only_count INTEGER NOT NULL DEFAULT 0,
  results TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_search_event_created ON search_event(created_at);
CREATE INDEX IF NOT EXISTS idx_search_event_api_key ON search_event(api_key_id);
CREATE INDEX IF NOT EXISTS idx_search_event_experiment ON search_event(experiment_id, experiment_arm, created_at);
CREATE INDEX IF NOT EXISTS idx_search_event_hint ON search_event(hint_id);

CREATE TABLE IF NOT EXISTS search_feedback (
  id TEXT PRIMARY KEY,
  search_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  verdict TEXT NOT NULL,
  task_outcome TEXT NOT NULL DEFAULT 'unknown',
  activation_only INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(search_id, knowledge_id)
);

CREATE INDEX IF NOT EXISTS idx_search_feedback_search ON search_feedback(search_id);
CREATE INDEX IF NOT EXISTS idx_search_feedback_created ON search_feedback(created_at);

-- Human error-citation reviews for adopted search_feedback items (R-02).
-- arm and activation_only are derived server-side at submission time (from
-- search_event.activation_enabled and search_feedback.activation_only) and are
-- never supplied by the caller. The natural key allows multiple reviewers per
-- item and makes a reviewer's re-submission an update.
CREATE TABLE IF NOT EXISTS error_citation_review (
  id TEXT PRIMARY KEY,
  search_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  activation_only INTEGER NOT NULL DEFAULT 0,
  arm TEXT NOT NULL DEFAULT 'off',
  reviewer TEXT NOT NULL,
  verdict TEXT NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  reviewed_at TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(search_id, knowledge_id, reviewer)
);
CREATE INDEX IF NOT EXISTS idx_error_citation_review_search ON error_citation_review(search_id);
CREATE INDEX IF NOT EXISTS idx_error_citation_review_reviewed ON error_citation_review(reviewed_at);

CREATE TABLE IF NOT EXISTS wiki_summary_card (
  knowledge_id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  confidence REAL NOT NULL DEFAULT 0.5,
  status TEXT NOT NULL DEFAULT 'active',
  updated_at TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_wiki_summary_card_scope ON wiki_summary_card(project_id, knowledge_domain);
CREATE INDEX IF NOT EXISTS idx_wiki_summary_card_active ON wiki_summary_card(active, updated_at);

CREATE TABLE IF NOT EXISTS wiki_hint_event (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  query TEXT NOT NULL DEFAULT '',
  hints TEXT NOT NULL DEFAULT '[]',
  hint_count INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_wiki_hint_event_session_turn ON wiki_hint_event(session_id, turn_id);
CREATE INDEX IF NOT EXISTS idx_wiki_hint_event_created ON wiki_hint_event(created_at);

-- Persisted cumulative counters shown on the admin runtime monitor (schema v6).
-- Only the whitelisted monitor counters are stored here. /metrics labeled
-- counters and histograms remain in-process. updated_at is RFC3339 (UTC).
CREATE TABLE IF NOT EXISTS metric_counter (
  name       TEXT PRIMARY KEY,
  value      BIGINT NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
