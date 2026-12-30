#!/usr/bin/env node
// SEAN DSH hook example (AUC-2): turn-start Wiki-Hint + turn-end feedback reminder.
//
// The existing turn-end hook in integrations/dsh-turn-hook posts turn-concluded
// automatically. This example adds the missing turn-start step and a reminder:
//
//   turn-start  POST /api/agent/wiki-hint with session_id/turn_id/platform and
//               print the non-citable hint text (or hook JSON) for the prompt.
//               The same call records the per-turn exposure in wiki_hint_event.
//               With SEAN_AGENT_TURN_PATH=/api/agent/turn (or --agent-turn-path)
//               it also reports the per-turn denominator via POST /api/agent/turn.
//   turn-end    Print an optional reminder to submit search_feedback for any
//               search_id used in the turn. It never auto-submits feedback and
//               never infers "unused".
//
// This script reads one JSON event from stdin. It is deliberately fail-open:
// hooks must never block the user prompt because SEAN is slow/unreachable.
//
// Usage:
//   echo '{"session_id":"sess-1","turn_id":"turn-3","prompt":"deployment rollback"}' \
//     | SEAN_AGENT_KEY=... node sean-agent-hook.mjs turn-start --format plain
//   echo '{"session_id":"sess-1","turn_id":"turn-3","searched":true,"search_ids":["srch_..."]}' \
//     | node sean-agent-hook.mjs turn-end --format plain
//
// Env: SEAN_BASE_URL, SEAN_AGENT_KEY (never put the key in argv or files),
//      SEAN_PROJECT_ID, SEAN_KNOWLEDGE_DOMAIN, SEAN_WIKI_HINT_LIMIT,
//      SEAN_AGENT_TURN_PATH (set to /api/agent/turn for the coverage denominator).
// Contract rules live in GET /api/agent/guide and SEAN_AGENT_USAGE.md.

import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const DEFAULTS = {
  endpoint: "http://127.0.0.1:8000",
  projectId: "general",
  knowledgeDomain: "general",
  platform: "dsh",
  limit: 3,
  timeoutMs: 10000,
};

function env(name, fallback = "") {
  const value = process.env[name];
  return value == null ? fallback : String(value).trim();
}

function readEvent() {
  try {
    if (process.stdin.isTTY) return {};
    const raw = readFileSync(0, "utf8").trim();
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch (err) {
    console.error("[sean-agent-hook] ignored unreadable stdin: " + (err?.message || String(err)));
    return {};
  }
}

function firstString(...values) {
  for (const value of values) {
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return "";
}

function firstNumber(...values) {
  for (const value of values) {
    const n = Number(value);
    if (Number.isFinite(n) && n > 0) return Math.floor(n);
  }
  return 0;
}

// turn-start: call POST /api/agent/wiki-hint. Returns an empty payload on any
// failure so the caller can continue without hints (fail-open).
export async function postWikiHint({
  endpoint,
  apiKey,
  query,
  sessionId,
  turnId,
  platform = "dsh",
  projectId = "",
  knowledgeDomain = "",
  limit = 0,
  timeoutMs = DEFAULTS.timeoutMs,
}) {
  if (!apiKey || !query || !sessionId) return { hint_id: "", hint_text: "", hints: [] };
  const body = {
    query,
    session_id: sessionId,
    turn_id: turnId || sessionId + "-turn",
    platform: platform || "dsh",
  };
  if (projectId) body.project_id = projectId;
  if (knowledgeDomain) body.knowledge_domain = knowledgeDomain;
  if (limit > 0) body.limit = limit;

  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const res = await fetch(String(endpoint).replace(/\/$/, "") + "/api/agent/wiki-hint", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: "Bearer " + apiKey,
        "X-SEAN-Session-Id": body.session_id,
      },
      body: JSON.stringify(body),
      signal: ctrl.signal,
    });
    if (!res.ok) {
      console.error("[sean-agent-hook] wiki-hint HTTP " + res.status + " (fail-open)");
      return { hint_id: "", hint_text: "", hints: [] };
    }
    const data = await res.json();
    return {
      hint_id: String(data.hint_id || ""),
      hint_text: String(data.hint_text || ""),
      hints: Array.isArray(data.hints) ? data.hints : [],
    };
  } catch (err) {
    console.error("[sean-agent-hook] wiki-hint failed (fail-open): " + (err?.message || String(err)));
    return { hint_id: "", hint_text: "", hints: [] };
  } finally {
    clearTimeout(timer);
  }
}

