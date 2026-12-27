# Changelog / 变更日志

## Unreleased — 2026-12-27 · SNN-V and AUC: graph learning, evaluation and usage loop / SNN-V 与 AUC：图学习、评测与使用率闭环

### English

- **SNN-V3 feedback→Hebbian**: new `GET/POST /api/config/activation-feedback` (defaults: `enabled=false`, `window_days=30`, `initial_weight=0.2`, `cap=0.9`, `delta_pos=0.1`, `neg_coeff=0.5`, `delta_neg=0.05`, `min_adopted_per_search=2`, `max_adopted_per_search=10`, `session_dedupe_days=30`). When enabled, `RunActivationMaintenance` idempotently recomputes symmetric `feedback_cooccur`/`source=feedback` edges from the current feedback state: adopted pairs require 2–10 adopted items (more is ignored and audited), outcome weights are success=1.0 / partial=0.5 (failed/unknown=0), session+pair dedupe applies within the window, `C_neg` counts distinct searches with one adopted and one rejected item, `C_eff=max(0, C_pos-0.5*C_neg)`, and `w=min(cap, initial+delta_pos*C_eff)` when `C_pos>0`. Negative signals only lower feedback edges and never create negative edges or modify explicit edges; stale feedback edges are deleted; `activation_feedback_learned`, `activation_feedback_rejected_penalty` and edge-removal audits are written. `buildActivationGraph` merges `implicit_cooccur` and `feedback_cooccur` for the same pair by taking the larger weight (one edge), while explicit links remain separate.
- **SNN-V2 edge supply and graph health**: manual links via `POST/GET /api/admin/knowledge/{id}/links` and `DELETE /api/admin/knowledge/{id}/links/{target}` (admin publish permission, same ACL only, symmetric weight 0.8, per-node manual cap 10 and total explicit cap 20, reasons and add/remove/prune audits). Imports generate `explicit_link`/`structure` edges for knowledge sharing a source document (same-doc 0.9, adjacent-page 0.6, per-node cap 8, deterministic); the current importer emits one knowledge item per document, so structure edges need multi-knowledge documents to materialize. `GET/POST /api/admin/activation/graph-health` reports edge counts by type/source, node counts, isolated nodes, degree distribution, feedback edge share, explicit-neighbor cap violations, propagatable nodes, feedback config and an A/B precheck (`activation_only_exposure_rate` and `ready` at ≥50% with cap violations=0).
- **SNN-V4 offline evaluation and A/B reporting**: new `cmd/sean-eval` with `run` (reads `evalset.jsonl`, performs paired on/off `POST /api/agent/search` calls, writes `calls.jsonl`, `report.md`, `summary.json`, `protocol.json`; computes gold_hit, gold_recall, `incremental_gold_hit` on `snn_win` with paired bootstrap 95% CI and exact McNemar, activation-only gold hit / precision / exposure, per-arm latency P50/P95, per-stratum breakdown and informational G1 thresholds with null-safe denominators) and `review-report` (human review JSONL → `error_citation_rate` per arm with Wilson 95% CIs). New `GET /api/admin/experiments/report?experiment_id=&days=` reports per-arm searches/feedback coverage/adoption and `incremental_adoption_lift` with session-clustered bootstrap CI and sample-sufficiency flags. Added `sean_activation_propagation_duration_ms` and `sean_search_feedback_total{verdict,activation_only}` metrics; existing `sean_search_requests_total{activation}`, `sean_search_activation_only_items` and `sean_activation_lit_nodes` are verified.
- **AUC-3 HTTP agent entrypoints**: `POST /api/agent/search` shares the MCP `search_knowledge` service path, permission (`knowledge/*`, action `search`, allowing `search_knowledge`), ACL prefilter, `search_event` recording and response fields (`search_id`, `results`, `total`, `has_more`, `activation_trace_id`); it accepts `X-SEAN-Session-Id` when the body omits `session_id` and audits `http_search` without query text. `POST /api/agent/recall` is an explicit opt-in one-search prefetch and never auto-injects. `POST /api/agent/selftest` returns read-only capability steps (auth, search/feedback permissions, store, search backend, wiki hint) without writing events or leaking keys. `POST /api/agent/turn` idempotently records a turn for the Wiki-Hint coverage denominator. `/api/agent/wiki-hint` also honors the session header.
- **AUC-4 usage and Wiki-Hint metrics**: `GET /api/admin/monitor` → `usage` reports `turn_conclusions`, `searches`, `sessions_total`, `sessions_with_search`, `search_task_coverage`, `search_calls_per_turn`, `feedback_coverage_rate`, `session_id_coverage` and explicit denominators; empty denominators are JSON `null` (not 0), and `smoke-*` / `selftest*` / `eval-*` sessions are excluded from usage counts. New persistent metrics: `wiki_hint_turn_coverage` (hinted turns / `agent_turn` rows), `hint_exposure_count`, `hint_to_search_rate` (same-session search within 30 minutes after a hint), `hint_to_adoption_rate` (hint-exposed knowledge later adopted in the same session), `knowledge_utilization_rate` (distinct adopted knowledge in window / active knowledge); all with denominators and null-on-empty. New `agent_turn` table (schema + migration list). The admin monitor renders an AUC usage/Wiki-Hint card with `—` for empty values and notes that a hint is not a search and attribution is approximate.
- **AUC-2 contract and cross-platform adapters**: `SEAN_AGENT_USAGE.md` and `internal/api/agent_usage.md` stay byte-identical and document all HTTP entrypoints, session header, feedback and non-citable Wiki-Hint; `GET /api/agent/guide` exposes the real endpoints and snippets; MCP tool descriptions mention session/feedback/Wiki-Hint. `integrations/agent-adapters/` adds Codex `AGENTS.md`, Claude Code `CLAUDE.md`, a DSH turn-start Wiki-Hint / turn-report / turn-end feedback-reminder hook, a generic stdlib HTTP client and `check_contract.sh` selftest.
- **Remaining limits / external evidence**: real R-07 evalsets, human `error_citation_rate` reviews, the ≥2-week online randomized A/B and the two-week AUC usage experiment have not run; tools, contract and metric plumbing do not by themselves prove SNN value or usage lift. `search_event` does not yet carry `hint_id`, so hint→search/adoption attribution is a same-session time-window approximation. Structure edges are dormant under the current one-knowledge-per-document importer. `activation_feedback_learning` is off by default and changing only `delta_neg` does not alter weights (the formula uses `neg_coeff`); disabling learning keeps existing feedback edges. Experiment reporting is descriptive and does not verify randomization or the experiment duration.

