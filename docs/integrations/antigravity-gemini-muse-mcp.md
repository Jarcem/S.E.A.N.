# Antigravity, Gemini CLI and Muse Code recipes

This page covers MCP setup and automatic turn-end capture for three
additional C-end agents:

| Client | MCP connection | Turn-end capture |
| --- | --- | --- |
| **Google Antigravity** (IDE 2.x / App / CLI `agy`) | direct Streamable HTTP `/mcp` | native `Stop` hook → local **Antigravity adapter** → shared collector |
| **Gemini CLI** (0.74.x) | direct Streamable HTTP `/mcp` | native `AfterAgent` hook → existing shared collector |
| **Meta Muse Code** (1.4/1.5) | direct Streamable HTTP `/mcp` | native `Stop` hook → local **Muse adapter** → shared collector |

All three use the same SEAN `/mcp` endpoint and the same
`POST /api/events/turn-concluded` turn-end channel as the other clients.
Antigravity and Muse Code use optional local adapter services because their
native hook payloads need compatibility handling; the adapters are **off by
default** and are started/stopped manually by an administrator in the admin
console. See [`integrations/client-adapters/README.md`](../../integrations/client-adapters/README.md)
for adapter internals, manual CLI usage and security notes. The admin console page is named **Agent 适配器** (Agent adapters); its source lives in the `integrations/client-adapters/` directory.

> **Status and tested versions.** This recipe was written on 2027-01-02 from
> vendor documentation and source inspection: Antigravity IDE 2.10.0 / App 2.43.1
> / CLI 1.6.7, Gemini CLI 0.74.1 (npm), Muse Code 1.5.4 (hook/MCP fields
> documented against 1.3.0 and unchanged in 1.4/1.5 docs). The adapter service
> and collector forwarding are covered by synthetic-payload tests and a local
> mock SEAN; **live client smoke tests against real accounts were not run in
> this change**. Re-check exact flag/field names on your installed versions and
> report unsupported combinations in the issue.

## 1. Keys: platform admin vs Agent platform vs adapter forwarding

SEAN has no separate "adapter key" type. All keys share the same string format
(`sean_<id>.<secret>`); **role, ACL and scopes** decide what a key can do, so
identify keys by their **name / owner / role / ACL / scopes** in the API Key list
(suggested names: `admin-bootstrap`, `agent-antigravity-mcp`,
`adapter-antigravity-forward`).

| Key | Source / role | Used for | Give to |
| --- | --- | --- | --- |
| **Platform admin key (bootstrap / admin)** | `SEAN_BOOTSTRAP_KEY` or `<SEAN_DATA_DIR>/bootstrap_admin_key.txt` from the first start; `admin` role (or an admin-role key created in the console) | Sign in to the admin console; manage keys, ACLs, configuration and adapter start/stop | Only the SEAN administrator. Never put it in an Agent platform, MCP config, client hook or the adapter forwarding-key field. |
| **Agent platform key** | Admin console → API Key: role `rd-agent`, target ACL policy, scopes `search, read, propose` (enough for search/feedback, reads, propose and `turn-concluded`) | Agent platform MCP/HTTP calls | The Agent platform (MCP header / HTTP Bearer). |
| **Adapter forwarding key** (not a separate type) | An `rd-agent` key with the target ACL and at least `propose` | The local adapter calls `POST /api/events/turn-concluded` on behalf of the Agent platform | The local adapter only (one-time console input or `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`). Client hooks carry no key. |

Use the same `rd-agent` key for the Agent platform's MCP calls and its adapter,
or create a dedicated `rd-agent` key with the **same ACL** for the adapter
(smaller blast radius, easier rotation). A `turn-concluded` `session_id` is
bound to the submitting key's **ACL policy**, not the key ID: different keys with
the same ACL are fine, while reusing one `session_id` across different ACLs
returns 409.

## 2. Start the adapters (Antigravity / Muse only; manual, default off)

1. Open the admin console and click **Agent 适配器** in the sidebar, then use **启动** in the **手动启停** card.
2. Click **启动** for `Google Antigravity` or `Meta Muse Code`.
3. If the SEAN process has no `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`,
   paste the `rd-agent` key into the one-time key field first. The key is sent
   only with that start request, passed to the local adapter process, and never
   stored in the database, logs or browser storage.
4. Click **停止** at any time. Adapters are **not auto-started** by SEAN and are
   stopped when SEAN shuts down or auto-restarts; the console shows status,
   listen address, PID, last error and health.

