// SEAN turn-end hook for OpenCode V2 (experimental; verify on your version).
//
// OpenCode V2 replaces the V1 `event` plugin hook with `ctx.event.subscribe`
// and uses `session.execution.succeeded` as the terminal event. The terminal
// event does not contain assistant text; this plugin accumulates
// `session.text.ended` payloads per session and emits once the execution
// succeeds. Field names for text/ordinal are community-reported and may change;
// see platforms/README.md for the known races and fallback options.
//
// Installation (OpenCode V2):
//   1. Copy this file to `.opencode/plugins/sean-turn-hook.js` (project) or
//      `~/.config/opencode/plugins/sean-turn-hook.js` (global).
//   2. Ensure `@opencode/plugin` is resolvable by the installed OpenCode version.
//   3. Set SEAN_TURN_HOOK_SCRIPT and export SEAN_BASE_URL / SEAN_AGENT_KEY.
//   4. For one-shot `opencode run`, prefer an external wrapper because the process
//      may exit before a detached child finishes.

import { spawn } from "node:child_process";
import path from "node:path";
import { Plugin } from "@opencode/plugin";

function collectorScript() {
  if (process.env.SEAN_TURN_HOOK_SCRIPT) return process.env.SEAN_TURN_HOOK_SCRIPT;
  return path.join(process.cwd(), "integrations/agent-turn-hook/sean_turn_hook.py");
}

function postTurn(payload) {
  try {
    const child = spawn(process.env.SEAN_TURN_HOOK_PYTHON || "python3", [collectorScript(), "--platform", "opencode"], {
      detached: true,
      stdio: ["pipe", "ignore", "ignore"],
      env: process.env,
    });
    child.on("error", () => {});
    child.stdin.on("error", () => {});
    child.stdin.end(JSON.stringify(payload));
    child.unref();
  } catch {
    // Fail open.
  }
}

function firstString(...values) {
  for (const value of values) {
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return "";
}

export default Plugin.define({
  id: "sean-turn-hook",
  setup(ctx) {
    const controller = new AbortController();
    const pending = new Map();

    void (async () => {
      try {
        for await (const event of ctx.event.subscribe({
          types: ["session.text.ended", "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted"],
          signal: controller.signal,
        })) {
          const data = event && event.data && typeof event.data === "object" ? event.data : {};
          const sessionID = firstString(data.sessionID, data.sessionId, data.session_id, data.session && data.session.id);
          if (!sessionID) continue;
          if (event.type === "session.text.ended") {
            const text = typeof data.text === "string" ? data.text : "";
            if (!text) continue;
            const entry = pending.get(sessionID) || { parts: new Map(), turnId: "" };
            const rawOrdinal = data.ordinal !== undefined ? Number(data.ordinal) : entry.parts.size;
            const ordinal = Number.isFinite(rawOrdinal) ? rawOrdinal : entry.parts.size;
            entry.parts.set(ordinal, text);
            const turnId = firstString(data.assistantMessageID, data.assistantMessageId, data.messageID, data.messageId, data.turnID, data.turnId);
            if (turnId) entry.turnId = turnId;
            pending.set(sessionID, entry);
          } else if (event.type === "session.execution.succeeded") {
            const entry = pending.get(sessionID);
            if (entry && entry.parts.size) {
              const text = Array.from(entry.parts.entries())
                .sort((a, b) => a[0] - b[0])
                .map(([, part]) => part)
                .join("");
              if (text.trim()) {
                postTurn({
                  type: "session.execution.succeeded",
                  session_id: sessionID,
                  turn_id: entry.turnId,
                  assistant_message: text,
                  cwd: (ctx && ctx.directory) || "",
                });
              }
            }
            pending.delete(sessionID);
          } else {
            pending.delete(sessionID);
          }
        }
      } catch {
        // Fail open: subscription errors must not break the session.
      }
    })();

    return () => controller.abort();
  },
});
