# SEAN v1.1.1 — 仓库迁移、CI 与置信度配置修复 / Repository move, CI and confidence-config fixes

## English

**SEAN v1.1.1** is a patch release on top of v1.1.0. It contains no new product scope beyond the fixes and compatibility updates accumulated since v1.1.0: the repository rename and Go module path migration, the GitHub Actions repair for SHA-256 repositories, DSH 0.4.0-rc.1 turn-hook compatibility, and the MVP/Wiki-M dynamic confidence-configuration fix.

### Highlights

- **Repository renamed to `Jarcem/SEAN`** — the public repository moved from `Jarcem/S.E.A.N.` to [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN). README clone/build instructions, release/download links and documentation now use the new URL. The Go module path is now `github.com/Jarcem/SEAN`; v1.1.1 is the first tagged release using it, and `go install github.com/Jarcem/SEAN/cmd/sean@latest` resolves to this release.
- **Update check uses the new endpoint** — v1.1.1 binaries default to `https://api.github.com/repos/Jarcem/SEAN/releases/latest`. The v1.1.0 assets remain unchanged and embed the old endpoint; GitHub redirects that API path (301) to the renamed repository, so existing installations continue to work.
- **GitHub Actions fixed for SHA-256 repositories** — the repository uses the SHA-256 object format; `actions/checkout@v4` initialized a SHA-1 repository and all jobs failed during checkout. `ci.yml` and `pg-ci.yml` now use `actions/checkout@v7`, `actions/setup-go@v7` and `actions/setup-python@v7`; `pg-ci` reads `go-version-file: go.mod` (Go 1.27.3). Both workflows pass on v1.1.1.
- **DSH 0.4 turn-hook compatibility** — `integrations/dsh-turn-hook` now declares `engines.dsh: ^0.4.0-rc.1` (previously `^0.3.0-rc.4`) so the plugin loads on DSH 0.4.0-rc.1. The hook surfaces (`session/event`, `session/disposed`, event shapes, `ctx.logger`) are unchanged; no runtime code change was required. The plugin is published as a prebuilt package, `sean-turn-hook-1.1.1.tgz`, among this release's assets (digest in `SHA256SUMS.txt`).
- **MVP confidence settings now reach default Wiki-M gates** — for a knowledge domain without a saved Wiki maintenance plan, the Wiki-M risk policy `min_confidence` now falls back to the MVP `reusable_min_confidence` (default 0.7; 0 disables the confidence floor). A saved per-domain plan keeps its own `risk_policy.min_confidence` and overrides the fallback. New Wiki plan forms prefill `min_confidence` from the current MVP value, and review-ticket reasons identify the Wiki-M risk policy, knowledge domain and whether a saved or default plan applied.
- **Explicit zero config values persist** — `ParseMVPConfig` now applies defaults only when a field is absent, so explicit zeros saved from the Web UI (`reusable_min_confidence`, `hybrid_default_valid_days`, `wiki_hint_limit`, `wiki_hint_summary_chars`) survive reloads and restarts instead of reverting to defaults.

### Upgrade notes

- **Existing open review tickets are not auto-closed**; tickets created before a threshold change remain for manual review, and the changed threshold applies to tickets generated afterwards.
- If a knowledge domain already has a saved Wiki maintenance plan, its `risk_policy.min_confidence` still takes precedence over the MVP setting; edit that plan (or delete it to use the MVP fallback). The ticket reason now tells you which source was used.
- Database schema is unchanged from v1.1.0; startup migrations remain idempotent. Model and storage credentials are not shipped; configure them after upgrading as before.
- DSH plugin compatibility is a declared engines range; verify the plugin in the target DSH profile as usual.

### Download and run

- Linux: `tar -xzf sean-v1.1.1-linux-amd64.tar.gz`, then `chmod +x sean && ./sean`.
- Windows: unzip `sean-v1.1.1-windows-amd64.zip` and run `sean.exe` (or use `sean-v1.1.1-windows-amd64.exe` directly).
- DSH turn-hook plugin: install the prebuilt `sean-turn-hook-1.1.1.tgz` attached to this release, or install from source with `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`.
- First startup prints the bootstrap admin key; open `http://<host>:8000/admin/` and sign in. Data defaults to `data/`.
- `SHA256SUMS.txt` lists the SHA-256 digest of every asset.

## 中文

