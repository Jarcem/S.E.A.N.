#!/usr/bin/env python3
"""Minimal SEAN Agent Usage Contract v1 HTTP client (stdlib only).

This is a thin transport example, not a second copy of the rules. The single
source of truth for agent behavior is the server-owned contract:
  * GET /api/agent/guide
  * SEAN_AGENT_USAGE.md
  * integrations/agent-adapters/README.md

It can be used directly (selftest/search/recall/feedback/turn) or as a platform
prompt-hook helper (`wiki-hint --hook-output --hook-stdin`). The API key is read
from SEAN_AGENT_KEY and is never printed or written to disk.
"""

import argparse
import hashlib
import json
import os
import sys
import urllib.error
import urllib.request
import uuid

DEFAULT_BASE_URL = "http://127.0.0.1:8000"
SESSION_HEADER = "X-SEAN-Session-Id"


class SeanClientError(RuntimeError):
    pass


def _base_url(args):
    value = getattr(args, "base_url", None) or os.environ.get("SEAN_BASE_URL") or DEFAULT_BASE_URL
    return str(value).strip().rstrip("/")


def _api_key(args):
    value = getattr(args, "api_key", None) or os.environ.get("SEAN_AGENT_KEY") or ""
    value = str(value).strip()
    if not value:
        raise SeanClientError(
            "SEAN_AGENT_KEY is not set (or pass --api-key); never hard-code API keys in files"
        )
    return value


def _timeout(args):
    raw = getattr(args, "timeout", None)
    if raw is None:
        raw = os.environ.get("SEAN_TIMEOUT", "15")
    try:
        return float(raw)
    except (TypeError, ValueError):
        return 15.0


def _request(args, method, path, body=None, session_id=None):
    base = _base_url(args)
    key = _api_key(args)
    headers = {
        "Accept": "application/json",
        "Authorization": "Bearer " + key,
    }
    data = None
    if body is not None:
        data = json.dumps(body, ensure_ascii=False).encode("utf-8")
        headers["Content-Type"] = "application/json"
    if session_id:
        headers[SESSION_HEADER] = str(session_id).strip()
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=_timeout(args)) as resp:
            raw = resp.read().decode("utf-8", "replace")
            return json.loads(raw) if raw.strip() else {}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", "replace")
        detail = raw[:500]
        try:
            parsed = json.loads(raw)
            err = parsed.get("error", parsed)
            if isinstance(err, dict):
                detail = "%s: %s" % (err.get("code", ""), err.get("message", ""))
        except (ValueError, AttributeError):
            pass
        raise SeanClientError("%s %s -> HTTP %s (%s)" % (method, path, exc.code, detail)) from None
    except urllib.error.URLError as exc:
        raise SeanClientError("%s %s -> network error: %s" % (method, path, exc.reason)) from None


def _print_json(value):
    print(json.dumps(value, ensure_ascii=False, indent=2))


def _read_hook_input():
    """Read a platform hook payload from stdin when available (fail-open)."""
    try:
        if sys.stdin is None or sys.stdin.isatty():
            return {}
        raw = sys.stdin.read().strip()
    except Exception:
        return {}
    if not raw:
        return {}
    try:
        parsed = json.loads(raw)
    except ValueError:
        return {"prompt": raw}
    return parsed if isinstance(parsed, dict) else {"prompt": raw}


def _hook_prompt(payload):
    for key in ("prompt", "user_prompt", "userPrompt", "text", "query"):
        value = payload.get(key)
        if isinstance(value, str) and value.strip():
            return value
    return ""


def _hook_session(payload):
    for key in ("session_id", "sessionId"):
        value = payload.get(key)
        if isinstance(value, str) and value.strip():
            return value
    return ""


def _tri_state(value):
    if value is None:
        return None
    return str(value).lower() == "true"