// Optional turn report for the Wiki-Hint coverage denominator. wiki_hint_event
// records the hinted side; set SEAN_AGENT_TURN_PATH=/api/agent/turn to also
// record the turn itself. Always fail-open.
export async function reportAgentTurn({ path, endpoint, apiKey, payload, timeoutMs = DEFAULTS.timeoutMs }) {
  if (!path || !apiKey) return false;
  const url = /^https?:\/\//i.test(path)
    ? path
    : String(endpoint).replace(/\/$/, "") + (path.startsWith("/") ? path : "/" + path);
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const res = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json", Authorization: "Bearer " + apiKey },
      body: JSON.stringify(payload),
      signal: ctrl.signal,
    });
    if (!res.ok) {
      console.error("[sean-agent-hook] agent-turn report HTTP " + res.status + " (fail-open)");
      return false;
    }
    return true;
  } catch (err) {
    console.error("[sean-agent-hook] agent-turn report failed (fail-open): " + (err?.message || String(err)));
    return false;
  } finally {
    clearTimeout(timer);
  }
}

// turn-end: build a reminder for search_feedback. Never auto-submits feedback
// and never treats unmentioned results as unused.
export function buildFeedbackReminder({ searched = false, searchIds = [], hasFeedback = false } = {}) {
  const ids = (Array.isArray(searchIds) ? searchIds : []).map(String).filter(Boolean);
  if (!searched && ids.length === 0) return "";
  if (hasFeedback) return "";
  const idText = ids.length ? " search_id=" + ids.join(", search_id=") : "";
  return (
    "SEAN: this turn used a SEAN search" +
    idText +
    ". If you have not already done so, submit search_feedback (MCP) or POST /api/search/feedback with the returned search_id, task_outcome, and adopted/rejected/unused verdicts for the items you actually used. Do not guess verdicts."
  );
}

async function runTurnStart(event, options) {
  const endpoint = firstString(options.endpoint, env("SEAN_BASE_URL"), DEFAULTS.endpoint);
  const apiKey = env("SEAN_AGENT_KEY");
  const sessionId = firstString(event.session_id, event.sessionId, env("SEAN_SESSION_ID"));
  const turnId = firstString(
    event.turn_id,
    event.turnId,
    event.turn != null ? String(event.turn) : "",
    env("SEAN_TURN_ID"),
  );
  const prompt = firstString(event.prompt, event.user_message, event.query, event.text);
  const platform = firstString(options.platform, event.platform, env("SEAN_PLATFORM"), DEFAULTS.platform);
  const projectId = firstString(options.projectId, event.project_id, env("SEAN_PROJECT_ID"), DEFAULTS.projectId);
  const knowledgeDomain = firstString(
    options.knowledgeDomain,
    event.knowledge_domain,
    env("SEAN_KNOWLEDGE_DOMAIN"),
    DEFAULTS.knowledgeDomain,
  );
  const limit = firstNumber(options.limit, event.limit, env("SEAN_WIKI_HINT_LIMIT"), DEFAULTS.limit);
  if (!prompt) {
    console.error("[sean-agent-hook] turn-start event has no prompt; skipping wiki-hint");
  }

  let hint = { hint_id: "", hint_text: "", hints: [] };
  if (prompt && sessionId) {
    hint = await postWikiHint({
      endpoint,
      apiKey,
      query: prompt,
      sessionId,
      turnId,
      platform,
      projectId,
      knowledgeDomain,
      limit,
      timeoutMs: options.timeoutMs,
    });
  } else if (!sessionId) {
    console.error("[sean-agent-hook] turn-start event has no session_id; skipping wiki-hint");
  }

  // Optional agent-turn report for the coverage denominator (enabled by SEAN_AGENT_TURN_PATH).
  const agentTurnPath = firstString(options.agentTurnPath, env("SEAN_AGENT_TURN_PATH"));
  let agentTurnReported = false;
  if (agentTurnPath && sessionId) {
    agentTurnReported = await reportAgentTurn({
      path: agentTurnPath,
      endpoint,
      apiKey,
      timeoutMs: options.timeoutMs,
      payload: {
        session_id: sessionId,
        turn_id: turnId,
        platform,
        project_id: projectId,
        knowledge_domain: knowledgeDomain,
      },
    });
  }

  if (options.format === "hook") {
    const text = hint.hint_text.trim();
    if (text) {
      process.stdout.write(
        JSON.stringify({
          hookSpecificOutput: { hookEventName: "UserPromptSubmit", additionalContext: text },
        }) + "\n",
      );
    }
    return;
  }
  if (options.format === "json") {
    process.stdout.write(
      JSON.stringify({
        hint_id: hint.hint_id,
        hint_text: hint.hint_text,
        hints_count: hint.hints.length,
        agent_turn_reported: agentTurnReported,
      }) + "\n",
    );
    return;
  }
  if (hint.hint_text.trim()) process.stdout.write(hint.hint_text.trim() + "\n");
}

