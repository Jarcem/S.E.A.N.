<p align="center">
  <a href="README.md"><strong>English</strong></a> &middot;
  <strong>简体中文</strong>
</p>

<p align="center">
  <a href="#quickstart"><strong>Quickstart</strong></a> &middot;
  <a href="#intent"><strong>项目立意</strong></a> &middot;
  <a href="#architecture"><strong>架构</strong></a> &middot;
  <a href="#管理控制台"><strong>管理控制台</strong></a> &middot;
  <a href="#attach-agents-mcp"><strong>Agent 接入</strong></a> &middot;
  <a href="#http-api"><strong>HTTP API</strong></a> &middot;
  <a href="#roadmap"><strong>开发进度</strong></a> &middot;
  <a href="#contributing"><strong>协作规则</strong></a> &middot;
  <a href="https://github.com/Jarcem/S.E.A.N."><strong>GitHub</strong></a>
</p>

<p align="center"><strong>v1.0.2</strong> · <a href="RELEASE_NOTES_v1.0.2.md">发布说明</a> · <a href="CHANGELOG.md">更新日志</a> · <a href="https://github.com/Jarcem/S.E.A.N./releases/tag/v1.0.2">下载</a></p>

<br/>

# SEAN — Spiking Emergence Associative Network

面向 Agent 的开源共享记忆服务：每一轮结论都可以沉淀为带证据、按权限隔离、可版本化的知识，被另一个 Agent 再次找到并复用。

**Agent 无处不在，记忆集中在一处。**

SEAN 由一个 Go HTTP/MCP 服务和一个本地 Python Worker 组成。一个 Agent 可以提交一轮结论或一条知识候选；SEAN 负责提炼、运行自动质量门、把通过的知识发布到 Git 化的 LLM-Wiki，并通过 MCP 提供给其他所有被授权的 Agent。**Docling** 把原始资料解析为带证据定位信息的分块，**LanceDB** 提供向量 + 全文混合检索，**SNN 启发的激活层**沿加权关联扩散激活，让措辞不同但相关的知识也能被召回。

它看起来像一个知识库。底层是：服务端 ACL 预过滤、逐轮提炼、证据约束的发布、版本化 LLM-Wiki 历史、观察期、发布熔断、检索索引对账，以及只追加的审计日志。

**任意 Agent 均可接入，值得记住的内容终将汇聚。**

<a id="intent"></a>

## 项目立意（v1.0.0 校准）

**让每一轮 Agent 的结论，成为下一次可复用的组织记忆。**

SEAN 不解决「资料查不到」的检索问题，而解决「经验留不住、传不下、不可信、不会变新」的记忆问题：

1. **记得住** —— 每轮结论自动提炼为带证据、带适用范围、带有效期的知识，不依赖人工整理；
2. **信得过** —— 权限先于检索、证据可回查、质量门、冲突裁决、去重、低置信度降权、版本与审计；
3. **越用越准** —— 采纳 / 拒绝反馈进入度量，SNN 联想召回在被验证前不宣称价值，周期 Wiki 维护与归类重规划保持记忆新鲜。

v1.0.1 把上述立意落成一条**可治理、可度量、可持续维护的记忆生命周期**：

`每轮结论 → 提炼 → 质量门 → 冲突 / 去重 / 过期治理 → 发布 → 检索（SNN 联想）→ 采纳反馈 → 周期维护 / 归类重规划 → 再次复用`

**SEAN 不做什么**：不是聊天机器人，不是文档管理 / 原始会话回放；不自动注入原始会话、知识正文或可引用证据（Wiki-Hint 窄例外仅注入不可引用的 Wiki 概要提示，默认开启、可关闭），不越权检索，不替代业务系统。

**尚未证明**：G0–G4 阶段门未通过，SNN-V 价值门未验证。软件版本不等于业务价值成立——见「已知边界」。

<br/>

|        | 步骤                  | 示例                                                                                                                         |
| ------ | --------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| **01** | 创建 Agent 专用 Key   | 在管理台 **API Key** 页选择角色 `rd-agent`、ACL 策略和 `search` / `propose` 等 scopes。明文 Key 只显示一次。 |
| **02** | 连接 Agent            | 将任意 MCP 客户端指向 `http://<host>:8000/mcp`（Streamable HTTP），或运行 `sean.exe -stdio` 作为本地 stdio 服务。 |
| **03** | 检索与提交            | 调用 `search_knowledge` 或 `propose_knowledge`；Agent 也可提交 `POST /api/events/turn-concluded`。质量门 → 发布 → 另一个 Agent 检索复用。 |

<br/>

<div align="center">
<table>
  <tr>
    <td align="center"><strong>技术栈</strong></td>
    <td align="center"><sub>Go 1.27</sub></td>
    <td align="center"><sub>Docling</sub></td>
    <td align="center"><sub>LanceDB</sub></td>
    <td align="center"><sub>SQLite / PostgreSQL</sub></td>
    <td align="center"><sub>Git LLM-Wiki</sub></td>
    <td align="center"><sub>MCP</sub></td>
  </tr>
</table>

<em>只要能说 MCP，就能接入共享记忆。</em>

</div>

<br/>

## 最近更新

> 仅保留最近 3 条更新记录；完整历史见 [CHANGELOG.md](CHANGELOG.md)。

### 2026-12-27 · M1.1 遗留收口：证据真实性链、统一 LLM 预算、动态角色绑定与 Wiki-M 完整 Patch（Unreleased）

- **证据真实性链 + 多页结构边** — `evidence` 新增 `source_document_id` / `content_hash` / `verification` / `verified_at`。提案、蒸馏证据由服务端验证：内部 chunk/来源文档（Docling 分块；原始文件删除后仍可凭分块+证据链验证）或 `session:<sid>#turn-N` 的 turn digest；命中写 `verified_chunk` / `verified_source` / `verified_digest`，篡改/跨 ACL/内部引用缺失为 `mismatch`，仅外部自述为 `self_attested`。质量门要求至少一条已验证证据链，自述或伪造证据只进 `provisional` 复核，`confidence` 不能绕过验证。多页 Docling 文档按页生成多条知识（单页/嵌入式保持原行为），相邻页以 `structure` 边 0.6 实际产出，重导入清理旧边。
- **R-08 统一 LLM 预算 / 断路器 + R-11 fail-safe** — 全部 LLM 调用（蒸馏、冲突裁决、Wiki-M、taxonomy）经统一 gateway；`daily_token_limit` 统计全部调用（失败/重试按用量或估算，缓存命中 0 token）；新增 `daily_llm_call_limit`、`project_daily_token_limits`、`domain_daily_token_limits` 与可选进程内缓存 `LLM_CACHE_TTL_SECONDS`；监控展示 attempts/failures/retries/estimated/cache/by_purpose。会话断路器扩展到 `propose_knowledge`（可选 `session_id`）与观察期晋升（`SourceSessionID`），超限或打开时保持 `provisional` + 复核工单。R-11：未传 `session_id` 时 fail-safe 仅返回 active 并标记 `self_reinforcement=degraded`（JSON + `X-SEAN-Self-Reinforcement` 头）；同会话排除自身未验证知识。失败/重试/冲突/Wiki/taxonomy 调用现在都计入预算。
- **动态 role_binding 运行时** — 启动加载 `role_binding` 为 Casbin g 规则并在运行时即时生效；`POST/GET/DELETE /api/admin/role-bindings` 真正管理绑定，`PATCH /api/admin/api-keys/{id}`（及旧 `update_api_key=true`）保留 Key 角色更新；主体在自身 ACL 内合并 base role + bindings，额外绑定 ACL 只应用绑定角色（base role 不泄漏）；绑定变更吊销相关会话并写审计。
- **Wiki-M 完整 Patch 与影响面** — `wiki_draft` 扩展 patch 类型、证据、置信度、合并目标与前后版本；实现 `Create/Update/Link/Correct/Conflict/Expire/Merge` 七类 Patch，LLM 严格 JSON 合约 + 确定性 fallback，证据/高风险/密钥/置信度门、乐观锁 stale、索引失败补偿、Merge supersede + redirect、Expire 去索引与回滚；影响面分析覆盖显式边、同源文档、同域版本、冲突/工单、Wiki 内链/反链；新增 `/api/admin/wiki/impact`、`/patches/generate`、`/drafts/{id}/approve|reject|rollback`、`/patches/{id}/rollback`。
- **SNN-V / AUC 剩余工程** — `search_event` 增加 `hint_id` / `contract_version` / `entry_source`；`hint_id` 精确链路（hint→search→adoption），无精确链时保留 30 分钟近似；实验报告校验 `assignment_source` 随机化、scope 越界与 ≥14 天时长；SNN relatedness 权重接入 taxonomy 与 `sean_snn_relatedness_score` 指标；维护任务自动裁剪历史超上限显式边；`/api/agent/search` / `recall` / `wiki-hint` 增加 per-IP 限流（120 / 120 / 240 次每分钟，`429 E4291`）；落盘 2026-12-22 使用率基线归档与 eval 数据说明；评测延迟优先使用服务端 `server_elapsed_ms`。
- **SNN relatedness 默认权重** — `snn_relatedness_weight` 默认值由 `0` 调整为 `0.37`（已保存的 taxonomy 配置保持原值；新库/未保存配置使用 0.37）；taxonomy 继续以加权关联性作为附加特征并记录原始分/权重/版本审计与 `sean_snn_relatedness_score` 指标。真实标注数据的离线对比/校准仍建议在试点进行。
- **GitHub Release 更新检查** — 服务启动时立即执行一次、之后按配置间隔（默认每小时 `60` 分钟）只读请求 GitHub Release latest API（`https://api.github.com/repos/Jarcem/S.E.A.N./releases/latest`），按语义化版本与当前版本比较。结果写入 settings 并在 `GET /api/admin/monitor` 的 `update` 字段及监控页服务状态卡片展示；发现新版本记录 `update_available` 审计与日志，仅提示不自动下载/安装。检查失败保存错误并保留上次成功元数据；`-stdio` 不执行检查。管理端 **配置 → 更新检查** 可编辑 `enabled` / `interval_minutes` / `release_api_url` / 只写 `token`（`GET/POST /api/config/update-check`，保存写审计并在启用后立即后台检查）；环境变量 `SEAN_UPDATE_CHECK_ENABLED` / `SEAN_UPDATE_CHECK_INTERVAL` / `SEAN_UPDATE_CHECK_URL` / `SEAN_UPDATE_CHECK_TOKEN` 作为默认或兜底。
- **Web UI 配置项补齐** — 管理端新增：SNN 反馈学习（`activation_feedback` 全字段）、在线 A/B 实验（实验 ID/开关/比例/作用域/时间）、更新检查配置、API Key 页的动态角色绑定（role_binding 列表/新增/删除）、MVP 表单的 `llm_cache_ttl_seconds`；此前新增的 token/scope 预算、调用上限、断路器、Wiki-Hint、R-09 缺号策略、相关性与 Wiki-M 风险策略等配置均已在 Web UI 有对应表单。
- **仍需外部数据 / 验证** — 真实 R-07 评测集、人工 `error_citation_rate` 复核、≥2 周在线随机 A/B、AUC 两周实验、真实 ≥2 平台接入自检尚未运行；SNN-V 价值门与 AUC 使用率目标仍未验证；`snn_relatedness_weight` 默认按本轮设置为 0.37，但仍待真实标注数据验证；预算计数在多实例部署下非严格原子；HTTP propose 跨 ACL 写入仍不支持；备份恢复/PG 端到端证据仍暂缓。

