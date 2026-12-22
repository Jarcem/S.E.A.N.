# Changelog

## v1.0.0 — 2026-12-23 · 首个正式版本

SEAN（共享记忆平台）第一个正式发布版本。此版本将 M1.1 Focus Pack 的治理/一致性/可观测/周期维护等设计全部落地，并把参考部署的原生参数固化为默认值。

### 新功能与改进

- **知识治理（R-03）**：冲突检测与决策单、权威等级、LLM 自动冲突裁决（可关闭转人工）、语义去重（提案 + 蒸馏）、低置信度降权/标记、`valid_to` 过期过滤与标记。
- **会话一致性（R-09）**：同 session 单飞 claim 与租约、turn_seq 缺号/迟到审计、蒸馏确定性幂等（重试不重复写知识）、propose 幂等键、embedding 空向量守卫。
- **可观测与运维（R-12）**：带 label 的 HTTP 指标与延迟直方图、服务级 search/activation 指标、gauge、告警评估器（backup_stale / queue_backlog + webhook + 审计）、定时备份与保留、审计归档后再清理、激活权重导入导出、SQLite→PostgreSQL 迁移命令 `sean-migrate`、PostgreSQL CI 与 PG 集成测试。
- **周期 LLM-Wiki 维护（Wiki-M）**：`wiki_change_event` 变更队列、`wiki_draft` 草稿区、LLM 摘要提炼 Patch + 自动/人工应用、按知识确定性重写、reconcile 兜底、`source_cursor`/last-run 水位、风险策略。
- **Taxonomy Replan**：LLM 自动重规划 knowledge 的 project_id / knowledge_domain、人工修正与锁定、`knowledge_classification` 审计历史、SNN 向量权重关联性打分（默认关闭，待离线验证）。
- **激活层 / SNN**：阈值默认 0.35 + 单跳可达性不变量；在线 A/B 实验分臂；`search_event` 实验字段；按激活臂的反馈聚合。
- **质量门 / 生命周期**：观察期 ≥1h 默认、自动发布 kill switch、发布失败回滚、知识擦除与保留策略、过期定时任务、自强化防护 fail-safe 与 provisional 降权、回滚 API/UI。
- **安全**：导入来源 SSRF 校验、上传类型白名单、登录/导入按 IP 限流；LLM/MCP 使用契约（instructions + `/api/agent/guide`）。
- **管理端 UI**：监控页按「健康与调用 / 资产与治理 / 激活与质量门 / 审计与追踪」分组；配置页新增知识治理、蒸馏一致性、归属重规划、可观测与运维、Wiki 维护计划等配置卡并两栏排布；静态资源 `Cache-Control: no-store`。

### 默认参数（与参考部署一致）

- MVP：`search_vector_weight=0.411`、`search_bm25_weight=0.393`、`search_activation_weight=0.196`、`confidence_publish_threshold=0.6`、`observation_window_hours=1`、`merge_window_seconds=360`、`daily_distill_limit=160`、`circuit_breaker_failure_rate=0.5`、`auto_publish_enabled=true`。
- 激活层（global）：`enabled=true`、`alpha=0.6`、`max_hops=4`、`activation_threshold=0.35`、`edge_weight_scale=0.4`、`self_reinforcement_guard=true`、`trace_enabled=true`。
- 知识治理：`dedup_threshold=0.9`、`conflict_similarity=0.75`、`low_confidence_threshold=null`（沿用发布阈值）、`low_confidence_factor=0.5`、`llm_conflict_resolution=true`、`llm_conflict_min_confidence=0.7`、`expiry_review_days=7`。
- 蒸馏一致性：`gap_policy=skip`、`gap_wait_timeout_sec=300`、`session_lease_minutes=10`、`distill_max_retries=3`。
- Taxonomy Replan：`llm_taxonomy_replan_enabled=true`、`min_confidence=0.7`、`allow_new_project=false`、`allow_new_knowledge_domain=true`、`human_override_locks=true`、`snn_relatedness_enabled=false`、`snn_relatedness_weight=0`。
- 可观测与运维：`backup_interval_hours=24`、`backup_keep=14`、`log_retention_days=14`、`audit_retention_days=90`、`alert_eval_seconds=30`。

> 注意：**模型配置（Embedding/LLM 地址、模型、API Key）与 storage_config.json 不含在默认值内**——凭据不随版本发布；首次启动后在管理端「模型配置 / 存储配置」填入。

### 升级说明

- 旧库升级在启动时自动执行迁移（先建表 → 补列 → 建索引）；建议升级前先做一次备份（`POST /api/admin/backup` 或复制 `data/sean.db`）。
- 运行：Windows 直接运行 `sean.exe`（或 `scripts\start-sean.ps1`）；默认监听 `0.0.0.0:8000`，数据目录 `data/`。
- 首次启动生成 bootstrap admin key（见控制台/日志），登录 `/admin/` 管理端。