**SEAN v1.1.1** 是 v1.1.0 之上的补丁版本，汇总 v1.1.0 之后的修复与兼容性更新：仓库更名与 Go module path 迁移、SHA-256 仓库的 GitHub Actions 修复、DSH 0.4.0-rc.1 turn-hook 兼容，以及 MVP/Wiki-M 置信度动态配置修复；不包含新的产品范围。

### 亮点

- **仓库更名为 `Jarcem/SEAN`** — 公开仓库由 `Jarcem/S.E.A.N.` 迁移到 [`Jarcem/SEAN`](https://github.com/Jarcem/SEAN)。README 的克隆/构建说明、Release/下载链接和文档已切换至新地址；Go module path 改为 `github.com/Jarcem/SEAN`，v1.1.1 是首个使用新路径的正式 tag，`go install github.com/Jarcem/SEAN/cmd/sean@latest` 现解析到本版本。
- **更新检查使用新端点** — v1.1.1 二进制默认请求 `https://api.github.com/repos/Jarcem/SEAN/releases/latest`。v1.1.0 资产保持不变、仍内嵌旧端点；GitHub 会把旧 API 路径 301 重定向到新仓库，已有安装可继续工作。
- **修复 SHA-256 仓库的 GitHub Actions** — 仓库使用 SHA-256 对象格式，旧 `actions/checkout@v4` 按 SHA-1 初始化仓库导致所有 job 在 checkout 阶段失败。`ci.yml` 与 `pg-ci.yml` 现使用 `actions/checkout@v7`、`actions/setup-go@v7`、`actions/setup-python@v7`；`pg-ci` 读取 `go-version-file: go.mod`（Go 1.27.3）。两条工作流在 v1.1.1 上均通过。
- **DSH 0.4 Hook 兼容** — `integrations/dsh-turn-hook` 将 `engines.dsh` 从 `^0.3.0-rc.4` 放宽为 `^0.4.0-rc.1`，使插件可在 DSH 0.4.0-rc.1 加载；hook 使用的接口（`session/event`、`session/disposed`、事件形状、`ctx.logger`）无变化，无需改运行时代码。插件以预构建包 `sean-turn-hook-1.1.1.tgz` 随本 Release 附件发布（摘要见 `SHA256SUMS.txt`）。
- **MVP 置信度设置作用于默认 Wiki-M 闸门** — 未保存 Wiki 维护计划的知识域，其风险策略 `min_confidence` 现回退到 MVP `reusable_min_confidence`（默认 0.7；0 表示不设下限）。已保存的知识域计划仍以自身 `risk_policy.min_confidence` 覆盖回退值。新建 Wiki 计划表单用当前 MVP 值预填 `min_confidence`；复核工单原因会标明 Wiki-M 风险策略、知识域以及使用的是已保存计划还是默认计划。
- **显式零值配置持久化** — `ParseMVPConfig` 仅在字段缺失时套默认值，从 WebUI 显式保存的 `0`（`reusable_min_confidence`、`hybrid_default_valid_days`、`wiki_hint_limit`、`wiki_hint_summary_chars`）在重载/重启后不再被重置为默认值。

### 升级说明

- **已有未关闭的复核工单不会自动关闭**；阈值变更前已生成的工单仍需人工复核，新阈值作用于之后生成的工单。
- 若知识域已保存 Wiki 维护计划，其 `risk_policy.min_confidence` 仍优先于 MVP 设置；请编辑该计划（或删除计划以使用 MVP 回退）。工单原因会标明实际使用的来源。
- 数据库 schema 与 v1.1.0 相同，启动迁移保持幂等；模型与存储凭据不随版本发布，升级后按原方式配置。
- DSH 插件兼容为 `engines` 范围调整；按常规在目标 DSH profile 中验证插件即可。

### 下载与运行

- Linux：`tar -xzf sean-v1.1.1-linux-amd64.tar.gz`，然后 `chmod +x sean && ./sean`。
- Windows：解压 `sean-v1.1.1-windows-amd64.zip` 并运行 `sean.exe`（或直接运行 `sean-v1.1.1-windows-amd64.exe`）。
- DSH turn-hook 插件：可安装本 Release 附件 `sean-turn-hook-1.1.1.tgz`，或使用 `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook` 从源码安装。
- 首次启动会打印 bootstrap admin key；打开 `http://<host>:8000/admin/` 登录；数据默认在 `data/`。
- `SHA256SUMS.txt` 提供每个资产的 SHA-256 摘要。
