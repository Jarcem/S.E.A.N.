# SEAN v1.1.0 — M1.1 收口、SNN-V/AUC 与运维加固 / M1.1 closure, SNN-V/AUC and operations hardening

> **仓库更名注记（2026-12-29）**：公开仓库已由 `Jarcem/S.E.A.N.` 更名为 [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN)，旧链接自动重定向。v1.1.0 已发布二进制中的更新检查默认地址仍为旧仓库 API，GitHub 会重定向到新仓库；后续构建使用新地址。
>
> **Repository move (2026-12-29)**: the public repository moved from `Jarcem/S.E.A.N.` to [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN); old links redirect. The v1.1.0 binaries still embed the old update-check API default, which GitHub redirects to the renamed repository; new builds use the new URL.

## English

**SEAN v1.1.0** is the formal release aggregating the 2026-12-27 M1.1 closure, SNN-V/AUC capabilities, Web UI configuration coverage and seamless self-restart work. The latest release a fresh install receives is **v1.1.0**.

### Highlights

- **Evidence authenticity chain + multi-page imports** — `evidence` now records `source_document_id`, `content_hash`, `verification` and `verified_at`. Proposal/distillation evidence is verified against an internal chunk/source document (Docling chunks; still verifiable after the raw source blob is deleted) or a persisted turn digest (`session:<sid>#turn-N`). Auto-publish requires at least one verifiable chain; self-attested or mismatched evidence stays `provisional`; self-reported confidence cannot bypass verification. Docling documents with multiple positive pages produce one knowledge item per page, and adjacent pages materialize `structure` edges (0.6, per-node cap 8); single-page/embedded imports keep the legacy single-knowledge behaviour.
- **R-08 unified LLM budgets, cache and breaker coverage** — all LLM calls (distillation, conflict resolution, Wiki-M, taxonomy) route through one accounting gateway. Token budgets cover all calls (failures/retries via usage or estimates; cache hits cost 0 provider tokens); new `daily_llm_call_limit`, `project_daily_token_limits`, `domain_daily_token_limits` and `llm_cache_ttl_seconds` (with `LLM_CACHE_TTL_SECONDS` fallback). The per-session auto-publish breaker now covers distillation, `propose_knowledge` (optional `session_id`) and observation promotion (`SourceSessionID`).
- **R-09 / R-11** — default `gap_policy` is now `wait` (soft-retry deferral; `skip` remains explicit). Without `session_id`, the self-reinforcement guard fails safe to active knowledge only and reports `self_reinforcement=degraded`; same-session unverified knowledge is excluded from results/activation.
- **Dynamic `role_binding` runtime** — persisted bindings load at startup as Casbin g rules and apply immediately through `GET/POST/DELETE /api/admin/role-bindings`; `PATCH /api/admin/api-keys/{id}` (and legacy `update_api_key=true`) retains key role/ACL updates. Extra bound ACLs apply only the binding role; binding changes audit and revoke affected sessions.
- **Wiki-M complete Patches and impact analysis** — `Create/Update/Link/Correct/Conflict/Expire/Merge` Patches with strict LLM JSON contract plus deterministic fallbacks, evidence/high-risk/secret/confidence gates, stale optimistic locking, index-failure compensation, Merge supersede + redirect, Expire de-indexing and rollback. Impact analysis covers explicit links, shared source documents, same-domain versions, conflicts/tickets and Wiki links/backlinks; new admin APIs under `/api/admin/wiki/impact`, `/api/admin/wiki/patches/*` and `/api/admin/wiki/drafts/*`.
- **SNN-V** — feedback→Hebbian `feedback_cooccur` recomputation (default off), manual links, graph health/A-B precheck, `cmd/sean-eval` offline evaluation (server `server_elapsed_ms` latency preferred, bootstrap CI, McNemar, review report), experiment report validation (randomization/scope/duration), exact `hint_id` attribution, and default `snn_relatedness_weight=0.37` (previously `0`).
- **AUC** — `POST /api/agent/search`, `/api/agent/recall`, `/api/agent/selftest`, `/api/agent/turn`; updated Agent Usage Contract v1 and cross-platform adapters; usage metrics with null denominators, `session_id_coverage`, smoke/selftest/eval exclusion, `agent_turn` and Wiki-Hint metrics; per-IP rate limits (120/120/240 per minute); `data/eval/snn-v/usage-baseline-20261222.json`; `hint_id` exact attribution with same-session 30-minute fallback only when no exact link exists.
- **Web UI configuration coverage** — admin forms for SNN feedback learning, online A/B experiment config, GitHub Release update-check config, dynamic role bindings (API Key tab), `llm_cache_ttl_seconds`, plus all previously added budgets, breakers, Wiki-Hint, R-09, relatedness and Wiki-M risk settings.
- **GitHub Release update check** — on by default: read-only check at startup and then at the configured interval (default 60 minutes) against `https://api.github.com/repos/Jarcem/SEAN/releases/latest`; semver comparison; persisted result shown in `GET /api/admin/monitor` (`update`) and the monitor service-status card; one-time `update_available` audit per new latest version. Disable with `SEAN_UPDATE_CHECK_ENABLED=false` or the Web UI; optional `SEAN_UPDATE_CHECK_TOKEN`; never downloads/installs automatically.
- **Seamless self-restart** — saving model or storage config that differs from the active process automatically drains HTTP, stops scheduler/worker, writes an `auto_restart` audit, hands off admin sessions, inherits the Unix listener fd and replaces the process via `syscall.Exec` (PID preserved). The admin UI waits for `/ready` and reloads config automatically. Windows falls back to spawning a replacement process (brief reconnect gap).

