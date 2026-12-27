# DSH hook adapter — turn-start Wiki-Hint + turn-end feedback reminder

SEAN's DSH integration has two halves:

1. **Turn-end capture (already shipped):** [`integrations/dsh-turn-hook`](../../dsh-turn-hook/)
   is a DSH Host plugin that posts each completed turn to
   `POST /api/events/turn-concluded`, so distillation and LLM-Wiki capture stay
   automatic. Keep using it unchanged.
2. **Turn-start hints + feedback reminder (this adapter):**
   [`sean-agent-hook.mjs`](sean-agent-hook.mjs) is a small fail-open helper that
   adds the missing turn-start step and a turn-end reminder.

The canonical rules stay in `GET /api/agent/guide` and `SEAN_AGENT_USAGE.md`; this
directory only adapts DSH events to the HTTP contract. The agent key is read
from `SEAN_AGENT_KEY` (never pass it on argv or put it in `cordis.patch.yml`).

## Flow

| DSH turn event | SEAN call | Notes |
|---|---|---|
| turn start / first user message | `POST /api/agent/wiki-hint` with `{query, session_id, turn_id, platform: "dsh", project_id, knowledge_domain, limit}` | Default-on non-citable hints. The response `hint_id` / `hints` / `hint_text` is injected as prompt context; no body or evidence is returned. This call also records the per-turn exposure in `wiki_hint_event` (`session_id`, `turn_id`, `platform`). |
| model decides to search | MCP `search_knowledge` or `POST /api/agent/search` (same `session_id`) | Hints are not evidence; cite only `knowledge_id` returned here. |
| turn end | existing `integrations/dsh-turn-hook` → `POST /api/events/turn-concluded`; reminder for `search_feedback` | Feedback reminder is optional and never auto-submits `unused` verdicts. |

`wiki-hint` never writes `search_event` and never counts as a search, so
`search_task_coverage` is unchanged by hint exposure. Same `(session_id, turn_id)`
is idempotent and returns the same `hint_id`.

## Turn-start example (Wiki-Hint)

The helper reads one canonical JSON event from stdin:

```sh
echo '{
  "session_id": "dsh-session-001",
  "turn_id": "turn-3",
  "prompt": "How did we fix the import dedup rollback last time?"
}' | SEAN_BASE_URL=http://127.0.0.1:8000 SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
  node integrations/agent-adapters/dsh/sean-agent-hook.mjs turn-start
```

Default output is the plain `hint_text` (empty when there is no match, so the
hook injects nothing). Other formats:

- `--format hook` prints
  `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"<sean-wiki-hints …>"}}`
  when hints exist, and prints nothing otherwise.
- `--format json` prints
  `{"hint_id":"…","hint_text":"…","hints_count":3,"agent_turn_reported":false}`.

Options / environment: `--platform dsh` (default), `--project-id` /
`SEAN_PROJECT_ID` (default `general`), `--knowledge-domain` /
`SEAN_KNOWLEDGE_DOMAIN` (default `general`), `--limit` /
`SEAN_WIKI_HINT_LIMIT` (default `3`), `--timeout-ms` (default `10000`).
On any error the helper logs to stderr and emits nothing/empty JSON, so the
prompt is never blocked.

If you prefer to keep this inside a DSH Host plugin, add the call to the
existing `session/event` listener pattern in
`integrations/dsh-turn-hook/index.js`: on `turn/start` reset state, on the first
`user/message` (source kind `user`) POST `/api/agent/wiki-hint` with the session
id and turn number, and inject `hint_text` through your DSH version's prompt
context hook (e.g. `agent/pre-step` / system-prompt context). Use the same
`fetch` pattern and env-only key handling as `sean-agent-hook.mjs`.

## Agent-turn reporting example

For this SEAN build, the turn-start `POST /api/agent/wiki-hint` call **is** the
per-turn report: it records `session_id`, `turn_id` and `platform` in
`wiki_hint_event`, which is the denominator for Wiki-Hint coverage metrics. No
extra call is needed when you already call `wiki-hint`.

If your deployment exposes a dedicated agent-turn endpoint (for example a P0
`agent_turn` reporter), opt in with `SEAN_AGENT_TURN_PATH` or
`--agent-turn-path`; the helper will also send, fail-open:

```http
POST $SEAN_BASE_URL$SEAN_AGENT_TURN_PATH
Authorization: Bearer $SEAN_AGENT_KEY
Content-Type: application/json

{
  "session_id": "dsh-session-001",
  "turn_id": "turn-3",
  "platform": "dsh",
  "project_id": "project-alpha",
  "knowledge_domain": "rd-notes"
}
```

Leave `SEAN_AGENT_TURN_PATH` unset when the endpoint does not exist; the helper
treats reporting as optional and never fails the hook.

## Turn-end feedback reminder

The existing turn-end plugin remains responsible for `turn-concluded`. To
remind the model to submit feedback for a search used during the turn, run:

```sh
echo '{
  "session_id": "dsh-session-001",
  "turn_id": "turn-3",
  "searched": true,
  "search_ids": ["srch_01J..."],
  "has_feedback": false
}' | node integrations/agent-adapters/dsh/sean-agent-hook.mjs turn-end
```

It prints:

```text
SEAN: this turn used a SEAN search search_id=srch_01J.... If you have not already done so, submit search_feedback (MCP) or POST /api/search/feedback with the returned search_id, task_outcome, and adopted/rejected/unused verdicts for the items you actually used. Do not guess verdicts.
```

`--format json` returns `{"reminder":"…"}`; no output means no reminder needed.
The helper **never** submits feedback itself and never infers `unused`:
verdicts must reflect actual use. You can track `search_ids` from the MCP tool
results or `POST /api/agent/search` responses in the same turn state; if you do
not track them, a static reminder in the turn-end prompt also works.

## Verify

```sh
# 1. Contract + key capabilities (from any repo/path)
SEAN_BASE_URL=http://127.0.0.1:8000 SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
  integrations/agent-adapters/check_contract.sh

# 2. Turn-start hint call (should print hint_text or nothing)
echo '{"session_id":"smoke-dsh","turn_id":"smoke-1","prompt":"deployment checklist"}' \
  | SEAN_BASE_URL=http://127.0.0.1:8000 SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
    node integrations/agent-adapters/dsh/sean-agent-hook.mjs turn-start --format json

# 3. Turn-end reminder (prints reminder only when searched=true)
echo '{"searched":true,"search_ids":["srch_demo"]}' \
  | node integrations/agent-adapters/dsh/sean-agent-hook.mjs turn-end
```

## Limitations

- This is a reference hook, not a full DSH plugin package; wire `sean-agent-hook.mjs`
  into the prompt/turn hook runner of your DSH version (or copy the HTTP call
  into `integrations/dsh-turn-hook/index.js`). The HTTP payloads are stable
  contract v1; DSH's internal event/hook API may differ across versions.
- Hooks are fail-open by design: no hints or reminders on network errors, and
  they never block the prompt.
- No `agent_turn` endpoint is added here; per-turn reporting relies on the
  existing `wiki_hint_event` / `turn-concluded` paths.
- Never put `SEAN_AGENT_KEY` in `cordis.patch.yml`, hook args, or committed
  files; use the environment. A key leaks only if you paste it into a file or log.