### 中文

- **SNN-V3 反馈→Hebbian**：新增 `GET/POST /api/config/activation-feedback`（默认 `enabled=false`、`window_days=30`、`initial_weight=0.2`、`cap=0.9`、`delta_pos=0.1`、`neg_coeff=0.5`、`delta_neg=0.05`、`min_adopted_per_search=2`、`max_adopted_per_search=10`、`session_dedupe_days=30`）。开启后 `RunActivationMaintenance` 从当前反馈状态幂等重算对称 `feedback_cooccur`（`source=feedback`）边：每次 2–10 条 adopted 才学习（超过 10 条忽略并审计），outcome 权重 success=1.0 / partial=0.5（failed/unknown=0），窗口内按 session+pair 去重，`C_neg` 统计同时含 adopted 与 rejected 的不同检索，`C_eff=max(0, C_pos-0.5*C_neg)`，`C_pos>0` 时 `w=min(cap, initial+delta_pos*C_eff)`。负向只降低反馈边，不建负边、不改显式边；已无证据的反馈边删除；写入 `activation_feedback_learned`、`activation_feedback_rejected_penalty` 与删边审计。`buildActivationGraph` 对同一对节点的 `implicit_cooccur` 与 `feedback_cooccur` 取较大权重合并为一条边，显式边独立保留。
- **SNN-V2 边供给与图健康**：新增人工关联 `POST/GET /api/admin/knowledge/{id}/links` 与 `DELETE /api/admin/knowledge/{id}/links/{target}`（管理员发布权限、同 ACL、对称 0.8、单节点人工上限 10 / 总显式上限 20，写原因与增删/裁剪审计）。导入为同源文档知识生成 `explicit_link`/`structure` 边（同文档 0.9、相邻页 0.6、单节点上限 8、确定性）；当前导入器每文档只生成一条知识，结构边需多知识/文档才会实际产生。`GET/POST /api/admin/activation/graph-health` 返回按类型/来源的边数、节点数、孤立节点、度数分布、反馈边占比、显式邻居上限违规、可传播节点、反馈配置与 A/B 前置检查（`activation_only_exposure_rate`、上限违规为 0 且曝光 ≥50% 时 `ready`）。
- **SNN-V4 离线评测与 A/B 报告**：新增 `cmd/sean-eval`：`run` 读取 `evalset.jsonl`，对每例执行 on/off 配对 `POST /api/agent/search`，写 `calls.jsonl`、`report.md`、`summary.json`、`protocol.json`；计算 gold_hit、gold_recall、`snn_win` 上 `incremental_gold_hit`（配对 bootstrap 95% CI 与精确 McNemar）、activation-only 命中/精确率/曝光率、各臂延迟 P50/P95、分层明细与信息性 G1 门槛（空分母为 null）。`review-report` 从人工复核 JSONL 计算各臂 `error_citation_rate` 与 Wilson 95% CI。新增 `GET /api/admin/experiments/report?experiment_id=&days=`，返回各臂检索/反馈覆盖/采纳、`incremental_adoption_lift`（会话 cluster bootstrap CI）与样本充分性。补齐 `sean_activation_propagation_duration_ms` 与 `sean_search_feedback_total{verdict,activation_only}`，并验证既有 `sean_search_requests_total{activation}`、`sean_search_activation_only_items`、`sean_activation_lit_nodes`。
- **AUC-3 HTTP Agent 入口**：`POST /api/agent/search` 共用 MCP `search_knowledge` 的服务路径、权限（`knowledge/*` action `search`，兼容 `search_knowledge`）、ACL 预过滤、`search_event` 与响应字段（`search_id`/`results`/`total`/`has_more`/`activation_trace_id`），请求体缺 `session_id` 时接受 `X-SEAN-Session-Id`，审计 `http_search` 且不记录 query 文本。`POST /api/agent/recall` 为显式 opt-in 的单次检索预取，不自动注入。`POST /api/agent/selftest` 返回只读能力步骤（认证、检索/反馈权限、存储、检索后端、Wiki-Hint），不写事件、不泄露 Key。`POST /api/agent/turn` 幂等记录 turn 作为 Wiki-Hint 覆盖分母。`/api/agent/wiki-hint` 同样支持 session 头。
- **AUC-4 使用率与 Wiki-Hint 指标**：`GET /api/admin/monitor` 的 `usage` 返回 `turn_conclusions`、`searches`、`sessions_total`、`sessions_with_search`、`search_task_coverage`、`search_calls_per_turn`、`feedback_coverage_rate`、`session_id_coverage` 与显式分母；空分母为 JSON `null`（不是 0），并排除 `smoke-*` / `selftest*` / `eval-*` 会话。新增持久化指标：`wiki_hint_turn_coverage`（有 hint 的 turn / `agent_turn` 行）、`hint_exposure_count`、`hint_to_search_rate`（hint 后 30 分钟内同 session 检索）、`hint_to_adoption_rate`（同 session 中被 hint 曝光且随后 adopted 的知识 / 曝光数）、`knowledge_utilization_rate`（窗口内去重 adopted 知识 / active 知识），均含分母且空分母为 null。新增 `agent_turn` 表（schema 与迁移清单）。管理端监控页新增 AUC 使用率与 Wiki-Hint 卡片，空值显示 `—`，并标注 hint 不等于检索、归因为近似。
- **AUC-2 契约与跨平台适配**：`SEAN_AGENT_USAGE.md` 与 `internal/api/agent_usage.md` 保持逐字节一致，记录全部 HTTP 入口、session 头、反馈与不可引用 Wiki-Hint；`GET /api/agent/guide` 暴露真实端点与片段；MCP 工具描述提及 session/反馈/Wiki-Hint。`integrations/agent-adapters/` 新增 Codex `AGENTS.md`、Claude Code `CLAUDE.md`、DSH turn-start Wiki-Hint / turn 上报 / turn-end 反馈提醒 hook、标准库 HTTP 客户端与 `check_contract.sh` 自检脚本。
- **剩余限制 / 外部证据**：真实 R-07 评测集、人工 `error_citation_rate` 复核、≥2 周在线随机 A/B 与 AUC 两周实验尚未运行；工具、契约与指标通路本身不能证明 SNN 价值或使用率提升。`search_event` 尚无 `hint_id`，提示→检索/采纳归因按同 session 时间窗近似。结构边在现行单知识/文档导入器下暂不产生。反馈学习默认关闭，单独修改 `delta_neg` 不改变权重（权重公式使用 `neg_coeff`）；关闭学习不会清除已有反馈边。实验报告为描述性统计，不校验随机化或实验时长。