### 2026-12-27 · SNN-V 与 AUC：图学习、评测与使用率闭环（Unreleased）

- **SNN-V3 反馈→Hebbian** — 新增 `GET/POST /api/config/activation-feedback`（默认 `enabled=false`；30 天窗口、初始 0.2 / 步长 0.1 / 上限 0.9、负向系数 0.5、同 session 去重 30 天、每次 2–10 条 adopted）。开启后激活维护任务从当前 `search_feedback` 状态幂等重算 `feedback_cooccur` 对称边（success=1.0、partial=0.5；`adopted×rejected` 计入 `C_neg`；负向只降低反馈边、不改显式边），删除已无证据的反馈边并写审计；`implicit_cooccur` 与 `feedback_cooccur` 同对合并取较大权重，显式边独立保留。
- **SNN-V2 边供给与图健康** — 新增人工关联 API（`POST/GET /api/admin/knowledge/{id}/links`、`DELETE …/links/{target}`）：仅管理员发布权限、同 ACL、对称 `manual` 显式边、单节点人工/总显式邻居上限与审计。导入后为同源文档 / 相邻页知识生成 `structure` 边（当前导入器每文档生成一条知识，结构边需多知识/文档才会实际生效）。`GET/POST /api/admin/activation/graph-health` 输出边/节点/孤立节点/度数分布、反馈边占比、显式邻居上限违规与 A/B 前置检查（`activation_only_exposure_rate ≥50%` 才 `ready`）。
- **SNN-V4 评测与 A/B** — 新增 `cmd/sean-eval`：`run` 读取 `evalset.jsonl`，对每例执行 on/off 配对检索并产出 `calls.jsonl` / `report.md` / `summary.json` / `protocol.json`，计算 gold_hit、gold_recall、`incremental_gold_hit`（配对 bootstrap 95% CI + McNemar）、activation-only 命中/精确率/曝光率与延迟 P50/P95；`review-report` 从人工复核 JSONL 计算 `error_citation_rate`（Wilson 95% CI）。新增 `GET /api/admin/experiments/report` 按实验/臂返回采纳、反馈覆盖、`incremental_adoption_lift`（会话 cluster bootstrap CI）与样本充分性；补齐 `sean_activation_propagation_duration_ms` 与 `sean_search_feedback_total{verdict,activation_only}` 指标。
- **AUC-3 HTTP 入口** — 新增 `POST /api/agent/search`（与 MCP `search_knowledge` 同服务路径、权限、ACL、`search_event` 与结果字段，支持 `X-SEAN-Session-Id`）、`POST /api/agent/recall`（opt-in 预取，不自动注入）、`POST /api/agent/selftest`（只读能力自检，不写事件、不泄露 Key）、`POST /api/agent/turn`（供平台 hook 上报 turn，作为 Wiki-Hint 覆盖分母）；`POST /api/agent/wiki-hint` 同样支持 session 头。
- **AUC-4 使用率与 Wiki-Hint 指标** — `monitor.usage` 返回 `search_task_coverage`、`search_calls_per_turn`、`feedback_coverage_rate`、`session_id_coverage`（空分母为 `null` 而非 0），明确排除 `smoke-*` / `selftest*` / `eval-*` 会话并给出分母；新增持久化 `wiki_hint_turn_coverage`、`hint_exposure_count`、`hint_to_search_rate`、`hint_to_adoption_rate`、`knowledge_utilization_rate`。管理端监控页新增 AUC 使用率与 Wiki-Hint 卡片，空值显示 `—`；新增 `agent_turn` 表并纳入迁移清单。
- **AUC-2 契约与适配** — `SEAN_AGENT_USAGE.md` / `GET /api/agent/guide` 更新 HTTP 入口与 Wiki-Hint（不可引用、不计入 `search_task_coverage`）；`integrations/agent-adapters/` 提供 Codex `AGENTS.md`、Claude Code `CLAUDE.md`、DSH turn-start Wiki-Hint / turn 上报 / turn-end 提示 hook、通用 HTTP 客户端与 `check_contract.sh` 自检脚本。
- **尚未验证 / 边界** — 真实 R-07 评测集、人工 `error_citation_rate` 复核、≥2 周在线随机 A/B 与 AUC 两周实验尚未运行；本轮交付工具、契约与指标通路，不宣称 SNN 价值或使用率已提升。`search_event` 尚未记录 `hint_id`，提示→检索/采纳归因按同 session 时间窗近似并在 UI/文档标注；结构边受现行单知识/文档导入器限制，尚未实际产出边。

### 2026-12-27 · M1.1 收口：保留策略、预算、会话断路器与缺号等待（Unreleased）

