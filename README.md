# SEAN — Spiking Emergence Associative Network

SEAN is an agent-facing shared-memory service. The M1 implementation uses a Go HTTP/MCP service plus a local Python worker that runs **Docling** for document parsing and **LanceDB** for hybrid retrieval.

Current capabilities:

- API-key + Casbin authorization, Web admin sessions, ACL policies and key lifecycle
- Docling parsing of PDF/Office/images/audio, with page/segment locators kept as evidence
- LanceDB hybrid retrieval (vector + full-text) with server-side ACL prefiltering
- optional OpenAI-compatible embedding and LLM distillation providers
- Git-backed LLM-Wiki node store with version history and rollback
- per-turn conclusion events, distillation, quality gate and knowledge publication
- persistent job scheduler with retry/backoff and a workflow state machine
- MCP `search_knowledge` and `propose_knowledge` over Streamable HTTP (`/mcp`) or stdio (`-stdio`)
- offline embedded admin console at `/admin/`, including a live operations monitor overview (service/lifecycle health, MCP counters, knowledge and pipeline distributions, SNN activation traces, circuit breaker, daily distillation quota, reconciliation and audit timeline)

Design documents are intentionally kept outside this repository. This repository contains only the engineering implementation.

## Requirements

- Go 1.27.3 or newer (see `go.mod`)
- Python 3.10+ with `requirements.txt` installed (Docling pulls PyTorch/OpenCV; plan disk/time accordingly)
- `git` on `PATH` for the LLM-Wiki store
- SQLite is embedded. PostgreSQL is optional via `pgx`.

## Install

```powershell
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt
go build -trimpath -ldflags "-s -w" -o sean.exe ./cmd/sean
```

## 本机 D 盘环境（Windows）

本机工具链、数据库与各类缓存统一放在 `D:\SEAN\runtime`：

| 组件 | 位置 |
|---|---|
| Go 1.27.3 | `D:\SEAN\runtime\go\go` |
| Python 3.11 | `D:\SEAN\runtime\python\cpython-3.11.13-windows-x86_64-none` |
| PostgreSQL 16.4 | `D:\SEAN\runtime\postgres\pgsql`，数据目录 `D:\SEAN\runtime\postgres\data` |
| 各类缓存 | `D:\SEAN\runtime\cache`（uv/pip/HF/torch/transformers/go-build/gomod） |
| 应用数据 | `D:\GitWorks\SEAN\data`（SQLite、`lancedb/`、快照） |

快速载入会话环境变量：`. .\scripts\env-d.ps1`。PostgreSQL 生命周期：`.\scripts\postgres-d.ps1 start|stop|status|init`。

本机 PostgreSQL 已初始化：`initdb -D D:\SEAN\runtime\postgres\data -U postgres -E UTF8 --locale=C`，端口 `5432`，业务库 `sean`。用 PostgreSQL 运行 SEAN：

```powershell
$env:DB_BACKEND = "postgres"
$env:POSTGRES_DSN = "postgres://postgres@127.0.0.1:5432/sean?sslmode=disable"
$env:SEAN_DATA_DIR = "D:\GitWorks\SEAN\data"
.\sean.exe
```

首次执行 `.\scripts\postgres-d.ps1 start` 后可用 `psql` 检查业务表；Go/Python/LanceDB/torch 等缓存已通过 `SEAN_CACHE_DIR` 及进程级环境变量固定到 D 盘。

如需开机自启，可在**管理员 PowerShell** 中注册服务：`D:\SEAN\runtime\postgres\pgsql\bin\pg_ctl.exe register -N postgresql-sean-16 -D D:\SEAN\runtime\postgres\data -o "-p 5432"`（当前自动化会话无服务管理器权限，故未代为注册）。

## Quick start

```powershell
$env:SEAN_DATA_DIR = "D:\sean-data"
.\sean.exe
```

The server listens on `:8000`. With the default `SEARCH_BACKEND=lancedb` it starts the Python worker automatically (or health-checks an already running one). The first start writes an admin API key to `%SEAN_DATA_DIR%\bootstrap_admin_key.txt` (0600). Open <http://127.0.0.1:8000/admin/> and sign in with that key.

## MCP clients

Streamable HTTP endpoint: `http://127.0.0.1:8000/mcp` with `Authorization: Bearer sean_...`.

stdio:

```json
{
  "mcpServers": {
    "sean": {
      "command": "D:\\path\\to\\sean.exe",
      "args": ["-stdio"],
      "env": { "SEAN_API_KEY": "sean_...", "SEAN_DATA_DIR": "D:\\sean-data" }
    }
  }
}
```

Enabled tools: `search_knowledge`, `propose_knowledge`. `search_code` and `analyze_change_impact` return `E3001` (M2).

## HTTP API

