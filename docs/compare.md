# Compare: where SEAN fits

> Last reviewed: 2026-12-30. This is a positioning guide, not an exhaustive feature audit. Adjacent projects evolve quickly; check their current documentation before choosing. Nothing here says SEAN is better than another project — most of the time, a different tool is the right answer.

## The short version

SEAN is a narrow bet: **teams running several AI agents — and more than one teammate — need one place for distilled conclusions with evidence, permissions and a way to undo them.** It is not trying to replace personal memory libraries, document RAG systems, or repository convention files.

| Your main need | Start with | Where SEAN stands |
| --- | --- | --- |
| Personal memory inside one app or for one user | mem0, Letta, Zep, Cognee, Basic Memory, and similar projects | They usually have broader integration ecosystems and manage per-user memory. SEAN is built around sharing and governance, not personalization. |
| Q&A over documents, pages and spreadsheets | A document RAG stack or knowledge tool | SEAN ingests sources to ground conclusions with evidence. It is not a document-chat product. |
| Stable repo rules and coding conventions | `CLAUDE.md` / `AGENTS.md` | Simple, Git-versioned and effective. SEAN does not replace them and does not silently inject instructions. |
| Shared, evidence-backed conclusions across agents and teammates, with ACLs, versioning, rollback and audit, self-hosted over MCP | SEAN | This is the job SEAN is designed for. |

## Examples in the same neighborhood

This list is not exhaustive, not a ranking and not an endorsement. Descriptions are deliberately high-level; verify details in each project's current documentation.

- **[mem0](https://github.com/mem0ai/mem0)** — a memory layer for AI apps and agents, with open-source and hosted offerings. Often used for personalization and per-user memory.
- **[Zep](https://github.com/getzep/zep) / [Graphiti](https://github.com/getzep/graphiti)** — temporal knowledge-graph memory for agents; Graphiti is the open-source graph engine associated with Zep.
- **[Letta](https://github.com/letta-ai/letta)** — stateful agents and memory management (the MemGPT lineage), with an agent framework around it.
- **[Cognee](https://github.com/topoteretes/cognee)** — a memory engine / knowledge-graph pipeline for AI agents and applications.
- **[Basic Memory](https://github.com/basicmachines-co/basic-memory)** — a local, Markdown-based knowledge graph that agents (often Claude) can use over MCP; commonly a personal workflow.
- **MCP memory servers** — a broad family of smaller, local-first servers in the [MCP ecosystem](https://modelcontextprotocol.io). Many fit single-user or single-client workflows well.

## How SEAN is different

| Dimension | SEAN's approach |
| --- | --- |
| Unit of memory | A distilled conclusion with evidence — not a raw transcript and not an arbitrary document chunk. |
| Sharing boundary | Multiple agents and teammates share one store; access is scoped by API key → role / scopes → ACL. |
| Publication path | Evidence-gated quality control, review queue, observation window, conflict / dedupe / expiry handling and a publish circuit breaker. |
| Provenance | Evidence is verified against stored chunks, source documents or turn digests and travels with the knowledge record. |
| Reversibility | Git-backed LLM-Wiki, knowledge version chain, rollback and an append-only audit trail. |
| Retrieval | Hybrid vector + BM25 search with an optional SNN-inspired activation layer over a weighted knowledge graph. |
| Deployment | Self-hosted in one Docker container by default; SQLite + LanceDB embedded; PostgreSQL optional; MCP endpoint and stdio mode. |
| Retrieval is explicit | Agents call `search_knowledge`; SEAN does not automatically inject raw sessions, knowledge bodies or citable evidence into prompts. |

## What SEAN deliberately does not do

- It is **not a personal memory product** for a single app; personal memory libraries are the better fit there.
- It is **not a document chatbot or a general RAG UI**; document parsing exists to give conclusions evidence.
- It is **not an agent framework or workflow suite**; it sits next to any MCP-speaking agent.
- It is **not a code-intelligence tool** today. `search_code` and `analyze_change_impact` are declared for M2 and currently return `E3001`.
- It is **not a hosted SaaS** today; you run it on your own infrastructure.
- It is **not a distributed cluster**; v1.3.0 is a single application container with embedded storage and a local Python worker.
- It is **not a general-purpose temporal graph query engine**; its conflict, claim and association structures serve memory retrieval and publication governance.

## Where SEAN is weaker today

Being honest about this matters more than a feature table:

- **Smaller ecosystem.** Fewer integrations, SDKs and community examples than the established memory projects.
- **No managed hosting or public demo.** You have to bring a container runtime and, for the default retrieval path, Python with Docling/LanceDB.
- **SNN is research-stage.** The activation layer is optional and its offline evaluation is provisional; it is not yet a reason to choose SEAN on its own.
- **No code index yet.** M2 tools are declared but not enabled.
- **Early interfaces.** APIs and configuration may change between minor releases.
- **Single maintainer.** Support and review are best-effort.

For the full list, see [Status and limitations](status.md).

## Questions worth asking before choosing

1. **Who shares the memory** — one user and one app, or several agents and teammates?
2. **Does a conclusion need provenance** and a human review path, or is approximate recall enough?
3. **Who can read what**, and is access filtered before retrieval rather than after?
4. **How do you undo a bad memory** — versioning, rollback, audit, expiry?
5. **Where must data live**, and which LLM / embedding endpoints are allowed?
6. **What does the license require** in your intended deployment? See [Licensing FAQ](licensing-faq.md).
7. **Which missing pieces block you today** — code search, hosted service, HA, an integration you already use?

---

*See also: [Status and limitations](status.md) · [Licensing FAQ](licensing-faq.md) · [中文版](compare.zh-CN.md)*
