# SEAN cross-platform turn-end hook / 跨平台 turn-end 采集

A single fail-open collector that normalizes completed assistant turns from
mainstream agent platforms and posts them to SEAN:

```text
POST {SEAN_BASE_URL}/api/events/turn-concluded
Authorization: Bearer $SEAN_AGENT_KEY
```

It complements the existing DSH host plugin (`integrations/dsh-turn-hook`) and
the Agent Usage Contract adapters (`integrations/agent-adapters`).

## Files

| Path | Purpose |
|---|---|
| `sean_turn_hook.py` | Stdlib-only collector for command hooks and plugin wrappers |
| `tests/test_sean_turn_hook.py` | Unit/CLI tests (mock SEAN server, per-platform payloads) |
| `platforms/README.md` | Per-platform setup, payload mapping, and known limitations |
| `platforms/amp/sean-turn-end.ts` | Amp plugin (`agent.end`) |
| `platforms/opencode/v1/sean-turn-hook.js` | OpenCode V1 plugin (`session.idle`) |
| `platforms/opencode/v2/sean-turn-hook.js` | OpenCode V2 plugin (experimental; `session.execution.succeeded`) |

## Support matrix

| Platform | Native turn-end signal | Configuration | Adapter `--platform` | Status |
|---|---|---|---|---|
| Claude Code | `Stop` (`last_assistant_message`) | `~/.claude/settings.json` | `claude-code` | Recommended; documented payload |
| OpenAI Codex CLI | `Stop` (native hooks; `last_assistant_message`) or `notify` | `~/.codex/hooks.json`; fallback `~/.codex/config.toml` `notify` | `codex` | Native hooks recommended; trust via `/hooks` |
| Gemini CLI | `AfterAgent` (`prompt_response`) | `~/.gemini/settings.json` | `gemini-cli` | Documented; sync hook, short timeout |
| Qwen Code | `Stop` (`last_assistant_message`) | `~/.qwen/settings.json` | `qwen-code` | Documented; prefer user-level settings |
| Cursor (Agents Window) | `afterAgentResponse` (`text`) + `stop` (`status`) | `.cursor/hooks.json` / `~/.cursor/hooks.json` | `cursor` | Documented; two-event cache |
| Grok Build Terminal UI | `Stop` (`lastAssistantMessage`, `reason=end_turn`) | `~/.grok/hooks/*.json` / `.grok/hooks/*.json` | `grok-build` | Documented; ignore subagent/channel-close stops |
| Trae IDE | `Stop` (`last_assistant_message`) | `~/.trae/hooks.json` or `~/.trae-cn/hooks.json` | `trae` | Documented; `stop_hook_active` is skipped |
| WorkBuddy Code CLI | `Stop` (no text; `transcript_path`) | `~/.codebuddy/settings.json` | `workbuddy` | Beta; transcript schema undocumented |
| CodeBuddy Code CLI | `Stop` (no text; `transcript_path`, optional `generation_id`) | `~/.codebuddy/settings.json` | `codebuddy` | Beta; transcript schema undocumented |
| Windsurf / Cascade (legacy) | `post_cascade_response` (`tool_info.response`) / `_with_transcript` | `~/.codeium/windsurf/hooks.json` or `.windsurf/hooks.json` | `windsurf` | Legacy Cascade; current Devin Stop has no text |
| Kiro | `Stop` (no assistant text documented) | `.kiro/hooks/sean-turn-concluded.json` | `kiro` | Partial; transcript path undocumented, use fallback |
| Cline | `TaskComplete` (no text; task `ui_messages.json`) | `.clinerules/hooks/TaskComplete` or `.cline/hooks/TaskComplete.sh` | `cline` | Documented hook; UI-message layout best-effort |
| GitHub Copilot CLI / cloud | `agentStop` (no text; `transcriptPath`) | `.github/hooks/*.json` / `~/.copilot/hooks/*.json` | `copilot-cli` | Transcript parsing best-effort; cloud firewall limits |
| OpenCode | V1 `session.idle`; V2 `session.execution.succeeded` | Plugin files in `.opencode/plugins/` | `opencode` | V1 documented; V2 experimental |
| Amp | `agent.end` (`messages`) | `.amp/plugins/sean-turn-end.ts` | `amp` | Documented plugin API |
| Continue CLI | `Stop` (typed; wiring unverified) | `.continue/settings.json` | `continue` | Experimental; verify on installed release |
| Aider | `--notifications-command` (no payload) | `.aider.conf.yml` (optional) | `aider` | No native turn-end JSON; wrapper/MCP fallback |
| Roo Code | No shipped hooks | — | — | Fallback: MCP `propose_knowledge` / external wrapper |
| Zed | No shipped turn-end hook (PR closed) | — | — | Fallback: ACP wrapper / MCP `propose_knowledge` |
| Devin Desktop / OpenClaw | Stop/agent_end without documented assistant text | — | — | Experimental/fallback; see `platforms/README.md` |

