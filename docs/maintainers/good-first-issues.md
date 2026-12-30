# Good first issues — ready-to-post drafts

> Maintainer note: these are **drafts**, not opened issues. Post them after the changes in this repository are reviewed and pushed. Use the label `good first issue` plus the suggested area label. Issue bodies are in English for global contributors; reply in the contributor's language.

Issues 1–5 are scoped to be doable without deep knowledge of SEAN internals. Every draft asks the contributor to test against a current release and to redact secrets.

---

## 1. Docs: add Cursor / Cline setup recipes for the MCP endpoint

**Suggested labels:** `good first issue`, `documentation` · **Effort:** ~1–2 hours

### Background

SEAN exposes MCP over Streamable HTTP at `/mcp` and supports a local `-stdio` mode. The README currently has tested MCP setup recipes for Claude Code, Codex and DeepSeek Harness (DSH). v1.3.0 added turn-end capture hooks for many more agent tools (including Cursor and Cline), but those are capture hooks — not MCP client setup recipes. People keep asking how to connect other MCP-speaking clients as MCP servers; we have not verified those.

### What to do

- Test **one or both** of Cursor and Cline as MCP clients against a local SEAN instance over `http://<host>:8000/mcp` (Streamable HTTP). Do not confuse this with the turn-end capture hooks in `integrations/agent-turn-hook/` — this issue is about connecting the client to SEAN's MCP server.
- Add a short recipe under `docs/integrations/` with:
  - the client config snippet (redacted),
  - how to create an `rd-agent` key, an ACL policy and scopes (`search`, `read`, `propose`),
  - how to verify that `search_knowledge` and `propose_knowledge` are reachable,
  - the client and SEAN versions you tested, and anything that did not work.
