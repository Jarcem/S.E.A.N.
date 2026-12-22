# SEAN v1.0.0 — First Official Release / 首个正式版本

## English

**SEAN v1.0.0 — First Official Release**

SEAN is an open-source shared-memory service for agents: evidence-backed, permission-scoped, versioned knowledge that any authorized agent can find again.

### Highlights

- Knowledge governance: conflict detection / decision tickets / LLM auto-resolution, authority levels, semantic dedupe, low-confidence down-weighting, expiry filtering.
- Session consistency: per-session single-flight, gap/late audit, idempotent distillation and proposals.
- Observability and operations: labeled HTTP metrics and latency histogram, service-level metrics, alerts (webhook + audit), scheduled backups and retention, audit archive, activation-weight import/export, SQLite to PostgreSQL migration command `sean-migrate`, PG CI.
- Periodic LLM-Wiki maintenance: change queue, draft area, LLM summary refinement and apply, deterministic rewrite, reconcile, source_cursor.
- Taxonomy Replan: LLM re-planning of project_id / knowledge_domain, human corrections and locks, SNN vector-weight relatedness scoring (off by default).
- Activation layer: default threshold 0.35 with single-hop reachability invariant, online A/B arms, feedback aggregation by arm.
- Lifecycle: default 1h observation window, auto-publish kill switch, publish rollback, knowledge erasure, expiry job, self-reinforcement guard fail-safe and provisional down-weighting.
- Security: SSRF validation for imports, upload type allowlist, per-IP rate limiting, MCP usage contract and `/api/agent/guide`.
- Admin UI: grouped monitor page (Health and Calls / Assets and Governance / Activation and Quality Gate / Audit and Tracking); new config cards (R-03 / R-09 / Taxonomy / R-12 / Wiki-M) in a two-column layout.

### Defaults (match the reference deployment)

- MVP: `search_vector_weight=0.411`, `search_bm25_weight=0.393`, `search_activation_weight=0.196`, `confidence_publish_threshold=0.6`, `observation_window_hours=1`, `merge_window_seconds=360`, `daily_distill_limit=160`, `circuit_breaker_failure_rate=0.5`, `auto_publish_enabled=true`.
- Activation: `alpha=0.6`, `max_hops=4`, `activation_threshold=0.35`, `edge_weight_scale=0.4`, `self_reinforcement_guard=true`, `trace_enabled=true`.
- Governance / distillation / taxonomy / operations: `dedup_threshold=0.9`, `conflict_similarity=0.75`, `low_confidence_factor=0.5`, `llm_conflict_resolution=true`, `llm_conflict_min_confidence=0.7`, `expiry_review_days=7`, `gap_policy=skip`, `gap_wait_timeout_sec=300`, `session_lease_minutes=10`, `distill_max_retries=3`, `min_confidence=0.7`, `backup_interval_hours=24`, `backup_keep=14`, `log_retention_days=14`, `audit_retention_days=90`, `alert_eval_seconds=30`.
- See CHANGELOG.md for details. **Model configuration and storage paths are not part of the defaults (credentials are not shipped)**; configure them in the admin console after first startup.

### Download and run

- Windows: unzip `sean-v1.0.0-windows-amd64.zip` and run `sean.exe` (or `scripts\start-sean.ps1`). Default listen `0.0.0.0:8000`, data in `data/`.
- Linux: extract `sean-v1.0.0-linux-amd64.tar.gz`, then `chmod +x sean && ./sean`.
- First startup prints the bootstrap admin key; open `http://<host>:8000/admin/` and sign in.
- Upgrading: existing SQLite databases migrate automatically at startup (create tables, add columns, then create indexes). Back up `data/sean.db` before upgrading.

### Verification

`SHA256SUMS.txt` lists the SHA-256 digest of every asset.

## 中文

**SEAN v1.0.0 — 首个正式版本**

SEAN 是面向 Agent 的开源共享记忆服务：可溯源、按权限隔离、可版本化的知识，任何有权限的 Agent 都能再次检索到。

### 亮点

- 知识治理：冲突检测 / 人工决策单 / LLM 自动裁决、权威等级、语义去重、低置信度降权、过期过滤。
- 会话一致性：同 session 单飞、缺号/迟到审计、蒸馏与提案幂等。
- 可观测与运维：带 label 的 HTTP 指标 + 延迟直方图、服务级指标、告警（webhook + 审计）、定时备份 + 保留、审计归档、激活权重导入导出、SQLite→PostgreSQL 迁移命令 `sean-migrate`、PG CI。
- 周期 LLM-Wiki 维护：变更队列、草稿区、LLM 摘要提炼与应用、确定性重写、reconcile、source_cursor。
- Taxonomy Replan：LLM 自动重规划 project_id / knowledge_domain、人工修正与锁定、SNN 向量权重关联性打分（默认关闭）。
- 激活层：阈值 0.35 + 单跳可达性不变量、在线 A/B 实验分臂、按激活臂的反馈聚合。
- 生命周期：观察期默认 1h、自动发布 kill switch、发布回滚、知识擦除、过期任务、自强化防护 fail-safe + provisional 降权。
- 安全：导入 SSRF 校验、上传类型白名单、按 IP 限流、MCP 使用契约与 `/api/agent/guide`。
- 管理端 UI：监控页分组（健康与调用 / 资产与治理 / 激活与质量门 / 审计与追踪）；配置页新增 R-03/R-09/Taxonomy/R-12/Wiki-M 配置卡并两栏排布。

### 默认参数（与参考部署一致）

- MVP：`search_vector_weight=0.411`、`search_bm25_weight=0.393`、`search_activation_weight=0.196`、`confidence_publish_threshold=0.6`、`observation_window_hours=1`、`merge_window_seconds=360`、`daily_distill_limit=160`、`circuit_breaker_failure_rate=0.5`、`auto_publish_enabled=true`。
- 激活层：`alpha=0.6`、`max_hops=4`、`activation_threshold=0.35`、`edge_weight_scale=0.4`、`self_reinforcement_guard=true`、`trace_enabled=true`。
- 治理 / 蒸馏 / Taxonomy / 运维：`dedup_threshold=0.9`、`conflict_similarity=0.75`、`low_confidence_factor=0.5`、`llm_conflict_resolution=true`、`llm_conflict_min_confidence=0.7`、`expiry_review_days=7`、`gap_policy=skip`、`gap_wait_timeout_sec=300`、`session_lease_minutes=10`、`distill_max_retries=3`、`min_confidence=0.7`、`backup_interval_hours=24`、`backup_keep=14`、`log_retention_days=14`、`audit_retention_days=90`、`alert_eval_seconds=30`。
- 详情见 CHANGELOG.md。**模型配置与存储路径不含在默认值内（凭据不随版本发布）**；请在首次启动后在管理端配置。

### 下载与运行

- Windows：解压 `sean-v1.0.0-windows-amd64.zip`，运行 `sean.exe`（或 `scripts\start-sean.ps1`）。默认监听 `0.0.0.0:8000`，数据在 `data/`。
- Linux：解压 `sean-v1.0.0-linux-amd64.tar.gz`，`chmod +x sean && ./sean`。
- 首次启动会打印 bootstrap admin key；打开 `http://<host>:8000/admin/` 登录管理端。
- 升级：旧 SQLite 数据库在启动时自动迁移（先建表 → 补列 → 建索引）；升级前请备份 `data/sean.db`。

### 校验

`SHA256SUMS.txt` 提供每个资产的 SHA-256。
