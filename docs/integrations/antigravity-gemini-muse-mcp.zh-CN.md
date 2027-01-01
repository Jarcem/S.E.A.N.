# Antigravity、Gemini CLI 与 Muse Code 接入配方

本页覆盖三个新增 C 端 Agent 的 MCP 接入与自动 turn-end 采集：

| 客户端 | MCP 连接 | turn-end 采集 |
| --- | --- | --- |
| **Google Antigravity**（IDE 2.x / App / CLI `agy`） | 直连 Streamable HTTP `/mcp` | 原生 `Stop` hook → 本地 **Antigravity 适配器** → 共享采集器 |
| **Gemini CLI**（0.74.x） | 直连 Streamable HTTP `/mcp` | 原生 `AfterAgent` hook → 现有共享采集器 |
| **Meta Muse Code**（1.4/1.5） | 直连 Streamable HTTP `/mcp` | 原生 `Stop` hook → 本地 **Muse 适配器** → 共享采集器 |

三者都使用与其他客户端相同的 SEAN `/mcp` 端点与 `POST /api/events/turn-concluded`
turn-end 通道。Antigravity 与 Muse Code 因原生 hook payload 需要兼容处理，使用可选的
本地适配器服务；适配器**默认不启动**，由管理员在管理端手动启停。适配器内部、手动 CLI 与
安全说明见 [`integrations/client-adapters/README.md`](../../integrations/client-adapters/README.md)。管理端页面名为 **Agent 适配器**，源码目录为 `integrations/client-adapters/`。

> **状态与版本基线。** 本配方写于 2027-01-02，依据厂商文档与源码核对：Antigravity IDE
> 2.10.0 / App 2.43.1 / CLI 1.6.7、Gemini CLI 0.74.1（npm）、Muse Code 1.5.4（hook/MCP
> 字段在 1.3.0 上验证，1.4/1.5 文档未变）。适配器服务与采集器转发已用合成 payload 测试与
> 本地 mock SEAN 验证；**本次未对真实账号下的客户端做端到端实测**。请在你的安装版本上复核
> 字段/参数，并在 issue 反馈不支持的组合。

## 1. Key 说明：平台管理员 Key vs Agent 平台 Key vs 适配器转发 Key

SEAN 没有单独的“适配器 Key”类型。所有 Key 字符串格式相同（`sean_<id>.<secret>`），真正决定权限的是**角色、ACL 与 scopes**；请在「API Key」列表按**名称 / 归属人 / 角色 / ACL / scopes** 区分（建议命名：`admin-bootstrap`、`agent-antigravity-mcp`、`adapter-antigravity-forward`）。

| Key | 来源 / 角色 | 用途 | 交给谁 |
| --- | --- | --- | --- |
| **平台管理员 Key（主体 Key / bootstrap / admin）** | `SEAN_BOOTSTRAP_KEY`，或首次启动写入的 `<SEAN_DATA_DIR>/bootstrap_admin_key.txt`；`admin` 角色（或在控制台创建的 admin 角色 Key） | 登录管理台；管理 Key、ACL、配置与适配器启停 | 只由 SEAN 管理员持有。**不要**放进 Agent 平台、MCP 配置、客户端 hook 或适配器的转发 Key 输入框。 |
| **Agent 平台 Key** | 管理台 → API Key：角色 `rd-agent`，绑定目标 ACL，scopes `search, read, propose`（覆盖检索/反馈、读取、提交与 `turn-concluded`） | Agent 平台通过 MCP/HTTP 调用 | Agent 平台（MCP header 或 HTTP Bearer）。 |
| **适配器转发 Key**（不是单独类型） | 同样是 `rd-agent` Key，绑定目标 ACL，至少 `propose` | 本地适配器代表 Agent 平台调用 `POST /api/events/turn-concluded` | 只交给本地适配器（启动时一次性输入，或 `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`）。客户端 hook 不携带 Key。 |

同一把 `rd-agent` Key 可同时用于 Agent 平台 MCP 与适配器；也可为适配器单独创建一把**同 ACL** 的 `rd-agent` Key（最小权限、便于轮换）。`turn-concluded` 的 `session_id` 绑定的是提交者 Key 的 **ACL 策略**而非 Key ID：同一 ACL 下不同 Key 可接受，跨 ACL 复用同一 `session_id` 返回 409。

## 2. 启动适配器（仅 Antigravity / Muse；手动、默认关闭）

1. 打开管理端，点击侧边栏 **Agent 适配器**，在「手动启停」卡片中点击 **启动**。
2. 点击 `Google Antigravity` 或 `Meta Muse Code` 的 **启动**。
3. 如果 SEAN 进程没有配置 `SEAN_ADAPTER_AGENT_KEY` / `SEAN_AGENT_KEY`，先在一次性 Key 输入框填入
   `rd-agent` Key。Key 只随本次启动请求发送给服务端并传入本地适配器进程，不写入数据库、日志或浏览器存储。