- Link the recipe from `docs/README.md` and the [Attach agents](../../README.md#attach-agents-mcp) section (brief line is enough).

### Acceptance criteria

- [ ] Config snippet is copy-paste usable against the current release.
- [ ] Recipe states the tested client version and transport.
- [ ] No real API keys, private hostnames or production data.
- [ ] No unsupported claim that an untested client is supported.
- [ ] Links updated in `docs/README.md` and `docs/README.zh-CN.md` (Chinese recipe optional).

### Hints

- Start from the existing client recipes in the README and `integrations/agent-adapters/README.md`.
- If the client only supports stdio, explain the `sean -stdio` setup or say clearly that it was not tested.
- If the client cannot connect, open a discussion with the error instead of forcing a recipe; a negative result is useful too.

---

## 2. Docs: add a tested PostgreSQL deployment recipe

**Suggested labels:** `good first issue`, `documentation` · **Effort:** ~2–4 hours

### Background

SEAN uses SQLite by default and supports PostgreSQL as an optional business database. The README and configuration reference mention the relevant settings, and release notes note that a full end-to-end PostgreSQL evidence path is still deferred. There is no step-by-step recipe for someone who wants to run the default search backend with PostgreSQL.

### What to do

- Add `docs/operations/postgres.md` covering a PostgreSQL setup for the current release:
  - a minimal Docker Compose example or overlay (PostgreSQL service + SEAN),
  - the required environment variables (`DB_BACKEND`, `POSTGRES_DSN`, and any startup/migration notes — verify them in the repository, do not guess),
  - how to confirm the backend is actually in use (`/ready` output or configuration view),
  - backup/restore caveats and the fact that switching from SQLite does not migrate existing data automatically.
- Test the steps from a clean checkout against the current release.
- Link the recipe from the [Configuration](../../README.md#configuration) section and `docs/README.md`.

### Acceptance criteria

- [ ] Commands are copy-paste runnable and were tested on a clean environment.
- [ ] Environment variables and values match the current code/docs.
- [ ] The guide clearly states what is not covered (HA, migration from SQLite, performance benchmarks).
- [ ] No secrets or private connection strings committed.
- [ ] A short note added to `docs/README.zh-CN.md` (full Chinese translation optional).

### Hints

- `docker-compose.yml` is the starting point; a second compose file or `profiles` may keep the default SQLite path untouched.
- Check `docs/status.md` for what we already say about PostgreSQL and keep the tone consistent.

---

## 3. Docs: write a first-run troubleshooting guide

**Suggested labels:** `good first issue`, `documentation` · **Effort:** ~2–3 hours

### Background

New users hit a small set of recurring first-run questions. A good troubleshooting page lowers support load and makes the Docker quickstart less intimidating.

### What to do

Create `docs/troubleshooting.md` (and link it from `docs/README.md`) with symptom → likely cause → fix entries. Verify each entry against the current release. Candidates:

- port `8000` already in use;
- first start is slow / worker is not healthy yet (Docling model download, `/ready`);
- where to find the bootstrap admin key under Docker vs local runs;
- agent key gets empty search results (ACL policy, scopes, project / knowledge domain);
- `search_code` / `analyze_change_impact` returns `E3001` (M2, not a bug);
- Docker volume / permission problems on Linux;
- embedded search backend vs LanceDB, and when to use which.

### Acceptance criteria

- [ ] Each entry includes the exact error or symptom, the likely cause, and concrete steps.
- [ ] Commands and paths match the current Docker and local workflows.
- [ ] Nothing is invented: if an entry was not reproduced, label it as unverified or leave it out.
- [ ] Linked from `docs/README.md`; a Chinese summary added to `docs/README.zh-CN.md` (full translation optional).

### Hints

- Use the `docker compose` and local flows in the README; avoid internal milestone jargon.
- Keep entries short and scannable; a table is fine.

---

## 4. Demo: add a seeded demo profile with sample data

**Suggested labels:** `good first issue`, `documentation`, `help wanted` · **Effort:** ~4–6 hours

### Background

The memory loop is much more convincing when you can see it without first creating ACLs, keys and source documents by hand. The launch plan calls for a seeded demo, but the repository does not have one yet.

### What to do

- Add a `demo/` directory with:
  - a small, license-clear sample dataset (for example a fictional service runbook and a sample conclusion with evidence),
  - a seed script that uses the public HTTP API to create an ACL policy, two agent keys, import a source and submit a conclusion with verifiable evidence,
  - a `docker-compose.demo.yml` (or documented override) that runs SEAN with an isolated demo data directory,
  - `demo/README.md` with run, reset and cleanup instructions.
- Link the demo from the README Quickstart as an optional path; do not make it the default.

### Acceptance criteria

- [ ] On a clean machine, the documented command starts the demo and shows at least one knowledge item retrieved by a second agent/key.
- [ ] Demo uses its own data directory and does not touch a user's normal `./data`.
- [ ] No real customer data, private documents or live keys.
- [ ] Reset and cleanup steps are documented.
- [ ] Works with the current release; pin or document any version assumptions.

### Hints

- Start from the HTTP API examples in the README and the existing admin flow.
- Keep the dataset tiny; the goal is to demonstrate the loop, not to ship a corpus.
- If parts are blocked by current API behavior, document the blocker in the issue and propose a smaller first PR.

---

## 5. Docs: add an MCP Registry manifest and install metadata

**Suggested labels:** `good first issue`, `documentation` · **Effort:** ~1–2 hours

### Background

SEAN is an MCP server, but discovery is still manual. Adding a standards-compliant manifest and install metadata makes it easier for MCP clients and directories to index the project.

### What to do

- Add a `server.json` (or the current manifest format recommended by the official [MCP Registry](https://github.com/modelcontextprotocol/registry)) describing SEAN's MCP endpoint and package/install information.
- Validate it with the registry's current schema or publisher tooling.
- Add a short "Install from the registry" section to the README or `docs/integrations/` and link it from `docs/README.md`.

### Acceptance criteria

- [ ] Manifest validates against the current schema and includes only accurate values.
- [ ] Install/run instructions were tested against the current release.
- [ ] No secrets, tokens or personal endpoints.
- [ ] README/docs links updated; Chinese docs index note added.

### Hints

- Check the registry contribution guide for the current schema and naming rules before writing the manifest.
- If SEAN cannot be published to the registry yet (for example, a missing package or image requirement), document the blocker and what would unblock it instead of submitting an invalid manifest.

---

## Posting checklist

- [ ] Repository changes are reviewed, committed and pushed.
- [ ] Discussions and issue templates exist (Q&A and Show and tell categories work).
- [ ] Labels exist: `good first issue`, `documentation`, `enhancement`, `bug`, `help wanted`.
- [ ] Each issue is opened with its title, body, and labels.
- [ ] Link the issue list from a pinned discussion or the README contributing section when there are several.
