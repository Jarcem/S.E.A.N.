// SEAN session-end hook (DSH Host plugin).
// On each completed turn it posts a turn-concluded event to the SEAN service,
// which distills it, runs the quality gate, and settles it into LLM-Wiki.
//
// The agent API key is read from the environment variable named by
// config.apiKeyEnv (default SEAN_AGENT_KEY) so it is never stored in the patch.

function extractText(content) {
  return (content || [])
    .filter((b) => b && b.type === "text")
    .map((b) => b.text || "")
    .join("\n")
}

function makeDigest(text, max) {
  return text.trim().replace(/\s+/g, " ").slice(0, max)
}

export function apply(ctx, config) {
  const cfg = config || {}
  const endpoint = String(cfg.endpoint || "http://127.0.0.1:8000").trim().replace(/\/$/, "")
  const projectId = String(cfg.projectId || "general").trim() || "general"
  const knowledgeDomain = String(cfg.knowledgeDomain || "general").trim() || "general"
  const apiKeyEnv = String(cfg.apiKeyEnv || "SEAN_AGENT_KEY").trim() || "SEAN_AGENT_KEY"
  const apiKey = String(cfg.apiKey || "").trim() || (process.env[apiKeyEnv] || "").trim()
  const minChars = Number(cfg.minChars) || 120
  // Knowledge-QC (2026-12-23): send a bounded candidate conclusion, not the full answer.
  const contentMax = Number(cfg.contentMax) || 2000
  const timeoutMs = Number(cfg.timeoutMs) || 10000

  const perSession = new Map()

  function stateFor(session) {
    const sid = String(session.id)
    let st = perSession.get(sid)
    if (!st) {
      st = { turn: null, user: "", assistant: new Map() }
      perSession.set(sid, st)
    }
    return st
  }

  async function postTurn(sid, turn, digest, content) {
    if (!apiKey) {
      ctx.logger?.warn?.("[sean-turn-hook] no API key; set " + apiKeyEnv + " or config.apiKey")
      return
    }
    if (!endpoint) return
    const body = {
      session_id: sid,
      turn_seq: turn,
      conclusion_digest: digest,
      content: content,
      project_id: projectId,
      knowledge_domain: knowledgeDomain,
    }
    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), timeoutMs)
    try {
      const res = await fetch(endpoint + "/api/events/turn-concluded", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: "Bearer " + apiKey,
        },
        body: JSON.stringify(body),
        signal: ctrl.signal,
      })
      if (!res.ok) {
        const text = await res.text()
        ctx.logger?.warn?.("[sean-turn-hook] POST " + res.status + " " + text.slice(0, 400))
      } else {
        ctx.logger?.info?.("[sean-turn-hook] posted turn " + turn + " for session " + sid)
      }
    } catch (err) {
      ctx.logger?.warn?.("[sean-turn-hook] post failed: " + (err && err.message ? err.message : String(err)))
    } finally {
      clearTimeout(timer)
    }
  }

  const onEvent = (session, event) => {
    if (!session || !event) return
    const st = stateFor(session)
    if (event.type === "turn/start") {
      st.turn = event.data.turn
      st.user = ""
      st.assistant.delete(event.data.turn)
      return
    }
    if (event.type === "user/message") {
      const src = event.data && event.data.source
      if (src && src.kind === "user") {
        const text = extractText((event.data && event.data.content) || [])
        if (text.trim()) st.user = st.user ? st.user + "\n\n" + text : text
      }
      return
    }
    if (event.type === "assistant/message") {
      const turn = event.data && event.data.turn
      const msg = event.data && event.data.message
      const text = extractText((msg && msg.content) || [])
      if (turn != null && text.trim()) st.assistant.set(turn, text)
      return
    }
    if (event.type === "turn/end") {
      const turn = event.data && event.data.turn
      const reason = event.data && event.data.reason
      if (!reason || reason.kind !== "completed") return
      const assistant = (turn != null && st.assistant.get(turn)) || ""
      if (assistant.trim().length < minChars) return
      void postTurn(String(session.id), turn, makeDigest(assistant, 200), assistant.trim().slice(0, contentMax))
      return
    }
  }

  const disposeEvent = ctx.on("session/event", onEvent)
  const disposeSession = ctx.on("session/disposed", (session) => {
    if (session) perSession.delete(String(session.id))
  })
  return () => {
    if (typeof disposeEvent === "function") disposeEvent()
    if (typeof disposeSession === "function") disposeSession()
    perSession.clear()
  }
}
