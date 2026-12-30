// SEAN turn-end hook for Amp (agent.end).
//
// Installation:
//   1. Copy this file to `.amp/plugins/sean-turn-end.ts` in your project
//      (or `~/.config/amp/plugins/sean-turn-end.ts` for all projects).
//   2. Set SEAN_TURN_HOOK_SCRIPT to the absolute path of
//      `integrations/agent-turn-hook/sean_turn_hook.py` and export
//      SEAN_BASE_URL / SEAN_AGENT_KEY in Amp's environment.
//   3. Reload plugins in Amp (`thread: reload configuration`) or restart Amp.
//
// The handler only observes completed (`status === "done"`) turns. It spawns
// the cross-platform Python collector detached and returns nothing, so it
// never changes Amp's turn behavior or blocks it on a slow SEAN request.

import { spawn } from "node:child_process";

const DEFAULT_SCRIPT = "integrations/agent-turn-hook/sean_turn_hook.py";

function collectorScript() {
  return process.env.SEAN_TURN_HOOK_SCRIPT || DEFAULT_SCRIPT;
}

export default function (amp) {
  amp.on("agent.end", (event) => {
    try {
      if (!event || event.status !== "done") return;
      const child = spawn(process.env.SEAN_TURN_HOOK_PYTHON || "python3", [collectorScript(), "--platform", "amp"], {
        detached: true,
        stdio: ["pipe", "ignore", "ignore"],
        env: process.env,
      });
      child.on("error", () => {});
      child.stdin.on("error", () => {});
      child.stdin.end(JSON.stringify({ ...event, type: "agent.end" }));
      child.unref();
    } catch {
      // Fail open: never break an Amp turn because SEAN is unavailable.
    }
  });
}
