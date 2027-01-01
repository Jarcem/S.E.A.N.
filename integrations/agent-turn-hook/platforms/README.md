# Platform hook setups / 各平台接入配置

All command-hook snippets below invoke the same collector:

```bash
python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform <platform>
```

Set `SEAN_BASE_URL` and `SEAN_AGENT_KEY` in the environment of the agent process
(or a user-level launcher); never put the key in a committed settings file.
The collector prints nothing on success/failure by default and always exits 0
(Cline prints `{"cancel": false}`). `project_id` and `knowledge_domain` are
optional and omitted unless explicitly configured.

Official hook docs change quickly; links point to the sources checked on
2026-12-30. Items marked **experimental** need a live smoke test against the
installed version.

## Claude Code

- **Event**: `Stop` (main agent). `SubagentStop` is ignored by the adapter.
- **Config**: `~/.claude/settings.json` (all projects) or `.claude/settings.json`.
- **Payload**: `session_id`, `prompt_id`, `last_assistant_message`,
  `stop_hook_active`, `cwd`, `transcript_path`. The adapter prefers
  `last_assistant_message`; transcript is fallback only (the official docs warn
  it can lag).
- **Fail-open**: exit 0 with no stdout; never emit `decision:"block"`.
  `stop_hook_active=true` is skipped.