4. 可随时点击 **停止**。适配器**不会**随 SEAN 启动/重启自动拉起；SEAN 关闭或自动重启时会停止已启动的适配器；
   管理端会显示状态、监听地址、PID、最后错误与健康检查结果。

默认回环端点（可用 `SEAN_ADAPTER_ANTIGRAVITY_ADDR` / `SEAN_ADAPTER_MUSE_ADDR` 修改）：
Antigravity `127.0.0.1:18080`、Muse `127.0.0.1:18081`。启停需要 `admin` + `system/*` `maintain`；
状态查询只需已登录管理员。等价的管理端 API 见适配器 README。

Gemini CLI 不需要适配器，走现有跨平台采集器即可。

## 3. Google Antigravity

### MCP 配置

文件：`~/.gemini/config/mcp_config.json`（当前 Antigravity 2.x / App / CLI）。旧 IDE 1.x 为
`~/.gemini/antigravity/mcp_config.json`（2.0 迁移后留下 `~/.gemini/config/.migrated`）；
工作区为 `<workspace>/.agents/mcp_config.json`（受限模式下需先信任工作区）。
远程 MCP 用 `serverUrl`（兼容 `url`）；不支持 `httpUrl` / `sseUrl`。

```json
{
  "mcpServers": {
    "sean": {
      "serverUrl": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "timeoutSeconds": 300
    }
  }
}
```

用户/工作区 `mcp_config.json` **不做 `${VAR}` 展开**；请写入真实 Key 并 `chmod 600`（不要提交仓库）。
跨主机远程端点应使用 HTTPS；`http://127.0.0.1` 仅本机回环。CLI 等价命令：

```bash
agy mcp add --type http -H "Authorization: Bearer <AGENT_KEY>" sean http://127.0.0.1:8000/mcp
agy mcp list
```

### turn-end hook（经 Antigravity 适配器）

需要带原生 hooks 的 Antigravity 2.x。全局文件 `~/.gemini/config/hooks.json`（或受信任工作区
`.agents/hooks.json`）；需先在管理端启动适配器；hook 中不含任何 API Key：

```json
{
  "sean-turn-end": {
    "Stop": [
      {
        "type": "command",
        "command": "curl -sS -m 30 -X POST http://127.0.0.1:18080/v1/hooks/antigravity/stop -H 'Content-Type: application/json' --data-binary @-",
        "timeout": 30
      }
    ]
  }
}
```

Windows 在 `cmd.exe` 下使用 `curl.exe` 或等价 PowerShell 命令。适配器返回 `{}` 允许停止；
只采集正常完成（`NO_TOOL_CALL`、完全空闲、顶层会话）的 turn，取消/报错、续行与子 agent 会话会跳过。
Antigravity 的 `Stop` payload 不含最终回复文本，适配器会短暂等待 transcript 并读取最后一个
`USER_INPUT` 之后的最终 `PLANNER_RESPONSE`（忽略 `thinking` 与纯工具调用 step）。

### 验证

1. `curl -sS http://127.0.0.1:18080/healthz`：`ok=true`、`key_configured=true`。
2. 在 Antigravity 的 `/mcp` 或 **MCP Servers** 中确认 `sean` 已连接且工具已列出。Antigravity 默认懒加载 MCP 工具；
   直接工具名 `mcp__sean__search_knowledge` 仅在 `tools.<tool>.eager: true` 时出现，否则模型经 `call_mcp_tool` 调用；
   验收应以 `/mcp` 中的连接与工具清单为准，而不是只匹配字面工具名。
3. 提一个应触发 SEAN 检索的问题，在管理端确认出现 turn 事件/知识候选；失败时查看适配器卡片的
   `last_error` 与 SEAN stderr。

## 4. Gemini CLI

### MCP 配置

文件：`~/.gemini/settings.json`。v0.74.1 用 `type: "http"` + `url`；旧写法 `httpUrl` 仍可用但
已 deprecated（同时配置时 `httpUrl` 优先并告警）；不存在 `serverUrl`。settings 字符串支持 `${VAR}` 展开，
启动 Gemini 前需 export `SEAN_AGENT_KEY`。

```json
{
  "mcpServers": {
    "sean": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer ${SEAN_AGENT_KEY}"
      },
      "timeout": 30000
    }
  }
}
```

不支持 `type` 的旧版本可用：

```json
{
  "mcpServers": {
    "sean": {
      "httpUrl": "http://127.0.0.1:8000/mcp",
      "headers": { "Authorization": "Bearer ${SEAN_AGENT_KEY}" },
      "timeout": 30000
    }
  }
}
```

`trust: true` 会跳过该 server 的工具调用确认，仅在接受该取舍时使用。若开启
`security.environmentVariableRedaction.enabled`，需把 `SEAN_AGENT_KEY` 加入
`security.environmentVariableRedaction.allowed`。

### turn-end hook（现有采集器；无需适配器）

