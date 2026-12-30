// SEAN turn-end hook for OpenCode V1 (classic plugin API).
//
// Installation (OpenCode V1):
//   1. Copy this file to `.opencode/plugins/sean-turn-hook.js` in the project
//      (or `~/.config/opencode/plugins/sean-turn-hook.js` globally).
//   2. Set SEAN_TURN_HOOK_SCRIPT to the absolute path of
//      `integrations/agent-turn-hook/sean_turn_hook.py`; export
//      SEAN_BASE_URL and SEAN_AGENT_KEY for the OpenCode process.
//   3. Restart OpenCode.
//
// On `session.idle`, it reads the V1 session messages via
// `client.session.messages({ path: { id } })`, extracts the final assistant
// text parts, and spawns the Python collector detached. V1 plugins do not run
// in OpenCode V2; use `../v2/sean-turn-hook.js` there.

import { spawn } from "node:child_process";
import path from "node:path";

function collectorScript(directory) {
  if (process.env.SEAN_TURN_HOOK_SCRIPT) return process.env.SEAN_TURN_HOOK_SCRIPT;
  return path.join(directory || process.cwd(), "integrations/agent-turn-hook/sean_turn_hook.py");
}

function postTurn(payload, directory) {
  try {
    const child = spawn(process.env.SEAN_TURN_HOOK_PYTHON || "python3", [collectorScript(directory), "--platform", "opencode"], {
      detached: true,
      stdio: ["pipe", "ignore", "ignore"],
      env: process.env,
    });
    child.on("error", () => {});
    child.stdin.on("error", () => {});
    child.stdin.end(JSON.stringify(payload));
    child.unref();
  } catch {
    // Fail open: an OpenCode turn must not break because SEAN is unavailable.
  }
}

function extractAssistant(messages) {
  if (!Array.isArray(messages)) return { text: "", turnId: "" };
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const entry = messages[i] || {};
    const info = entry.info || entry;
    if (String(info.role || "").toLowerCase() !== "assistant") continue;
    const parts = Array.isArray(entry.parts) ? entry.parts : [];
    const text = parts
      .filter((part) => part && part.type === "text" && typeof part.text === "string")
      .map((part) => part.text)
      .join("");
    if (text.trim()) return { text, turnId: String(info.id || info.messageID || "") };
  }
  return { text: "", turnId: "" };
}

export const SeanTurnHook = async ({ client, directory }) => ({
  event: async ({ event }) => {
    try {
      if (!event || event.type !== "session.idle") return;
      const properties = event.properties || {};
      const sessionID = properties.sessionID || properties.sessionId || properties.session_id;
      if (!sessionID) return;
      const result = await client.session.messages({ path: { id: sessionID } });
      const messages = Array.isArray(result) ? result : (result && (result.data || result.messages)) || [];
      const { text, turnId } = extractAssistant(messages);
      if (!text.trim()) return;
      postTurn(
        {
          type: "session.idle",
          session_id: String(sessionID),
          turn_id: turnId,
          assistant_message: text,
          cwd: directory || "",
        },
        directory
      );
    } catch {
      // Fail open: never throw from an event observer.
    }
  },
});
