<p align="center">
  <strong>English</strong> &middot;
  <a href="README.zh-CN.md"><strong>简体中文</strong></a>
</p>

<p align="center">
  <a href="#quickstart"><strong>Quickstart</strong></a> &middot;
  <a href="#intent"><strong>Intent</strong></a> &middot;
  <a href="#architecture"><strong>Architecture</strong></a> &middot;
  <a href="#admin-console"><strong>Admin console</strong></a> &middot;
  <a href="#attach-agents-mcp"><strong>MCP Agents</strong></a> &middot;
  <a href="#http-api"><strong>HTTP API</strong></a> &middot;
  <a href="#roadmap"><strong>Development Progress</strong></a> &middot;
  <a href="#contributing"><strong>Contributing Rules</strong></a> &middot;
  <a href="https://github.com/Jarcem/S.E.A.N."><strong>GitHub</strong></a>
</p>

<p align="center"><strong>v1.0.2</strong> · <a href="RELEASE_NOTES_v1.0.2.md">Release notes</a> · <a href="CHANGELOG.md">Changelog</a> · <a href="https://github.com/Jarcem/S.E.A.N./releases/tag/v1.0.2">Download</a></p>

<br/>

# SEAN — Spiking Emergence Associative Network

An open-source shared-memory service for agents: each turn's conclusion can become evidence-backed, permission-scoped, versioned knowledge that another agent can find again.

**Agents live everywhere. Memory lives in one place.**

SEAN is a Go HTTP/MCP service plus a local Python worker. One agent can submit a conclusion or a knowledge candidate; SEAN distills it, runs an automatic quality gate, publishes accepted knowledge to a Git-backed LLM-Wiki, and serves it to every other authorized agent through MCP. **Docling** parses source documents into evidence-bearing chunks, **LanceDB** runs hybrid vector + full-text retrieval, and an **SNN-inspired activation layer** spreads activation through weighted associations so related knowledge can surface even when the wording differs.

It looks like a knowledge base. Underneath: server-side ACL prefiltering, per-turn distillation, evidence-gated publishing, versioned LLM-Wiki history, observation windows, a publish circuit breaker, retrieval-index reconciliation and an append-only audit trail.

**Any agent joins. Anything worth remembering converges.**

<a id="intent"></a>

## Our intent

**Turn each agent turn's conclusion into organizational memory that the next agent can reuse.**

SEAN is not about looking up documents. It is about memory that is kept, trusted and gets better with use:

1. **Remember** — every turn's conclusion is distilled into evidence-backed knowledge with scope and expiry, without manual curation.
2. **Trust** — permission-first retrieval, checkable evidence, a quality gate, conflict resolution, semantic dedupe, low-confidence down-weighting, versioning and audit.
3. **Improve** — adoption and rejection feedback feed measurement; SNN associative recall is a hypothesis until validated; periodic LLM-Wiki maintenance and taxonomy replanning keep memory fresh.

v1.0.1 turns this intent into a **governed, measurable, self-maintaining memory lifecycle**:

`turn conclusion → distillation → quality gate → conflict / dedupe / expiry governance → publish → retrieval (SNN associative recall) → adoption feedback → periodic maintenance / taxonomy replanning → reuse`

**What SEAN is not**: not a chatbot, not document management, not raw-session replay; it does not auto-inject raw sessions, knowledge bodies or citable evidence (Wiki-Hint may inject non-citable Wiki summary hints — on by default, off-able), bypass permissions or replace business systems.

**Not proven yet**: stage gates G0–G4 are not passed and SNN-V is not validated. A software release is not evidence of business value — see Known boundaries.

<br/>

|        | Step                  | Example                                                                                                                         |
| ------ | --------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| **01** | Create an Agent Key   | In the admin console's **API Key** tab: role `rd-agent`, an ACL policy, and scopes such as `search` / `propose`. The plaintext key is shown once. |
| **02** | Connect the agent     | Point any MCP client at `http://<host>:8000/mcp` (Streamable HTTP), or run `sean.exe -stdio` as a local stdio server. |
| **03** | Search and propose    | Call `search_knowledge` or `propose_knowledge`; agents can also post `POST /api/events/turn-concluded`. Quality gate → publish → another agent retrieves. |

<br/>

<div align="center">
<table>
  <tr>
    <td align="center"><strong>Stack</strong></td>
    <td align="center"><sub>Go 1.27</sub></td>
    <td align="center"><sub>Docling</sub></td>
    <td align="center"><sub>LanceDB</sub></td>
    <td align="center"><sub>SQLite / PostgreSQL</sub></td>
    <td align="center"><sub>Git LLM-Wiki</sub></td>
    <td align="center"><sub>MCP</sub></td>
  </tr>
</table>

<em>If it can speak MCP, it can share memory.</em>

</div>

<br/>

## Recent updates

> Only the latest three update records are kept here; the full history is in [CHANGELOG.md](CHANGELOG.md).

### 2026-12-27 · M1.1 residual closure: evidence chain, unified LLM budgets, dynamic role bindings and complete Wiki-M Patches (Unreleased)

- **Evidence authenticity chain + multi-page structure edges** — `evidence` gains `source_document_id`, `content_hash`, `verification` and `verified_at`. Proposal and distillation evidence is verified server-side against an internal chunk/source document (Docling chunks; verification still works after the raw source blob is deleted) or a persisted `session:<sid>#turn-N` turn digest: `verified_chunk` / `verified_source` / `verified_digest`, with tampered/cross-ACL/missing internal references marked `mismatch` and external-only claims `self_attested`. The quality gate requires at least one verified evidence chain; self-attested or mismatched evidence stays `provisional`, and self-reported `confidence` cannot bypass verification. Multi-page Docling documents produce one knowledge item per page (single-page/embedded imports keep legacy behaviour); adjacent pages now materialize `structure` edges at 0.6 and re-imports clean stale edges.
- **R-08 unified LLM budget/breaker + R-11 fail-safe** — every LLM call (distillation, conflict resolution, Wiki-M, taxonomy) goes through one accounting gateway; `daily_token_limit` charges all calls (failures/retries via returned usage or estimates; cache hits cost 0 provider tokens); new `daily_llm_call_limit`, `project_daily_token_limits`, `domain_daily_token_limits` and optional in-process cache `LLM_CACHE_TTL_SECONDS`; monitor exposes attempts/failures/retries/estimated/cache/by_purpose. The session breaker now covers `propose_knowledge` (optional `session_id`) and observation promotion (`SourceSessionID`), holding over-limit/open-breaker candidates `provisional` with review tickets. R-11: without `session_id` the guard fails safe to active knowledge only and marks `self_reinforcement=degraded` (JSON + `X-SEAN-Self-Reinforcement` header); own-session unverified knowledge is excluded from results and activation.
- **Dynamic role_binding runtime** — startup loads `role_binding` rows as Casbin g rules and takes effect immediately; `POST/GET/DELETE /api/admin/role-bindings` manage bindings (with `PATCH /api/admin/api-keys/{id}` and legacy `update_api_key=true` for key role/ACL updates); a principal combines its base role and bindings in its own ACL, while extra bound ACLs apply only the binding role (base role never leaks); binding changes revoke affected sessions and write audits.
- **Wiki-M complete Patch types and impact analysis** — `wiki_draft` gains patch type, evidence, confidence, merge targets and before/after versions; `Create/Update/Link/Correct/Conflict/Expire/Merge` Patches are implemented with a strict LLM JSON contract plus deterministic fallbacks, evidence/high-risk/secret/confidence gates, stale optimistic locking, index-failure compensation, Merge supersede + redirect, Expire de-indexing and rollback. Impact analysis covers explicit links, shared source documents, same-domain versions, conflicts/tickets and Wiki internal links/backlinks; new `/api/admin/wiki/impact`, `/patches/generate`, `/drafts/{id}/approve|reject|rollback` and `/patches/{id}/rollback`.
- **SNN-V / AUC residual engineering** — `search_event` adds `hint_id`, `contract_version` and `entry_source`; exact hint→search→adoption attribution with a 30-minute same-session fallback only when no exact link exists; experiment report validates `assignment_source` randomization, out-of-scope events and the ≥14-day duration; SNN relatedness weight is wired into taxonomy with a `sean_snn_relatedness_score` metric; maintenance automatically prunes legacy over-cap explicit links; `/api/agent/search`, `/recall` and `/wiki-hint` enforce per-IP rate limits (120 / 120 / 240 per minute, `429 E4291`); the 2026-12-22 usage baseline artifact and eval data notes are checked in; eval latency prefers server `server_elapsed_ms`.
- **SNN relatedness default weight** — `snn_relatedness_weight` now defaults to `0.37` (previously `0`); already-saved taxonomy configs keep their stored value, while new/unset configs use 0.37. Taxonomy continues to use weighted relatedness as an additional feature with raw/weight/version audit records and the `sean_snn_relatedness_score` metric. Real labeled offline calibration/validation is still recommended in the pilot.
- **GitHub Release update check** — runs immediately at startup and then at the configured interval (default hourly, `60` minutes) against the GitHub Release latest API (`https://api.github.com/repos/Jarcem/S.E.A.N./releases/latest`), comparing the release tag against the current application version. Results are persisted and exposed in `GET /api/admin/monitor` under `update` and in the monitor service-status card; a newly available version writes an `update_available` audit event and log line. It is read-only: SEAN never downloads or installs an update. Failed checks persist the error while preserving the last successful release metadata; `-stdio` does not run the check. The admin **Configuration → Update check** form edits `enabled`, `interval_minutes`, `release_api_url` and a write-only `token` (`GET/POST /api/config/update-check`; saving is audited and triggers an immediate background check when enabled); `SEAN_UPDATE_CHECK_ENABLED` / `SEAN_UPDATE_CHECK_INTERVAL` / `SEAN_UPDATE_CHECK_URL` / `SEAN_UPDATE_CHECK_TOKEN` remain defaults/fallbacks.
- **Web UI configuration coverage** — the admin console now also exposes: SNN feedback learning (all `activation_feedback` fields), online A/B experiment config (experiment ID, enabled, ratio, scope, times), update-check config, dynamic role bindings on the API Key tab (list/create/delete), and `llm_cache_ttl_seconds` in the MVP form; previously added token/scope budgets, call limits, breakers, Wiki-Hint, R-09 gap policy, relatedness weight and Wiki-M risk policy already have UI forms.
- **Still external / unvalidated** — the real R-07 evalset, human `error_citation_rate` review, ≥2-week online randomized A/B, two-week AUC experiment and real ≥2-platform selftest evidence have not run; SNN-V value and AUC usage targets remain unvalidated; `snn_relatedness_weight` defaults to 0.37 as configured but still needs real labeled validation; budget counters are not strictly atomic across multiple instances; HTTP propose still writes only to the key's own ACL; backup-restore and PostgreSQL end-to-end evidence remain deferred.