function runTurnEnd(event, options) {
  const searched =
    Boolean(event.searched) ||
    (Array.isArray(event.search_ids) && event.search_ids.length > 0) ||
    (Array.isArray(event.searchIds) && event.searchIds.length > 0);
  const searchIds = Array.isArray(event.search_ids)
    ? event.search_ids
    : Array.isArray(event.searchIds)
      ? event.searchIds
      : [];
  const reminder = buildFeedbackReminder({
    searched,
    searchIds,
    hasFeedback: Boolean(event.has_feedback) || Boolean(event.hasFeedback),
  });
  if (options.format === "json") {
    process.stdout.write(JSON.stringify({ reminder }) + "\n");
    return;
  }
  if (reminder) process.stdout.write(reminder + "\n");
}

function parseArgs(argv) {
  const args = {
    command: "",
    format: "plain",
    platform: "",
    endpoint: "",
    projectId: "",
    knowledgeDomain: "",
    limit: 0,
    agentTurnPath: "",
    timeoutMs: DEFAULTS.timeoutMs,
  };
  const rest = argv.slice(2);
  args.command = rest.shift() || "";
  for (let i = 0; i < rest.length; i++) {
    const arg = rest[i];
    const next = () => rest[++i] || "";
    if (arg === "--format") args.format = next();
    else if (arg === "--platform") args.platform = next();
    else if (arg === "--endpoint") args.endpoint = next();
    else if (arg === "--project-id") args.projectId = next();
    else if (arg === "--knowledge-domain") args.knowledgeDomain = next();
    else if (arg === "--limit") args.limit = firstNumber(next());
    else if (arg === "--agent-turn-path") args.agentTurnPath = next();
    else if (arg === "--timeout-ms") args.timeoutMs = firstNumber(next()) || DEFAULTS.timeoutMs;
  }
  return args;
}

async function main() {
  const options = parseArgs(process.argv);
  const event = readEvent();
  if (options.command === "turn-start") {
    await runTurnStart(event, options);
    return;
  }
  if (options.command === "turn-end") {
    runTurnEnd(event, options);
    return;
  }
  console.error("usage: sean-agent-hook.mjs <turn-start|turn-end> [--format plain|json|hook] [--platform dsh]");
  process.exitCode = 2;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((err) => {
    // Fail-open for hooks: report the error but do not block the prompt.
    console.error("[sean-agent-hook] unexpected error (fail-open): " + (err?.message || String(err)));
  });
}
