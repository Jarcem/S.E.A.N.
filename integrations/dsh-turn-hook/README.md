# SEAN session-end hook (DSH Host plugin)

A DeepSeek Harness plugin that posts each completed turn to SEAN `POST /api/events/turn-concluded`, making per-session knowledge capture automatic.

## Install

Plugins > Add plugin (local directory) with this folder, or `plugin_manager install_bundle` with the absolute path.

## Configure the agent key

Launch DSH with the agent API key in the environment, then configure the plugin row:

```yaml
- id: sean-turn-hook
  name: "@local/sean-turn-hook"
  config:
    endpoint: "http://127.0.0.1:8000"
    projectId: "general"
    knowledgeDomain: "general"
    apiKeyEnv: "SEAN_AGENT_KEY"
```

Never put the plaintext key in the patch. The key needs the `propose` scope and an ACL policy.

---

## 中文

# SEAN 会话结束钩子（DSH Host 插件）

一个 DeepSeek Harness 插件：每完成一个 turn 就向 SEAN `POST /api/events/turn-concluded` 发送事件，让按 session 的知识采集自动化。

## 安装

在「插件 > 添加插件（本地目录）」中选择本文件夹，或使用 `plugin_manager install_bundle` 传入绝对路径。

## 配置 agent key

启动 DSH 时在环境变量中设置 agent API key，然后配置插件条目：

```yaml
- id: sean-turn-hook
  name: "@local/sean-turn-hook"
  config:
    endpoint: "http://127.0.0.1:8000"
    projectId: "general"
    knowledgeDomain: "general"
    apiKeyEnv: "SEAN_AGENT_KEY"
```

不要把明文 key 写进 patch。该 key 需要 `propose` scope 和 ACL policy。
