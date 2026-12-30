# SEAN v1.2.0 — M1.1-A governance, security, rollback and config hot reload / M1.1-A 治理、安全、回滚与配置热重载

## English

**SEAN v1.2.0** is a minor release on top of v1.1.2. It delivers the M1.1-A engineering closure — human error-citation review, stronger knowledge governance, version rollback, complete erasure/session deletion, input boundaries and an independent feedback permission — and fixes three configuration hot-reload gaps found during full functional testing.

### Highlights

- **Human error-citation review (R-02)** — new `error_citation_review` table and `POST/GET /api/admin/error-citation/reviews` endpoints (JSON or `format=jsonl` for `sean-eval review-report`). Reviews accept only adopted returned items, derive the experiment arm and activation-only flag server-side, and reject self-review. The **Adoption and noise** monitor card now shows overall and on/off error-citation rates and includes a manual review form.
- **Knowledge governance (R-03)** — persisted authority fields (`authority_level`, `authority_reason`), claim fields (`claim_key`, `claim_value`) and conflict lineage (`conflict_state`, `superseded_by`); expanded `authority_rules`; conflict candidates across the same ACL and knowledge domain with same-project priority; rule-based normalization of numbers, units, dates and negations without requiring embeddings; `merge_content` for LLM/human conflict resolution; an `include_expired` admin list flag; and `POST /api/admin/knowledge/{id}/conflict/recheck`.
- **Safe defaults and rollback (R-04)** — the default observation window remains 1h. Every saved knowledge version now snapshots its chunks in `knowledge_version_chunk`. `GET /api/admin/knowledge/{id}/versions` lists history and `POST /api/admin/knowledge/{id}/rollback` restores the target version's title, summary, status, version number and chunks, trims newer versions, re-syncs the search index and LLM-Wiki and writes a `knowledge_version_rollback` audit. The admin console exposes version history with rollback.
- **Retention and erasure (R-05)** — erasing a knowledge item now removes its version snapshots, Wiki read models/drafts/change events, classification, both sides of conflicts, feedback, activation graph entries, search/hint payloads, Wiki page and unreferenced source file. `DELETE /api/admin/sessions/{session_id}` erases session knowledge and artifacts. New `archive_config` with `GET/POST /api/config/archive` reserves OSS archival: `local` (default) works, while `oss` is configured but returns an explicit error instead of performing network I/O or deleting audit rows.
- **Input boundaries and permissions (R-06)** — per-API-key token bucket (QPS/burst) and max concurrency across HTTP and MCP, a per-IP admin limiter, per-IP login-failure lockout, trust-proxy-aware client IP resolution, `Secure` session cookies over TLS or explicit flag, a per-request upload cap, and SSRF-safe downloads that pin validated public IPs at dial time and revalidate redirects. Feedback now has an independent `feedback` Casbin action (`rd-agent`, `reviewer` and `web-user` on `knowledge/*`; admin wildcard; not `maintenance-bot`) while preserving backward-compatible `search` scope mapping.
- **Configuration hot reload fixes** — three gaps were found and fixed in this release:
  1. Changing `backup_interval_hours` or `alert_eval_seconds` now reschedules already-pending backup/alert evaluation jobs instead of waiting for a restart.
  2. Wiki maintenance plans now honor `enabled`, `interval_minutes` and `merge_window_seconds` at runtime (disabled plans skip work, the merge window defers young events, and per-domain last-run gating enforces the interval).
  3. Saving update-check configuration now wakes the background checker immediately and re-arms its timer, so an interval change takes effect without waiting for the old timer.
- **Web UI and DSH plugin** — the admin console adds rollback, error-citation review, archive/OSS reservation and authority/claim/conflict fields. The DSH turn-hook package is bumped to `1.2.0` with its documentation corrected (`minChars` default 120) and its scope clarified; runtime behavior is unchanged. The new API round-trip, scheduler and update-check regression tests run as part of the normal Go test suite in CI.

### Upgrade notes

- `schema_migrations` stays at **v4**. New tables (`knowledge_version_chunk`, `error_citation_review`) are created idempotently by `schema.sql`; new `knowledge` columns are added by the startup migration. No manual migration step is required.
- Knowledge versions created before v1.2.0 have no chunk snapshot. Rolling back to such a legacy version restores its metadata and rebuilds chunk 0 from the restored summary (re-embedded); other current chunks are kept.
- Configuration saves validate, persist and audit as before. Most config groups (MVP, activation, governance, distillation consistency, taxonomy, feedback learning, online experiments, operations, archive, Wiki plans, update checks) apply without a restart. Model and storage config saves still trigger a seamless self-restart; database switches do not migrate data, search-backend switches require a re-index, and OSS archival remains reserved (config/interface only).
- `DELETE /api/admin/knowledge/{id}` is a complete, audited erasure and cannot be undone.
- R-07 (real evaluation set) remains deferred. The DSH turn-hook package attached to this release is `sean-turn-hook-1.2.0.tgz`; source installs track `main`.