### 2026-12-27 · SNN-V and AUC: graph learning, evaluation and usage loop (Unreleased)

- **SNN-V3 feedback→Hebbian** — new `GET/POST /api/config/activation-feedback` (default `enabled=false`; 30-day window, initial 0.2 / step 0.1 / cap 0.9, negative coefficient 0.5, 30-day per-session dedupe, 2–10 adopted items per search). When enabled, activation maintenance idempotently recomputes symmetric `feedback_cooccur` edges from the current `search_feedback` state (success=1.0, partial=0.5; `adopted×rejected` pairs count toward `C_neg`; negative signals only lower feedback edges and never touch explicit edges), deletes feedback edges with no remaining evidence with audits, and merges `implicit_cooccur` / `feedback_cooccur` for the same pair by taking the larger weight while keeping explicit edges independent.
- **SNN-V2 edge supply and graph health** — new manual link API (`POST/GET /api/admin/knowledge/{id}/links`, `DELETE …/links/{target}`): admin publish permission, same ACL only, symmetric `manual` explicit edges, per-node manual / total explicit neighbor caps and audits. Imports add `structure` edges for same-source-document / adjacent-page knowledge (the current importer emits one knowledge item per document, so structure edges need multi-knowledge documents to materialize). `GET/POST /api/admin/activation/graph-health` reports edge/node counts, isolated nodes, degree distribution, feedback edge share, explicit-neighbor cap violations and an A/B precheck (`activation_only_exposure_rate ≥50%` required for `ready`).
- **SNN-V4 evaluation and A/B** — new `cmd/sean-eval`: `run` reads `evalset.jsonl`, runs paired on/off searches per case and writes `calls.jsonl` / `report.md` / `summary.json` / `protocol.json`, computing gold_hit, gold_recall, `incremental_gold_hit` (paired bootstrap 95% CI + McNemar), activation-only hit/precision/exposure and latency P50/P95; `review-report` turns human review JSONL into `error_citation_rate` with Wilson 95% CIs. New `GET /api/admin/experiments/report` returns per-arm adoption, feedback coverage, `incremental_adoption_lift` (session-cluster bootstrap CI) and sample sufficiency; added `sean_activation_propagation_duration_ms` and `sean_search_feedback_total{verdict,activation_only}` metrics.
- **AUC-3 HTTP entrypoints** — new `POST /api/agent/search` (same service path, permission, ACL, `search_event` and result fields as MCP `search_knowledge`; honors `X-SEAN-Session-Id`), `POST /api/agent/recall` (opt-in prefetch, never auto-injected), `POST /api/agent/selftest` (read-only capability check; writes no events and leaks no key) and `POST /api/agent/turn` (hook turn reporting for the Wiki-Hint coverage denominator); `POST /api/agent/wiki-hint` also honors the session header.
- **AUC-4 usage and Wiki-Hint metrics** — `monitor.usage` reports `search_task_coverage`, `search_calls_per_turn`, `feedback_coverage_rate` and `session_id_coverage` (empty denominators are `null`, not 0), excludes `smoke-*` / `selftest*` / `eval-*` sessions explicitly and exposes denominators; persistent `wiki_hint_turn_coverage`, `hint_exposure_count`, `hint_to_search_rate`, `hint_to_adoption_rate` and `knowledge_utilization_rate` are added. The admin monitor gains an AUC usage + Wiki-Hint card showing `—` for empty values; `agent_turn` is added to the schema and migration table list.
- **AUC-2 contract and adapters** — `SEAN_AGENT_USAGE.md` / `GET /api/agent/guide` document the HTTP entrypoints and Wiki-Hint (non-citable, not counted in `search_task_coverage`); `integrations/agent-adapters/` provides Codex `AGENTS.md`, Claude Code `CLAUDE.md`, a DSH turn-start Wiki-Hint / turn-report / turn-end reminder hook, a generic HTTP client and the `check_contract.sh` selftest script.
- **Not yet validated / boundaries** — the real R-07 evalset, human `error_citation_rate` review, the ≥2-week online randomized A/B and the two-week AUC experiment have not run; this round delivers tools, contract and metric plumbing and does not claim proven SNN value or usage lift. `search_event` does not yet record `hint_id`, so hint→search/adoption attribution is a same-session time-window approximation (labelled in UI/docs); structure edges are limited by the current one-knowledge-per-document importer and do not materialize yet.

### 2026-12-27 · M1.1 closure: retention, budgets, session breaker and gap wait (Unreleased)

