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
  <a href="https://github.com/Jarcem/SEAN"><strong>GitHub</strong></a>
</p>

<p align="center"><strong>v1.6.0</strong> · <a href="CHANGELOG.md">Changelog</a> · <a href="https://github.com/Jarcem/SEAN/releases/tag/v1.6.0">Release notes &amp; download</a></p>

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
3. **Improve** — adoption and rejection feedback feed measurement; SNN associative recall, periodic LLM-Wiki maintenance and taxonomy replanning keep memory fresh.

v1.6.0 adds optional local **Agent adapters** for Antigravity and Muse Code on top of a **governed, measurable, self-maintaining memory lifecycle**:

`turn conclusion → distillation → quality gate → conflict / dedupe / expiry governance → publish → retrieval (SNN associative recall) → adoption feedback → periodic maintenance / taxonomy replanning → reuse`

**What SEAN is not**: not a chatbot, not document management, not raw-session replay; it does not auto-inject raw sessions, knowledge bodies or citable evidence (Wiki-Hint may inject non-citable Wiki summary hints — on by default, off-able), bypass permissions or replace business systems.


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

### 2027-01-02 · v1.6.0: Agent adapters for Antigravity and Muse Code (manual start/stop) (v1.6.0)

- **Agent adapters** — new optional local compatibility adapter services in `integrations/client-adapters/` for Google Antigravity and Meta Muse Code. Antigravity filters `Stop` events and extracts the final reply from its JSONL transcript (with `transcript_full.jsonl` fallback and brief polling); Muse forwards raw `Stop` payloads. Both call the existing `sean_turn_hook.py` collector and `POST /api/events/turn-concluded`; SEAN core, `/mcp`, the database schema (still v6) and the collector are unchanged. Adapters are **stopped by default** and are never started by SEAN boot or auto-restart; an admin starts/stops them from the new **Agent 适配器** sidebar page (compact top status rows and buttons) or the admin API (`GET /api/admin/adapters`, `POST /api/admin/adapters/{name}/start|stop`, `system/*` maintain, audited, loopback-only). Client hooks call the local adapter without a key; the adapter holds an Agent-platform `rd-agent` key (target ACL + at least `propose`). The platform bootstrap/admin key, Agent platform `rd-agent` key and adapter forwarding key (same `rd-agent` type) are clearly distinguished in the UI and docs. No DSH plugin package change (`sean-turn-hook-1.2.0.tgz` remains on v1.2.0).
- **Docs and recipes** — new [Antigravity / Gemini CLI / Muse Code recipes](docs/integrations/antigravity-gemini-muse-mcp.md) (EN/ZH) with MCP/hook setup, key guidance and untested-version notes; README, `SEAN_AGENT_USAGE.md`, adapter README, `.env.example`, Dockerfile and CHANGELOG updated; Gemini CLI docs corrected (`type: "http"` + `url`, `httpUrl` deprecated, default hook-environment inheritance, folder-trust/scope caveats).
- **Verification** — 18 adapter tests, 28 collector tests, Go manager/API/Web/config tests and the full Go suite pass; synthetic payloads plus real collector + local mock SEAN E2E covered. **Real Antigravity / Muse Code / Gemini CLI clients were not live-tested in this release**; verify on the installed versions before claiming tested support.

### 2027-01-01 · v1.5.0: persisted monitor counters and manual reset (v1.5.0)

- **Persisted cumulative counters** — the five runtime-monitor counters (MCP search calls / propose calls / search errors / propose errors and HTTP requests) are written through to the new `metric_counter` table (`schema_migrations` v6, additive) and restored at startup, so they survive restarts; failed writes keep the in-memory value and retry every 5 s, and graceful shutdown / auto-restart flushes pending values. The scalar `/metrics` `_total` series share the same values.
- **Manual reset** — new `POST /api/admin/monitor/reset` (admin + `system/*` maintain) zeroes exactly those five counters, writes a `monitor_counter_reset` audit with the previous values, and returns `{ok, reset_at, counters}`; `GET /api/admin/monitor` exposes `metrics_reset_at`. The monitor's 关键指标 card adds a 重置累计 button with a confirmation dialog. Reset does not clear the quality-gate window/breaker or history; a refresh after reset restarts the HTTP count from zero.
- **Quality-gate window persistence** — the last 20 auto-publish quality-gate outcomes are stored in `settings.gate_circuit_state` and restored at startup (open recomputed from the current threshold). Upgrade starts both the counters and the gate window from empty/zero; no backfill. DSH plugin remains 1.2.0; Linux/Windows targets cross-compiled and verified, macOS arm64/amd64 smoke-tested natively.

### 2026-12-31 · v1.4.0: storage growth remediation and admin console layout redesign (v1.4.0)

- **Storage growth remediation** — periodic jobs now run as one fixed row per job type with lease/heartbeat and bounded `scheduler_run` history; `knowledge_index_state` drives dirty-set incremental reconciliation; LanceDB writes use `merge_insert` with single-flight `/maintain` and `/stats`; backups are gzip (`.db.gz`) with count/size pruning and verified restore; an embedding model/dimension change enters a fail-closed rebuild state machine; `sean maintenance` adds `db vacuum`, `db prune-jobs`, `backup restore`, `legacy` and `index rebuild`; storage metrics, alerts, UI and the PostgreSQL index-state fix complete the release. `schema_migrations` moves to v5 (additive).
- **Admin console layout redesign** — the runtime monitor puts 12 KPIs, 8 quality rings, 6 system rings and 7 system stats on the first screen, with definitions, raw counts and detail tables moved to lower groups (assets & queues / governance & experiments / scheduler & audit; recent runs show 6 by default and expand to all). Configuration is reorganized into five tabs across the same 13 groups and 121 fields, with semantic grouping, card-level search, unsaved-change markers and guards, and a `sessionStorage`-persisted tab. Both pages are responsive down to 390 px with basic keyboard/ARIA accessibility; the embedding banner is a compact two-line bar. Presentation only: no new dependencies, build step, API, permission or audit changes.
- **Upgrade and compatibility** — stop old instances before the first v5 start (old binaries recreate duplicate periodic chains); old `.db` backups and persisted operations config remain valid; run `sean maintenance index rebuild --reembed` after an embedding model/dimension change; LanceDB is a derived, rebuildable index (C1/C2 remain out of scope); the DSH turn-hook package stays at 1.2.0 on the v1.2.0 release. Linux/Windows targets were cross-compiled and statically verified; macOS arm64/amd64 were smoke-tested natively.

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
No build step, no CDN: a fluid full-width layout with a monitor-first dashboard (service strip, 12 KPIs, 8 quality rings, 6 system rings, storage/gate/budget cards, and detail groups for assets & queues, governance & experiments and scheduler & audit), a five-tab configuration workspace (13 groups, 121 fields) with card search and unsaved-change guards, plus sources, API keys, ACLs, knowledge, LLM-Wiki content browser, review, the Agent guide and Agent adapters — all served from the Go binary.
</td>
<td align="center">
<h3>🔁 Scheduler, reconciliation &amp; metrics</h3>
Persistent jobs with periodic single-row scheduling, lease/heartbeat recovery and exponential retry, per-run history, lifecycle and workflow state machines, dirty-set index reconciliation, periodic LanceDB maintenance, and Prometheus <code>/metrics</code>.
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

**Admin console** — embedded HTML/CSS/JS with a fluid full-width layout: a monitor-first dashboard (service strip, 12 KPIs, 8 quality rings, 6 system rings, storage and quality-gate cards, plus detail groups for assets & queues, governance & experiments and scheduler & audit with recent runs, traces and audit), a five-tab configuration workspace (13 groups, 121 fields; search and unsaved-change guards), sources, API keys, ACLs, knowledge, LLM-Wiki browser, review and the Agent integration guide.

</td>
<td>

**Observability** — Prometheus `/metrics` (including scheduler, backup, LanceDB, index and embedding storage metrics), `/health` and `/ready`, monitor aggregate API (including AUC usage and Wiki-Hint metrics), activation traces, append-only audit and schema versions; `cmd/sean-eval` offline evaluation and experiment reporting.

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
git clone https://github.com/Jarcem/SEAN.git
cd SEAN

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

Tabs: **Monitor**, **Agent guide**, **Agent adapters**, **Sources**, **Knowledge**, **LLM-Wiki**, **Review**, **API keys**, **ACL policies**, **Configuration**, **Audit**.

### Agent adapters (Antigravity / Muse Code)