Default loopback endpoints (configurable via `SEAN_ADAPTER_ANTIGRAVITY_ADDR` /
`SEAN_ADAPTER_MUSE_ADDR`): Antigravity `127.0.0.1:18080`, Muse `127.0.0.1:18081`.
Start/stop requires an admin with `system/*` `maintain`; listing requires only
an authenticated admin. The equivalent admin API is documented in the adapter
README.

Gemini CLI does not need an adapter: it uses the existing cross-platform
collector directly.

## 3. Google Antigravity

### MCP config

File: `~/.gemini/config/mcp_config.json` (current Antigravity 2.x / App / CLI).
Older IDE 1.x used `~/.gemini/antigravity/mcp_config.json`; a migration leaves
`~/.gemini/config/.migrated`. Workspace scope is `<workspace>/.agents/mcp_config.json`
(blocked in Restricted Mode until the workspace is trusted). Remote MCP uses
`serverUrl` (`url` also works); `httpUrl` / `sseUrl` are not supported.

```json
{
  "mcpServers": {
    "sean": {
      "serverUrl": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "timeoutSeconds": 300
    }
  }
}
```

Antigravity does **not** expand `${VAR}` in user/workspace `mcp_config.json`;
write the literal key and `chmod 600` the file (never commit it). Cross-host
remote endpoints should use HTTPS; `http://127.0.0.1` is loopback only.
The CLI can manage the same file:

```bash
agy mcp add --type http -H "Authorization: Bearer <AGENT_KEY>" sean http://127.0.0.1:8000/mcp
agy mcp list
```

### Turn-end hook (via the Antigravity adapter)

Requires Antigravity 2.x with native hooks. Global file: `~/.gemini/config/hooks.json`
(workspace alternative: `.agents/hooks.json` in a trusted workspace). The
adapter itself must be started in the admin console, and the hook does not
contain any API key:

```json
{
  "sean-turn-end": {
    "Stop": [
      {
        "type": "command",
        "command": "curl -sS -m 30 -X POST http://127.0.0.1:18080/v1/hooks/antigravity/stop -H 'Content-Type: application/json' --data-binary @-",
        "timeout": 30
      }
    ]
  }
}
```

On Windows, use `curl.exe` or a PowerShell equivalent inside `cmd.exe`.
The adapter returns `{}` to allow the stop. It captures only normal completions
(`NO_TOOL_CALL`, fully idle, top-level conversation); cancelled/error turns,
continuations and subagent conversations are skipped. Antigravity's `Stop`
payload has no final reply text, so the adapter waits briefly for the transcript
and reads the last `PLANNER_RESPONSE` after the latest user input (ignoring
`thinking` and tool-only steps).

### Verify

1. `curl -sS http://127.0.0.1:18080/healthz` — `ok=true`, `key_configured=true`.
2. In Antigravity open `/mcp` or **MCP Servers**: `sean` shows connected and its
   tools are listed. Antigravity loads MCP tools lazily by default; the direct
   tool name `mcp__sean__search_knowledge` only appears with eager loading
   (`"tools": {"search_knowledge": {"eager": true}}` or via `call_mcp_tool`).
   Verify the connection/tool list in `/mcp` rather than only a literal name.
3. Ask a question that should use SEAN and confirm in the admin console that a
   turn event/knowledge candidate appears; check the adapter's `last_error` in
   the console and SEAN stderr on failure.

## 4. Gemini CLI

### MCP config

File: `~/.gemini/settings.json`. v0.74.1 uses `type: "http"` + `url`; the older
`httpUrl` spelling still works but is deprecated (and takes precedence with a
warning when both are present). `serverUrl` does not exist. Settings strings
support `${VAR}` expansion; export `SEAN_AGENT_KEY` before launching Gemini.

```json
{
  "mcpServers": {
    "sean": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer ${SEAN_AGENT_KEY}"
      },
      "timeout": 30000
    }
  }
}
```

Older versions without `type` support can use:

```json
{
  "mcpServers": {
    "sean": {
      "httpUrl": "http://127.0.0.1:8000/mcp",
      "headers": { "Authorization": "Bearer ${SEAN_AGENT_KEY}" },
      "timeout": 30000
    }
  }
}
```

`trust: true` skips tool-call confirmation for this server; add it only if you
accept that tradeoff. If redaction is enabled (`security.environmentVariableRedaction.enabled`),
allow `SEAN_AGENT_KEY` in `security.environmentVariableRedaction.allowed`.

### Turn-end hook (existing collector; no adapter)

```json
{
  "hooks": {
    "AfterAgent": [
      {
        "hooks": [
          {
            "type": "command",
            "name": "sean-turn-capture",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform gemini-cli",
            "timeout": 15000
          }
        ]
      }
    ]
  }
}
```

