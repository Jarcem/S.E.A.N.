# Cursor 与 Cline MCP 客户端接入配方

将 **Cursor CLI** 与 **Cline CLI** 通过 **Streamable HTTP** 连接到 SEAN 的 MCP 服务。
本文只讲把 SEAN 作为 MCP 服务使用；每轮结束自动采集是另一套集成，见
[`integrations/agent-turn-hook/`](../../integrations/agent-turn-hook/README.md)。
English: [`cursor-cline-mcp.md`](cursor-cline-mcp.md).

## 实测版本与结果

在 macOS arm64 上对本地 **SEAN 1.3.0** 实例实测（测试时使用
`http://127.0.0.1:18030/mcp`，下文配置使用默认的 `http://127.0.0.1:8000/mcp`）。
两个客户端均使用 Streamable HTTP。

| 客户端 | 实测版本 | 结果 |
|---|---|---|
| Cursor CLI（`cursor-agent`，Homebrew cask `cursor-cli`） | `2026.12.29-c9d2c23` | MCP 服务初始化成功；`cursor-agent mcp list-tools sean` 返回 5 个工具，包含 `search_knowledge` 与 `propose_knowledge`。 |
| Cline CLI（npm 包 `cline`） | `3.0.77` | MCP 服务初始化成功；Cline 会话中 `sean__search_knowledge` 返回 `search_id`，`sean__propose_knowledge` 返回 provisional 状态的 `knowledge_id`。 |

本次**没有**实际操作 Cursor 编辑器 / Agents Window 与 Cline VS Code 扩展的界面；
上表只把两个 CLI 作为实测基线。两者均使用下文的 `mcpServers` JSON 配置格式。

## 1. 创建 Agent API Key

1. 打开 SEAN 管理台 `http://<host>:8000/admin/`，进入 **API Key**。
2. 创建一个角色为 **`rd-agent`** 的 Key，选择能覆盖该客户端可读写知识范围的 ACL
   策略，并勾选 **`search`**、**`read`**、**`propose`** scopes。
   不要给 Agent 使用 bootstrap `admin` Key。
3. 创建后立即保存明文 Key（只显示一次），并在客户端进程中导出：

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
```

两个客户端共用同一个 Key。工具调用返回 `401` 表示 Key 缺失、无效或被吊销；返回
`403` 表示缺少权限或 ACL 范围。

## 2. Cursor

### 配置

在项目的 `.cursor/mcp.json`（项目级）或 `~/.cursor/mcp.json`（全局）中写入：

```json
{
  "mcpServers": {
    "sean": {
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer ${env:SEAN_AGENT_KEY}"
      }
    }
  }
}
```

- 远程服务使用 `url` + `headers`；本条目不要设置 `"type": "stdio"`。
- 实测支持 `${env:SEAN_AGENT_KEY}` 变量插值。请在启动 Cursor / `cursor-agent` 前导出
  `SEAN_AGENT_KEY`；如果所用版本不解析该语法，可在用户级配置中写明文 Key，并确保
  该文件不进入 git。

### 验证

在包含 `.cursor/mcp.json` 的项目中执行：

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
cursor-agent mcp enable sean
cursor-agent mcp list-tools sean
```

`mcp enable` 用于批准该服务；未批准时 `cursor-agent mcp list` 会显示
`sean: not loaded (needs approval)`。期望的工具列表：

```text
Tools for sean (5):
- analyze_change_impact ()
- propose_knowledge (...)
- search_code ()
- search_feedback (...)
- search_knowledge (...)
```

`cursor-agent mcp list` 是交互式菜单，需要在 TTY 中使用；脚本中请用 `list-tools`。
工具列表解析可能需要数秒（CLI 会先联系 Cursor 服务），首次调用若看似卡住可重试。

在编辑器 / Agents Window 中，可从 **Customize → MCP** 添加或批准该服务（本次未实际
验证编辑器界面）。

### 测试说明

- 已验证 Cursor CLI 的 MCP 握手与工具发现；由于测试环境没有 Cursor 账号/模型鉴权，
  **没有**执行模型驱动的工具调用。
