# SEAN documentation

SEAN — Spiking Emergence Associative Network — is an open-source shared memory service for AI agents. If you just want to run it, start with the [Quickstart](../README.md#quickstart).

## Start here

| Document | What it answers |
| --- | --- |
| [Compare: where SEAN fits](compare.md) | How SEAN relates to personal memory libraries, document RAG, `CLAUDE.md` / `AGENTS.md`, and MCP memory servers |
| [Status and limitations](status.md) | What works today, what is not available yet, and the status of SNN evaluation |
| [Licensing FAQ](licensing-faq.md) | AGPL-3.0-or-later in plain language, and when a commercial license may be needed |
| [Quickstart](../README.md#quickstart) | Docker quickstart, plus local source build and install notes in the README |

## Using SEAN

- [Attach agents (MCP)](../README.md#attach-agents-mcp) — Streamable HTTP, stdio, and client recipes
- [Cursor and Cline MCP setup](integrations/cursor-cline-mcp.md) — tested Streamable HTTP recipes for Cursor CLI and Cline CLI
- [Antigravity, Gemini CLI and Muse Code](integrations/antigravity-gemini-muse-mcp.md) — MCP and turn-end recipes; Antigravity/Muse use optional Agent adapters (manual start/stop in the sidebar)
- [HTTP API](../README.md#http-api) — search, recall, turn conclusions, feedback, and admin endpoints
- [Configuration](../README.md#configuration) — environment variables and runtime configuration
- [Agent usage contract](../SEAN_AGENT_USAGE.md) — how agents are expected to search, propose, and give feedback
- [DSH turn-hook integration](../integrations/dsh-turn-hook/README.md) — per-turn capture for DeepSeek Harness
- [Evaluation artifacts](../data/eval/snn-v/README.md) — SNN-V format notes and the provisional usage baseline

## Project

- [Changelog](../CHANGELOG.md) · [v1.4.0 release](https://github.com/Jarcem/SEAN/releases/tag/v1.4.0) · [Roadmap](../README.md#roadmap)
- [Contributing](../README.md#contributing) · [Commercial licensing](../COMMERCIAL.md)

## 中文文档

- [文档索引](README.zh-CN.md)
- [对比：SEAN 适合放在哪](compare.zh-CN.md)
- [状态与边界：现在还没做什么](status.zh-CN.md)
- [许可证 FAQ](licensing-faq.zh-CN.md)

---

*Last reviewed: 2027-01-02 · applies to v1.6.0*
