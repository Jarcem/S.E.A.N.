# SEAN Agent adapters: Antigravity and Muse Code

> Repository directory: `integrations/client-adapters/`. Admin console entry: **Agent 适配器** (Agent adapters) in the sidebar.

Stdlib-only (Python 3.8+, no third-party packages) local HTTP adapters for client
agents whose native hook protocol is awkward to point directly at the existing
collector. Each native hook `curl`s its raw JSON payload to the adapter; the
adapter filters/normalizes it and then invokes
`../agent-turn-hook/sean_turn_hook.py` as a subprocess to post the normalized
turn to SEAN. The collector and the SEAN server are unchanged.

## Managed lifecycle (default off; manual start/stop)

The SEAN server manages both adapters as optional local services. They are
**never started automatically**: not at SEAN boot and not after an auto-restart.
An administrator starts and stops them in the admin console under
**Agent 适配器** in the sidebar → **手动启停**, or through the admin API:

```bash
# Status for all adapters (any authenticated admin; never returns keys)
curl -sS -H "Authorization: Bearer $ADMIN_KEY" http://127.0.0.1:8000/api/admin/adapters

# Start antigravity. omit api_key when SEAN_ADAPTER_AGENT_KEY/SEAN_AGENT_KEY is set
curl -sS -X POST -H "Authorization: Bearer $ADMIN_KEY" -H 'Content-Type: application/json' \
  -d '{"api_key":"<rd-agent-key>"}' \
  http://127.0.0.1:8000/api/admin/adapters/antigravity/start

# Stop (idempotent)
curl -sS -X POST -H "Authorization: Bearer $ADMIN_KEY" -H 'Content-Type: application/json' \
  -d '{}' http://127.0.0.1:8000/api/admin/adapters/antigravity/stop
```

- Start/stop require `admin` + `system/*` `maintain` and write
  `adapter_start` / `adapter_stop` audit events (no keys in details). Listing
  only requires an authenticated admin.
- A one-time `api_key` in the start body is passed only to the adapter child
  environment; it is not persisted, returned, logged or written to audit. After
  a stop, a request-only key is forgotten.
- When SEAN exits or auto-restarts, running adapters are stopped. After a SEAN
  restart both adapters are stopped until an administrator starts them again.
- The manager passes `--parent-pid <SEAN pid>` so an adapter exits if its SEAN
  parent disappears (POSIX watchdog; skipped where unsupported).
- Environment variables: `SEAN_CLIENT_ADAPTERS_DIR` (auto-detected from the
  repo/cwd when unset), `SEAN_ADAPTER_ANTIGRAVITY_ADDR` (default
  `127.0.0.1:18080`), `SEAN_ADAPTER_MUSE_ADDR` (default `127.0.0.1:18081`),
  `SEAN_ADAPTER_BASE_URL` (default derived from `SEAN_ADDR`),
  `SEAN_ADAPTER_AGENT_KEY` (falls back to `SEAN_AGENT_KEY`), and
  `SEAN_PYTHON` (falls back from `python` to `python3` when resolving).
- Managed adapters are restricted to loopback listeners with an explicit port
  (`127.0.0.1`, `localhost` or `::1`). Non-loopback addresses are rejected.
- `SEAN_CLIENT_ADAPTERS_DIR` is needed when the SEAN binary does not run from a
  repository checkout (the Docker image copies both integration directories).
  The manager also requires `../agent-turn-hook/sean_turn_hook.py`.
- Managed runs leave `--state-file` unset, so the collector uses its default
  `~/.cache/sean-turn-hook/state.json`. The standalone examples below pass
  separate state files; use one choice consistently for a given platform label.

## Which key does the adapter use?

The one-time console input and `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY` expect an
**Agent platform `rd-agent` key** (target ACL + at least `propose`; typically
`search, read, propose` when the same key is also used for MCP). This is the same
key type you give to the Agent platform for `/mcp` — **not** the SEAN platform
bootstrap/admin key (`admin` role; `SEAN_BOOTSTRAP_KEY` or
`<SEAN_DATA_DIR>/bootstrap_admin_key.txt`), which is only for the administrator
and the admin console.

- Reusing the Agent platform's `rd-agent` key for its adapter is fine.
- A dedicated adapter key is also an `rd-agent` key with the **same ACL** and at
  least `propose`. A `turn-concluded` `session_id` is bound to the submitting
  key's ACL policy (not the key ID), so same-ACL keys work; different ACLs on one
  `session_id` return 409.