## Unreleased — 2026-12-27 · M1.1 closure: retention, budgets, session breaker and gap wait / M1.1 收口：保留策略、预算、会话断路器与缺号等待

### English

- **R-08 budgets**: `MVPConfig` adds an optional daily token limit (`daily_token_limit`, default `0` = unlimited) and optional per-project / per-knowledge-domain daily distillation limits (`project_daily_distill_limits`, `domain_daily_distill_limits`, default empty). The quota check enforces global count, global token and matching scope limits; successful reusable LLM completions charge count, tokens and configured scope counters, while unmatched scopes fall back to the global limits. Monitor and `GET /api/config/mvp` expose limits and per-scope usage, and the admin MVP form validates the new fields.
- **R-08 session auto-publish breaker**: the distillation auto-publish path now enforces a persisted per-session circuit breaker over a rolling window of bad outcomes — open conflict, conflict rejection, conflict detector error and duplicate hit (`auto_publish_breaker_enabled=true`, `auto_publish_breaker_threshold=3`, `auto_publish_breaker_window_minutes=60`, `auto_publish_breaker_cooldown_minutes=60`). Clean candidates neither count toward nor reset the window. While open, candidates that would otherwise auto-publish (`active`/`observed`) are held `provisional` with a review ticket and `auto_publish_breaker_hold` audit and are never indexed, published or written to the LLM-Wiki; held candidates short-circuit before conflict detection. Opening writes an `auto_publish_breaker_open` audit, an `alert` audit and a best-effort alert webhook once (idempotent while open, without extending the cooldown). Cooldown expiry resumes auto-publish and events outside the window are pruned. State lives in the existing settings JSON keyed by session (no schema change, session A never affects session B); the monitor exposes breaker configuration plus open/tracked sessions, and the admin MVP form validates the new fields. Legacy stored configs and older API payloads without these fields get the safe defaults while explicit values (including `false`) are preserved.
- **R-09 gap wait**: `gap_policy=wait` defers processing when any turn between the watermark and the highest recorded turn is missing. The task is released back to `pending` via a scheduler soft retry without consuming task/scheduler attempts or advancing the watermark, and the per-session lease is not held while waiting. The wait start is persisted so `gap_wait_timeout_sec` spans retries/restarts; a filled gap merges normally, while a timeout continues on the existing skip path with `turn_seq_gap` audits. `gap_policy=wait` is now the default (`gap_wait_timeout_sec=300`, `session_lease_minutes=10`, `distill_max_retries=3`); `gap_policy=skip` remains explicitly selectable and keeps the immediate skip-and-audit path. Stored configs keep their saved value, including an explicit `skip`.
- **R-05 / R-12 retention and expiry review**: the periodic retention job now reads `OperationsConfig`: `audit_retention_days` drives audit archive-and-delete (archive file names use nanosecond timestamps), and `log_retention_days` deletes operational telemetry (`search_feedback`, `search_event`, `wiki_hint_event`) in one transaction. `expiry_review_days` (default 7; 0 disables) opens idempotent open `expiry_review` decision tickets for active/provisional knowledge expiring within the window; due items are then expired and de-indexed. The retention matrix and `SEAN_RETENTION_INTERVAL` / `SEAN_EXPIRE_INTERVAL` are documented in both READMEs.
- **Remaining limits**: the session breaker covers the distillation auto-publish path only (`propose_knowledge` and observation promotion are not per-session and are unchanged); retries, failures and the separate taxonomy-replan LLM call remain outside budget accounting.