Google Antigravity and Meta Muse Code are supported through the optional
compatibility adapters in [`integrations/client-adapters/`](../client-adapters/README.md)
(started/stopped manually from the admin console, never auto-started). Those
adapters call this collector as their forwarding core (`--platform generic`
with `--message-file` for Antigravity, `--platform claude-code` for Muse), so
the single `POST /api/events/turn-concluded` channel and all state/dedupe/auth
handling stay here. See the [Antigravity / Gemini CLI / Muse Code recipes](../../docs/integrations/antigravity-gemini-muse-mcp.md).

## Quick start

```bash
export SEAN_BASE_URL="http://127.0.0.1:8000"
export SEAN_AGENT_KEY="..."   # propose scope + ACL; keep out of shell history and config files

# Test a native Stop payload without posting:
python3 integrations/agent-turn-hook/sean_turn_hook.py \
  --platform claude-code --dry-run < event.json

# Real invocation (the hook platform runs this for you):
python3 integrations/agent-turn-hook/sean_turn_hook.py --platform claude-code
```

Platform-specific hook configuration is in [`platforms/README.md`](platforms/README.md).
The DSH host plugin (`integrations/dsh-turn-hook`) remains the recommended
turn-end path for DSH; it already supports the 1.2.0 release.

## Behaviour and safety

- **Fail-open**: errors are swallowed and the process exits 0; no stdout is
  printed by default (so hooks that parse stdout keep working). Cline is the
  exception: it always prints `{"cancel": false}`.
- **No plaintext key in config**: read `SEAN_AGENT_KEY` from the environment (or
  `--api-key` for local testing only). The key needs `propose` scope and an ACL
  policy. Never commit keys or hook command lines containing keys.
- **Optional scope**: `project_id` and `knowledge_domain` are omitted unless
  passed via `--project-id` / `--knowledge-domain` (or
  `SEAN_TURN_HOOK_PROJECT_ID` / `SEAN_TURN_HOOK_KNOWLEDGE_DOMAIN`). SEAN applies
  its defaults and Taxonomy Replan can classify the distilled knowledge.
- **Contiguous `turn_seq`**: SEAN waits on missing sequence numbers, so the
  collector keeps a per-`platform + base_url + session_id` counter in
  `~/.cache/sean-turn-hook/state.json` (override with `--state-file` /
  `SEAN_TURN_HOOK_STATE`). Sequence advances only after a successful POST.
- **Dedupe**: identical assistant text within `--dedupe-seconds` (default 30)
  is ignored; Cursor caches `afterAgentResponse.text` until its `stop` event.
- **Filters**: assistant text shorter than `--min-chars` (default 120),
  non-completed stop reasons, `stop_hook_active=true` on platforms where it
  means a prior stop hook continued the turn, and non-terminal hook events are
  skipped. Set `--min-chars 0` to capture short turns.
- **Truncation**: `conclusion_digest` is the first `--digest-chars` (200) of
  whitespace-normalized text; `content` is capped at `--content-max` (2000)
  characters. Both defaults mirror `integrations/dsh-turn-hook`.
- **Delivery**: POST timeout defaults to 10s (`--timeout`); on failure the
  state is not advanced so a retry reuses the same `turn_seq`. Native hooks may
  still impose their own timeout (use 10s where the platform allows it).

## Verification

```bash
python3 -m unittest discover -s integrations/agent-turn-hook/tests -v
```

The tests start a local mock SEAN server and cover Claude Code, Codex native
Stop + notify, Gemini CLI, Qwen Code, Copilot CLI, Trae, WorkBuddy, CodeBuddy,
Cursor's two-event cache, Windsurf, Kiro, Cline, Grok Build, Amp, OpenCode,
Continue, and the generic wrapper path.

## Known limitations

- Native hook support is version-dependent. Codex native hooks require trust
  approval via `/hooks`; Gemini CLI hooks inherit the CLI environment by default
  (redaction is off unless `security.environmentVariableRedaction.enabled` is
  turned on; if you enable redaction, allow `SEAN_AGENT_KEY` in
  `security.environmentVariableRedaction.allowed` or use a wrapper); Qwen
  project hooks need approval or user-level config; Cline hooks are disabled in
  CLI `--yolo`; Copilot cloud agents have restricted egress and ephemeral disks.
  Project-level Gemini `hooks.AfterAgent` overrides the user-level array, and
  untrusted workspaces may disable hooks. The Gemini CLI MCP config (`type: http`
  + `url`, or legacy `httpUrl`) is in the
  [Antigravity / Gemini CLI / Muse Code recipes](../../docs/integrations/antigravity-gemini-muse-mcp.md).
- Platforms whose Stop payload has no assistant text (WorkBuddy, CodeBuddy,
  Copilot, Kiro, Continue, Devin) rely on a transcript or fail-open skip. Their
  transcript schemas are not official stable interfaces; treat support as
  best-effort and verify on the installed version.
- OpenCode V2, Amp, and Continue are newer APIs and should be smoke-tested on
  the installed versions before relying on them in production.
- Roo Code, Zed, and Aider have no native structured turn-end hook; use MCP
  `propose_knowledge` / an external wrapper, or the generic `--message-file`
  path for a wrapper you control.
