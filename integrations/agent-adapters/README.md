# SEAN agent adapters (AUC-2)

Thin, cross-platform adapters that connect an agent platform to the
server-owned **SEAN Agent Usage Contract v1**. They do not fork the rules:

- Canonical live contract: `GET $SEAN_BASE_URL/api/agent/guide` (no secrets)
- In-repository copy: [`SEAN_AGENT_USAGE.md`](../../SEAN_AGENT_USAGE.md)
- Contract version: **1** (unchanged; HTTP entrypoints implement the same v1 rules)

Adapters only carry the contract into each platform: system/rule files, prompt
hooks for the default-on **Wiki-Hint** (non-citable hints), an opt-in HTTP
client, and a self-check script. Full search results are never auto-injected;
`POST /api/agent/recall` stays opt-in, while Wiki-Hint injects only summary
hints and never counts as a search (`search_task_coverage` is unchanged).

## Files

| File | Platform / purpose |
|---|---|
| [`AGENTS.md`](AGENTS.md) | Codex rule file: points to the contract, MCP config, session id, Wiki-Hint prompt hook, self-check. |
| [`CLAUDE.md`](CLAUDE.md) | Claude Code rule file with `claude mcp add` and a `UserPromptSubmit` Wiki-Hint hook example. |
| [`dsh/README.md`](dsh/README.md) + [`dsh/sean-agent-hook.mjs`](dsh/sean-agent-hook.mjs) | DSH: pairs with [`integrations/dsh-turn-hook`](../dsh-turn-hook/README.md) (turn-end `turn-concluded`); adds turn-start Wiki-Hint, an optional agent-turn reporting example, and a turn-end feedback reminder. |
| [`DSH.md`](DSH.md) | Short pointer to the DSH adapter files. |
| [`agent_client.py`](agent_client.py) | Generic stdlib-only HTTP client: `wiki-hint` → `search` → `feedback` (`turn` demo), plus `guide`, `selftest`, `recall`, standalone `search`/`feedback`, and `wiki-hint --hook-output --hook-stdin` for platform hooks. |
| [`check_contract.sh`](check_contract.sh) | Self-check: verifies `GET /api/agent/guide` and calls `POST /api/agent/selftest` with the key from `SEAN_AGENT_KEY`; prints every capability step and exits non-zero when `ok=false`. |
| [`../agent-turn-hook/`](../agent-turn-hook/README.md) | Cross-platform turn-end collection for Claude Code, Codex, Gemini CLI, Qwen Code, Cursor, Trae, CodeBuddy/WorkBuddy, Windsurf, Kiro, Cline, Copilot CLI, OpenCode, Amp, and wrapper fallbacks. |

## Prerequisites

- A running SEAN service (`$SEAN_BASE_URL`, default `http://127.0.0.1:8000`).
- An agent API key exported as `SEAN_AGENT_KEY`. Never commit it, paste it into
  a rule file, or put it in hook arguments/logs.
  - `search` scope and an ACL policy covering the target knowledge domain are
    required for search/recall/Wiki-Hint; `search_feedback` permission uses the
    same search scope + ACL. `propose` scope is only for writing knowledge.
  - The same key must be used consistently for `search_feedback`: feedback for a
    `search_id` belongs to the key that created it.
- A stable `session_id` per session (body `session_id` or `X-SEAN-Session-Id`
  header; body wins when both are set).
- `check_contract.sh` needs `curl` and `python3`; `agent_client.py` needs
  Python 3.8+ (stdlib only); `dsh/sean-agent-hook.mjs` needs Node 18+ (built-in
  `fetch`).

```sh
export SEAN_BASE_URL="http://127.0.0.1:8000"
export SEAN_AGENT_KEY="..."        # keep out of shell history/repo; e.g. read from a secret manager
```

## 1. Self-check (all platforms)

```sh
SEAN_BASE_URL="$SEAN_BASE_URL" SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
  integrations/agent-adapters/check_contract.sh
```

Expected output:

```text
SEAN base URL: http://127.0.0.1:8000
guide: ok (contract_version=1, 7 endpoints)
selftest: contract_version=1 ok=True timestamp=2026-...
  [ok] auth                 api key authenticated (role=rd-agent)
  [ok] search_permission    knowledge search allowed
  [ok] feedback_permission  search feedback allowed
  [ok] store                database reachable (backend=sqlite, schema=4)
  [ok] search_backend       embedded search backend ready (in-process fallback)
  [ok] wiki_hint            enabled (limit=3, summary_chars=120)
```

