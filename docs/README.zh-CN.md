# SEAN 文档

SEAN（Spiking Emergence Associative Network）是面向 AI Agent 的开源共享记忆服务。如果你只想先跑起来，直接看 [快速开始](../README.zh-CN.md#quickstart)。

## 从这里开始

| 文档 | 回答什么问题 |
| --- | --- |
| [对比：SEAN 适合放在哪](compare.zh-CN.md) | 和个人记忆库、文档 RAG、`CLAUDE.md` / `AGENTS.md`、MCP 记忆服务分别是什么关系 |
| [状态与边界](status.zh-CN.md) | 现在能用什么、还没做什么、SNN 评测到哪一步 |
| [许可证 FAQ](licensing-faq.zh-CN.md) | 用人话解释 AGPL-3.0-or-later，以及什么时候可能需要商业授权 |
| [快速开始](../README.zh-CN.md#quickstart) | Docker 快速开始，以及 README 中的本地源码构建与安装说明 |

## 使用 SEAN

- [Agent 接入（MCP）](../README.zh-CN.md#attach-agents-mcp)——Streamable HTTP、stdio 与各客户端配置
- [Cursor 与 Cline MCP 接入](integrations/cursor-cline-mcp.zh-CN.md)——已实测的 Cursor CLI 与 Cline CLI Streamable HTTP 配方
- [Antigravity、Gemini CLI 与 Muse Code 接入](integrations/antigravity-gemini-muse-mcp.zh-CN.md)——MCP 与 turn-end 配方；Antigravity/Muse 使用侧边栏可手动启停的 Agent 适配器
- [HTTP API](../README.zh-CN.md#http-api)——检索、召回、每轮结论、反馈与管理接口
- [配置](../README.zh-CN.md#配置)——环境变量与运行期配置
- [Agent 使用约定](../SEAN_AGENT_USAGE.md)——Agent 应如何检索、提交和反馈
- [DSH turn-hook 集成](../integrations/dsh-turn-hook/README.md)——DeepSeek Harness 的每轮自动采集
- [评测产物](../data/eval/snn-v/README.md)——SNN-V 格式说明与 provisional 使用基线

## 项目

- [更新日志](../CHANGELOG.md) · [v1.4.0 Release](https://github.com/Jarcem/SEAN/releases/tag/v1.4.0) · [Roadmap](../README.zh-CN.md#roadmap)
- [参与贡献](../README.zh-CN.md#contributing) · [商业授权](../COMMERCIAL.md)

## English docs

- [Documentation index](README.md)
- [Compare](compare.md) · [Status and limitations](status.md) · [Licensing FAQ](licensing-faq.md)

---

*最后核对：2027-01-02 · 适用于 v1.6.0*
