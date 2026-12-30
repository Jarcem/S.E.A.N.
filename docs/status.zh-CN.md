# 状态与边界

> 最后更新：2026-12-31 · 适用于 v1.4.0

SEAN 是一个早期、仍在积极开发的开源项目。本页公开列出「现在能用什么」和「还没做什么」。如果某篇发布稿、功能表或评论区与本页不一致，**以本页为准**。

## 一览

| 领域 | 状态 | 这意味着什么 |
| --- | --- | --- |
| 记忆闭环——每轮结论 → 提炼 → 质量门 → 发布 → 检索 | **可用** | `POST /api/events/turn-concluded`、`search_knowledge`、`propose_knowledge`、`search_feedback`；未配置 LLM 时走确定性回退。 |
| MCP 与 HTTP API | **可用** | Streamable HTTP `/mcp`、本地 `-stdio`，以及普通 HTTP 的检索、召回、反馈、导入与管理接口。 |
| 证据约束的发布与复核 | **可用** | 证据校验、质量门、复核工单、观察期、发布熔断、冲突 / 去重 / 过期治理。 |
| 版本、回滚与审计 | **可用** | Git 化 LLM-Wiki、带分块快照的知识版本链、回滚、只追加审计。 |
| 跨平台 turn-end 采集（v1.3.0） | **可用** | 纯标准库采集器 + 各平台 hook：Claude Code、Codex CLI、Cursor、Cline、OpenCode、Amp 等；fail-open，覆盖率上报可选。见 [integrations/agent-turn-hook](../integrations/agent-turn-hook/README.md)。 |
| 访问控制 | **可用** | API Key 绑定角色、scope 与 ACL 策略；检索前过滤；管理端登录锁定与限流。 |
| 管理控制台 | **可用** | 由 Go 二进制直接托管的无构建监控与配置界面：首屏 12 个 KPI、8 个质量环、6 个系统环与 7 个系统数字，明细分组覆盖最近运行、traces 与审计；配置工作区为 5 个 Tab（13 个配置组、121 个字段），支持搜索、未保存守卫、响应式布局（390 px 宽无横向溢出）与基础键盘/ARIA 无障碍；紧凑的全局横幅在所有管理端页面展示 Embedding 重建状态。 |
| 存储与部署 | **可用** | 默认 SQLite + LanceDB，可选 PostgreSQL；Docker 单容器；Windows / Linux / macOS 发布包。存储增长由单行周期任务 + 租约、脏集增量索引对账、LanceDB 单次提交与周期维护、gzip 备份与份数/总量裁剪、Embedding 重建状态机和 `sean maintenance` 命令约束；LanceDB 是派生索引、可重建，不包含在数据库备份中。 |
| SNN 启发激活层 | **预览 / 可选** | 已实现、可配置，但离线评测仍是初步结果。不要只为 SNN 选择 SEAN。 |
| 代码检索与变更影响分析 | **还没有（M2）** | `search_code`、`analyze_change_impact` 已声明，当前返回 `E3001`。 |
| 托管 SaaS / 公开在线 demo | **还没有** | 仅自托管。有 15 秒预告片与 Docker 快速开始，但没有在线可玩实例。 |
| 预构建容器镜像 | **还没有** | `docker compose up --build` 本地构建。Release 压缩包只含 Go 服务端；默认检索路径仍需要仓库里的 Python Worker。 |
| 高可用 / 集群 | **还没有** | v1.4.0 是单应用容器 + 嵌入式存储 + 本地 Python Worker，没有 HA 或横向扩展方案。 |
| 稳定 API / 弃用策略 | **还没有** | 早期项目：次版本之间接口与配置可能变化。生产试用请固定 release tag。 |
| 维护 | **单一维护者** | 当前仓库由一位维护者维护，支持与审核都是尽力而为。 |

## 这里的「可用」指什么

「可用」表示该能力在 v1.4.0 中存在，并在不同程度上被 Go 测试、CI 流程或文档中的手工检查覆盖。它**不**代表安全审计、合规认证、生产 SLA，也不代表已经在较大规模上验证过。请按你自己的威胁模型和故障要求评估。

## 现在还没做什么

### 代码检索与变更影响工具（M2）

`search_code` 与 `analyze_change_impact` 已在 MCP 接口中声明，属于后续工作；当前调用返回 `E3001`。v1.4.0 没有代码索引或仓库图谱能力。已交付的范围是记忆闭环——通过 MCP 共享带证据的结论。