- 首次 `mcp list` 显示需要批准；执行 `mcp enable sean` 后批准生效。

## 3. Cline

### 配置

**Cline CLI**：编辑 `~/.cline/data/settings/cline_mcp_settings.json`，或用
`CLINE_MCP_SETTINGS_PATH` 指向一个私有文件（本次测试使用该方式）：

```json
{
  "mcpServers": {
    "sean": {
      "type": "streamableHttp",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "disabled": false,
      "autoApprove": []
    }
  }
}
```

- 必须显式设置 `"type": "streamableHttp"`；省略时默认使用旧的 SSE 传输。
- Cline CLI 3.0.77 把 `Authorization` 头作为静态值保存（本次没有使用 `${env:...}`
  插值）。请不要把该文件提交到仓库，并限制权限（`chmod 600`）。
- 也可以用非交互命令添加（已实测）：

```bash
export SEAN_AGENT_KEY="<AGENT_KEY>"
cline mcp add sean http://127.0.0.1:8000/mcp \
  --transport streamableHttp \
  --header "Authorization: Bearer $SEAN_AGENT_KEY" --yes --json
chmod 600 "${CLINE_MCP_SETTINGS_PATH:-$HOME/.cline/data/settings/cline_mcp_settings.json}"
```

  该命令会写入带 `transport` 嵌套层的配置（`mcpServers.sean.transport`），而不是上面
  的扁平结构；两种结构在本次测试中均可正常加载。
- Cline VS Code 扩展请在 **MCP Servers → Configure → Configure MCP Servers** 中
  使用同样的扁平服务结构（本次未实际操作扩展界面）。

### 验证

在受信任的项目目录中执行：

```bash
cline config mcp --json
```

期望看到包含 `"name": "sean"`、`"transportType": "streamableHttp"`、
`"disabled": false` 的条目。若在非交互环境中操作尚未信任的目录，可设置
`CLINE_TRUST_WORKSPACE=1`。

Cline 将 MCP 工具命名为 `<server>__<tool>`，因此 SEAN 工具显示为
`sean__search_knowledge` 与 `sean__propose_knowledge`（另有
`sean__search_feedback`、`sean__analyze_change_impact` 与 `sean__search_code`）。
可用真实会话验证：

```bash
cline --provider <provider> --model <model> --json \
  "Use sean__search_knowledge to search for 'deployment rollback plan', then use sean__propose_knowledge with a short test candidate; report the search_id and knowledge_id."
```

本次测试中，我们用一个本地 OpenAI 兼容的 mock 模型驱动 Cline 依次调用了两个工具：
`search_knowledge` 返回 `search_id: srch_...` 与 `self_reinforcement: "applied"`（新实例
检索结果为 0 条），`propose_knowledge` 返回 `knowledge_id` 与 `status: "provisional"`；
相同的第二次提案被去重。

### 测试说明

- 测试环境中 Cline 内置 provider 返回 `401 Unauthorized`，原因是未登录 Cline 账号。
  这是模型 provider 的问题，不是 MCP 连接问题；配置任意可用的模型 provider 即可运行
  上面的验证提示。
- Cline CLI 3.0.77 中没有 `cline mcp list` 子命令（部分旧文档可能提到）；请使用
  `cline config mcp --json` 或交互式 `cline mcp` 向导。
- 实测 `cline mcp add` 生成的配置文件权限为 `0644`；由于包含静态 API Key，建议
  执行 `chmod 600`。

## 4. 说明

- 两个客户端连接的是同一个 SEAN MCP 端点，看到的 5 个工具、传输方式和认证头完全
  相同；差异只在配置文件位置与批准流程。
- Cursor 与 Cline 的 turn-end 自动采集 hook 见
  [`integrations/agent-turn-hook/platforms/README.md`](../../integrations/agent-turn-hook/platforms/README.md)；
  使用 SEAN 的 MCP 服务不需要先配置这些 hook。
- 实测环境为 SEAN `1.3.0`（`serverInfo.version: "1.3.0"`）、SQLite + LanceDB、
  schema version 4；客户端版本固定在上表，更新版本后命令名或批准流程可能变化。