### Upgrade notes and behavior changes

- **Back up first**: back up `<SEAN_DATA_DIR>/sean.db` and `storage_config.json` before upgrading. New tables/columns (`agent_turn`, new `evidence`/`search_event`/`wiki_draft` columns, etc.) are added idempotently at startup.
- **Evidence gate**: proposals/distillation evidence without a verifiable chain (self-attested external refs or mismatches) stay `provisional` and are not auto-published. Pre-existing evidence rows with empty `verification` are not backfilled; re-import/re-propose or approve manually.
- **Default changes apply only to fresh/unset configs**: `gap_policy=wait` and `snn_relatedness_weight=0.37`; already-saved governance/taxonomy configs keep their stored values.
- **Role-binding API**: `POST /api/admin/role-bindings` now manages `role_binding` rows. Use `PATCH /api/admin/api-keys/{id}` (or `update_api_key=true`) for the historical key role/ACL update behavior.
- **Self-restart**: model/storage changes trigger automatic restart. Switching database backend still does not migrate data; old sessions whose API keys are absent in the new database are dropped (re-login required). Embedding model/dimension changes still require an index rebuild. Self-restart resets in-process metrics/rate limits and LLM cache.
- **Update check**: requires outbound HTTPS to the GitHub API unless disabled; anonymous API rate limits apply (optional token). It is informational and never installs updates.
- **Scope**: v1.1.0 is a software release, not a stage-gate result. G0–G4 are not passed, SNN-V value and AUC usage targets are not validated, and there is no real pilot data yet.

### Download and run

- Linux: `tar -xzf sean-v1.1.0-linux-amd64.tar.gz`, then `chmod +x sean && ./sean`.
- Windows: unzip `sean-v1.1.0-windows-amd64.zip` and run `sean.exe` (or use `sean-v1.1.0-windows-amd64.exe` directly).
- First startup prints the bootstrap admin key; open `http://<host>:8000/admin/` and sign in. Data defaults to `data/`.
- `SHA256SUMS.txt` lists the SHA-256 digest of every asset.

## 中文

**SEAN v1.1.0** 是汇总 2026-12-27 的 M1.1 收口、SNN-V/AUC 能力、Web UI 配置项补齐与无感自重启工作的正式版本。全新安装默认获取的最新版本为 **v1.1.0**。

### 亮点