### 中文

- **R-08 预算**：`MVPConfig` 新增可选的每日 token 上限（`daily_token_limit`，默认 `0` 表示不限制）与可选的按项目 / 按知识域每日提炼次数上限（`project_daily_distill_limits`、`domain_daily_distill_limits`，默认空）。额度检查同时约束全局次数、全局 token 与匹配的 scope 限额；成功的可复用 LLM 提炼会计入次数、token 及已配置的 scope 计数，未匹配的 scope 回退到全局上限。监控与 `GET /api/config/mvp` 返回限额和分 scope 用量，管理端 MVP 表单校验新字段。
- **R-08 会话自动发布断路器**：蒸馏自动发布路径新增按 session 持久化的滚动窗口断路器，统计坏事件：未决冲突、冲突裁决拒绝、冲突检测失败与重复命中（`auto_publish_breaker_enabled=true`、`auto_publish_breaker_threshold=3`、`auto_publish_breaker_window_minutes=60`、`auto_publish_breaker_cooldown_minutes=60`）。干净候选既不计入也不重置窗口。断路器打开期间，本应自动发布（`active`/`observed`）的候选会保持 `provisional`，生成复核工单并写入 `auto_publish_breaker_hold` 审计，绝不写入索引、发布或写入 LLM-Wiki；被拦截候选会在冲突检测前短路。打开时写入一次 `auto_publish_breaker_open` 审计、`alert` 审计与尽力而为的告警 webhook（已打开期间幂等，不延长冷却）。冷却到期后恢复自动发布，窗口外事件会被清理。状态以 JSON 保存在既有 settings 表中并按 session 隔离（无 schema 变更，A 的断路器不影响 B）；监控展示断路器配置与打开 / 跟踪的 session，管理端 MVP 表单校验新字段。缺少新字段的旧配置与旧 API 请求会获得安全默认值，显式值（包括 `false`）保持不变。
- **R-09 缺号等待**：`gap_policy=wait` 在 watermark 与当前最高记录轮次之间缺少任意 turn 时延迟处理。任务通过 scheduler 软重试回到 `pending`，不消耗任务 / scheduler 尝试次数、不推进 watermark，等待期间不持有会话租约。等待起点会持久化，使 `gap_wait_timeout_sec` 能跨重试 / 重启；缺号补齐后正常合并，超时后继续走既有 skip 路径并写入 `turn_seq_gap` 审计。`gap_policy=wait` 现为默认值（`gap_wait_timeout_sec=300`、`session_lease_minutes=10`、`distill_max_retries=3`）；`gap_policy=skip` 仍可显式选择，保留立即跳过并审计的路径。已保存的配置保持原值（包括显式 `skip`）。
- **R-05 / R-12 保留策略与到期复核**：定时 retention 任务改为读取 `OperationsConfig`：`audit_retention_days` 控制审计归档后删除（归档文件名使用纳秒时间戳避免覆盖），`log_retention_days` 在一个事务中清理运行事件日志（`search_feedback`、`search_event`、`wiki_hint_event`）。`expiry_review_days`（默认 7，0 关闭）为即将到期的 active/provisional 知识幂等生成 open 的 `expiry_review` 决策单；随后到期条目转为 `expired` 并移出索引。数据保留矩阵与 `SEAN_RETENTION_INTERVAL` / `SEAN_EXPIRE_INTERVAL` 已写入中英文 README。
- **剩余限制**：会话断路器仅覆盖蒸馏自动发布路径（`propose_knowledge` 与观察期晋升不是按 session 的流程，保持不变）；重试、失败以及独立的 taxonomy-replan LLM 调用仍不计入预算。