def _call_wiki_hint(args, query, session_id, turn_id, platform):
    body = {
        "query": str(query),
        "session_id": session_id,
        "turn_id": turn_id,
        "platform": platform,
    }
    if getattr(args, "project_id", None):
        body["project_id"] = args.project_id
    if getattr(args, "knowledge_domain", None):
        body["knowledge_domain"] = args.knowledge_domain
    if getattr(args, "limit", None):
        body["limit"] = args.limit
    return _request(args, "POST", "/api/agent/wiki-hint", body=body, session_id=session_id)


def _call_search(args, query, session_id):
    body = {"query": str(query)}
    for key in ("project_id", "knowledge_domain", "post_id"):
        value = getattr(args, key, None)
        if value:
            body[key] = value
    if session_id:
        body["session_id"] = session_id
    if getattr(args, "top_k", None):
        body["top_k"] = args.top_k
    if getattr(args, "include_evidence", False):
        body["include_evidence"] = True
    for key, flag in (("activation_enabled", "activation_enabled"), ("trace_enabled", "trace_enabled")):
        value = _tri_state(getattr(args, flag, None))
        if value is not None:
            body[key] = value
    return _request(args, "POST", "/api/agent/search", body=body, session_id=session_id or None)


def _call_feedback(args, search_id, task_outcome, items, note=None):
    body = {"search_id": search_id, "task_outcome": task_outcome, "items": items}
    if note:
        body["note"] = note
    return _request(args, "POST", "/api/search/feedback", body=body)


def cmd_guide(args):
    _print_json(_request(args, "GET", "/api/agent/guide"))
    return 0


def cmd_selftest(args):
    payload = _request(args, "POST", "/api/agent/selftest", body={})
    _print_json(payload)
    return 0 if payload.get("ok") is True else 1


def cmd_wiki_hint(args):
    hook_input = _read_hook_input() if getattr(args, "hook_stdin", False) else {}
    query = args.query or _hook_prompt(hook_input)
    if not query or not query.strip():
        if getattr(args, "hook_output", False):
            return 0
        raise SeanClientError("wiki-hint requires --query (or --hook-stdin with a prompt)")
    session_id = (args.session_id or _hook_session(hook_input) or "").strip()
    if not session_id:
        session_id = "unknown-session"
    turn_id = (args.turn_id or "").strip()
    if not turn_id:
        if getattr(args, "hook_output", False) or getattr(args, "hook_stdin", False):
            # Stable per prompt in a session so retries are idempotent.
            turn_id = hashlib.sha256((session_id + "\n" + query).encode("utf-8")).hexdigest()[:16]
        else:
            turn_id = session_id + "-turn-1"
    platform = args.platform or "other"
    try:
        payload = _call_wiki_hint(args, query, session_id, turn_id, platform)
    except SeanClientError as exc:
        if getattr(args, "hook_output", False):
            # Prompt hooks must fail open and never block the user prompt.
            print("sean wiki-hint skipped (fail-open): %s" % exc, file=sys.stderr)
            return 0
        raise
    if getattr(args, "hook_output", False):
        hint_text = (payload.get("hint_text") or "").strip()
        if hint_text:
            out = {
                "hookSpecificOutput": {
                    "hookEventName": "UserPromptSubmit",
                    "additionalContext": hint_text,
                }
            }
            print(json.dumps(out, ensure_ascii=False))
        return 0
    if getattr(args, "hint_text_only", False):
        print((payload.get("hint_text") or "").strip())
        return 0
    _print_json(payload)
    return 0


def cmd_search(args):
    session_id = (args.session_id or "").strip()
    payload = _call_search(args, args.query, session_id)
    _print_json(payload)
    return 0


def cmd_recall(args):
    session_id = (args.session_id or "").strip()
    body = {"user_message": args.user_message}
    if session_id:
        body["session_id"] = session_id
    if args.project_id:
        body["project_id"] = args.project_id
    if args.knowledge_domain:
        body["knowledge_domain"] = args.knowledge_domain
    if args.top_k:
        body["top_k"] = args.top_k
    if args.include_evidence:
        body["include_evidence"] = True
    payload = _request(args, "POST", "/api/agent/recall", body=body, session_id=session_id or None)
    _print_json(payload)
    return 0


