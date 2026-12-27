# DSH hook adapter (pointer)

The DSH adapter lives in [`dsh/`](dsh/README.md):

- [`dsh/README.md`](dsh/README.md) — turn-start `POST /api/agent/wiki-hint`
  (default-on, non-citable hints), optional agent-turn reporting example, and
  turn-end `search_feedback` reminder.
- [`dsh/sean-agent-hook.mjs`](dsh/sean-agent-hook.mjs) — fail-open DSH hook
  helper (`turn-start` / `turn-end`), env-only API key.
- Turn-end `turn-concluded` capture remains in
  [`integrations/dsh-turn-hook`](../dsh-turn-hook/README.md).

The canonical rules are in `GET /api/agent/guide` and `SEAN_AGENT_USAGE.md`; do
not fork them here. Verify with:

```sh
SEAN_BASE_URL=http://127.0.0.1:8000 SEAN_AGENT_KEY="$SEAN_AGENT_KEY" \
  integrations/agent-adapters/check_contract.sh
```
