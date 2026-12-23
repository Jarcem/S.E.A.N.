# SEAN v1.0.1 — Wiki-Hint + Knowledge-QC + Web Editing / 补丁版本

## English

**SEAN v1.0.1** is a patch release on top of v1.0.0. It implements:

1. **Wiki-Hint (narrow exception, default on)** — `POST /api/agent/wiki-hint` returns a small set of non-citable Wiki summary hints (title + ≤120-char summary + `knowledge_id`, ACL-filtered, no body/evidence). Agents learn that the knowledge base contains an item *before* they decide whether to call `search_knowledge`. Hints are recorded in a dedicated `wiki_hint_event` table and never count as a retrieval.
2. **Knowledge-QC reusability gate** — distillation classifies each turn as a reusable conclusion vs. transient process/chat content; non-reusable turns are discarded and never create knowledge. Without a confident LLM verdict the item is held as `provisional` instead of auto-published. Auto-distilled knowledge carries a default validity window (`hybrid_default_valid_days=30`).
3. **Manual Web editing / deletion** — `PATCH /api/admin/knowledge/{id}` edits title/summary/project/domain/`valid_to`; `POST /api/admin/wiki/{id}/edit` edits an LLM-Wiki node (title + summary) as a new git commit. The admin UI adds edit/delete for knowledge and edit for Wiki pages.
4. **DSH turn hook** — `minChars` 40 → 120, and only a bounded candidate conclusion (≤2000 chars) is posted.

### New configuration (defaults)

- `wiki_hint_enabled=true`, `wiki_hint_limit=3`, `wiki_hint_summary_chars=120`
- `reusable_min_confidence=0.7`, `hybrid_default_valid_days=30`

### Upgrade

- The database upgrade runs automatically on startup (new tables `wiki_summary_card` and `wiki_hint_event`). Back up `data/sean.db` first.
- Windows: replace `sean.exe`; Linux: replace the `sean` binary.

## 中文

**SEAN v1.0.1** 是 v1.0.0 之上的补丁版本，包含：

1. **Wiki-Hint（窄例外，默认开启）**：新增 `POST /api/agent/wiki-hint`，只返回不可引用的 Wiki 概要提示（标题 + ≤120 字摘要 + `knowledge_id`，经 ACL 过滤，无正文/证据）。模型在决定是否调用 `search_knowledge` 前即可知道知识库存在相关内容；提示写入独立的 `wiki_hint_event`，不计入检索。
2. **Knowledge-QC 可复用性闸门**：蒸馏判定每轮是「可复用结论」还是「临时过程/聊天」，不可复用者直接丢弃、不建知识；无高置信 LLM 结论时只建 `provisional` 不自动发布；自动蒸馏知识带默认有效期（`hybrid_default_valid_days=30`）。
3. **Web 人工编辑/删除**：`PATCH /api/admin/knowledge/{id}` 编辑标题/摘要/项目/知识域/有效期；`POST /api/admin/wiki/{id}/edit` 以新 git 提交编辑 LLM-Wiki 节点（标题 + 摘要）。管理端 UI 增加知识与 Wiki 的编辑/删除入口。
4. **DSH turn hook**：`minChars` 40 → 120，只提交受限候选结论（默认 ≤2000 字）。

### 新增配置（默认值）

- `wiki_hint_enabled=true`、`wiki_hint_limit=3`、`wiki_hint_summary_chars=120`
- `reusable_min_confidence=0.7`、`hybrid_default_valid_days=30`

### 升级

- 启动时自动升级数据库（新增 `wiki_summary_card`、`wiki_hint_event` 两张表）。升级前先备份 `data/sean.db`。
- Windows：替换 `sean.exe`；Linux：替换 `sean` 二进制。