```json
{
  "hooks": {
    "AfterAgent": [
      {
        "hooks": [
          {
            "type": "command",
            "name": "sean-turn-capture",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform gemini-cli",
            "timeout": 15000
          }
        ]
      }
    ]
  }
}
```

Gemini CLI 没有 `Stop` hook，`AfterAgent` 即 turn-end 事件。timeout 单位为毫秒。
hook 默认继承环境（未开启脱敏时）；启动前 export `SEAN_AGENT_KEY` 与 `SEAN_BASE_URL`。
保持 stdout 静默，不要传 `--debug` / `--strict`。项目级 `hooks.AfterAgent` 会整体覆盖用户级数组，
只在一个 scope 配置；未受信任的工作区可能禁用 hooks。payload 没有 `turn_id`，SEAN 按 `turn_seq` 排序。

### 验证

1. `gemini mcp list` 或 `/mcp` 显示 `sean`；调用 `search_knowledge`（显示名可能是 `search_knowledge` 或 `mcp__sean__search_knowledge`）。
2. 运行一轮并确认 `turn-concluded` 到达 SEAN。默认 `--min-chars 120` 会跳过短回复；如需采集短 turn，在 hook 命令追加 `--min-chars 0`。

支持范围：本配方**只覆盖 Gemini CLI**；Antigravity 是上面的独立客户端；Gemini App / Gemini Code Assist IDE 扩展等其他 Gemini 表面不在此 hook 契约范围内。

## 5. Meta Muse Code

### MCP 配置

文件：`~/.config/muse/settings.json`（或 `$XDG_CONFIG_HOME/muse/settings.json`）；必须带 `schema_version: 1`。
使用规范写法 `mcpServers` + `type: "streamable-http"`；legacy `mcp_servers` / `transport: "streamable_http"` /
`mode: "optional"` 仅 settings.json 仍兼容；同一文件不要混用两套键（否则该会话禁用 MCP）。

```json
{
  "schema_version": 1,
  "mcpServers": {
    "sean": {
      "type": "streamable-http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": {
        "Authorization": "Bearer <AGENT_KEY>"
      },
      "enabled": true,
      "required": false
    }
  }
}
```

**注意：** Muse 的 `headers` 是字面量，**不会展开 `${SEAN_AGENT_KEY}`**（只有 stdio 的 `env` 支持 `${VAR}`）。
请写入真实 Key 并 `chmod 600`，或改用 SEAN stdio MCP（`env` 中设置 `SEAN_API_KEY: "${SEAN_AGENT_KEY}"` 等，见主 README stdio 段）；不要提交仓库。

### turn-end hook（经 Muse 适配器）

先在管理端启动 Muse 适配器，再配置 `Stop` hook 把 stdin POST 给本地适配器。Muse 会清空 hook 环境，
因此 hook 中不需要 Key：

```json
{
  "managed_hooks_path": "./sean-hooks.json"
}
```

`~/.config/muse/sean-hooks.json`：

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "curl -sS -m 20 -X POST http://127.0.0.1:18081/v1/hooks/muse/stop -H 'Content-Type: application/json' --data-binary @-",
            "timeout": 20,
            "statusMessage": "Reporting turn to SEAN"
          }
        ]
      }
    ]
  }
}
```

`schema_version` 与 `managed_hooks_path` 写在 `settings.json`，与已有配置合并。项目级可改用
`<repo>/.muse/hooks.json`（同样的 `hooks` 对象，需信任工作区）；`Stop` 不能写 matcher。
payload 的 `last_assistant_message` 是最终回复；`stop_hook_active` 重试 turn 会跳过；`SessionEnd` /
`StopFailure` 不采集。适配器返回空 200 body，Muse 正常允许停止。

### 验证

1. `muse --version`（配方基线 1.5.x）。
2. Muse `/mcp` 中确认 `sean` 已连接并列出工具；尝试 `search_knowledge`。
3. 运行一轮（或 `muse exec --provider echo "hello"` 做无模型冒烟），确认适配器显示运行且 turn 到达 SEAN。

## 6. 边界与说明

- 适配器为**手动启用**：不随 SEAN 启动、也不在 SEAN 重启后自动启动。适配器未启动时客户端 hook fail-open、不影响回合，但不会采集。
- 适配器只监听回环地址；未经认证/TLS 不要对网络暴露端口；本机多用户环境应限制访问权限。
- Antigravity transcript JSONL 不是公开稳定接口；适配器兼容 `transcript_full.jsonl` / `transcript.jsonl`、延迟写入与多轮，但升级 Antigravity 后应复测。
- 适配器日志写入 SEAN stderr，不记录 Key 与完整 payload；转发 Key 仅在适配器进程环境（手动启动时可用 0600 `--key-file`）。
- 本期不包含 MCP 认证代理；MCP 仍使用上面的静态 headers。后续可选适配器 `/mcp` 代理另行评估。
- turn-end 请求体不带 platform 字段；服务端指标不按客户端归因；平台名仅影响本地采集器状态。
- 在将配方标记为「已实测」前仍需真实客户端验证；冒烟清单见 issue。