Gemini CLI has no `Stop` hook; `AfterAgent` is the turn-end event. Timeout is
in milliseconds. The hook inherits the environment by default (redaction is off
unless enabled); export `SEAN_AGENT_KEY` and `SEAN_BASE_URL` before launching
Gemini. Keep stdout silent and do not pass `--debug` / `--strict`. Project-level
`hooks.AfterAgent` overrides the user-level array; use one scope. Untrusted
workspaces may disable hooks. The payload has no `turn_id`; SEAN orders turns
by `turn_seq`.

### Verify

1. `gemini mcp list` or `/mcp` shows `sean`; call `search_knowledge` (the client
   may display it as `search_knowledge` or `mcp__sean__search_knowledge`).
2. Run a turn and confirm `turn-concluded` reaches SEAN. Default `--min-chars 120`
   skips short replies; add `--min-chars 0` to the hook command if you need
   shorter turns.

Scope: this recipe covers **Gemini CLI only**. Antigravity is a separate client
above; other Gemini surfaces (Gemini app, Gemini Code Assist IDE extensions)
are not covered by this hook contract.

## 5. Meta Muse Code

### MCP config

File: `~/.config/muse/settings.json` (or `$XDG_CONFIG_HOME/muse/settings.json`).
`schema_version: 1` is mandatory. Use the canonical `mcpServers` +
`type: "streamable-http"` form; legacy `mcp_servers` / `transport: "streamable_http"`
/ `mode: "optional"` are still accepted in settings.json only. Never mix both
forms in one file (MCP is disabled for that session).

```json
{
  "schema_version": 1,
  "mcpServers": {
    "sean": {
      "type": "streamable-http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "enabled": true,
      "required": false
    }
  }
}
```

**Important:** Muse `headers` values are literal; `${SEAN_AGENT_KEY}` is **not**
expanded (only stdio `env` values support `${VAR}`). Write the literal key and
`chmod 600` the settings file, or use the SEAN stdio MCP transport with
`env: {"SEAN_API_KEY": "${SEAN_AGENT_KEY}", ...}` (see the main README stdio
section). Do not commit the file.

### Turn-end hook (via the Muse adapter)

Start the Muse adapter in the admin console, then register a `Stop` hook that
posts stdin to the local adapter. No key is needed in the hook because Muse
clears the hook environment:

```json
{
  "managed_hooks_path": "./sean-hooks.json"
}
```

`~/.config/muse/sean-hooks.json`:

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "curl -sS -m 20 -X POST http://127.0.0.1:18081/v1/hooks/muse/stop -H 'Content-Type: application/json' --data-binary @-",
            "timeout": 20,
            "statusMessage": "Reporting turn to SEAN"
          }
        ]
      }
    ]
  }
}
```

`schema_version` and `managed_hooks_path` belong in `settings.json`; merge them
with your existing settings. Project hooks may instead use `<repo>/.muse/hooks.json`
with the same `hooks` object (requires a trusted workspace). `Stop` must not
set a matcher. The payload's `last_assistant_message` is the final reply;
`stop_hook_active` retry turns are skipped. `SessionEnd` / `StopFailure` are
not captured. The adapter returns an empty 200 body so Muse allows the stop.

### Verify

1. `muse --version` (recipe baseline 1.5.x).
2. In Muse `/mcp`, confirm `sean` is connected and tools are listed; try
   `search_knowledge`.
3. Run a turn (or `muse exec --provider echo "hello"` for a no-model smoke
   test) and confirm the adapter console shows running and a turn reaches SEAN.

## 6. Limits and notes

- Adapters are **manual-only**: not started by SEAN at boot, not restarted after
  a SEAN restart. A down adapter does not break the client turn (hook fail-open),
  but no turn is captured until it is started again.
- The adapter binds loopback only. Do not expose its port to a network without
  adding authentication/TLS; local multi-user machines should restrict access.
- Antigravity transcript JSONL is not a stable public API; the adapter tolerates
  `transcript_full.jsonl` / `transcript.jsonl`, delayed writes and multiple turns,
  but re-verify on Antigravity upgrades.
- Adapter logs go to SEAN stderr; keys and full payloads are not logged. The
  forward key is only in the adapter process environment (or a 0600 `--key-file`
  when launched manually).
- No MCP authentication proxy is included in this phase; MCP still uses the
  static headers above. A future adapter `/mcp` proxy is tracked separately.
- Turn-end body does not carry a platform field; server-side metrics do not
  attribute turns by client. Platform names only affect local collector state.
- Real-client verification is still required before marking these recipes as
  tested on a given client version; see the issue for the smoke checklist.