## Unreleased — 2026-12-27 · Round-3 hardening: conflict governance, migration and observability / 第三轮加固：冲突治理、迁移与可观测性

### English

- **Conflict governance coverage**: conflict detection now also runs automatically on distillation, observation promotion and manual approval; unresolved or rejected candidates stay out of the index/Wiki (provisional with review coverage or rejected), and repeated detection reuses open conflicts/tickets instead of duplicating them.
- **Index hygiene**: rejecting knowledge removes its search rows immediately; periodic reconciliation now purges index entries for non-searchable, expired or invalid-validity knowledge.
- **Migration completeness**: `sean-migrate` now includes `wiki_draft`, `wiki_summary_card`, `wiki_hint_event` and `scheduler_job`, excludes infrastructure-only `schema_migrations`, copies inside one target transaction with row-count verification, and fixes PostgreSQL placeholder/BLOB handling plus the settings seed-row collision. A coverage test keeps the table list aligned with `schema.sql`.
- **Metrics and stdio**: histogram buckets now export true cumulative counts; `schema_version` is read from the store; HTTP route labels use matched route patterns; `-stdio` no longer starts scheduler maintenance jobs (the LanceDB worker still starts when needed).
- **Repository hygiene**: Go formatting is clean, the Python worker version is aligned to 1.0.2, admin form default hints and README data-dir/config notes are corrected, and the feedback-by-activation test no longer depends on the `_arm` architecture filename suffix.
- **Admin scope enforcement**: admin-only routes now enforce the API key's scope whitelist in addition to the admin role, with route-specific actions/resources (IAM `manage`, config `read`/`config`, audit `read`, knowledge `read`/`publish`/`approve`, system `maintain`); wildcard and empty-scope admin keys continue to work.