- **Timeout**: set `timeout: 10` (default is 600 s).

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "python3",
            "args": ["/ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py", "--platform", "claude-code"],
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Source: [Claude Code hooks reference](https://code.claude.com/docs/en/hooks).

## OpenAI Codex CLI

Native `Stop` hooks are the recommended path:

- **Config**: `~/.codex/hooks.json` (user), `.codex/hooks.json` (trusted
  project), or inline `[hooks]` in `config.toml`.
- **Trust**: run `/hooks` once and approve the new command hook; non-managed
  hooks are skipped until trusted. Changing the command changes its hash.
- **Payload**: `session_id`, `turn_id`, `last_assistant_message`,
  `stop_hook_active`, `cwd`, `transcript_path`.
- **Output**: exit 0 with no stdout (valid JSON `{}` is also accepted for Stop);
  never emit `decision:"block"`.

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform codex",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

**Notify fallback** (older CLI builds; user-level `~/.codex/config.toml` only):

```toml
notify = ["python3", "/ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py", "--platform", "codex"]
```

Notify invokes the program with one kebab-case JSON argument
(`agent-turn-complete`, `thread-id`, `turn-id`, `last-assistant-message`), which
the collector also accepts. `notify` has no blocking semantics.

Source: [Codex hooks](https://developers.openai.com/codex/hooks) and
[advanced configuration / notifications](https://developers.openai.com/codex/config-advanced).

## Gemini CLI

- **Event**: `AfterAgent` (fires once per turn after the final response).
- **Config**: `~/.gemini/settings.json` (user; safer for unattended runs) or
  `.gemini/settings.json` (project; fingerprinted).
- **Payload**: `session_id`, `prompt_response`, `prompt`, `stop_hook_active`,
  `transcript_path`, `cwd`. The collector reads `prompt_response`.
- **Output**: exit 0 with **no stdout** (silence is mandatory; non-JSON stdout
  breaks Gemini's hook parser).
- **Timeout**: **milliseconds**; default 60000. Hooks run synchronously.
- **Environment**: hooks inherit the CLI environment by default (redaction is
  off unless `security.environmentVariableRedaction.enabled` is enabled). If
  redaction is enabled, allow `SEAN_AGENT_KEY` in
  `security.environmentVariableRedaction.allowed` or invoke the collector via a
  user-level wrapper script that exports it from your secret manager.
- **Scope/trust**: use one scope (user or project); a project-level
  `hooks.AfterAgent` array overrides the user-level array, and untrusted
  workspaces may disable hooks.
- **MCP config**: see the dedicated recipe for
  `mcpServers` (`type: "http"` + `url`; legacy `httpUrl`) in
  [docs/integrations/antigravity-gemini-muse-mcp.md](../../../docs/integrations/antigravity-gemini-muse-mcp.md).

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
            "timeout": 10000
          }
        ]
      }
    ]
  }
}
```

Source: [Gemini CLI hooks reference](https://geminicli.com/docs/hooks/reference).

## Qwen Code

- **Event**: `Stop`; payload has `session_id`, `prompt_id`,
  `last_assistant_message`, `stop_hook_active`, `cwd`, `transcript_path`.
- **Config**: prefer `~/.qwen/settings.json`; project hooks need interactive
  approval or folder trust (headless `-p` never prompts).
- **Timeout**: seconds (default 60); set 10. Headless `-p` does fire `Stop`.
- **Output**: exit 0 with empty stdout.

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "name": "sean-turn-capture",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform qwen-code",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Source: [Qwen Code hooks](https://qwenlm.github.io/qwen-code-docs/en/users/features/hooks/).

## Cursor (Agents Window / former Cursor desktop)

Cursor's hook system splits turn capture into two events:

- `afterAgentResponse` carries `{ "text": "<final assistant text>" }` (plus
  common fields such as `conversation_id`, `generation_id`, `transcript_path`).
- `stop` carries `status` (`completed` / `aborted` / `error`) and `loop_count`,
  but **no assistant text**.

The collector caches `afterAgentResponse.text` in its state file under the
conversation id and flushes it on `stop` only when `status == "completed"`;
`aborted`/`error` clears the cache. `transcript_path` is a fallback. Use both
commands below (or add `--event` as shown; the payload event name also works).

**Config**: `.cursor/hooks.json` (project) or `~/.cursor/hooks.json` (user).

```json
{
  "version": 1,
  "hooks": {
    "afterAgentResponse": [
      {
        "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform cursor --event afterAgentResponse",
        "timeout": 10
      }
    ],
    "stop": [
      {
        "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform cursor --event stop",
        "timeout": 10
      }
    ]
  }
}
```

Do not set `failClosed: true`; do not return a `followup_message`. Cursor CLI
headless `-p` reportedly does not fire these hooks in some versions (verify).
Sources: [Cursor hooks](https://cursor.com/docs/hooks) /
[Grok Build Agents Window hooks](https://docs.grok.com/build/agents-window/hooks.md).

## Grok Build Terminal UI

The terminal UI (`grok`) uses a richer `Stop` payload:
`lastAssistantMessage`, `reason` (`end_turn` for normal completion),
`subagentType` for subagent stops, and common camelCase session fields. The
adapter skips `Stop` with `reason != end_turn` and subagent stops.

**Config**: `~/.grok/hooks/*.json` or `<project>/.grok/hooks/*.json`.

```json
{
  "Stop": [
    {
      "hooks": [
        {
          "type": "command",
          "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform grok-build",
          "timeout": 10
        }
      ]
    }
  ]
}
```

Source: [Grok Build terminal hooks](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/10-hooks.md).

## Trae IDE

- **Event**: `Stop`; payload includes `session_id`, `cwd`,
  `workspace_roots`, `hook_event_name`, `stop_hook_active`, `loop_count`,
  `last_assistant_message`.
- **Config**: `~/.trae/hooks.json` (international) or `~/.trae-cn/hooks.json`
  (Trae CN), or `<workspace>/.trae/hooks.json`. Trae also reads Claude Code
  hooks; use only one source to avoid duplicate capture.
- **Output**: exit 0 with no decision; never exit 2 or emit `decision:"block"`.
  `stop_hook_active=true` is skipped.

```json
{
  "version": 1,
  "hooks": {
    "Stop": [
      {
        "loop_limit": 1,
        "hooks": [
          {
            "type": "command",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform trae",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Source: [Trae hook configuration reference](https://docs.trae.ai/ide/hook-configuration-reference) /
[中文](https://docs.trae.cn/ide_hook-configuration-reference).

## WorkBuddy Code CLI and CodeBuddy Code CLI

Both are Tencent Code CLI products that read hooks from
`~/.codebuddy/settings.json` (or project `.codebuddy/settings.json`). Their
`Stop` payloads have **no `last_assistant_message`**; the collector reads
`transcript_path` (a `.jsonl` file) and extracts the last assistant message.
CodeBuddy may add `generation_id`; WorkBuddy does not. Transcript JSONL schemas
are undocumented and may lag the Stop event; these adapters are best-effort and
fail open if no complete assistant message is found. Both are Beta and external
edits require review in `/hooks`.

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform codebuddy",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Use `--platform workbuddy` when running WorkBuddy separately; the CodeBuddy
adapter also accepts the WorkBuddy payload. If both products share the same
settings file, install a single Stop hook to avoid duplicate submissions.
Sources: [WorkBuddy hooks](https://www.tencentcloud.com/document/product/1316/84468),
[CodeBuddy hooks](https://www.codebuddy.ai/docs/cli/hooks).

## Windsurf / Cascade (legacy Cascade hooks)

Current Windsurf docs have migrated toward Devin Desktop, whose `Stop` hook has
no assistant text. The legacy Cascade hooks remain documented:

- **Config**: `~/.codeium/windsurf/hooks.json` (Windsurf IDE),
  `~/.codeium/hooks.json` (JetBrains), or `.windsurf/hooks.json` (workspace).
- `post_cascade_response`: `tool_info.response` is the assistant response
  markdown (since the last user prompt).
- `post_cascade_response_with_transcript`: `tool_info.transcript_path` points to
  a JSONL transcript; the collector takes the last
  `type:"planner_response"` / `planner_response.response`.
- Post-hooks are asynchronous and cannot block. Keep `show_output: false`.

```json
{
  "hooks": {
    "post_cascade_response": [
      {
        "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform windsurf",
        "show_output": false
      }
    ]
  }
}
```

Use `post_cascade_response_with_transcript` instead of
`post_cascade_response` if you need cleaner final planner text. For Devin
Desktop's current `Stop` (no text), use MCP `propose_knowledge` or an external
transcript/wrapper.
Source: [Cascade hooks](https://docs.windsurf.com/windsurf/cascade/hooks).

## Kiro

- **Config**: `.kiro/hooks/sean-turn-concluded.json` (workspace) or
  `~/.kiro/hooks/*.json` (CLI V3). Trigger `Stop`.
- **Documented payload**: `{hook_event_name, cwd, session_id}` only. There is no
  assistant message and no documented transcript path. The adapter accepts an
  optional `last_assistant_message` or a transcript supplied by a wrapper
  (`SEAN_TURN_HOOK_TRANSCRIPT` env / `--message-file`) and otherwise exits 0
  without posting. For automatic capture use an external wrapper or MCP
  `propose_knowledge` until the session transcript format is verified.
- **Critical**: in Kiro, exit code 1 or `{"decision":"block"}` starts another
  agent turn. This collector always exits 0 and prints nothing on failure.

```json
{
  "version": "v1",
  "hooks": [
    {
      "name": "sean-turn-concluded",
      "trigger": "Stop",
      "action": {
        "type": "command",
        "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform kiro"
      },
      "timeout": 30
    }
  ]
}
```

Source: [Kiro hooks](https://kiro.dev/docs/hooks/) and
[hook types](https://kiro.dev/docs/hooks/types).

## Cline (v3.36+)

- **Config**: executable `.clinerules/hooks/TaskComplete` (VS Code/JetBrains)
  or `.cline/hooks/TaskComplete.sh` (Cline CLI). Enable Hooks in settings.
  Hooks are disabled in CLI `--yolo` mode.
- **Payload**: `taskId`, `taskComplete.taskMetadata`, `workspaceRoots`; no
  assistant text. The collector locates the task's `ui_messages.json` under
  Cline's `~/.cline/data/tasks/<taskId>/` or the VS Code-family globalStorage
  (`saoudrizwan.claude-dev/tasks/<taskId>/ui_messages.json`) and takes the
  latest non-partial `say:"completion_result"` (fallback: last `say:"text"`).
  Override the search root with `SEAN_TURN_HOOK_CLINE_DATA_DIR`.
- **Output**: Cline expects a JSON decision line; the collector prints
  `{"cancel": false}` and exits 0 even on SEAN failure.

```bash
#!/usr/bin/env bash
exec python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform cline
```

Source: [Cline hook reference](https://github.com/cline/cline/blob/main/docs/features/hooks/hook-reference.mdx).

## GitHub Copilot CLI / Copilot coding agent

- **Config**: `<repo>/.github/hooks/sean-turn-capture.json` (CLI + cloud) or
  `~/.copilot/hooks/sean-turn-capture.json` (CLI only). `version` must be `1`.
- **Event**: `agentStop`; payload has `sessionId`, `transcriptPath`, `cwd`,
  `stopReason: "end_turn"`, `stop_hook_active` (camelCase), or VS Code-format
  `Stop` with snake_case fields.
- **No assistant text**: the collector parses `transcriptPath`/`transcript_path`
  as JSON/JSONL best-effort; if no assistant message is found it fails open.
  Transcript schema is undocumented; verify on a real session.
- **Cloud**: only repo hooks are loaded; only `bash` is honored; the disk is
  ephemeral and egress is firewall-restricted (allow your SEAN host). If SEAN is
  unreachable or transcripts are incomplete, use MCP `propose_knowledge`.

```json
{
  "version": 1,
  "hooks": {
    "agentStop": [
      {
        "type": "command",
        "bash": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform copilot-cli",
        "timeoutSec": 10
      }
    ]
  }
}
```

Source: [GitHub Copilot hooks reference](https://docs.github.com/en/copilot/reference/hooks-reference).

## OpenCode

OpenCode V1 and V2 plugin APIs are incompatible; pick the file matching your
installed version.

- **V1**: copy `platforms/opencode/v1/sean-turn-hook.js` to
  `.opencode/plugins/sean-turn-hook.js` (or `~/.config/opencode/plugins/`). It
  listens for `session.idle`, fetches messages with
  `client.session.messages({path:{id}})`, joins assistant `type:"text"` parts,
  and spawns the collector.
- **V2 (experimental)**: copy `platforms/opencode/v2/sean-turn-hook.js`. It
  subscribes to `session.text.ended` / `session.execution.succeeded`, accumulates
  text, and emits on success. The current V2 docs and issue #67801 report races
  around reading the just-finished assistant message; verify on your version.
  For one-shot `opencode run`, the process may exit before a detached child
  posts; use an external wrapper or MCP fallback there.
- Set `SEAN_TURN_HOOK_SCRIPT` to the absolute collector path and export
  `SEAN_BASE_URL` / `SEAN_AGENT_KEY` for OpenCode.

Source: [OpenCode V1 plugins](https://opencode.ai/v1/docs/plugins),
[V2 plugins](https://opencode.ai/docs/plugins).

## Amp

- **Plugin**: copy `platforms/amp/sean-turn-end.ts` to
  `.amp/plugins/sean-turn-end.ts` (project) or
  `~/.config/amp/plugins/sean-turn-end.ts` (system).
- It listens for `agent.end`, ignores non-`done` statuses, and spawns the
  collector detached with the raw event; the collector takes the last assistant
  message with `stopReason:"end_turn"` and joins its `type:"text"` blocks.
- Set `SEAN_TURN_HOOK_SCRIPT` to the absolute collector path and export
  `SEAN_BASE_URL` / `SEAN_AGENT_KEY`. For `amp -x` execute mode, use
  `--plugin-ready-timeout` so plugins load before the turn ends.

Source: [Amp plugin API](https://ampcode.com/docs/plugin-api).

## Continue CLI (experimental)

Continue declares a `Stop` hook with optional `last_assistant_message`, but the
current open-source CLI helper appears unwired and hard-codes
`stop_hook_active: true` / empty `transcript_path`. The collector deliberately
does not reject Continue's `stop_hook_active` and reads
`last_assistant_message`; treat it as experimental until you observe a live
`cn` run firing the hook. Fallback: headless wrapper or MCP `propose_knowledge`.

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "python3 /ABS/PATH/SEAN/integrations/agent-turn-hook/sean_turn_hook.py --platform continue",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

## Aider, Roo Code, Zed, Devin Desktop, OpenClaw (fallbacks)

- **Aider**: no structured turn-end hook; `--notifications-command` passes no
  payload or assistant text. Wrap headless `aider --message ...` and call the
  collector with `--platform aider --session-id <id> --message-file <file>`, or
  use MCP `propose_knowledge`.
- **Roo Code**: no shipped hooks (PR unmerged); use MCP `propose_knowledge` or
  an external wrapper.
- **Zed**: `agent.on_turn_complete_command` PR was closed unmerged; use an ACP
  client/wrapper or MCP `propose_knowledge`.
- **Devin Desktop**: current `Stop` has `session_id`/`prompt_id` but no
  assistant text and no documented transcript path; use MCP or an external
  transcript watcher.
- **OpenClaw**: `api.on("agent_end", ...)` exists, but exact message fields
  should be verified against the installed plugin SDK; use the same normalized
  plugin-wrapper approach as Amp (`--platform generic --message-file`).

## DSH / legacy note

The DSH host plugin (`integrations/dsh-turn-hook`, 1.2.0) remains the
recommended DSH-specific turn-end capture path. This suite is for other agent
platforms and is intentionally independent of DSH's Cordis plugin API.
