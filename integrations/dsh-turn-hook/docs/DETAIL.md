# SEAN session-end hook

Every time a DSH turn completes, this plugin posts one `turn-concluded` event to the SEAN service. SEAN distills the assistant answer and runs the automatic quality gate; depending on the gate and the observation window, the result may become `provisional`, `observed`, or `active`. Only `active` knowledge is indexed for retrieval and published to LLM-Wiki.

## Configuration

Edit the plugin row in `cordis.patch.yml` (or the config editor):

- `endpoint` — SEAN HTTP base URL, default `http://127.0.0.1:8000`.
- `projectId` — knowledge project id, default `general`.
- `knowledgeDomain` — knowledge domain, default `general`.
- `apiKeyEnv` — environment variable holding the agent API key, default `SEAN_AGENT_KEY`.
- `apiKey` — optional inline key override; prefer the environment variable so the key is never stored in the profile patch.
- `minChars` — minimum assistant answer length before a turn is posted, default `120`.
- `timeoutMs` — HTTP timeout, default `10000`.

The agent key must have the `propose` scope and an ACL policy. Only turns whose `turn/end` reason is `completed` are posted; aborted, blocked, errored, and interrupted turns are ignored.

## Limitations

- The hook reads the key from `process.env[apiKeyEnv]` in the DSH main process; launch DSH with that variable set.
- The hook does not retry failed posts and does not post turns whose final assistant answer is shorter than `minChars`.

---

## 中文

# SEAN 会话结束钩子

每个 DSH turn 完成时，该插件向 SEAN 服务发送一个 `turn-concluded` 事件。SEAN 会蒸馏助手回答并运行自动质量门；根据质量门与观察窗结果，知识可能进入 `provisional`、`observed` 或 `active`。只有 `active` 知识才会进入检索索引并发布到 LLM-Wiki。

## 配置

在 `cordis.patch.yml`（或配置编辑器）中编辑插件行：

- `endpoint` —— SEAN HTTP 基址，默认 `http://127.0.0.1:8000`。
- `projectId` —— 知识项目 id，默认 `general`。
- `knowledgeDomain` —— 知识域，默认 `general`。
- `apiKeyEnv` —— 存放 agent API key 的环境变量名，默认 `SEAN_AGENT_KEY`。
- `apiKey` —— 可选的内联 key 覆盖；建议使用环境变量，避免 key 写进 profile patch。
- `minChars` —— 发送 turn 前要求助手回答的最小长度，默认 `120`。
- `timeoutMs` —— HTTP 超时，默认 `10000`。

agent key 必须拥有 `propose` scope 与 ACL policy。只有 `turn/end` 原因为 `completed` 的 turn 才会被发送；aborted、blocked、errored、interrupted 的 turn 会被忽略。

## 限制

- 钩子在 DSH 主进程的 `process.env[apiKeyEnv]` 中读取 key；请确保启动 DSH 时已设置该变量。
- 钩子不会重试失败的发送，也不会发送最终助手回答短于 `minChars` 的 turn。