- **R-08 budgets** — `MVPConfig` now accepts an optional daily token limit (`daily_token_limit`, default `0` = unlimited) and optional per-project / per-knowledge-domain daily distillation limits (`project_daily_distill_limits`, `domain_daily_distill_limits`, default empty). The distillation quota check enforces global count, global token and matching scope limits; successful reusable LLM completions charge count, tokens and any configured scope counters. Unmatched scopes fall back to the global limits only. Monitor and `GET /api/config/mvp` expose the new limits and per-scope usage.
- **R-08 session auto-publish breaker** — the distillation auto-publish path now enforces a persisted per-session circuit breaker over a rolling window of bad outcomes (open conflict, conflict rejection, detector error, duplicate hit). Defaults are `auto_publish_breaker_enabled=true`, `auto_publish_breaker_threshold=3`, `auto_publish_breaker_window_minutes=60` and `auto_publish_breaker_cooldown_minutes=60`; clean candidates neither count nor reset the window. While a session's breaker is open, candidates that would otherwise auto-publish (`active`/`observed`) are held `provisional` with a review ticket and `auto_publish_breaker_hold` audit, never indexed/published/Wiki; opening writes `auto_publish_breaker_open` plus an `alert` audit and best-effort webhook, idempotently. Cooldown expiry resumes publishing, stale events are pruned, state is stored in the existing settings JSON per session (no schema change), and the monitor exposes breaker config plus open/tracked sessions. Legacy stored configs and older API payloads default the new fields safely.
- **R-09 gap wait** — `gap_policy=wait` defers a distillation task via a scheduler soft retry when turns between the watermark and the highest recorded turn are missing. The claim is released (task/scheduler attempts and the watermark are untouched) and the per-session lease is not held while waiting; the wait start is persisted so `gap_wait_timeout_sec` survives retries/restarts. If the gap fills, the turns merge normally; after the timeout the task proceeds with the existing skip path and `turn_seq_gap` audits. `gap_policy=wait` is now the default; `gap_policy=skip` remains explicitly selectable and keeps the immediate skip-and-audit path. Stored configs keep their saved value.
- **R-05 / R-12 retention and expiry review** — the periodic retention job reads `OperationsConfig`: audit rows follow `audit_retention_days` (archive then delete), operational event logs (`search_feedback`, `search_event`, `wiki_hint_event`) follow `log_retention_days` in one transaction, and `expiry_review_days` opens idempotent `expiry_review` tickets for knowledge nearing expiry. See [Data retention](#data-retention).
- **Admin UI** — MVP configuration exposes the token limit, project/domain limit JSON fields and session-breaker enabled/threshold/window/cooldown fields with client-side validation; the monitor budget card shows token and per-scope usage, and the quality-gate card shows session-breaker status.

## SEAN is for you if

- ✅ You run **multiple agent tools or terminals** and conclusions vanish when each session ends
- ✅ You want **one permissioned memory** shared by Claude Code, Codex, DeepSeek Harness and other MCP clients
- ✅ You need **evidence**: the page, sheet, cell or segment behind a conclusion, not just an answer
- ✅ You need **central ACL, role, scope and audit control** instead of handing every agent broad credentials
- ✅ You want agents to **auto-publish knowledge** — but only behind a quality gate, observation window and circuit breaker
- ✅ You want **related knowledge to surface** even when a query does not match its wording
- ✅ You prefer **one self-hosted service** with embedded stores over a pile of external infrastructure

<br/>

## Features

<table>
<tr>
<td align="center" width="33%">
<h3>🔌 MCP and HTTP memory interface</h3>
One Streamable HTTP endpoint at <code>/mcp</code>, a local <code>-stdio</code> mode, and plain-HTTP agent endpoints <code>POST /api/agent/search</code> / <code>recall</code> / <code>selftest</code> / <code>wiki-hint</code>. <code>search_knowledge</code> and <code>propose_knowledge</code> are live; M2 tools are declared and return <code>E3001</code>.
</td>
<td align="center" width="33%">
<h3>📄 Docling ingestion with evidence</h3>
PDF, Office, image and audio sources are parsed into chunked text with page / sheet / segment locators. Evidence references travel with every piece of knowledge.
</td>
<td align="center" width="33%">
<h3>🔎 LanceDB hybrid retrieval</h3>
Vector and full-text scores are combined with configurable weights; SNN activation can join the fusion. ACL filtering happens before candidates are returned.
</td>
</tr>
<tr>
<td align="center">
<h3>🕸️ SNN activation layer</h3>
Seed → weighted propagation → per-hop decay → threshold → fusion over a 60s-TTL hot cache. Hebbian learning uses <code>implicit_cooccur</code> edges (Δ=0.05, cap 0.9, unused edges ×0.8 over 30 days) plus optional <code>feedback_cooccur</code> learning recomputed idempotently from adoption/rejection feedback, manual links and same-source structure edges, with graph health and an A/B precheck. Optional <code>trace_enabled</code> records the propagation path for 7 days; per-scope settings, or switch it off to fall back to plain hybrid retrieval.
</td>
<td align="center">
<h3>🧵 Turn-conclusion pipeline</h3>
<code>POST /api/events/turn-concluded</code> is idempotent by session, turn and content hash; a merge window collapses adjacent turns before LLM or deterministic distillation. A DSH host plugin (<code>integrations/dsh-turn-hook</code>) can post each completed turn automatically.
</td>
<td align="center">
<h3>🛡️ Automatic quality gate</h3>
Checks required fields, owner, evidence authenticity chain, confidence, secrets, high-risk topics and expiry. Evidence must be verifiable against an internal chunk/source document (Docling chunks) or a turn digest; self-attested or mismatched evidence goes to review. Uncertain candidates become decision tickets; failing auto-publish trips a circuit breaker and the per-session breaker.
</td>
</tr>
<tr>
<td align="center">
<h3>📚 Git-backed LLM-Wiki</h3>
Published knowledge is stored as versioned nodes in a bare Git repository. History and current content are first-class operations, not afterthoughts (rollback is available via API and the admin UI). Wiki-M supports Create/Update/Link/Correct/Conflict/Expire/Merge Patches, drafts/human takeover, optimistic locking and impact analysis.
</td>
<td align="center">
<h3>⏳ Observation window &amp; lifecycle</h3>
<code>provisional → observed → active</code> with scheduled promotion after the observation window. Expiry is evaluated by the gate; corrections keep version history.
</td>
<td align="center">
<h3>🔐 Identity, ACL &amp; audit</h3>
Argon2id-hashed API keys with one-time plaintext, Casbin roles and scopes, ACL policies, dynamic `role_binding` runtime, HttpOnly admin sessions, server-side prefiltering and an append-only audit trail.
</td>
</tr>
<tr>
<td align="center">
<h3>🖥️ Embedded admin console</h3>
No build step, no CDN: a fluid full-width layout with a 12-column runtime monitor dashboard (service/provider strip, KPIs, knowledge and queues, SNN, gate, budget, governance, adoption/noise feedback, AUC usage and Wiki-Hint, traces, audit), plus model-provider and storage configuration cards, sources, API keys, ACLs, knowledge, LLM-Wiki content browser, review and the Agent guide — all served from the Go binary.
</td>
<td align="center">
<h3>🔁 Scheduler, reconciliation &amp; metrics</h3>
Persistent jobs with exponential retry and stale-run recovery, lifecycle and workflow state machines, periodic retrieval-index reconciliation, and Prometheus <code>/metrics</code>.
</td>
<td align="center">
<h3>📦 Single-binary, local-first</h3>
HTTP, MCP, admin UI and background jobs live in one Go binary. SQLite and snapshot files work out of the box; PostgreSQL is optional. The worker stays local on loopback.
</td>
</tr>
</table>

<br/>

## Problems SEAN solves

| Without SEAN                                                                                                      | With SEAN                                                                                                          |
| ----------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| ❌ Every new agent session starts from zero; earlier conclusions exist only in old chats.                          | ✅ A turn conclusion is distilled, gated and stored as shared, versioned knowledge.                                |
| ❌ Documents and decisions are scattered; keyword search misses paraphrases.                                       | ✅ Docling chunks feed hybrid vector + full-text retrieval behind one MCP call.                                    |
| ❌ Answers point at a whole document, not at the page or cell that supports them.                                  | ✅ Evidence locators travel with knowledge; candidates without evidence stay provisional.                          |
| ❌ Broad shared credentials mean every agent can read everything.                                                  | ✅ API keys are bound to roles, scopes and ACL policies; filtering happens server-side before results return.        |
| ❌ Auto-publishing fills the wiki with low-quality items and has no undo.                                         | ✅ A quality gate, review tickets, observation window, circuit breaker and failed-publish rollback put brakes on publication. |
| ❌ "Who changed this?" requires digging through logs or guessing.                                                 | ✅ Admin actions, key changes, reviews, publishes and MCP calls leave an append-only audit trail.                   |
| ❌ Retrieval and published knowledge drift apart; a failed import leaves partial index entries behind.             | ✅ Import jobs are atomic, the scheduler retries failures, and periodic reconciliation detects index drift.          |

<br/>

## Why SEAN is different

|                                     |                                                                                                              |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| **Shared knowledge, not shared transcripts.** | SEAN keeps distilled conclusions and evidence, not raw agent conversations. Agents query explicitly; nothing is injected into a prompt automatically. |
| **Evidence or it stays provisional.** | A candidate without a reference or quote fails the quality gate. Evidence is part of the knowledge record, not an optional add-on. |
| **Permissions before retrieval.**    | API key → role + scopes → ACL policy → server-side filter. The vector search never sees resources outside the caller's scope. |
| **Auto-publish with a brake.**       | The default path is agent-driven publication, but the gate, human-review tickets, observation window, circuit breaker and failed-publish rollback are all part of that path. |
| **Observation before commitment.**   | Accepted knowledge can enter an observation window first and be promoted by a scheduled job; expiry is checked before it can be published. |
| **Association beside similarity.**   | Hybrid retrieval fuses vector and BM25 scores with optional SNN activation over a weighted knowledge graph; scope-aware config and traces make the behaviour inspectable. |
| **One memory, many agent tools.**    | MCP over Streamable HTTP or stdio, plus HTTP event/import APIs, all share the same identity, ACL and audit model. |
| **Versioned and reversible.**        | The LLM-Wiki is a Git repository: every publish is a commit; every knowledge item has a version chain and can be rolled back. |
| **Single-binary operations.**        | One Go binary embeds the HTTP API, MCP server, admin console, scheduler and state machines. SQLite works out of the box; PostgreSQL is optional. |
| **Built-in observability.**           | Prometheus <code>/metrics</code>, a live admin monitor, persisted activation traces, audit timeline, readiness details and schema migration tracking. |

<br/>

## Architecture

```
                    ┌────────────────────────────────────────────────────────────┐
                    │                  sean  (single Go binary)                  │
                    │                                                            │
                    │  ┌──────────────┐  ┌──────────────┐  ┌──────────────────┐  │
                    │  │  HTTP API    │  │  MCP server  │  │  Admin console   │  │
                    │  │  /api/*      │  │  /mcp, stdio │  │  /admin/ (embed) │  │
                    │  └──────┬───────┘  └──────┬───────┘  └────────┬─────────┘  │
                    │         └──────────────┬──┴───────────────┬──┘            │
                    │                ┌───────▼────────┐                        │
                    │                │  identity/ACL  │  API key · Casbin     │
                    │                │  + audit       │  scopes · ACL policy  │
                    │                └───────┬────────┘                        │
                    │  ┌────────────┐ ┌──────▼─────┐ ┌───────────┐ ┌──────────┐ │
                    │  │ retrieval  │ │ distillation│ │ quality   │ │ LLM-Wiki │ │
                    │  │ + SNN      │ │ + merge     │ │ gate +    │ │ versions │ │
                    │  │ activation │ │ window      │ │ circuit   │ │ rollback │ │
                    │  └─────┬──────┘ └──────┬──────┘ └─────┬─────┘ └────┬─────┘ │
                    │  ┌─────▼──────┐ ┌──────▼─────┐ ┌───────▼──────┐ ┌──▼─────┐ │
                    │  │ scheduler  │ │ lifecycle  │ │ reconcile    │ │ monitor│ │
                    │  │ retry/queue│ │ state      │ │ index check  │ │ metrics│ │
                    │  └────────────┘ └────────────┘ └──────────────┘ └────────┘ │
                    └───────────────▲──────────────────────────────┬─────────────┘
                                    │ HTTP                          │
                                    │ 127.0.0.1:8765                │ SQLite / PostgreSQL
                    ┌───────────────┴──────────────┐               │ bare Git (LLM-Wiki)
                    │         python worker        │               ▼
                    │  Docling → chunks + locators │  ┌───────────────────────────┐
                    │  LanceDB → vector + fulltext │  │ data dir                  │
                    └──────────────────────────────┘  │ evidence · wiki · lancedb │
                                                      │ snapshots · audit         │
                                                      └───────────────────────────┘
```

Port assignments:

| Component                | Port  | Protocol                                      |
| ------------------------ | ----- | --------------------------------------------- |
| `sean`         | 8000  | HTTP API · MCP `/mcp` · admin console |
| Python worker            | 8765  | HTTP loopback (internal)                      |
| PostgreSQL (optional)    | 5432  | PostgreSQL protocol                           |

### Subsystems

<table>
<tr>
<td width="50%">

**HTTP + MCP gateway** — net/http routes for the admin, agent HTTP (`/api/agent/*`) and MCP APIs; `/mcp` Streamable HTTP endpoint; stdio transport for local clients.

</td>
<td width="50%">

**Identity &amp; access** — API keys (Argon2id), Casbin RBAC, scopes, ACL policies, admin HttpOnly sessions and audit events.

</td>
</tr>
<tr>
<td>

**Ingestion** — multipart upload or URL imports, Docling parsing, chunking, evidence locators and atomic index publication.

</td>
<td>

**Hybrid retrieval** — LanceDB vector + full-text search with fused scores, optional SNN activation and server-side ACL prefiltering.

</td>
</tr>
<tr>
<td>

**SNN activation** — weighted directed graph, seed injection, decay/threshold propagation, per-scope settings, self-reinforcement guard, trace persistence, feedback/manual/structure edge supply with graph health, and three-layer cache (memory + DB adjacency + snapshot).

</td>
<td>

**Distillation &amp; quality gate** — turn-event idempotency, per-session quiet watermark, merge window, daily LLM quota with deterministic fallback, quality checks, review tickets, circuit breaker and failed-publish rollback.

</td>
</tr>
<tr>
<td>

**LLM-Wiki &amp; lifecycle** — bare Git store with publish / read / log (rollback is available via API and the admin UI); `provisional → observed → active` lifecycles, observation-window promotion and knowledge versioning.

</td>
<td>

**Scheduler, lifecycle &amp; reconciliation** — persistent retry executor, lifecycle and workflow state machines, stale-running recovery, retrieval-index reconciliation and promotion jobs.

</td>
</tr>
<tr>
<td>

**Admin console** — embedded HTML/CSS/JS with a fluid full-width layout: 12-column runtime monitor dashboard (service/provider strip, KPIs, distributions, SNN, gate, budget, governance, traces, audit), model-provider and storage configuration cards, sources, API keys, ACLs, knowledge, LLM-Wiki browser, review and the Agent integration guide.

</td>
<td>

**Observability** — Prometheus `/metrics`, `/health` and `/ready`, monitor aggregate API (including AUC usage and Wiki-Hint metrics), activation traces, append-only audit and schema versions; `cmd/sean-eval` offline evaluation and experiment reporting.

</td>
</tr>
</table>

<br/>

## What SEAN is not

|                                |                                                                                             |
| ------------------------------ | ------------------------------------------------------------------------------------------- |
| **Not a chat transcript archive.** | SEAN stores distilled knowledge and evidence, never raw agent sessions; there is no session replay. |
| **Not an agent framework.**    | It does not tell an agent how to reason. It provides memory, retrieval, permissions, publishing and audit around any MCP client. |
| **Not a static RAG demo.**     | Knowledge has an origin, an owner, an ACL, evidence, a confidence, a version and a lifecycle. |
| **Not a workflow suite yet.**  | The FDE engineering-analysis and five delivery workflows, code index, `search_code` and `analyze_change_impact` are M2 work. |
| **Not an automatic prompt injector.** | Agents query SEAN when they need memory; nothing is silently injected into their context. |
| **Not a distributed cluster.** | M1 is one application container with embedded storage and a local Python worker. |
| **Not a code intelligence tool yet.** | No repository index or impact analysis in M1; those MCP tools deliberately return `E3001`. |

<br/>

## Quickstart

Open source, self-hosted, no account required.

### Local

Prerequisites: **Go 1.27.3+**, **Python 3.10+** (3.11 recommended; Docling pulls PyTorch/OpenCV, so allow disk and time), **git** on `PATH`, and an optional PostgreSQL if you do not want the embedded default. SQLite needs no setup.

```powershell
git clone https://github.com/Jarcem/S.E.A.N..git
cd S.E.A.N

# 1) Python worker dependencies (Docling + LanceDB)
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt

# 2) Build the Go binary
go build -trimpath -ldflags "-s -w" -o sean.exe ./cmd/sean

# 3) Run with an isolated data directory
.\.venv\Scripts\Activate.ps1
$env:SEAN_DATA_DIR = "D:\sean-data"
.\sean.exe
```

> Bash equivalent: activate `.venv/bin/activate`, run `go build ... -o sean ./cmd/sean`, then `SEAN_DATA_DIR=./data ./sean`.

The server listens on `:8000` by default. With `SEARCH_BACKEND=lancedb` (the default) it starts the Python worker on `127.0.0.1:8765` automatically, or health-checks an existing worker when `SEAN_WORKER_MODE=external`.

On first start SEAN creates `<SEAN_DATA_DIR>/bootstrap_admin_key.txt` (owner-only) and the data stores:

```text
data/
├─ sean.db              SQLite metadata, knowledge, audit, scheduler
├─ lancedb/             vector + full-text index
├─ wiki/                bare Git LLM-Wiki
├─ sources/            source documents and chunks
└─ bootstrap_admin_key.txt
```

Open <http://127.0.0.1:8000/admin/>, sign in with the bootstrap admin key, and you are in the live monitor. The first start may download Docling models; watch the monitor or `/ready` until the worker reports healthy.

### Run detached on Windows

`scripts/start-sean.ps1` sets the development environment, starts `sean.exe` hidden, records `data/sean.pid`, and waits for `/ready`; `scripts/stop-sean.ps1` stops the server and its embedded worker. `start-sean.cmd` / `stop-sean.cmd` are double-click wrappers.

```powershell
.\scripts\start-sean.ps1
# or
.\scripts\start-sean.cmd
```

If you start SEAN from inside an agent session, launch the script detached so the server survives the agent's exit:

```powershell
$script = (Resolve-Path .\scripts\start-sean.ps1).Path
Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{ CommandLine = 'powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $script + '"' }
```

To start automatically at sign-in, place a shortcut to `scripts\start-sean.cmd` in the Windows Startup folder (`shell:startup`).

### Docker

```bash
docker compose up --build
```

This builds the Go binary and Python worker into one image, exposes port `8000`, and mounts `./data` and `./cache`. The worker stays internal on loopback.

### First five minutes

1. **Admin → ACL policies**: create an ACL policy for the project and knowledge domain you are about to use.
2. **Admin → API Key**: create an agent key with role `rd-agent`, that ACL policy and scopes such as `search`, `read`, `propose` (or `*`). Copy the plaintext key immediately — it is shown once. Do not give agents the bootstrap admin key.
3. **Admin → Sources**: upload a file or register a URL, wait for the import job to reach `ready`.
4. **Connect an agent** over MCP (below).
5. **Use the shared memory**: call `search_knowledge`, submit with `propose_knowledge` or `POST /api/events/turn-concluded`, then follow the item in **Knowledge**, **Review** and **Monitor**.

A full loop from a turn to reuse:

```text
POST /api/events/turn-concluded
  → distill (LLM or deterministic fallback)
  → automatic quality gate
  → provisional / observed → active
  → LLM-Wiki commit + retrieval index update
  → another agent calls search_knowledge and reuses it
```

## Admin console

Open `http://localhost:8000/admin/` and sign in with the bootstrap admin key. The console is a single embedded page with a **fluid, full-width layout**: the left navigation stays sticky while the main area uses the available viewport.

Tabs: **Monitor**, **Agent guide**, **Sources**, **Knowledge**, **LLM-Wiki**, **Review**, **API keys**, **ACL policies**, **Configuration**, **Audit**.

### Runtime monitor

The monitor is a 12-column dashboard refreshed every 15 seconds:

- **Service strip** — state, database / search backend, schema version, worker health, uptime, version, the active embedding / LLM providers, and the GitHub Release update-check result (an available update shows a notice and Release link).
- **Key metrics** — MCP search / propose calls and errors, HTTP requests, knowledge count, open reviews, observation window, imports, scheduler queue, API keys.
- **Knowledge and queues** — knowledge by status / domain / project; import and scheduler job status.
- **SNN activation** — global α, max hops, threshold, edge scale, graph nodes / edges and self-reinforcement guard.
- **Quality gate and budget** — circuit-breaker rate, per-session auto-publish breaker status (open/tracked sessions, thresholds), daily LLM distillation count/token usage and configured per-project/per-domain limits.
- **Governance** — LLM-Wiki node count, open reviews, observation due, API key status, remaining distillations.
- **Adoption and noise** — last-30-day search feedback coverage, adoption rate, activation-only noise rate, rejection rate and task outcomes, with the definitions shown in the card.
- **AUC usage and Wiki-Hint** — last-30-day `search_task_coverage`, `search_calls_per_turn`, `feedback_coverage_rate`, `session_id_coverage`, plus `wiki_hint_turn_coverage`, `hint_exposure_count`, `hint_to_search_rate`, `hint_to_adoption_rate` and `knowledge_utilization_rate`; empty denominators render as `—` and the card notes that a hint is not a search and attribution is approximate.
- **Reconciliation, activation traces, recent audit** — last index reconcile, recent trace metadata (path, duration, weight version), audit timeline.

On wide screens cards span a 12-column grid; below 1220px it falls back to two columns and below 1020px to one.

### Search adoption feedback

Every `search_knowledge` response returns a `search_id` and marks each item with `activation_only`. When the task is done, an agent reports `search_feedback` (MCP tool) or `POST /api/search/feedback` with `task_outcome` plus per-item verdicts `adopted` / `rejected` / `unused`. The monitor **Adoption and noise** card then shows, over the last 30 UTC days:

- **Feedback coverage** = searches with feedback / all searches
- **Adoption rate** = adopted / all returned items in feedback-covered searches
- **Rejection rate** = rejected / all returned items
- **Noise rate** = activation-only items not adopted (rejected + unused) / activation-only items; `—` when there is no activation-only item
- **Task outcomes** = success / partial / failed / unknown, counted per search

`adopted` means the agent explicitly used that knowledge item; `rejected` means it explicitly judged it wrong or irrelevant; `unused` means returned but not used. Items omitted from a feedback payload default to `unused`, and re-submitting feedback for a search replaces the previous verdict set. Searches without feedback are excluded from adoption/noise denominators (they still count in total searches for coverage). These are self-selected observational samples, not a randomized A/B test.

### Configuration cards

- **Model providers** — Embedding / LLM API base, key, model and embedding dimension. Persisted in `model_config`; keys are write-only with masked hints; changes take effect after restart (embedding model/dimension changes also need a re-index).
- **Storage** — business DB backend (SQLite / PostgreSQL), SQLite path, PostgreSQL DSN, search backend (LanceDB / Embedded) and LanceDB path. Persisted in `<SEAN_DATA_DIR>/storage_config.json` and read before the database is opened; changes take effect after restart. Switching the database backend does **not** migrate existing data; changing the search backend or LanceDB path requires a re-index.
- **MVP / activation** — weights, thresholds, windows, daily distillation count, all-LLM token budget, daily LLM call limit, optional per-project/per-domain count and token limits, LLM response cache TTL (`llm_cache_ttl_seconds`), the per-session auto-publish breaker (enabled, bad-event threshold, window, cooldown) and SNN settings; saved changes take effect immediately, are versioned and audited.
- **Knowledge governance (R-03)** — dedupe threshold, conflict similarity, low-confidence settings, LLM conflict resolution and its minimum confidence, expiry review window.
- **Distillation consistency (R-09)** — gap policy (`wait` default with soft-retry deferral; `skip` explicitly selectable for immediate skip-and-audit), wait timeout, per-session lease minutes, maximum distillation retries.
- **Taxonomy replan** — LLM replan switch and min confidence, allow-new flags, human override lock, SNN relatedness switch/weight (`snn_relatedness_weight` defaults to 0.37).
- **Observability and operations (R-12)** — backup interval/keep, operational telemetry retention (`log_retention_days`), audit retention (`audit_retention_days`), alert evaluation interval and webhook; run backup and import/export activation weights. See [Data retention](#data-retention) for the full matrix.
- **Wiki maintenance plans (Wiki-M)** — maintenance interval, merge window, risk policy and plan/draft area.
- **SNN-V learning and graph** — feedback learning config is persisted through `GET/POST /api/config/activation-feedback` (disabled by default); graph health and the A/B precheck are at `GET /api/admin/activation/graph-health`; manual links use the knowledge `links` API.
- **SNN feedback learning (V3)** — the admin form edits enabled, window days, initial weight/cap, positive/negative parameters, min/max adopted and session dedupe days; saves are audited and apply on the next activation maintenance run.
- **Online A/B experiment (SNN-V4)** — the admin form edits experiment ID, enabled, on-arm ratio, salt, scope (global/project/knowledge_domain) and start/end times; saved through `/api/config/experiment`, with the report at `GET /api/admin/experiments/report`.
- **Update check (GitHub Release)** — the admin form edits enabled, interval minutes, Release API URL and a write-only token; saving persists to settings with an audit and triggers an immediate background check when enabled; the result appears in the monitor service-status card and `monitor.update`.
- **Dynamic role bindings** — the API Key tab lists/creates/deletes `role_binding` rows (Key, role, ACL domain or global); changes take effect immediately, revoke affected sessions and write audits.
- **Evidence and provenance** — proposal evidence is verified against chunks, source documents or turn digests and stores its `verification` chain fields; the raw source blob may be deleted while chunks and the evidence chain remain verifiable. Multi-page Docling imports produce per-page knowledge and materialize structure edges; Wiki-M generation/review/rollback use the API rows above.

<br/>

## Attach agents (MCP)

### 1. Create an Agent API Key

In the admin console open **API Key** and create a key:

- role `rd-agent` (never the bootstrap `admin` key),
- an ACL policy that matches the data the agent may see,
- scopes such as `search`, `read`, `propose` — or `*` to rely on the role defaults.

The plaintext key appears exactly once. The same instructions are available in the admin UI under **Agent 接入** (Agent guide).

### A. Streamable HTTP (recommended)

Endpoint: `http://<host>:8000/mcp` — the client must send:

```text
Authorization: Bearer <AGENT_KEY>
Accept: application/json, text/event-stream
```

Claude Code CLI:

```bash
claude mcp add --transport http sean http://127.0.0.1:8000/mcp \
  --header "Authorization: Bearer <AGENT_KEY>"
```

Project `.mcp.json`:

```json
{
  "mcpServers": {
    "sean": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      }
    }
  }
}
```

### B. stdio (local child process)

The MCP client launches `sean.exe -stdio` and talks JSON-RPC over stdio. It does not open an HTTP listener; it shares the same data directory and business database as the service. If the HTTP service is already running, reuse its worker with `SEAN_WORKER_MODE=external`.

```json
{
  "mcpServers": {
    "sean": {
      "command": "D:\\path\\to\\sean.exe",
      "args": ["-stdio"],
      "env": {
        "SEAN_API_KEY": "<AGENT_KEY>",
        "SEAN_DATA_DIR": "D:\\sean-data",
        "SEAN_CACHE_DIR": "D:\\sean-cache",
        "SEAN_PYTHONPATH": "D:\\path\\to\\S.E.A.N\\python",
        "SEAN_WORKER_MODE": "external"
      }
    }
  }
}
```

### C. DeepSeek Harness (DSH)

A configuration-only DSH bundle can mount SEAN through `@deepseek-ai/dsh-mcp-client`:

```yaml
- id: sean-mcp
  name: '@deepseek-ai/dsh-mcp-client'
  config:
    serverName: sean
    transport: streamable-http
    url: http://127.0.0.1:8000/mcp
    headers:
      Authorization: Bearer <AGENT_KEY>
    failOnStartupError: true
```

In DSH the tools appear as `mcp__sean__search_knowledge` and `mcp__sean__propose_knowledge`.

#### Automatic session-end capture

For fully automatic per-session capture, install the DSH host plugin in [`integrations/dsh-turn-hook/`](integrations/dsh-turn-hook/README.md). It listens for `turn/end` and posts each **completed** turn to `POST /api/events/turn-concluded`, so knowledge is captured without the agent having to call `propose_knowledge` itself.

```yaml
- id: sean-turn-hook
  name: '@local/sean-turn-hook'
  config:
    endpoint: http://127.0.0.1:8000
    projectId: general
    knowledgeDomain: general
    apiKeyEnv: SEAN_AGENT_KEY
```

The agent key (role `rd-agent`, `propose` scope + ACL) is read from the environment variable `SEAN_AGENT_KEY` at runtime and is never stored in the patch.

### D. Plain HTTP agents (AUC-3)

Agents that only speak HTTP can call the same semantics as MCP (Bearer auth; `search` scope + ACL):

```bash
curl -X POST "http://127.0.0.1:8000/api/agent/search" \
  -H "Authorization: Bearer <AGENT_KEY>" \
  -H "X-SEAN-Session-Id: sess-001" \
  -H "Content-Type: application/json" \
  -d '{"query":"How do I recover after a failed import?","project_id":"project-alpha","knowledge_domain":"rd-notes","top_k":5}'

# Submit feedback with the returned search_id
curl -X POST "http://127.0.0.1:8000/api/search/feedback" \
  -H "Authorization: Bearer <AGENT_KEY>" -H "Content-Type: application/json" \
  -d '{"search_id":"<search_id>","task_outcome":"success","items":[{"knowledge_id":"<kid>","verdict":"adopted"}]}'

# Read-only selftest (writes no search/feedback events, reveals no key)
curl -X POST "http://127.0.0.1:8000/api/agent/selftest" -H "Authorization: Bearer <AGENT_KEY>"
```

`POST /api/agent/search` returns the same `search_id` / `results` / `activation_only` as `search_knowledge`; `POST /api/agent/recall` is an explicit opt-in prefetch (never auto-injected); `POST /api/agent/wiki-hint` returns only ACL-filtered, non-citable Wiki summary hints (default on, switchable off, writes no `search_event` and does not count toward `search_task_coverage`); `POST /api/agent/turn` lets hooks report turns as the Wiki-Hint coverage denominator. Cross-platform rule files, a DSH turn-start Wiki-Hint / turn-report / turn-end feedback-reminder hook, an HTTP client and `check_contract.sh` live in [`integrations/agent-adapters/`](integrations/agent-adapters/README.md); the single source of the contract is [`SEAN_AGENT_USAGE.md`](SEAN_AGENT_USAGE.md) and `GET /api/agent/guide`.

### MCP tools

| Tool                    | Status | Purpose                                                                                         |
| ----------------------- | ------ | ----------------------------------------------------------------------------------------------- |
| `search_knowledge`      | ✅ M1   | Search authorized shared memory using hybrid retrieval plus optional SNN spreading activation. |
| `propose_knowledge`     | ✅ M1   | Submit a structured knowledge candidate; the server applies the quality gate and review flow.  |
| `search_feedback`       | ✅ M1   | Report adopted / rejected / unused verdicts for the items returned by a `search_knowledge` call. |
| `search_code`           | ⚪ M2   | Code search — deferred; returns `E3001` in the M1 build.                              |
| `analyze_change_impact` | ⚪ M2   | Engineering change-impact analysis — deferred; returns `E3001`.                        |

The four core tools remain `search_knowledge`, `propose_knowledge`, `search_code` and `analyze_change_impact`; `search_feedback` is an additional feedback channel used by the adoption/noise statistics.

`propose_knowledge` now requires verifiable evidence: at least one evidence item must trace to an internally stored chunk/source document (Docling chunks; still verifiable after the raw file is deleted) or to a `session:<sid>#turn-N` turn digest, optionally with `chunk_id`, `source_document_id` and `page_no`. External self-attested `ref_path` + `quote` evidence is still stored, but only enters `provisional` human review and is never auto-published. `search_knowledge` / HTTP search accept an optional `hint_id` (from Wiki-Hint) for exact hint attribution; searches without it are unchanged. When `session_id` is missing, the R-11 guard fails safe to active knowledge only and marks `self_reinforcement=degraded`.

### Turn-conclusion HTTP entry

Agents that speak plain HTTP can post each turn's conclusion directly (Bearer auth, `propose` scope + ACL):

```bash
curl -X POST "http://127.0.0.1:8000/api/events/turn-concluded" \
  -H "Authorization: Bearer <AGENT_KEY>" \
  -H "Content-Type: application/json" \
  -d '{
    "session_id": "sess-001",
    "turn_seq": 3,
    "conclusion_digest": "Import deduplication should use source plus content hash",
    "content": "Failed imports must not publish partial index entries.",
    "project_id": "project-alpha",
    "knowledge_domain": "rd-notes"
  }'
```

The request is idempotent by `session_id + turn_seq + content_hash` and returns `202 Accepted` with an `event_id`. The first accepted submission binds the `session_id` to the submitting Key's ACL; another ACL reusing it gets `409`, so use a distinct `session_id`. Distillation, quality gate, publication and indexing then run asynchronously; watch the job in the admin console.

<br/>

## HTTP API

Admin endpoints (`/api/admin/*`, review decisions, audit, configuration writes) require the admin session cookie (`manage` permission). Agent endpoints accept `Authorization: Bearer <AGENT_KEY>` and enforce Casbin role/scopes + ACL prefiltering.

| Method | Path | Description |
| ------ | ---- | ----------- |
| GET | `/health` | Liveness |
| GET | `/ready` | Readiness: lifecycle, DB, search backend and schema version; returns 503 when not ready |
| GET | `/metrics` | Prometheus metrics |
| POST | `/api/admin/session` | Admin login; sets an HttpOnly session cookie |
| DELETE | `/api/admin/session` | Admin logout |
| GET | `/api/admin/me` | Current admin session |
| GET | `/api/admin/api-keys` | List API keys (metadata only) |
| POST | `/api/admin/api-keys` | Create API key; plaintext returned once |
| POST | `/api/admin/api-keys/{id}/revoke` | Revoke a key and its sessions |
| PATCH | `/api/admin/api-keys/{id}` | Change a key's role, ACL or scopes (admin) |
| GET | `/api/admin/role-bindings` | List dynamic role bindings (`subject`, `role`, `acl_policy_id`) |
| POST | `/api/admin/role-bindings` | Create/update a dynamic role binding (admin; immediate effect, revokes affected sessions) |
| DELETE | `/api/admin/role-bindings/{id}` | Delete a dynamic role binding |
| GET | `/api/admin/acl-policies` | List ACL policies |
| POST | `/api/admin/acl-policies` | Create an ACL policy |
| GET | `/api/sources` | List source documents |
| POST | `/api/sources/import` | Upload files (`multipart files`) or register `source_url` |
| GET | `/api/sources/imports/{id}` | Import job status |
| POST | `/api/sources/{id}/reindex` | Enqueue re-import / re-index |
| GET | `/api/knowledge` | List knowledge visible to the caller |
| GET | `/api/knowledge/{id}` | Knowledge detail with chunks and evidence |
| POST | `/api/knowledge` | Submit a knowledge candidate |
| POST | `/api/knowledge/{id}` | Correct a knowledge item (admin; new version) |
| GET | `/api/config/mvp` | Seeded MVP parameters: weights, thresholds, windows, quota |
| POST | `/api/config/mvp` | Update MVP parameters (admin; versioned + audited) |
| GET | `/api/config/activation` | Activation settings for a scope |
| POST | `/api/config/activation` | Update activation settings for a scope |
| GET | `/api/config/activation-feedback` | SNN-V3 feedback→Hebbian learning config (disabled by default) |
| POST | `/api/config/activation-feedback` | Update feedback learning config (admin; validated + audited) |
| GET | `/api/config/experiment` | SNN-V4 online A/B experiment config |
| POST | `/api/config/experiment` | Update online experiment config (admin; validated + audited) |
| GET | `/api/config/update-check` | Update-check config (`enabled`/`interval_minutes`/`release_api_url`; token write-only) |
| POST | `/api/config/update-check` | Update-check config (admin; validated/audited, triggers background check when enabled) |
| GET | `/api/config/models` | Saved model provider config (API keys masked; active vs pending) |
| POST | `/api/config/models` | Update embedding/LLM provider config (admin; restart required) |
| GET | `/api/config/storage` | Saved storage layout: DB backend, paths, search backend (DSN masked) |
| POST | `/api/config/storage` | Update storage layout (admin; restart required; no data migration) |
| GET | `/api/audit` | Append-only audit log |
| GET | `/api/review/tickets` | Human-review decision tickets |
| POST | `/api/review/tickets/{id}/approve` | Approve a review ticket |
| POST | `/api/review/tickets/{id}/reject` | Reject a review ticket |
| GET | `/api/activation/traces` | Recent SNN activation traces |
| GET/POST | `/api/admin/activation/graph-health` | SNN-V2 graph health, edge/degree stats and A/B precheck |
| POST/GET | `/api/admin/knowledge/{id}/links` | Add / list manual links (same ACL; admin publish permission) |
| DELETE | `/api/admin/knowledge/{id}/links/{target}` | Remove a manual link |
| GET | `/api/admin/monitor` | Aggregated runtime monitoring overview (includes `usage`, `distill_budget` and `update` check status) |
| GET | `/api/admin/experiments/report` | SNN-V4 online experiment A/B report (`experiment_id`, `days`) |
| GET | `/api/admin/wiki` | List current LLM-Wiki nodes with metadata and an excerpt |
| GET | `/api/admin/wiki/{id}` | LLM-Wiki node detail: current or historical content (`?commit=`), version history, linked knowledge/evidence |
| GET/POST | `/api/admin/wiki/impact` | Wiki-M impact analysis (explicit links, shared source docs, same-domain versions, conflicts/tickets, Wiki links/backlinks) |
| POST | `/api/admin/wiki/patches/generate` | Generate a specified/auto-selected Wiki-M Patch (Create/Update/Link/Correct/Conflict/Expire/Merge) |
| GET | `/api/admin/wiki/drafts` | List Wiki drafts / Patches (optional status filter) |
| GET | `/api/admin/wiki/drafts/{id}` | View draft/Patch detail, evidence, before/after versions and status |
| POST | `/api/admin/wiki/drafts/{id}/apply` | Apply a draft (all Patch types) |
| POST | `/api/admin/wiki/drafts/{id}/approve` | Manually approve and apply a draft |
| POST | `/api/admin/wiki/drafts/{id}/reject` | Reject a draft |
| POST | `/api/admin/wiki/drafts/{id}/rollback` | Roll back a published Patch (restores Wiki + knowledge version) |
| POST | `/api/admin/wiki/patches/{id}/rollback` | Same, by Patch ID |
| POST | `/api/events/turn-concluded` | Per-turn conclusion event entry |
| GET | `/api/agent/guide` | SEAN Agent Usage Contract v1 and integration guide |
| POST | `/api/agent/search` | HTTP search (same semantics as MCP `search_knowledge`; `hint_id`/`contract_version`/session header; rate limit 120/min/IP) |
| POST | `/api/agent/recall` | Optional opt-in prefetch (one search, never auto-injected; rate limit 120/min/IP) |
| POST | `/api/agent/selftest` | Read-only capability selftest (writes no events, reveals no key) |
| POST | `/api/agent/wiki-hint` | Non-citable Wiki-Hint summary hints (no `search_event`; rate limit 240/min/IP) |
| POST | `/api/agent/turn` | Platform-hook turn reporting (Wiki-Hint coverage denominator, idempotent) |
| POST | `/api/search/feedback` | Submit `search_feedback` verdicts for a `search_id` (Bearer; search scope) |
| POST | `/mcp` | Streamable HTTP MCP endpoint |
| GET | `/admin/` | Embedded admin console |

Errors use `{"error":{"code":"E...","message":"..."}}`. Common codes: `E4001` validation, `E4011` unauthenticated, `E4031` forbidden, `E4041` not found, `E4091` conflict, `E4291` rate limited, `E3001` M2 capability not enabled, `E5001` internal error, `E5031` not ready / unavailable.

<br/>

## Configuration

Configuration is read from environment variables; `.env.example` lists the common set.

### `sean`

| Variable | Default | Description |
| -------- | ------- | ----------- |
| `SEAN_ADDR` | `:8000` | HTTP listen address |
| `SEAN_DATA_DIR` | `data` | Raw files, SQLite DB, LanceDB, LLM-Wiki, bootstrap key |
| `SEAN_CACHE_DIR` | `<data>/cache` | Cache root; propagated to the worker for Hugging Face, Torch, pip and uv caches |
| `SEAN_LOG_LEVEL` | `info` | Log level |
| `DB_BACKEND` | `sqlite` | Business DB backend: `sqlite` or `postgres` |
| `SQLITE_PATH` | `<data>/sean.db` | SQLite database file |
| `POSTGRES_DSN` | — | PostgreSQL DSN; required when `DB_BACKEND=postgres` |
| `SEARCH_BACKEND` | `lancedb` | `lancedb` is the production path; `embedded` is a dev-only in-process fallback |
| `SEAN_WORKER_MODE` | `embedded` | `embedded` starts the Python worker; `external` only health-checks one |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | Worker host:port |
| `SEAN_PYTHON` | `python` | Python executable used to launch the worker |
| `SEAN_PYTHONPATH` | `python` | Directory containing the `sean_worker` package |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB storage directory |
| `EMBEDDING_DIM` | `64` | Vector dimension; must match the embedding model |
| `EMBEDDING_API_BASE` / `_KEY` / `EMBEDDING_MODEL` | — / — / `sean-hash-64` | OpenAI-compatible embeddings; empty base falls back to the development hash embedder |
| `LLM_API_BASE` / `LLM_API_KEY` / `LLM_MODEL` | — | OpenAI-compatible chat provider for distillation; without it, deterministic extraction is used |
| `LLM_SESSION_ID` | generated | Optional process-wide default for the `x-opencode-session` header; distillation calls override it with `sean-<session_id>` |
| `SEAN_ACTIVATION_MAINTENANCE_INTERVAL` | `1h` | Interval of the Hebbian learning / decay / trace-pruning maintenance job |
| `SEAN_RETENTION_INTERVAL` | `24h` | Interval of the retention job (audit archive/delete and operational telemetry cleanup) |
| `SEAN_EXPIRE_INTERVAL` | `1h` | Interval of the expiry job (expiry-review tickets and transitioning passed `valid_to` items to `expired`) |
| `MVP_CONFIG_SEED` | random | Kept for legacy config compatibility; since v1.0.0 first-run initialization uses fixed defaults and no longer depends on this seed |
| `SEAN_BOOTSTRAP_KEY` | generated | Optional fixed first admin key; otherwise written to `bootstrap_admin_key.txt` |
| `SEAN_SCHEDULER_MAX_ATTEMPTS` | `5` | Maximum attempts per scheduled job |
| `SEAN_SCHEDULER_BASE_BACKOFF` | `1s` | Initial retry backoff |
| `SEAN_SCHEDULER_MAX_BACKOFF` | `1m` | Retry backoff cap |
| `SEAN_SCHEDULER_SCAN_INTERVAL` | `1s` | Job queue scan interval |
| `SEAN_SCHEDULER_STALE_RUNNING_AFTER` | `30s` | Requeue a job that has been `running` longer than this |

The embedding and LLM provider settings are also editable in the admin console (**Configuration → Model providers**) and are persisted in the `model_config` setting, which overrides these environment variables on the next start. API keys are write-only: the console stores them and shows only a masked hint.

**OpenCode Go chat endpoint**: set the LLM base to `https://opencode.ai/inference/go/openai/v1`. OpenCode Go requires an `x-opencode-session` header on chat requests, so SEAN sends a stable session id automatically (the SEAN session for distillation, otherwise a process-scoped id; override the default with `LLM_SESSION_ID`) plus its own `User-Agent`. The generic `https://opencode.ai/inference/openai/v1` endpoint is billed against the OpenCode balance and returns 402 when that balance is empty. Go embedding models use the same Go base URL and do not need the header.

The storage layout (`DB_BACKEND`, `SQLITE_PATH`, `POSTGRES_DSN`, `SEARCH_BACKEND`, `LANCEDB_PATH`) is editable in **Configuration → Storage**. It is persisted in `<SEAN_DATA_DIR>/storage_config.json` (read before the database opens) and overrides these environment variables on the next start. Storage changes require a restart; switching DB backend does **not** migrate existing data, and changing the search backend or LanceDB path requires rebuilding the retrieval index. The PostgreSQL DSN is write-only in the console.

### Data retention

The scheduled `retention` job (`SEAN_RETENTION_INTERVAL`, default `24h`) is the single age-based cleanup pass. It reads the persisted operations config (`/api/config/operations`, admin console **Configuration → Observability and operations**); expiry-review tickets read `expiry_review_days` from the governance config.

| Data | Table(s) | Default | Rule / control |
| ---- | -------- | ------- | -------------- |
| Audit trail | `audit_log` | 90 days | Rows older than `audit_retention_days` are archived to `<SEAN_DATA_DIR>/audit-archive/audit-<UTC timestamp>.ndjson` and then deleted. |
| Operational telemetry | `search_event`, `search_feedback`, `wiki_hint_event` | 30 days | Rows older than `log_retention_days` are deleted; `search_feedback` is deleted before its parent `search_event`, including feedback attached to an expired search. |
| Activation traces | `activation_trace` | 7 days (fixed) | Pruned opportunistically on trace write and by activation maintenance; not controlled by `log_retention_days`. |
| Turn conclusions | `turn_conclusion` | Kept | Digests/metadata stay; raw content is cleared after successful distillation (`ClearTurnConclusionContent`), not by age. |
| Knowledge lineage | `knowledge`, `knowledge_version`, `knowledge_chunk`, `evidence`, wiki history | Until erased | Never deleted by retention; explicit `DeleteKnowledge` (admin erase) removes the item and derived rows. |
| Decision tickets | `decision_ticket` | Until knowledge erase | The expiry job creates one open `expiry_review` ticket per active/provisional item whose `valid_to` is within `expiry_review_days` (default 7; `0` disables); items that already have an open ticket are not duplicated. Items past `valid_to` become `expired`. |
| Backups | `<SEAN_DATA_DIR>/backups` | `backup_keep` snapshots | `backup_interval_hours` / `backup_keep` are handled by the backup job and pruner; retention never touches backup files. |

### Python worker

The Go server launches `python -m sean_worker` in embedded mode and passes `SEAN_DATA_DIR`, `SEAN_WORKER_ADDR`, `EMBEDDING_DIM` and cache directories. The worker reads:

| Variable | Default | Description |
| -------- | ------- | ----------- |
| `SEAN_DATA_DIR` | `data` | Shared data directory (also for evidence files) |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | Listen address for the FastAPI worker |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB directory |
| `EMBEDDING_DIM` | `64` | Vector dimension (must match the Go side) |

`SEARCH_BACKEND=embedded` keeps a pure-Go hash/BM25 path for offline development only. Production uses the Docling/LanceDB worker.

<br/>

## Development

```powershell
go test ./...
go vet ./...
gofmt -l cmd internal                 # should print nothing

.\.venv\Scripts\python.exe python\tests\smoke_test.py
.\.venv\Scripts\python.exe -m pytest python\tests -q
```

CI runs Go formatting, `go vet` and `go test`; the Python worker smoke job runs without the heavy Docling/PyTorch install by using the test fake. Build the image with `docker build -t sean .`.

SNN-V offline evaluation and agent contract self-check:

```bash
go run ./cmd/sean-eval run -base-url http://127.0.0.1:8000 \
  -evalset data/eval/snn-v/evalset.jsonl -out data/eval/snn-v/run-001
go run ./cmd/sean-eval review-report \
  -reviews data/eval/snn-v/reviews/review.jsonl -out data/eval/snn-v/run-001
SEAN_AGENT_KEY=<AGENT_KEY> integrations/agent-adapters/check_contract.sh http://127.0.0.1:8000
```

`sean-eval` only calls `POST /api/agent/search` and writes local artifacts; it does not submit feedback or modify knowledge. The real R-07 evalset, human `error_citation_rate` reviews, the ≥2-week online randomized A/B and the two-week AUC experiment are external data supplied by the pilot environment.

<br/>

## FAQ

**Does SEAN store my raw chat sessions?**
No. It stores distilled conclusions, knowledge candidates and source evidence. Raw agent conversations are not persisted or replayed.

**How is this different from a vector database?**
A vector database returns chunks. SEAN adds identity, ACL prefiltering, evidence, quality gating, lifecycle states, versioned publication and audit around the retrieval step.

**What actually gets auto-published?**
A candidate must pass the automatic quality gate (fields, owner, verifiable evidence chain, confidence, secrets, high-risk topics, expiry). Depending on the observation window, it becomes `observed` first and is promoted to `active` later. Anything uncertain becomes a review ticket instead. Failed auto-publish attempts can trip the global circuit breaker, and repeated conflict/duplicate outcomes in one session can open that session's auto-publish breaker (applied to distillation, `propose_knowledge` and observation promotion when a session is available), holding later publishable candidates as `provisional` for review.

`propose_knowledge` never fabricates evidence: the server verifies caller evidence against an internal chunk/source document or turn digest, and self-attested or mismatched evidence stays `provisional` for review. Caller-supplied `confidence` is capped at the server publish threshold and cannot bypass evidence verification.

**What happens without an LLM or embedding provider?**
Distillation falls back to deterministic extraction, and embeddings fall back to a development hash embedder. This keeps tests and local demos working; configure `LLM_API_BASE` / `EMBEDDING_API_BASE` for semantic quality.

**What does the daily distillation monitor show?**
It shows the daily LLM distillation quota for the UTC day: used, limit (default 160, editable in Configuration) and remaining. Only actual LLM distillation calls consume the quota; when it is exhausted the pipeline falls back to deterministic extraction. While no LLM is configured the counter stays at 0.

**When does distillation run?**
It is event-driven, not periodic. Each `POST /api/events/turn-concluded` (or the DSH turn-end hook) enqueues a distillation job that the scheduler picks up on its 1-second scan. Adjacent turns from the same session within `merge_window_seconds` (default 600s) can be merged into one distillation. `propose_knowledge` bypasses distillation and goes straight to the quality gate.

**Which databases are supported?**
SQLite by default, PostgreSQL optionally. Both use the same portable schema. `SEARCH_BACKEND=lancedb` is the M1 production path; `embedded` is a development fallback.

**Can multiple agents share one memory?**
Yes — that is the point. Give each agent instance a separate API key with the smallest role, scope set and ACL policy it needs. All keys share the same server-side knowledge store and audit trail.

**Why do `search_code` and `analyze_change_impact` return `E3001`?**
They are declared for M2. M1 deliberately ships only the generic memory loop; code index and engineering analysis follow in the next milestone.

<br/>

## Repository layout

```text
S.E.A.N/
├─ cmd/sean/                 entry point: HTTP, MCP, stdio, worker lifecycle
├─ cmd/sean-eval/            SNN-V offline evaluation and human review report CLI
├─ internal/
│  ├─ api/                   HTTP routes, MCP endpoint, monitoring, metrics
│  ├─ auth/                  API keys, Argon2id, Casbin roles/scopes, sessions
│  ├─ store/                 portable schema + SQLite / PostgreSQL persistence
│  ├─ service/               retrieval, distillation, quality gate, wiki, reconcile
│  ├─ activation/            SNN propagation core
│  ├─ wiki/                  Git-backed LLM-Wiki node store
│  ├─ scheduler/             persistent job scheduler + workflow state machine
│  ├─ lifecycle/             service lifecycle state machine
│  ├─ bridge/, backend/      Python worker client and backend adapters
│  ├─ embedding/, llm/       OpenAI-compatible embedding and chat providers
│  ├─ worker/                Python sidecar process supervisor
│  ├─ search/, ingest/       embedded dev fallback and local parsers
│  ├─ snneval/               SNN-V eval metrics, bootstrap and reports
│  └─ web/                   embedded admin console (HTML / CSS / JS)
├─ python/
│  ├─ sean_worker/           Docling + LanceDB worker
│  └─ tests/                 worker smoke/unit tests + fake Docling
├─ scripts/                  detached start/stop scripts + Windows D-drive dev helpers
├─ integrations/
│  ├─ dsh-turn-hook/         DSH Host plugin: automatic turn-end capture via /api/events/turn-concluded
│  └─ agent-adapters/        Cross-platform rule files, Wiki-Hint/feedback hooks, HTTP client and contract selftest
├─ .github/workflows/ci.yml  Go + Python worker CI
├─ .github/workflows/pg-ci.yml  PostgreSQL integration CI
├─ .env.example
├─ docker-compose.yml
├─ Dockerfile
├─ Makefile
├─ requirements.txt
├─ CHANGELOG.md
├─ RELEASE_NOTES_v1.0.0.md
├─ README.md
└─ README.zh-CN.md
```

<br/>

## Roadmap

- ✅ **v1.0.0 Focus Pack** — R-03 knowledge governance, R-09 session consistency, R-12 observability and operations (alerts, backup, audit archive, weight import/export, PG CI and migration), Wiki-M periodic maintenance, Taxonomy Replan with SNN relatedness; reference-deployment parameters frozen as defaults ([CHANGELOG](CHANGELOG.md))
- ✅ **M1.0 Service foundation** — API-key auth, Argon2id, Casbin roles/scopes, ACL policies, admin sessions, append-only audit, lifecycle and workflow state machines, persistent scheduler with retry/backoff and stale-run recovery
- ✅ **M1.1 Evidence ingestion & retrieval** — Docling parsing (PDF / Office / images / audio), page / sheet / segment locators, chunking; LanceDB vector + full-text hybrid retrieval; `search_knowledge`
- ✅ **M1.2 Distillation & quality gate** — `POST /api/events/turn-concluded`, idempotent events, per-session watermark, merge window, LLM distillation with daily quota + deterministic fallback, seven-category quality gate, review tickets, circuit breaker and failed-publish rollback; DSH turn-end hook for automatic per-session capture
- ✅ **M1.3 Knowledge lifecycle** — `provisional → observed → active`, observation-window promotion, expiry, versions and corrections, Git-backed LLM-Wiki publish / log (API/UI rollback), retrieval-index reconciliation
- ✅ **M1.4 SNN activation layer** — weighted graph, seed propagation with decay and threshold, per-scope settings, switchable fallback, self-reinforcement guard, trace persistence (path/duration/weight version, 7-day retention), 60s hot-cache TTL, Hebbian co-occurrence learning with 30-day decay, weight-snapshot versioning, in-memory cache + DB adjacency + snapshot
- ✅ **M1.5 Web admin console** — fluid full-width layout; 12-column runtime monitor dashboard with LLM-Wiki and provider metrics; model-provider and storage configuration cards; sources, API keys, ACLs, knowledge, LLM-Wiki browser, review, audit and the Agent integration guide
- ✅ **Operations hardening** — Prometheus `/metrics`, Docker / Compose, CI, schema versioning and legacy SQLite migration
- ⚪ **M2** — lightweight code index, `search_code`, `analyze_change_impact`, engineering change analysis; the five FDE workflows (R&amp;D analysis, delivery prep, implementation, after-sales, retrospective)
- ⚪ **M3+** — enterprise communication connectors, Ontology, chat archive / review, AGI customer-service persona, SSO, complex code graph, GNN and Reverie cyclic activation
- ⚪ **Pilot validation (G0–G4)** — real pilot data and evaluation sets, an internal model gateway, cross-agent reuse evidence and business-owner sign-off

**Known boundaries**

- `search_code` and `analyze_change_impact` are deferred to M2 and return `E3001` in M1.
- The automatic quality gate is intentionally conservative: required fields, owner, evidence authenticity chain, confidence, secret patterns, high-risk topics and expiry. Proposals need at least one verified evidence chain (internal chunk/source or turn digest); self-attested, tampered or cross-ACL evidence stays `provisional`. Full domain-specific exception lists and automatic rollback heuristics are still being expanded.
- Alert delivery is webhook + audit only in v1.0.0 (email/SMS channels are not included); application log file rotation is deployment-configurable.
- Wiki rollback has library, API and UI entries. Conflict detection, low-confidence down-weighting, expiry filtering in search, semantic dedupe and per-session single-flight/gap handling are implemented (R-03 / R-09). SNN relatedness scoring is implemented and enabled by default since v1.0.2 (`snn_relatedness_weight` defaults to 0.37; existing saved configs keep their value), pending real-data validation.
- Hebbian co-occurrence learning (`implicit_cooccur`, capped at 0.9, 30-day decay), feedback learning (`feedback_cooccur`, off by default, recomputed idempotently from current feedback), manual links and `structure` edges from multi-page imports (adjacent pages 0.6; single-page/embedded imports keep the legacy single-knowledge behaviour) are implemented. Wiki links, Ontology and other explicit edge sources remain future work.
- SNN-V evaluation tooling, online A/B reporting and AUC usage/Wiki-Hint metrics are implemented; exact `hint_id` attribution is added (falling back to a same-session 30-minute window only when no exact link exists). The real R-07 evalset, human error-citation review, ≥2-week randomized A/B, two-week AUC experiment and usage targets have not been run/validated; SNN relatedness weight defaults to 0.37 but still needs real labeled validation.
- LLM distillation and semantic embeddings are optional; deterministic extraction and hash embeddings are the development fallbacks.
- PostgreSQL uses the same portable schema (with the `BLOB → BYTEA` dialect rewrite) and is covered by the PG CI and integration test (`POSTGRES_DSN`); `sean-migrate` copies an existing SQLite database to PostgreSQL.
- Real pilot evaluation (G1), cross-agent reuse acceptance (G4) and a production model gateway require business data and credentials that are outside this repository.
- v1.0.0 is a software release, not a stage-gate result: G0–G4 are not passed, SNN-V is not validated, and there is no real pilot data yet. R-08 now uses unified LLM budget accounting (distillation, conflict resolution, Wiki-M, taxonomy; failures/retries charged via usage or estimates; cache hits cost 0 provider tokens) and adds a daily call limit plus per-project/per-domain token limits. The session breaker covers distillation, `propose_knowledge` and observation promotion when a session is available. Budget counters are not strictly atomic across multiple instances. R-09's default gap policy is `wait`; `skip` remains explicitly available. R-11 fails safe to active knowledge only and marks `degraded` when no `session_id` is supplied. Wiki-M supports all seven Patch types (Create/Update/Link/Correct/Conflict/Expire/Merge), impact analysis, optimistic locking and rollback; the full run-level API/Web operations view remains simplified. Dynamic `role_binding` is live at runtime; HTTP `propose_knowledge` still writes only to the key's own ACL. R-05/R-12 backup-restore and PostgreSQL end-to-end evidence remain deferred.

<br/>

## Contributing

Issues and PRs are welcome. This repository contains engineering code, tests, runtime configuration and development progress only. Technical designs, requirement briefs, architecture diagrams and design-to-implementation mappings are maintained outside this repository and must not be committed or pushed here. Keep design copies out of pull requests, and run the Go and Python checks above before submitting.

<br/>

## License

SEAN is released under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. [LICENSE](LICENSE) contains the full AGPL-3.0 text; see [COMMERCIAL.md](COMMERCIAL.md) for commercial licensing information.

```text
SPDX-License-Identifier: AGPL-3.0-or-later
```

| Usage                                                        | License                                        |
| ------------------------------------------------------------ | ---------------------------------------------- |
| Personal study, research, internal evaluation, open-source integration | ✅ Free under AGPL-3.0                |
| Commercial use while open-sourcing your modifications (including network services) | ✅ Free under AGPL-3.0 |
| Closed-source integration, proprietary distribution, or hosting as a service without open-sourcing | 💼 Requires a separate commercial license |

**Key AGPL obligation**: if you modify the software and make it available to users over a network, you must offer the corresponding source under AGPL. Purely internal use without exposing a network service follows the usual GPL-family boundary.

**Commercial licensing**: contact `leo@leosindustry.com`; see [COMMERCIAL.md](COMMERCIAL.md).

**Third-party components**: Docling, LanceDB, FastAPI, uvicorn, Casbin, pgx, modernc.org/sqlite and others remain under their own licenses and are not covered by this project's AGPL. Keep their copyright and license notices when distributing binaries.

Copyright &copy; 2026 Jarcem

<br/>

---

<p align="center">
  <sub>Let knowledge outlive the turn that produced it.</sub>
</p>