- **R-08 预算** — `MVPConfig` 新增可选的每日 token 上限（`daily_token_limit`，默认 `0` 表示不限制）与可选的按项目 / 按知识域每日提炼次数上限（`project_daily_distill_limits`、`domain_daily_distill_limits`，默认空）。蒸馏额度检查同时约束全局次数、全局 token 与匹配的 scope 限额；成功的可复用 LLM 提炼会计入次数、token 及已配置的 scope 计数。未匹配的 scope 仅回退到全局上限。监控接口与 `GET /api/config/mvp` 会返回新限额及分 scope 用量。
- **R-08 会话自动发布断路器** — 蒸馏自动发布路径新增按 session 持久化的滚动窗口断路器，统计坏事件（未决冲突、冲突裁决拒绝、检测失败、重复命中）。默认 `auto_publish_breaker_enabled=true`、`auto_publish_breaker_threshold=3`、`auto_publish_breaker_window_minutes=60`、`auto_publish_breaker_cooldown_minutes=60`；干净候选既不计入也不重置窗口。断路器打开期间，本应自动发布（`active`/`observed`）的候选保持 `provisional`，生成复核工单并写入 `auto_publish_breaker_hold` 审计，绝不进入索引 / 发布 / Wiki；打开时写入 `auto_publish_breaker_open` 与 `alert` 审计并尽力发送 webhook（已打开期间幂等）。冷却到期后恢复发布，窗口外事件会被清理；状态以 JSON 按 session 持久化在既有 settings 中（无 schema 变更），监控展示断路器配置与打开 / 跟踪的 session。旧配置与旧 API 请求缺少新字段时使用安全默认值。
- **R-09 缺号等待** — `gap_policy=wait` 在 watermark 与当前最高 turn 之间存在缺失轮次时，通过 scheduler 软重试延迟处理：释放 claim（不消耗任务/scheduler 尝试次数、不推进 watermark），等待期间不持有会话租约，并持久化等待起点，使 `gap_wait_timeout_sec` 能跨重试/重启生效。缺号补齐后正常合并；超时后走既有 skip 路径并写入 `turn_seq_gap` 审计。`gap_policy=wait` 现为默认值；`gap_policy=skip` 仍可显式选择，保留立即跳过并审计的路径。已保存的配置保持原值。
- **R-05 / R-12 保留策略与到期复核** — 定时 retention 任务读取 `OperationsConfig`：审计日志按 `audit_retention_days` 归档后删除，运行事件日志按 `log_retention_days` 清理（`search_feedback`、`search_event`、`wiki_hint_event`，单事务）；`expiry_review_days` 为即将到期的知识幂等生成 `expiry_review` 复核单。数据保留矩阵见[数据保留](#数据保留)。
- **管理界面** — MVP 配置新增 token 上限、项目/知识域限额 JSON 字段以及会话断路器开关 / 阈值 / 窗口 / 冷却字段及前端校验；监控预算卡片展示 token 与分 scope 用量，质量门卡片展示会话断路器状态。

## SEAN 适合你，如果你

- ✅ 运行着 **多个 Agent 工具或终端**，但每轮会话结束后结论就丢了
- ✅ 想要 **一份按权限隔离的共享记忆**，供 Claude Code、Codex、DeepSeek Harness 等 MCP 客户端共用
- ✅ 需要 **证据**：结论背后的页码、工作表、单元格或片段，而不只是答案
- ✅ 需要 **集中的 ACL、角色、scope 与审计控制**，而不是给每个 Agent 一把宽权限钥匙
- ✅ 希望 Agent 能 **自动发布知识**，但必须有质量门、观察期和熔断兜底
- ✅ 希望 **相关但措辞不同的知识也能被召回**
- ✅ 倾向 **一个自托管的服务 + 嵌入式存储**，而不是一堆外部基础设施

<br/>

## Features

<table>
<tr>
<td align="center" width="33%">
<h3>🔌 MCP 与 HTTP 记忆接口</h3>
Streamable HTTP 端点 `/mcp`、本地 `-stdio` 模式，以及面向普通 HTTP Agent 的 `POST /api/agent/search` / `recall` / `selftest` / `wiki-hint`。M1 已可用 `search_knowledge` 与 `propose_knowledge`；M2 工具已声明，调用返回 `E3001`。
</td>
<td align="center" width="33%">
<h3>📄 带证据的 Docling 导入</h3>
解析 PDF、Office、图片与音频为带页码 / 工作表 / 片段定位信息的分块；每条知识都携带证据引用。
</td>
<td align="center" width="33%">
<h3>🔎 LanceDB 混合检索</h3>
向量与全文得分按可配置权重融合，SNN 激活也可参与排序；ACL 过滤在候选返回前完成。
</td>
</tr>
<tr>
<td align="center">
<h3>🕸️ SNN 激活层</h3>
种子 → 加权传播 → 逐跳衰减 → 阈值 → 融合，热图缓存带 60s TTL。Hebbian 共现学习使用 <code>implicit_cooccur</code> 隐式边（Δ=0.05、封顶 0.9，30 天未共现 ×0.8 衰减）；可选 <code>feedback_cooccur</code> 反馈学习（从采纳/拒绝反馈幂等重算）、人工关联边与同源结构边，并带图健康报告与 A/B 前置检查。支持 <code>trace_enabled</code> 记录传播路径并保留 7 天；可按 scope 配置或关闭回退到纯混合检索。
</td>
<td align="center">
<h3>🧵 每轮结论提炼流水线</h3>
`POST /api/events/turn-concluded` 按 session、turn 与内容哈希幂等；合并窗口先把相邻轮次归一，再经 LLM 或确定性提炼。DSH 宿主插件（<code>integrations/dsh-turn-hook</code>）可自动提交每个完成的轮次。
</td>
<td align="center">
<h3>🛡️ 自动质量门</h3>
检查必填字段、归属、证据真实性链、置信度、敏感信息、高风险主题与有效期。证据必须可验证：引用内部 chunk/来源文档（Docling 分块）或 turn digest，自述/篡改证据只进复核；不确定的候选生成复核工单；自动发布失败会触发熔断与会话断路器。
</td>
</tr>
<tr>
<td align="center">
<h3>📚 Git 化 LLM-Wiki</h3>
正式知识以版本化节点存放在 bare Git 仓库；历史与当前内容是一等能力（可通过 API 与管理端 UI 回滚）。Wiki-M 支持 Create/Update/Link/Correct/Conflict/Expire/Merge 七类 Patch、草稿/人工接管、乐观锁与影响面分析。
</td>
<td align="center">
<h3>⏳ 观察期与生命周期</h3>
`provisional → observed → active`，观察期满由定时任务晋升；质量门会检查过期；纠错保留版本历史。
</td>
<td align="center">
<h3>🔐 身份、ACL 与审计</h3>
Argon2id 哈希的 API Key（明文只显示一次）、Casbin 角色和 scopes、ACL 策略、动态 `role_binding` 运行时、HttpOnly 管理会话、服务端预过滤与只追加审计。
</td>
</tr>
<tr>
<td align="center">
<h3>🖥️ 内嵌管理控制台</h3>
无需构建、无外部 CDN：流式全宽布局与 12 列运行监控仪表盘（服务/模型提供方状态条、KPI、知识与队列、SNN、熔断、预算、治理概览、采纳/噪声反馈、AUC 使用率与 Wiki-Hint、traces、审计），加上模型配置与存储配置卡片、资料导入、API Key、权限策略、知识、带版本历史的 LLM-Wiki 内容浏览、复核与 Agent 接入指南，全部由 Go 二进制直接托管。
</td>
<td align="center">
<h3>🔁 调度、对账与指标</h3>
持久化任务（指数退避重试、陈旧 running 恢复）、生命周期与流程状态机、定时检索索引对账、Prometheus `/metrics`。
</td>
<td align="center">
<h3>📦 单二进制、本地优先</h3>
HTTP、MCP、管理 UI 与后台任务同在一个 Go 二进制；SQLite 与快照文件开箱即用，PostgreSQL 可选；Worker 只监听本地环回地址。
</td>
</tr>
</table>

<br/>

## SEAN 解决的问题

| 没有 SEAN                                                                                                         | 有 SEAN                                                                                                           |
| ---------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| ❌ 每个新 Agent 会话都从零开始；过去的结论只留在旧聊天里。                                                        | ✅ 每轮结论被提炼、过质量门并沉淀为共享、可版本化的知识。                                                           |
| ❌ 资料和决策散落各处；关键词搜索找不到换了说法的内容。                                                           | ✅ Docling 分块进入向量 + 全文混合检索，一次 MCP 调用即可取回。                                                      |
| ❌ 答案只指向整篇文档，而不是支撑它的页码或单元格。                                                               | ✅ 证据定位信息随知识一起保存；没有证据的候选只能停留在 provisional。                                                |
| ❌ 共用一把宽权限凭据，每个 Agent 都能看到所有东西。                                                               | ✅ API Key 绑定角色、scopes 与 ACL 策略；过滤在结果返回前于服务端完成。                                              |
| ❌ 自动发布把低质量内容塞进 Wiki，还无法撤销。                                                                     | ✅ 质量门、复核工单、观察期、熔断与发布失败回滚给发布加上刹车。                                                          |
| ❌ 「是谁改了这条？」只能翻日志或猜。                                                                              | ✅ 管理操作、Key 变更、复核、发布和 MCP 调用都留下只追加的审计记录。                                                 |
| ❌ 检索索引和正式 Wiki 会漂移；导入失败还可能留下半截索引。                                                        | ✅ 导入任务保证原子性，调度器重试失败任务，周期对账发现索引漂移。                                                     |

<br/>

## 为什么 SEAN 特别

|                                     |                                                                                                              |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| **共享知识，而非共享会话。**        | SEAN 保存提炼后的结论与证据，不保存原始 Agent 对话。检索由 Agent 主动发起，不会自动注入 Prompt。 |
| **没有证据就只能停留在 provisional。** | 候选缺少引用或原文摘录会被质量门拒绝；证据是知识记录的一部分，不是可选附加项。 |
| **权限在检索前生效。**              | API Key → 角色 + scopes → ACL 策略 → 服务端过滤；向量检索永远看不到调用者权限范围之外的资源。 |
| **自动发布，但有刹车。**            | 默认路径由 Agent 驱动发布，但质量门、人工复核工单、观察期、熔断与发布失败回滚都在这条路径里。 |
| **先观察，再转正。**                | 通过的知识可先进入观察期，由定时任务晋升；有效期在发布前检查。 |
| **关联与相似度并行。**              | 混合检索融合向量与 BM25 得分，并可选启用加权知识图上的 SNN 激活；按 scope 配置、留 trace，行为可检查。 |
| **一份记忆，多种 Agent 工具。**      | MCP Streamable HTTP / stdio，加 HTTP 事件与导入接口，共用同一套身份、ACL 与审计模型。 |
| **可版本化。**                      | LLM-Wiki 本身是 Git 仓库：每次发布即一次提交；每条知识有版本链（可通过 API 与管理端 UI 回滚）。 |
| **单二进制运维。**                  | Go 二进制内嵌 HTTP API、MCP Server、管理控制台、调度器与状态机。SQLite 开箱即用，PostgreSQL 可选。 |
| **内置可观测性。**                  | Prometheus `/metrics`、管理台实时监控、持久化激活 trace、审计时间线、就绪详情和 schema 版本跟踪。 |

<br/>

## Architecture

```
                    ┌────────────────────────────────────────────────────────────┐
                    │                  sean  (single Go binary)                  │
                    │                                                            │
                    │  ┌──────────────┐  ┌──────────────┐  ┌──────────────────┐  │
                    │  │  HTTP API    │  │  MCP server  │  │  Admin console   │  │
                    │  │  /api/*      │  │  /mcp, stdio │  │  /admin/ (embed) │  │
                    │  └──────┬───────┘  └──────┬───────┘  └────────┬─────────┘  │
                    │         └──────────────┬──┴───────────────┬──┘            │
                    │                ┌───────▼────────┐                        │
                    │                │  identity/ACL  │  API key · Casbin     │
                    │                │  + audit       │  scopes · ACL policy  │
                    │                └───────┬────────┘                        │
                    │  ┌────────────┐ ┌──────▼─────┐ ┌───────────┐ ┌──────────┐ │
                    │  │ retrieval  │ │ distillation│ │ quality   │ │ LLM-Wiki │ │
                    │  │ + SNN      │ │ + merge     │ │ gate +    │ │ versions │ │
                    │  │ activation │ │ window      │ │ circuit   │ │ rollback │ │
                    │  └─────┬──────┘ └──────┬──────┘ └─────┬─────┘ └────┬─────┘ │
                    │  ┌─────▼──────┐ ┌──────▼─────┐ ┌───────▼──────┐ ┌──▼─────┐ │
                    │  │ scheduler  │ │ lifecycle  │ │ reconcile    │ │ monitor│ │
                    │  │ retry/queue│ │ state      │ │ index check  │ │ metrics│ │
                    │  └────────────┘ └────────────┘ └──────────────┘ └────────┘ │
                    └───────────────▲──────────────────────────────┬─────────────┘
                                    │ HTTP                          │
                                    │ 127.0.0.1:8765                │ SQLite / PostgreSQL
                    ┌───────────────┴──────────────┐               │ bare Git (LLM-Wiki)
                    │         python worker        │               ▼
                    │  Docling → chunks + locators │  ┌───────────────────────────┐
                    │  LanceDB → vector + fulltext │  │ data dir                  │
                    └──────────────────────────────┘  │ evidence · wiki · lancedb │
                                                      │ snapshots · audit         │
                                                      └───────────────────────────┘
```

端口分配：

| 组件                     | 端口  | 协议                                              |
| ------------------------ | ----- | ------------------------------------------------- |
| `sean`         | 8000  | HTTP API · MCP `/mcp` · 管理控制台      |
| Python Worker            | 8765  | HTTP 环回（内部）                                 |
| PostgreSQL（可选）        | 5432  | PostgreSQL 协议                                   |

### 子系统

<table>
<tr>
<td width="50%">

**HTTP + MCP 网关** — net/http 路由，提供管理、Agent HTTP（`/api/agent/*`）与 MCP 接口；`/mcp` Streamable HTTP 端点；本地客户端使用 stdio。

</td>
<td width="50%">

**身份与权限** — API Key（Argon2id）、Casbin RBAC、scopes、ACL 策略、HttpOnly 管理会话与审计事件。

</td>
</tr>
<tr>
<td>

**资料导入** — multipart 上传或 URL 导入、Docling 解析、分块、证据定位与原子化索引发布。

</td>
<td>

**混合检索** — LanceDB 向量 + 全文检索与得分融合、可选 SNN 激活，以及服务端 ACL 预过滤。

</td>
</tr>
<tr>
<td>

**SNN 激活** — 加权有向图、种子注入、衰减/阈值传播、按 scope 配置、自强化保护、trace 持久化、反馈/人工/结构边供给与图健康检查，以及三层缓存（内存 + DB 邻接表 + 快照）。

</td>
<td>

**提炼与质量门** — 事件幂等、每会话静默水位、合并窗口、每日 LLM 提炼配额与确定性回退、质量检查、复核工单、熔断与发布失败回滚。

</td>
</tr>
<tr>
<td>

**LLM-Wiki 与生命周期** — bare Git 的发布 / 读取 / 日志（可通过 API / 管理端 UI 回滚）；`provisional → observed → active` 生命周期、观察期晋升与知识版本。

</td>
<td>

**调度、生命周期与对账** — 持久化重试执行器、生命周期与流程状态机、陈旧 running 恢复、检索索引对账与晋升任务。

</td>
</tr>
<tr>
<td>

**管理控制台** — 内嵌 HTML/CSS/JS，流式全宽布局：12 列运行监控仪表盘（服务/模型提供方状态条、KPI、分布、SNN、熔断、预算、治理概览、traces、审计），模型配置与存储配置卡片，资料导入、API Key、ACL、知识、LLM-Wiki 浏览、复核与 Agent 接入指南。

</td>
<td>

**可观测性** — Prometheus `/metrics`、`/health` 与 `/ready`、监控聚合 API（含 AUC 使用率与 Wiki-Hint 指标）、激活 trace、只追加审计与 schema 版本；`cmd/sean-eval` 离线评测与实验报告工具。

</td>
</tr>
</table>

<br/>

## SEAN 不是什么

|                                |                                                                                             |
| ------------------------------ | ------------------------------------------------------------------------------------------- |
| **不是聊天记录归档。**          | SEAN 保存的是提炼后的知识与证据，不保存原始 Agent 会话，也不做会话回放。 |
| **不是 Agent 框架。**           | 它不规定 Agent 怎么思考，只在任意 MCP 客户端周围提供记忆、检索、权限、发布与审计。 |
| **不是静态 RAG Demo。**         | 每条知识都有来源、归属、ACL、证据、置信度、版本、生命周期与版本历史。 |
| **还不是工作流套件。**          | FDE 工程分析与五条交付工作流、代码索引、`search_code`、`analyze_change_impact` 都属于 M2。 |
| **不是自动 Prompt 注入器。**    | Agent 需要时主动检索；不会悄悄往上下文里塞历史。 |
| **不是分布式集群。**            | M1 是一个应用容器 + 嵌入式存储 + 本地 Python Worker。 |
| **还不是代码智能工具。**        | M1 没有代码索引与影响分析；对应的 MCP 工具固定返回 `E3001`。 |

<br/>

## Quickstart

开源、自托管、无需账号。

### 本地运行

前置条件：**Go 1.27.3+**、**Python 3.10+**（推荐 3.11；Docling 会拉取 PyTorch/OpenCV，请预留磁盘与时间）、PATH 中有 **git**；若不想用嵌入式数据库，可选 PostgreSQL。SQLite 无需额外配置。

```powershell
git clone https://github.com/Jarcem/S.E.A.N..git
cd S.E.A.N

# 1) Python Worker 依赖（Docling + LanceDB）
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt

# 2) 构建 Go 二进制
go build -trimpath -ldflags "-s -w" -o sean.exe ./cmd/sean

# 3) 用独立数据目录运行
.\.venv\Scripts\Activate.ps1
$env:SEAN_DATA_DIR = "D:\sean-data"
.\sean.exe
```

> Bash 对应写法：`source .venv/bin/activate`，`go build ... -o sean ./cmd/sean`，然后 `SEAN_DATA_DIR=./data ./sean`。

服务默认监听 `:8000`。在默认的 `SEARCH_BACKEND=lancedb` 下，它会自动启动位于 `127.0.0.1:8765` 的 Python Worker；当 `SEAN_WORKER_MODE=external` 时只对已有 Worker 做健康检查。

首次启动会创建 `<SEAN_DATA_DIR>/bootstrap_admin_key.txt`（仅属主可读）以及数据存储：

```text
data/
├─ sean.db              SQLite 元数据、知识、审计、调度
├─ lancedb/             向量 + 全文索引
├─ wiki/                bare Git LLM-Wiki
├─ sources/            原始资料与分块
└─ bootstrap_admin_key.txt
```

打开 <http://127.0.0.1:8000/admin/>，用 bootstrap 管理 Key 登录，即进入实时运行监控。首次启动可能下载 Docling 模型；观察监控或 `/ready`，等待 Worker 健康。

### 在 Windows 上后台运行

`scripts/start-sean.ps1` 会设置运行环境、隐藏启动 `sean.exe`、写入 `data/sean.pid` 并等待 `/ready`；`scripts/stop-sean.ps1` 停止服务及其内嵌 Worker。`start-sean.cmd` / `stop-sean.cmd` 可直接双击。

```powershell
.\scripts\start-sean.ps1
# 或
.\scripts\start-sean.cmd
```

如果你是在 Agent 会话里启动 SEAN，请用下面的方式脱离当前进程树，这样退出 Agent 后服务仍会运行：

```powershell
$script = (Resolve-Path .\scripts\start-sean.ps1).Path
Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{ CommandLine = 'powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $script + '"' }
```

需要登录 Windows 后自动启动，可把 `scripts\start-sean.cmd` 的快捷方式放进启动文件夹（`shell:startup`）。

### Docker

```bash
docker compose up --build
```

该命令把 Go 二进制与 Python Worker 构建到同一个镜像，暴露 `8000` 端口，并挂载 `./data` 与 `./cache`。Worker 只在容器内部环回监听。

### 最初五分钟

1. **Admin → ACL 策略**：为接下来要用的项目和知识域创建 ACL 策略。
2. **Admin → API Key**：创建角色为 `rd-agent` 的 Agent Key，绑定该 ACL 策略，勾选 `search`、`read`、`propose` 等 scopes（也可以 `*`）。明文 Key 只显示一次，请立即保存；不要给 Agent 使用 bootstrap 管理 Key。
3. **Admin → 资料导入**：上传文件或登记 URL，等待导入任务到达 `ready`。
4. **连接 Agent**（见下文 MCP 接入）。
5. **使用共享记忆**：调用 `search_knowledge`，通过 `propose_knowledge` 或 `POST /api/events/turn-concluded` 提交内容，然后在 **知识**、**复核** 与 **运行监控** 中跟踪。

一条从结论到复用的完整链路：

```text
POST /api/events/turn-concluded
  → 提炼（LLM 或确定性回退）
  → 自动质量门
  → provisional / observed → active
  → LLM-Wiki 提交 + 检索索引更新
  → 另一个 Agent 调用 search_knowledge 并复用
```

## 管理控制台

打开 `http://localhost:8000/admin/`，用 bootstrap 管理 Key 登录。控制台是一个内嵌单页应用，采用**流式全宽布局**：左侧导航保持 sticky，主区域充分利用可视范围。

标签页：**运行监控**、**Agent 接入**、**资料导入**、**知识**、**LLM-Wiki**、**复核**、**API Key**、**权限策略**、**配置**、**审计**。

### 运行监控

监控页是 12 列仪表盘，每 15 秒自动刷新：

- **服务状态条** — 运行状态、数据库 / 检索引擎、Schema 版本、Worker 健康、运行时长、版本、当前 Embedding / LLM 提供方，以及 GitHub Release 更新检查结果（发现新版本时显示提示与 Release 链接）。
- **关键指标** — MCP 检索 / 提案调用与错误、HTTP 请求、知识数、待复核、观察期、导入任务、调度队列、API Key。
- **知识与队列** — 知识按状态 / 知识域 / 项目分布；导入任务与调度任务状态。
- **SNN 激活层** — 全局 α、最大跳数、阈值、边权归一化、图节点 / 边数与自强化保护。
- **质量门与预算** — 熔断器状态、按 session 的自动发布断路器状态（打开 / 跟踪的 session 与阈值）、每日 LLM 提炼次数 / token 使用情况及已配置的项目 / 知识域限额。
- **治理概览** — LLM-Wiki 节点数、待复核、观察期到期、API Key 状态、今日剩余提炼次数。
- **检索采纳与噪声** — 近 30 天反馈覆盖率、采纳率、激活浮出项噪声率、明确拒绝率与任务结果分布；卡片内附口径说明。
- **AUC 使用率与 Wiki-Hint** — 近 30 天 `search_task_coverage`、`search_calls_per_turn`、`feedback_coverage_rate`、`session_id_coverage`，以及 `wiki_hint_turn_coverage`、`hint_exposure_count`、`hint_to_search_rate`、`hint_to_adoption_rate`、`knowledge_utilization_rate`；空分母显示 `—`，并标注 hint 不等于检索、归因为近似。
- **索引对账、激活 traces、近期审计** — 最近对账时间、trace 元数据（路径 / 耗时 / 权重版本）与审计时间线。

宽屏下卡片按 12 列网格铺排；低于 1220px 回退为两列，低于 1020px 回退为单列。

### 检索采纳反馈

每次 `search_knowledge` 都会返回 `search_id`，并在每个结果项上标记 `activation_only`。任务结束后，Agent 通过 MCP 工具 `search_feedback` 或 `POST /api/search/feedback` 提交 `task_outcome` 及逐项 `adopted` / `rejected` / `unused` 判定。监控页的 **检索采纳与噪声** 卡片展示最近 30 个 UTC 日的：

- **反馈覆盖率** = 有反馈的检索数 / 总检索数
- **采纳率** = adopted / 已反馈检索的返回项总数
- **明确拒绝率** = rejected / 返回项总数
- **噪声率** = 激活浮出项中未采纳（rejected + unused）/ 激活浮出项；没有激活浮出项时显示 `—`
- **任务结果** = success / partial / failed / unknown，按检索去重计数

`adopted` 表示 Agent 明确使用了该条知识；`rejected` 表示明确判断为错误或不相关；`unused` 表示返回但未使用。反馈 items 中未列出的返回项默认按 `unused` 记；对同一 search 重新提交会整体替换上次判定。未提交反馈的检索不计入采纳率/噪声率分母（但仍计入总检索数，用于反馈覆盖率）。这些是自选的观察性样本，不是随机 A/B 对照。

### 配置卡片

- **模型配置** — Embedding / LLM 的 API Base、Key、模型与向量维度。持久化在 `model_config`；Key 只写不回显（仅显示掩码）；修改后需重启生效（Embedding 模型 / 维度变更还需重建索引）。
- **存储配置** — 业务数据库后端（SQLite / PostgreSQL）、SQLite 路径、PostgreSQL DSN、检索引擎（LanceDB / Embedded）与 LanceDB 路径。持久化在 `<SEAN_DATA_DIR>/storage_config.json`，在打开数据库前读取；修改后需重启生效。**切换数据库后端不会自动迁移已有数据**；切换检索引擎或 LanceDB 路径后需重建索引。
- **MVP / 激活配置** — 权重、阈值、窗口、每日提炼次数、全部 LLM 调用 token 上限、每日 LLM 调用次数上限、可选的项目 / 知识域提炼次数与 token 上限、LLM 响应缓存 TTL（`llm_cache_ttl_seconds`）、按 session 的自动发布断路器（开关、坏事件阈值、窗口、冷却）与 SNN 参数；保存后即时生效并记版本与审计。
- **知识治理（R-03）** — 去重阈值、冲突相似度、低置信度参数、LLM 冲突裁决及其最低置信度、过期复核天数。
- **蒸馏一致性（R-09）** — 缺号策略（默认 `wait`，以软重试等待回补；`skip` 可显式选择以立即跳过并审计）、等待超时、每 session 租约分钟数、蒸馏最大重试次数。
- **归属重规划（Taxonomy）** — LLM 重规划开关与最低置信度、是否允许新项目/新知识域、人工锁定、SNN 关联性开关与权重（`snn_relatedness_weight` 默认 0.37）。
- **可观测与运维（R-12）** — 备份间隔/保留、运行事件日志保留（`log_retention_days`）、审计保留（`audit_retention_days`）、告警评估间隔与 webhook；执行备份、激活权重导入导出。完整矩阵见[数据保留](#数据保留)。
- **Wiki 维护计划（Wiki-M）** — 维护间隔、合并窗口、风险策略与计划/草稿区。
- **SNN-V 学习与图谱** — 反馈学习配置通过 `GET/POST /api/config/activation-feedback` 持久化（默认关闭）；图健康与 A/B 前置检查见 `GET /api/admin/activation/graph-health`；人工关联边见知识 `links` API。
- **SNN 反馈学习（V3）** — 管理端表单编辑启用、窗口天数、初始权重/上限、正负向参数、最少/最多 adopted 与同会话去重天数；保存写审计，下一次激活维护生效。
- **在线 A/B 实验（SNN-V4）** — 管理端表单编辑实验 ID、启用、on 臂比例、分桶盐、作用域（全局/project/knowledge_domain）、起止时间；保存写入 `/api/config/experiment`，报告见 `GET /api/admin/experiments/report`。
- **更新检查（GitHub Release）** — 管理端表单编辑启用、检查间隔（分钟）、Release API URL 与只写 token；保存后写入 settings 并审计，启用时立即触发一次后台检查；结果展示在监控页服务状态卡片与 `monitor.update`。
- **动态角色绑定** — API Key 标签页列出/新增/删除 `role_binding`（选择 Key、角色、ACL 域或全局）；即时生效并吊销相关会话，写审计。
- **证据与模式** — 提案证据通过 chunk / 来源文档 / turn digest 验证并写入 `verification` 链字段；原始来源文件可删除而分块与证据链仍可验证。多页 Docling 文档按页生成知识并自动建立结构边；Wiki-M 生成/审阅/回滚见上表 API。

<br/>

## Attach agents (MCP)

### 1. 创建 Agent 专用 API Key

在管理台打开 **API Key**，创建一个 Key：

- 角色选择 `rd-agent`（不要使用 bootstrap `admin` Key）；
- 选择一个匹配 Agent 可读数据范围的 ACL 策略；
- 勾选 `search`、`read`、`propose` 等 scopes，或选 `*` 依赖角色默认权限。

明文 Key 只会出现一次。同样的步骤也可在管理台 **Agent 接入** 页面查看。

### A. Streamable HTTP（推荐）

端点：`http://<host>:8000/mcp`，客户端需携带：

```text
Authorization: Bearer <AGENT_KEY>
Accept: application/json, text/event-stream
```

Claude Code CLI：

```bash
claude mcp add --transport http sean http://127.0.0.1:8000/mcp \
  --header "Authorization: Bearer <AGENT_KEY>"
```

项目级 `.mcp.json`：

```json
{
  "mcpServers": {
    "sean": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      }
    }
  }
}
```

### B. stdio（本地子进程）

MCP 客户端拉起 `sean.exe -stdio`，通过 stdio 交换 JSON-RPC。该模式不开放 HTTP 监听；它与主线服务共享同一份数据目录和业务库。如果 HTTP 服务已运行，使用 `SEAN_WORKER_MODE=external` 复用它的 Worker。

```json
{
  "mcpServers": {
    "sean": {
      "command": "D:\\path\\to\\sean.exe",
      "args": ["-stdio"],
      "env": {
        "SEAN_API_KEY": "<AGENT_KEY>",
        "SEAN_DATA_DIR": "D:\\sean-data",
        "SEAN_CACHE_DIR": "D:\\sean-cache",
        "SEAN_PYTHONPATH": "D:\\path\\to\\S.E.A.N\\python",
        "SEAN_WORKER_MODE": "external"
      }
    }
  }
}
```

### C. DeepSeek Harness（DSH）

可以用一个配置型 DSH bundle 通过 `@deepseek-ai/dsh-mcp-client` 挂载 SEAN：

```yaml
- id: sean-mcp
  name: '@deepseek-ai/dsh-mcp-client'
  config:
    serverName: sean
    transport: streamable-http
    url: http://127.0.0.1:8000/mcp
    headers:
      Authorization: Bearer <AGENT_KEY>
    failOnStartupError: true
```

在 DSH 中，工具会以 `mcp__sean__search_knowledge` 与 `mcp__sean__propose_knowledge` 的形式出现。

#### 自动按会话捕获

要实现“每轮结束自动入库”，安装 [`integrations/dsh-turn-hook/`](integrations/dsh-turn-hook/README.md) 里的 DSH 宿主插件。它监听 `turn/end`，把每个**已完成**轮次自动 POST 到 `POST /api/events/turn-concluded`，无需 Agent 自己调用 `propose_knowledge`。

```yaml
- id: sean-turn-hook
  name: '@local/sean-turn-hook'
  config:
    endpoint: http://127.0.0.1:8000
    projectId: general
    knowledgeDomain: general
    apiKeyEnv: SEAN_AGENT_KEY
```

Agent Key（角色 `rd-agent`、`propose` scope + ACL）在运行时从环境变量 `SEAN_AGENT_KEY` 读取，绝不写进 patch。

### D. 普通 HTTP Agent（AUC-3）

只支持 HTTP 的 Agent 可直接调用与 MCP 同语义的端点（Bearer 鉴权；`search` scope + ACL）：

```bash
curl -X POST "http://127.0.0.1:8000/api/agent/search" \
  -H "Authorization: Bearer <AGENT_KEY>" \
  -H "X-SEAN-Session-Id: sess-001" \
  -H "Content-Type: application/json" \
  -d '{"query":"导入失败后如何恢复？","project_id":"project-alpha","knowledge_domain":"rd-notes","top_k":5}'

# 用返回的 search_id 提交反馈
curl -X POST "http://127.0.0.1:8000/api/search/feedback" \
  -H "Authorization: Bearer <AGENT_KEY>" -H "Content-Type: application/json" \
  -d '{"search_id":"<search_id>","task_outcome":"success","items":[{"knowledge_id":"<kid>","verdict":"adopted"}]}'

# 只读自检（不写检索/反馈事件，不泄露 Key）
curl -X POST "http://127.0.0.1:8000/api/agent/selftest" -H "Authorization: Bearer <AGENT_KEY>"
```

`POST /api/agent/search` 返回与 `search_knowledge` 相同的 `search_id` / `results` / `activation_only`；`POST /api/agent/recall` 是显式 opt-in 的预取（不自动注入）；`POST /api/agent/wiki-hint` 只返回 ACL 过滤后的不可引用 Wiki 概要提示（默认开启、可关闭，不写入 `search_event`，不计入 `search_task_coverage`）；`POST /api/agent/turn` 供 hook 上报 turn 作为 Wiki-Hint 覆盖分母。跨平台规则文件、DSH turn-start Wiki-Hint / turn 上报 / turn-end 反馈提醒 hook、HTTP 客户端与 `check_contract.sh` 见 [`integrations/agent-adapters/`](integrations/agent-adapters/README.md)；契约唯一来源为 [`SEAN_AGENT_USAGE.md`](SEAN_AGENT_USAGE.md) 与 `GET /api/agent/guide`。

### MCP 工具

| 工具                    | 状态   | 用途                                                                                     |
| ----------------------- | ------ | ---------------------------------------------------------------------------------------- |
| `search_knowledge`      | ✅ M1   | 通过混合检索 + 可选 SNN 扩散激活搜索授权范围内的共享记忆。                                |
| `propose_knowledge`     | ✅ M1   | 提交结构化知识候选；服务端执行质量门与复核流程。                                          |
| `search_feedback`       | ✅ M1   | 对 `search_knowledge` 返回的条目提交 adopted / rejected / unused 判定。                       |
| `search_code`           | ⚪ M2   | 代码检索；M1 中延迟提供，返回 `E3001`。                                         |
| `analyze_change_impact` | ⚪ M2   | 工程变更影响分析；M1 中延迟提供，返回 `E3001`。                                  |

四个核心工具仍是 `search_knowledge`、`propose_knowledge`、`search_code`、`analyze_change_impact`；`search_feedback` 是用于采纳率/噪声率统计的额外反馈通道。

`propose_knowledge` 的证据要求已升级：至少一条证据必须能追溯到内部存储的 chunk / 来源文档（Docling 导入分块；原始文件删除后仍可验证）或 `session:<sid>#turn-N` 的 turn digest，可附 `chunk_id`、`source_document_id`、`page_no`。仅 `ref_path` + `quote` 的外部自述证据仍会保存，但只进入 `provisional` 人工复核，不会自动发布。`search_knowledge` / HTTP 检索支持可选 `hint_id`（来自 Wiki-Hint）做精确提示归因；不传不影响检索。`session_id` 缺失时 R-11 防护会 fail-safe 为仅返回 active 知识并在响应中标记 `self_reinforcement=degraded`。

### 每轮结论事件 HTTP 入口

只说普通 HTTP 的 Agent 也可以直接提交每轮结论（Bearer 鉴权，需要 `propose` scope + ACL）：

```bash
curl -X POST "http://127.0.0.1:8000/api/events/turn-concluded" \
  -H "Authorization: Bearer <AGENT_KEY>" \
  -H "Content-Type: application/json" \
  -d '{
    "session_id": "sess-001",
    "turn_seq": 3,
    "conclusion_digest": "导入去重应使用 source + content hash",
    "content": "失败的导入不得发布不完整的索引条目。",
    "project_id": "project-alpha",
    "knowledge_domain": "rd-notes"
  }'
```

请求按 `session_id + turn_seq + content_hash` 幂等，返回 `202 Accepted` 与 `event_id`。某个 `session_id` 首次被接受后即绑定到提交者 Key 的 ACL；其他 ACL 复用同一 `session_id` 会返回 `409`，请使用不同的 `session_id`。提炼、质量门、发布与索引随后异步执行；可在管理台跟踪。

<br/>

## HTTP API

管理端接口（`/api/admin/*`、复核、审计、配置写入等）需要管理员会话 Cookie（`manage` 权限）。Agent 接口接受 `Authorization: Bearer <AGENT_KEY>`，并按 Casbin 角色 / scopes + ACL 预过滤。

| 方法 | 路径 | 说明 |
| ------ | ---- | ---- |
| GET | `/health` | 存活检查 |
| GET | `/ready` | 就绪检查：生命周期、数据库、检索后端与 schema 版本；未就绪返回 503 |
| GET | `/metrics` | Prometheus 指标 |
| POST | `/api/admin/session` | 管理员登录；设置 HttpOnly 会话 Cookie |
| DELETE | `/api/admin/session` | 管理员登出 |
| GET | `/api/admin/me` | 当前管理员会话 |
| GET | `/api/admin/api-keys` | 列出 API Key（仅元数据） |
| POST | `/api/admin/api-keys` | 创建 API Key；明文只返回一次 |
| POST | `/api/admin/api-keys/{id}/revoke` | 吊销 Key 及其会话 |
| PATCH | `/api/admin/api-keys/{id}` | 修改 Key 的角色、ACL 或 scopes（管理员） |
| GET | `/api/admin/role-bindings` | 列出动态角色绑定（`subject`、`role`、`acl_policy_id`） |
| POST | `/api/admin/role-bindings` | 创建 / 更新动态角色绑定（管理员；即时生效并吊销相关会话） |
| DELETE | `/api/admin/role-bindings/{id}` | 删除动态角色绑定 |
| GET | `/api/admin/acl-policies` | 列出 ACL 策略 |
| POST | `/api/admin/acl-policies` | 创建 ACL 策略 |
| GET | `/api/sources` | 列出资料 |
| POST | `/api/sources/import` | 上传文件（`multipart files`）或登记 `source_url` |
| GET | `/api/sources/imports/{id}` | 导入任务状态 |
| POST | `/api/sources/{id}/reindex` | 重新入队导入 / 索引 |
| GET | `/api/knowledge` | 列出调用者可见的知识 |
| GET | `/api/knowledge/{id}` | 知识详情，含分块与证据 |
| POST | `/api/knowledge` | 提交知识候选 |
| POST | `/api/knowledge/{id}` | 纠错知识（管理员；生成新版本） |
| GET | `/api/config/mvp` | 由 seed 生成的 MVP 参数：权重、阈值、窗口、配额 |
| POST | `/api/config/mvp` | 更新 MVP 参数（管理员；版本递增并审计） |
| GET | `/api/config/activation` | 查询指定 scope 的激活配置 |
| POST | `/api/config/activation` | 更新指定 scope 的激活配置 |
| GET | `/api/config/activation-feedback` | SNN-V3 反馈→Hebbian 学习配置（默认关闭） |
| POST | `/api/config/activation-feedback` | 更新反馈学习配置（管理员；校验并审计） |
| GET | `/api/config/experiment` | SNN-V4 在线 A/B 实验配置 |
| POST | `/api/config/experiment` | 更新在线实验配置（管理员；校验并审计） |
| GET | `/api/config/update-check` | 更新检查配置（enabled / interval_minutes / release_api_url；token 只写不回显） |
| POST | `/api/config/update-check` | 更新检查配置（管理员；校验、审计，启用后触发后台检查） |
| GET | `/api/config/models` | 已保存的模型提供方配置（Key 掩码；生效值 vs 待重启值） |
| POST | `/api/config/models` | 更新 Embedding / LLM 提供方配置（管理员；需重启） |
| GET | `/api/config/storage` | 已保存的存储配置：数据库后端、路径、检索引擎（DSN 掩码） |
| POST | `/api/config/storage` | 更新存储配置（管理员；需重启；不自动迁移数据） |
| GET | `/api/audit` | 只追加审计日志 |
| GET | `/api/review/tickets` | 人工复核工单 |
| POST | `/api/review/tickets/{id}/approve` | 通过复核工单 |
| POST | `/api/review/tickets/{id}/reject` | 拒绝复核工单 |
| GET | `/api/activation/traces` | 最近 SNN 激活 trace |
| GET/POST | `/api/admin/activation/graph-health` | SNN-V2 图健康、边/度数统计与 A/B 前置检查 |
| POST/GET | `/api/admin/knowledge/{id}/links` | 添加 / 列出人工关联边（同 ACL；管理员发布权限） |
| DELETE | `/api/admin/knowledge/{id}/links/{target}` | 移除人工关联边 |
| GET | `/api/admin/monitor` | 聚合运行监控总览（含 `usage`、`distill_budget`、`update` 更新检查状态） |
| GET | `/api/admin/experiments/report` | SNN-V4 在线实验 A/B 报告（`experiment_id`、`days`） |
| GET | `/api/admin/wiki` | 列出当前 LLM-Wiki 节点（元数据与摘要） |
| GET | `/api/admin/wiki/{id}` | LLM-Wiki 节点详情：当前或历史正文（`?commit=`）、版本历史、关联知识/证据 |
| GET/POST | `/api/admin/wiki/impact` | Wiki-M 影响面分析（显式边、同源文档、同域版本、冲突/工单、Wiki 内链/反链） |
| POST | `/api/admin/wiki/patches/generate` | 生成指定 / 自动选型的 Wiki-M Patch（Create/Update/Link/Correct/Conflict/Expire/Merge） |
| GET | `/api/admin/wiki/drafts` | 列出 Wiki 草稿 / Patch（可按状态过滤） |
| GET | `/api/admin/wiki/drafts/{id}` | 查看草稿 / Patch 详情、证据、前后版本与状态 |
| POST | `/api/admin/wiki/drafts/{id}/apply` | 应用草稿（支持全部 Patch 类型） |
| POST | `/api/admin/wiki/drafts/{id}/approve` | 人工通过并应用草稿 |
| POST | `/api/admin/wiki/drafts/{id}/reject` | 拒绝草稿 |
| POST | `/api/admin/wiki/drafts/{id}/rollback` | 回滚已发布 Patch（恢复 Wiki 与知识版本） |
| POST | `/api/admin/wiki/patches/{id}/rollback` | 同上（按 Patch ID） |
| POST | `/api/events/turn-concluded` | 每轮结论事件入口 |
| GET | `/api/agent/guide` | SEAN Agent Usage Contract v1 与接入说明 |
| POST | `/api/agent/search` | HTTP 检索（与 MCP `search_knowledge` 同语义；支持 `hint_id` / `contract_version` / session 头；限流 120 次/分钟/IP） |
| POST | `/api/agent/recall` | 可选 opt-in 预取（等价一次检索，不自动注入；限流 120 次/分钟/IP） |
| POST | `/api/agent/selftest` | 只读能力自检（不写事件、不泄露 Key） |
| POST | `/api/agent/wiki-hint` | Wiki-Hint 不可引用概要提示（不写 `search_event`；限流 240 次/分钟/IP） |
| POST | `/api/agent/turn` | 平台 hook 上报 turn（Wiki-Hint 覆盖分母，幂等） |
| POST | `/api/search/feedback` | 对 `search_id` 提交 `search_feedback` 判定（Bearer；search scope） |
| POST | `/mcp` | Streamable HTTP MCP 端点 |
| GET | `/admin/` | 内嵌管理控制台 |

错误格式：`{"error":{"code":"E...","message":"..."}}`。常见错误码：`E4001` 参数校验失败、`E4011` 未认证、`E4031` 无权限、`E4041` 未找到、`E4091` 冲突、`E4291` 限流、`E3001` M2 能力未启用、`E5001` 内部错误、`E5031` 未就绪 / 不可用。

<br/>

## 配置

配置从环境变量读取；`.env.example` 列出了常用项。

### `sean`

| 环境变量 | 默认值 | 说明 |
| -------- | ------- | ------ |
| `SEAN_ADDR` | `:8000` | HTTP 监听地址 |
| `SEAN_DATA_DIR` | `data` | 原始文件、SQLite DB、LanceDB、LLM-Wiki、bootstrap Key 的数据目录 |
| `SEAN_CACHE_DIR` | `<data>/cache` | 缓存根目录；会传给 Worker 作为 Hugging Face、Torch、pip、uv 缓存 |
| `SEAN_LOG_LEVEL` | `info` | 日志级别 |
| `DB_BACKEND` | `sqlite` | 业务库后端：`sqlite` 或 `postgres` |
| `SQLITE_PATH` | `<data>/sean.db` | SQLite 数据库文件 |
| `POSTGRES_DSN` | — | PostgreSQL DSN；`DB_BACKEND=postgres` 时必填 |
| `SEARCH_BACKEND` | `lancedb` | `lancedb` 是生产路径；`embedded` 是开发用进程内回退 |
| `SEAN_WORKER_MODE` | `embedded` | `embedded` 启动 Python Worker；`external` 仅做健康检查 |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | Worker host:port |
| `SEAN_PYTHON` | `python` | 用于启动 Worker 的 Python 可执行文件 |
| `SEAN_PYTHONPATH` | `python` | 包含 `sean_worker` 包的目录 |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB 存储目录 |
| `EMBEDDING_DIM` | `64` | 向量维度；必须与 Embedding 模型匹配 |
| `EMBEDDING_API_BASE` / `_KEY` / `EMBEDDING_MODEL` | — / — / `sean-hash-64` | OpenAI 兼容 Embedding；API Base 为空时回退到开发用哈希嵌入 |
| `LLM_API_BASE` / `LLM_API_KEY` / `LLM_MODEL` | — | OpenAI 兼容对话模型，用于提炼；未配置时使用确定性提取 |
| `LLM_SESSION_ID` | 自动生成 | 可选的进程级 `x-opencode-session` 默认值；蒸馏调用会用 `sean-<session_id>` 覆盖 |
| `SEAN_ACTIVATION_MAINTENANCE_INTERVAL` | `1h` | Hebbian 学习 / 衰减 / trace 清理维护任务的间隔 |
| `SEAN_RETENTION_INTERVAL` | `24h` | 保留清理任务间隔（审计归档/删除与运行事件日志清理） |
| `SEAN_EXPIRE_INTERVAL` | `1h` | 到期任务间隔（生成到期复核单，并将已过 `valid_to` 的条目转为 `expired`） |
| `MVP_CONFIG_SEED` | 随机 | 兼容旧配置保留；v1.0.0 起首次初始化使用固定默认值，不再依赖该 seed |
| `SEAN_BOOTSTRAP_KEY` | 自动生成 | 可选的固定初始管理员 Key；否则写入 `bootstrap_admin_key.txt` |
| `SEAN_SCHEDULER_MAX_ATTEMPTS` | `5` | 每个定时任务的最大尝试次数 |
| `SEAN_SCHEDULER_BASE_BACKOFF` | `1s` | 首次重试退避 |
| `SEAN_SCHEDULER_MAX_BACKOFF` | `1m` | 重试退避上限 |
| `SEAN_SCHEDULER_SCAN_INTERVAL` | `1s` | 队列扫描间隔 |
| `SEAN_SCHEDULER_STALE_RUNNING_AFTER` | `30s` | `running` 超过此时间的任务将被重新入队 |

Embedding 与 LLM 提供方设置也可在管理控制台（**配置 → 模型配置**）编辑，并持久化到 `model_config` 设置；下次启动时它会覆盖这些环境变量。API Key 只写不回显：控制台保存后只显示掩码提示。

**OpenCode Go 对话入口**：LLM API Base 应设为 `https://opencode.ai/inference/go/openai/v1`。OpenCode Go 要求对话请求携带 `x-opencode-session` 请求头，SEAN 会自动发送稳定的会话标识（蒸馏使用 SEAN 的 session，其余使用进程级 ID，可用 `LLM_SESSION_ID` 覆盖默认值），并带自己的 `User-Agent`。通用入口 `https://opencode.ai/inference/openai/v1` 按 OpenCode 余额计费，余额为空时返回 402。Go 的 Embedding 模型使用同一个 Go base URL，不需要该请求头。

存储方式（`DB_BACKEND`、`SQLITE_PATH`、`POSTGRES_DSN`、`SEARCH_BACKEND`、`LANCEDB_PATH`）可在 **配置 → 存储配置** 中编辑，持久化到 `<SEAN_DATA_DIR>/storage_config.json`（在打开数据库前读取），下次启动时覆盖这些环境变量。存储配置修改后需重启生效；**切换数据库后端不会自动迁移已有数据**；切换检索引擎或 LanceDB 路径后需重建检索索引。PostgreSQL DSN 只写不回显。

### 数据保留

定时 `retention` 任务（`SEAN_RETENTION_INTERVAL`，默认 `24h`）是唯一的按时间清理入口。它读取持久化的运维配置（`/api/config/operations`，管理台 **配置 → 可观测与运维**）；到期复核单读取治理配置中的 `expiry_review_days`。

| 数据 | 表 | 默认 | 规则 / 配置 |
| ---- | -- | ---- | ----------- |
| 审计日志 | `audit_log` | 90 天 | 超过 `audit_retention_days` 的行先归档到 `<SEAN_DATA_DIR>/audit-archive/audit-<UTC 时间戳>.ndjson`，再删除。 |
| 运行事件日志 | `search_event`、`search_feedback`、`wiki_hint_event` | 30 天 | 超过 `log_retention_days` 的行删除；先删 `search_feedback` 再删其父 `search_event`，父检索过期时其反馈一并清理。 |
| 激活 trace | `activation_trace` | 固定 7 天 | 写入 trace 时机会式清理，并由激活维护任务清理；不受 `log_retention_days` 控制。 |
| 轮次结论 | `turn_conclusion` | 保留 | 摘要/元数据保留；原始内容在蒸馏成功后清空（`ClearTurnConclusionContent`），不按时间删除。 |
| 知识谱系 | `knowledge`、`knowledge_version`、`knowledge_chunk`、`evidence`、Wiki 历史 | 直到显式删除 | 保留清理不会删除知识谱系；仅显式 `DeleteKnowledge`（管理端删除）会移除条目及派生数据。 |
| 决策单 | `decision_ticket` | 直到知识被删除 | 到期任务为 `valid_to` 落在 `expiry_review_days`（默认 7；`0` 关闭）内的 active/provisional 条目各生成一张 open 的 `expiry_review` 复核单；已有 open 工单的条目不重复生成。超过 `valid_to` 的条目转为 `expired`。 |
| 备份 | `<SEAN_DATA_DIR>/backups` | `backup_keep` 份快照 | `backup_interval_hours` / `backup_keep` 由备份任务与清理逻辑负责；保留清理不会触碰备份文件。 |

### Python Worker

Go 服务在 embedded 模式下启动 `python -m sean_worker`，并传入 `SEAN_DATA_DIR`、`SEAN_WORKER_ADDR`、`EMBEDDING_DIM` 和缓存目录。Worker 读取：

| 环境变量 | 默认值 | 说明 |
| -------- | ------- | ------ |
| `SEAN_DATA_DIR` | `data` | 共享数据目录（也是证据文件目录） |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | FastAPI Worker 监听地址 |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB 目录 |
| `EMBEDDING_DIM` | `64` | 向量维度（须与 Go 侧一致） |

`SEARCH_BACKEND=embedded` 保留纯 Go 的哈希 / BM25 路径，仅用于离线开发。生产使用 Docling/LanceDB Worker。

<br/>

## 开发

```powershell
go test ./...
go vet ./...
gofmt -l cmd internal                 # 应无输出

.\.venv\Scripts\python.exe python\tests\smoke_test.py
.\.venv\Scripts\python.exe -m pytest python\tests -q
```

CI 运行 Go 格式化、`go vet`、`go test`；Python Worker 的 smoke job 通过测试用的 fake 模块，无需安装重型 Docling/PyTorch。构建镜像：`docker build -t sean .`。

SNN-V 离线评测与 Agent 契约自检：

```bash
go run ./cmd/sean-eval run -base-url http://127.0.0.1:8000 \
  -evalset data/eval/snn-v/evalset.jsonl -out data/eval/snn-v/run-001
go run ./cmd/sean-eval review-report \
  -reviews data/eval/snn-v/reviews/review.jsonl -out data/eval/snn-v/run-001
SEAN_AGENT_KEY=<AGENT_KEY> integrations/agent-adapters/check_contract.sh http://127.0.0.1:8000
```

`sean-eval` 只调用 `POST /api/agent/search` 并写本地评测产物，不会提交反馈或修改知识。真实 R-07 评测集、人工 `error_citation_rate` 复核、≥2 周在线随机 A/B 及 AUC 两周实验数据不在仓库内，需由试点环境提供。

<br/>

## FAQ

**SEAN 会保存我的原始聊天记录吗？**
不会。它保存提炼后的结论、知识候选和原始资料证据，不保存原始 Agent 对话，也不做回放。

**它和向量数据库有什么不同？**
向量数据库返回分块；SEAN 在检索之外，还提供身份、ACL 预过滤、证据、质量门、生命周期、版本化发布与审计。

**什么内容会被自动发布？**
候选必须通过自动质量门（字段、归属、可验证证据链、置信度、敏感信息、高风险主题、有效期）。根据观察期设置，它可能先成为 `observed`，之后晋升为 `active`；不确定的内容会进入复核工单。自动发布失败可能触发全局熔断；同一 session 反复出现冲突 / 重复命中会触发该 session 的自动发布断路器（蒸馏、`propose_knowledge` 与观察期晋升在有 session 时均适用），使后续本应发布的候选保持 `provisional` 转人工复核。

`propose_knowledge` 不会为候选补造证据：服务端会验证调用方证据是否命中内部 chunk/来源文档或 turn digest，仅自述或伪造的证据会停留在 `provisional` 并进入复核。调用方自报的 `confidence` 会被限制在服务端发布阈值以内，且不能绕过证据验证。

**没有 LLM 或 Embedding 提供方会怎样？**
提炼回退到确定性提取，Embedding 回退到开发用哈希嵌入。这样测试和本地演示仍可运行；要获得语义质量，请配置 `LLM_API_BASE` / `EMBEDDING_API_BASE`。

**「每日提炼次数」监控的是什么？**
它监控 UTC 自然日内的 LLM 提炼额度：已用、上限（默认 160，可在「配置」调整）与剩余。只有实际发起 LLM 提炼调用才占用额度；额度用完后回退为本地确定性提取。未配置 LLM 时该计数保持为 0。

**提炼什么时候触发、多久一次？**
提炼不是定时批量跑，而是事件驱动：每次 `POST /api/events/turn-concluded`（或 DSH 的 `turn/end` 钩子）会立即入队一个 distillation 任务，调度器每秒扫描执行。同一 session 相邻轮次在 `merge_window_seconds`（默认 600s）内可合并提炼。`propose_knowledge` 不经过提炼，直接进入质量门。

**支持哪些数据库？**
默认 SQLite，可选 PostgreSQL，二者共用同一套可移植 schema。`SEARCH_BACKEND=lancedb` 是 M1 生产路径；`embedded` 只是开发回退。

**多个 Agent 能共享同一份记忆吗？**
可以，这正是目的。为每个 Agent 实例分配独立 API Key，并只授予所需最小角色、scopes 与 ACL 策略。所有 Key 共享同一份服务端知识库与审计记录。

**为什么 `search_code` 和 `analyze_change_impact` 返回 `E3001`？**
它们是 M2 能力。M1 只交付通用记忆闭环；代码索引与工程分析在下一阶段补齐。

<br/>

## 目录结构

```text
S.E.A.N/
├─ cmd/sean/                 入口：HTTP、MCP、stdio、Worker 生命周期
├─ cmd/sean-eval/            SNN-V 离线评测与人工复核报告 CLI
├─ internal/
│  ├─ api/                   HTTP 路由、MCP 端点、监控、指标
│  ├─ auth/                  API Key、Argon2id、Casbin 角色/scopes、会话
│  ├─ store/                 可移植 schema + SQLite / PostgreSQL 持久化
│  ├─ service/               检索、提炼、质量门、Wiki、对账
│  ├─ activation/            SNN 传播核心
│  ├─ wiki/                  Git 化 LLM-Wiki 节点存储
│  ├─ scheduler/             持久化任务调度器 + 流程状态机
│  ├─ lifecycle/             服务生命周期状态机
│  ├─ bridge/, backend/      Python Worker 客户端与后端适配器
│  ├─ embedding/, llm/       OpenAI 兼容 Embedding 与对话提供方
│  ├─ worker/                Python Worker 进程管理
│  ├─ search/, ingest/       内嵌开发回退与本地解析器
│  ├─ snneval/               SNN-V 评测指标、bootstrap 与报告
│  └─ web/                   内嵌管理控制台（HTML / CSS / JS）
├─ python/
│  ├─ sean_worker/           Docling + LanceDB Worker
│  └─ tests/                 Worker smoke/unit 测试与 fake Docling
├─ scripts/                  脱离进程的启停脚本 + Windows D 盘开发辅助脚本（环境、PostgreSQL）
├─ integrations/
│  ├─ dsh-turn-hook/         DSH 宿主插件：自动提交每轮结论到 /api/events/turn-concluded
│  └─ agent-adapters/        跨平台规则文件、Wiki-Hint/反馈 hook、HTTP 客户端与契约自检
├─ .github/workflows/ci.yml  Go + Python Worker CI
├─ .github/workflows/pg-ci.yml  PostgreSQL 集成 CI
├─ .env.example
├─ docker-compose.yml
├─ Dockerfile
├─ Makefile
├─ requirements.txt
├─ CHANGELOG.md
├─ RELEASE_NOTES_v1.0.0.md
├─ README.md
└─ README.zh-CN.md
```

<br/>

## Roadmap

- ✅ **v1.0.0 Focus Pack** — R-03 知识治理、R-09 会话一致性、R-12 可观测与运维（告警、备份、审计归档、权重导入导出、PG CI 与迁移）、Wiki-M 周期维护、Taxonomy Replan 与 SNN 关联性；参考部署参数固化为默认值（[CHANGELOG](CHANGELOG.md)）
- ✅ **M1.0 服务基座** — API Key 认证、Argon2id、Casbin 角色/scopes、ACL 策略、管理员会话、只追加审计、生命周期与流程状态机、持久化调度器（重试/退避、陈旧 running 恢复）
- ✅ **M1.1 带证据的资料导入与检索** — Docling 解析（PDF / Office / 图片 / 音频）、页码 / 工作表 / 片段定位、分块；LanceDB 向量 + 全文混合检索；`search_knowledge`
- ✅ **M1.2 提炼与质量门** — `POST /api/events/turn-concluded`、幂等事件、每会话水位、合并窗口、LLM 提炼与每日配额 + 确定性回退、七类质量检查、复核工单、熔断与发布失败回滚；DSH 会话结束钩子实现自动按会话捕获
- ✅ **M1.3 知识生命周期** — `provisional → observed → active`、观察期晋升、有效期、版本与纠错、Git 化 LLM-Wiki 的发布 / 日志（可通过 API / 管理端 UI 回滚）、检索索引对账
- ✅ **M1.4 SNN 激活层** — 加权图、带衰减与阈值的种子传播、按 scope 配置、可关闭回退、自强化保护、trace 持久化（路径/耗时/权重版本、7 天留存）、60s 热缓存 TTL、Hebbian 共现学习与 30 天衰减、权重快照版本化、内存缓存 + DB 邻接表 + 快照
- ✅ **M1.5 Web 管理控制台** — 流式全宽布局；12 列运行监控仪表盘（含 LLM-Wiki 与模型提供方指标）；模型配置与存储配置卡片；资料导入、API Key、ACL、知识、LLM-Wiki 浏览、复核、审计与 Agent 接入指南
- ✅ **运维加固** — Prometheus `/metrics`、Docker / Compose、CI、schema 版本化及旧 SQLite 迁移
- ⚪ **M2** — 轻量代码索引、`search_code`、`analyze_change_impact`、工程变更分析；FDE 五条工作流（研发工程分析、交付准备、实施执行、售后处置、复盘分析）
- ⚪ **M3+** — 企业通讯连接、Ontology、聊天归档 / 复盘、AGI 客服岗位分身、SSO、复杂代码图谱、GNN 与 Reverie 循环激活
- ⚪ **试点验证（G0–G4）** — 真实试点资料与评测集、内部模型网关、跨 Agent 复用证据与业务 Owner 确认

**已知边界**

- `search_code` 与 `analyze_change_impact` 延迟到 M2，M1 返回 `E3001`。
- 自动质量门偏保守：必填字段、归属、证据真实性链、置信度、敏感信息模式、高风险主题与有效期。提案必须至少有一条可验证证据链（内部 chunk/来源文档或 turn digest）；仅自述/篡改/跨 ACL 证据保持 `provisional`。完整领域例外清单与自动回滚启发式仍在扩展。
- v1.0.0 的告警通道为 webhook + 审计（不含邮件/短信）；应用日志文件轮转由部署方式配置。
- Wiki 回滚已有库、API 与 UI 入口。冲突检测、低置信度降权、检索时过期过滤、语义去重、按会话单飞/缺号回补均已实现（R-03 / R-09）。SNN 关联性打分已实现，v1.0.2 起默认开启（`snn_relatedness_weight` 默认 0.37；已有保存配置保持原值），待真实数据验证。
- 已实现 Hebbian 共现学习（`implicit_cooccur`，封顶 0.9，30 天衰减）、反馈学习（`feedback_cooccur`，默认关闭、从当前反馈幂等重算）、人工关联边与多页导入的 `structure` 结构边（相邻页 0.6，单页/嵌入式维持原单条知识行为）。Wiki 互链、Ontology 等其余显式边来源仍属后续。
- SNN-V 评测工具、在线 A/B 报告与 AUC 使用率/Wiki-Hint 指标已实现；`hint_id` 精确归因已补（无精确链时回退同 session 30 分钟近似）。真实 R-07 评测集、人工错误引用复核、≥2 周随机 A/B、AUC 两周实验与目标值尚未运行/验证；SNN relatedness 权重默认 0.37，仍待真实标注数据验证。
- LLM 提炼与语义 Embedding 是可选能力；确定性提取与哈希嵌入只是开发回退。
- PostgreSQL 共用同一套可移植 schema（含 `BLOB → BYTEA` 方言改写），已有 PG CI 与集成测试（`POSTGRES_DSN`）；`sean-migrate` 可将现有 SQLite 数据迁移到 PostgreSQL。
- 真实试点评测（G1）、跨 Agent 复用验收（G4）与生产模型网关需要业务数据与凭据，不在本仓库内。
- v1.0.0 是软件版本，不等于阶段门通过：G0–G4 未通过、SNN-V 未验证、尚无真实试点数据。R-08 已统一 LLM 预算记账（蒸馏、冲突裁决、Wiki-M、taxonomy；失败/重试按用量或估算计入、缓存命中不计 provider token），并支持每日调用上限与项目/知识域 token 上限；会话断路器覆盖蒸馏、`propose_knowledge` 与观察期晋升（有 session 时）。预算计数在多实例部署下非严格原子。R-09 默认缺号策略为 `wait`，`skip` 仍可显式选择。R-11 在未传 `session_id` 时 fail-safe 仅返回 active 知识并标记 `degraded`。Wiki-M 已支持七类 Patch（Create/Update/Link/Correct/Conflict/Expire/Merge）、影响面分析、乐观锁与回滚；完整 run 级 API/Web 运维视图仍为简化实现。动态 `role_binding` 已接入运行时；HTTP `propose_knowledge` 仍只写入 Key 自身 ACL。R-05/R-12 的备份恢复演练与 PostgreSQL 端到端实测仍暂缓。

<br/>

## Contributing

欢迎提 Issue 和 PR。本仓库只包含工程代码、测试、运行时配置和开发进度记录；技术设计、需求简报、架构图和设计与实现映射保存在本仓库之外，不得提交或推送到这里。请让设计副本留在 PR 之外，并在提交前运行上面的 Go 与 Python 检查。

<br/>

## License

SEAN 以 **GNU Affero General Public License v3.0（AGPL-3.0）** 发布。[LICENSE](LICENSE) 为完整的 AGPL-3.0 协议正文，商业授权说明见 [COMMERCIAL.md](COMMERCIAL.md)。

```text
SPDX-License-Identifier: AGPL-3.0-or-later
```

| 使用方式                                                                                     | 许可                                              |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------- |
| 个人学习、研究、内部评估、开源集成                                                            | ✅ AGPL-3.0 下免费                                |
| 商业模式中开源你的修改（包括以网络服务形式提供）                                               | ✅ AGPL-3.0 下免费                                |
| 闭源集成、专有分发，或作为服务托管而不开源对应源码                                             | 💼 需单独的商用授权                               |

**AGPL 的关键义务**：如果你修改了软件并通过网络向用户提供服务，必须按 AGPL 提供对应源码。纯内部使用且不暴露网络服务，通常仍按 GPL 家族的边界处理。

**商业授权**：联系 `leo@leosindustry.com`；说明见 [COMMERCIAL.md](COMMERCIAL.md)。

**第三方组件**：Docling、LanceDB、FastAPI、uvicorn、Casbin、pgx、modernc.org/sqlite 等保留各自许可证，不由本项目的 AGPL 覆盖。分发二进制时请保留其版权与许可声明。

Copyright &copy; 2026 Jarcem

<br/>

---

<p align="center">
  <sub>让知识活过产生它的那一轮对话。</sub>
</p>