### Download and run

All archives and executables are built from tag `v1.2.0` with Go 1.27.3 (`CGO_ENABLED=0`; Linux binaries are statically linked). The originally published amd64 assets are unchanged; Linux x86/arm64, macOS amd64/arm64 and Windows x86/arm64 assets were added after the initial publication.

- Linux: `sean-v1.2.0-linux-amd64.tar.gz` (64-bit x86 / amd64), `sean-v1.2.0-linux-x86.tar.gz` (32-bit x86 / 386), `sean-v1.2.0-linux-arm64.tar.gz` (64-bit ARM). Extract with `tar -xzf <asset>`, then `chmod +x sean && ./sean`.
- macOS: `sean-v1.2.0-macos-amd64.tar.gz` (Intel) and `sean-v1.2.0-macos-arm64.tar.gz` (Apple Silicon). Extract and run `./sean`. These binaries are not Developer ID-signed or notarized; if Gatekeeper blocks the first launch, use right-click → Open or remove the quarantine attribute (`xattr -d com.apple.quarantine ./sean`).
- Windows: `sean-v1.2.0-windows-amd64.exe` / `.zip` (64-bit x86 / amd64), `sean-v1.2.0-windows-x86.exe` / `.zip` (32-bit x86 / 386), `sean-v1.2.0-windows-arm64.exe` / `.zip` (64-bit ARM). Run the executable directly or unzip and run `sean.exe`.
- DSH turn-hook plugin: install `sean-turn-hook-1.2.0.tgz` from this release, or install from source with `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`.
- First startup prints the bootstrap admin key; open `http://<host>:8000/admin/` and sign in. Data defaults to `data/`.
- `SHA256SUMS.txt` lists the SHA-256 digest of every binary archive/executable and the plugin package.

## 中文

**SEAN v1.2.0** 是 v1.1.2 之上的次版本发布，交付 M1.1-A 工程收口——人工错误引用复核、知识治理补强、知识版本回滚、完整擦除与会话删除、输入边界与独立 `feedback` 权限——并修复全功能测试中发现的 3 类配置热重载缺陷。

### 亮点

- **人工错误引用复核（R-02）** — 新增 `error_citation_review` 表与 `POST/GET /api/admin/error-citation/reviews` 接口（JSON，或 `format=jsonl` 供 `sean-eval review-report` 使用）。复核仅接受已采纳（adopted）的返回项，实验臂与 activation-only 由服务端推导，禁止自我复核。**采纳与噪声** 监控卡展示总体与 on/off 错误引用率，并提供人工复核表单。
- **知识治理（R-03）** — 持久化权威字段（`authority_level`、`authority_reason`）、claim 字段（`claim_key`、`claim_value`）与冲突谱系（`conflict_state`、`superseded_by`）；扩展 `authority_rules`；冲突候选限定在同一 ACL 与知识域内并优先同项目；基于规则归一化数字、单位、日期与否定表达（不依赖 embedding）；支持 `merge_content` 供 LLM/人工裁决；管理端列表新增 `include_expired`；新增 `POST /api/admin/knowledge/{id}/conflict/recheck`。
- **安全默认与回滚（R-04）** — 默认观察期保持 1h。每个保存的知识版本都会在 `knowledge_version_chunk` 中快照其分块。`GET /api/admin/knowledge/{id}/versions` 列出历史，`POST /api/admin/knowledge/{id}/rollback` 恢复目标版本的标题、摘要、状态、版本号与分块，裁剪更高版本，重新同步检索索引与 LLM-Wiki，并写入 `knowledge_version_rollback` 审计。管理端提供版本历史与回滚操作。
- **保留与擦除（R-05）** — 擦除知识时会一并清理版本快照、Wiki 读模型/草稿/变更事件、分类、冲突双方、反馈、激活图、检索/提示载荷、Wiki 页面及无引用的来源文件。`DELETE /api/admin/sessions/{session_id}` 擦除会话知识与其产物。新增 `archive_config` 与 `GET/POST /api/config/archive` 预留 OSS 归档：`local`（默认）可用，`oss` 仅保存配置并明确返回错误，不发起网络 I/O，也不删除审计行。
- **输入边界与权限（R-06）** — 覆盖 HTTP 与 MCP 的按 API Key 令牌桶（QPS/burst）与最大并发、按 IP 的管理端限流、按 IP 的登录失败锁定、可信代理感知的客户端 IP 解析、TLS 或显式开关下的 `Secure` 会话 Cookie、单请求上传上限，以及 SSRF 安全下载（拨号时固定已校验的公网 IP，并重新校验重定向）。反馈拥有独立的 `feedback` Casbin 动作（`rd-agent`、`reviewer`、`web-user` 对 `knowledge/*` 生效；admin 通配；`maintenance-bot` 不包含），同时保留向后兼容的 `search` scope 映射。
- **配置热重载修复** — 本次修复 3 类缺陷：
  1. 修改 `backup_interval_hours` 或 `alert_eval_seconds` 后，已入队的备份/告警评估任务会立即重排，不再等待重启或旧周期结束。
  2. Wiki 维护计划在运行时真正执行 `enabled`、`interval_minutes` 与 `merge_window_seconds`：禁用即跳过、合并窗口延迟新事件、按域 last-run 门控间隔。
  3. 保存更新检查配置会立即唤醒后台检查器并重置计时器，修改间隔后无需等待旧计时器到期。