### 中文

- **冲突治理覆盖**：冲突检测现在也自动运行于蒸馏、观察期晋升与人工审批；未决或拒绝的候选不会进入索引 / Wiki（保持 `provisional` 并带复核覆盖，或直接 `rejected`），重复检测复用已有的未决冲突与工单，不会重复创建。
- **索引卫生**：拒绝知识时立即删除其检索行；周期性对账会清理不可检索、已过期或有效期无效知识的索引条目。
- **迁移完整性**：`sean-migrate` 补齐 `wiki_draft`、`wiki_summary_card`、`wiki_hint_event`、`scheduler_job`，排除仅基础设施用的 `schema_migrations`，在单个目标事务中复制并核对行数，同时修复 PostgreSQL 占位符/BLOB 处理与 settings 种子行冲突；新增覆盖测试保持表清单与 `schema.sql` 一致。
- **指标与 stdio**：直方图分桶导出真正的累计计数；`schema_version` 从 DB 读取；HTTP route 指标使用匹配到的路由模式；`-stdio` 不再启动调度器维护任务（需要时仍启动 LanceDB Worker）。
- **仓库卫生**：Go 格式检查干净，Python Worker 版本对齐 1.0.2，管理端表单默认值提示与 README 数据目录/配置说明修正，反馈分组测试不再因 `_arm` 架构文件名后缀而不编译。
- **Admin scope 强制执行**：admin-only 路由在 admin 角色之外还会检查 API Key 的 scope 白名单，按路由语义区分 IAM `manage`、config `read`/`config`、audit `read`、knowledge `read`/`publish`/`approve`、system `maintain`；`*` 或空 scope 的 admin Key 保持可用。