| Method | Path | Purpose |
|---|---|---|
| GET | `/health`, `/ready` | liveness / readiness |
| POST/DELETE | `/api/admin/session` | admin login/logout (HttpOnly session cookie) |
| GET | `/api/admin/me` | current admin session |
| GET/POST | `/api/admin/api-keys` | list/create agent API keys |
| POST | `/api/admin/api-keys/{id}/revoke` | revoke a key and its sessions |
| GET/POST | `/api/admin/acl-policies` | list/create ACL policies |
| POST | `/api/admin/role-bindings` | change a key's role/ACL |
| GET | `/api/sources` | list source documents |
| POST | `/api/sources/import` | upload files (`multipart files`) or JSON `source_url` |
| GET | `/api/sources/imports/{id}` | import job status |
| POST | `/api/sources/{id}/reindex` | enqueue re-import |
| GET | `/api/knowledge`, `/api/knowledge/{id}` | list / detail + chunks + evidence |
| POST | `/api/knowledge` | submit a knowledge candidate |
| GET/POST | `/api/config/mvp` | seeded tunable weights and thresholds |
| GET/POST | `/api/config/activation` | activation settings per scope |
| GET | `/api/audit` | append-only audit log |
| GET | `/api/review/tickets` | human-review decision tickets |
| POST | `/api/review/tickets/{id}/approve` / `reject` | resolve a review ticket |
| GET | `/api/activation/traces` | recent SNN activation traces |
| GET | `/api/admin/monitor` | aggregated runtime monitoring overview |
| POST | `/api/events/turn-concluded` | per-turn conclusion event entry |
| `/mcp` | Streamable HTTP MCP endpoint |

Errors use `{"error":{"code":"E...","message":"..."}}`.

## Configuration

| Environment | Default | Notes |
|---|---|---|
| `SEAN_ADDR` | `:8000` | HTTP listen address |
| `SEAN_DATA_DIR` | `data` | raw files, bootstrap key, LanceDB, wiki |
| `DB_BACKEND` | `sqlite` | `sqlite` or `postgres` |
| `SQLITE_PATH` | `<data>/sean.db` | SQLite file |
| `POSTGRES_DSN` | — | required with PostgreSQL |
| `SEARCH_BACKEND` | `lancedb` | `lancedb` primary; `embedded` is a dev-only in-process fallback |
| `SEAN_WORKER_MODE` | `embedded` | `embedded` starts the Python worker; `external` only health-checks |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | worker host:port |
| `SEAN_PYTHON` | `python` | Python executable |
| `SEAN_PYTHONPATH` | `python` | directory containing `sean_worker` |
| `EMBEDDING_DIM` | `64` | vector dimension; must match the embedding model |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB storage |
| `EMBEDDING_API_BASE` / `_KEY` / `EMBEDDING_MODEL` | — | OpenAI-compatible embeddings; empty falls back to hash embeddings for dev |
| `LLM_API_BASE` / `_KEY` / `LLM_MODEL` | — | OpenAI-compatible chat completions for distillation |
| `MVP_CONFIG_SEED` | random | reproducible seeded defaults |
| `SEAN_BOOTSTRAP_KEY` | generated | optional fixed bootstrap admin key |
| `SEAN_API_KEY` | — | agent key for `-stdio` MCP |
| `SEAN_SCHEDULER_MAX_ATTEMPTS` / `_BASE_BACKOFF` / `_MAX_BACKOFF` / `_SCAN_INTERVAL` | 5 / 1s / 1m / 1s | job retry policy |

`SEARCH_BACKEND=embedded` keeps the previous pure-Go hash/BM25 path only for offline development; production uses the Docling/LanceDB worker.

## Packages

- `cmd/sean` — executable (HTTP + MCP + stdio) and worker lifecycle
- `internal/auth` — API keys, Argon2id, Casbin roles/scopes, sessions
- `internal/store` — portable schema and SQL persistence (SQLite/PostgreSQL)
- `internal/service` — ingestion, retrieval, activation, distillation, quality gate, wiki publish
- `internal/bridge`, `internal/backend` — worker HTTP client and backend abstractions
- `internal/embedding`, `internal/llm` — embedding and LLM providers
- `internal/wiki` — Git-backed node store
- `internal/scheduler` — persistent retry executor and workflow state machine
- `internal/worker` — Python sidecar process management
- `internal/search`, `internal/activation` — embedded fallback scoring and SNN core
- `internal/ingest` — dev-only fallback parsers
- `internal/api`, `internal/web` — HTTP/MCP routes and embedded admin UI
- `python/sean_worker` — Docling + LanceDB worker

## Development

```powershell
go test ./...
go vet ./...
.\.venv\Scripts\python.exe python/tests/smoke_test.py
```

## Current boundaries

- Distillation uses the configured LLM when `LLM_API_BASE` is set; otherwise a deterministic extraction is used.
- The quality gate enforces required fields, owner, evidence, confidence, secret detection and expiry, creates a `decision_ticket` for uncertain candidates, and exposes `/api/review/tickets` for approve/reject. Full multi-domain exception rules (contract/amount/security topics) and automatic rollback heuristics are still being expanded.
- SNN self-reinforcement guard is enforced at activation-edge creation and, when `session_id` is supplied to search, at activation-seed selection.
- PostgreSQL shares the portable schema (`BLOB` is rewritten to `BYTEA`); a live PostgreSQL integration test is not yet part of CI.
- The scheduler requeues jobs left `running` beyond `SEAN_SCHEDULER_STALE_RUNNING_AFTER` (default 30s).

## License

AGPL-3.0. See [LICENSE](LICENSE).