The **Agent 适配器** entry in the left navigation (Agent adapters) provides manual start/stop for the optional local compatibility adapters used by Google Antigravity and Meta Muse Code. Both adapters are **stopped by default**: they are not started when SEAN boots or auto-restarts, and running adapters are stopped when SEAN shuts down or auto-restarts. The page shows status, listen address, PID, health, last error and whether a forwarding key is configured; start/stop requires an admin with `system/*` `maintain`, writes `adapter_start`/`adapter_stop` audit rows, and may take a one-time Agent-platform `rd-agent` key (not persisted, logged or returned; alternatively configure `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`). This input expects the **Agent platform** `rd-agent` key (same key type used for MCP; target ACL + `propose`), **not** the platform bootstrap/admin key — see [Key types and where each key goes](#attach-agents-mcp). The adapters forward through the existing `sean_turn_hook.py` collector to `POST /api/events/turn-concluded`; clients still use `/mcp` directly. See the [Antigravity / Gemini CLI / Muse Code recipes](docs/integrations/antigravity-gemini-muse-mcp.md) and the [Agent adapters README](integrations/client-adapters/README.md).

### Runtime monitor

The monitor is refreshed every 15 seconds and is organized around the first screen.

- **Service strip** — service state (the header pill mirrors it and adds `检索暂停` while retrieval is paused or `存储需关注` when storage needs attention), database / search backend, worker health, schema version, uptime, version and the Embedding status badge, plus storage warnings, the GitHub Release update-check notice (new version + Release link) or check error, and worker / status notes. When the Embedding state is not `ok`, the global banner appears at the top and the monitor hides the service strip so the same state is not shown twice.
- **12 KPIs** — MCP search calls, MCP propose calls, MCP error total, knowledge total, pending reviews, observation window, import jobs, scheduler queue, API keys, HTTP requests, LLM-Wiki nodes and remaining distillations today. Each tile has a large number, a text flag (color is not the only cue) and one short line; definitions, formulas and denominators live in ⓘ tooltips.
- **8 quality rings** — adoption rate, noise rate, feedback coverage, explicit rejection rate, retrieval coverage, hint→search, hint→adoption and knowledge utilization. Each ring shows the rate above its numerator / denominator; an empty denominator renders `—`; the tooltip lists the formula, direction (higher / lower is better) and window.
- **System & storage | quality gate & budget** — two cards side by side, each with three mini rings and 4 / 3 stats. **System & storage**: backup count vs. keep limit, Embedding baseline and index health (dirty / stale); SQLite (including WAL and freelist), LanceDB (versions / fragments / size), backup total and scheduler queue (pending / running / terminal rows), plus storage warnings, last maintenance / reconcile and a link to recent runs. **Quality gate & budget**: quality-gate failure rate, daily distillations and daily tokens; circuit-breaker threshold, session auto-publish breaker (open / tracked) and remaining distillations today, with the detailed budget / limit counts in a collapsible block next to the footnote.
- **Assets & queues** — knowledge by status / domain / project as one stacked bar per dimension with a legend; import job status; scheduler pending chains per job type in a 5-column grid (more than one pending chain is highlighted).
- **Governance & experiments** — last-30-day search adoption & noise, `activation_enabled` on/off arms, task outcomes and the human error-citation review form; AUC usage and Wiki-Hint metrics; SNN activation settings and graph summary; index reconciliation. Definitions are collapsed into tooltips or expandable blocks.
- **Scheduler & audit** — full-width recent runs from `scheduler_run` (newest first; the latest 6 rows are shown by default and “显示全部 N 条” expands the rest, up to 100), recent activation traces (compact rows) and the audit timeline.

**Persisted counters and reset** — the five cumulative counters (MCP search calls / propose calls / search errors / propose errors and HTTP requests) are written through to the `metric_counter` table (schema v6) and restored at startup, so they no longer reset when the service restarts. The quality-gate failure-rate window (last 20 publish outcomes) is persisted in `settings.gate_circuit_state` and restored the same way. The **重置累计** button in the 关键指标 card (admin + `system/*` maintain) zeroes exactly those five counters after confirmation, writes a `monitor_counter_reset` audit with the previous values, and exposes `metrics_reset_at`; it does not clear the quality-gate window, release a tripped circuit breaker, or delete knowledge / search / feedback / audit / scheduler history. A refresh after reset starts the HTTP request count again from zero.

Hovering or keyboard-focusing an ⓘ button opens its definition; `Esc` or scrolling closes it. A refresh keeps the scroll position, expanded `<details>` blocks, the focused tooltip and the error-citation review form draft. The grid adapts at the 1181 / 1024 / 901 / 721 / 560 px breakpoints: KPIs go from 6 to 4/3/2 columns, rings from 8 to 4/2, and at 390 px there is no horizontal overflow.

**Embedding status banner**: when `embedding_status` is not `ok`, every admin page shows a compact two-line global banner (about 60–70 px tall) at the top with the current / indexed model and dimension, rebuild progress, last error and the recommended action. It reads `GET /api/admin/system-status`, so every admin role sees it; state is conveyed by label as well as color, and the monitor additionally shows the Embedding baseline ring in the **System & storage** card.

### Search adoption feedback

Every `search_knowledge` response returns a `search_id` and marks each item with `activation_only`. When the task is done, an agent reports `search_feedback` (MCP tool) or `POST /api/search/feedback` with `task_outcome` plus per-item verdicts `adopted` / `rejected` / `unused`. The **Search adoption & noise** card in the **Governance & experiments** detail group (together with the quality rings on the first screen) then shows, over the last 30 UTC days:

- **Feedback coverage** = searches with feedback / all searches
- **Adoption rate** = adopted / all returned items in feedback-covered searches
- **Rejection rate** = rejected / all returned items
- **Noise rate** = activation-only items not adopted (rejected + unused) / activation-only items; `—` when there is no activation-only item
- **Task outcomes** = success / partial / failed / unknown, counted per search

`adopted` means the agent explicitly used that knowledge item; `rejected` means it explicitly judged it wrong or irrelevant; `unused` means returned but not used. Items omitted from a feedback payload default to `unused`, and re-submitting feedback for a search replaces the previous verdict set. Searches without feedback are excluded from adoption/noise denominators (they still count in total searches for coverage). These are self-selected observational samples, not a randomized A/B test.

**Permission and audit**: `search_feedback` (MCP) and `POST /api/search/feedback` require the independent `feedback` action on `knowledge/*`; the preset roles `rd-agent`, `reviewer` and `web-user` grant it, `admin` covers it via wildcard, and `maintenance-bot` does not. Scopes can use `feedback`, `knowledge:feedback`, `search_feedback` or `knowledge:*`. For compatibility, existing keys scoped to `search` or `knowledge:search` can still call `search_feedback` (both for HTTP and MCP, including bound-ACL searches), while `feedback` never grants `search_knowledge` and no non-feedback tool behavior changes. The stored audit action remains `search_feedback`.

**`activation_enabled` grouping (SNN A/B)**: `monitor.feedback.by_activation_enabled` reports searches, searches with feedback, returned items, adopted/rejected/unused, adoption rate, noise rate, activation-only exposure rate and task outcomes for the `on`/`off` arms. When an online experiment (`GET/POST /api/config/experiment`) is active, the server assigns the arm by hashing `session_id` (or `api_key_id + UTC date` without a session); callers cannot self-select, and `experiment_id/experiment_arm/assignment_source` are stored with `search_event`.

**Human error-citation review (`error_citation_rate`)**: `POST /api/admin/error-citation/reviews` records a human verdict (only `verdict=adopted` returned items; the reviewer must not be the feedback submitter; `arm`/`activation_only` are derived server-side; the same `search_id+knowledge_id+reviewer` can be updated). `GET /api/admin/error-citation/reviews` lists reviews or exports `format=jsonl` for the offline `sean-eval review-report`; the **Search adoption & noise** card shows overall and on/off error-citation rates and includes a review form for admins. A reviewed adopted item counts as an error if any review verdict is not `correct`; an empty denominator renders `—`; small samples are informational, and `rejection_rate` is not a substitute.

### Configuration cards

Configuration is organized into **five tabs** while keeping the existing **13 groups and 121 fields** unchanged. Every group is still an independent `<form>` with its own Save button, validation and error / success note; no field is added or removed, and groups are not merged into a single submit.

| Tab | Groups | Fields |
| --- | --- | --- |
| Retrieval & activation | MVP parameters, activation layer | 36 |
| Models & storage | Model providers, storage, archive (OSS reserved) | 19 |
| Governance & quality | Knowledge governance, taxonomy replan, distillation consistency | 19 |
| Feedback & experiments | SNN feedback learning, online A/B experiment | 18 |
| Operations & schedules | Observability & operations, Wiki maintenance plans, update check | 29 |

- **Tabs and cards** — the tab bar sits sticky under the top bar and shows each tab's group count; the active tab is stored in `sessionStorage` and survives a refresh. Tabs switch by click, `←`/`→` or `Home`/`End`, and links on the monitor (such as “调整上限” or “调整保留”) jump straight to the matching tab. Cards use a 12-column grid with semantic field groups inside.
- **Search** — the search box (also focused with `/`) filters cards client-side by title, description, group, field label, field code and hint text (multiple terms combine with AND). Tab counts show the matching group count while searching, the page switches to the first tab with hits when the current one has none, and clearing the query (`×`, `Esc`, or emptying it) restores every card and count. No hit shows `没有匹配的配置项`; search never changes values or dirty state.
- **Unsaved changes** — editing a field marks its card `未保存`, adds a dot to the tab, enables that group's Save button and shows a floating “N 个配置组未保存 · 查看” button that jumps to the first dirty group. Saving a group clears its dirty state and restores `已保存`; “重新读取” asks before discarding a dirty group; leaving the Configuration tab while edits are pending asks for confirmation, and closing or reloading the page triggers the browser's unsaved-changes prompt.
- **Field help and accessibility** — detailed field descriptions, formulas and constraints live in ⓘ tooltip buttons shown on hover or keyboard focus (closed by `Esc`, outside click or scroll); only a few key hints stay inline (`w1 + w2 + w3 ≈ 1`, `默认 7，建议 3–7`, `0 = 不限`). Tabs use `role="tablist"` / `role="tab"` / `role="tabpanel"` with `aria-selected`, `aria-controls` and arrow-key navigation; cards, switches, inputs and tooltips are keyboard operable and keep `:focus-visible`; `prefers-reduced-motion` is respected. The layout adapts at 1181 / 1024 / 901 / 721 / 560 px; config fields fall to a single column on mobile with 16 px inputs, and 390 px has no horizontal overflow.
- **Pure front end** — no new dependency or build step, no inline styles under the `style-src 'self'` CSP, the existing form IDs and handlers are preserved, and there is no API, permission, audit or business-logic change.

The groups inside the tabs:

- **MVP / activation** — weights, thresholds, windows, daily distillation count, all-LLM token budget, daily LLM call limit, optional per-project/per-domain count and token limits, LLM response cache TTL (`llm_cache_ttl_seconds`), `reusable_min_confidence` (reusability gate and fallback Wiki-M confidence floor; explicit 0 disables the floor), the per-session auto-publish breaker (enabled, bad-event threshold, window, cooldown) and SNN settings; saved changes take effect immediately, are versioned and audited.
- **Model providers** — Embedding / LLM API base, key, model and embedding dimension. Persisted in `model_config`; keys are write-only with masked hints; when the saved config differs from the active process it triggers a seamless automatic restart (no manual restart). Saving a different embedding model/dimension first sets `embedding_rebuild_required`; after the restart the status is `rebuild_required` and search fails closed until `sean maintenance index rebuild --reembed` runs (see [Embedding model or dimension change](#embedding-model-or-dimension-change)).
- **Storage** — business DB backend (SQLite / PostgreSQL), SQLite path, PostgreSQL DSN, search backend (LanceDB / Embedded) and LanceDB path. Persisted in `<SEAN_DATA_DIR>/storage_config.json` and read before the database is opened; when changed it triggers a seamless automatic restart (no manual restart). Switching the database backend does **not** migrate existing data, and sessions whose keys are absent in the new database are dropped (log in again); changing the search backend or LanceDB path requires a re-index. LanceDB is a derived index and is not included in database backups; restoring a database also requires rebuilding the index.
- **Archive (OSS reserved)** — the "Archive (OSS reserved)" admin form edits `local`/`oss`, endpoint, bucket, region, prefix, Access Key ID and a write-only Secret; `local` writes local `audit-archive`; `oss` only persists config and reserves the interface — this build makes no network request and no real upload; in `oss` mode audit archiving fails explicitly without deleting audit rows.
- **Knowledge governance (R-03)** — dedupe threshold, conflict similarity, low-confidence settings, LLM conflict resolution and its minimum confidence, expiry review window, `authority_rules` (matching `source_type`/`source_document_id`/`knowledge_domain`/`project_id`/`owner`) and governance APIs; knowledge submission accepts optional structured `claim_key`/`claim_value` fields.
- **Taxonomy replan** — LLM replan switch and min confidence, allow-new flags, human override lock, SNN relatedness switch/weight (`snn_relatedness_weight` defaults to 0.37).
- **Distillation consistency (R-09)** — gap policy (`wait` default with soft-retry deferral; `skip` explicitly selectable for immediate skip-and-audit), wait timeout, per-session lease minutes, maximum distillation retries.
- **SNN feedback learning (V3)** — the admin form edits enabled, window days, initial weight/cap, positive/negative parameters, min/max adopted and session dedupe days; saves are audited and apply on the next activation maintenance run.
- **SNN-V learning and graph** — feedback learning config is persisted through `GET/POST /api/config/activation-feedback` (disabled by default); graph health and the A/B precheck are at `GET /api/admin/activation/graph-health`; manual links use the knowledge `links` API.
- **Online A/B experiment (SNN-V4)** — the admin form edits experiment ID, enabled, on-arm ratio, salt, scope (global/project/knowledge_domain) and start/end times; saved through `/api/config/experiment`, with the report at `GET /api/admin/experiments/report`.
- **Observability and operations (R-12)** — backup interval / keep count (`backup_keep`, default 7, 3–7 recommended) / total-size cap (`backup_max_total_mb`, default 0 = unlimited; 0 or 64–102400), operational telemetry retention (`log_retention_days`), audit retention (`audit_retention_days`), alert evaluation interval and webhook, scheduler job retention (`scheduler_retention_days`, default 7, range 1–365), per-run history (`scheduler_run_history_enabled` default true, `scheduler_run_retention_days` default 7, range 1–365) and vector maintenance (`vector_maintenance_interval_hours` default 1, range 1–168; `vector_version_retention_hours` default 1, range 1–720; `vector_maintenance_wait_seconds` default 30, range 5–600); run backup and import/export activation weights. These values are driven by the runtime system config (defaults are only initial values): saving validates / persists / audits, immediately reschedules the backup, alert and `lance_maintenance` jobs and triggers a backup prune. See [Data retention](#data-retention) for the full matrix and [Observability and alerts](#observability-and-alerts) for metrics and alerts.
- **Wiki maintenance plans (Wiki-M)** — maintenance interval, merge window, risk policy and plan/draft area. A saved domain plan's `risk_policy.min_confidence` is authoritative; domains without a saved plan fall back to the MVP `reusable_min_confidence` (default 0.7).
- **Update check (GitHub Release)** — the admin form edits enabled, interval minutes, Release API URL and a write-only token; saving persists to settings with an audit and triggers an immediate background check when enabled; the result appears in the monitor service strip (available update or check error) and `monitor.update`.
- **Dynamic role bindings** — the API Key tab lists/creates/deletes `role_binding` rows (Key, role, ACL domain or global); changes take effect immediately, revoke affected sessions and write audits.
- **Config hot-reload semantics** — saving a config validates, persists and audits it; by default no restart is required: MVP, activation, governance, distillation consistency, taxonomy, feedback learning, online experiments, operations, archive, Wiki maintenance plans and update checks each take effect at their next read/run. Backup / alert / `lance_maintenance` interval changes reschedule pending scheduler jobs; saving the operations config immediately triggers a backup prune (lowering `backup_keep` or setting `backup_max_total_mb` takes effect at once), while scheduler, run-history and vector retention values apply at the next retention run, claim or maintenance read; Wiki-M plan interval changes reschedule the maintenance job; saving update-check config runs an immediate check and re-arms the timer (disabled polling/wakeup, enabled at the new interval). Model and storage config saves trigger a seamless self-restart (database switches do not migrate data; search-backend switches or database restores require an index rebuild; embedding model/dimension changes enter `rebuild_required` until a rebuild runs); OSS remains reserved.
- **Evidence and provenance** — proposal evidence is verified against chunks, source documents or turn digests and stores its `verification` chain fields; the raw source blob may be deleted while chunks and the evidence chain remain verifiable. Multi-page Docling imports produce per-page knowledge and materialize structure edges; Wiki-M generation/review/rollback use the API rows above.

<br/>

## Attach agents (MCP)

### 1. Create an Agent API Key

In the admin console open **API Key** and create a key:

- role `rd-agent` (never the bootstrap `admin` key),
- an ACL policy that matches the data the agent may see,
- scopes such as `search`, `read`, `propose` — or `*` to rely on the role defaults.

The plaintext key appears exactly once. The same instructions are available in the admin UI under **Agent 接入** (Agent guide).

**Key types and where each key goes.** All SEAN keys share the same string format (`sean_<id>.<secret>`); roles, ACLs and scopes — not the string itself — decide what a key can do. Name keys clearly and keep them in separate places:

| Key | Where it comes from / role | What it is for | Who receives it |
| --- | --- | --- | --- |
| **Platform admin key (bootstrap / admin)** | `SEAN_BOOTSTRAP_KEY` or `<SEAN_DATA_DIR>/bootstrap_admin_key.txt` written on first start; `admin` role (or an admin-role key created in the console) | Sign in to the admin console; create/revoke keys and ACLs; change configuration; start/stop Agent adapters | Only the SEAN administrator. Never put it in an Agent platform, MCP config, client hook, or the adapter forwarding-key field. |
| **Agent platform key** | Create in the admin console → **API Key**: role `rd-agent`, target ACL, scopes such as `search, read, propose` | Agent platform MCP/HTTP calls: `search_knowledge`, `propose_knowledge`, `search_feedback`, `read` endpoints | Each Agent platform deployment (MCP config header or HTTP Bearer). |
| **Adapter forwarding key** (not a separate key type) | Same `rd-agent` key type with the target ACL and at least `propose` | Local Agent adapter calls `POST /api/events/turn-concluded` on behalf of the Agent platform | The local adapter process only: one-time key field when starting it, or `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`. Client hooks carry no key. |

Use the same `rd-agent` key for an Agent platform's MCP calls and its adapter, or create a dedicated `rd-agent` key with the same ACL for the adapter (least privilege / easier rotation). A `turn-concluded` `session_id` is bound to the submitting key's **ACL policy**, not the key ID; never reuse one `session_id` across different ACLs (409). To tell keys apart, use the **name / owner / role / ACL / scopes** in the API Key list (suggested names: `admin-bootstrap`, `agent-antigravity-mcp`, `adapter-antigravity-forward`). Do not use the bootstrap/admin key for Agent platforms or adapters.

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

For tested Streamable HTTP MCP recipes for Cursor CLI and Cline CLI (key/ACL setup and verification steps), see [`docs/integrations/cursor-cline-mcp.md`](docs/integrations/cursor-cline-mcp.md). For Antigravity, Gemini CLI and Muse Code recipes (including the manual local adapters used by Antigravity and Muse Code), see [`docs/integrations/antigravity-gemini-muse-mcp.md`](docs/integrations/antigravity-gemini-muse-mcp.md).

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
        "SEAN_PYTHONPATH": "D:\\path\\to\\SEAN\\python",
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

For fully automatic per-session capture, install the DSH host plugin in [`integrations/dsh-turn-hook/`](integrations/dsh-turn-hook/README.md). It listens for `turn/end` and posts each **completed** turn to `POST /api/events/turn-concluded`, so knowledge is captured without the agent having to call `propose_knowledge` itself. The plugin package is unchanged at 1.2.0 in v1.6.0; install the prebuilt `sean-turn-hook-1.2.0.tgz` attached to the [v1.2.0 release](https://github.com/Jarcem/SEAN/releases/tag/v1.2.0), or install from source with `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`. The plugin is also listed in the official DSH plugin catalog.

```yaml
- id: sean-turn-hook
  name: '@local/sean-turn-hook'
  config:
    endpoint: http://127.0.0.1:8000
    apiKeyEnv: SEAN_AGENT_KEY
    # projectId / knowledgeDomain are optional; omitted values default to general and SEAN taxonomy can classify
```

The agent key (role `rd-agent`, `propose` scope + ACL) is read from the environment variable `SEAN_AGENT_KEY` at runtime and is never stored in the patch.

This plugin covers turn-end capture only. For turn-start Wiki-Hint and a turn-end `search_feedback` reminder, see the DSH reference adapter in [`integrations/agent-adapters/dsh/`](integrations/agent-adapters/dsh/README.md); wire it into the DSH prompt/turn hook runner. It is not part of the Host plugin package, and the plugin does not submit feedback automatically.

For other agent platforms (Claude Code, Codex CLI, Gemini CLI, Qwen Code, Cursor/Grok Build, Trae, CodeBuddy/WorkBuddy, Windsurf, Kiro, Cline, GitHub Copilot CLI, OpenCode, Amp, and wrapper fallbacks), use the cross-platform collector and per-platform hook setups in [`integrations/agent-turn-hook/`](integrations/agent-turn-hook/README.md) ([platform configs](integrations/agent-turn-hook/platforms/README.md)).

Google Antigravity and Meta Muse Code use the optional compatibility adapters in [`integrations/client-adapters/`](integrations/client-adapters/README.md) instead of direct collector hooks: the adapters are **not started by default** and are started/stopped manually from the admin console (**Agent 适配器** in the sidebar → **手动启停**). See the [Antigravity / Gemini CLI / Muse Code recipes](docs/integrations/antigravity-gemini-muse-mcp.md).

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
| GET | `/api/knowledge` | List knowledge visible to the caller (expired rows are included by default; `include_expired=false` excludes them, `true` explicitly includes them) |
| GET | `/api/knowledge/{id}` | Knowledge detail with chunks and evidence |
| POST | `/api/knowledge` | Submit a knowledge candidate |
| POST | `/api/knowledge/{id}` | Correct a knowledge item (admin; new version) |
| GET | `/api/admin/knowledge/{id}/versions` | List the recorded knowledge version chain (admin read) |
| POST | `/api/admin/knowledge/{id}/rollback` | Roll back knowledge to a recorded version (`{"version": N}`; restores title/summary/status/chunks, syncs index + Wiki; audited) |
| POST | `/api/admin/knowledge/{id}/conflict/recheck` | Re-run conflict detection; open conflicts demote the candidate to `provisional` and remove it from the index (admin publish) |
| DELETE | `/api/admin/sessions/{session_id}` | Erase an entire session: knowledge with `source_session_id` (plus Wiki/source residuals) and session artifacts (admin maintain; idempotent, audited) |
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
| GET/POST | `/api/config/operations` | Observability and operations config: backup interval / keep / total-size cap, log and audit retention, alert interval and webhook, scheduler and run-history retention, vector maintenance interval / retention / wait limit (saving validates, audits, reschedules jobs and prunes backups) |
| GET | `/api/config/models` | Saved model provider config (API keys masked; active vs pending) |
| POST | `/api/config/models` | Update embedding/LLM provider config (admin; restart required) |
| GET | `/api/config/storage` | Saved storage layout: DB backend, paths, search backend (DSN masked) |
| POST | `/api/config/storage` | Update storage layout (admin; restart required; no data migration) |
| GET/POST | `/api/config/archive` | Archive config: `local` local archive (default) or reserved `oss` (no real upload); OSS secret write-only, never returned |
| GET | `/api/audit` | Append-only audit log |
| GET | `/api/review/tickets` | Human-review decision tickets |
| POST | `/api/review/tickets/{id}/approve` | Approve a review ticket |
| POST | `/api/review/tickets/{id}/reject` | Reject a review ticket |
| GET | `/api/activation/traces` | Recent SNN activation traces |
| GET/POST | `/api/admin/activation/graph-health` | SNN-V2 graph health, edge/degree stats and A/B precheck |
| POST/GET | `/api/admin/knowledge/{id}/links` | Add / list manual links (same ACL; admin publish permission) |
| DELETE | `/api/admin/knowledge/{id}/links/{target}` | Remove a manual link |
| GET | `/api/admin/monitor` | Aggregated runtime monitoring overview (includes `feedback.error_citation`, `feedback.by_activation_enabled`, `usage`, `distill_budget`, `update` check status, the `storage` block, `system.index`, `scheduler.recent_runs`, persisted counter values in `metrics`, and `metrics_reset_at`) |
| POST | `/api/admin/monitor/reset` | Zero the five persisted cumulative monitor counters (MCP search/propose/error counters and HTTP requests); admin + `system/*` maintain; writes a `monitor_counter_reset` audit containing the previous values; does not clear the quality-gate window/breaker or any history; returns `{ok, reset_at, counters}` |
| GET | `/api/admin/system-status` | Lightweight read-only system status: embedding rebuild state and guidance for the global WebUI banner across all admin roles (status fields only, no config or keys) |
| POST | `/api/admin/backup` | Run a backup now (mutually exclusive with scheduled backups; `409` on conflict; returns the `.db.gz` `backup_path` and prunes on success) |
| POST | `/api/admin/error-citation/reviews` | Submit/update a human error-citation review (adopted items only; no self-review; admin approve) |
| GET | `/api/admin/error-citation/reviews` | List/export human reviews (`format=jsonl` feeds `sean-eval review-report` directly) |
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
| POST | `/api/search/feedback` | Submit `search_feedback` verdicts for a `search_id` (Bearer; `knowledge/*` + `feedback` action, or legacy `search`/`knowledge:search` scope) |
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
| `SEAN_RETENTION_INTERVAL` | `24h` | Interval of the retention job (audit archive/delete, operational telemetry, scheduler job history and `scheduler_run` cleanup) |
| `SEAN_EXPIRE_INTERVAL` | `1h` | Interval of the expiry job (expiry-review tickets and transitioning passed `valid_to` items to `expired`) |
| `MVP_CONFIG_SEED` | random | Kept for legacy config compatibility; since v1.0.0 first-run initialization uses fixed defaults and no longer depends on this seed |
| `SEAN_BOOTSTRAP_KEY` | generated | Optional fixed first admin key; otherwise written to `bootstrap_admin_key.txt` |
| `SEAN_SCHEDULER_MAX_ATTEMPTS` | `5` | Maximum attempts per job; for periodic jobs this is the per-cycle retry cap (exhausting it keeps the job alive and schedules the next cycle, writing a `scheduler_periodic_failed` audit/alert), while one-shot jobs still end in `failed` |
| `SEAN_SCHEDULER_BASE_BACKOFF` | `1s` | Initial retry backoff |
| `SEAN_SCHEDULER_MAX_BACKOFF` | `1m` | Retry backoff cap |
| `SEAN_SCHEDULER_SCAN_INTERVAL` | `1s` | Job queue scan interval |
| `SEAN_SCHEDULER_STALE_RUNNING_AFTER` | `30s` | Job lease TTL: `Claim` sets `lease_until = now + TTL` and the job heartbeats every `TTL/3`; `running` rows whose lease expired are requeued (long jobs are not misjudged while their lease is renewed) |
| `SEAN_RECONCILE_INTERVAL` | `5m` | Interval of the periodic `reconcile` job (dirty-set incremental index reconciliation; retained environment semantics) |
| `SEAN_VECTOR_MAINTENANCE_INTERVAL` | operations config (`1h`) | Optional override for the `lance_maintenance` job interval (Go duration, e.g. `1h`); when unset the runtime operations config `vector_maintenance_interval_hours` drives it |
| `SEAN_VECTOR_CLEANUP_OLDER_THAN` | `1h` | Optional override for the LanceDB version-retention window (integer seconds or Go duration; `0` removes all old versions — offline maintenance only): when set it overrides `vector_version_retention_hours` for scheduled maintenance, and the worker also uses it as the default for `/maintain` requests that omit the window and for `python -m sean_worker.maintain` |
| `SEAN_LANCE_DELETE_UNVERIFIED` | enabled only for embedded single-writer | Explicit `true` / `false` overrides the default `delete_unverified` behaviour (`optimize(..., delete_unverified=True)` should only run with a single writer); by default it is enabled only when `SEAN_WORKER_MODE=embedded`, and off for external / multi-instance setups |
| `SEAN_KEY_RATE_LIMIT_QPS` | `100` | Per-API-key token-bucket refill rate for authenticated HTTP and MCP requests |
| `SEAN_KEY_RATE_LIMIT_BURST` | `200` | Per-API-key token-bucket burst |
| `SEAN_KEY_MAX_CONCURRENT` | `32` | Per-API-key maximum in-flight requests |
| `SEAN_ADMIN_RATE_LIMIT_PER_MIN` | `600` | Shared per-IP budget for admin endpoints (login keeps its own 20/min per-IP limit) |
| `SEAN_LOGIN_MAX_FAILURES` | `5` | Failed admin logins per IP before lockout |
| `SEAN_LOGIN_LOCK_SECONDS` | `900` | Lockout duration after too many failed admin logins |
| `SEAN_TRUST_PROXY` | `false` | Trust the first valid `X-Forwarded-For` / `X-Real-IP` hop; leave `false` unless behind a trusted reverse proxy |
| `SEAN_COOKIE_SECURE` | `false` | Force the `Secure` flag on the admin session cookie (always set over TLS) |
| `SEAN_MAX_UPLOAD_MB` | `512` | Total per-request upload cap in MiB (per-file cap stays 100 MiB, max 20 files) |

**Input boundaries (M1.1-A R-06)**: authenticated HTTP API and MCP requests consume one token bucket (`QPS`/`burst`) and a concurrency slot keyed by API key ID (`principal.ID`, fallback subject); exceeding either returns `429 E4291` (MCP uses the same JSON error) and invalid credentials consume no key budget. Different keys are independent. The admin endpoints share one per-IP budget; login keeps 20/min per IP and additionally locks an IP for `SEAN_LOGIN_LOCK_SECONDS` after `SEAN_LOGIN_MAX_FAILURES` failures within that window (a successful login resets the counter); locked attempts return `429 E4291` with a clear message and `Retry-After`. `clientIP` uses `RemoteAddr` unless `SEAN_TRUST_PROXY=true`, in which case the first valid `X-Forwarded-For` hop, then `X-Real-IP`, then `RemoteAddr` is used for login/import/agent/admin limits and audit IP. Admin session cookies keep `HttpOnly` + `SameSite=Lax` and add `Secure` when `r.TLS != nil` or `SEAN_COOKIE_SECURE=true`. Requests over the total upload cap are rejected with `400 E4001`; the 100 MiB per-file, 20-file and extension-whitelist limits remain. Source URL downloads keep scheme/userinfo/port/public-IP validation and per-hop redirect checks, and use a custom `DialContext` that re-resolves the host at dial time, validates every resolved IP is public and dials the validated IP literal so DNS rebinding cannot swap the target between check and connect.

The embedding and LLM provider settings are also editable in the admin console (**Configuration → Model providers**) and are persisted in the `model_config` setting, which overrides these environment variables on the next start. API keys are write-only: the console stores them and shows only a masked hint.

**OpenCode Go chat endpoint**: set the LLM base to `https://opencode.ai/inference/go/openai/v1`. OpenCode Go requires an `x-opencode-session` header on chat requests, so SEAN sends a stable session id automatically (the SEAN session for distillation, otherwise a process-scoped id; override the default with `LLM_SESSION_ID`) plus its own `User-Agent`. The generic `https://opencode.ai/inference/openai/v1` endpoint is billed against the OpenCode balance and returns 402 when that balance is empty. Go embedding models use the same Go base URL and do not need the header.

The storage layout (`DB_BACKEND`, `SQLITE_PATH`, `POSTGRES_DSN`, `SEARCH_BACKEND`, `LANCEDB_PATH`) is editable in **Configuration → Storage**. It is persisted in `<SEAN_DATA_DIR>/storage_config.json` (read before the database opens) and overrides these environment variables on the next start. Storage changes require a restart; switching DB backend does **not** migrate existing data, and changing the search backend or LanceDB path requires rebuilding the retrieval index. LanceDB is a derived index and is not included in database backups; a database restore also needs `sean maintenance index rebuild` (see [Maintenance and recovery](#maintenance-and-recovery)). The PostgreSQL DSN is write-only in the console.

### Data retention

The scheduled `retention` job (`SEAN_RETENTION_INTERVAL`, default `24h`) is the single age-based cleanup pass: audit, operational telemetry, activation traces, scheduler job history (one-shot terminal rows and `scheduler_run`) and knowledge-related cleanup all read the persisted operations config (`/api/config/operations`, admin console **Configuration → Observability and operations**); expiry-review tickets read `expiry_review_days` from the governance config. Backup pruning is still triggered by the backup job and by saving the operations config (it is not part of `retention`); the per-round `index_reconcile` audit and the per-evaluation alert audit (`alert_eval_seconds`) are unchanged.

| Data | Table(s) | Default | Rule / control |
| ---- | -------- | ------- | -------------- |
| Audit trail | `audit_log` | 90 days | Rows older than `audit_retention_days` are archived through the archiver (`local` writes `<SEAN_DATA_DIR>/audit-archive/audit-<UTC timestamp>.ndjson`; reserved `oss` fails explicitly and keeps audit rows) and deleted only after archiving succeeds. |
| Operational telemetry | `search_event`, `search_feedback`, `wiki_hint_event` | 30 days | Rows older than `log_retention_days` are deleted; `search_feedback` is deleted before its parent `search_event`, including feedback attached to an expired search. |
| Activation traces | `activation_trace` | 7 days (fixed) | Pruned opportunistically on trace write and by activation maintenance; not controlled by `log_retention_days`. |
| Turn conclusions | `turn_conclusion` | Kept | Digests/metadata stay; raw content is cleared after successful distillation (`ClearTurnConclusionContent`), not by age. |
| Knowledge lineage | `knowledge`, `knowledge_version`, `knowledge_version_chunk`, `knowledge_chunk`, `evidence`, wiki history | Until erased | Never deleted by retention; explicit `DeleteKnowledge` (admin erase) removes the item and derived rows, including version/chunk snapshots, evidence, activation graph, conflicts/classification, Wiki read models/drafts, related feedback, the Wiki page and an unreferenced source file; `DELETE /api/admin/sessions/{session_id}` erases session knowledge and artifacts. |
| Knowledge chunks and version snapshots | `knowledge_chunk`, `knowledge_version_chunk` | Until erased | Both tables add `embedding_model` / `embedding_dim` so model/dimension mismatches are detected per row and `--reembed` can resume; `knowledge_version_chunk` keeps its embedding snapshot (R-04 active rollback stays independent of the embedding provider). Not cleaned by age. |
| Index state | `knowledge_index_state` | Lives with the knowledge | One row per knowledge item (`dirty`, `revision`, `indexed_fingerprint`, `embedding_model`/`embedding_dim`, error/retry state); invalidated in the same transaction as knowledge/chunk writes and cleared by CAS after indexing succeeds. Explicit erasure deletes the index first and removes the row on success; if index deletion fails the row stays as an orphan for reconcile to retry. Holds IDs/hashes/errors only, never content. |
| Scheduler jobs | `scheduler_job` | One row per periodic job type; one-shot terminal rows follow `scheduler_retention_days` (default 7, range 1–365) | Each periodic job (the nine lifecycle/maintenance jobs plus `lance_maintenance`) is a fixed-ID singleton (`periodic:<job_type>`) that only cycles `pending`/`running` and keeps no per-run `done`/`failed` rows; one-shot jobs (`source_import`, `distillation`, ...) keep random IDs and terminal `done`/`failed` rows, which `RunRetention` deletes after `scheduler_retention_days`. Legacy duplicate periodic chains are merged on first start and old history is pruned in batches (stop old instances first; optional `sean maintenance db prune-jobs`). See [Scheduler and job history](#scheduler-and-job-history). |
| Run history | `scheduler_run` | `scheduler_run_retention_days` (default 7, range 1–365) | Per-run metadata for periodic and one-shot runs (`job_type`, `kind`, start/finish, status, `attempt`, error, duration; no payload/results), written only while `scheduler_run_history_enabled` (default true) is on (can be disabled in the admin form); `RunRetention` prunes by `scheduler_run_retention_days`; the monitor shows recent runs. It is run history, not a replacement for audit. |
| LanceDB index | `<SEAN_DATA_DIR>/lancedb` | `vector_version_retention_hours` (default 1) and maintenance interval | Derived index (versions, fragments, FTS and scalar indexes), **not** included in database backups and rebuildable from DB vectors. `lance_maintenance` calls `/maintain` every `vector_maintenance_interval_hours` (default 1 hour) and keeps versions newer than `vector_version_retention_hours`; ANN is off by default. The first large cleanup runs in an offline maintenance window (see [LanceDB index lifecycle](#lancedb-index-lifecycle)). |
| Decision tickets | `decision_ticket` | Until knowledge erase | The expiry job creates one open `expiry_review` ticket per active/provisional item whose `valid_to` is within `expiry_review_days` (default 7; `0` disables); items that already have an open ticket are not duplicated. Items past `valid_to` become `expired`. |
| Backups | `<SEAN_DATA_DIR>/backups` | `backup_keep` (default 7; 3–7 recommended) and `backup_max_total_mb` (default 0 = unlimited; 0 or 64–102400) | Manual and scheduled backups share one path and write `sean-YYYYMMDDTHHMMSSZ.db.gz` (legacy `sean-*.db` is still recognised and restorable). After every successful backup and every operations-config save the pruner keeps the newest archive and deletes the oldest beyond `backup_keep` or, when `backup_max_total_mb > 0`, beyond the total-size cap; persisted legacy values (e.g. `backup_keep=14`) are not silently overwritten. Only `sean-<timestamp>.db(.gz)` files are matched; `pre-v*` anchors are never touched, and retention never touches backups. |

Explicit erasure endpoints: `DELETE /api/admin/knowledge/{id}` (admin publish) performs complete knowledge erasure; `DELETE /api/admin/sessions/{session_id}` (admin maintain) erases session knowledge and artifacts; both are audited. A successful erase removes the matching `knowledge_index_state` row; if index deletion fails the row is kept so reconcile retries.

### Scheduler and job history

Periodic jobs (`reconcile`, `promote_observations`, `activation_maintenance`, `retention`, `expire_knowledge`, `wiki_reconcile`, `backup`, `alert_eval`, `wiki_maintenance` and `lance_maintenance`) run as a single fixed-ID row `periodic:<job_type>` (`kind=periodic`): on success the same row returns to `pending` with `next_run_at = now + interval`, and the interval is re-read on every run (hot updates apply); missed cycles run only once.

- **Retry semantics**: `SEAN_SCHEDULER_MAX_ATTEMPTS` is the per-cycle attempt cap for periodic jobs. Before exhaustion the job backs off as before; on exhaustion it is not terminated — `last_error` is recorded, `attempt` resets, the next cycle is scheduled and a `scheduler_periodic_failed` audit plus alert are written (panics are recovered and kept alive too). One-shot jobs still end in `failed`.
- **Lease and heartbeat**: `Claim` creates a `run_token` and sets `lease_until = now + TTL`, where TTL is `SEAN_SCHEDULER_STALE_RUNNING_AFTER` (default `30s`); the job renews every `TTL/3`, and completion / failure / rescheduling CAS on `id + run_token + status='running'`, so late writes from an old token are rejected. Stale recovery only requeues rows with `lease_until IS NULL OR lease_until <= now`, so long jobs (large backups, reconciliation) are not misjudged while heartbeating.
- **Per-run history (`scheduler_run`)**: each run records metadata (see [Data retention](#data-retention)) while `scheduler_run_history_enabled` (default true) is on; disabling it stops new rows, and `scheduler_run_retention_days` (default 7, range 1–365) bounds retention. `scheduler_job` stays queue state only, and the monitor shows recent runs.
- **Upgrade and legacy merge**: on startup `ConsolidateLegacyPeriodic` runs idempotently in batches — it merges each periodic type into one canonical row (keeping the earliest legacy pending `next_run_at`), removes old random-ID rows and expired one-shot terminal rows, writes a `scheduler_legacy_cleanup` audit, and only then creates the partial unique index for periodic jobs (`sean-migrate` runs the same merge and constraint step after copying). **Stop old SEAN instances before upgrading**: old binaries still enqueue new chains on every run, and migration aborts with a prompt to stop the old instance if it detects a running row not owned by this process. Free pages left by pruning large history are not reclaimed in the startup transaction; run `sean maintenance db vacuum` in a maintenance window. If the upgrade window cannot prune at startup, run `sean maintenance db prune-jobs` first.
- **`sean-migrate`**: its table list adds `knowledge_index_state` and `scheduler_run`; `-check` compares merged row counts and may fill in source schema columns.

### LanceDB index lifecycle

SQLite / PostgreSQL is the vector source of truth; LanceDB is a **derived index** — never part of database backups and always rebuildable from DB embeddings.

- **Single-commit writes**: `POST /index` upserts through `merge_insert('id')`, so one request adds at most one version/transaction. The optional `replace_knowledge_ids` folds deletion of stale chunks for those knowledge items (whose complete chunk set is being written) into the same commit; only paths that hold a complete chunk set for a knowledge item (import, reconcile, version rollback) pass it, while single-chunk edits/approvals do not, so sibling chunks are never dropped. Non-empty replace batches write an `index_replace` audit (batch, knowledge IDs, chunk count, removed chunks). `/delete` with an empty list returns without writing a version. An in-process write lock serialises upsert / delete / maintain while reads stay lock-free; lock-wait timeout returns 503 and reconcile retries.
- **FTS and scalar indexes**: FTS is created idempotently with `exist_ok=True`, so restarts do not rewrite an existing index; index version/config changes trigger an explicit rebuild, and `/stats` exposes `fts_ready`. First start builds `BTree(id)`, `Bitmap(knowledge_id)` and optional `Bitmap(acl_policy_id)` scalar indexes; failures only warn and do not block startup. **The ANN vector index is not enabled in this release and is off by default** (flat search stays); new rows are covered by flat scan until FTS refreshes.
- **Maintenance endpoint and periodic job**: `POST /maintain` runs `optimize(cleanup_older_than=..., delete_unverified=..., compact=true)` as a single background worker job and immediately returns `202 {job_id}`; `GET /stats` returns `version`, `rows`, `deleted_rows`, `fragments`, `small_fragments`, `total_bytes`, `indices`, `fts_ready` and `last_maintenance{at, ok, error}`, which Go stores as the `lance_stats` setting for monitoring / alerts / gauges (`/metrics` never scans directories on scrape). The periodic `lance_maintenance` job calls `/maintain` every `vector_maintenance_interval_hours` (default 1 hour) with the retention window from `vector_version_retention_hours` (default 1 hour), then polls `/stats` for up to `vector_maintenance_wait_seconds` (default 30s, range 5–600): finishing within the wait records the result (failures return an error for scheduler retry); timing out records a still-running run and ends the job successfully, with the next cycle continuing to check and alert without blocking the scheduler.
- **`delete_unverified` boundary**: `optimize(..., delete_unverified=True)` removes files not referenced by the latest version; it is enabled by default only when `SEAN_WORKER_MODE=embedded` and single-writer, and stays off for `external` / multi-instance unless `SEAN_LANCE_DELETE_UNVERIFIED=true` is set explicitly. Cleanup holds the write lock; the first large cleanup must run offline in a stop-write window.
- **Offline cleanup**: `python -m sean_worker.maintain --data-dir <data> --older-than-seconds 0 --delete-unverified --compact` (`--stats` only prints JSON). Do not use `cleanup_older_than=0` for routine production maintenance; the offline full cleanup is for the first pass over millions of legacy versions. Acceptance: `_versions` files back within the retention window, orphan `_indices` directories reduced, `data` fragments compacted, retrieval smoke passing.
- **Environment variables**: `SEAN_VECTOR_MAINTENANCE_INTERVAL` (optional override for the `lance_maintenance` interval) and `SEAN_VECTOR_CLEANUP_OLDER_THAN` (worker-side default retention window, default `1h`); with `SEARCH_BACKEND=embedded`, `lance_maintenance` and `/maintain` are no-ops on the optional interface.

### Embedding model or dimension change

When the embedding model or dimension no longer matches stored vectors, mixing new query vectors with an old index would silently return wrong results; SEAN therefore enters an explicit rebuild state instead of mixing them.

- **State and settings**: `index_meta` (JSON: `embedding_model`, `embedding_dim`, `schema_version`, `built_at`, `last_rebuild_at`) records the model/dimension the index was built with; `knowledge_chunk` and `knowledge_version_chunk` store `embedding_model`/`embedding_dim` per row. On the first v5 start without `index_meta`, it is initialised from the active config and chunk rows are backfilled (assuming the running service already used that config).
- **`embedding_status`**: `ok | rebuild_required | rebuilding | failed`, with settings `embedding_rebuild_required`, `embedding_rebuild_progress` (`phase` is `db` or `baseline`, plus `done`, `total`, `started_at`, `error`) and `embedding_rebuild_last_success_at`. Saving a different model/dimension in **Configuration → Model providers** sets `embedding_rebuild_required` before the seamless restart, so the status becomes `rebuild_required`; a startup mismatch between `index_meta` or chunk rows and the active model/dim also enters `rebuild_required`.
- **Rebuild-time protection**: while `rebuild_required` / `rebuilding` / `failed`, automatic reconcile and index writes are skipped and **vector and hybrid search fail closed** (explicit error, so new query vectors are never matched against the old index); an FTS-only fallback is an optional switch and off by default. Search being unavailable until the rebuild completes is expected.
- **WebUI and API**: every admin page shows a **compact two-line global status banner** at the top (about 60–70 px tall; hidden when `ok`; other states show current/indexed model+dim, progress, last error and the recommended action). The monitor's **System & storage** card shows an Embedding baseline ring and tooltip, and its service strip shows the Embedding status badge; while the banner is visible, the monitor hides the service strip and the page header pill reports `检索暂停`. `GET /api/admin/system-status` is the lightweight read-only endpoint (admin auth, status fields only); `GET /api/admin/monitor` returns the same data under `system.index` (`embedding_status`, current/indexed model+dim, `last_rebuild_at`, `last_error`, `progress`, guidance).
- **Alerts**: `embedding_rebuild_required` (P1, `rebuild_required`/`rebuilding` and not recovered) and `embedding_rebuild_failed` (P1, `failed` with the error) are `AlertEvent` rules delivered through the existing `RunAlertEvaluation` audit `alert` + `alert_webhook_url` path; no new notification channel is added. Rebuild completion writes `embedding_rebuild_completed` and clears the alert condition. `alert_eval_seconds` and the per-evaluation audit are unchanged.
- **Rebuild command (service stopped)**: `sean maintenance index rebuild [--reembed]`.
  - Without `--reembed`: rebuild the index only (DB vectors are assumed to match the current model), for post-restore, corrupted or manually cleaned LanceDB; if DB rows carry a model/dim that differs from the active config, the command refuses and tells you to add `--reembed`.
  - With `--reembed`: for a model/dimension change or `embedding_status=rebuild_required`. Preflight test-embeds one text with the target `model_config` to verify the provider is reachable and returns the expected dimension; it then recomputes `knowledge_chunk` **and** `knowledge_version_chunk` rows whose model/dim is missing or mismatched in batches (default 64 rows per batch, `--batch-size` to change), updating the embedding BLOB and both columns and recording progress (`phase=db`). On failure it sets `embedding_status=failed`, keeps progress, and a rerun skips already-updated rows (version snapshots are recomputed too, so rollback keeps working).
  - Index rebuild: `data/lancedb` is atomically renamed to `lancedb.pre-rebuild-<UTC>` for troubleshooting/rollback, `knowledge_index_state` is cleared, the target `index_meta` and `embedding_status=rebuilding` (`phase=baseline_pending`) are written, and the command tells you to start SEAN.
  - Startup baseline: the worker creates the empty table, FTS and scalar indexes at the new dimension; reconcile's baseline indexes all active knowledge and clears stale rows. On success it writes `index_meta.built_at`, sets `embedding_status=ok`, clears `embedding_rebuild_required` and writes the `embedding_rebuild_completed` audit; on failure it sets `failed`, records the error and alerts.
  - Audits throughout: `embedding_rebuild_required`, `embedding_rebuild_started`, `embedding_rebuild_completed`, `embedding_rebuild_failed`; these do not replace the per-round `index_reconcile` audit. Old `lancedb.pre-rebuild-*` directories are never deleted automatically; remove them manually once the new index is verified.
- **After a backup restore**: databases and backups contain the DB only; after restoring, stop the service, run `sean maintenance index rebuild` to rebuild LanceDB (add `--reembed` if the restored vectors differ from the active model/dimension), then start the service and let the baseline finish. `pre-rebuild-*` and legacy `lancedb.old.*` directories are rollback anchors and are not auto-cleaned.

### Maintenance and recovery

All maintenance commands live in the existing `sean` binary (`sean maintenance ...`); **no new release binary or asset is added**, and `sean -stdio`, `sean -version`, `sean-eval` and `sean-migrate` keep their behaviour. Run maintenance with **SEAN stopped**: `VACUUM`, restore, index rebuild, `db prune-jobs` and offline LanceDB cleanup need an exclusive / stop-write window, and `vacuum` / `restore` / `rebuild` check for a running service / DB lock and tell you to stop SEAN; `legacy` is dry-run by default and only deletes with an explicit `--yes`. `VACUUM` and large LanceDB cleanup belong in a maintenance window, not alongside a running service.

| Command | What it does |
| ------- | ------------ |
| `sean maintenance db vacuum` | SQLite: `PRAGMA wal_checkpoint(TRUNCATE)` then `VACUUM`; PostgreSQL: `VACUUM (ANALYZE)`. Reclaims free pages after large deletions and shrinks the database file. |
| `sean maintenance db prune-jobs` | Optional pre-cleanup: merge/remove legacy periodic chains and prune expired one-shot terminal rows before starting the new version; the startup consolidation remains as an idempotent fallback; writes a `scheduler_legacy_cleanup` audit. |
| `sean maintenance backup restore <file>` | Stop-service restore of a `.db` or `.db.gz` backup: validates the gzip CRC and `PRAGMA quick_check`, saves the current DB as `sean.db.pre-restore-<UTC>`, removes stale WAL/SHM and swaps in the restored DB. Does not touch LanceDB; run `sean maintenance index rebuild` afterwards. |
| `sean maintenance legacy --dry-run\|--yes` | Whitelist cleanup of old upgrade artifacts (`pre-v*` directories, `sean.exe.before-*`, `sean.db.before-*`, `lancedb.old.*`). Dry-run by default; `--yes` only deletes when a recent, verified backup exists; writes a `legacy_cleanup` audit. |
| `sean maintenance index rebuild [--reembed]` | Rebuilds the derived LanceDB index; `--reembed` first recomputes DB vectors and version snapshots. See [Embedding model or dimension change](#embedding-model-or-dimension-change). |
| `python -m sean_worker.maintain --data-dir <data> --older-than-seconds 0 --delete-unverified --compact` | Offline LanceDB cleanup for the stop-write window (first full reclaim); `--stats` only prints JSON. See [LanceDB index lifecycle](#lancedb-index-lifecycle). |

**Backup and restore flow**

- Manual backups (admin console / `POST /api/admin/backup`) and scheduled backups share `RunBackup`: mutual exclusion (a concurrent request returns `409`), gzip compression, `backup_last_success_at`, an audit with original/compressed sizes and sha256, and an immediate prune on success; the returned `backup_path` is the `.db.gz` path. Legacy `.db` backups are still recognised, pruned and restorable.
- Restore steps: stop the service → `sean maintenance backup restore <file>` → `sean maintenance index rebuild` (add `--reembed` if the model/dimension differs from the restored DB) → start the service and wait for the baseline → verify with `/ready` and retrieval smoke. The monthly restore drill continues: validate gzip, SQLite integrity, row counts and the latest backup sha256.
- Rolling back to an old binary is a temporary stopgap only: old versions cannot read or prune `.db.gz` (decompress manually and keep a `.db`), and they re-create duplicate periodic chains on startup; schema v5 tables/columns are ignored by old code, but return to the new version as soon as possible.

**One-time upgrade reclaim (summary)**: stop old instances and copy `sean.db` (including WAL/SHM, and optionally `data/lancedb` as a rollback anchor) → start the new version to run schema v5 and the scheduler merge → in a maintenance window with the service stopped run `sean maintenance db vacuum` and the offline LanceDB cleanup → once a new backup verifies, run `sean maintenance legacy --dry-run` then `--yes` → start and run one manual backup to confirm count / total size match the config → verify (one pending chain per periodic job, idle reconcile produces no `/index`, retrieval works).

### Observability and alerts

The monitor aggregate (`GET /api/admin/monitor`) adds:

- a `storage` block — database / WAL size, backup count / total size / last success, scheduler pending chains by `job_type`, `scheduler.recent_runs`, index dirty / stale counts and LanceDB version / fragments / size;
- a `system.index` block — embedding rebuild state, current / indexed model+dim, `last_rebuild_at`, `last_error`, `progress` and guidance;
- `scheduler.recent_runs` — recent per-run records (newest first, filterable by `job_type`; with `scheduler_run_history_enabled=false` no new history is written, while queue state still shows).

`/metrics` adds the following (`sean_retention_deleted_total` is a counter, the rest are gauges):

| Metric | Meaning |
| ------ | ------- |
| `sean_scheduler_job_rows{job_type,status}` | Job rows by type / status |
| `sean_scheduler_pending_chains{job_type}` | Pending chains per job type (periodic jobs should stay ≤1) |
| `sean_scheduler_terminal_rows` | Total one-shot terminal history rows |
| `sean_scheduler_runs_total{job_type,status}` | Per-run history counts |
| `sean_db_size_bytes{file="db\|wal\|shm"}` | SQLite file / WAL / SHM sizes |
| `sean_backup_count`, `sean_backup_size_bytes`, `sean_backup_last_success_timestamp_seconds` | Backup count / total size / last success |
| `sean_lancedb_versions`, `sean_lancedb_fragments`, `sean_lancedb_size_bytes` | LanceDB versions / fragments / directory size (from `lance_stats`, not scanned on scrape) |
| `sean_index_dirty_count`, `sean_index_stale_count` | Pending index writes / stale entries to clean |
| `sean_retention_deleted_total{table}` | Cumulative rows deleted per table |
| `sean_embedding_status`, `sean_embedding_rebuild_required`, `sean_embedding_rebuild_progress_percent` | Embedding rebuild state (0=ok, 1=required, 2=rebuilding, 3=failed), whether a rebuild is required, and progress |

Alert rules (`EvaluateAlerts`; existing `alert_eval_seconds` cadence and per-evaluation audit behaviour are unchanged, with no dedupe/noise reduction):

- `scheduler_duplicate_chains` (P1) — any periodic job with >1 pending chain, or signs the partial unique index was bypassed;
- `scheduler_job_history` (P2) — terminal rows above the threshold (e.g. 50k) or rows older than retention still present;
- `index_reconcile_backlog` (P2) — dirty + stale above the threshold (e.g. 100), or repeated failures / no success for 2× the reconcile interval;
- `vector_maintenance_stale` (P2) — last successful maintenance older than 2× the maintenance interval, or non-empty `last_maintenance.error`;
- `backup_total_exceeded` (P2) — only when `backup_max_total_mb > 0`, total size above the cap, or count above `backup_keep` (pruning failed);
- `embedding_rebuild_required` (P1) / `embedding_rebuild_failed` (P1) — rebuild state not recovered / failed, with current and target model/dim, error and guidance in the message, delivered via the existing webhook + audit path;
- `sqlite_freelist_high` (P2, optional) — freelist above 25% and above 64MB;
- existing `backup_stale` (26h rule) and `queue_backlog` (threshold 500) are kept; thresholds and `alert_eval_seconds` are unchanged, and `index_reconcile` still writes one audit per round.

### Python worker

The Go server launches `python -m sean_worker` in embedded mode and passes `SEAN_DATA_DIR`, `SEAN_WORKER_ADDR`, `EMBEDDING_DIM` and cache directories. The worker reads:

| Variable | Default | Description |
| -------- | ------- | ----------- |
| `SEAN_DATA_DIR` | `data` | Shared data directory (also for evidence files) |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | Listen address for the FastAPI worker |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB directory |
| `EMBEDDING_DIM` | `64` | Vector dimension (must match the Go side) |
| `SEAN_VECTOR_CLEANUP_OLDER_THAN` | `1h` | Default version-retention window for `/maintain` and `python -m sean_worker.maintain` (integer seconds or duration; `0` is for offline full cleanup only) |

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

`sean-eval` only calls `POST /api/agent/search` and writes local artifacts; it does not submit feedback or modify knowledge.

<br/>

## FAQ

**Does SEAN store my raw chat sessions?**
No. It stores distilled conclusions, knowledge candidates and source evidence. Raw agent conversations are not persisted or replayed.

**How is this different from a vector database?**
A vector database returns chunks. SEAN adds identity, ACL prefiltering, evidence, quality gating, lifecycle states, versioned publication and audit around the retrieval step.

**What actually gets auto-published?**
A candidate must pass the automatic quality gate (fields, owner, verifiable evidence chain, confidence, secrets, high-risk topics, expiry). Depending on the observation window, it becomes `observed` first and is promoted to `active` later. Anything uncertain becomes a review ticket instead. Failed auto-publish attempts can trip the global circuit breaker, and repeated conflict/duplicate outcomes in one session can open that session's auto-publish breaker (applied to distillation, `propose_knowledge` and observation promotion when a session is available), holding later publishable candidates as `provisional` for review.

`propose_knowledge` never fabricates evidence: the server verifies caller evidence against an internal chunk/source document or turn digest, and self-attested or mismatched evidence stays `provisional` for review. Caller-supplied `confidence` is capped at the server publish threshold and cannot bypass evidence verification.

**Why does a review ticket mention LLM availability or reusability confidence?**
Distillation has a separate reusability gate. Review tickets name the actual cause instead of using a combined “LLM unavailable or low confidence” message:

- `LLM not configured`, `LLM call failed` or `LLM daily budget exhausted` means deterministic extraction was used and the item was held for review.
- `reusable_confidence X is below threshold Y` means the LLM succeeded but judged the conclusion insufficiently reusable for auto-publication. The ticket shows both the observed value and the threshold, and can list the independent `confidence` threshold failure alongside it.

When `LLM call failed` appears, server logs contain a `sean: distill LLM call failed (...)` line with a flattened, length-limited error summary. Prompts, turn content and API keys are not written to tickets.

**How does knowledge version rollback work?**
Every saved version stores a chunk snapshot (`knowledge_version_chunk`) in the same transaction as its `knowledge_version` row. `POST /api/admin/knowledge/{id}/rollback` with `{"version": N}` restores the target version's title, summary, status, version number and chunks; original chunk ids are kept so evidence links stay valid. An `active` target is re-indexed and republished to the LLM-Wiki, while any other target is removed from the search index. Version status `published` maps to `active`, and `rejected`/`expired` versions restore as `provisional`. Rollback does **not** restore `project_id`, `knowledge_domain`, `valid_to` or `confidence` (the version table does not record them), and versions newer than the target are trimmed so the chain stays contiguous; each rollback writes a `knowledge_version_rollback` audit event with the from/to versions. Legacy versions without a chunk snapshot fall back to restoring metadata and rebuilding chunk 0 from the restored summary (re-embedded) while keeping the other current chunks.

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
SEAN/
├─ cmd/sean/                 entry point: HTTP, MCP, stdio, worker lifecycle, maintenance subcommands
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
│  ├─ sean_worker/           Docling + LanceDB worker (including the maintain offline module)
│  └─ tests/                 worker smoke/unit tests + fake Docling
├─ scripts/                  detached start/stop scripts + Windows D-drive dev helpers
├─ integrations/
│  ├─ dsh-turn-hook/         DSH Host plugin: automatic turn-end capture via /api/events/turn-concluded
│  ├─ agent-turn-hook/       Cross-platform turn-end collector (Claude Code, Codex, Cursor, Trae, CodeBuddy/WorkBuddy, ...)
│  └─ agent-adapters/        Cross-platform rule files, Wiki-Hint/feedback hooks, HTTP client and contract selftest
├─ .github/workflows/ci.yml  Go + Python worker CI
├─ .github/workflows/pg-ci.yml  PostgreSQL integration CI
├─ .env.example
├─ docker-compose.yml
├─ Dockerfile
├─ Makefile
├─ requirements.txt
├─ CHANGELOG.md
├─ RELEASING.md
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
- ✅ **M1.5 Web admin console** — fluid full-width layout; monitor-first dashboard (12 KPIs, 8 quality rings, 6 system rings, detail groups) and a five-tab configuration workspace (13 groups, 121 fields; search and unsaved-change guards); sources, API keys, ACLs, knowledge, LLM-Wiki browser, review, audit and the Agent integration guide
- ✅ **Operations hardening** — Prometheus `/metrics`, Docker / Compose, CI, schema versioning and legacy SQLite migration
- ⚪ **M2** — lightweight code index, `search_code`, `analyze_change_impact`, engineering change analysis; the five FDE workflows (R&amp;D analysis, delivery prep, implementation, after-sales, retrospective)
- ⚪ **M3+** — enterprise communication connectors, Ontology, chat archive / review, AGI customer-service persona, SSO, complex code graph, GNN and Reverie cyclic activation

**Known boundaries**

- `search_code` and `analyze_change_impact` are deferred to M2 and return `E3001` in M1.
- The automatic quality gate is intentionally conservative: required fields, owner, evidence authenticity chain, confidence, secret patterns, high-risk topics and expiry. Proposals need at least one verified evidence chain (internal chunk/source or turn digest); self-attested, tampered or cross-ACL evidence stays `provisional`. Full domain-specific exception lists and automatic rollback heuristics are still being expanded.
- Alert delivery is webhook + audit only in v1.0.0 (email/SMS channels are not included); application log file rotation is deployment-configurable.
- Storage governance: SQLite / PostgreSQL is the vector source of truth and LanceDB is a derived index (not included in database backups, rebuildable); `knowledge_version_chunk` still keeps its embedding snapshot and non-searchable chunks keep their vectors (C1/C2 are not part of this release); the ANN vector index is off by default. Rolling back to an old binary is a temporary stopgap only.
- Wiki rollback has library, API and UI entries. Conflict detection, low-confidence down-weighting, expiry filtering in search, semantic dedupe and per-session single-flight/gap handling are implemented (R-03 / R-09). SNN relatedness scoring was introduced in v1.0.2 and defaults to weight 0.37 since v1.1.0 (existing saved configs keep their value).
- Hebbian co-occurrence learning (`implicit_cooccur`, capped at 0.9, 30-day decay), feedback learning (`feedback_cooccur`, off by default, recomputed idempotently from current feedback), manual links and `structure` edges from multi-page imports (adjacent pages 0.6; single-page/embedded imports keep the legacy single-knowledge behaviour) are implemented. Wiki links, Ontology and other explicit edge sources remain future work.
- SNN-V evaluation tooling, online A/B reporting and AUC usage/Wiki-Hint metrics are implemented; exact `hint_id` attribution is added. SNN relatedness weight defaults to 0.37.
- LLM distillation and semantic embeddings are optional; deterministic extraction and hash embeddings are the development fallbacks.
- PostgreSQL uses the same portable schema (with the `BLOB → BYTEA` dialect rewrite) and is covered by the PG CI and integration test (`POSTGRES_DSN`); `sean-migrate` copies an existing SQLite database to PostgreSQL.
- R-08 now uses unified LLM budget accounting (distillation, conflict resolution, Wiki-M, taxonomy; failures/retries charged via usage or estimates; cache hits cost 0 provider tokens) and adds a daily call limit plus per-project/per-domain token limits. The session breaker covers distillation, `propose_knowledge` and observation promotion when a session is available. Budget counters are not strictly atomic across multiple instances. R-09's default gap policy is `wait`; `skip` remains explicitly available. R-11 fails safe to active knowledge only and marks `degraded` when no `session_id` is supplied. Wiki-M supports all seven Patch types (Create/Update/Link/Correct/Conflict/Expire/Merge), impact analysis, optimistic locking and rollback; the full run-level API/Web operations view remains simplified. Dynamic `role_binding` is live at runtime; HTTP `propose_knowledge` still writes only to the key's own ACL. R-05/R-12 PostgreSQL end-to-end evidence remains deferred; see [Maintenance and recovery](#maintenance-and-recovery) for the backup/restore flow.

<br/>

## Contributing

Issues and PRs are welcome. Release steps and the release-notes policy are in [RELEASING.md](RELEASING.md). This repository contains engineering code, tests, runtime configuration and development progress only. Technical designs, requirement briefs, architecture diagrams and design-to-implementation mappings are maintained outside this repository and must not be committed or pushed here. Keep design copies out of pull requests, and run the Go and Python checks above before submitting.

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