## Unreleased — 2026-12-27 · Hardening round 2: retry recovery, atomic edits, authorization and session isolation / 第二轮加固：重试恢复、原子编辑、授权与 session 隔离

### English

- **Distillation retry / recovery**: the scheduler now supports deferred retries that do not consume the job's attempt budget; a busy session lease or a fresh `running` task waits until the lease may be stale instead of stranding the task; a stale task at the attempt cap becomes terminal `failed` (and its turn failed). Handler errors can advertise `1 + distill_max_retries` as their attempt limit, so the configured retry budget is honored even when `SEAN_SCHEDULER_MAX_ATTEMPTS` is lower. Retrying an existing deterministic knowledge row now resets the partial row and reruns finalization; on the last allowed attempt a partial post-save failure is held as `provisional` with an explicit review ticket.
- **Atomic, embedding-safe edits**: manual edit, correction, Wiki edit and Wiki-draft apply now reject empty embedding vectors before writing, and update the knowledge row, version row and chunk 0 in one DB transaction. Wiki/index/ticket side effects run only after the DB commit.
- **Authorization and scopes**: `GET /api/knowledge/{id}` now requires knowledge read permission, and scope matching for known tool entries respects their canonical resource type, so code-repo scopes (`search_code`, `get_code_context`) cannot read or search knowledge.
- **Search parity / WikiHint**: `post_id` is enforced in LanceDB hits, activation seeds/results and the embedded fallback; embedded search now applies the same fail-closed validity/governance predicate as LanceDB; WikiHint replay rebuilds hints from current knowledge records and falls back to a fresh scoped response instead of serving stale text or another caller's `hint_id`.
- **Cross-ACL session isolation**: a `session_id` is bound to the ACL of its first accepted turn; another ACL reusing it receives `409`. Turn and distillation-task rows record `acl_policy_id` (additive migration with backfill), and distillation validates task/key/turn ownership and filters merge-window candidates by ACL.

### 中文

- **蒸馏重试 / 恢复**：scheduler 支持不消耗任务尝试预算的延迟重试；会话租约繁忙或 `running` 任务尚未过期时会等待并在租约可回收后继续，不再把任务搁浅；达到重试上限的陈旧任务会终态失败（对应 turn 也置 failed）。处理错误可声明 `1 + distill_max_retries` 的尝试上限，即使 `SEAN_SCHEDULER_MAX_ATTEMPTS` 更低也会按配置执行。命中确定性知识行的重试会清理残余并重新完成收尾；最后一次尝试在保存后失败时，保留为 `provisional` 并显式建复核工单。
- **原子、抗空向量的编辑**：人工编辑、纠错、Wiki 编辑与 Wiki 草稿应用都会在写入前拒绝空 embedding，并用同一 DB 事务更新 knowledge、版本行与 chunk 0；Wiki / 索引 / 复核工单等副作用只在 DB 提交后执行。
- **授权与 scopes**：`GET /api/knowledge/{id}` 现在要求知识读权限；已知工具 scope 会按工具的规范资源类型匹配，`search_code` / `get_code_context` 等 code_repo scope 不能再读取或检索 knowledge。
- **检索一致性 / WikiHint**：`post_id` 在 LanceDB 命中、激活种子/结果及 embedded 回退路径中均生效；embedded 检索现在与 LanceDB 使用同一失败关闭的有效期/治理谓词；WikiHint 回放会从当前知识记录重建提示，无法完整看到缓存时改用新的限定范围检索，不再返回旧文本或泄露他人的 `hint_id`。
- **跨 ACL session 隔离**：`session_id` 首次被接受后绑定到该 turn 的 ACL，其他 ACL 复用会收到 `409`。turn 与蒸馏任务行记录 `acl_policy_id`（增量迁移并回填），蒸馏会校验 task / key / turn 归属并按 ACL 过滤合并窗口候选。

## Unreleased — 2026-12-27 · Security, governance and reliability fixes / 安全、治理与可靠性修复

### English