- Client hooks never carry the key; only the local adapter process holds it.
- All SEAN keys share one string format; distinguish them by name/owner/role/ACL/
  scopes in the API Key page (suggested names: `admin-bootstrap`,
  `agent-antigravity-mcp`, `adapter-antigravity-forward`).

## Files

| Path | Purpose |
|---|---|
| `run_adapter.py` | CLI entry point, HTTP server lifecycle, signals, parent watchdog |
| `common.py` | Shared logging, key loading, child env, collector runner, HTTP routing |
| `antigravity.py` | Strict Stop filtering, transcript extraction, generic collector forwarding |
| `muse.py` | Raw Stop forwarding through the collector claude-code extractor |
| `tests/test_adapters.py` | End-to-end tests with a fake collector (stdlib `unittest`) |

## Run

```bash
export SEAN_AGENT_KEY="..."   # required for real forwarding; never logged

# Antigravity (default listen 127.0.0.1:18080)
python3 integrations/client-adapters/run_adapter.py \
  --client antigravity \
  --listen 127.0.0.1:18080 \
  --collector "$PWD/integrations/agent-turn-hook/sean_turn_hook.py" \
  --base-url http://127.0.0.1:8000 \
  --state-file ~/.cache/sean-turn-hook/antigravity-state.json

# Muse Code (default listen 127.0.0.1:18081)
python3 integrations/client-adapters/run_adapter.py \
  --client muse \
  --listen 127.0.0.1:18081 \
  --collector "$PWD/integrations/agent-turn-hook/sean_turn_hook.py" \
  --base-url http://127.0.0.1:8000 \
  --state-file ~/.cache/sean-turn-hook/muse-state.json
```

Options:

- `--listen HOST:PORT` defaults to `127.0.0.1:18080` (antigravity) or
  `127.0.0.1:18081` (muse). `PORT=0` picks a free port and logs the bound URL to stderr.
- `--collector PATH` defaults to `../agent-turn-hook/sean_turn_hook.py` relative to the script.
- `--base-url URL` defaults to `SEAN_BASE_URL` or `http://127.0.0.1:8000`.
- `--key-file PATH` is read (stripped) only when `SEAN_AGENT_KEY` is empty. The
  resolved key is passed to the collector only via the `SEAN_AGENT_KEY` child
  environment variable, never on the command line or in logs/health output.
- `--parent-pid PID` starts a daemon watchdog that checks process liveness about
  every 2s (POSIX `os.kill(pid, 0)`) and exits 0 when the parent is gone.
- `--transcript-wait SECONDS` controls Antigravity transcript polling (default 3.0; 0 disables).
- `--state-file PATH` is forwarded to the collector to keep contiguous `turn_seq`.

All logs go to stderr. The adapter writes nothing to stdout.

## HTTP protocol

| Method and path | Behaviour |
|---|---|
| `GET /healthz` | `200 application/json`: `{"ok": true, "client": "...", "collector_ok": bool, "key_configured": bool, "base_url": "..."}` |
| `POST /v1/hooks/antigravity/stop` (antigravity only) | Always `200 application/json` with body exactly `{}` |
| `POST /v1/hooks/muse/stop` (muse only) | Always `200` with empty body and `Content-Length: 0` |
| Any other path | `404` |
| Wrong method on a known path | `405` |

Request bodies are capped at 1 MiB (1,048,576 bytes). Larger bodies are skipped
without forwarding, but still receive the endpoint success response.

Native hook wiring examples (run the adapter as a background service, then configure
the client hook to call it):

```bash
# Antigravity Stop hook command (stdin payload is forwarded unchanged)
curl -sS -X POST http://127.0.0.1:18080/v1/hooks/antigravity/stop \
  -H "Content-Type: application/json" --data-binary @- || true

# Muse Code Stop hook command
curl -sS -X POST http://127.0.0.1:18081/v1/hooks/muse/stop \
  -H "Content-Type: application/json" --data-binary @- || true
```

## Antigravity processing

1. The payload must be a JSON object whose `hookEventName` / `hook_event_name` is
   exactly `Stop`.
2. The payload is skipped (no collector call) when any of the following holds:
   `error` is non-empty; `terminationReason` is present/non-empty and is not
   `NO_TOOL_CALL`; `fullyIdle` is `false`; `continuationActive` is `true`;
   `executionNum` converts to an int greater than 0; `rootConversationId` and
   `conversationId` are both non-empty and differ; `conversationId` is empty.
