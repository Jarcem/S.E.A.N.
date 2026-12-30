# Changelog / 变更日志

## v1.3.1 — 2026-12-31 · Clearer reusability review reasons and LLM failure logs / 可复用性复核原因拆分与 LLM 失败日志

> 本版本是 v1.3.0 之后的补丁版本，将蒸馏可复用性闸门的复核工单从统一提示拆分为明确原因：LLM 未配置、LLM 调用失败、每日预算耗尽，或 `reusable_confidence` 低于阈值（写出实际值与阈值）；同时把 LLM 调用失败写入服务端日志。发布说明与下载见 [GitHub Release v1.3.1](https://github.com/Jarcem/SEAN/releases/tag/v1.3.1)。`schema_migrations` 保持 v4，无数据迁移、API 或配置默认值变化；DSH Host 插件包未改动，仍为 1.2.0。
> This patch release after v1.3.0 splits the distillation reusability-gate review ticket from one combined message into explicit causes — LLM not configured, LLM call failed, daily budget exhausted, or `reusable_confidence` below its threshold with the observed value and threshold — and logs LLM call failures server-side. See [GitHub Release v1.3.1](https://github.com/Jarcem/SEAN/releases/tag/v1.3.1) for release notes and downloads. `schema_migrations` stays at v4 with no data migration or API/default changes; the DSH Host plugin package is unchanged at 1.2.0.

- **Explicit reusability review reasons / 可复用性复核原因拆分** — Distillation review tickets no longer use the combined `reusability unverified (LLM unavailable or low confidence)` message. They now state `reusability unverified (LLM not configured; deterministic fallback)`, `reusability unverified (LLM call failed; deterministic fallback; details in server logs)`, `reusability unverified (LLM daily budget exhausted; deterministic fallback)`, or `reusable_confidence X is below threshold Y; held for review` with the actual value and configured threshold. A ticket can show both the independent `confidence` and `reusable_confidence` threshold failures. Gate semantics are unchanged: `reusable=false` or empty title/summary still discards the turn, while low confidence, failures, missing configuration and exhausted budgets stay `provisional` for human review. / 蒸馏复核工单不再使用混合文案 `reusability unverified (LLM unavailable or low confidence)`，而是分别写明：LLM 未配置、LLM 调用失败、每日预算耗尽，或 `reusable_confidence` 低于阈值（含实际值与阈值）。同一条工单可同时列出相互独立的 `confidence` 与 `reusable_confidence` 阈值失败。闸门语义不变：`reusable=false` 或标题/摘要为空仍丢弃；低置信度、调用失败、未配置与预算耗尽仍只建 `provisional` 转人工复核。
- **Bounded LLM failure logging / 有界的 LLM 失败日志** — When a distillation LLM call or response parsing fails, SEAN writes one log line, `sean: distill LLM call failed (task=… session=… turns=…): <summary>`. The summary flattens whitespace and control characters and is truncated to 500 runes (plus an ellipsis); task/session IDs are quoted; the ticket only points to the logs. Prompts, turn content and API keys are not written to tickets. Daily-budget exhaustion avoids a provider call and is identified directly in the ticket. / 蒸馏 LLM 调用或响应解析失败时，服务端写入单行日志 `sean: distill LLM call failed (task=… session=… turns=…): <摘要>`；摘要去除空白与控制字符并压成单行，截断到 500 runes（再加省略号），task/session ID 会转义；工单只提示查看日志。提示词、轮次正文与 API Key 不写入工单；每日预算耗尽不发起 provider 调用，工单直接标明。
- **Tests and compatibility / 测试与兼容性** — New `internal/service/reusability_reason_test.go` covers not-configured, HTTP failure, invalid-JSON response, log content/format and control-character bounds, daily budget exhaustion, low `reusable_confidence` (both gates and reusable-only cases), and the discard path that creates no ticket; the README FAQ documents the ticket meanings. No database schema, HTTP/MCP API, configuration-default or dependency changes; v1.3.1 is a drop-in replacement for v1.3.0. / 新增测试覆盖未配置、HTTP 调用失败、非法 JSON 响应、日志内容/格式与控制字符边界、每日预算耗尽、低 `reusable_confidence`（两道门同时失败与仅可复用门失败）、以及不建工单的丢弃路径；README FAQ 说明工单含义。无数据库 schema、HTTP/MCP API、配置默认值或依赖变化；v1.3.1 可直接替换 v1.3.0。

## v1.3.0 — 2026-12-30 · Cross-platform turn-end hooks for mainstream agents / 主流 Agent 跨平台 turn-end 采集

> 本版本是 v1.2.0 之上的次版本，面向 DSH 之外的 Agent 平台新增统一的 turn-end 采集器、各平台原生 hook 配置与 Amp/OpenCode 插件，并同步 `POST /api/agent/turn` 覆盖率分母文档与发布流程；发布说明与下载见 [GitHub Release v1.3.0](https://github.com/Jarcem/SEAN/releases/tag/v1.3.0)（独立发布说明文件已收口到 GitHub Release 与本节，流程见 `RELEASING.md`）。DSH Host 插件包未改动，仍为 1.2.0（`sean-turn-hook-1.2.0.tgz` 保留在 v1.2.0 Release）；`schema_migrations` 保持 v4，无数据迁移。
> This minor release after v1.2.0 adds a unified cross-platform turn-end collector, native hook setups and Amp/OpenCode plugins for agents other than DSH, and syncs the `POST /api/agent/turn` coverage-denominator docs and the release process; see [GitHub Release v1.3.0](https://github.com/Jarcem/SEAN/releases/tag/v1.3.0) for release notes and downloads (standalone release-note files were consolidated into the GitHub Release and this section; process in `RELEASING.md`). The DSH Host plugin package is unchanged at 1.2.0 (the `sean-turn-hook-1.2.0.tgz` package remains on the v1.2.0 Release); `schema_migrations` stays at v4 with no data migration.

- **Cross-platform turn-end collector / 跨平台 turn-end 采集器** — `integrations/agent-turn-hook/sean_turn_hook.py` reads native hook payloads, extracts the final assistant message, maintains a contiguous per-session `turn_seq` in a local state file, and posts to `POST /api/events/turn-concluded` fail-open with no stdout noise. Supports Claude Code (`Stop`), Codex CLI (native `Stop` + `notify` fallback), Gemini CLI (`AfterAgent`), Qwen Code (`Stop`), Cursor (`afterAgentResponse` + `stop` cache), Grok Build terminal (`Stop`), Trae (`Stop`), WorkBuddy/CodeBuddy (transcript extraction), Windsurf Cascade (`post_cascade_response` / `_with_transcript`), Kiro (`Stop` best-effort), Cline (`TaskComplete` + `ui_messages.json` with `{"cancel": false}`), GitHub Copilot CLI (`agentStop` + transcript fallback), OpenCode (V1/V2 plugins), Amp (`agent.end` plugin), Continue (experimental) and the generic `--message-file` wrapper path for Aider/Roo Code/Zed.
- **Hook setup docs and tests / 平台配置与测试** — per-platform paths, config snippets and official references are in `integrations/agent-turn-hook/platforms/README.md`; `tests/test_sean_turn_hook.py` covers payload normalization, transcript fallbacks, Cursor two-event caching, Cline's JSON decision, fail-open behavior, per-session sequence/dedupe and a local mock SEAN endpoint (28 tests), and a dedicated `agent-turn-hook` CI job runs the suite. `project_id` / `knowledge_domain` remain optional and are omitted by default so SEAN Taxonomy Replan can classify auto-captured turns.
- **Coverage contract and docs / 覆盖率契约与文档同步** — `POST /api/agent/turn` is documented in the bilingual contract (`SEAN_AGENT_USAGE.md` and the byte-identical embedded `internal/api/agent_usage.md`) and exposed in `GET /api/agent/guide` as the Wiki-Hint coverage denominator; the DSH adapter README/helper explain opt-in reporting through `SEAN_AGENT_TURN_PATH=/api/agent/turn`. Grok Build `Stop` subagent filtering now keys only on `subagentType` / `subagent_type`, and the cross-platform collector submits only `turn-concluded`.
- **Release process / 发布流程** — removed the seven legacy standalone `RELEASE_NOTES_v*.md` files from `main`; release notes now live in the GitHub Release body and `CHANGELOG.md`, with the maintainer flow documented in `RELEASING.md`.

## v1.2.0 — 2026-12-30 · M1.1-A governance, security and rollback closure plus config hot-reload fixes / M1.1-A 治理、安全与回滚收口与配置热重载修复

> 本版本是 v1.1.2 之上的次版本，按 2026-12-30 修订口径完成 M1.1-A 工程收口，并修复全功能测试发现的 3 类配置热重载缺陷；发布说明与下载见 [GitHub Release v1.2.0](https://github.com/Jarcem/SEAN/releases/tag/v1.2.0)（本仓库不再保留独立 `RELEASE_NOTES_*.md`，发布流程见 `RELEASING.md`）。`schema_migrations` 保持 v4（新表随 `schema.sql` 幂等创建，旧库新列由启动迁移补齐）。R-07 真实评测口径暂缓；OSS 归档仅预留接口与配置，不真实对接。
> This minor release after v1.1.2 completes the 2026-12-30 M1.1-A engineering closure and fixes three config hot-reload gaps found in full functional testing; see [GitHub Release v1.2.0](https://github.com/Jarcem/SEAN/releases/tag/v1.2.0) for release notes and downloads (standalone `RELEASE_NOTES_*.md` files are no longer kept in this repository; see `RELEASING.md`). `schema_migrations` stays at v4 (new tables are created idempotently by `schema.sql`, new columns are added by startup migrations). R-07 remains deferred; OSS archival is reserved (interface/config only, no real OSS connection).

- **R-02 error-citation data path / 错误引用率数据通路** — new `error_citation_review` table, `POST/GET /api/admin/error-citation/reviews` (JSON or `format=jsonl` for `sean-eval review-report`), adopted-only validation, server-derived arm/activation-only, no self-review; `monitor.feedback.error_citation` and `by_activation_enabled`; monitor UI shows per-arm metrics, error-citation rates and a manual review form.
- **R-03 governance / 治理最小集** — persisted `authority_level/authority_reason/claim_key/claim_value/conflict_state/superseded_by`; expanded `authority_rules`; conflict candidates across the same ACL + knowledge domain with same-project priority; rule-based `claim_key/claim_value` normalization (numbers/units/dates/negations) without requiring embeddings; `merge_content` for LLM/human resolution; `include_expired` admin list flag; `POST /api/admin/knowledge/{id}/conflict/recheck`; conflict states and `superseded_by` updated on resolution. Document import remains a trusted direct path.
- **R-04 safe defaults and rollback / 安全默认与回滚** — default observation window remains 1h; `knowledge_version_chunk` snapshots all chunks per version; `POST /api/admin/knowledge/{id}/rollback` and `GET /api/admin/knowledge/{id}/versions`; restores chunks/title/summary/status, trims newer versions, syncs index and LLM-Wiki, writes `knowledge_version_rollback` audit; WebUI version history with rollback; legacy versions fall back to summary rebuild.
- **R-05 retention and erasure / 保留与擦除** — complete knowledge erase cleans version snapshots, Wiki read models/drafts/change events, classification, both sides of conflicts, feedback, activation graph, search/hint payloads, Wiki page and unreferenced source document/file; `DELETE /api/admin/sessions/{session_id}` erases session knowledge and artifacts; `archive_config` + `GET/POST /api/config/archive` + admin UI reserve OSS archival (`local` default works; `oss` stub returns an explicit error and never performs network I/O or deletes audit rows). Retention audit archiving now goes through the archiver.
- **R-06 input boundaries / 输入边界** — per-API-key token bucket (QPS/burst) and max concurrency across HTTP and MCP; per-IP admin limiter; per-IP login failure lockout; trust-proxy-aware `X-Forwarded-For`/`X-Real-IP`; `Secure` session cookies over TLS or explicit flag; per-request upload cap; SSRF download pins validated public IPs at dial time with redirect revalidation.
- **Permissions / 权限** — independent `feedback` Casbin action (`rd-agent`/`reviewer`/`web-user` on `knowledge/*`, admin wildcard, not `maintenance-bot`); `search_feedback` scope mapping with backward-compatible `search`/`knowledge:search`; MCP and HTTP checks use `feedback`, audit remains `search_feedback`.
- **Config hot reload / 配置热重载** — backup/alert intervals now reschedule pending scheduler jobs; Wiki-M plan `enabled`/`interval_minutes`/`merge_window_seconds` are enforced (per-domain last-run gating and merge-window deferral); update-check config saves wake the periodic checker so a new interval resets its timer; tests cover API round-trips, runtime effects, UI forms and scheduler gating.

## v1.1.2 — 2026-12-29 · WebUI update-notice link fix and documentation sync / WebUI 更新提示链接修复与文档同步

> 本版本是 v1.1.1 之后的补丁版本，修复监控页更新提示的 Release 链接，并同步 DSH 插件安装说明与公开文档；发布说明与下载见 [GitHub Release v1.1.2](https://github.com/Jarcem/SEAN/releases/tag/v1.1.2)。
> This patch release after v1.1.1 restores the monitor's update-notice Release link and syncs DSH plugin installation notes and public documentation; see [GitHub Release v1.1.2](https://github.com/Jarcem/SEAN/releases/tag/v1.1.2) for release notes and downloads.

### WebUI update notice / WebUI 更新提示

#### English

- **Release link restored**: the monitor status card's “发现新版本 … · 查看 Release” anchor now uses the existing `safeLink()` helper, so it carries a real `href` and opens the latest release's GitHub `html_url` in a new tab (`rel="noopener noreferrer"`). Previously the code called `el('a', { href: ... })`, but `el()` intentionally ignores raw `href`/`src` attributes, leaving the anchor without a destination.
- **Regression coverage**: a new `internal/web` test asserts that the update notice uses `safeLink()` and that the admin script does not build anchors with raw `href` attributes.
- **Compatibility**: no database schema, migration, configuration-default or HTTP API changes; v1.1.2 is a drop-in replacement for v1.1.1. Update checking remains read-only.

#### 中文

- **修复 Release 链接**：监控服务状态卡中的「发现新版本 … · 查看 Release」锚点改用现有 `safeLink()`，带真实 `href`，在新标签页打开最新 Release 的 GitHub `html_url`（`rel="noopener noreferrer"`）。此前代码使用 `el('a', { href: ... })`，但 `el()` 会有意忽略裸 `href`/`src` 属性，导致锚点没有跳转目标。
- **回归测试**：新增 `internal/web` 测试，断言更新提示使用 `safeLink()`，且管理端脚本不再用裸 `href` 构造锚点。
- **兼容性**：无数据库 schema、迁移、配置默认值或 HTTP API 变化；v1.1.2 是 v1.1.1 的直接替换版本。更新检查仍为只读。

### DSH plugin and documentation / DSH 插件与文档

- **DSH turn-hook install notes**: README documents the prebuilt `sean-turn-hook-1.1.1.tgz` package from the v1.1.1 release, the source-install command and the official DSH plugin catalog listing. The plugin package is unchanged and remains at version 1.1.1.
- **Documentation sync**: README, CHANGELOG, release notes, evaluation CLI help and report text now use neutral public descriptions; technical boundaries remain documented.
- **DSH turn-hook 安装说明**：README 补充 v1.1.1 release 的预构建包 `sean-turn-hook-1.1.1.tgz`、源码安装命令与官方 DSH 插件目录说明。插件包本次未变，仍为 1.1.1。
- **文档同步**：README、CHANGELOG、发布说明、评测 CLI 帮助与报告文本统一为中性公开表述；技术边界仍保留。

## v1.1.1 — 2026-12-29 · Repository move, SHA-256 CI, DSH 0.4 and confidence-config fixes / 仓库迁移、SHA-256 CI、DSH 0.4 与置信度配置修复

> 本版本是 v1.1.0 之后的补丁版本，汇总仓库更名与 Go module path 迁移、SHA-256 仓库 CI 修复、DSH 0.4.0-rc.1 Hook 兼容，以及 MVP/Wiki-M 置信度动态配置修复；发布说明与下载见 [GitHub Release v1.1.1](https://github.com/Jarcem/SEAN/releases/tag/v1.1.1)。
> This patch release after v1.1.0 aggregates the repository rename and Go module path migration, SHA-256 repository CI repair, DSH 0.4.0-rc.1 hook compatibility and the MVP/Wiki-M dynamic confidence-configuration fix; see [GitHub Release v1.1.1](https://github.com/Jarcem/SEAN/releases/tag/v1.1.1) for release notes and downloads.

### Repository rename and Go module path / 仓库更名与 Go 模块路径

#### English

- **Repository rename**: the public repository moved from `Jarcem/S.E.A.N.` to [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN). README clone/run instructions, release and download links, the update-check default endpoint and documentation now use the new URL; GitHub redirects the old links.
- **Go module path**: changed from `github.com/Jarcem/S.E.A.N` to `github.com/Jarcem/SEAN`; all internal imports, tests and fixtures were updated. v1.1.1 and later use the new module path while v1.1.0 and earlier tags keep the old one; downstream Go consumers should update their imports. `go install github.com/Jarcem/SEAN/cmd/sean@latest` now resolves to v1.1.1 with the new path.
- **Update-check compatibility**: v1.1.1 binaries default to `https://api.github.com/repos/Jarcem/SEAN/releases/latest`. The v1.1.0 assets remain unchanged and embed the old endpoint, which GitHub redirects (301) to the renamed repository, so existing installations keep receiving update checks.

#### 中文

- **仓库更名**：公开仓库由 `Jarcem/S.E.A.N.` 更名为 [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN)。README 的克隆/运行说明、Release 与下载链接、更新检查默认端点及相关文档均已切换到新地址；旧链接由 GitHub 自动重定向。
- **Go 模块路径**：由 `github.com/Jarcem/S.E.A.N` 改为 `github.com/Jarcem/SEAN`，全部内部 import、测试与 fixture 已同步更新。v1.1.1 及后续版本使用新 module path，v1.1.0 及更早 tag 保留旧路径；下游 Go 使用方需更新 import 路径。`go install github.com/Jarcem/SEAN/cmd/sean@latest` 现在解析到 v1.1.1 并匹配新路径。
- **更新检查兼容性**：v1.1.1 二进制默认使用 `https://api.github.com/repos/Jarcem/SEAN/releases/latest`。已发布的 v1.1.0 资产保持不变，仍内嵌旧仓库地址；GitHub 会将旧 API 路径 301 重定向到新仓库，已有安装的更新检查可继续工作。

### CI for SHA-256 repositories / SHA-256 仓库 CI 修复

- **Workflows**: the repository uses the SHA-256 object format; `actions/checkout@v4` initialized a SHA-1 repository and every job failed during checkout. `ci.yml` and `pg-ci.yml` now use `actions/checkout@v7`, `actions/setup-go@v7` and `actions/setup-python@v7`; `pg-ci` reads `go-version-file: go.mod` (Go 1.27.3) instead of pinning Go 1.22. Both workflows pass on v1.1.1.
- **CI 工作流**：仓库使用 SHA-256 对象格式，旧 `actions/checkout@v4` 按 SHA-1 初始化仓库导致所有 job 在 checkout 阶段失败。`ci.yml` 与 `pg-ci.yml` 现使用 `actions/checkout@v7`、`actions/setup-go@v7`、`actions/setup-python@v7`；`pg-ci` 改为读取 `go-version-file: go.mod`（Go 1.27.3），不再固定 Go 1.22。v1.1.1 上两条工作流均已通过。

### DSH 0.4 turn-hook compatibility / DSH 0.4 兼容

- dsh-turn-hook: widen `engines.dsh` from `^0.3.0-rc.4` to `^0.4.0-rc.1` so the plugin loads on DSH 0.4.0-rc.1. The hook surfaces (`ctx.on("session/event")`, `ctx.on("session/disposed")`, event shapes, `ctx.logger`) are unchanged by the v0.3.0-rc.4 → v0.4.0-rc.1 upgrade guides.
- dsh-turn-hook：将 `engines.dsh` 从 `^0.3.0-rc.4` 放宽为 `^0.4.0-rc.1`，使插件可在 DSH 0.4.0-rc.1 加载。hook 使用的接口（`ctx.on("session/event")`、`ctx.on("session/disposed")`、事件形状、`ctx.logger`）在 v0.3.0-rc.4 → v0.4.0-rc.1 升级指南中无变更。

### Dynamic confidence-gate fallback and explicit zero config persistence / 置信度门槛动态回退与显式零值配置持久化

#### English

- **Wiki-M confidence fallback follows MVP**: for a knowledge domain without a saved Wiki maintenance plan, the Wiki-M risk policy `min_confidence` now falls back to the MVP `reusable_min_confidence` (default 0.7; 0 disables the confidence floor). A saved per-domain plan keeps its own `risk_policy.min_confidence` and overrides the fallback.
- **Web UI dynamic behavior**: saving `reusable_min_confidence` in the MVP form now affects both the distillation reusability gate and the default Wiki-M confidence gate immediately. New Wiki plan forms prefill `min_confidence` from the current MVP value and explain the precedence; generated review-ticket reasons identify the Wiki-M risk policy, knowledge domain and whether a saved or default plan was used.
- **Explicit zero persistence**: `ParseMVPConfig` now applies defaults only when a field is absent, so explicit zeros saved from the UI (`reusable_min_confidence`, `hybrid_default_valid_days`, `wiki_hint_limit`, `wiki_hint_summary_chars`) survive reloads and restarts instead of reverting to defaults.
- **Existing tickets**: tickets created before a threshold change remain open for manual review; the changed threshold applies to tickets generated afterwards.

#### 中文

- **Wiki-M 置信度回退遵循 MVP**：未保存 Wiki 维护计划的知识域，其风险策略 `min_confidence` 现在回退到 MVP `reusable_min_confidence`（默认 0.7；0 表示不设置信度下限）。已保存的知识域计划仍以自身 `risk_policy.min_confidence` 为准并覆盖回退值。
- **Web UI 动态生效**：在 MVP 表单保存 `reusable_min_confidence` 后，会立即同时影响蒸馏可复用性闸门与默认 Wiki-M 置信度闸门。新建 Wiki 计划表单会用当前 MVP 值预填 `min_confidence` 并说明优先级；生成的复核工单原因会标明 Wiki-M 风险策略、知识域以及使用的是已保存计划还是默认回退。
- **显式零值持久化**：`ParseMVPConfig` 现在仅在字段缺失时套默认值，因此从 UI 显式保存的零值（`reusable_min_confidence`、`hybrid_default_valid_days`、`wiki_hint_limit`、`wiki_hint_summary_chars`）在重载/重启后不再被重置为默认值。
- **存量工单**：阈值变更前已生成的复核工单不会自动关闭，仍需人工复核；新阈值作用于之后生成的工单。

## v1.1.0 — 2026-12-28 · M1.1 closure, SNN-V/AUC and operations hardening / M1.1 收口、SNN-V/AUC 与运维加固

> 本版本汇总 2026-12-27 的 M1.1 收口、SNN-V、AUC、配置项补齐与无感自重启等工作；详细实现与剩余边界见 `README.md` / `README.zh-CN.md`，发布说明与下载见 [GitHub Release v1.1.0](https://github.com/Jarcem/SEAN/releases/tag/v1.1.0)。
> This release aggregates the 2026-12-27 M1.1 closure, SNN-V, AUC, Web UI configuration coverage and seamless self-restart work; see `README.md` / `README.zh-CN.md` for details and remaining boundaries, and [GitHub Release v1.1.0](https://github.com/Jarcem/SEAN/releases/tag/v1.1.0) for release notes and downloads.

### Seamless self-restart for restart-required configuration / 需重启配置的无感自重启

#### English

- **Automatic self-restart**: saving model or storage configuration through `POST /api/config/models` / `POST /api/config/storage` now triggers a graceful automatic restart when the saved config differs from the active process. The response is sent first (and includes `auto_restart: true` plus the existing `restart_required`), then the HTTP server drains, the scheduler executor and Python worker stop, an `auto_restart` audit event is written, active admin sessions are handed off, the store closes, and the process image is replaced with the same executable and environment.
- **Zero(ish)-downtime handoff**: on Unix the HTTP listener is duplicated with close-on-exec cleared and inherited via `SEAN_LISTENER_FD`, so the port stays bound and connections queue in the kernel while the nested process opens the store/worker instead of receiving connection refusals. `syscall.Exec` preserves the PID (container PID 1 friendly). The replacement removes `SEAN_LISTENER_FD` after adopting it. Windows falls back to spawning the replacement and exiting the old process (brief reconnect gap possible).
- **Admin session preservation**: active unexpired sessions are serialized to a 0600 `.sean-restart-sessions-<nonce>.json` file in the data dir and the random nonce is passed through `SEAN_RESTART_HANDOFF`; the new process imports them, validates each API-key session against the newly opened database (keys missing/inactive are dropped; user sessions only need to be unexpired), and deletes the file. Stale handoff files older than 10 minutes are cleaned at startup. The admin UI shows “service is auto-restarting…”, polls `/ready` (minimum wait so it doesn't observe the old process), reloads the model/storage config, and clears the pending-restart badge without a manual reload or re-login when the same database is used.
- **Behavior / limits**: config saves on an in-process API test server without a host restart hook behave as before (`restart_required` only); `-stdio` never restarts. Self-restart resets in-process metrics and rate limits; embedding model/dimension changes still need an index rebuild; DB backend switches still do not migrate data and may invalidate sessions whose keys are absent in the new DB; a storage config that cannot start will make the replacement exit (same risk as a manual restart).

#### 中文

- **自动自重启**：通过 `POST /api/config/models` / `POST /api/config/storage` 保存模型或存储配置时，若保存值与当前进程生效配置不同，服务会在返回响应后自动优雅重启。顺序为：先返回响应（含既有 `restart_required` 与新增 `auto_restart: true`），再排空 HTTP 连接、停止调度器与 Python Worker、写入 `auto_restart` 审计、交接活跃管理会话、关闭业务库，最后以同一可执行文件与环境替换进程。
- **近乎无中断交接**：Unix 下复制 HTTP 监听 socket 并清除 close-on-exec，经 `SEAN_LISTENER_FD` 交给新进程，端口保持绑定，新进程初始化期间连接在内核队列等待而不会被拒绝；`syscall.Exec` 保持 PID 不变（对容器 PID 1 友好）。新进程接管后清除 `SEAN_LISTENER_FD`。Windows 回退为拉起新进程后退出旧进程，可能有短暂重连窗口。
- **管理会话保持**：把未过期的活跃会话写入数据目录下 0600 的 `.sean-restart-sessions-<nonce>.json` 临时文件，随机 nonce 经 `SEAN_RESTART_HANDOFF` 传递；新进程导入后逐个校验 API Key 在新打开的数据库中仍存在且有效（缺失/失效则丢弃；user 会话仅校验未过期），随后删除文件。启动时清理超过 10 分钟的陈旧交接文件。管理端显示“服务正在自动重启…”，轮询 `/ready`（带最小等待避免读到旧进程），重启完成后自动重新读取模型/存储配置并清除“待重启”标记；同一数据库场景下无需手动刷新或重新登录。
- **行为与边界**：在未设置宿主重启钩子的进程内 API 测试环境中，配置保存行为保持不变（仅返回 `restart_required`）；`-stdio` 不触发重启。自重启会重置进程内指标与限流计数；Embedding 模型/维度变更仍需重建索引；切换数据库后端仍不迁移数据，且新库中不存在对应 Key 的旧会话会失效；若保存的新存储配置无法启动，替换进程会退出（与手动重启风险相同）。

### SNN relatedness default 0.37 and GitHub Release update check / SNN 关联性默认 0.37 与 GitHub Release 更新检查

#### English

- **SNN relatedness default weight**: `DefaultTaxonomyReplanConfig()` now sets `snn_relatedness_weight=0.37` (previously `0`). The weighted relatedness continues to be sent to taxonomy classification as an additional feature (with raw score, weight and weight version recorded in the audit trail) and observed in `sean_snn_relatedness_score`; the admin Taxonomy form hint and docs reflect the new default. Existing stored taxonomy configs keep their saved value; fresh or unset configs use 0.37. Validation still requires `[0,1]`.
- **GitHub Release update check**: new `internal/updatecheck` package and `internal/version` package centralize the current application version across CLI/HTTP/MCP/monitor. In HTTP server mode, SEAN runs a read-only check immediately at startup and then every hour (default `1h`; override with `SEAN_UPDATE_CHECK_ENABLED=false` to disable, `SEAN_UPDATE_CHECK_INTERVAL` to change cadence) against the GitHub Release latest API `https://api.github.com/repos/Jarcem/SEAN/releases/latest` (override endpoint with `SEAN_UPDATE_CHECK_URL`; optional token via `SEAN_UPDATE_CHECK_TOKEN`). The checker parses the release tag with semver comparison (leading `v`, 1–3 components, pre-release rules, build metadata ignored), records status/latest version/URL/checked time in settings under `update_check_status`, exposes it as `update` in `GET /api/admin/monitor` and in the monitor service-status card, logs available updates, and writes a one-time `update_available` audit for each newly discovered latest version. Failed checks persist the error, preserve last successful release metadata, and never block startup. It is read-only (no download/install). `-stdio` mode does not run the check. Tests cover release fetch, update/up-to-date/prerelease/error paths, semver compare, monitor exposure, service persistence/audit idempotency and helper defaults.
- **Update-check configuration in Web UI/API**: `GET/POST /api/config/update-check` and the admin **Configuration → Update check** form manage `enabled`, `interval_minutes`, `release_api_url` and a write-only `token` (stored under settings `update_check_config`; token never returned, empty keeps the stored value). Saved config overrides environment defaults for enabled/interval; empty URL/token fall back to env. Saving audits `config_change` and, when enabled, triggers an immediate background check. The server loop reloads config dynamically (disabled config polls every 30s so UI re-enable needs no restart).
- **Web UI configuration coverage**: added admin forms for SNN feedback learning (all `activation_feedback` fields), online A/B experiment config (`/api/config/experiment`), update-check config, dynamic `role_binding` list/create/delete on the API Key tab, and `llm_cache_ttl_seconds` in the MVP form (persisted TTL overrides `LLM_CACHE_TTL_SECONDS`; cache is recreated when TTL changes). Existing forms already covered token/scope budgets, call limits, breakers, Wiki-Hint, R-09 gap policy, relatedness weight and Wiki-M risk policy.
- **Limits**: update checks use the public GitHub API without a token by default (optional token supported) and are informational only.

#### 中文

- **SNN 关联性默认权重**：`DefaultTaxonomyReplanConfig()` 的 `snn_relatedness_weight` 由 `0` 调整为 `0.37`。加权关联性继续作为 taxonomy 分类的附加特征（审计记录原始分、权重与权重版本）并记录 `sean_snn_relatedness_score`；管理端 Taxonomy 表单提示与文档同步新默认值。已保存的 taxonomy 配置保持原值，新库/未保存配置使用 0.37；校验范围仍为 `[0,1]`。
- **GitHub Release 更新检查**：新增 `internal/updatecheck` 与 `internal/version`，CLI/HTTP/MCP/监控统一使用当前应用版本。HTTP 服务模式启动时立即执行一次只读检查，之后每小时执行一次（默认 `1h`；`SEAN_UPDATE_CHECK_ENABLED=false` 可关闭，`SEAN_UPDATE_CHECK_INTERVAL` 可调间隔），请求 GitHub Release latest API `https://api.github.com/repos/Jarcem/SEAN/releases/latest`（`SEAN_UPDATE_CHECK_URL` 可覆盖端点，`SEAN_UPDATE_CHECK_TOKEN` 可提供可选 token）。检查器按语义化版本比较 release tag（支持前导 `v`、1–3 段版本、预发布规则、忽略 build metadata），将状态/最新版本/URL/检查时间持久化到 settings `update_check_status`，通过 `GET /api/admin/monitor` 的 `update` 字段及监控页服务状态卡片展示，发现更新时写日志，并为每个新发现的最新版本写一次 `update_available` 审计。检查失败保存错误并保留上次成功元数据，不阻塞启动；仅检查不下载/安装。`-stdio` 模式不执行检查。测试覆盖 Release 获取、有更新/已最新/预发布/错误路径、版本比较、监控展示、service 持久化与审计幂等、辅助默认值。
- **更新检查 Web UI/API 配置**：`GET/POST /api/config/update-check` 与管理端 **配置 → 更新检查** 表单管理 `enabled`、`interval_minutes`、`release_api_url` 与只写 `token`（存 settings `update_check_config`；token 不回显，留空保持原值）。已保存配置覆盖 enabled/interval 环境默认值；URL/token 留空回退环境变量。保存写 `config_change` 审计，启用时立即触发后台检查；服务循环动态读取配置（禁用时每 30 秒轮询，Web UI 重新启用无需重启）。
- **Web UI 配置覆盖补齐**：管理端新增 SNN 反馈学习全字段表单、在线 A/B 实验配置（`/api/config/experiment`）、更新检查配置、API Key 页动态 `role_binding` 列表/新增/删除，以及 MVP 表单的 `llm_cache_ttl_seconds`（持久化 TTL 优先于 `LLM_CACHE_TTL_SECONDS`，TTL 变化时重建缓存）。此前表单已覆盖 token/scope 预算、调用上限、断路器、Wiki-Hint、R-09 缺号策略、相关性与 Wiki-M 风险策略。
- **限制**：更新检查默认使用公开 GitHub API（可配 token，限流较低时可能失败，会在监控中显示错误），仅作提示不自动更新。

### M1.1 residual closure: evidence chain, unified LLM budgets, dynamic role bindings and complete Wiki-M Patches / M1.1 遗留收口：证据真实性链、统一 LLM 预算、动态角色绑定与 Wiki-M 完整 Patch

#### English

- **Evidence authenticity chain**: `evidence` gains `source_document_id`, `content_hash`, `verification` and `verified_at` (schema + idempotent migrations). `VerifyEvidenceChain` validates proposal and distillation evidence at write time against (a) an internal `chunk_id` or source document matched by id/filename/URL within the same ACL, (b) `chat` refs `session:<sid>#turn-N`/`turn-N..M` against persisted turn digests, (c) otherwise marks `self_attested`; conflicts are marked `mismatch`. Verification does not require the raw source blob (tested after deleting it). The quality gate requires at least one `verified_*` evidence chain and rejects `mismatch`/unverified internal claims; self-attested evidence and evidence-free proposals stay `provisional`, and caller confidence is capped and cannot bypass verification. `include_evidence` exposes the chain fields.
- **Multi-knowledge Docling imports + real structure edges (SNN-V2)**: documents with two or more positive page numbers now produce one knowledge item per page (`<filename> · P<page>`, per-page chunks/evidence, same source document/ACL); single-page and embedded imports keep the legacy single-knowledge behaviour. All items are saved/indexed first, then similarity (top-3, same-source members skipped) and `connectStructureEdges` run; adjacent pages materialise symmetric `explicit_link/source=structure` edges at 0.6 (same-doc/no-page 0.9, cap 8), and re-imports remove stale edges. Tests cover multi-page import, search evidence chains, caps, ACLs and re-import cleanup.
- **R-08 unified LLM budgets, cache and breaker coverage**: all LLM call sites (distillation, conflict resolution, Wiki-M patches/drafts, taxonomy) route through one `completeLLM` accounting gateway. `daily_distill_limit` and project/domain count maps still count successful reusable distillations (backward compatible); `daily_token_limit` now charges every provider attempt across all purposes (actual usage or estimated tokens; failures/retries included); new `daily_llm_call_limit`, `project_daily_token_limits`, `domain_daily_token_limits` plus an opt-in bounded in-process cache (`LLM_CACHE_TTL_SECONDS`, default 0) whose hits record `cache_hits` with zero provider cost. Monitor `distill_budget` exposes attempts/failures/retries/tokens_estimated/cache_hits/by_purpose per-scope usage; admin MVP form gained the new fields. The session auto-publish breaker now covers `propose_knowledge` (optional `session_id`) and observation promotion (`SourceSessionID`), recording conflict/duplicate/detector outcomes and holding auto-publish candidates `provisional` with review tickets when open.
- **R-11 fail-safe self-reinforcement guard**: with `session_id`, own-session non-active knowledge is excluded from base results, activation seeds, propagation and activation-only results; without `session_id`, the guard fails safe by returning active knowledge only. Responses expose `self_reinforcement` (`off`/`applied`/`degraded`) and HTTP responses set `X-SEAN-Self-Reinforcement`; both embedded and LanceDB paths plus Wiki-Hint follow the guard. Existing tests were updated to pass sessions where generic search behaviour is tested; no-session behaviour is explicitly degraded.
- **Dynamic role_binding runtime**: new store CRUD, startup loading of `role_binding` rows into Casbin g rules, and immediate incremental updates; binding-aware `EnforcePrincipal`/`Allowed`/`AllowedDomains` (within the key's own ACL base role + bindings apply; extra bound ACLs apply only the binding role; global admin binding is global; scopes still enforced, fail-closed cross-ACL when no bindings). `POST /api/admin/role-bindings` is now a real binding upsert, with new `GET /api/admin/role-bindings` and `DELETE /api/admin/role-bindings/{id}`; `PATCH /api/admin/api-keys/{id}` and legacy `update_api_key=true` retain key role/ACL updates; binding changes audit and revoke affected sessions; a pre-existing enforcer lock race was fixed.
- **Wiki-M complete Patches and impact analysis**: `wiki_draft` adds patch type, evidence IDs, confidence, target, merge targets, decision ticket, before knowledge version/status, published commit/version and creator. All seven types (`Create/Update/Link/Correct/Conflict/Expire/Merge`) are implemented with a strict LLM JSON contract, deterministic fallbacks (held for review, never auto-published), evidence/secret/high-risk/confidence gates, stale optimistic locking, index-failure compensation, Merge supersede + redirect, Expire de-indexing and rollback. Impact analysis resolves explicit links (both directions, non-feedback), shared source documents, same project/domain lineage, conflicts/tickets and Wiki internal links/backlinks; new APIs `/api/admin/wiki/impact`, `/api/admin/wiki/patches/generate`, `/api/admin/wiki/drafts/{id}/approve|reject|rollback`, `/api/admin/wiki/patches/{id}/rollback` (existing list/apply retained). Maintenance auto-selects patch types and protects held drafts from reconcile bypass.
- **SNN-V / AUC residual engineering**: `search_event` adds `hint_id`, `contract_version`, `entry_source`; MCP/HTTP search and recall accept `hint_id`/`contract_version` with validation (unknown hint or mismatched session → 400); Wiki-Hint metrics use exact `hint_id → search_event → adopted` chains when present and fall back to the same-session 30-minute window only for unlinked hints, exposing attribution counts/mode. Experiment report validates `assignment_source` randomization, scope mismatches and duration (≥14 days). SNN relatedness weight is applied in taxonomy with audit and `sean_snn_relatedness_score` histogram. Activation maintenance and graph-health POST prune legacy over-cap explicit links with audits. `/api/agent/search`, `/recall` and `/wiki-hint` get per-IP rate limits (120/120/240 per minute, `429 E4291`). Added `data/eval/snn-v/usage-baseline-20261222.json` (documented provisional baseline) and eval data notes. Server `server_elapsed_ms` is returned by search and preferred by the eval harness for latency P50/P95 (client RTT fallback), with tests.
- **Limits**: budget counters are process-mutex based (multi-instance not strictly atomic); the LLM cache is in-memory/opt-in. HTTP `propose_knowledge` writes only to the key's own ACL. Role bindings load from `role_binding` only (no `casbin_policy` persistence). `wiki_summary_card` is written mainly on manual edit, and Wiki-Hint uses hybrid retrieval. R-05/R-12 backup-restore and PostgreSQL end-to-end evidence remain deferred.

#### 中文

- **证据真实性链**：`evidence` 新增 `source_document_id`、`content_hash`、`verification`、`verified_at`（schema + 幂等迁移）。`VerifyEvidenceChain` 在提案/蒸馏写入时验证：按 `chunk_id` 或同 ACL 内 id/文件名/URL 匹配来源文档；`chat` 引用 `session:<sid>#turn-N`/`turn-N..M` 匹配已持久化 turn digest；其余记为 `self_attested`；不一致记 `mismatch`。验证不依赖原始来源 blob（删除后仍可验证，已测）。质量门要求至少一条 `verified_*` 证据链并拒绝 `mismatch`/未验证内部引用；仅自述或无证据保持 `provisional`，调用方 confidence 受上限约束且不能绕过验证。`include_evidence` 返回证据链字段。
- **多页 Docling 导入与结构化边（SNN-V2）**：含两个及以上正页码的文档按页生成知识（`<filename> · P<page>`，逐页 chunk/证据，同 source document/ACL）；单页与嵌入式导入保持原单条知识行为。先保存/索引全部知识，再运行相似度（top-3，跳过同源成员）与 `connectStructureEdges`；相邻页生成对称 `explicit_link/source=structure` 边（0.6；同文档/无页码 0.9，上限 8），重导入清理旧边。测试覆盖多页导入、搜索证据链、上限、ACL 与重导入清理。
- **R-08 统一 LLM 预算、缓存与断路器覆盖**：全部 LLM 调用点（蒸馏、冲突裁决、Wiki-M patch/draft、taxonomy）统一经 `completeLLM` 记账网关。`daily_distill_limit` 与项目/知识域次数映射仍统计成功可复用提炼（保持兼容）；`daily_token_limit` 统计全部用途的每次 provider 尝试（真实用量或估算 token，含失败/重试）；新增 `daily_llm_call_limit`、`project_daily_token_limits`、`domain_daily_token_limits` 及可选有界进程内缓存（`LLM_CACHE_TTL_SECONDS`，默认 0），缓存命中记 `cache_hits`、不计 provider 成本。监控 `distill_budget` 暴露 attempts/failures/retries/tokens_estimated/cache_hits/by_purpose 与 scope 用量；管理端 MVP 表单补齐字段。会话自动发布断路器扩展到 `propose_knowledge`（可选 `session_id`）与观察期晋升（`SourceSessionID`），记录冲突/重复/检测失败结果，打开时保持 `provisional` 并建复核工单。
- **R-11 fail-safe 自强化防护**：有 `session_id` 时，同会话非 active 知识从基础结果、激活种子、传播与 activation-only 结果中排除；无 `session_id` 时 fail-safe 仅返回 active 知识。响应暴露 `self_reinforcement`（`off`/`applied`/`degraded`），HTTP 同时设置 `X-SEAN-Self-Reinforcement`；嵌入式与 LanceDB 路径及 Wiki-Hint 均遵循。测试中需要通用检索行为的用例改为传 session；无 session 行为明确降级。
- **动态 role_binding 运行时**：新增 store CRUD、启动加载 `role_binding` 为 Casbin g 规则与增量即时更新；`EnforcePrincipal`/`Allowed`/`AllowedDomains` 支持绑定（自身 ACL 内 base role + bindings 生效；额外绑定 ACL 只应用绑定角色；全局 admin 绑定全局生效；scopes 继续校验；无绑定时跨 ACL 仍 fail-closed）。`POST /api/admin/role-bindings` 改为真正 upsert，新增 `GET /api/admin/role-bindings`、`DELETE /api/admin/role-bindings/{id}`；`PATCH /api/admin/api-keys/{id}` 与旧 `update_api_key=true` 保留 Key 角色/ACL 更新；绑定变更写审计并吊销相关会话；修复既有 enforcer 锁竞争。
- **Wiki-M 完整 Patch 与影响面分析**：`wiki_draft` 新增 patch 类型、证据 IDs、置信度、target、合并目标、决策单、前后知识版本/状态、发布 commit/version 与创建者。实现七类 Patch（`Create/Update/Link/Correct/Conflict/Expire/Merge`）：严格 LLM JSON 合约、确定性 fallback（只 hold 复核，不自动发布）、证据/密钥/高风险/置信度门、乐观锁 stale、索引失败补偿、Merge supersede + redirect、Expire 去索引与回滚。影响面覆盖双向显式边（非 feedback）、同源文档、同项目/域谱系、冲突/工单与 Wiki 内链/反链；新增 `/api/admin/wiki/impact`、`/patches/generate`、`/drafts/{id}/approve|reject|rollback`、`/patches/{id}/rollback`（保留 list/apply）；维护任务自动选型并避免 reconcile 绕过 held 草稿。
- **SNN-V / AUC 剩余工程**：`search_event` 增加 `hint_id`、`contract_version`、`entry_source`；MCP/HTTP search/recall 接受 `hint_id`/`contract_version` 并校验（未知 hint 或 session 不一致返回 400）；Wiki-Hint 指标优先使用精确 `hint_id → search_event → adopted` 链，仅对无精确链的 hint 回退同 session 30 分钟近似，并暴露归因计数/模式。实验报告校验 `assignment_source` 随机化、scope 越界与时长（≥14 天）。SNN relatedness 权重接入 taxonomy 与审计、`sean_snn_relatedness_score` 直方图。激活维护与 graph-health POST 自动裁剪历史超上限显式边并审计。`/api/agent/search`、`/recall`、`/wiki-hint` 加 per-IP 限流（120/120/240 每分钟，`429 E4291`）。新增 `data/eval/snn-v/usage-baseline-20261222.json`（文档化 provisional 基线）与 eval 数据说明。搜索响应新增 `server_elapsed_ms`，评测优先用它计算延迟 P50/P95（缺失时回退客户端 RTT）并附测试。
- **限制**：预算计数基于进程锁（多实例非严格原子）；LLM 缓存为进程内可选项。HTTP `propose_knowledge` 仍只写入 Key 自身 ACL。角色绑定仅加载 `role_binding`（未持久化 `casbin_policy`）。`wiki_summary_card` 仍主要只在人工编辑写入，Wiki-Hint 复用混合检索。R-05/R-12 备份恢复与 PostgreSQL 端到端证据仍暂缓。

### SNN-V and AUC: graph learning, evaluation and usage loop / SNN-V 与 AUC：图学习、评测与使用率闭环

#### English

- **SNN-V3 feedback→Hebbian**: new `GET/POST /api/config/activation-feedback` (defaults: `enabled=false`, `window_days=30`, `initial_weight=0.2`, `cap=0.9`, `delta_pos=0.1`, `neg_coeff=0.5`, `delta_neg=0.05`, `min_adopted_per_search=2`, `max_adopted_per_search=10`, `session_dedupe_days=30`). When enabled, `RunActivationMaintenance` idempotently recomputes symmetric `feedback_cooccur`/`source=feedback` edges from the current feedback state: adopted pairs require 2–10 adopted items (more is ignored and audited), outcome weights are success=1.0 / partial=0.5 (failed/unknown=0), session+pair dedupe applies within the window, `C_neg` counts distinct searches with one adopted and one rejected item, `C_eff=max(0, C_pos-0.5*C_neg)`, and `w=min(cap, initial+delta_pos*C_eff)` when `C_pos>0`. Negative signals only lower feedback edges and never create negative edges or modify explicit edges; stale feedback edges are deleted; `activation_feedback_learned`, `activation_feedback_rejected_penalty` and edge-removal audits are written. `buildActivationGraph` merges `implicit_cooccur` and `feedback_cooccur` for the same pair by taking the larger weight (one edge), while explicit links remain separate.
- **SNN-V2 edge supply and graph health**: manual links via `POST/GET /api/admin/knowledge/{id}/links` and `DELETE /api/admin/knowledge/{id}/links/{target}` (admin publish permission, same ACL only, symmetric weight 0.8, per-node manual cap 10 and total explicit cap 20, reasons and add/remove/prune audits). Imports generate `explicit_link`/`structure` edges for knowledge sharing a source document (same-doc 0.9, adjacent-page 0.6, per-node cap 8, deterministic); the current importer emits one knowledge item per document, so structure edges need multi-knowledge documents to materialize. `GET/POST /api/admin/activation/graph-health` reports edge counts by type/source, node counts, isolated nodes, degree distribution, feedback edge share, explicit-neighbor cap violations, propagatable nodes, feedback config and an A/B precheck (`activation_only_exposure_rate` and `ready` at ≥50% with cap violations=0).
- **SNN-V4 offline evaluation and A/B reporting**: new `cmd/sean-eval` with `run` (reads `evalset.jsonl`, performs paired on/off `POST /api/agent/search` calls, writes `calls.jsonl`, `report.md`, `summary.json`, `protocol.json`; computes gold_hit, gold_recall, `incremental_gold_hit` on `snn_win` with paired bootstrap 95% CI and exact McNemar, activation-only gold hit / precision / exposure, per-arm latency P50/P95, per-stratum breakdown and informational thresholds with null-safe denominators) and `review-report` (human review JSONL → `error_citation_rate` per arm with Wilson 95% CIs). New `GET /api/admin/experiments/report?experiment_id=&days=` reports per-arm searches/feedback coverage/adoption and `incremental_adoption_lift` with session-clustered bootstrap CI and sample-sufficiency flags. Added `sean_activation_propagation_duration_ms` and `sean_search_feedback_total{verdict,activation_only}` metrics; existing `sean_search_requests_total{activation}`, `sean_search_activation_only_items` and `sean_activation_lit_nodes` are verified.
- **AUC-3 HTTP agent entrypoints**: `POST /api/agent/search` shares the MCP `search_knowledge` service path, permission (`knowledge/*`, action `search`, allowing `search_knowledge`), ACL prefilter, `search_event` recording and response fields (`search_id`, `results`, `total`, `has_more`, `activation_trace_id`); it accepts `X-SEAN-Session-Id` when the body omits `session_id` and audits `http_search` without query text. `POST /api/agent/recall` is an explicit opt-in one-search prefetch and never auto-injects. `POST /api/agent/selftest` returns read-only capability steps (auth, search/feedback permissions, store, search backend, wiki hint) without writing events or leaking keys. `POST /api/agent/turn` idempotently records a turn for the Wiki-Hint coverage denominator. `/api/agent/wiki-hint` also honors the session header.
- **AUC-4 usage and Wiki-Hint metrics**: `GET /api/admin/monitor` → `usage` reports `turn_conclusions`, `searches`, `sessions_total`, `sessions_with_search`, `search_task_coverage`, `search_calls_per_turn`, `feedback_coverage_rate`, `session_id_coverage` and explicit denominators; empty denominators are JSON `null` (not 0), and `smoke-*` / `selftest*` / `eval-*` sessions are excluded from usage counts. New persistent metrics: `wiki_hint_turn_coverage` (hinted turns / `agent_turn` rows), `hint_exposure_count`, `hint_to_search_rate` (same-session search within 30 minutes after a hint), `hint_to_adoption_rate` (hint-exposed knowledge later adopted in the same session), `knowledge_utilization_rate` (distinct adopted knowledge in window / active knowledge); all with denominators and null-on-empty. New `agent_turn` table (schema + migration list). The admin monitor renders an AUC usage/Wiki-Hint card with `—` for empty values and notes that a hint is not a search and attribution is approximate.
- **AUC-2 contract and cross-platform adapters**: `SEAN_AGENT_USAGE.md` and `internal/api/agent_usage.md` stay byte-identical and document all HTTP entrypoints, session header, feedback and non-citable Wiki-Hint; `GET /api/agent/guide` exposes the real endpoints and snippets; MCP tool descriptions mention session/feedback/Wiki-Hint. `integrations/agent-adapters/` adds Codex `AGENTS.md`, Claude Code `CLAUDE.md`, a DSH turn-start Wiki-Hint / turn-report / turn-end feedback-reminder hook, a generic stdlib HTTP client and `check_contract.sh` selftest.
- **Limits**: `activation_feedback_learning` is off by default and changing only `delta_neg` does not alter weights (the formula uses `neg_coeff`); disabling learning keeps existing feedback edges.

#### 中文

- **SNN-V3 反馈→Hebbian**：新增 `GET/POST /api/config/activation-feedback`（默认 `enabled=false`、`window_days=30`、`initial_weight=0.2`、`cap=0.9`、`delta_pos=0.1`、`neg_coeff=0.5`、`delta_neg=0.05`、`min_adopted_per_search=2`、`max_adopted_per_search=10`、`session_dedupe_days=30`）。开启后 `RunActivationMaintenance` 从当前反馈状态幂等重算对称 `feedback_cooccur`（`source=feedback`）边：每次 2–10 条 adopted 才学习（超过 10 条忽略并审计），outcome 权重 success=1.0 / partial=0.5（failed/unknown=0），窗口内按 session+pair 去重，`C_neg` 统计同时含 adopted 与 rejected 的不同检索，`C_eff=max(0, C_pos-0.5*C_neg)`，`C_pos>0` 时 `w=min(cap, initial+delta_pos*C_eff)`。负向只降低反馈边，不建负边、不改显式边；已无证据的反馈边删除；写入 `activation_feedback_learned`、`activation_feedback_rejected_penalty` 与删边审计。`buildActivationGraph` 对同一对节点的 `implicit_cooccur` 与 `feedback_cooccur` 取较大权重合并为一条边，显式边独立保留。
- **SNN-V2 边供给与图健康**：新增人工关联 `POST/GET /api/admin/knowledge/{id}/links` 与 `DELETE /api/admin/knowledge/{id}/links/{target}`（管理员发布权限、同 ACL、对称 0.8、单节点人工上限 10 / 总显式上限 20，写原因与增删/裁剪审计）。导入为同源文档知识生成 `explicit_link`/`structure` 边（同文档 0.9、相邻页 0.6、单节点上限 8、确定性）；当前导入器每文档只生成一条知识，结构边需多知识/文档才会实际产生。`GET/POST /api/admin/activation/graph-health` 返回按类型/来源的边数、节点数、孤立节点、度数分布、反馈边占比、显式邻居上限违规、可传播节点、反馈配置与 A/B 前置检查（`activation_only_exposure_rate`、上限违规为 0 且曝光 ≥50% 时 `ready`）。
- **SNN-V4 离线评测与 A/B 报告**：新增 `cmd/sean-eval`：`run` 读取 `evalset.jsonl`，对每例执行 on/off 配对 `POST /api/agent/search`，写 `calls.jsonl`、`report.md`、`summary.json`、`protocol.json`；计算 gold_hit、gold_recall、`snn_win` 上 `incremental_gold_hit`（配对 bootstrap 95% CI 与精确 McNemar）、activation-only 命中/精确率/曝光率、各臂延迟 P50/P95、分层明细与信息性门槛（空分母为 null）。`review-report` 从人工复核 JSONL 计算各臂 `error_citation_rate` 与 Wilson 95% CI。新增 `GET /api/admin/experiments/report?experiment_id=&days=`，返回各臂检索/反馈覆盖/采纳、`incremental_adoption_lift`（会话 cluster bootstrap CI）与样本充分性。补齐 `sean_activation_propagation_duration_ms` 与 `sean_search_feedback_total{verdict,activation_only}`，并验证既有 `sean_search_requests_total{activation}`、`sean_search_activation_only_items`、`sean_activation_lit_nodes`。
- **AUC-3 HTTP Agent 入口**：`POST /api/agent/search` 共用 MCP `search_knowledge` 的服务路径、权限（`knowledge/*` action `search`，兼容 `search_knowledge`）、ACL 预过滤、`search_event` 与响应字段（`search_id`/`results`/`total`/`has_more`/`activation_trace_id`），请求体缺 `session_id` 时接受 `X-SEAN-Session-Id`，审计 `http_search` 且不记录 query 文本。`POST /api/agent/recall` 为显式 opt-in 的单次检索预取，不自动注入。`POST /api/agent/selftest` 返回只读能力步骤（认证、检索/反馈权限、存储、检索后端、Wiki-Hint），不写事件、不泄露 Key。`POST /api/agent/turn` 幂等记录 turn 作为 Wiki-Hint 覆盖分母。`/api/agent/wiki-hint` 同样支持 session 头。
- **AUC-4 使用率与 Wiki-Hint 指标**：`GET /api/admin/monitor` 的 `usage` 返回 `turn_conclusions`、`searches`、`sessions_total`、`sessions_with_search`、`search_task_coverage`、`search_calls_per_turn`、`feedback_coverage_rate`、`session_id_coverage` 与显式分母；空分母为 JSON `null`（不是 0），并排除 `smoke-*` / `selftest*` / `eval-*` 会话。新增持久化指标：`wiki_hint_turn_coverage`（有 hint 的 turn / `agent_turn` 行）、`hint_exposure_count`、`hint_to_search_rate`（hint 后 30 分钟内同 session 检索）、`hint_to_adoption_rate`（同 session 中被 hint 曝光且随后 adopted 的知识 / 曝光数）、`knowledge_utilization_rate`（窗口内去重 adopted 知识 / active 知识），均含分母且空分母为 null。新增 `agent_turn` 表（schema 与迁移清单）。管理端监控页新增 AUC 使用率与 Wiki-Hint 卡片，空值显示 `—`，并标注 hint 不等于检索、归因为近似。
- **AUC-2 契约与跨平台适配**：`SEAN_AGENT_USAGE.md` 与 `internal/api/agent_usage.md` 保持逐字节一致，记录全部 HTTP 入口、session 头、反馈与不可引用 Wiki-Hint；`GET /api/agent/guide` 暴露真实端点与片段；MCP 工具描述提及 session/反馈/Wiki-Hint。`integrations/agent-adapters/` 新增 Codex `AGENTS.md`、Claude Code `CLAUDE.md`、DSH turn-start Wiki-Hint / turn 上报 / turn-end 反馈提醒 hook、标准库 HTTP 客户端与 `check_contract.sh` 自检脚本。
- **限制**：反馈学习默认关闭，单独修改 `delta_neg` 不改变权重（权重公式使用 `neg_coeff`）；关闭学习不会清除已有反馈边。

### M1.1 closure: retention, budgets, session breaker and gap wait / M1.1 收口：保留策略、预算、会话断路器与缺号等待

#### English

- **R-08 budgets**: `MVPConfig` adds an optional daily token limit (`daily_token_limit`, default `0` = unlimited) and optional per-project / per-knowledge-domain daily distillation limits (`project_daily_distill_limits`, `domain_daily_distill_limits`, default empty). The quota check enforces global count, global token and matching scope limits; successful reusable LLM completions charge count, tokens and configured scope counters, while unmatched scopes fall back to the global limits. Monitor and `GET /api/config/mvp` expose limits and per-scope usage, and the admin MVP form validates the new fields.
- **R-08 session auto-publish breaker**: the distillation auto-publish path now enforces a persisted per-session circuit breaker over a rolling window of bad outcomes — open conflict, conflict rejection, conflict detector error and duplicate hit (`auto_publish_breaker_enabled=true`, `auto_publish_breaker_threshold=3`, `auto_publish_breaker_window_minutes=60`, `auto_publish_breaker_cooldown_minutes=60`). Clean candidates neither count toward nor reset the window. While open, candidates that would otherwise auto-publish (`active`/`observed`) are held `provisional` with a review ticket and `auto_publish_breaker_hold` audit and are never indexed, published or written to the LLM-Wiki; held candidates short-circuit before conflict detection. Opening writes an `auto_publish_breaker_open` audit, an `alert` audit and a best-effort alert webhook once (idempotent while open, without extending the cooldown). Cooldown expiry resumes auto-publish and events outside the window are pruned. State lives in the existing settings JSON keyed by session (no schema change, session A never affects session B); the monitor exposes breaker configuration plus open/tracked sessions, and the admin MVP form validates the new fields. Legacy stored configs and older API payloads without these fields get the safe defaults while explicit values (including `false`) are preserved.
- **R-09 gap wait**: `gap_policy=wait` defers processing when any turn between the watermark and the highest recorded turn is missing. The task is released back to `pending` via a scheduler soft retry without consuming task/scheduler attempts or advancing the watermark, and the per-session lease is not held while waiting. The wait start is persisted so `gap_wait_timeout_sec` spans retries/restarts; a filled gap merges normally, while a timeout continues on the existing skip path with `turn_seq_gap` audits. `gap_policy=wait` is now the default (`gap_wait_timeout_sec=300`, `session_lease_minutes=10`, `distill_max_retries=3`); `gap_policy=skip` remains explicitly selectable and keeps the immediate skip-and-audit path. Stored configs keep their saved value, including an explicit `skip`.
- **R-05 / R-12 retention and expiry review**: the periodic retention job now reads `OperationsConfig`: `audit_retention_days` drives audit archive-and-delete (archive file names use nanosecond timestamps), and `log_retention_days` deletes operational telemetry (`search_feedback`, `search_event`, `wiki_hint_event`) in one transaction. `expiry_review_days` (default 7; 0 disables) opens idempotent open `expiry_review` decision tickets for active/provisional knowledge expiring within the window; due items are then expired and de-indexed. The retention matrix and `SEAN_RETENTION_INTERVAL` / `SEAN_EXPIRE_INTERVAL` are documented in both READMEs.
- **Remaining limits**: the session breaker covers the distillation auto-publish path only (`propose_knowledge` and observation promotion are not per-session and are unchanged); retries, failures and the separate taxonomy-replan LLM call remain outside budget accounting.

#### 中文

- **R-08 预算**：`MVPConfig` 新增可选的每日 token 上限（`daily_token_limit`，默认 `0` 表示不限制）与可选的按项目 / 按知识域每日提炼次数上限（`project_daily_distill_limits`、`domain_daily_distill_limits`，默认空）。额度检查同时约束全局次数、全局 token 与匹配的 scope 限额；成功的可复用 LLM 提炼会计入次数、token 及已配置的 scope 计数，未匹配的 scope 回退到全局上限。监控与 `GET /api/config/mvp` 返回限额和分 scope 用量，管理端 MVP 表单校验新字段。
- **R-08 会话自动发布断路器**：蒸馏自动发布路径新增按 session 持久化的滚动窗口断路器，统计坏事件：未决冲突、冲突裁决拒绝、冲突检测失败与重复命中（`auto_publish_breaker_enabled=true`、`auto_publish_breaker_threshold=3`、`auto_publish_breaker_window_minutes=60`、`auto_publish_breaker_cooldown_minutes=60`）。干净候选既不计入也不重置窗口。断路器打开期间，本应自动发布（`active`/`observed`）的候选会保持 `provisional`，生成复核工单并写入 `auto_publish_breaker_hold` 审计，绝不写入索引、发布或写入 LLM-Wiki；被拦截候选会在冲突检测前短路。打开时写入一次 `auto_publish_breaker_open` 审计、`alert` 审计与尽力而为的告警 webhook（已打开期间幂等，不延长冷却）。冷却到期后恢复自动发布，窗口外事件会被清理。状态以 JSON 保存在既有 settings 表中并按 session 隔离（无 schema 变更，A 的断路器不影响 B）；监控展示断路器配置与打开 / 跟踪的 session，管理端 MVP 表单校验新字段。缺少新字段的旧配置与旧 API 请求会获得安全默认值，显式值（包括 `false`）保持不变。
- **R-09 缺号等待**：`gap_policy=wait` 在 watermark 与当前最高记录轮次之间缺少任意 turn 时延迟处理。任务通过 scheduler 软重试回到 `pending`，不消耗任务 / scheduler 尝试次数、不推进 watermark，等待期间不持有会话租约。等待起点会持久化，使 `gap_wait_timeout_sec` 能跨重试 / 重启；缺号补齐后正常合并，超时后继续走既有 skip 路径并写入 `turn_seq_gap` 审计。`gap_policy=wait` 现为默认值（`gap_wait_timeout_sec=300`、`session_lease_minutes=10`、`distill_max_retries=3`）；`gap_policy=skip` 仍可显式选择，保留立即跳过并审计的路径。已保存的配置保持原值（包括显式 `skip`）。
- **R-05 / R-12 保留策略与到期复核**：定时 retention 任务改为读取 `OperationsConfig`：`audit_retention_days` 控制审计归档后删除（归档文件名使用纳秒时间戳避免覆盖），`log_retention_days` 在一个事务中清理运行事件日志（`search_feedback`、`search_event`、`wiki_hint_event`）。`expiry_review_days`（默认 7，0 关闭）为即将到期的 active/provisional 知识幂等生成 open 的 `expiry_review` 决策单；随后到期条目转为 `expired` 并移出索引。数据保留矩阵与 `SEAN_RETENTION_INTERVAL` / `SEAN_EXPIRE_INTERVAL` 已写入中英文 README。
- **剩余限制**：会话断路器仅覆盖蒸馏自动发布路径（`propose_knowledge` 与观察期晋升不是按 session 的流程，保持不变）；重试、失败以及独立的 taxonomy-replan LLM 调用仍不计入预算。

### Round-3 hardening: conflict governance, migration and observability / 第三轮加固：冲突治理、迁移与可观测性

#### English

- **Conflict governance coverage**: conflict detection now also runs automatically on distillation, observation promotion and manual approval; unresolved or rejected candidates stay out of the index/Wiki (provisional with review coverage or rejected), and repeated detection reuses open conflicts/tickets instead of duplicating them.
- **Index hygiene**: rejecting knowledge removes its search rows immediately; periodic reconciliation now purges index entries for non-searchable, expired or invalid-validity knowledge.
- **Migration completeness**: `sean-migrate` now includes `wiki_draft`, `wiki_summary_card`, `wiki_hint_event` and `scheduler_job`, excludes infrastructure-only `schema_migrations`, copies inside one target transaction with row-count verification, and fixes PostgreSQL placeholder/BLOB handling plus the settings seed-row collision. A coverage test keeps the table list aligned with `schema.sql`.
- **Metrics and stdio**: histogram buckets now export true cumulative counts; `schema_version` is read from the store; HTTP route labels use matched route patterns; `-stdio` no longer starts scheduler maintenance jobs (the LanceDB worker still starts when needed).
- **Repository hygiene**: Go formatting is clean, the Python worker version is aligned with the application version, admin form default hints and README data-dir/config notes are corrected, and the feedback-by-activation test no longer depends on the `_arm` architecture filename suffix.
- **Admin scope enforcement**: admin-only routes now enforce the API key's scope whitelist in addition to the admin role, with route-specific actions/resources (IAM `manage`, config `read`/`config`, audit `read`, knowledge `read`/`publish`/`approve`, system `maintain`); wildcard and empty-scope admin keys continue to work.

#### 中文

- **冲突治理覆盖**：冲突检测现在也自动运行于蒸馏、观察期晋升与人工审批；未决或拒绝的候选不会进入索引 / Wiki（保持 `provisional` 并带复核覆盖，或直接 `rejected`），重复检测复用已有的未决冲突与工单，不会重复创建。
- **索引卫生**：拒绝知识时立即删除其检索行；周期性对账会清理不可检索、已过期或有效期无效知识的索引条目。
- **迁移完整性**：`sean-migrate` 补齐 `wiki_draft`、`wiki_summary_card`、`wiki_hint_event`、`scheduler_job`，排除仅基础设施用的 `schema_migrations`，在单个目标事务中复制并核对行数，同时修复 PostgreSQL 占位符/BLOB 处理与 settings 种子行冲突；新增覆盖测试保持表清单与 `schema.sql` 一致。
- **指标与 stdio**：直方图分桶导出真正的累计计数；`schema_version` 从 DB 读取；HTTP route 指标使用匹配到的路由模式；`-stdio` 不再启动调度器维护任务（需要时仍启动 LanceDB Worker）。
- **仓库卫生**：Go 格式检查干净，Python Worker 版本与主程序对齐，管理端表单默认值提示与 README 数据目录/配置说明修正，反馈分组测试不再因 `_arm` 架构文件名后缀而不编译。
- **Admin scope 强制执行**：admin-only 路由在 admin 角色之外还会检查 API Key 的 scope 白名单，按路由语义区分 IAM `manage`、config `read`/`config`、audit `read`、knowledge `read`/`publish`/`approve`、system `maintain`；`*` 或空 scope 的 admin Key 保持可用。

### Hardening round 2: retry recovery, atomic edits, authorization and session isolation / 第二轮加固：重试恢复、原子编辑、授权与 session 隔离

#### English

- **Distillation retry / recovery**: the scheduler now supports deferred retries that do not consume the job's attempt budget; a busy session lease or a fresh `running` task waits until the lease may be stale instead of stranding the task; a stale task at the attempt cap becomes terminal `failed` (and its turn failed). Handler errors can advertise `1 + distill_max_retries` as their attempt limit, so the configured retry budget is honored even when `SEAN_SCHEDULER_MAX_ATTEMPTS` is lower. Retrying an existing deterministic knowledge row now resets the partial row and reruns finalization; on the last allowed attempt a partial post-save failure is held as `provisional` with an explicit review ticket.
- **Atomic, embedding-safe edits**: manual edit, correction, Wiki edit and Wiki-draft apply now reject empty embedding vectors before writing, and update the knowledge row, version row and chunk 0 in one DB transaction. Wiki/index/ticket side effects run only after the DB commit.
- **Authorization and scopes**: `GET /api/knowledge/{id}` now requires knowledge read permission, and scope matching for known tool entries respects their canonical resource type, so code-repo scopes (`search_code`, `get_code_context`) cannot read or search knowledge.
- **Search parity / WikiHint**: `post_id` is enforced in LanceDB hits, activation seeds/results and the embedded fallback; embedded search now applies the same fail-closed validity/governance predicate as LanceDB; WikiHint replay rebuilds hints from current knowledge records and falls back to a fresh scoped response instead of serving stale text or another caller's `hint_id`.
- **Cross-ACL session isolation**: a `session_id` is bound to the ACL of its first accepted turn; another ACL reusing it receives `409`. Turn and distillation-task rows record `acl_policy_id` (additive migration with backfill), and distillation validates task/key/turn ownership and filters merge-window candidates by ACL.

#### 中文

- **蒸馏重试 / 恢复**：scheduler 支持不消耗任务尝试预算的延迟重试；会话租约繁忙或 `running` 任务尚未过期时会等待并在租约可回收后继续，不再把任务搁浅；达到重试上限的陈旧任务会终态失败（对应 turn 也置 failed）。处理错误可声明 `1 + distill_max_retries` 的尝试上限，即使 `SEAN_SCHEDULER_MAX_ATTEMPTS` 更低也会按配置执行。命中确定性知识行的重试会清理残余并重新完成收尾；最后一次尝试在保存后失败时，保留为 `provisional` 并显式建复核工单。
- **原子、抗空向量的编辑**：人工编辑、纠错、Wiki 编辑与 Wiki 草稿应用都会在写入前拒绝空 embedding，并用同一 DB 事务更新 knowledge、版本行与 chunk 0；Wiki / 索引 / 复核工单等副作用只在 DB 提交后执行。
- **授权与 scopes**：`GET /api/knowledge/{id}` 现在要求知识读权限；已知工具 scope 会按工具的规范资源类型匹配，`search_code` / `get_code_context` 等 code_repo scope 不能再读取或检索 knowledge。
- **检索一致性 / WikiHint**：`post_id` 在 LanceDB 命中、激活种子/结果及 embedded 回退路径中均生效；embedded 检索现在与 LanceDB 使用同一失败关闭的有效期/治理谓词；WikiHint 回放会从当前知识记录重建提示，无法完整看到缓存时改用新的限定范围检索，不再返回旧文本或泄露他人的 `hint_id`。
- **跨 ACL session 隔离**：`session_id` 首次被接受后绑定到该 turn 的 ACL，其他 ACL 复用会收到 `409`。turn 与蒸馏任务行记录 `acl_policy_id`（增量迁移并回填），蒸馏会校验 task / key / turn 归属并按 ACL 过滤合并窗口候选。

### Security, governance and reliability fixes / 安全、治理与可靠性修复

#### English

- **ACL isolation**: non-admin API keys are now confined to their own `acl_policy_id` across `Allowed`, `EnforcePrincipal`, `AllowedDomains` and the REST/MCP read prefilters; the old test that expected cross-ACL reads was corrected and two-ACL API isolation tests were added.
- **Search governance filters**: LanceDB hits, activation seeds and activation-only results are re-checked for ACL, `active|provisional` status, `valid_to`, project and knowledge-domain scope; an empty ACL list fails closed without calling the worker. Wiki-Hint inherits the same filters, including when replaying a cached session/turn hint event.
- **Manual edits**: `UpdateKnowledge` now persists `project_id`, `knowledge_domain` and `valid_to`; edit, correction and Wiki-draft flows persist the first chunk to `knowledge_chunk`, so index reconciliation no longer reverts edited text.
- **Distillation retry / lease**: `distillation_task.attempt` tracks attempts against `distill_max_retries`; failed tasks can be reclaimed, stale `running` tasks are recoverable after the session lease window, and a busy session lease returns the task to `pending` instead of leaving it `running`.
- **Evidence gate**: `propose_knowledge` no longer fabricates manual evidence; evidence-free proposals stay `provisional` for review. Caller-supplied confidence is capped at the publish threshold.

#### 中文

- **ACL 隔离**：非 admin API Key 在 `Allowed`、`EnforcePrincipal`、`AllowedDomains` 及 REST/MCP 读预过滤中均被限制在自身的 `acl_policy_id`；修正了原先断言跨 ACL 可读的测试，并新增双 ACL 的 API 隔离测试。
- **检索治理过滤**：LanceDB 命中、激活种子与 activation-only 结果都会重新校验 ACL、`active|provisional` 状态、`valid_to`、project 与 knowledge-domain 范围；空 ACL 列表直接失败关闭且不调用 Worker。Wiki-Hint 继承同一组过滤，包括回放缓存的 session/turn 提示时。
- **人工编辑落库**：`UpdateKnowledge` 现在持久化 `project_id`、`knowledge_domain` 与 `valid_to`；编辑、纠错与 Wiki 草稿流程会把首个 chunk 写回 `knowledge_chunk`，索引对账不再把编辑后的文本回退成旧值。
- **蒸馏重试 / 租约**：`distillation_task.attempt` 按 `distill_max_retries` 记录尝试次数；失败任务可被重新领取，会话租约窗口后的陈旧 `running` 任务可恢复；租约繁忙时任务回到 `pending`，不再停在 `running`。
- **证据门**：`propose_knowledge` 不再补造 manual evidence；无证据的提案会停留在 `provisional` 等待复核。调用方自报的 confidence 会被限制在发布阈值以内。

### OpenCode Go chat endpoint / OpenCode Go 对话入口

#### English

- LLM client now sends a `User-Agent` and a stable `x-opencode-session` header: distillation reuses the SEAN session id, and `LLM_SESSION_ID` can override the process-wide default. This makes OpenCode Go chat models work at `https://opencode.ai/inference/go/openai/v1` (the generic `/inference/openai/v1` endpoint is balance-billed and returns 402 when the balance is empty).
- Documented the OpenCode Go chat / embedding endpoint and the session-header requirement in both READMEs and `.env.example`.
- Admin console: the MVP configuration form now exposes `reusable_min_confidence`, `hybrid_default_valid_days`, `wiki_hint_enabled`, `wiki_hint_limit`, `wiki_hint_summary_chars` and `auto_publish_enabled` (previously only available through the API), so the reusability threshold can be tuned in the Web UI.

#### 中文

- LLM 客户端现在会发送 `User-Agent` 与稳定的 `x-opencode-session` 请求头：蒸馏复用 SEAN 的 session id，`LLM_SESSION_ID` 可覆盖进程级默认值。这样 `https://opencode.ai/inference/go/openai/v1` 的 OpenCode Go 对话模型即可使用（通用入口 `/inference/openai/v1` 按余额计费，余额为空时返回 402）。
- 中英文 README 与 `.env.example` 补充了 OpenCode Go 对话 / Embedding 入口及请求头要求。
- 管理端：MVP 配置表单补齐 `reusable_min_confidence`、`hybrid_default_valid_days`、`wiki_hint_enabled`、`wiki_hint_limit`、`wiki_hint_summary_chars`、`auto_publish_enabled`（此前只能通过 API 设置），可复用性阈值现在可在 Web UI 直接调整。

## v1.0.2 — 2026-12-23 · Freeze deployment parameters as defaults / 固化部署参数为默认值

### English

Patch release: freeze the current reference-deployment parameters into the shipped defaults.

- `merge_window_seconds` default 360 → **600**.
- Governance defaults: `conflict_similarity` 0.75 → **0.6**, `llm_conflict_min_confidence` 0.7 → **0.6**.
- Operations default: `log_retention_days` 14 → **30**.
- Taxonomy Replan defaults: `min_confidence` 0.7 → **0.6**, `allow_new_project` false → **true**, `snn_relatedness_enabled` false → **true**.

Fresh installs now start with exactly the reference-deployment configuration (model/storage credentials remain user-supplied and are never shipped).

### 中文

补丁版本：将当前参考部署的参数固化进内置默认值。

- `merge_window_seconds` 默认 360 → **600**。
- 治理默认：`conflict_similarity` 0.75 → **0.6**、`llm_conflict_min_confidence` 0.7 → **0.6**。
- 运维默认：`log_retention_days` 14 → **30**。
- Taxonomy Replan 默认：`min_confidence` 0.7 → **0.6**、`allow_new_project` false → **true**、`snn_relatedness_enabled` false → **true**。

全新安装将以参考部署配置启动（模型/存储凭据仍由用户提供，绝不随版本发布）。
## v1.0.1 — 2026-12-23 · Wiki-Hint + Knowledge-QC + Web 人工编辑 / Wiki-Hint, knowledge reusability gate, manual Web editing

### English

Patch release implementing the cross-platform "Wiki-Hint" memory-utilization direction, the knowledge-capture quality gate, and manual Web editing of knowledge and LLM-Wiki content.

- **Wiki-Hint (narrow exception, default on)** — new `POST /api/agent/wiki-hint` returns non-citable Wiki summary hints (title + ≤120-char summary + `knowledge_id`, ACL-filtered, no body/evidence) so an agent knows the knowledge base contains an item before it decides to call `search_knowledge`. Persisted in a dedicated `wiki_hint_event` table (never `search_event`, so `search_task_coverage` is unaffected); `wiki_summary_card` read model maintained on publish. Config: `wiki_hint_enabled` (default `true`), `wiki_hint_limit` (3), `wiki_hint_summary_chars` (120).
- **Knowledge-QC reusability gate** — distillation now asks the LLM to classify each turn as a reusable conclusion versus transient process/chat content; non-reusable turns are discarded (`turn_conclusion.status=discarded`) and never create knowledge. When the LLM is unavailable or the reusability confidence is below `reusable_min_confidence` (default 0.7), the deterministic fallback holds the item as `provisional` instead of auto-publishing. Auto-distilled (hybrid) knowledge now carries a default `valid_to` (`hybrid_default_valid_days`, default 30).
- **Manual Web editing / deletion** — new `PATCH /api/admin/knowledge/{id}` edits title/summary/project/domain/`valid_to` (version bump, re-embed, re-index, new wiki commit); new `POST /api/admin/wiki/{id}/edit` edits an LLM-Wiki node title + summary as a new git commit while keeping the linked knowledge item in sync. The admin UI now offers edit/delete for knowledge and edit for Wiki pages.
- **DSH turn hook** — `minChars` default raised 40 → 120 and only a bounded candidate conclusion (≤2000 chars by default, `contentMax`) is posted instead of the full assistant answer.

### 中文

补丁版本，落地跨平台「Wiki-Hint」记忆利用方向、知识捕获质量闸门，以及知识与 LLM-Wiki 的 Web 人工编辑。

- **Wiki-Hint（窄例外，默认开启）**：新增 `POST /api/agent/wiki-hint`，只返回不可引用的 Wiki 概要提示（标题 + ≤120 字摘要 + `knowledge_id`，经 ACL 过滤，无正文/证据），让模型在自行决定是否调用 `search_knowledge` 前先知道知识库存在相关内容。单独写入 `wiki_hint_event`（不写 `search_event`，不虚增 `search_task_coverage`）；发布时维护 `wiki_summary_card` 读模型。配置：`wiki_hint_enabled`（默认 true）、`wiki_hint_limit`（3）、`wiki_hint_summary_chars`（120）。
- **Knowledge-QC 可复用性闸门**：蒸馏时让 LLM 判定本轮是「可复用结论」还是「临时过程/聊天」；不可复用的轮次直接丢弃（`turn_conclusion.status=discarded`），不建知识。LLM 不可用或可复用置信度低于 `reusable_min_confidence`（默认 0.7）时，确定性回退只建 `provisional`、不再自动发布。自动蒸馏（hybrid）知识带默认有效期 `hybrid_default_valid_days`（默认 30 天）。
- **Web 人工编辑/删除**：新增 `PATCH /api/admin/knowledge/{id}`（标题/摘要/项目/知识域/有效期，版本号 +1、重嵌入、重索引、写新 Wiki 提交）；新增 `POST /api/admin/wiki/{id}/edit`（以新 git 提交编辑 Wiki 节点标题 + 摘要，并同步关联知识）。管理端 UI 增加知识与 Wiki 的编辑/删除入口。
- **DSH turn hook**：`minChars` 默认 40 → 120；只提交受限候选结论（默认 ≤2000 字，`contentMax`），不再提交整段回答。
## v1.0.0 — 2026-12-23 · First Official Release / 首个正式版本

### English

The first official release of SEAN (shared memory service). This release implements the M1.1 Focus Pack designs (governance, consistency, observability, periodic maintenance) and freezes the reference deployment parameters as defaults.

#### New features and improvements

- **Knowledge governance (R-03)** — conflict detection and decision tickets; authority levels; LLM auto conflict resolution (disable to route to humans); semantic dedupe (propose + distill); low-confidence down-weighting/flagging; `valid_to` expiry filtering and marking.
- **Session consistency (R-09)** — per-session single-flight claim and lease; turn_seq gap/late audit; deterministic idempotent distillation (retries do not duplicate knowledge); propose idempotency key; empty-embedding guard.
- **Observability and operations (R-12)** — labeled HTTP metrics with latency histogram; service-level search/activation metrics; gauges; alert evaluation (`backup_stale` / `queue_backlog` + webhook + audit); scheduled backups and retention; archive audit before deletion; activation-weight import/export; SQLite to PostgreSQL migration command `sean-migrate`; PostgreSQL CI and PG integration tests.
- **Periodic LLM-Wiki maintenance (Wiki-M)** — `wiki_change_event` change queue; `wiki_draft` draft area; LLM summary-refinement patches with auto/manual apply; deterministic per-knowledge rewrite; reconcile fallback; `source_cursor` / last-run watermark; risk policy.
- **Taxonomy Replan** — LLM re-planning of `project_id` / `knowledge_domain`; human correction and locks; `knowledge_classification` history; SNN vector-weight relatedness scoring.
- **Activation layer / SNN** — default threshold 0.35 with single-hop reachability invariant; online A/B experiment arms; `search_event` experiment fields; feedback aggregation by arm.
- **Quality gate / lifecycle** — default observation window 1h; auto-publish kill switch; rollback on publish failure; knowledge erasure and retention; scheduled expiry job; self-reinforcement guard fail-safe and provisional down-weighting; rollback API/UI.
- **Security** — import SSRF validation, upload type allowlist, per-IP rate limiting for login/import, LLM/MCP usage contract (instructions + `/api/agent/guide`).
- **Admin UI** — monitor page grouped into Health and Calls / Assets and Governance / Activation and Quality Gate / Audit and Tracking; new config cards for knowledge governance, distillation consistency, taxonomy replanning, observability and operations, Wiki maintenance plans in a two-column layout; admin assets served with `Cache-Control: no-store`.

#### Defaults (match the reference deployment)

- MVP: `search_vector_weight=0.411`, `search_bm25_weight=0.393`, `search_activation_weight=0.196`, `confidence_publish_threshold=0.6`, `observation_window_hours=1`, `merge_window_seconds=360`, `daily_distill_limit=160`, `circuit_breaker_failure_rate=0.5`, `auto_publish_enabled=true`.
- Activation (global): `enabled=true`, `alpha=0.6`, `max_hops=4`, `activation_threshold=0.35`, `edge_weight_scale=0.4`, `self_reinforcement_guard=true`, `trace_enabled=true`.
- Knowledge governance: `dedup_threshold=0.9`, `conflict_similarity=0.75`, `low_confidence_threshold=null` (reuse publish threshold), `low_confidence_factor=0.5`, `llm_conflict_resolution=true`, `llm_conflict_min_confidence=0.7`, `expiry_review_days=7`.
- Distillation consistency: `gap_policy=skip`, `gap_wait_timeout_sec=300`, `session_lease_minutes=10`, `distill_max_retries=3`.
- Taxonomy Replan: `llm_taxonomy_replan_enabled=true`, `min_confidence=0.7`, `allow_new_project=false`, `allow_new_knowledge_domain=true`, `human_override_locks=true`, `snn_relatedness_enabled=false`, `snn_relatedness_weight=0`.
- Observability and operations: `backup_interval_hours=24`, `backup_keep=14`, `log_retention_days=14`, `audit_retention_days=90`, `alert_eval_seconds=30`.

> Note: **model configuration (Embedding/LLM endpoint, model, API key) and storage_config.json are not part of the defaults** — credentials are never shipped with a release; fill them in on the admin Model configuration / Storage configuration pages after first startup.

#### Upgrade notes

- Database upgrades run automatically at startup (create tables, add columns, then create indexes). Back up before upgrading (`POST /api/admin/backup` or copy `data/sean.db`).
- Run on Windows: `sean.exe` (or `scripts\start-sean.ps1`); default listen `0.0.0.0:8000`, data directory `data/`.
- First startup generates the bootstrap admin key (console/log); sign in at `/admin/`.

### 中文

SEAN（共享记忆平台）第一个正式发布版本。此版本将 M1.1 Focus Pack 的治理/一致性/可观测/周期维护等设计全部落地，并把参考部署的原生参数固化为默认值。

#### 新功能与改进

- **知识治理（R-03）**：冲突检测与决策单、权威等级、LLM 自动冲突裁决（可关闭转人工）、语义去重（提案 + 蒸馏）、低置信度降权/标记、`valid_to` 过期过滤与标记。
- **会话一致性（R-09）**：同 session 单飞 claim 与租约、turn_seq 缺号/迟到审计、蒸馏确定性幂等（重试不重复写知识）、propose 幂等键、embedding 空向量守卫。
- **可观测与运维（R-12）**：带 label 的 HTTP 指标与延迟直方图、服务级 search/activation 指标、gauge、告警评估器（backup_stale / queue_backlog + webhook + 审计）、定时备份与保留、审计归档后再清理、激活权重导入导出、SQLite→PostgreSQL 迁移命令 `sean-migrate`、PostgreSQL CI 与 PG 集成测试。
- **周期 LLM-Wiki 维护（Wiki-M）**：`wiki_change_event` 变更队列、`wiki_draft` 草稿区、LLM 摘要提炼 Patch + 自动/人工应用、按知识确定性重写、reconcile 兜底、`source_cursor`/last-run 水位、风险策略。
- **Taxonomy Replan**：LLM 自动重规划 knowledge 的 project_id / knowledge_domain、人工修正与锁定、`knowledge_classification` 审计历史、SNN 向量权重关联性打分。
- **激活层 / SNN**：阈值默认 0.35 + 单跳可达性不变量；在线 A/B 实验分臂；`search_event` 实验字段；按激活臂的反馈聚合。
- **质量门 / 生命周期**：观察期 ≥1h 默认、自动发布 kill switch、发布失败回滚、知识擦除与保留策略、过期定时任务、自强化防护 fail-safe 与 provisional 降权、回滚 API/UI。
- **安全**：导入来源 SSRF 校验、上传类型白名单、登录/导入按 IP 限流；LLM/MCP 使用契约（instructions + `/api/agent/guide`）。
- **管理端 UI**：监控页按「健康与调用 / 资产与治理 / 激活与质量门 / 审计与追踪」分组；配置页新增知识治理、蒸馏一致性、归属重规划、可观测与运维、Wiki 维护计划等配置卡并两栏排布；静态资源 `Cache-Control: no-store`。

#### 默认参数（与参考部署一致）

- MVP：`search_vector_weight=0.411`、`search_bm25_weight=0.393`、`search_activation_weight=0.196`、`confidence_publish_threshold=0.6`、`observation_window_hours=1`、`merge_window_seconds=360`、`daily_distill_limit=160`、`circuit_breaker_failure_rate=0.5`、`auto_publish_enabled=true`。
- 激活层（global）：`enabled=true`、`alpha=0.6`、`max_hops=4`、`activation_threshold=0.35`、`edge_weight_scale=0.4`、`self_reinforcement_guard=true`、`trace_enabled=true`。
- 知识治理：`dedup_threshold=0.9`、`conflict_similarity=0.75`、`low_confidence_threshold=null`（沿用发布阈值）、`low_confidence_factor=0.5`、`llm_conflict_resolution=true`、`llm_conflict_min_confidence=0.7`、`expiry_review_days=7`。
- 蒸馏一致性：`gap_policy=skip`、`gap_wait_timeout_sec=300`、`session_lease_minutes=10`、`distill_max_retries=3`。
- Taxonomy Replan：`llm_taxonomy_replan_enabled=true`、`min_confidence=0.7`、`allow_new_project=false`、`allow_new_knowledge_domain=true`、`human_override_locks=true`、`snn_relatedness_enabled=false`、`snn_relatedness_weight=0`。
- 可观测与运维：`backup_interval_hours=24`、`backup_keep=14`、`log_retention_days=14`、`audit_retention_days=90`、`alert_eval_seconds=30`。

> 注意：**模型配置（Embedding/LLM 地址、模型、API Key）与 storage_config.json 不含在默认值内**——凭据不随版本发布；首次启动后在管理端「模型配置 / 存储配置」填入。

#### 升级说明

- 旧库升级在启动时自动执行迁移（先建表 → 补列 → 建索引）；建议升级前先做一次备份（`POST /api/admin/backup` 或复制 `data/sean.db`）。
- 运行：Windows 直接运行 `sean.exe`（或 `scripts\start-sean.ps1`）；默认监听 `0.0.0.0:8000`，数据目录 `data/`。
- 首次启动生成 bootstrap admin key（见控制台/日志），登录 `/admin/` 管理端。