- **ACL isolation**: non-admin API keys are now confined to their own `acl_policy_id` across `Allowed`, `EnforcePrincipal`, `AllowedDomains` and the REST/MCP read prefilters; the old test that expected cross-ACL reads was corrected and two-ACL API isolation tests were added.
- **Search governance filters**: LanceDB hits, activation seeds and activation-only results are re-checked for ACL, `active|provisional` status, `valid_to`, project and knowledge-domain scope; an empty ACL list fails closed without calling the worker. Wiki-Hint inherits the same filters, including when replaying a cached session/turn hint event.
- **Manual edits**: `UpdateKnowledge` now persists `project_id`, `knowledge_domain` and `valid_to`; edit, correction and Wiki-draft flows persist the first chunk to `knowledge_chunk`, so index reconciliation no longer reverts edited text.
- **Distillation retry / lease**: `distillation_task.attempt` tracks attempts against `distill_max_retries`; failed tasks can be reclaimed, stale `running` tasks are recoverable after the session lease window, and a busy session lease returns the task to `pending` instead of leaving it `running`.
- **Evidence gate**: `propose_knowledge` no longer fabricates manual evidence; evidence-free proposals stay `provisional` for review. Caller-supplied confidence is capped at the publish threshold.

### 中文

- **ACL 隔离**：非 admin API Key 在 `Allowed`、`EnforcePrincipal`、`AllowedDomains` 及 REST/MCP 读预过滤中均被限制在自身的 `acl_policy_id`；修正了原先断言跨 ACL 可读的测试，并新增双 ACL 的 API 隔离测试。
- **检索治理过滤**：LanceDB 命中、激活种子与 activation-only 结果都会重新校验 ACL、`active|provisional` 状态、`valid_to`、project 与 knowledge-domain 范围；空 ACL 列表直接失败关闭且不调用 Worker。Wiki-Hint 继承同一组过滤，包括回放缓存的 session/turn 提示时。
- **人工编辑落库**：`UpdateKnowledge` 现在持久化 `project_id`、`knowledge_domain` 与 `valid_to`；编辑、纠错与 Wiki 草稿流程会把首个 chunk 写回 `knowledge_chunk`，索引对账不再把编辑后的文本回退成旧值。
- **蒸馏重试 / 租约**：`distillation_task.attempt` 按 `distill_max_retries` 记录尝试次数；失败任务可被重新领取，会话租约窗口后的陈旧 `running` 任务可恢复；租约繁忙时任务回到 `pending`，不再停在 `running`。
- **证据门**：`propose_knowledge` 不再补造 manual evidence；无证据的提案会停留在 `provisional` 等待复核。调用方自报的 confidence 会被限制在发布阈值以内。

## Unreleased — 2026-12-27 · OpenCode Go chat endpoint / OpenCode Go 对话入口

### English

- LLM client now sends a `User-Agent` and a stable `x-opencode-session` header: distillation reuses the SEAN session id, and `LLM_SESSION_ID` can override the process-wide default. This makes OpenCode Go chat models work at `https://opencode.ai/inference/go/openai/v1` (the generic `/inference/openai/v1` endpoint is balance-billed and returns 402 when the balance is empty).
- Documented the OpenCode Go chat / embedding endpoint and the session-header requirement in both READMEs and `.env.example`.
- Admin console: the MVP configuration form now exposes `reusable_min_confidence`, `hybrid_default_valid_days`, `wiki_hint_enabled`, `wiki_hint_limit`, `wiki_hint_summary_chars` and `auto_publish_enabled` (previously only available through the API), so the reusability threshold can be tuned in the Web UI.

### 中文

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
- **Taxonomy Replan** — LLM re-planning of `project_id` / `knowledge_domain`; human correction and locks; `knowledge_classification` history; SNN vector-weight relatedness scoring (disabled by default pending offline validation).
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
- **Taxonomy Replan**：LLM 自动重规划 knowledge 的 project_id / knowledge_domain、人工修正与锁定、`knowledge_classification` 审计历史、SNN 向量权重关联性打分（默认关闭，待离线验证）。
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
