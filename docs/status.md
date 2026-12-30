# Status and limitations

> Last updated: 2026-12-31 · applies to v1.4.0

SEAN is an early, actively developed open-source project. This page is the public list of what is usable today and what is not. If a launch post, a feature table or a comment disagrees with this page, **treat this page as the source of truth**.

## At a glance

| Area | Status | What that means |
| --- | --- | --- |
| Memory loop — turn conclusion → distill → quality gate → publish → retrieve | **Available** | `POST /api/events/turn-concluded`, `search_knowledge`, `propose_knowledge`, `search_feedback`; deterministic fallback when no LLM is configured. |
| MCP and HTTP APIs | **Available** | Streamable HTTP at `/mcp`, local `-stdio`, and plain HTTP endpoints for search, recall, feedback, imports and admin. |
| Evidence-gated publishing and review | **Available** | Evidence verification, quality gate, review tickets, observation window, publish circuit breaker, conflict / dedupe / expiry handling. |
| Versioning, rollback and audit | **Available** | Git-backed LLM-Wiki, knowledge version history with snapshots, rollback, append-only audit trail. |
| Cross-platform turn-end capture (v1.3.0) | **Available** | A stdlib-only collector plus per-platform hooks for Claude Code, Codex CLI, Cursor, Cline, OpenCode, Amp and more; fail-open, opt-in reporting. See [integrations/agent-turn-hook](../integrations/agent-turn-hook/README.md). |
| Access control | **Available** | API keys bound to roles, scopes and ACL policies; filtering before retrieval; admin login lockout and rate limits. |
| Admin console | **Available** | Embedded, build-free monitor and configuration UI served by the Go binary: 12 KPIs, 8 quality rings, 6 system rings and 7 system stats on the first screen, detail groups down to recent runs, traces and audit, and a five-tab configuration workspace (13 groups, 121 fields) with search, unsaved-change guards, a responsive layout down to 390 px and basic keyboard/ARIA support. A compact global banner reports Embedding rebuild state on every admin page. |
| Storage and deployment | **Available** | SQLite + LanceDB by default, PostgreSQL optional; Docker single container; release binaries for Windows, Linux and macOS. Storage growth is bounded by single-row periodic jobs with leases, dirty-set incremental index reconciliation, single-commit LanceDB writes with periodic maintenance, gzip backups with count/size pruning, an embedding rebuild state machine and `sean maintenance` commands; LanceDB is a derived, rebuildable index and is not included in database backups. |
| SNN-inspired activation layer | **Preview / optional** | Implemented and configurable, but its offline evaluation is provisional. Do not choose SEAN for SNN alone. |
| Code search and change-impact analysis | **Not yet (M2)** | `search_code` and `analyze_change_impact` are declared and return `E3001`. |
| Hosted SaaS / public demo instance | **Not yet** | Self-hosted only. There is a 15-second teaser and Docker quickstart, but no hosted playground. |
| Prebuilt container image | **Not yet** | `docker compose up --build` builds locally. Release archives contain the Go server; the default retrieval path also needs the Python worker from the repo. |
| High availability / clustering | **Not yet** | v1.4.0 is a single application container with embedded storage and a local Python worker. No HA or horizontal-scaling recipe is documented. |
| Stable API / deprecation policy | **Not yet** | Early project: interfaces and configuration may change between minor releases. Pin a release for production trials. |
| Maintainership | **Single maintainer** | The repository currently has one maintainer; support and review are best-effort. |

## What “available” means here

Available means the capability exists in v1.4.0 and is exercised by the project's Go tests, CI workflows or documented manual checks to varying degrees. It does **not** mean a security audit, a compliance certification, a production SLA or validation at large scale. Evaluate it against your own threat model and failure requirements.

## What is not available yet

### Code search and change-impact tools (M2)

`search_code` and `analyze_change_impact` are declared in the MCP surface for future work. Calling them currently returns `E3001`. There is no code index or repository-graph feature in v1.4.0. The memory loop — shared conclusions and evidence over MCP — is the shipped scope.