- **证据真实性链 + 多页导入** — `evidence` 新增 `source_document_id`、`content_hash`、`verification`、`verified_at`。提案/蒸馏证据按内部 chunk/来源文档（Docling 分块；原始文件删除后仍可验证）或已持久化 turn digest（`session:<sid>#turn-N`）验证。自动发布要求至少一条可验证证据链；自述或篡改/跨 ACL 证据保持 `provisional`；自报 confidence 不能绕过验证。多页 Docling 文档按页生成知识，相邻页实际产出 `structure` 边（0.6，单节点上限 8）；单页/嵌入式导入保持原单知识行为。
- **R-08 统一 LLM 预算、缓存与断路器覆盖** — 全部 LLM 调用（蒸馏、冲突裁决、Wiki-M、taxonomy）经统一记账 gateway；token 预算覆盖全部调用（失败/重试按用量或估算，缓存命中 0 provider token）；新增 `daily_llm_call_limit`、`project_daily_token_limits`、`domain_daily_token_limits`、`llm_cache_ttl_seconds`（环境变量 `LLM_CACHE_TTL_SECONDS` 兜底）。会话自动发布断路器覆盖蒸馏、`propose_knowledge`（可选 `session_id`）与观察期晋升（`SourceSessionID`）。
- **R-09 / R-11** — 默认 `gap_policy` 改为 `wait`（软重试等待，`skip` 仍可显式选择）。未传 `session_id` 时自强化防护 fail-safe 仅返回 active，并标记 `self_reinforcement=degraded`；同会话自身未验证知识从结果与激活路径排除。
- **动态 `role_binding` 运行时** — 启动加载绑定为 Casbin g 规则，`GET/POST/DELETE /api/admin/role-bindings` 管理并即时生效；`PATCH /api/admin/api-keys/{id}`（及旧 `update_api_key=true`）保留 Key 角色/ACL 更新。额外绑定 ACL 仅应用绑定角色；绑定变更审计并吊销相关会话。
- **Wiki-M 完整 Patch 与影响面分析** — `Create/Update/Link/Correct/Conflict/Expire/Merge` 七类 Patch，严格 LLM JSON 合约 + 确定性 fallback、证据/高风险/密钥/置信度门、乐观锁、索引失败补偿、Merge supersede + redirect、Expire 去索引与回滚；影响面覆盖显式边、同源文档、同域版本、冲突/工单与 Wiki 内链/反链；新增 `/api/admin/wiki/impact`、`/api/admin/wiki/patches/*`、`/api/admin/wiki/drafts/*` 管理接口。
- **SNN-V** — 反馈→Hebbian `feedback_cooccur` 幂等重算（默认关闭）、人工关联边、图健康/A-B 前置检查、`cmd/sean-eval` 离线评测（优先服务端 `server_elapsed_ms` 延迟、bootstrap CI、McNemar、review-report）、实验报告随机化/scope/时长校验、`hint_id` 精确归因，以及 `snn_relatedness_weight` 默认值由 `0` 改为 `0.37`。
- **AUC** — `POST /api/agent/search`、`/api/agent/recall`、`/api/agent/selftest`、`/api/agent/turn`；Agent Usage Contract v1 与跨平台适配文件；usage 空分母 null、`session_id_coverage`、smoke/selftest/eval 排除、`agent_turn` 与 Wiki-Hint 指标；per-IP 限流（120/120/240 每分钟）；`data/eval/snn-v/usage-baseline-20261222.json`；`hint_id` 精确归因（仅无精确链时回退同 session 30 分钟近似）。
- **Web UI 配置覆盖补齐** — 管理端新增 SNN 反馈学习、在线 A/B 实验、GitHub Release 更新检查、API Key 页动态角色绑定、`llm_cache_ttl_seconds` 表单；此前新增的预算、断路器、Wiki-Hint、R-09、相关性与 Wiki-M 风险策略等也都有对应配置项。
- **GitHub Release 更新检查** — 默认开启：启动时及之后按配置间隔（默认 60 分钟）只读请求 `https://api.github.com/repos/Jarcem/SEAN/releases/latest`，按语义化版本比较；结果持久化并在 `GET /api/admin/monitor` 的 `update` 与监控页服务状态卡片展示；每个新发现的最新版本写一次 `update_available` 审计。可在 Web UI 或 `SEAN_UPDATE_CHECK_ENABLED=false` 关闭；可选 `SEAN_UPDATE_CHECK_TOKEN`；绝不自动下载/安装。
- **无感自重启** — 模型或存储配置保存后若与当前生效配置不同，自动排空 HTTP、停止调度器/Worker、写 `auto_restart` 审计、交接管理会话，Unix 下继承监听 fd 并 `syscall.Exec` 替换进程（PID 保持）；管理端等待 `/ready` 后自动刷新配置。Windows 回退为拉起新进程（短暂重连窗口）。

### 升级说明与行为变化

- **升级前请备份**：备份 `<SEAN_DATA_DIR>/sean.db` 与 `storage_config.json`。新表/新列（`agent_turn`、`evidence`/`search_event`/`wiki_draft` 新列等）会在启动时幂等补齐。
- **证据门**：无法形成可验证链的提案/蒸馏证据（外部自述、篡改/跨 ACL 等）保持 `provisional`，不会自动发布；旧库中 `verification` 为空的存量证据不自动回填，需重新导入/提案或人工审批。
- **默认值变更仅作用于新库/未保存配置**：`gap_policy=wait`、`snn_relatedness_weight=0.37`；已有保存配置保持原值。
- **角色绑定 API**：`POST /api/admin/role-bindings` 现在管理 `role_binding` 行；历史“更新 Key 角色/ACL”行为请使用 `PATCH /api/admin/api-keys/{id}`（或 `update_api_key=true`）。
- **自重启**：模型/存储配置保存会触发自动重启；切换数据库后端仍不迁移数据，新库中不存在旧会话对应 Key 时会话失效需重新登录；Embedding 模型/维度变更仍需重建索引；自重启会重置进程内指标、限流计数与 LLM 缓存。
- **更新检查**：默认需要出站 HTTPS 访问 GitHub API，匿名有限流（可配 token）；仅提示不自动安装；离线部署可关闭。
- **范围声明**：v1.1.0 是软件版本，不等于阶段门通过；G0–G4 未通过、SNN-V 价值门与 AUC 使用率目标尚未验证、无真实试点数据。

### 下载与运行

- Linux：`tar -xzf sean-v1.1.0-linux-amd64.tar.gz`，然后 `chmod +x sean && ./sean`。
- Windows：解压 `sean-v1.1.0-windows-amd64.zip` 并运行 `sean.exe`（或直接运行 `sean-v1.1.0-windows-amd64.exe`）。
- 首次启动会打印 bootstrap admin key；打开 `http://<host>:8000/admin/` 登录；数据默认在 `data/`。
- `SHA256SUMS.txt` 提供每个资产的 SHA-256 摘要。