def _parse_items(specs):
    items = []
    for spec in specs or []:
        if ":" not in spec:
            raise SeanClientError("--item must be KNOWLEDGE_ID:VERDICT, got %r" % spec)
        knowledge_id, verdict = spec.split(":", 1)
        knowledge_id = knowledge_id.strip()
        verdict = verdict.strip()
        if not knowledge_id or not verdict:
            raise SeanClientError("--item must be KNOWLEDGE_ID:VERDICT, got %r" % spec)
        items.append({"knowledge_id": knowledge_id, "verdict": verdict})
    return items


def cmd_feedback(args):
    payload = _call_feedback(args, args.search_id, args.task_outcome, _parse_items(args.item), args.note)
    _print_json(payload)
    return 0


def cmd_turn(args):
    """Demo flow: wiki-hint -> search -> feedback (verdicts are caller-owned)."""
    base = _base_url(args)
    _api_key(args)  # fail early with a clear message when the key is missing
    session_id = (args.session_id or "").strip() or ("agent-client-" + uuid.uuid4().hex[:12])
    turn_id = (args.turn_id or "").strip() or (session_id + "-turn-1")
    platform = args.platform or "other"

    print("== Wiki-Hint (non-citable hints; default on, fail-open) ==")
    try:
        hint = _call_wiki_hint(args, args.query, session_id, turn_id, platform)
        hint_text = (hint.get("hint_text") or "").strip()
        if hint_text:
            print(hint_text)
        else:
            print("(no hints; continue without injecting anything)")
    except SeanClientError as exc:
        print("(wiki-hint skipped: %s)" % exc)

    print("\n== Search ==")
    search = _call_search(args, args.query, session_id)
    _print_json(search)

    results = search.get("results") or []
    search_id = search.get("search_id") or ""
    print("\n== Feedback (demo only: verdicts must reflect actual use) ==")
    if not search_id or not results:
        print("(no returned items; nothing to submit feedback for)")
        return 0
    items = [
        {"knowledge_id": item.get("knowledge_id", ""), "verdict": args.verdict}
        for item in results
        if item.get("knowledge_id")
    ]
    note = args.note or "agent_client.py turn demo; verdicts are illustrative"
    feedback = _call_feedback(args, search_id, args.task_outcome, items, note)
    _print_json(feedback)
    return 0


def _add_common(parser):
    parser.add_argument("--base-url", default=None, help="SEAN base URL (default: $SEAN_BASE_URL or http://127.0.0.1:8000)")
    parser.add_argument("--api-key", default=None, help="API key (prefer SEAN_AGENT_KEY; never commit keys)")
    parser.add_argument("--timeout", type=float, default=None, help="HTTP timeout seconds (default: $SEAN_TIMEOUT or 15)")


def _add_context(parser):
    _add_common(parser)
    parser.add_argument("--session-id", default=None, help="session id shared by every call in the session")
    parser.add_argument("--project-id", default=None, help="project id (optional)")
    parser.add_argument("--knowledge-domain", default=None, help="knowledge domain (optional)")


