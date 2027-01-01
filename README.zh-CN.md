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
  <a href="https://github.com/Jarcem/SEAN"><strong>GitHub</strong></a>
</p>

<p align="center"><strong>v1.6.0</strong> · <a href="CHANGELOG.md">更新日志</a> · <a href="https://github.com/Jarcem/SEAN/releases/tag/v1.6.0">发布说明与下载</a></p>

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
3. **越用越准** —— 采纳 / 拒绝反馈进入度量，SNN 联想召回、周期 Wiki 维护与归类重规划保持记忆新鲜。

v1.6.0 在**可治理、可度量、可持续维护的记忆生命周期**之上，新增面向 Antigravity 与 Muse Code 的可选本地 **Agent 适配器**：

`每轮结论 → 提炼 → 质量门 → 冲突 / 去重 / 过期治理 → 发布 → 检索（SNN 联想）→ 采纳反馈 → 周期维护 / 归类重规划 → 再次复用`

**SEAN 不做什么**：不是聊天机器人，不是文档管理 / 原始会话回放；不自动注入原始会话、知识正文或可引用证据（Wiki-Hint 窄例外仅注入不可引用的 Wiki 概要提示，默认开启、可关闭），不越权检索，不替代业务系统。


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

### 2027-01-02 · v1.6.0：Antigravity 与 Muse Code Agent 适配器（手动启停）（v1.6.0）

- **Agent 适配器** — 新增可选的本地兼容适配器服务（`integrations/client-adapters/`），支持 Google Antigravity 与 Meta Muse Code。Antigravity 过滤 `Stop` 并从 JSONL transcript 提取最终回复（`transcript_full.jsonl` 兜底 + 短轮询）；Muse 原样转发 `Stop` payload。两者都调用现有 `sean_turn_hook.py` 采集器与 `POST /api/events/turn-concluded`，SEAN 核心、`/mcp`、数据库 schema（保持 v6）与采集器均未改动。适配器**默认不启动**，SEAN 启动/重启不会自动拉起；管理员在侧边栏 **Agent 适配器** 页面（顶部紧凑状态栏与按钮）或管理端 API（`GET /api/admin/adapters`、`POST /api/admin/adapters/{name}/start|stop`，`system/*` maintain，写审计，仅回环监听）手动启停。客户端 hook 调用本地适配器时不携带 Key；适配器持有 Agent 平台用 `rd-agent` Key（目标 ACL + 至少 `propose`）。平台管理员（bootstrap/admin）Key、Agent 平台 `rd-agent` Key 与适配器转发 Key（同一 `rd-agent` 类型）在界面与文档中明确区分。DSH 插件包未改动（`sean-turn-hook-1.2.0.tgz` 保留在 v1.2.0）。
- **文档与配方** — 新增 [Antigravity / Gemini CLI / Muse Code 接入](docs/integrations/antigravity-gemini-muse-mcp.zh-CN.md)（中/英）配方，含 MCP/hook 配置、Key 说明与未实测版本提示；README、`SEAN_AGENT_USAGE.md`、适配器 README、`.env.example`、Dockerfile 与 CHANGELOG 同步更新；修正 Gemini CLI 文档（`type: "http"` + `url`、`httpUrl` deprecated、hook 环境默认继承、folder trust/scope 注意事项）。
- **验证** — 适配器 18 个测试、采集器 28 个测试、Go manager/API/Web/config 测试与全量 Go 测试通过；覆盖合成 payload 与真实采集器 + 本地 mock SEAN 的 E2E。**本次发布未对真实 Antigravity / Muse Code / Gemini CLI 客户端做实测**；宣称已实测前请在安装版本上验证。

### 2027-01-01 · v1.5.0：运行监控累计计数器落库与手动重置（v1.5.0）

- **累计计数器落库** — 运行监控的 5 个累计计数器（MCP 检索调用、MCP 提案调用、MCP 检索错误、MCP 提案错误与 HTTP 请求）同步写入新增的 `metric_counter` 表（`schema_migrations` 升至 v6，纯新增），启动时恢复，服务重启不再归零；写失败保留内存值并每 5 秒重试，优雅退出 / 自重启前 flush；`/metrics` 中同源的 5 个无 label `_total` 跨重启保留。
- **手动重置** — 新增 `POST /api/admin/monitor/reset`（admin + `system/*` maintain），只清零这 5 个累计计数器并写入含重置前值的 `monitor_counter_reset` 审计，返回 `{ok, reset_at, counters}`；`GET /api/admin/monitor` 新增 `metrics_reset_at`。运行监控的「关键指标」卡新增「重置累计」按钮与确认层。reset 不清空质量门窗口 / 不解除熔断、不删除历史；重置后的刷新请求会让 HTTP 请求计数从 0 重新累计。
- **质量门窗口落库** — 最近 20 次自动发布质量门结果持久化到 `settings.gate_circuit_state`，启动时恢复并按当前阈值重算 `open`。升级后计数器与质量门窗口从空 / 0 开始，无历史回填。DSH 插件包仍为 1.2.0；Linux/Windows 目标为交叉编译与静态校验，macOS arm64/amd64 已完成原生冒烟。

### 2026-12-31 · v1.4.0：存储膨胀治理与管理台布局改版（v1.4.0）

- **存储膨胀治理** — 周期任务改为每类一条固定行并带租约/心跳，`scheduler_run` 保留有界运行历史；`knowledge_index_state` 驱动脏集增量对账；LanceDB 写入改用 `merge_insert`，新增单飞 `/maintain` 与 `/stats`；备份改为 gzip（`.db.gz`）并按份数/总量裁剪、恢复前校验；Embedding 模型/维度变更进入 fail-closed 的重建状态机；`sean maintenance` 新增 `db vacuum`、`db prune-jobs`、`backup restore`、`legacy` 与 `index rebuild`；补齐存储指标、告警、WebUI 与 PostgreSQL 索引状态修复。`schema_migrations` 升至 v5（纯新增）。
- **管理台布局改版** — 运行监控首屏收拢 12 个 KPI、8 个质量环、6 个系统环与 7 个系统数字，指标定义、原始计数与明细表下沉到「资产与队列 / 治理与实验 / 调度与审计」分组（最近运行默认显示 6 条，可展开全部）。配置页在保持 13 个配置组、121 个字段不变的前提下改为 5 个 Tab，支持语义分组、卡片级搜索、未保存标记与离开守卫，并用 `sessionStorage` 记住当前 Tab。两页均支持到 390 px 的响应式布局与基础键盘/ARIA 无障碍；Embedding 全局横幅改为紧凑两行。仅界面改版：不新增依赖、构建步骤，不改变 API、权限或审计。
- **升级与兼容** — 首次 v5 启动前停止旧实例（旧二进制会重新产生重复周期链）；旧 `.db` 备份与既有运维配置继续有效；Embedding 模型/维度变更后需执行 `sean maintenance index rebuild --reembed`；LanceDB 是派生索引、可重建（C1/C2 仍不做）；DSH turn-hook 插件包仍为 1.2.0，保留在 v1.2.0 Release。Linux/Windows 目标为交叉编译与静态校验，macOS arm64/amd64 已完成原生冒烟。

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
无需构建、无外部 CDN：流式全宽布局与监控优先的仪表盘（服务状态条、12 个 KPI、8 个质量环、6 个系统环、存储/质量门/预算卡片，以及资产与队列、治理与实验、调度与审计明细分组），加上 5 个 Tab 的配置工作区（13 个配置组、121 个字段；支持卡片搜索与未保存守卫）、资料导入、API Key、权限策略、知识、带版本历史的 LLM-Wiki 内容浏览、复核、Agent 接入指南与 Agent 适配器，全部由 Go 二进制直接托管。
</td>
<td align="center">
<h3>🔁 调度、对账与指标</h3>
持久化任务（周期任务单例、租约心跳、指数退避重试）、逐次运行历史、生命周期与流程状态机、脏集增量索引对账、LanceDB 周期维护、Prometheus `/metrics`。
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

**管理控制台** — 内嵌 HTML/CSS/JS，流式全宽布局：监控优先的仪表盘（服务状态条、12 个 KPI、8 个质量环、6 个系统环、存储与质量门卡片，以及资产与队列、治理与实验、调度与审计明细分组，含最近运行、traces 与审计），5 个 Tab 的配置工作区（13 个配置组、121 个字段；搜索与未保存守卫），资料导入、API Key、ACL、知识、LLM-Wiki 浏览、复核、Agent 接入指南与 Agent 适配器。

</td>
<td>

**可观测性** — Prometheus `/metrics`（含调度、备份、LanceDB、索引与 embedding 存储指标）、`/health` 与 `/ready`、监控聚合 API（含 AUC 使用率与 Wiki-Hint 指标）、激活 trace、只追加审计与 schema 版本；`cmd/sean-eval` 离线评测与实验报告工具。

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
git clone https://github.com/Jarcem/SEAN.git
cd SEAN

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

标签页：**运行监控**、**Agent 接入**、**Agent 适配器**、**资料导入**、**知识**、**LLM-Wiki**、**复核**、**API Key**、**权限策略**、**配置**、**审计**。

### Agent 适配器（Antigravity / Muse Code）

