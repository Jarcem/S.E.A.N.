# SEAN v1.1.2 — WebUI 更新提示链接修复与文档同步 / WebUI update-notice link fix and documentation sync

## English

**SEAN v1.1.2** is a patch release on top of v1.1.1. It restores the monitor's update-notice link so it opens the published GitHub Release, and brings the public documentation and DSH turn-hook installation notes in line with the v1.1.1 release.

### Highlights

- **WebUI update-notice Release link fixed** — the monitor status card's “发现新版本 … · 查看 Release” link was built with `el('a', { href: ... })`, but the admin DOM helper intentionally ignores raw `href`/`src` attributes, so the anchor was rendered without a destination. The link now uses the existing `safeLink()` helper and points to the latest release's GitHub `html_url` in a new tab (`rel="noopener noreferrer"`). A regression test in `internal/web` guards this path.
- **DSH turn-hook installation notes** — the README now documents installing the prebuilt `sean-turn-hook-1.1.1.tgz` package from the v1.1.1 release, the source-install command (`dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`), and the official DSH plugin catalog listing. The plugin package itself is unchanged in this release and stays at version 1.1.1.
- **Documentation sync** — README, CHANGELOG, release notes, evaluation CLI help and report text were aligned with the neutral public documentation style; technical boundaries remain documented.

### Upgrade notes

- No database schema, migration, configuration-default or HTTP API changes; v1.1.2 is a drop-in replacement for v1.1.1.
- Existing installations with update checking enabled will see v1.1.2 through GitHub Releases; the check remains read-only and never downloads or installs an update.
- The DSH turn-hook plugin remains version 1.1.1; its package and catalog entry continue to point at the v1.1.1 release asset.

### Download and run

- Linux: `tar -xzf sean-v1.1.2-linux-amd64.tar.gz`, then `chmod +x sean && ./sean`.
- Windows: unzip `sean-v1.1.2-windows-amd64.zip` and run `sean.exe` (or use `sean-v1.1.2-windows-amd64.exe` directly).
- DSH turn-hook plugin: install `sean-turn-hook-1.1.1.tgz` from the [v1.1.1 release](https://github.com/Jarcem/SEAN/releases/tag/v1.1.1), or install from source with `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`.
- First startup prints the bootstrap admin key; open `http://<host>:8000/admin/` and sign in. Data defaults to `data/`.
- `SHA256SUMS.txt` lists the SHA-256 digest of every asset.

## 中文

**SEAN v1.1.2** 是 v1.1.1 之上的补丁版本，修复监控页更新提示的 Release 链接，并同步公开文档与 DSH turn-hook 安装说明。

### 亮点

- **修复 WebUI 更新提示的 Release 链接** — 监控服务状态卡中「发现新版本 … · 查看 Release」原先通过 `el('a', { href: ... })` 构造，但管理端 DOM 辅助函数为安全起见会忽略裸 `href`/`src` 属性，导致锚点没有跳转目标。现改用 `safeLink()`，链接指向最新 Release 的 GitHub `html_url`，在新标签页打开（`rel="noopener noreferrer"`）；`internal/web` 增加回归测试守护该路径。
- **DSH turn-hook 安装说明** — README 补充 v1.1.1 release 的预构建包 `sean-turn-hook-1.1.1.tgz`、源码安装命令（`dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook`）与官方 DSH 插件目录说明。插件包本身本次未变，仍为 1.1.1。
- **文档同步** — README、CHANGELOG、发布说明、评测 CLI 帮助与报告文本统一为中性公开表述；技术边界仍保留。

### 升级说明

- 无数据库 schema、迁移、配置默认值或 HTTP API 变化；v1.1.2 是 v1.1.1 的直接替换版本。
- 已启用更新检查的现有安装会通过 GitHub Releases 看到 v1.1.2；该检查仍为只读，不会下载或安装更新。
- DSH turn-hook 插件仍为 1.1.1；其安装包与官方目录条目继续指向 v1.1.1 的 Release 资产。

### 下载与运行

- Linux：`tar -xzf sean-v1.1.2-linux-amd64.tar.gz`，然后 `chmod +x sean && ./sean`。
- Windows：解压 `sean-v1.1.2-windows-amd64.zip` 并运行 `sean.exe`（或直接运行 `sean-v1.1.2-windows-amd64.exe`）。
- DSH turn-hook 插件：可从 [v1.1.1 release](https://github.com/Jarcem/SEAN/releases/tag/v1.1.1) 安装 `sean-turn-hook-1.1.1.tgz`，或使用 `dsh plugin --profile web add github:Jarcem/SEAN#path:/integrations/dsh-turn-hook` 从源码安装。
- 首次启动会打印 bootstrap admin key；打开 `http://<host>:8000/admin/` 登录；数据默认在 `data/`。
- `SHA256SUMS.txt` 提供每个资产的 SHA-256 摘要。