def build_parser():
    parser = argparse.ArgumentParser(
        description="SEAN Agent Usage Contract v1 HTTP client (see GET /api/agent/guide and SEAN_AGENT_USAGE.md)."
    )
    sub = parser.add_subparsers(dest="command", required=True)

    p_guide = sub.add_parser("guide", help="GET /api/agent/guide")
    _add_common(p_guide)
    p_guide.set_defaults(func=cmd_guide)

    p_self = sub.add_parser("selftest", help="POST /api/agent/selftest (exit 0 only when ok=true)")
    _add_common(p_self)
    p_self.set_defaults(func=cmd_selftest)

    p_hint = sub.add_parser("wiki-hint", help="POST /api/agent/wiki-hint (default-on non-citable hints)")
    _add_context(p_hint)
    p_hint.add_argument("--query", default=None, help="prompt-derived query (or read from --hook-stdin)")
    p_hint.add_argument("--turn-id", default=None, help="stable turn id; same session+turn is idempotent")
    p_hint.add_argument(
        "--platform",
        default="other",
        choices=["claude-code", "codex", "trae", "zcode", "dsh", "other"],
        help="platform label recorded with the hint event",
    )
    p_hint.add_argument("--limit", type=int, default=None, help="max hints (server default 3, cap 5)")
    p_hint.add_argument("--hook-output", action="store_true", help="print UserPromptSubmit additionalContext JSON; fail-open")
    p_hint.add_argument("--hook-stdin", action="store_true", help="read prompt/session_id JSON from stdin (platform hooks)")
    p_hint.add_argument("--hint-text-only", action="store_true", help="print only hint_text")
    p_hint.set_defaults(func=cmd_wiki_hint)

    p_search = sub.add_parser("search", help="POST /api/agent/search (same result fields as search_knowledge)")
    _add_context(p_search)
    p_search.add_argument("--query", required=True, help="concise query")
    p_search.add_argument("--post-id", default=None, help="post id (optional)")
    p_search.add_argument("--top-k", type=int, default=None, help="top_k (recommended 5-10; server default 10, cap 50)")
    p_search.add_argument("--include-evidence", action="store_true", help="include evidence in results")
    p_search.add_argument("--activation-enabled", choices=["true", "false"], default=None)
    p_search.add_argument("--trace-enabled", choices=["true", "false"], default=None)
    p_search.set_defaults(func=cmd_search)

    p_recall = sub.add_parser("recall", help="POST /api/agent/recall (opt-in prefetch; one search)")
    _add_context(p_recall)
    p_recall.add_argument("--user-message", required=True, help="user message used as the search query")
    p_recall.add_argument("--top-k", type=int, default=None)
    p_recall.add_argument("--include-evidence", action="store_true")
    p_recall.set_defaults(func=cmd_recall)

    p_fb = sub.add_parser("feedback", help="POST /api/search/feedback for a returned search_id")
    _add_common(p_fb)
    p_fb.add_argument("--search-id", required=True)
    p_fb.add_argument("--task-outcome", default="unknown", choices=["success", "partial", "failed", "unknown"])
    p_fb.add_argument("--item", action="append", default=[], metavar="KNOWLEDGE_ID:VERDICT", help="repeatable; adopted/rejected/unused")
    p_fb.add_argument("--note", default=None)
    p_fb.set_defaults(func=cmd_feedback)

    p_turn = sub.add_parser("turn", help="demo: wiki-hint -> search -> feedback")
    _add_context(p_turn)
    p_turn.add_argument("--query", required=True, help="current task/prompt query")
    p_turn.add_argument("--turn-id", default=None)
    p_turn.add_argument(
        "--platform",
        default="other",
        choices=["claude-code", "codex", "trae", "zcode", "dsh", "other"],
    )
    p_turn.add_argument("--limit", type=int, default=None)
    p_turn.add_argument("--top-k", type=int, default=None)
    p_turn.add_argument("--include-evidence", action="store_true")
    p_turn.add_argument("--activation-enabled", choices=["true", "false"], default=None)
    p_turn.add_argument("--trace-enabled", choices=["true", "false"], default=None)
    p_turn.add_argument("--verdict", default="unused", choices=["adopted", "rejected", "unused"], help="demo verdict for every returned item")
    p_turn.add_argument("--task-outcome", default="unknown", choices=["success", "partial", "failed", "unknown"])
    p_turn.add_argument("--note", default=None)
    p_turn.set_defaults(func=cmd_turn)
    return parser


def main(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return args.func(args) or 0
    except SeanClientError as exc:
        print("error: %s" % exc, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
