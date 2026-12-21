# SEAN — Spiking Emergence Associative Network

SEAN is a Go-native implementation of an **agent-facing shared memory service**. The first implementation slice covers:

- API-key + Casbin authorization, Web admin sessions, ACL policies and key lifecycle
- text/HTML/DOCX/XLSX/PDF ingestion with chunking and a Web/HTTP import API
- an embedded hybrid retriever (hash embeddings + BM25) and optional spreading-activation expansion
- per-turn conclusion events, quality gate, heuristic distillation and searchable knowledge
- MCP `search_knowledge` and `propose_knowledge` over Streamable HTTP (`/mcp`) or stdio (`-stdio`)
- an offline embedded admin console at `/admin/`

Design documents are intentionally kept outside this repository. This repository contains only the engineering implementation.

## Requirements

- Go 1.27.3 or newer (see `go.mod`)
- SQLite is embedded and needs no external service. PostgreSQL is optional via `pgx`.
- No CGO or system database client is required for SQLite (`modernc.org/sqlite`).

## Quick start

```powershell
$env:SEAN_DATA_DIR = "D:\sean-data"
go build -trimpath -ldflags "-s -w" -o sean.exe ./cmd/sean
.\sean.exe
```

The server listens on `:8000` by default. On first start it generates an admin API key and writes it to `%SEAN_DATA_DIR%\bootstrap_admin_key.txt` (permissions 0600). Open <http://127.0.0.1:8000/admin/>, sign in with that key, then create a normal API key for an Agent.

Example for an agent key (the plaintext key is returned only once):

```powershell
$admin = Get-Content "$env:SEAN_DATA_DIR\bootstrap_admin_key.txt" -Raw
$headers = @{ Authorization = "Bearer $($admin.Trim())" }
$acl = (Invoke-RestMethod http://127.0.0.1:8000/api/admin/acl-policies -Headers $headers).items[0].id
$body = @{ name='my-agent'; role='rd-agent'; acl_policy_id=$acl; scopes=@('*') } | ConvertTo-Json
Invoke-RestMethod http://127.0.0.1:8000/api/admin/api-keys -Method Post -Headers $headers -ContentType 'application/json' -Body $body
```

## MCP clients

### Streamable HTTP

Endpoint: `http://127.0.0.1:8000/mcp` with `Authorization: Bearer sean_...` and `Accept: application/json, text/event-stream`.

### stdio

```json
{
  "mcpServers": {
    "sean": {
      "command": "D:\\path\\to\\sean.exe",
      "args": ["-stdio"],
      "env": {
        "SEAN_API_KEY": "sean_...",
        "SEAN_DATA_DIR": "D:\\sean-data",
        "SEAN_ADDR": ":8000"
      }
    }
  }
}
```

`SEAN_API_KEY` is the Agent's API key. In stdio mode the process uses the same data directory as the HTTP server; only one process should normally write to one SQLite data directory.

M1 tools: `search_knowledge`, `propose_knowledge` are enabled. `search_code` and `analyze_change_impact` are present but return `E3001` (deferred to M2).

## HTTP API

| Method | Path | Purpose |
|---|---|---|
| GET | `/health`, `/ready` | liveness / readiness |
| POST/DELETE | `/api/admin/session` | Web admin login/logout (HttpOnly session cookie) |
| GET | `/api/admin/me` | current admin session |
| GET/POST | `/api/admin/api-keys` | list/create agent API keys |
| POST | `/api/admin/api-keys/{id}/revoke` | revoke a key and its sessions |
| GET/POST | `/api/admin/acl-policies` | list/create ACL policies |
| POST | `/api/admin/role-bindings` | change a key's role/ACL |
| GET | `/api/sources` | list imported source documents |
| POST | `/api/sources/import` | upload files (multipart `files`) or JSON `source_url` |
| GET | `/api/sources/imports/{id}` | import job status |
| POST | `/api/sources/{id}/reindex` | enqueue a re-import |
| GET | `/api/knowledge`, `/api/knowledge/{id}` | list / detail + chunks + evidence |
| POST | `/api/knowledge` | submit a knowledge candidate |
| GET/POST | `/api/config/mvp` | seeded tunable weights and thresholds |
| GET/POST | `/api/config/activation` | global/project/domain activation settings |
| GET | `/api/audit` | append-only audit log |
| POST | `/api/events/turn-concluded` | per-turn conclusion event entry for Agents |
| `/mcp` | Streamable HTTP MCP endpoint |

All API errors have the shape `{"error":{"code":"E...","message":"..."}}`.

## Configuration

| Environment | Default | Notes |
|---|---|---|
| `SEAN_ADDR` | `:8000` | HTTP listen address |
| `SEAN_DATA_DIR` | `data` | raw source files, bootstrap key |
| `DB_BACKEND` | `sqlite` | `sqlite` or `postgres`; both are implemented drivers |
| `SQLITE_PATH` | `<data>/sean.db` | SQLite file |
| `POSTGRES_DSN` | — | required with PostgreSQL |
| `SEARCH_BACKEND` | `embedded` | M1 Go-native hybrid index; other backends return an explicit unsupported error |
| `EMBEDDING_DIM` | `64` | dimension of deterministic hash embeddings |
| `MVP_CONFIG_SEED` | random at first start | reproducible seeded defaults for tunable weights/thresholds |
| `SEAN_BOOTSTRAP_KEY` | generated | optional fixed bootstrap admin key (for automated installs) |
| `SEAN_API_KEY` | — | Agent key for `-stdio` MCP mode |

`DB_BACKEND=postgres` requires a reachable database. The same portable schema is applied on startup. For SQLite, WAL and foreign keys are enabled.

## Current M1 implementation boundaries

- The Go build uses an in-process hybrid search index backed by SQLite instead of LanceDB, so one binary works on Windows/Linux/macOS without a runtime sidecar. `SearchBackend` is kept as an interface; LanceDB/sqlite-vec/FAISS adapters are deferred.
- Parsing is pure Go for txt/md/csv/json/html/docx/xlsx/pdf. Image/audio OCR/ASR and legacy Office formats return `ErrUnsupported`; the full Docling layout pipeline is not part of this slice.
- Distillation is currently deterministic/heuristic and does not call an external LLM yet. Evidence, quality gate, version rows, hashes and audit are implemented.
- LLM-Wiki publication is represented by knowledge/version rows and chunks in the database. A bare-Git mirror is not written yet.
- The Go service currently runs the import and turn-event workers in-process; a full APScheduler/LangGraph-compatible workflow engine is future work.
- Activation propagation, configurable parameters, three-layer-ready storage model (DB edges now; memory graph is rebuilt per query) and hash-based embedding are implemented.

## Development

```powershell
go test ./...
go vet ./...
go build -trimpath -ldflags "-s -w" -o sean.exe ./cmd/sean
```

Package map:

- `cmd/sean` — executable (HTTP server or MCP stdio)
- `internal/auth` — API keys, Argon2id, Casbin roles/scopes, sessions
- `internal/store` — portable schema and SQL persistence (SQLite/PostgreSQL)
- `internal/service` — ingestion orchestration, retrieval, activation, quality gate, turn events, proposals
- `internal/search` / `internal/activation` — dependency-free hybrid scoring and spreading-activation core
- `internal/ingest` — document parsing and chunking
- `internal/api` — HTTP routes, admin API, MCP tools and embedded UI
- `internal/web` — offline admin HTML/CSS/JS

## License

AGPL-3.0. See [LICENSE](LICENSE).