3. The final reply is read from the Antigravity JSONL transcript. Candidate files
   are `transcriptPath` (with `~` expansion and relative paths resolved against
   payload `cwd`), then sibling `transcript_full.jsonl` and `transcript.jsonl` when
   the given basename is not `transcript_full.jsonl`, or, when no transcript path is
   supplied, `~/.gemini/{antigravity-ide,antigravity,antigravity-cli}/brain/<conversationId>/.system_generated/logs/{transcript_full,transcript}.jsonl`.
   Only existing files are read, in order, with duplicates removed.
4. Only `PLANNER_RESPONSE` entries with `status` missing or `DONE`, and non-empty
   text content (string, or text blocks from a list while ignoring thinking and
   tool-only steps), are eligible. The reply must come after the last `USER_INPUT`
   step index; the largest eligible `step_index` wins, with relaxations when no
   step index is available. The transcript is polled every 0.25s up to
   `--transcript-wait`.
5. The reply is written to a temporary file and the collector is invoked with:

   `[sys.executable, collector, --platform generic, --event Stop, --session-id <conversationId>, --message-file <tmp>, --base-url <base_url>]`
   plus `--state-file <path>` when configured. The original request body is sent
   on stdin. The temporary file is removed afterwards.

## Muse processing

The payload must be a JSON object whose `hook_event_name` / `hookEventName` /
`event` / `type` is exactly `Stop`. Non-Stop events (`SessionEnd`, `StopFailure`,
`SubagentStop`, ...) and malformed JSON are skipped. Everything else, including
`stop_hook_active`, is left to the collector (claude-code extractor). The raw
request body is passed unchanged on stdin to:

`[sys.executable, collector, --platform claude-code, --base-url <base_url>]`
plus `--state-file <path>` when configured.

## Tests

```bash
python3 -m unittest discover -s integrations/client-adapters/tests -v
```

The suite starts the real adapter on `127.0.0.1:0` with a temporary fake collector
and covers Antigravity forwarding/filtering/transcript fallbacks/polling/old-round
rejection, Muse raw forwarding/event filtering, health/routes/body limits, key-file
precedence and redaction, collector failure fail-open behaviour, the parent watchdog,
and SIGTERM shutdown.
## Security

- The adapter endpoints are **keyless** so client hooks can be configured
  without secrets. The adapter holds the forwarding key, which means any local
  process that can reach the loopback port can submit payloads using that key.
  Keep the port on a trusted single-user host (the manager rejects non-loopback
  listeners; standalone runs must also bind loopback). A future
  `--auth-token`/MCP proxy is not implemented in this phase.
- The forwarding key is passed to the collector only via the
  `SEAN_AGENT_KEY` child environment variable; logs redact it, health output
  reports only `key_configured`, and `--api-key` is not used by the adapter.
- Never commit real keys in client MCP configs (Antigravity/Muse headers are
  static); see `docs/integrations/antigravity-gemini-muse-mcp.md`.

## Troubleshooting

- **Console says adapter code not found**: set `SEAN_CLIENT_ADAPTERS_DIR` to the
  absolute `integrations/client-adapters` directory (must sit next to
  `agent-turn-hook/sean_turn_hook.py`) and restart SEAN.
- **Start fails: listen address unavailable / non-loopback**: stop the process
  owning the port or adjust `SEAN_ADAPTER_*_ADDR` to a free loopback port.
- **Start fails: agent API key not configured**: configure
  `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`, or paste an `rd-agent` key in
  the console start flow. The key needs `propose` (+ ACL) for
  `turn-concluded`; MCP search also needs `search`.
- **Running but no turns captured**: check `last_error` in the console, SEAN
  stderr for adapter logs, `curl http://127.0.0.1:<port>/healthz`, and the
  client hook reachability. The collector default `--min-chars 120` skips short
  replies; Antigravity `Stop` must match the filtered cases above.
- **Multiple sessions / label changes**: the collector's state key includes the
  platform label (`generic` for Antigravity, `claude-code` for Muse). Do not
  switch labels mid-session; resetting `turn_seq` can conflict (409) with the
  server.
- Real Antigravity / Muse Code live smokes are tracked in the issue; the unit
  suite only proves adapter behavior against a fake collector.