`POST /api/agent/selftest` is read-only: it does not run a search, does not write
`search_event`/feedback/Wiki-Hint/usage rows, and never returns key material.
A valid key missing a capability gets `200` with `ok=false` and a failing step.
`401 E4011` means the key is missing/invalid/revoked/expired; `403 E4031` on
`/api/agent/search` or `/api/agent/recall` means the key lacks the `search`
permission or ACL domain.

You can run the same checks without the shell script:

```sh
python3 integrations/agent-adapters/agent_client.py guide | head
python3 integrations/agent-adapters/agent_client.py selftest
```

## 2. Codex (>= 2 platform self-check)

1. Copy `AGENTS.md` to the project/repo root (or `@`-reference it from your
   existing `AGENTS.md`). It points to `SEAN_AGENT_USAGE.md` and
   `GET /api/agent/guide` instead of duplicating rules.
2. Add the MCP server to `~/.codex/config.toml` (key from env):

   ```toml
   [mcp_servers.sean]
   url = "http://127.0.0.1:8000/mcp"
   bearer_token_env_var = "SEAN_AGENT_KEY"
   ```

3. Export `SEAN_AGENT_KEY` in the shell/profile that launches Codex; start Codex
   and confirm the SEAN MCP tools (`search_knowledge`, `search_feedback`,
   `propose_knowledge`) are available.
4. If your Codex version supports a `UserPromptSubmit` prompt hook, register:

   ```sh
   python3 integrations/agent-adapters/agent_client.py wiki-hint \
     --hook-output --hook-stdin --platform codex
   ```

   It prints `hookSpecificOutput.additionalContext` with only non-citable
   `hint_text` when hints match; empty results/errors are fail-open.
5. Run `check_contract.sh` (above), then ask a project-history question and
   confirm the agent calls `search_knowledge` and submits `search_feedback` with
   the returned `search_id`. If it does not, verify `session_id` is passed and
   the key has the `search` permission.

## 3. Claude Code (>= 2 platform self-check)

1. Copy `CLAUDE.md` to the project root (or `@`-import it).
2. Register MCP with the key injected from the environment:

   ```sh
   claude mcp add --transport http sean "$SEAN_BASE_URL/mcp" \
     --header "Authorization: Bearer $SEAN_AGENT_KEY"
   ```

3. Add the `UserPromptSubmit` hook from `CLAUDE.md` to `.claude/settings.json`
   (no literal key in the file; hooks inherit `SEAN_AGENT_KEY` /
   `SEAN_BASE_URL` from the launching environment).
4. Run `check_contract.sh`. Then confirm `claude mcp list` (or `/mcp`) shows
   `sean`; submit a prompt that depends on project history and verify that:
   - the hook injected a `<sean-wiki-hints …>` block only when hints matched,
   - the model called `search_knowledge` (or `POST /api/agent/search`) for
     citable evidence, and
   - `search_feedback` / `POST /api/search/feedback` was called with the
     returned `search_id` and verdicts reflecting actual use.
5. Restart/reload Claude Code after editing hooks; hook output is cached per
   prompt, so a stale hook configuration shows up as missing hints.

## 4. DSH (turn-end hook already shipped)

- Keep [`integrations/dsh-turn-hook`](../dsh-turn-hook/README.md) installed for
  automatic `turn-concluded` capture on turn end.
- For non-DSH platforms, use the cross-platform collector and per-platform
  configs in [`integrations/agent-turn-hook/`](../agent-turn-hook/README.md).