- **WebUI 与 DSH 插件** — 管理端补充回滚、错误引用复核、归档/OSS 预留与权威/claim/冲突字段。DSH turn-hook 包升级到 `1.2.0`，修正文档（`minChars` 默认 120）并明确范围；运行行为未变。新增的 API 往返、调度与更新检查回归测试随 CI 的常规 Go 测试套件运行。

### 升级说明

- `schema_migrations` 保持 **v4**。新表（`knowledge_version_chunk`、`error_citation_review`）由 `schema.sql` 幂等创建；`knowledge` 新列由启动迁移补齐，无需手工迁移。
- v1.2.0 之前保存的知识版本没有分块快照。回滚到此类旧版本时会恢复其元数据并用恢复后的摘要重建 chunk 0（重新计算 embedding），其余当前分块保持不变。
- 配置保存仍会校验、持久化并写审计。多数配置组（MVP、激活、治理、蒸馏一致性、Taxonomy、反馈学习、在线实验、运维、归档、Wiki 计划、更新检查）无需重启即可生效。模型与存储配置保存仍会触发无感自重启；切换数据库不迁移数据，切换检索引擎需重建索引；OSS 归档仍为预留（仅配置与接口）。
- `DELETE /api/admin/knowledge/{id}` 为完整的、带审计的擦除操作，不可撤销。
- R-07（真实评测集）暂缓。本 Release 附带的 DSH turn-hook 包为 `sean-turn-hook-1.2.0.tgz`；源码安装跟踪 `main`。

### 下载与运行

所有归档与可执行文件均由 tag `v1.2.0` 使用 Go 1.27.3 构建（`CGO_ENABLED=0`，Linux 为静态链接）。最初发布的 amd64 资产保持不变；Linux x86/arm64、macOS amd64/arm64 与 Windows x86/arm64 为首次发布后补充。

- Linux：`sean-v1.2.0-linux-amd64.tar.gz`（64 位 x86 / amd64）、`sean-v1.2.0-linux-x86.tar.gz`（32 位 x86 / 386）、`sean-v1.2.0-linux-arm64.tar.gz`（64 位 ARM）；执行 `tar -xzf <资产>` 解压后 `chmod +x sean && ./sean`。
- macOS：`sean-v1.2.0-macos-amd64.tar.gz`（Intel）与 `sean-v1.2.0-macos-arm64.tar.gz`（Apple Silicon）；解压后运行 `./sean`。这些二进制未经 Developer ID 签名或公证；若首次启动被 Gatekeeper 拦截，可右键选择「打开」，或移除隔离属性（`xattr -d com.apple.quarantine ./sean`）。
- Windows：`sean-v1.2.0-windows-amd64.exe` / `.zip`（64 位 x86 / amd64）、`sean-v1.2.0-windows-x86.exe` / `.zip`（32 位 x86 / 386）、`sean-v1.2.0-windows-arm64.exe` / `.zip`（64 位 ARM）；直接运行 exe，或解压后运行 `sean.exe`。
- DSH turn-hook 插件：安装本 Release 的 `sean-turn-hook-1.2.0.tgz`，或使用 `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook` 从源码安装。
- 首次启动会打印 bootstrap admin key；打开 `http://<host>:8000/admin/` 登录；数据默认在 `data/`。
- `SHA256SUMS.txt` 提供每个二进制归档/可执行文件与插件包的 SHA-256 摘要。