### 托管服务与可交互 demo

没有托管版 SEAN，也没有多租户 SaaS。要运行 SEAN，请在自己的机器或基础设施上部署。[README](../README.zh-CN.md) 提供 15 秒预告片与 Docker 快速开始；更完整的产品演示仍在计划中，目前没有可交互的在线 demo。

### 预构建容器镜像

仓库尚未向镜像 registry 发布镜像。`docker compose up --build` 会在本地同时构建 Go 服务与 Python Worker。GitHub Release 压缩包只含 Go 服务端二进制；默认的 `lancedb` 后端仍需要 Python Worker 依赖（见 [快速开始](../README.zh-CN.md#quickstart)）或外部 Worker。

### 高可用、集群与横向扩展

SEAN v1.4.0 是一个应用容器 + 嵌入式 SQLite/LanceDB + 本地 Python Worker。支持 PostgreSQL 作为可选的业务数据库，但没有文档化的 HA 拓扑、复制方案或横向扩展基准。不要假设它具备分布式保证。

### 稳定的公开 API

项目仍在快速推进。MCP 工具名与核心 HTTP 路径会尽量保持稳定，但管理 API、配置字段与内部 schema 可能在次版本之间变化。如果在共享环境中试用，请固定 release tag。

### 企业特性

SSO 列在后续（M3+）计划里，尚未实现。没有内置计费、租户开通或合规包。审计日志、角色 / scope / ACL、限流与备份工具是已有能力；请把它们当作工程控制，而不是合规认证。

### 文档客户端之外的集成

MCP 接口面向任何会说 MCP 的客户端；README 提供了 Claude Code、Codex 与 DeepSeek Harness（DSH）的 MCP 接入说明。v1.4.0 包含跨平台 turn-end 采集器与各平台 hook 配置，覆盖 Claude Code、Codex CLI、Gemini CLI、Qwen Code、Cursor / Grok Build、Trae、WorkBuddy / CodeBuddy、Windsurf、Kiro、Cline、GitHub Copilot CLI、OpenCode、Amp，以及 Aider / Roo Code / Zed 的 wrapper 兜底。该采集器只负责 turn-end 采集；其它客户端的 MCP 配置可能可用，但并未全部测试，欢迎用 issue 或 discussion 反馈。

## SNN 评测到了哪一步

SNN 启发激活层是一个可选的检索组件，**目前不是经过验证的性能优势**。

- 仓库里的 [SNN-V 评测说明](../data/eval/snn-v/README.md) 描述了离线评测格式与一份 **provisional** 使用基线。
- 这份基线是一份稀疏的参考快照，不是有代表性的生产测量，也不是对混合检索的对照实验。
- 因此我们不会宣传「SNN 提升 X% 召回」这类结论。需要答案，请在你的数据上做可复现评测；愿意公开的话，欢迎提交带数据集、基线、方法与失败案例的 PR。
- 在那之前，选择 SEAN 的理由是治理路径——证据、复核、ACL、版本、回滚与审计——而不是激活层。

## 稳定性与支持

- **早期项目。** 请预期粗糙边缘，尤其是上手体验、文档和边界错误提示。
- **尽力支持。** 一位维护者处理 issue 与 PR；没有 SLA 或付费支持。
- **数据留在你的基础设施上。** SEAN 是自托管的；数据库和模型端点由你控制。服务保存什么见 [FAQ](../README.zh-CN.md#faq) 与配置说明。
- **备份你的数据。** 如果往 SEAN 里放重要内容，请使用内置备份 / 导出工具，并验证恢复流程。
- **Bug 与问题**通过 GitHub Issues 和 Discussions 反馈。对于你认为安全敏感的问题，请不要公开可直接利用的细节。

## 如何验证这些说法

```powershell
go test ./...
go vet ./...
.\.venv\Scripts\python.exe -m pytest python\tests -q
.\.venv\Scripts\python.exe python\tests\smoke_test.py
```

另见 [README 的开发进度](../README.zh-CN.md#roadmap)、[CHANGELOG](../CHANGELOG.md) 和 [v1.4.0 Release](https://github.com/Jarcem/SEAN/releases/tag/v1.4.0)。如果你发现本页某条说法已经与现实不符——无论是高估还是低估——欢迎开 issue 指正。

---

*另见：[对比](compare.zh-CN.md) · [许可证 FAQ](licensing-faq.zh-CN.md) · [English](status.md)*