侧边栏的 **Agent 适配器** 入口用于手动启停 Google Antigravity 与 Meta Muse Code 使用的可选本地兼容适配器。两个适配器**默认关闭**：SEAN 启动或自动重启时不会拉起；SEAN 关闭或自动重启时会停止正在运行的适配器。页面展示状态、监听地址、PID、健康检查、最后错误与转发 Key 是否已配置；启停需要管理员具备 `system/*` `maintain`，会写入 `adapter_start`/`adapter_stop` 审计，并可填入一次性 Agent 平台用 `rd-agent` Key（不持久化、不写日志、不返回；也可通过 `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY` 配置）。该输入框需要的是 **Agent 平台** `rd-agent` Key（与 MCP 使用的同类 Key；绑定目标 ACL 且至少含 `propose`），**不是**平台 bootstrap/管理员 Key，详见 [Key 类型与发放对象](#attach-agents-mcp)。适配器经现有 `sean_turn_hook.py` 采集器转发到 `POST /api/events/turn-concluded`，客户端 MCP 仍直连 `/mcp`。详见 [Antigravity / Gemini CLI / Muse Code 接入](docs/integrations/antigravity-gemini-muse-mcp.zh-CN.md) 与 [Agent 适配器 README](integrations/client-adapters/README.md)。

### 运行监控

监控页每 15 秒自动刷新，围绕首屏组织信息。

- **服务状态条** — 运行状态（页面头 pill 同步显示，并在检索暂停时追加「检索暂停」、存储需关注时追加「存储需关注」）、数据库 / 检索后端、Worker 健康、Schema 版本、运行时长、版本与 Embedding 状态徽标，并附带存储告警、GitHub Release 更新检查结果（发现新版本时显示版本与 Release 链接，检查失败时显示错误）及 Worker / 状态说明。当 Embedding 状态不是 `ok` 时，页面顶部显示全局横幅，监控页隐藏服务状态条，避免同一状态重复展示。
- **12 个 KPI** — MCP 检索调用、MCP 提案调用、MCP 错误合计、知识总数、待复核、观察期、导入任务、调度队列、API Key、HTTP 请求、LLM-Wiki 节点、今日剩余提炼。每张卡包含大数字、文字状态标记（颜色不是唯一信息）与一行补充；定义、公式与分母放在 ⓘ tooltip 中。
- **8 个质量环** — 采纳率、噪声率、反馈覆盖率、明确拒绝率、检索覆盖率、提示→检索、提示→采纳、知识利用率。每个环显示比率及其分子 / 分母；空分母显示 `—`；tooltip 列出公式、方向（越高 / 越低越好）与统计窗口。
- **系统与存储 ｜ 质量门与预算** — 两张并排卡片，各含 3 个迷你环与 4 / 3 个统计格。**系统与存储**：备份份数 / 保留上限、Embedding 基线、索引健康（dirty / stale），以及 SQLite（含 WAL / 空闲页）、LanceDB（版本 / fragments / 体积）、备份总量、调度队列（pending / running / 终态行），并附存储告警、最近维护 / 对账与「最近运行」跳转。**质量门与预算**：质量门失败率、每日提炼、每日 Token，以及熔断阈值、会话自动发布断路器（打开 / 跟踪）、今日剩余提炼；完整预算 / 限额明细收在脚注旁的折叠块中。
- **资产与队列** — 知识按状态 / 知识域 / 项目各用一条堆叠条 + 图例展示；导入任务状态；按任务类型以 5 列小格展示调度 pending 链（超过 1 条会高亮）。
- **治理与实验** — 近 30 天检索采纳与噪声、按 `activation_enabled` 的 on/off 分组、任务结果与人工错误引用复核表单；AUC 使用率与 Wiki-Hint 指标；SNN 激活层参数与图谱摘要；索引对账。指标定义收在 tooltip 或折叠块中。
- **调度与审计** — 全宽的 `scheduler_run` 最近运行表（最新在前；默认显示最近 6 条，「显示全部 N 条」展开其余，最多 100 条）、最近激活 traces（紧凑行）与审计时间线。

**累计计数器落库与重置** — 5 个累计计数器（MCP 检索调用、MCP 提案调用、MCP 检索错误、MCP 提案错误与 HTTP 请求）同步写入 `metric_counter` 表（schema v6），启动时恢复，服务重启不再归零；质量门失败率窗口（最近 20 次自动发布质量门结果）同样持久化在 `settings.gate_circuit_state` 并在启动时恢复。关键指标卡中的「重置累计」按钮（admin + `system/*` maintain）经确认后只清零这 5 个计数器，写入含重置前值的 `monitor_counter_reset` 审计，并在监控接口暴露 `metrics_reset_at`；不会清空质量门窗口、不会解除已熔断的熔断器，也不删除知识、检索、反馈、审计或调度历史。重置后的刷新请求会让 HTTP 请求计数从 0 重新累计。

ⓘ 按钮在悬停或键盘聚焦时显示说明，`Esc` 或滚动关闭。自动刷新会保留滚动位置、`<details>` 展开状态、当前 tooltip 焦点与错误引用复核表单草稿。布局在 1181 / 1024 / 901 / 721 / 560 px 断点自适应：KPI 从 6 列降为 4/3/2 列，环形指标从 8 列降为 4/2 列；390 px 下无横向溢出。

**Embedding 状态横幅**：当 `embedding_status` 不是 `ok` 时，所有管理端页面顶部显示紧凑两行的全局横幅（高约 60–70 px），展示当前 / 索引模型与维度、重建进度、最近错误与建议操作；横幅读取 `GET /api/admin/system-status`，因此所有管理员角色都能看到；状态同时用文字与颜色表达。监控页的「系统与存储」卡片还会显示 Embedding 基线环。

### 检索采纳反馈

每次 `search_knowledge` 都会返回 `search_id`，并在每个结果项上标记 `activation_only`。任务结束后，Agent 通过 MCP 工具 `search_feedback` 或 `POST /api/search/feedback` 提交 `task_outcome` 及逐项 `adopted` / `rejected` / `unused` 判定。**治理与实验**明细分组中的 **检索采纳与噪声** 卡片（连同首屏的质量环）展示最近 30 个 UTC 日的：

- **反馈覆盖率** = 有反馈的检索数 / 总检索数
- **采纳率** = adopted / 已反馈检索的返回项总数
- **明确拒绝率** = rejected / 返回项总数
- **噪声率** = 激活浮出项中未采纳（rejected + unused）/ 激活浮出项；没有激活浮出项时显示 `—`
- **任务结果** = success / partial / failed / unknown，按检索去重计数

`adopted` 表示 Agent 明确使用了该条知识；`rejected` 表示明确判断为错误或不相关；`unused` 表示返回但未使用。反馈 items 中未列出的返回项默认按 `unused` 记；对同一 search 重新提交会整体替换上次判定。未提交反馈的检索不计入采纳率/噪声率分母（但仍计入总检索数，用于反馈覆盖率）。这些是自选的观察性样本，不是随机 A/B 对照。

**权限与审计**：`search_feedback`（MCP）与 `POST /api/search/feedback` 需要 `knowledge/*` 上的独立 `feedback` 动作；预置角色 `rd-agent`、`reviewer`、`web-user` 被授予，`admin` 由通配规则覆盖，`maintenance-bot` 不授予。scopes 可使用 `feedback`、`knowledge:feedback`、`search_feedback` 或 `knowledge:*`。为兼容既有 Key，scopes 含 `search` 或 `knowledge:search` 仍可调用 `search_feedback`（HTTP 与 MCP 均适用，含绑定 ACL 检索），而 `feedback` 不会授予 `search_knowledge`，其它工具行为不变。审计动作保持 `search_feedback`。

**按 `activation_enabled` 分组（SNN A/B）**：`monitor.feedback.by_activation_enabled` 给出 `on`/`off` 两臂的检索数、已反馈检索、返回项、采纳/拒绝/未采纳、采纳率、噪声率、activation-only 曝光率与任务结果分布。在线实验（`GET/POST /api/config/experiment`）开启时由服务端按 `session_id`（无 session 时为 `api_key_id + UTC 日期`）hash 分配实验臂，调用方不能自选；`experiment_id/experiment_arm/assignment_source` 随 `search_event` 落库。

**人工错误引用复核（`error_citation_rate`）**：`POST /api/admin/error-citation/reviews` 记录人工复核（仅 `verdict=adopted` 的返回项；`reviewer` 不能等于反馈提交者；`arm`/`activation_only` 由服务端派生；同一 `search_id+knowledge_id+reviewer` 可更新）。`GET /api/admin/error-citation/reviews` 列出或 `format=jsonl` 导出给离线 `sean-eval review-report`；「检索采纳与噪声」卡展示总体与 on/off 错误引用率，并内置复核表单。口径：同一被复核 adopted 项只要有一条非 `correct` 判定即计为错误；无分母时显示 `—`；样本不足仅作参考，不能用 `rejection_rate` 代替。

### 配置卡片

配置页在保持现有 **13 个配置组、121 个字段** 不变的前提下组织为 **5 个 Tab**。每个配置组仍是独立 `<form>`，拥有自己的保存按钮、校验与错误 / 成功提示；不新增、删减字段，也不合并为一次提交。

| Tab | 配置组 | 字段数 |
| --- | --- | --- |
| 检索与激活 | MVP 参数、激活层参数 | 36 |
| 模型与存储 | 模型配置、存储配置、归档（OSS 预留） | 19 |
| 治理与质量 | 知识治理、LLM 归属重规划、蒸馏一致性 | 19 |
| 反馈与实验 | SNN 反馈学习、在线 A/B 实验 | 18 |
| 运维与计划 | 可观测与运维、Wiki 维护计划、更新检查 | 29 |

- **Tab 与卡片** — Tab 栏吸顶在顶栏下方，并显示各 Tab 的配置组数量；当前 Tab 存在 `sessionStorage` 中，刷新后保持。Tab 可点击切换，也支持 `←`/`→` 与 `Home`/`End`；监控页上的「调整上限」「调整保留」等链接会直接跳到对应 Tab。卡片按 12 列网格排布，组内按语义分组。
- **搜索** — 搜索框（按 `/` 聚焦）在客户端按标题、描述、分组、字段标签、字段代码与提示文本过滤卡片（多个关键词按 AND 组合）。搜索时 Tab 计数显示命中的配置组数；当前 Tab 无命中时自动切到第一个有命中的 Tab；清空查询（`×`、`Esc` 或删空）后恢复全部卡片与计数。无结果显示「没有匹配的配置项」；搜索不会修改字段值或未保存状态。
- **未保存状态** — 修改字段后，卡片标记「未保存」、Tab 出现小圆点、该组保存按钮启用，并显示「N 个配置组未保存 · 查看」浮动按钮，点击跳到第一个未保存组。保存后清除该组 dirty 并恢复「已保存」；「重新读取」在放弃未保存修改前会确认；存在未保存修改时离开配置页会确认，关闭或刷新页面会触发浏览器的未保存提示。
- **字段说明与无障碍** — 字段详细说明、公式与约束放在 ⓘ tooltip 按钮中，悬停或键盘聚焦时显示（`Esc`、点击外部或滚动关闭）；仅少数关键提示保留在行内（`w1 + w2 + w3 ≈ 1`、`默认 7，建议 3–7`、`0 = 不限`）。Tab 使用 `role="tablist"` / `role="tab"` / `role="tabpanel"`，带 `aria-selected`、`aria-controls` 与方向键导航；卡片、开关、输入框与 tooltip 均可键盘操作，保留 `:focus-visible`，并遵循 `prefers-reduced-motion`。布局在 1181 / 1024 / 901 / 721 / 560 px 断点自适应；移动端配置字段降为单列、输入框字号 16 px，390 px 下无横向溢出。
- **纯前端** — 不引入新依赖或构建步骤；在 `style-src 'self'` CSP 下不使用内联样式；保留现有表单 id 与提交 handler；不改变 API、权限、审计或业务逻辑。

各 Tab 内的配置组：

- **MVP / 激活配置** — 权重、阈值、窗口、每日提炼次数、全部 LLM 调用 token 上限、每日 LLM 调用次数上限、可选的项目 / 知识域提炼次数与 token 上限、LLM 响应缓存 TTL（`llm_cache_ttl_seconds`）、`reusable_min_confidence`（可复用性闸门，并作为未配置 Wiki 计划知识域的默认置信度下限；显式 0 表示不设下限）、按 session 的自动发布断路器（开关、坏事件阈值、窗口、冷却）与 SNN 参数；保存后即时生效并记版本与审计。
- **模型配置** — Embedding / LLM 的 API Base、Key、模型与向量维度。持久化在 `model_config`；Key 只写不回显（仅显示掩码）；保存后若与当前生效配置不同，服务会自动无感重启生效（无需手动重启）。Embedding 模型 / 维度变更会先置 `embedding_rebuild_required`，重启后状态为 `rebuild_required` 且检索 fail-closed，需执行 `sean maintenance index rebuild --reembed` 重建（见 [Embedding 模型或维度变更](#embedding-模型或维度变更)）。
- **存储配置** — 业务数据库后端（SQLite / PostgreSQL）、SQLite 路径、PostgreSQL DSN、检索引擎（LanceDB / Embedded）与 LanceDB 路径。持久化在 `<SEAN_DATA_DIR>/storage_config.json`，在打开数据库前读取；保存后服务会自动无感重启生效（无需手动重启）。**切换数据库后端不会自动迁移已有数据**，且新库中不存在旧会话对应 Key 时会话失效需重新登录；切换检索引擎或 LanceDB 路径后需重建索引。LanceDB 是派生索引，不包含在数据库备份中；恢复数据库后同样需要重建索引。
- **归档（OSS 预留）** — 管理端「归档（OSS 预留）」表单编辑 `local`/`oss`、endpoint、bucket、region、prefix、Access Key ID 与只写 Secret；`local` 写本地 `audit-archive`；`oss` 仅保存配置并预留接口，当前版本不发起网络请求、不真实上传；`oss` 模式下审计归档会明确失败且不删除审计行。
- **知识治理（R-03）** — 去重阈值、冲突相似度、低置信度参数、LLM 冲突裁决及其最低置信度、过期复核天数、`authority_rules`（支持 `source_type`/`source_document_id`/`knowledge_domain`/`project_id`/`owner` 匹配）与治理 API；知识提交支持可选 `claim_key`/`claim_value` 结构化事实。
- **归属重规划（Taxonomy）** — LLM 重规划开关与最低置信度、是否允许新项目/新知识域、人工锁定、SNN 关联性开关与权重（`snn_relatedness_weight` 默认 0.37）。
- **蒸馏一致性（R-09）** — 缺号策略（默认 `wait`，以软重试等待回补；`skip` 可显式选择以立即跳过并审计）、等待超时、每 session 租约分钟数、蒸馏最大重试次数。
- **SNN 反馈学习（V3）** — 管理端表单编辑启用、窗口天数、初始权重/上限、正负向参数、最少/最多 adopted 与同会话去重天数；保存写审计，下一次激活维护生效。
- **SNN-V 学习与图谱** — 反馈学习配置通过 `GET/POST /api/config/activation-feedback` 持久化（默认关闭）；图健康与 A/B 前置检查见 `GET /api/admin/activation/graph-health`；人工关联边见知识 `links` API。
- **在线 A/B 实验（SNN-V4）** — 管理端表单编辑实验 ID、启用、on 臂比例、分桶盐、作用域（全局/project/knowledge_domain）、起止时间；保存写入 `/api/config/experiment`，报告见 `GET /api/admin/experiments/report`。
- **可观测与运维（R-12）** — 备份间隔 / 保留份数（`backup_keep`，默认 7，建议 3–7）/ 总大小上限（`backup_max_total_mb`，默认 0 = 不限；范围 0 或 64–102400）、运行事件日志保留（`log_retention_days`）、审计保留（`audit_retention_days`）、告警评估间隔与 webhook、调度任务保留（`scheduler_retention_days`，默认 7，范围 1–365）、逐次运行历史（`scheduler_run_history_enabled` 默认 true、`scheduler_run_retention_days` 默认 7，范围 1–365）、向量维护（`vector_maintenance_interval_hours` 默认 1，范围 1–168；`vector_version_retention_hours` 默认 1，范围 1–720；`vector_maintenance_wait_seconds` 默认 30，范围 5–600）；执行备份、激活权重导入导出。这些值在运行时由系统配置驱动（默认值只是初始值），保存即校验 / 持久化 / 审计，并立即重排 backup / alert / `lance_maintenance` 任务、触发一次备份裁剪。完整矩阵见[数据保留](#数据保留)，指标与告警见[可观测与告警](#可观测与告警)。
- **Wiki 维护计划（Wiki-M）** — 维护间隔、合并窗口、风险策略与计划/草稿区。已保存的知识域计划以其 `risk_policy.min_confidence` 为准；未保存计划的知识域回退到 MVP `reusable_min_confidence`（默认 0.7）。
- **更新检查（GitHub Release）** — 管理端表单编辑启用、检查间隔（分钟）、Release API URL 与只写 token；保存后写入 settings 并审计，启用时立即触发一次后台检查；结果展示在监控页服务状态条（发现新版本或检查失败时）与 `monitor.update`。
- **动态角色绑定** — API Key 标签页列出/新增/删除 `role_binding`（选择 Key、角色、ACL 域或全局）；即时生效并吊销相关会话，写审计。
- **配置热更新语义** — 配置保存即校验、持久化并写审计，默认无需重启：MVP、激活、治理、蒸馏一致性、Taxonomy、反馈学习、在线实验、运维、归档、Wiki 维护计划与更新检查均按各自读取时机生效；备份 / 告警 / `lance_maintenance` 间隔变更会重排待执行的调度任务，运维配置保存后立即触发一次备份裁剪（降低 `backup_keep` 或设置 `backup_max_total_mb` 即时生效），调度 / 运行历史 / 向量保留期在下一次 retention、Claim 或维护读取时生效；Wiki 计划间隔变更会重排维护任务；更新检查保存后立即触发检查并重排定时器（`enabled` 关闭时轮询/唤醒，开启后按新间隔）。模型与存储配置保存会触发无感自重启（数据库切换不迁移数据、切换检索引擎或恢复数据库后需重建索引；Embedding 模型 / 维度变更后进入 `rebuild_required` 需执行重建）；OSS 仅预留。
- **证据与模式** — 提案证据通过 chunk / 来源文档 / turn digest 验证并写入 `verification` 链字段；原始来源文件可删除而分块与证据链仍可验证。多页 Docling 文档按页生成知识并自动建立结构边；Wiki-M 生成/审阅/回滚见上表 API。

<br/>

## Attach agents (MCP)

### 1. 创建 Agent 专用 API Key

在管理台打开 **API Key**，创建一个 Key：

- 角色选择 `rd-agent`（不要使用 bootstrap `admin` Key）；
- 选择一个匹配 Agent 可读数据范围的 ACL 策略；
- 勾选 `search`、`read`、`propose` 等 scopes，或选 `*` 依赖角色默认权限。

明文 Key 只会出现一次。同样的步骤也可在管理台 **Agent 接入** 页面查看。

**Key 类型与发放对象。** SEAN 所有 Key 的字符串格式相同（`sean_<id>.<secret>`）；真正决定权限的是**角色、ACL 与 scopes**，不是 Key 字符串本身。请按用途清晰命名并分开保管：

| Key | 来源 / 角色 | 用途 | 交给谁 |
| --- | --- | --- | --- |
| **平台管理员 Key（主体 Key / bootstrap / admin）** | `SEAN_BOOTSTRAP_KEY` 环境变量，或首次启动写入的 `<SEAN_DATA_DIR>/bootstrap_admin_key.txt`；`admin` 角色（或在控制台创建的 admin 角色 Key） | 登录管理台；创建/吊销 Key 与 ACL；修改配置；启停 Agent 适配器 | 只由 SEAN 管理员持有。**不要**放进 Agent 平台、MCP 配置、客户端 hook，或填入适配器的转发 Key 输入框。 |
| **Agent 平台 Key** | 在管理台 **API Key** 页创建：角色 `rd-agent`，绑定目标 ACL，scopes 常用 `search, read, propose` | Agent 平台通过 MCP/HTTP 调用：`search_knowledge`、`propose_knowledge`、`search_feedback`、读取类接口 | 各 Agent 平台部署（MCP 配置 header 或 HTTP Bearer）。 |
| **适配器转发 Key**（不是单独 Key 类型） | 同样是 `rd-agent` Key，绑定目标 ACL，至少具备 `propose` | 本地 Agent 适配器代表 Agent 平台调用 `POST /api/events/turn-concluded` | 只交给本地适配器进程：启动时的一次性输入框，或 `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`。客户端 hook 不携带 Key。 |

同一把 `rd-agent` Key 可以同时给 Agent 平台的 MCP 调用与适配器使用；也可以为适配器单独创建一把**同 ACL** 的 `rd-agent` Key（最小权限、便于轮换）。`turn-concluded` 的 `session_id` 绑定的是提交者 Key 的 **ACL 策略**而非 Key ID；同一 `session_id` 不要跨 ACL 混用（会返回 409）。区分 Key 请以 API Key 列表中的**名称 / 归属人 / 角色 / ACL / scopes** 为准（建议命名：`admin-bootstrap`、`agent-antigravity-mcp`、`adapter-antigravity-forward`）。不要用 bootstrap/管理员 Key 接入 Agent 或适配器。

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

Cursor CLI 与 Cline CLI 的已实测 Streamable HTTP MCP 接入配方（含 Key/ACL 创建与验证步骤）见 [`docs/integrations/cursor-cline-mcp.zh-CN.md`](docs/integrations/cursor-cline-mcp.zh-CN.md)。Antigravity、Gemini CLI 与 Muse Code 的配方（含 Antigravity/Muse 使用的手动本地适配器）见 [`docs/integrations/antigravity-gemini-muse-mcp.zh-CN.md`](docs/integrations/antigravity-gemini-muse-mcp.zh-CN.md)。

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
        "SEAN_PYTHONPATH": "D:\\path\\to\\SEAN\\python",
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

要实现“每轮结束自动入库”，安装 [`integrations/dsh-turn-hook/`](integrations/dsh-turn-hook/README.md) 里的 DSH 宿主插件。它监听 `turn/end`，把每个**已完成**轮次自动 POST 到 `POST /api/events/turn-concluded`，无需 Agent 自己调用 `propose_knowledge`。DSH 插件包在 v1.6.0 中未改动，仍为 1.2.0；可安装 [v1.2.0 Release](https://github.com/Jarcem/SEAN/releases/tag/v1.2.0) 附件中的预构建包 `sean-turn-hook-1.2.0.tgz`，或使用 `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook` 从源码安装。插件也已列入 DSH 官方插件目录。

```yaml
- id: sean-turn-hook
  name: '@local/sean-turn-hook'
  config:
    endpoint: http://127.0.0.1:8000
    apiKeyEnv: SEAN_AGENT_KEY
    # projectId / knowledgeDomain 可选；省略时插件默认 general，SEAN Taxonomy 可自行归类
```

Agent Key（角色 `rd-agent`、`propose` scope + ACL）在运行时从环境变量 `SEAN_AGENT_KEY` 读取，绝不写进 patch。

本插件只负责 turn-end 采集。turn-start Wiki-Hint 与 turn-end `search_feedback` 提醒见 [`integrations/agent-adapters/dsh/`](integrations/agent-adapters/dsh/README.md) 的 DSH 参考适配脚本，需要接入 DSH 的 prompt/turn hook runner；它们不属于 Host 插件包，本插件也不会自动提交反馈。

其他 Agent 平台（Claude Code、Codex CLI、Gemini CLI、Qwen Code、Cursor/Grok Build、Trae、CodeBuddy/WorkBuddy、Windsurf、Kiro、Cline、GitHub Copilot CLI、OpenCode、Amp 以及 wrapper 兜底）使用跨平台采集器与各平台 hook 配置：见 [`integrations/agent-turn-hook/`](integrations/agent-turn-hook/README.md)（[平台配置](integrations/agent-turn-hook/platforms/README.md)）。

Google Antigravity 与 Meta Muse Code 使用 [`integrations/client-adapters/`](integrations/client-adapters/README.md) 中的可选兼容适配器，而不是直连采集器：适配器**默认不启动**，由管理员在管理端手动启停（侧边栏 **Agent 适配器** → **手动启停**）。配方见 [Antigravity / Gemini CLI / Muse Code 接入](docs/integrations/antigravity-gemini-muse-mcp.zh-CN.md)。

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
| GET | `/api/knowledge` | 列出调用者可见的知识（默认包含过期行；`include_expired=false` 排除，`true` 显式包含） |
| GET | `/api/knowledge/{id}` | 知识详情，含分块与证据 |
| POST | `/api/knowledge` | 提交知识候选 |
| POST | `/api/knowledge/{id}` | 纠错知识（管理员；生成新版本） |
| GET | `/api/admin/knowledge/{id}/versions` | 列出知识版本链（管理员只读） |
| POST | `/api/admin/knowledge/{id}/rollback` | 回滚知识到指定版本（`{"version": N}`；恢复标题/摘要/状态/分块并同步索引与 Wiki；写审计） |
| POST | `/api/admin/knowledge/{id}/conflict/recheck` | 重跑冲突检测；未决冲突会把候选降为 `provisional` 并移出索引（管理员发布权限） |
| DELETE | `/api/admin/sessions/{session_id}` | 擦除整个会话：按 `source_session_id` 删除知识及其 Wiki/源文件残留，并删除会话工件（管理员维护权限；幂等、写审计） |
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
| GET/POST | `/api/config/operations` | 可观测与运维配置：备份间隔 / 保留 / 总量上限、日志与审计保留、告警间隔与 webhook、调度与运行历史保留、向量维护间隔 / 保留 / 等待上限（保存即校验、审计、重排任务并触发备份裁剪） |
| GET | `/api/config/models` | 已保存的模型提供方配置（Key 掩码；生效值 vs 待重启值） |
| POST | `/api/config/models` | 更新 Embedding / LLM 提供方配置（管理员；需重启） |
| GET | `/api/config/storage` | 已保存的存储配置：数据库后端、路径、检索引擎（DSN 掩码） |
| POST | `/api/config/storage` | 更新存储配置（管理员；需重启；不自动迁移数据） |
| GET/POST | `/api/config/archive` | 归档配置：`local` 本地归档（默认）或 `oss` 预留（不真实上传）；OSS 密钥只写、不回显 |
| GET | `/api/audit` | 只追加审计日志 |
| GET | `/api/review/tickets` | 人工复核工单 |
| POST | `/api/review/tickets/{id}/approve` | 通过复核工单 |
| POST | `/api/review/tickets/{id}/reject` | 拒绝复核工单 |
| GET | `/api/activation/traces` | 最近 SNN 激活 trace |
| GET/POST | `/api/admin/activation/graph-health` | SNN-V2 图健康、边/度数统计与 A/B 前置检查 |
| POST/GET | `/api/admin/knowledge/{id}/links` | 添加 / 列出人工关联边（同 ACL；管理员发布权限） |
| DELETE | `/api/admin/knowledge/{id}/links/{target}` | 移除人工关联边 |
| GET | `/api/admin/monitor` | 聚合运行监控总览（含 `feedback.error_citation`、`feedback.by_activation_enabled`、`usage`、`distill_budget`、`update` 更新检查状态、`storage` 存储块、`system.index`、`scheduler.recent_runs`、`metrics` 中的累计计数器与 `metrics_reset_at`） |
| POST | `/api/admin/monitor/reset` | 清零 5 个已落库的累计监控计数器（MCP 检索 / 提案 / 错误计数与 HTTP 请求）；权限 admin + `system/*` maintain；写含重置前值的 `monitor_counter_reset` 审计；不清空质量门窗口 / 熔断状态，不删除任何历史；返回 `{ok, reset_at, counters}` |
| GET | `/api/admin/system-status` | 轻量只读系统状态：embedding 重建状态与操作指引，供 WebUI 全局横幅覆盖所有管理端角色（仅状态字段，不返回配置 / 密钥） |
| POST | `/api/admin/backup` | 立即执行一次备份（与定时备份互斥，冲突返回 `409`；返回 `.db.gz` 的 `backup_path`，成功后自动裁剪） |
| POST | `/api/admin/error-citation/reviews` | 提交/更新人工错误引用复核（仅 adopted 项；不能自复核；管理员 approve） |
| GET | `/api/admin/error-citation/reviews` | 列出/导出人工复核（`format=jsonl` 可直接交给 `sean-eval review-report`） |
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
| POST | `/api/search/feedback` | 对 `search_id` 提交 `search_feedback` 判定（Bearer；`knowledge/*` + `feedback` 动作，或兼容旧 `search`/`knowledge:search` scope） |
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
| `SEAN_RETENTION_INTERVAL` | `24h` | 保留清理任务间隔（审计归档/删除、运行事件日志、调度任务历史与 `scheduler_run` 清理） |
| `SEAN_EXPIRE_INTERVAL` | `1h` | 到期任务间隔（生成到期复核单，并将已过 `valid_to` 的条目转为 `expired`） |
| `MVP_CONFIG_SEED` | 随机 | 兼容旧配置保留；v1.0.0 起首次初始化使用固定默认值，不再依赖该 seed |
| `SEAN_BOOTSTRAP_KEY` | 自动生成 | 可选的固定初始管理员 Key；否则写入 `bootstrap_admin_key.txt` |
| `SEAN_SCHEDULER_MAX_ATTEMPTS` | `5` | 任务最大尝试次数；对周期任务是“每周期内重试上限”（耗尽后保活并排到下一周期，写 `scheduler_periodic_failed` 审计/告警），一次性任务耗尽后仍为 `failed` 终态 |
| `SEAN_SCHEDULER_BASE_BACKOFF` | `1s` | 首次重试退避 |
| `SEAN_SCHEDULER_MAX_BACKOFF` | `1m` | 重试退避上限 |
| `SEAN_SCHEDULER_SCAN_INTERVAL` | `1s` | 队列扫描间隔 |
| `SEAN_SCHEDULER_STALE_RUNNING_AFTER` | `30s` | 任务租约 TTL：`Claim` 设置 `lease_until = now + TTL`，执行期间每 `TTL/3` 心跳续租；租约过期的 `running` 行会被重新入队（长任务不会因续租被误回收） |
| `SEAN_RECONCILE_INTERVAL` | `5m` | 周期 `reconcile` 任务间隔（脏集增量索引对账；保留原环境变量语义） |
| `SEAN_VECTOR_MAINTENANCE_INTERVAL` | 运维配置（默认 `1h`） | 可选：覆盖 `lance_maintenance` 周期任务间隔（Go duration，如 `1h`）；未设置时使用运维配置 `vector_maintenance_interval_hours` |
| `SEAN_VECTOR_CLEANUP_OLDER_THAN` | `1h` | 可选的 LanceDB 版本保留窗口覆盖（整数秒或 Go duration；`0` 清理全部旧版本，仅用于离线维护）：设置后覆盖运维配置 `vector_version_retention_hours` 用于定时维护；Worker 也把它作为未显式指定窗口的 `/maintain` 请求与 `python -m sean_worker.maintain` 的默认值 |
| `SEAN_LANCE_DELETE_UNVERIFIED` | 仅 embedded 单写者默认开启 | 显式设置 `true` / `false` 可覆盖默认的 `delete_unverified` 行为（`optimize(..., delete_unverified=True)` 仅应单写者启用）；默认仅 `SEAN_WORKER_MODE=embedded` 时启用，external / 多实例默认关闭 |
| `SEAN_KEY_RATE_LIMIT_QPS` | `100` | 认证后 HTTP API 与 MCP 的按 API Key 令牌桶速率 |
| `SEAN_KEY_RATE_LIMIT_BURST` | `200` | 按 API Key 令牌桶突发容量 |
| `SEAN_KEY_MAX_CONCURRENT` | `32` | 按 API Key 最大并发请求数 |
| `SEAN_ADMIN_RATE_LIMIT_PER_MIN` | `600` | 管理端点共享 per-IP 限流（登录另有 per-IP 20/min） |
| `SEAN_LOGIN_MAX_FAILURES` | `5` | 同一 IP 登录失败锁定阈值 |
| `SEAN_LOGIN_LOCK_SECONDS` | `900` | 登录失败锁定持续秒数 |
| `SEAN_TRUST_PROXY` | `false` | 是否信任 `X-Forwarded-For`/`X-Real-IP` 第一跳合法 IP；仅在可信反向代理后设为 true |
| `SEAN_COOKIE_SECURE` | `false` | 强制管理员会话 Cookie 设置 `Secure`（TLS 连接下自动设置） |
| `SEAN_MAX_UPLOAD_MB` | `512` | 单请求总上传上限（MiB；单文件仍为 100MiB、最多 20 文件） |

**输入边界（M1.1-A R-06）**：认证后的 HTTP API 与 MCP 请求按 API Key ID（`principal.ID`，缺失时用 subject）共享一个令牌桶（QPS/burst）与并发槽；超限返回 `429 E4291`（MCP 同样返回 JSON 错误），无效凭据不消耗 Key 预算，不同 Key 相互独立。管理端点共享 per-IP 预算；登录保留 per-IP 20/min，并在同一窗口内失败达到 `SEAN_LOGIN_MAX_FAILURES` 后按 `SEAN_LOGIN_LOCK_SECONDS` 锁定该 IP（成功登录会重置计数），锁定期间的请求返回 `429 E4291`、清晰提示与 `Retry-After`。`clientIP` 默认使用 `RemoteAddr`；仅 `SEAN_TRUST_PROXY=true` 时依次取 `X-Forwarded-For` 第一跳合法 IP、`X-Real-IP`、`RemoteAddr`，用于登录/导入/Agent/管理限流与审计 IP。管理员会话 Cookie 保持 `HttpOnly` + `SameSite=Lax`，并在 `r.TLS != nil` 或 `SEAN_COOKIE_SECURE=true` 时设置 `Secure`。超过总上传上限返回 `400 E4001`；单文件 100MiB、20 文件与扩展名白名单保持不变。`source_url` 下载保留 scheme/userinfo/port/公网 IP 校验与逐跳重定向校验，并通过自定义 `DialContext` 在拨号时重新解析、校验所有解析 IP 均为公网后只连接已校验的 IP 字面量，消除校验与连接之间的 DNS rebinding 窗口。

Embedding 与 LLM 提供方设置也可在管理控制台（**配置 → 模型配置**）编辑，并持久化到 `model_config` 设置；下次启动时它会覆盖这些环境变量。API Key 只写不回显：控制台保存后只显示掩码提示。

**OpenCode Go 对话入口**：LLM API Base 应设为 `https://opencode.ai/inference/go/openai/v1`。OpenCode Go 要求对话请求携带 `x-opencode-session` 请求头，SEAN 会自动发送稳定的会话标识（蒸馏使用 SEAN 的 session，其余使用进程级 ID，可用 `LLM_SESSION_ID` 覆盖默认值），并带自己的 `User-Agent`。通用入口 `https://opencode.ai/inference/openai/v1` 按 OpenCode 余额计费，余额为空时返回 402。Go 的 Embedding 模型使用同一个 Go base URL，不需要该请求头。

存储方式（`DB_BACKEND`、`SQLITE_PATH`、`POSTGRES_DSN`、`SEARCH_BACKEND`、`LANCEDB_PATH`）可在 **配置 → 存储配置** 中编辑，持久化到 `<SEAN_DATA_DIR>/storage_config.json`（在打开数据库前读取），下次启动时覆盖这些环境变量。存储配置修改后需重启生效；**切换数据库后端不会自动迁移已有数据**；切换检索引擎或 LanceDB 路径后需重建检索索引。LanceDB 是派生索引，不在数据库备份中；备份恢复后也需执行 `sean maintenance index rebuild`（见[维护与恢复](#维护与恢复)）。PostgreSQL DSN 只写不回显。

### 数据保留

定时 `retention` 任务（`SEAN_RETENTION_INTERVAL`，默认 `24h`）是唯一的按龄清理入口：审计、运行事件日志、激活 trace、调度任务历史（一次性终态与 `scheduler_run`）与知识相关清理都在此读取持久化运维配置（`/api/config/operations`，管理台 **配置 → 可观测与运维**）后执行；到期复核单读取治理配置中的 `expiry_review_days`。备份裁剪仍由备份任务与配置保存触发（不进入 `retention`）；`index_reconcile` 每轮审计与告警评估按 `alert_eval_seconds` 每次评估写审计的行为保持不变。

| 数据 | 表 | 默认 | 规则 / 配置 |
| ---- | -- | ---- | ----------- |
| 审计日志 | `audit_log` | 90 天 | 超过 `audit_retention_days` 的行先经归档器归档（`local` 默认写 `<SEAN_DATA_DIR>/audit-archive/audit-<UTC 时间戳>.ndjson`；`oss` 预留会明确失败且不删除审计行），确认归档成功后再删除。 |
| 运行事件日志 | `search_event`、`search_feedback`、`wiki_hint_event` | 30 天 | 超过 `log_retention_days` 的行删除；先删 `search_feedback` 再删其父 `search_event`，父检索过期时其反馈一并清理。 |
| 激活 trace | `activation_trace` | 固定 7 天 | 写入 trace 时机会式清理，并由激活维护任务清理；不受 `log_retention_days` 控制。 |
| 轮次结论 | `turn_conclusion` | 保留 | 摘要/元数据保留；原始内容在蒸馏成功后清空（`ClearTurnConclusionContent`），不按时间删除。 |
| 知识谱系 | `knowledge`、`knowledge_version`、`knowledge_version_chunk`、`knowledge_chunk`、`evidence`、Wiki 历史 | 直到显式删除 | 保留清理不会删除知识谱系；显式 `DeleteKnowledge`（管理端删除）会清理版本/分块快照/证据/激活图/冲突/分类/Wiki 读模型与草稿、相关反馈、Wiki 页面与无引用的源文件；`DELETE /api/admin/sessions/{session_id}` 按会话擦除知识与会话工件。 |
| 知识分块与版本快照 | `knowledge_chunk`、`knowledge_version_chunk` | 随知识存续，直到显式删除 | 两表新增 `embedding_model` / `embedding_dim`，用于按行判断模型/维度是否一致并支持 `--reembed` 断点续跑；`knowledge_version_chunk` 继续保存 embedding 快照（R-04 的 active 回滚不依赖 embedding 服务）。不按时间清理。 |
| 索引状态 | `knowledge_index_state` | 随知识存续 | 每条知识一行（`dirty`、`revision`、`indexed_fingerprint`、`embedding_model`/`embedding_dim`、错误与重试信息）；知识/分块写入在同一事务内失效置脏，索引成功后 CAS 清脏。显式擦除先删索引、成功后删状态行；索引删除失败时状态行保留为孤儿，由 reconcile 重试。只含 ID/哈希/错误，不含正文。 |
| 调度任务 | `scheduler_job` | 周期任务每类 1 行；一次性终态按 `scheduler_retention_days`（默认 7，范围 1–365）清理 | 周期任务（9 类 + `lance_maintenance`）是固定 ID 单例 `periodic:<job_type>`，只在 `pending`/`running` 间流转，不保留逐次 `done`/`failed`；一次性任务（`source_import`、`distillation` 等）保留随机 ID 与 `done`/`failed` 终态，超过 `scheduler_retention_days` 后由 `RunRetention` 删除。旧库的重复周期链在升级后首次启动时自动合并、历史行分批清理（升级前先停旧实例；可选 `sean maintenance db prune-jobs` 预清理），见[调度与任务历史](#调度与任务历史)。 |
| 逐次运行历史 | `scheduler_run` | `scheduler_run_retention_days`（默认 7，范围 1–365） | 记录周期与一次性任务的每次运行元数据（`job_type`、`kind`、开始/结束时间、状态、`attempt`、错误、耗时），不含 payload/结果；由 `scheduler_run_history_enabled`（默认 true）控制是否写入，可在 WebUI 关闭；`RunRetention` 按 `scheduler_run_retention_days` 清理；监控页展示最近运行记录。它是运行历史，不替代审计。 |
| LanceDB 索引 | `<SEAN_DATA_DIR>/lancedb` | `vector_version_retention_hours`（默认 1）与维护间隔 | 派生索引（版本、fragment、FTS 与标量索引），**不进入数据库备份**，可由 DB 向量重建。`lance_maintenance` 每 `vector_maintenance_interval_hours`（默认 1 小时）调用 `/maintain` 清理，保留最近 `vector_version_retention_hours` 的版本；ANN 默认关闭。首次大清理走离线维护窗口（见[向量索引生命周期（LanceDB）](#向量索引生命周期lancedb)）。 |
| 决策单 | `decision_ticket` | 直到知识被删除 | 到期任务为 `valid_to` 落在 `expiry_review_days`（默认 7；`0` 关闭）内的 active/provisional 条目各生成一张 open 的 `expiry_review` 复核单；已有 open 工单的条目不重复生成。超过 `valid_to` 的条目转为 `expired`。 |
| 备份 | `<SEAN_DATA_DIR>/backups` | `backup_keep`（默认 7，建议 3–7）与 `backup_max_total_mb`（默认 0 = 不限；范围 0 或 64–102400） | 手动与定时备份走同一路径，写入 `sean-YYYYMMDDTHHMMSSZ.db.gz`（兼容识别并恢复旧 `sean-*.db`）。每次成功备份后与每次保存运维配置后裁剪：始终保留最新一份，从最旧开始删除超出 `backup_keep` 份或（`backup_max_total_mb > 0` 且总大小超上限）的归档；旧持久化值（如 `backup_keep=14`）不会被静默覆盖。只匹配 `sean-<时间戳>.db(.gz)`，不碰 `pre-v*` 等升级锚点；`retention` 不触碰备份文件。 |

除按龄清理外，显式擦除入口：`DELETE /api/admin/knowledge/{id}`（管理员发布权限）执行完整知识擦除；`DELETE /api/admin/sessions/{session_id}`（管理员维护权限）擦除会话知识与会话工件；二者均写审计。擦除成功后会清理对应 `knowledge_index_state` 行；索引删除失败时保留状态行供 reconcile 重试。

### 调度与任务历史

周期任务（`reconcile`、`promote_observations`、`activation_maintenance`、`retention`、`expire_knowledge`、`wiki_reconcile`、`backup`、`alert_eval`、`wiki_maintenance` 与 `lance_maintenance`）按固定 ID `periodic:<job_type>` 单行运行（`kind=periodic`）：成功后把同一行改回 `pending` 并设置 `next_run_at = now + interval`，每次运行重新读取间隔（支持热更新）；错过多个周期只补跑一次。

- **重试语义**：`SEAN_SCHEDULER_MAX_ATTEMPTS` 对周期任务是“每周期内最大尝试次数”。未耗尽时按既有退避重排；耗尽后任务不会终止，而是记录 `last_error`、重置 `attempt`、排到下一周期，并写 `scheduler_periodic_failed` 审计与告警（panic 同样恢复并保活）。一次性任务仍保持 `failed` 终态。
- **租约与心跳**：`Claim` 生成 `run_token` 并设置 `lease_until = now + TTL`，TTL 复用 `SEAN_SCHEDULER_STALE_RUNNING_AFTER`（默认 `30s`）；执行期间每 `TTL/3` 续租，完成 / 失败 / 重排都以 `id + run_token + status='running'` 做 CAS，旧 token 的迟到写被拒绝。陈旧回收只按 `lease_until IS NULL OR lease_until <= now` 判断，长任务（大备份、对账）不会因心跳续租被误回收。
- **逐次运行历史（`scheduler_run`）**：每次运行记录元数据（见[数据保留](#数据保留)），由 `scheduler_run_history_enabled`（默认 true）控制是否写入；关闭后不再新增，保留期由 `scheduler_run_retention_days`（默认 7，范围 1–365）控制。`scheduler_job` 只保留队列状态，监控页展示最近运行记录。
- **升级与旧库合并**：启动时 `ConsolidateLegacyPeriodic` 幂等、分批执行——每类周期任务合并为一条规范行（`next_run_at` 取旧 pending 的最早值），清理旧随机 ID 行与超过保留期的一次性终态行，写 `scheduler_legacy_cleanup` 审计，随后再创建周期任务部分唯一索引（`sean-migrate` 复制后执行同样的合并与建约束步骤）。**升级前必须停止旧 SEAN 实例**：旧二进制仍会每次 enqueue 新链；若检测到非本进程的 running 行，迁移会中止并提示先停旧实例。清理大量历史行产生的空闲页不在启动事务里回收，由 `sean maintenance db vacuum` 在维护窗口执行；若升级窗口不宜在启动时清理，可先运行 `sean maintenance db prune-jobs`。
- **`sean-migrate`**：表清单同步新增 `knowledge_index_state` 与 `scheduler_run`；`-check` 会比较合并后的行数，并可能补齐源 schema 的列。

### 向量索引生命周期（LanceDB）

SQLite / PostgreSQL 是向量真相，LanceDB 是**派生索引**：不进入数据库备份，可随时由 DB 中的 embedding 重建。

- **单次提交写入**：`POST /index` 使用 `merge_insert('id')` 在一次提交内完成插入/更新（每个请求最多增加 1 个 version）。可选 `replace_knowledge_ids` 会在同一提交内删除这些知识未出现在本次写入中的旧 chunk；只有持有某知识完整 chunk 集合的路径（导入、reconcile、版本回滚）才传该字段，单 chunk 编辑/审批不传，避免误删同知识其他 chunk。带 `replace_knowledge_ids` 的批次成功后写 `index_replace` 审计（批次、知识 ID、chunk 数、移除数）。`/delete` 空列表直接返回、不写版本。进程内写锁串行化 upsert / delete / maintain，读不加锁；等锁超时返回 503，由 reconcile 重试。
- **FTS 与标量索引**：FTS 使用 `exist_ok=True` 幂等创建，重启不会重写既有索引；索引版本或配置变化时显式重建，`/stats` 暴露 `fts_ready`。首次建立 `BTree(id)`、`Bitmap(knowledge_id)` 与可选 `Bitmap(acl_policy_id)` 标量索引，失败只告警不阻断启动。**ANN 向量索引本次不启用、默认关闭**（保持 flat 检索）；新建行在 FTS 刷新前由 flat 扫描兜底。
- **维护接口与周期任务**：`POST /maintain` 在 worker 后台单飞执行 `optimize(cleanup_older_than=..., delete_unverified=..., compact=true)` 并立即返回 `202 {job_id}`；`GET /stats` 返回 `version`、`rows`、`deleted_rows`、`fragments`、`small_fragments`、`total_bytes`、`indices`、`fts_ready` 与 `last_maintenance{at, ok, error}`，Go 侧写入 `lance_stats` 供监控 / 告警 / gauge 使用（`/metrics` 抓取时不递归扫描目录）。周期任务 `lance_maintenance` 默认每 `vector_maintenance_interval_hours`（默认 1 小时）调用 `/maintain`，保留窗口取 `vector_version_retention_hours`（默认 1 小时），随后在 `vector_maintenance_wait_seconds`（默认 30 秒，范围 5–600）内轮询 `/stats`：等待内完成则记录结果（失败返回 error 供调度重试）；超时记为仍在运行、作业成功结束，下一周期继续检查并告警，不阻塞调度器。
- **`delete_unverified` 边界**：`optimize(..., delete_unverified=True)` 会删除未被最新版本引用的文件，默认仅在 `SEAN_WORKER_MODE=embedded` 且单写者时启用；`external` / 多实例默认关闭，除非显式设置 `SEAN_LANCE_DELETE_UNVERIFIED=true`。清理持有写锁；首次大清理必须在停写窗口离线执行。
- **离线清理**：`python -m sean_worker.maintain --data-dir <data> --older-than-seconds 0 --delete-unverified --compact`（`--stats` 只读打印 JSON）。生产常规维护不要使用 `cleanup_older_than=0`；离线全量清理用于首次回收百万级历史版本。验收：`_versions` 文件数回落到保留窗口内、`_indices` 孤儿目录减少、`data` fragment 合并、检索 smoke 通过。
- **环境变量**：`SEAN_VECTOR_MAINTENANCE_INTERVAL`（可选，覆盖 `lance_maintenance` 间隔）、`SEAN_VECTOR_CLEANUP_OLDER_THAN`（worker 侧默认保留窗口，默认 `1h`）；`SEARCH_BACKEND=embedded` 时 `lance_maintenance` 与 `/maintain` 为可选接口 no-op。

### Embedding 模型或维度变更

Embedding 模型或维度与已有向量不一致时，新旧向量混用会静默产生错误检索结果，因此 SEAN 会进入显式的重建状态，而不是自动混写。

- **状态与设置**：`index_meta`（JSON：`embedding_model`、`embedding_dim`、`schema_version`、`built_at`、`last_rebuild_at`）记录索引构建时的模型/维度；`knowledge_chunk` 与 `knowledge_version_chunk` 逐行保存 `embedding_model`/`embedding_dim`。首次升级到 v5 且无 `index_meta` 时，以当前生效配置初始化并回填 chunk 行（沿用当前服务已按该配置运行的假设）。
- **`embedding_status`**：`ok | rebuild_required | rebuilding | failed`；配套 setting `embedding_rebuild_required`、`embedding_rebuild_progress`（`phase` 为 `db` 或 `baseline`，含 `done`、`total`、`started_at`、`error`）与 `embedding_rebuild_last_success_at`。在 **配置 → 模型配置** 保存不同的模型/维度时，先置 `embedding_rebuild_required`，无感重启后状态为 `rebuild_required`。启动时若 `index_meta` 或 chunk 行与当前生效 model/dim 不一致，也会进入 `rebuild_required`。
- **重建期保护**：`rebuild_required` / `rebuilding` / `failed` 期间跳过自动 reconcile 与索引写入，**向量与混合检索 fail-closed**（返回明确错误，避免用新查询向量匹配旧索引）；FTS-only 降级可作可选开关、默认关闭。重建完成前检索不可用属于预期行为。
- **WebUI 与 API**：管理端所有页面顶部显示**紧凑两行的全局状态横幅**（高约 60–70 px；`ok` 时隐藏；其余状态显示当前 / 索引 model+dim、进度、最近错误与建议操作）。监控页的**系统与存储**卡片展示 Embedding 基线环与 tooltip，服务状态条展示 Embedding 状态徽标；横幅可见时监控页隐藏服务状态条，页面头 pill 显示「检索暂停」。`GET /api/admin/system-status` 是轻量只读接口（沿用管理端认证，只返回状态字段），`GET /api/admin/monitor` 的 `system.index` 返回同一组数据（`embedding_status`、当前/索引 model+dim、`last_rebuild_at`、`last_error`、`progress`、操作指引）。
- **告警**：`embedding_rebuild_required`（P1，`rebuild_required`/`rebuilding` 且未恢复）与 `embedding_rebuild_failed`（P1，`failed` 且带错误）作为 `AlertEvent` 走现有 `RunAlertEvaluation` 的审计 `alert` + `alert_webhook_url` 投递链路，不新建通知渠道；重建完成写 `embedding_rebuild_completed` 并清除告警条件。`alert_eval_seconds` 与每次评估写审计的行为不变。
- **重建命令（停服）**：`sean maintenance index rebuild [--reembed]`。
  - 不带 `--reembed`：只重建索引（把 DB 向量视为与当前模型一致），用于备份恢复后、LanceDB 目录损坏或手工清理后；若检测到 DB 行 model/dim 与当前模型不一致，命令拒绝执行并提示加 `--reembed`。
  - 带 `--reembed`：用于模型/维度变化或 `embedding_status=rebuild_required`。预检会先用目标 `model_config` 试 embed 一条文本，校验 provider 可用且维度匹配；随后分批（默认 64 行/批，可用 `--batch-size` 调整）重算 `knowledge_chunk` **与** `knowledge_version_chunk` 中 model/dim 不匹配或 embedding 为空的行，更新 BLOB 与两列并记录进度（`phase=db`）。失败置 `embedding_status=failed`、保留进度，重跑可跳过已更新行（版本快照也重算，因此回滚仍可用）。
  - 索引重建：把 `data/lancedb` 原子重命名为 `lancedb.pre-rebuild-<UTC>` 保留供排查/回退，清空 `knowledge_index_state`，写入目标 `index_meta` 与 `embedding_status=rebuilding`（`phase=baseline_pending`），命令结束后提示启动 SEAN。
  - 启动后基线：worker 以新维度创建空表、FTS 与标量索引；reconcile 基线批量索引全部 active 知识并清理 stale；成功后写 `index_meta.built_at`、`embedding_status=ok`、清除 `embedding_rebuild_required` 并写 `embedding_rebuild_completed` 审计；失败置 `failed`、记录错误并告警。
  - 全程审计：`embedding_rebuild_required`、`embedding_rebuild_started`、`embedding_rebuild_completed`、`embedding_rebuild_failed`；不替代现有 `index_reconcile` 每轮审计。旧 `lancedb.pre-rebuild-*` 不会自动删除，确认新索引正常后可手工清理。
- **备份恢复后**：数据库与备份只包含 DB；恢复后必须停服执行 `sean maintenance index rebuild` 重建 LanceDB（若恢复库的向量与当前模型/维度不一致则加 `--reembed`），再启动服务等待基线完成。`pre-rebuild-*` 与旧版本 `lancedb.old.*` 目录属于回滚锚点，不纳入自动清理。

### 维护与恢复

以下维护命令都在现有 `sean` 二进制内提供（`sean maintenance ...`），**不新增发布二进制或资产**；`sean -stdio`、`sean -version`、`sean-eval`、`sean-migrate` 用法不变。维护操作应在**停止 SEAN** 后执行：`VACUUM`、恢复、索引重建、`db prune-jobs` 与离线 LanceDB 清理都需要独占 / 停写窗口，其中 `vacuum` / `restore` / `rebuild` 会做停服 / 锁检查并提示先停服务；`legacy` 默认只做 dry-run，仅显式 `--yes` 才删除。`VACUUM` 与 LanceDB 大清理应安排在维护窗口，而不是在服务运行时进行。

| 命令 | 作用 |
| ---- | ---- |
| `sean maintenance db vacuum` | SQLite：先 `PRAGMA wal_checkpoint(TRUNCATE)` 再 `VACUUM`；PostgreSQL：`VACUUM (ANALYZE)`。回收大量删除后的空闲页，显著缩小库文件。 |
| `sean maintenance db prune-jobs` | 可选预清理：在启动新版本前合并 / 删除旧周期任务链并清理超期一次性终态行；启动时的自动合并仍是幂等兜底；写 `scheduler_legacy_cleanup` 审计。 |
| `sean maintenance backup restore <file>` | 停服恢复 `.db` 或 `.db.gz` 备份：校验 gzip CRC 与 `PRAGMA quick_check`，当前库另存为 `sean.db.pre-restore-<UTC>`，清理 WAL/SHM 后替换。不触碰 LanceDB；恢复后执行 `sean maintenance index rebuild`。 |
| `sean maintenance legacy --dry-run\|--yes` | 按白名单清理旧升级物（`pre-v*` 目录、`sean.exe.before-*`、`sean.db.before-*`、`lancedb.old.*`）。默认 dry-run；只有存在近期校验通过的备份时才允许 `--yes` 删除；写 `legacy_cleanup` 审计。 |
| `sean maintenance index rebuild [--reembed]` | 重建派生 LanceDB 索引；`--reembed` 先重算 DB 向量与版本快照。见 [Embedding 模型或维度变更](#embedding-模型或维度变更)。 |
| `python -m sean_worker.maintain --data-dir <data> --older-than-seconds 0 --delete-unverified --compact` | 离线 LanceDB 清理（停写窗口，首次全量回收）；`--stats` 只读打印 JSON。见[向量索引生命周期（LanceDB）](#向量索引生命周期lancedb)。 |

**备份与恢复流程**

- 手动备份（管理台 / `POST /api/admin/backup`）与定时备份统一走 `RunBackup`：互斥（并发请求返回 `409`）、gzip 压缩、记录 `backup_last_success_at`、审计原始/压缩大小与 sha256，并在成功后立即裁剪；返回的 `backup_path` 是 `.db.gz` 路径。旧 `.db` 备份继续被识别、裁剪与恢复。
- 恢复步骤：停服 → `sean maintenance backup restore <file>` → `sean maintenance index rebuild`（模型/维度与恢复库不一致时加 `--reembed`）→ 启动服务并等待基线完成 → 用 `/ready` 与检索 smoke 验证。月度恢复演练继续执行：校验 gzip、SQLite integrity、行数以及最新备份 sha256。
- 旧二进制回滚仅作临时止血：旧版本不能识别 / 裁剪 `.db.gz`（需手工解压并保留 `.db`），启动后还会重新产生重复周期链；schema v5 新增表/列可被旧代码忽略，但请尽快回到新版本。

**升级一次性回收（摘要）**：升级前停止旧实例并复制 `sean.db`（含 WAL/SHM，必要时复制 `data/lancedb` 作为回滚锚点）→ 启动新版本完成 schema v5 与调度合并 → 维护窗口内停服执行 `sean maintenance db vacuum` 与离线 LanceDB 清理 → 确认新备份校验通过后 `sean maintenance legacy --dry-run` 再 `--yes` → 启动并执行一次手动备份确认份数 / 总量符合配置 → 验收（每类周期任务 pending=1、空闲 reconcile 不产生 `/index`、检索正常）。

### 可观测与告警

监控聚合（`GET /api/admin/monitor`）新增：

- `storage` 块 — 数据库 / WAL 大小、备份份数 / 总大小 / 最近成功时间、按 `job_type` 的调度 pending 链数、`scheduler.recent_runs`、索引 dirty / stale 数量与 LanceDB version / fragments / size；
- `system.index` 块 — embedding 重建状态、当前 / 索引 model+dim、`last_rebuild_at`、`last_error`、`progress` 与操作指引；
- `scheduler.recent_runs` — 最近的逐次运行记录（按时间倒序，可按 `job_type` 过滤；`scheduler_run_history_enabled=false` 时无新增历史，仍显示队列状态）。

`/metrics` 新增以下指标（`sean_retention_deleted_total` 为 counter，其余为 gauge）：

| 指标 | 含义 |
| ---- | ---- |
| `sean_scheduler_job_rows{job_type,status}` | 各类型 / 状态任务行数 |
| `sean_scheduler_pending_chains{job_type}` | 每类 pending 链数（周期任务应 ≤1） |
| `sean_scheduler_terminal_rows` | 一次性终态任务历史总数 |
| `sean_scheduler_runs_total{job_type,status}` | 逐次运行历史计数 |
| `sean_db_size_bytes{file="db\|wal\|shm"}` | SQLite 文件 / WAL / SHM 大小 |
| `sean_backup_count`、`sean_backup_size_bytes`、`sean_backup_last_success_timestamp_seconds` | 备份份数 / 总大小 / 最近成功时间 |
| `sean_lancedb_versions`、`sean_lancedb_fragments`、`sean_lancedb_size_bytes` | LanceDB 版本数 / fragment / 目录大小（来自 `lance_stats`，不随抓取扫目录） |
| `sean_index_dirty_count`、`sean_index_stale_count` | 待索引 / 待清理数量 |
| `sean_retention_deleted_total{table}` | 各表累计清理行数 |
| `sean_embedding_status`、`sean_embedding_rebuild_required`、`sean_embedding_rebuild_progress_percent` | embedding 重建状态（0=ok, 1=required, 2=rebuilding, 3=failed）、是否需要重建与进度 |

告警规则（`EvaluateAlerts`，沿用现有评估周期 `alert_eval_seconds` 与每次评估写审计的行为，不做去重 / 降噪）：

- `scheduler_duplicate_chains`（P1）— 任一周期任务 pending 链 >1，或出现部分唯一索引被绕过的迹象；
- `scheduler_job_history`（P2）— 终态任务行超过阈值（如 50k），或存在超过保留期仍未清理的行；
- `index_reconcile_backlog`（P2）— dirty + stale 超过阈值（如 100），或连续失败 / 超过 2×reconcile 间隔未成功；
- `vector_maintenance_stale`（P2）— 最近成功维护时间超过 2×维护间隔，或 `last_maintenance.error` 非空；
- `backup_total_exceeded`（P2）— 仅当 `backup_max_total_mb > 0` 时检查总大小超过上限，或份数超过 `backup_keep`（裁剪失败）；
- `embedding_rebuild_required`（P1）/ `embedding_rebuild_failed`（P1）— 重建状态未恢复 / 失败，消息带当前与目标 model/dim、错误与操作指引，走现有 webhook + 审计链路；
- `sqlite_freelist_high`（P2，可选）— freelist 占比 >25% 且 >64MB；
- 保留现有 `backup_stale`（26h 判定）与 `queue_backlog`（阈值 500）；本次不改变告警阈值与 `alert_eval_seconds`，`index_reconcile` 仍每轮写一条审计。

### Python Worker

Go 服务在 embedded 模式下启动 `python -m sean_worker`，并传入 `SEAN_DATA_DIR`、`SEAN_WORKER_ADDR`、`EMBEDDING_DIM` 和缓存目录。Worker 读取：

| 环境变量 | 默认值 | 说明 |
| -------- | ------- | ------ |
| `SEAN_DATA_DIR` | `data` | 共享数据目录（也是证据文件目录） |
| `SEAN_WORKER_ADDR` | `127.0.0.1:8765` | FastAPI Worker 监听地址 |
| `LANCEDB_PATH` | `<data>/lancedb` | LanceDB 目录 |
| `EMBEDDING_DIM` | `64` | 向量维度（须与 Go 侧一致） |
| `SEAN_VECTOR_CLEANUP_OLDER_THAN` | `1h` | `/maintain` 与 `python -m sean_worker.maintain` 的默认版本保留窗口（整数秒或 duration；`0` 仅用于离线全量清理） |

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

`sean-eval` 只调用 `POST /api/agent/search` 并写本地评测产物，不会提交反馈或修改知识。

<br/>

## FAQ

**SEAN 会保存我的原始聊天记录吗？**
不会。它保存提炼后的结论、知识候选和原始资料证据，不保存原始 Agent 对话，也不做回放。

**它和向量数据库有什么不同？**
向量数据库返回分块；SEAN 在检索之外，还提供身份、ACL 预过滤、证据、质量门、生命周期、版本化发布与审计。

**什么内容会被自动发布？**
候选必须通过自动质量门（字段、归属、可验证证据链、置信度、敏感信息、高风险主题、有效期）。根据观察期设置，它可能先成为 `observed`，之后晋升为 `active`；不确定的内容会进入复核工单。自动发布失败可能触发全局熔断；同一 session 反复出现冲突 / 重复命中会触发该 session 的自动发布断路器（蒸馏、`propose_knowledge` 与观察期晋升在有 session 时均适用），使后续本应发布的候选保持 `provisional` 转人工复核。

`propose_knowledge` 不会为候选补造证据：服务端会验证调用方证据是否命中内部 chunk/来源文档或 turn digest，仅自述或伪造的证据会停留在 `provisional` 并进入复核。调用方自报的 `confidence` 会被限制在服务端发布阈值以内，且不能绕过证据验证。

**复核工单里的 LLM 不可用 / 可复用性置信度提示是什么意思？**
蒸馏另有一道可复用性闸门。复核工单会写出具体原因，而不是统一的“LLM 不可用或置信度偏低”：

- `LLM not configured`、`LLM call failed` 或 `LLM daily budget exhausted` 表示本次使用了确定性提取并转人工复核。
- `reusable_confidence X is below threshold Y` 表示 LLM 调用成功，但判定为可复用的置信度未达到阈值。工单会同时给出实际值和阈值，并可与独立的 `confidence` 阈值失败并列出现。

出现 `LLM call failed` 时，服务端日志会有一条 `sean: distill LLM call failed (...)`，包含压成单行、限制长度的错误摘要。提示词、轮次正文与 API Key 不会写入工单。

**知识版本回滚是怎样工作的？**
每次保存版本时，都会在写入 `knowledge_version` 行的同一事务中保存分块快照（`knowledge_version_chunk`）。`POST /api/admin/knowledge/{id}/rollback`（body `{"version": N}`）恢复目标版本的标题、摘要、状态、版本号与分块，并保留原分块 ID 使证据关联仍然有效。目标状态为 `active` 时重新建立索引并重新发布 LLM-Wiki，其他状态则从检索索引中移除。版本状态 `published` 映射为 `active`，`rejected`/`expired` 恢复为 `provisional`。回滚**不会**恢复 `project_id`、`knowledge_domain`、`valid_to` 与 `confidence`（版本表未记录这些字段）；高于目标版本的版本会从版本链裁剪以保持连续；每次回滚写入带 from/to 版本的 `knowledge_version_rollback` 审计。没有分块快照的旧版本会回退为恢复元数据并用恢复后的摘要重建 chunk 0（重新计算 embedding），其余当前分块保持不变。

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
SEAN/
├─ cmd/sean/                 入口：HTTP、MCP、stdio、Worker 生命周期、maintenance 维护子命令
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
│  ├─ sean_worker/           Docling + LanceDB Worker（含 maintain 离线维护模块）
│  └─ tests/                 Worker smoke/unit 测试与 fake Docling
├─ scripts/                  脱离进程的启停脚本 + Windows D 盘开发辅助脚本（环境、PostgreSQL）
├─ integrations/
│  ├─ dsh-turn-hook/         DSH 宿主插件：自动提交每轮结论到 /api/events/turn-concluded
│  ├─ agent-turn-hook/       跨平台 turn-end 采集器（Claude Code、Codex、Cursor、Trae、CodeBuddy/WorkBuddy 等）
│  └─ agent-adapters/        跨平台规则文件、Wiki-Hint/反馈 hook、HTTP 客户端与契约自检
├─ .github/workflows/ci.yml  Go + Python Worker CI
├─ .github/workflows/pg-ci.yml  PostgreSQL 集成 CI
├─ .env.example
├─ docker-compose.yml
├─ Dockerfile
├─ Makefile
├─ requirements.txt
├─ CHANGELOG.md
├─ RELEASING.md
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
- ✅ **M1.5 Web 管理控制台** — 流式全宽布局；监控优先的仪表盘（12 个 KPI、8 个质量环、6 个系统环、明细分组）与 5 个 Tab 的配置工作区（13 个配置组、121 个字段；搜索与未保存守卫）；资料导入、API Key、ACL、知识、LLM-Wiki 浏览、复核、审计与 Agent 接入指南
- ✅ **运维加固** — Prometheus `/metrics`、Docker / Compose、CI、schema 版本化及旧 SQLite 迁移
- ⚪ **M2** — 轻量代码索引、`search_code`、`analyze_change_impact`、工程变更分析；FDE 五条工作流（研发工程分析、交付准备、实施执行、售后处置、复盘分析）
- ⚪ **M3+** — 企业通讯连接、Ontology、聊天归档 / 复盘、AGI 客服岗位分身、SSO、复杂代码图谱、GNN 与 Reverie 循环激活

**已知边界**

- `search_code` 与 `analyze_change_impact` 延迟到 M2，M1 返回 `E3001`。
- 自动质量门偏保守：必填字段、归属、证据真实性链、置信度、敏感信息模式、高风险主题与有效期。提案必须至少有一条可验证证据链（内部 chunk/来源文档或 turn digest）；仅自述/篡改/跨 ACL 证据保持 `provisional`。完整领域例外清单与自动回滚启发式仍在扩展。
- v1.0.0 的告警通道为 webhook + 审计（不含邮件/短信）；应用日志文件轮转由部署方式配置。
- 存储治理：SQLite / PostgreSQL 是向量真相，LanceDB 是派生索引（不进入数据库备份、可重建）；`knowledge_version_chunk` 仍保存 embedding 快照，非 searchable 分块不清空向量（C1/C2 本次不做）；ANN 向量索引默认关闭。旧二进制回滚仅作临时止血。
- Wiki 回滚已有库、API 与 UI 入口。冲突检测、低置信度降权、检索时过期过滤、语义去重、按会话单飞/缺号回补均已实现（R-03 / R-09）。SNN 关联性打分始于 v1.0.2，v1.1.0 起默认权重 0.37（已有保存配置保持原值）。
- 已实现 Hebbian 共现学习（`implicit_cooccur`，封顶 0.9，30 天衰减）、反馈学习（`feedback_cooccur`，默认关闭、从当前反馈幂等重算）、人工关联边与多页导入的 `structure` 结构边（相邻页 0.6，单页/嵌入式维持原单条知识行为）。Wiki 互链、Ontology 等其余显式边来源仍属后续。
- SNN-V 评测工具、在线 A/B 报告与 AUC 使用率/Wiki-Hint 指标已实现；`hint_id` 精确归因已补。SNN relatedness 权重默认 0.37。
- LLM 提炼与语义 Embedding 是可选能力；确定性提取与哈希嵌入只是开发回退。
- PostgreSQL 共用同一套可移植 schema（含 `BLOB → BYTEA` 方言改写），已有 PG CI 与集成测试（`POSTGRES_DSN`）；`sean-migrate` 可将现有 SQLite 数据迁移到 PostgreSQL。
- OSS 归档仅预留配置与接口，当前版本未真实对接 OSS，不会发起 OSS 网络请求；`oss` 模式下审计归档会明确失败且保留审计行。
- R-08 已统一 LLM 预算记账（蒸馏、冲突裁决、Wiki-M、taxonomy；失败/重试按用量或估算计入、缓存命中不计 provider token），并支持每日调用上限与项目/知识域 token 上限；会话断路器覆盖蒸馏、`propose_knowledge` 与观察期晋升（有 session 时）。预算计数在多实例部署下非严格原子。R-09 默认缺号策略为 `wait`，`skip` 仍可显式选择。R-11 在未传 `session_id` 时 fail-safe 仅返回 active 知识并标记 `degraded`。Wiki-M 已支持七类 Patch（Create/Update/Link/Correct/Conflict/Expire/Merge）、影响面分析、乐观锁与回滚；完整 run 级 API/Web 运维视图仍为简化实现。动态 `role_binding` 已接入运行时；HTTP `propose_knowledge` 仍只写入 Key 自身 ACL。R-05/R-12 的 PostgreSQL 端到端实测仍暂缓；备份恢复流程见[维护与恢复](#维护与恢复)。

<br/>

## Contributing

欢迎提 Issue 和 PR。发布步骤与发布说明口径见 [RELEASING.md](RELEASING.md)。本仓库只包含工程代码、测试、运行时配置和开发进度记录；技术设计、需求简报、架构图和设计与实现映射保存在本仓库之外，不得提交或推送到这里。请让设计副本留在 PR 之外，并在提交前运行上面的 Go 与 Python 检查。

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