### Hosted service and interactive demo

There is no hosted SEAN instance and no multi-tenant SaaS. Running SEAN means running it on your own machine or infrastructure. The [README](../README.md) includes a 15-second teaser and a Docker quickstart; a longer product walkthrough is planned but not available as an interactive demo.

### Prebuilt container images

The repository does not yet publish an image to a registry. `docker compose up --build` builds the Go binary and Python worker locally. GitHub release archives contain the Go server binary; the default `lancedb` backend still needs the Python worker dependencies (see [Quickstart](../README.md#quickstart)) or an external worker.

### HA, clustering and scale-out

SEAN v1.4.0 is one application container with embedded SQLite + LanceDB and a local Python worker. PostgreSQL is supported as an alternative business database, but no HA topology, replication guide or horizontal-scaling benchmark is documented. Do not assume distributed guarantees.

### Stable public API

The project is moving quickly. MCP tool names and core HTTP paths are intended to be stable, but administrative APIs, configuration fields and internal schemas may change between minor versions. Pin a release tag if you are trying it in a shared environment.

### Enterprise features

SSO is listed under future (M3+) work and is not implemented. There is no built-in billing, tenant provisioning or compliance pack. Audit logs, role/scope/ACL controls, rate limits and backup tooling exist; treat them as engineering controls, not a certification.

### Integrations beyond the documented clients

The MCP surface is intended for any MCP-speaking client. The README documents MCP client recipes for Claude Code, Codex and DeepSeek Harness (DSH). v1.4.0 includes a cross-platform turn-end collector with hook setups for many other agent tools (Claude Code, Codex CLI, Gemini CLI, Qwen Code, Cursor / Grok Build, Trae, WorkBuddy / CodeBuddy, Windsurf, Kiro, Cline, GitHub Copilot CLI, OpenCode, Amp, and wrapper fallbacks for Aider / Roo Code / Zed). That collector covers turn-end capture only; MCP client setup for other clients may work but is not all tested, and a short issue or discussion post helps.

## SNN evaluation status

The SNN-inspired activation layer is an optional retrieval component. It is **not** a verified performance advantage today.

- The repository's [SNN-V evaluation notes](../data/eval/snn-v/README.md) describe the offline evaluation format and a **provisional** usage baseline.
- That baseline is a sparse reference snapshot, not a representative production measurement or a controlled comparison against hybrid retrieval.
- We therefore do not publish a “SNN improves recall by X%” claim. If you need that answer, run a reproducible evaluation on your data; if you want to publish one, a PR with a dataset, baseline, method and failure cases is welcome.
- Until then, the reasons to use SEAN are the governance path — evidence, review, ACLs, versioning, rollback and audit — not the activation layer.

## Stability and support

- **Early project.** Expect rough edges, especially in onboarding, docs and edge-case error messages.
- **Best-effort support.** One maintainer handles issues and PRs; there is no SLA or paid support.
- **Data stays on your infrastructure.** SEAN is self-hosted; you control the database and the model endpoints. For what the service stores, see the [FAQ](../README.md#faq) and the configuration reference.
- **Back up your data.** If you put anything valuable in SEAN, use the built-in backup/export tooling and test restores.
- **Report bugs and questions** through GitHub Issues and Discussions. For anything you consider security-sensitive, avoid posting working exploit details publicly.

## How to verify the claims

```powershell
go test ./...
go vet ./...
.\.venv\Scripts\python.exe -m pytest python\tests -q
.\.venv\Scripts\python.exe python\tests\smoke_test.py
```

Also see the [README's Roadmap](../README.md#roadmap), [CHANGELOG](../CHANGELOG.md) and the [v1.4.0 release](https://github.com/Jarcem/SEAN/releases/tag/v1.4.0). If you find a claim on this page that no longer matches reality — in either direction — please open an issue.

---

*See also: [Compare](compare.md) · [Licensing FAQ](licensing-faq.md) · [中文版](status.zh-CN.md)*