- Add the turn-start Wiki-Hint run from [`dsh/README.md`](dsh/README.md) (or copy
  the call into the existing plugin's `session/event` listener). It sends the
  same `session_id` and stable `turn_id`; optional explicit agent-turn reporting
  is configured with `SEAN_AGENT_TURN_PATH` only if your deployment exposes it.
- The turn-end feedback reminder can be emitted by
  `dsh/sean-agent-hook.mjs turn-end`; it never auto-submits feedback.
- Verify:
  ```sh
  SEAN_BASE_URL="$SEAN_BASE_URL" SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
    integrations/agent-adapters/check_contract.sh
  echo '{"session_id":"smoke-dsh","turn_id":"smoke-1","prompt":"deployment checklist"}' \
    | SEAN_BASE_URL="$SEAN_BASE_URL" SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
      node integrations/agent-adapters/dsh/sean-agent-hook.mjs turn-start --format json
  ```

## 5. Generic HTTP client (MCP not required)

`agent_client.py` uses only the Python standard library and reads the key from
`SEAN_AGENT_KEY`. It calls **Wiki-Hint → search → feedback** in one demo flow
that you can adapt:

```sh
# One demo turn: POST /api/agent/wiki-hint, then POST /api/agent/search, then POST /api/search/feedback
python3 integrations/agent-adapters/agent_client.py turn \
  --query "import dedup rollback" \
  --session-id "sess-001" --turn-id "turn-1" \
  --platform codex --top-k 5 --verdict unused --task-outcome unknown
```

The demo's `--verdict unused` / `--task-outcome unknown` are illustrative only:
production code must report verdicts from actual use (`adopted` / `rejected` /
`unused`) and must not infer `unused` automatically.

Individual steps:

```sh
# Non-citable hints (default on)
python3 integrations/agent-adapters/agent_client.py wiki-hint \
  --query "import dedup rollback" --session-id sess-001 --turn-id turn-1 --platform claude-code

# Search (same fields/ACL/search_event/result shape as MCP search_knowledge)
python3 integrations/agent-adapters/agent_client.py search \
  --query "import dedup rollback" --session-id sess-001 --project-id project-alpha --top-k 5

# Feedback for the returned search_id
python3 integrations/agent-adapters/agent_client.py feedback \
  --search-id srch_... --task-outcome success --item kn_...:adopted
```

Prefer raw `curl`? The contract requires the same headers/bodies:

```sh
curl -sS -X POST "$SEAN_BASE_URL/api/agent/wiki-hint" \
  -H "Authorization: Bearer $SEAN_AGENT_KEY" -H "Content-Type: application/json" \
  -H "X-SEAN-Session-Id: $SEAN_SESSION_ID" \
  -d '{"query":"import dedup rollback","session_id":"'$SEAN_SESSION_ID'","turn_id":"turn-1","platform":"other","limit":3}'

curl -sS -X POST "$SEAN_BASE_URL/api/agent/search" \
  -H "Authorization: Bearer $SEAN_AGENT_KEY" -H "Content-Type: application/json" \
  -d '{"query":"import dedup rollback","session_id":"'$SEAN_SESSION_ID'","top_k":5}'

curl -sS -X POST "$SEAN_BASE_URL/api/search/feedback" \
  -H "Authorization: Bearer $SEAN_AGENT_KEY" -H "Content-Type: application/json" \
  -d '{"search_id":"srch_...","task_outcome":"success","items":[{"knowledge_id":"kn_...","verdict":"adopted"}]}'
```

`POST /api/agent/recall` is available as an **opt-in** prefetch wrapper when a
platform explicitly wants full results in advance; it is one normal search and
SEAN never injects its results automatically.

## Security and limits

- **Key handling:** env only (`SEAN_AGENT_KEY`); never in rule files, JSON
  settings, hook arguments, logs, or commits. Revoke and recreate a key if it is
  exposed. `agent_client.py` never prints the key or request headers; selftest
  never returns key material.
- **Hints are not evidence:** Wiki-Hint returns `hint_id`, `hints` (with
  `knowledge_id`, title, short summary) and `hint_text` only; no knowledge body,
  evidence, or Wiki page content. Cite only `search_knowledge` /
  `POST /api/agent/search` results. Hint exposure is stored in
  `wiki_hint_event`, never `search_event`, so it never inflates
  `search_task_coverage`.
- **Fail-open hooks:** prompt hooks must not block the prompt when SEAN is
  slow/unavailable; the example helpers exit 0 with empty output on errors.
- **No automatic verdicts:** turn-end reminders only remind; never auto-submit
  `unused` for unmentioned results. Feedback must come from real usage.
- **Platform drift:** hook configuration syntax is platform-version specific
  (Claude Code hooks/settings, Codex config, DSH host plugin API). The HTTP
  payloads are contract v1; align the wiring with the platform version you run
  and treat this directory as thin examples, not a full client SDK.
- **No separate `agent-turn` endpoint here:** this build records hints via
  `wiki_hint_event` and turn conclusions via `turn-concluded`; explicit
  agent-turn reporting is opt-in through `SEAN_AGENT_TURN_PATH` for builds that
  expose one.
