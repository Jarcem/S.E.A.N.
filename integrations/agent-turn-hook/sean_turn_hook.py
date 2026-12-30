#!/usr/bin/env python3
"""Cross-platform turn-end hook for SEAN (stdlib only).

Native hook payloads from supported agent platforms are normalized into a
SEAN turn-conclusion event and posted to ``POST /api/events/turn-concluded``.

Design goals:
* fail-open for agent hooks: never block the agent, exit 0 even on errors;
* no stdout output by default (hooks that parse stdout stay safe);
* no plaintext API key on disk (read ``SEAN_AGENT_KEY`` from the environment);
* stable per-session turn_seq with a small local state file (SEAN requires a
  monotonic positive integer, and merges/waits on session gaps);
* project_id / knowledge_domain are optional and omitted unless configured;
  SEAN defaults them and can reclassify knowledge with Taxonomy Replan.

See integrations/agent-turn-hook/README.md for platform setup.
"""

import argparse
import contextlib
import hashlib
import json
import os
import re
import sys
import tempfile
import time
import urllib.error
import urllib.request

try:
    import fcntl
except ImportError:  # pragma: no cover - Windows
    fcntl = None
try:
    import msvcrt
except ImportError:  # pragma: no cover - POSIX
    msvcrt = None

DEFAULT_BASE_URL = "http://127.0.0.1:8000"
DEFAULT_STATE_FILE = os.path.join(os.path.expanduser("~"), ".cache", "sean-turn-hook", "state.json")
DEFAULT_MIN_CHARS = 120
DEFAULT_CONTENT_MAX = 2000
DEFAULT_DIGEST_CHARS = 200
DEFAULT_DEDUPE_SECONDS = 30
DEFAULT_TIMEOUT = 10.0

PLATFORMS = (
    "auto",
    "generic",
    "claude-code",
    "codex",
    "cursor",
    "grok-build",
    "windsurf",
    "kiro",
    "cline",
    "gemini-cli",
    "qwen-code",
    "trae",
    "codebuddy",
    "workbuddy",
    "copilot-cli",
    "opencode",
    "amp",
    "continue",
    "aider",
    "zed",
    "roo-code",
)


class HookError(RuntimeError):
    """A fatal configuration or transport error for this hook invocation."""


def _norm_key(value):
    return re.sub(r"[^a-z0-9]", "", str(value).lower())


def _get(mapping, *names):
    """Get a value from a mapping by literal or normalized key name."""
    if not isinstance(mapping, dict):
        return None
    for name in names:
        if name in mapping and mapping[name] not in (None, ""):
            return mapping[name]
    normalized = {_norm_key(k): v for k, v in mapping.items()}
    for name in names:
        key = _norm_key(name)
        if key in normalized and normalized[key] not in (None, ""):
            return normalized[key]
    return None


def _find_deep(value, names, max_depth=3):
    """Breadth-first lookup of a field in nested payload objects."""
    wanted = {_norm_key(n) for n in names}
    queue = [(value, 0)]
    while queue:
        item, depth = queue.pop(0)
        if isinstance(item, dict):
            for k, v in item.items():
                if _norm_key(k) in wanted and v not in (None, ""):
                    return v
            if depth < max_depth:
                for v in item.values():
                    if isinstance(v, (dict, list)):
                        queue.append((v, depth + 1))
        elif isinstance(item, list) and depth < max_depth:
            for v in item:
                if isinstance(v, (dict, list)):
                    queue.append((v, depth + 1))
    return None


def _stringify_content(value):
    """Extract assistant-visible text from a string/content-block structure."""
    if value is None:
        return ""
    if isinstance(value, str):
        return value
    if isinstance(value, list):
        parts = []
        for item in value:
            if isinstance(item, str):
                parts.append(item)
                continue
            if not isinstance(item, dict):
                continue
            item_type = str(item.get("type", "")).lower()
            # Tool calls/results, images and reasoning are not the final answer.
            if item_type in (
                "tool_use",
                "tool_result",
                "tool-call",
                "tool-result",
                "image",
                "image_url",
                "input_image",
                "thinking",
                "reasoning",
                "redacted_thinking",
            ):
                continue
            text = _get(item, "text", "content", "output_text", "input_text", "message", "response", "output", "result", "answer", "completion")
            if text is not None:
                parts.append(_stringify_content(text))
        return "\n".join(p for p in parts if p)
    if isinstance(value, dict):
        for key in (
            "text",
            "content",
            "message",
            "response",
            "output",
            "result",
            "answer",
            "completion",
            "last_assistant_message",
            "assistant_message",
        ):
            nested = value.get(key)
            if nested is not None and nested is not value:
                text = _stringify_content(nested)
                if text.strip():
                    return text
        return ""
    return ""


def _direct_text(payload, keys):
    for key in keys:
        value = _get(payload, key)
        if isinstance(value, str) and value.strip():
            return value
        text = _stringify_content(value)
        if text.strip():
            return text
    return ""


def _read_tail(path, max_bytes=8 * 1024 * 1024):
    try:
        size = os.path.getsize(path)
        with open(path, "rb") as handle:
            if size > max_bytes:
                handle.seek(size - max_bytes)
                data = handle.read()
                # Drop the partial first line after seeking into the middle.
                data = data.split(b"\n", 1)[-1]
            else:
                data = handle.read()
        return data.decode("utf-8", "replace")
    except OSError:
        return ""


def _messages_from_document(document):
    if isinstance(document, list):
        return document
    if isinstance(document, dict):
        for key in ("messages", "turns", "events", "entries", "items", "history", "conversation", "trajectory"):
            value = document.get(key)
            if isinstance(value, list):
                return value
            if isinstance(value, dict):
                nested = _messages_from_document(value)
                if nested:
                    return nested
        return [document]
    return []


def _assistant_text_from_entry(entry):
    if not isinstance(entry, dict):
        return ""
    if entry.get("isSidechain") is True:
        return ""
    message = entry.get("message")
    if not isinstance(message, dict):
        message = None
    role = _get(entry, "role", "type", "author")
    if message is not None:
        role = _get(message, "role", "type") or role
    role_text = str(role or "").strip().lower()
    if role_text not in ("assistant", "ai", "model", "agent", "assistant_message"):
        return ""
    content = None
    if message is not None:
        content = _get(message, "content", "text", "response", "message")
    if content is None:
        content = _get(entry, "content", "text", "response", "last_assistant_message", "assistant_message", "answer", "completion", "output")
    return _stringify_content(content)


def _transcript_last_assistant(path):
    if not path or not os.path.isfile(path):
        return ""
    text = _read_tail(path)
    if not text.strip():
        return ""
    entries = []
    try:
        document = json.loads(text)
        entries = _messages_from_document(document)
    except ValueError:
        for line in text.splitlines():
            line = line.strip()
            if not line:
                continue
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if isinstance(item, dict):
                entries.append(item)
    if not entries and text.strip():
        entries = [{"role": "assistant", "content": text}]
    for entry in reversed(entries):
        answer = _assistant_text_from_entry(entry)
        if answer.strip():
            return answer
    return ""


def _cwd_of(payload):
    value = _get(payload, "cwd", "workdir", "working_directory", "workingDirectory", "project_dir", "projectPath", "workspace_root")
    if value:
        return str(value)
    roots = _get(payload, "workspace_roots", "workspaceRoots", "workspace_folders")
    if isinstance(roots, list) and roots:
        first = roots[0]
        if isinstance(first, dict):
            first = _get(first, "path", "uri", "root")
        if first:
            return str(first)
    return os.getcwd()


def _transcript_path(payload, cwd):
    value = _get(
        payload,
        "transcript_path",
        "transcriptPath",
        "transcript",
        "conversation_log",
        "conversationLog",
        "history_path",
        "historyPath",
        "session_file",
        "sessionFile",
        "conversation_path",
        "conversationPath",
    )
    if isinstance(value, dict):
        value = _get(value, "path", "file", "filename")
    if not value or not isinstance(value, str):
        return ""
    path = os.path.expanduser(value.strip())
    if not os.path.isabs(path):
        path = os.path.join(cwd or os.getcwd(), path)
    return path


def _session_from(payload, args, platform):
    explicit = args.session_id or os.environ.get("SEAN_SESSION_ID")
    if explicit:
        return str(explicit).strip()
    value = _find_deep(
        payload,
        (
            "session_id",
            "sessionId",
            "session-id",
            "conversation_id",
            "conversationId",
            "conversation-id",
            "thread_id",
            "threadId",
            "thread-id",
            "chat_id",
            "chatId",
            "task_id",
            "taskId",
        ),
    )
    if value is None:
        value = _find_deep(payload, ("id",))
    if value not in (None, ""):
        return str(value).strip()
    seed = "%s|%s|%s" % (platform, args.base_url or DEFAULT_BASE_URL, _cwd_of(payload))
    return platform + "-" + hashlib.sha256(seed.encode("utf-8")).hexdigest()[:16]


def _turn_id_from(payload, args):
    if args.turn_id:
        return str(args.turn_id).strip()
    value = _find_deep(
        payload,
        (
            "turn_id",
            "turnId",
            "turn-id",
            "generation_id",
            "generationId",
            "generation-id",
            "message_id",
            "messageId",
            "message-id",
            "response_id",
            "responseId",
            "response-id",
            "prompt_id",
            "promptId",
            "prompt-id",
            "execution_id",
            "executionId",
            "request_id",
            "requestId",
        ),
    )
    return str(value).strip() if value not in (None, "") else ""


def _event_name(payload):
    value = _get(payload, "hook_event_name", "hookEventName", "event_name", "eventName", "event", "type", "hook")
    if isinstance(value, dict):
        value = _get(value, "name", "type", "event")
    return str(value or "").strip()


def _failure_reason(payload):
    if payload.get("error") not in (None, "", False):
        return "error"
    for key in ("stop_reason", "stopReason", "reason", "status", "outcome", "finish_reason", "finishReason"):
        value = _get(payload, key)
        if isinstance(value, dict):
            value = _get(value, "kind", "type", "status", "value")
        if not isinstance(value, str):
            continue
        text = value.strip().lower()
        if text in (
            "error",
            "failed",
            "failure",
            "aborted",
            "abort",
            "cancelled",
            "canceled",
            "interrupted",
            "interrupt",
            "timeout",
            "timed_out",
            "max_tokens",
            "length",
        ):
            return "%s=%s" % (key, value)
    return ""


def _assistant_from_payload_or_transcript(payload, cwd, keys):
    answer = _direct_text(payload, keys)
    if answer.strip():
        return answer
    path = _transcript_path(payload, cwd)
    if path:
        return _transcript_last_assistant(path)
    return ""


def _extract_claude_code(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event not in ("Stop",):
        return {"skip": "unsupported hook event %r (configure the Stop hook)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "claude-code"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_codex(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    cwd = _cwd_of(payload)
    if event.lower() == "stop":
        if _get(payload, "stop_hook_active") is True:
            return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
        answer = _assistant_from_payload_or_transcript(
            payload,
            cwd,
            ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
        )
        return {
            "session_id": _session_from(payload, args, "codex"),
            "turn_id": _turn_id_from(payload, args),
            "turn_seq": None,
            "assistant_text": answer,
            "cwd": cwd,
            "event": "Stop",
        }
    if event and event.lower() not in ("agent-turn-complete", "agent_turn_complete", "agent-turn-completed", "turn-complete", "notification"):
        return {"skip": "unsupported codex event %r" % event}
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        (
            "last-assistant-message",
            "last_assistant_message",
            "lastAssistantMessage",
            "assistant_message",
            "assistantMessage",
        ),
    )
    if not answer.strip() and payload.get("type") == "agent-turn-complete":
        # Codex always includes last-assistant-message; an empty value means the
        # turn ended without an assistant message (e.g. user abort).
        return {"skip": "codex turn has no last-assistant-message"}
    return {
        "session_id": _session_from(payload, args, "codex"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "agent-turn-complete",
    }


def _extract_gemini_cli(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() not in ("afteragent", "after_agent"):
        return {"skip": "unsupported gemini-cli event %r (configure AfterAgent)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (retry sequence)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("prompt_response", "promptResponse", "last_assistant_message", "assistant_message", "response"),
    )
    return {
        "session_id": _session_from(payload, args, "gemini-cli"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "AfterAgent",
    }


def _extract_qwen_code(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported qwen-code event %r (configure Stop)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "qwen-code"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_copilot_cli(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() not in ("agentstop", "agent_stop", "stop"):
        return {"skip": "unsupported copilot-cli event %r (configure agentStop)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    reason = _get(payload, "stopReason", "stop_reason", "reason")
    if reason and str(reason).strip().lower() not in ("end_turn", "endturn", "completed", "complete", "success"):
        return {"skip": "copilot stop reason %r is not a completed turn" % reason}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage", "response", "text"),
    )
    return {
        "session_id": _session_from(payload, args, "copilot-cli"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "agentStop",
    }


def _extract_trae(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported trae event %r (configure Stop)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "trae"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_workbuddy(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported workbuddy event %r (configure Stop)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "workbuddy"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_codebuddy(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported codebuddy event %r (configure Stop)" % event}
    if _get(payload, "stop_hook_active") is True:
        return {"skip": "stop_hook_active=true (another Stop hook is continuing the turn)"}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "codebuddy"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_continue(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported continue event %r (configure Stop)" % event}
    cwd = _cwd_of(payload)
    # Continue's current fireStop helper hard-codes stop_hook_active=true, so do
    # not reject on it here. Treat Continue Stop as experimental until its wiring
    # is verified in the installed release.
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage"),
    )
    return {
        "session_id": _session_from(payload, args, "continue"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event or "Stop",
    }


def _extract_amp(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    if event and event.lower() not in ("agent.end", "agent_end"):
        return {"skip": "unsupported amp event %r (configure agent.end)" % event}
    status = _get(payload, "status")
    if status and str(status).strip().lower() not in ("done", "success", "completed"):
        return {"skip": "amp agent.end status=%r is not done" % status}
    messages = _get(payload, "messages")
    answer = ""
    if isinstance(messages, list):
        for message in reversed(messages):
            if not isinstance(message, dict):
                continue
            role = str(_get(message, "role") or "").strip().lower()
            if role != "assistant":
                continue
            stop_reason = _get(message, "stopReason", "stop_reason")
            if stop_reason and str(stop_reason).strip().lower() not in ("end_turn", "endturn", "completed", "complete"):
                continue
            text = _stringify_content(_get(message, "content"))
            if text.strip():
                answer = text
                break
    if not isinstance(messages, list):
        answer = _direct_text(payload, ("text", "assistant_message", "last_assistant_message"))
    thread = _get(payload, "thread")
    thread_id = _get(thread, "id") if isinstance(thread, dict) else None
    return {
        "session_id": str(thread_id or _session_from(payload, args, "amp")).strip(),
        "turn_id": str(_get(payload, "id") or _turn_id_from(payload, args) or "").strip(),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event or "agent.end",
    }


def _transcript_last_assistant_from_entries(entries):
    """Reuse transcript assistant extraction for an inline entry list."""
    for entry in reversed(entries or []):
        answer = _assistant_text_from_entry(entry)
        if answer.strip():
            return answer
    return ""


def _extract_opencode(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    lowered = event.lower()
    if lowered and lowered not in (
        "session.idle",
        "session_idle",
        "session.execution.succeeded",
        "session_execution_succeeded",
    ):
        return {"skip": "unsupported opencode event %r (use a session terminal event)" % event}
    answer = _assistant_from_payload_or_transcript(
        payload,
        _cwd_of(payload),
        ("assistant_message", "assistantMessage", "last_assistant_message", "lastAssistantMessage", "message", "text"),
    )
    if not answer.strip() and isinstance(_get(payload, "messages"), list):
        answer = _transcript_last_assistant_from_entries(_get(payload, "messages"))
    return {
        "session_id": _session_from(payload, args, "opencode"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event or "session.idle",
    }


def _extract_generic(payload, args):
    event = str(args.event or _event_name(payload) or "").strip()
    lowered = event.lower()
    if lowered and any(token in lowered for token in ("pretool", "posttool", "beforetool", "aftertool", "tooluse", "tool_result", "userprompt", "promptsubmit", "sessionstart", "session_start", "startup", "beforeagent", "beforemodel", "beforemodel")):
        return {"skip": "non-terminal hook event %r" % event}
    cwd = _cwd_of(payload)
    answer = _assistant_from_payload_or_transcript(
        payload,
        cwd,
        (
            "last_assistant_message",
            "lastAssistantMessage",
            "last-assistant-message",
            "assistant_message",
            "assistantMessage",
            "assistant_response",
            "assistantResponse",
            "final_response",
            "finalResponse",
            "final_message",
            "finalMessage",
            "prompt_response",
            "promptResponse",
            "response",
            "answer",
            "completion",
            "content",
            "message",
            "text",
            "output",
        ),
    )
    return {
        "session_id": _session_from(payload, args, args.platform),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": cwd,
        "event": event,
    }


def _windsurf_last_response(path):
    """Return the last planner response from a Windsurf Cascade JSONL transcript."""
    if not path or not os.path.isfile(path):
        return ""
    text = _read_tail(path)
    entries = []
    try:
        document = json.loads(text)
        entries = _messages_from_document(document)
    except ValueError:
        for line in text.splitlines():
            line = line.strip()
            if not line:
                continue
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if isinstance(item, dict):
                entries.append(item)
    last = ""
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        entry_type = str(_get(entry, "type", "kind") or "").lower()
        if "planner_response" in entry_type or "planner_response" in entry:
            planner = _get(entry, "planner_response")
            if isinstance(planner, dict):
                response = _get(planner, "response", "text", "content")
            else:
                response = planner
            response = _stringify_content(response)
            if response.strip():
                last = response
    return last


def _extract_windsurf(payload, args):
    event = str(args.event or _get(payload, "agent_action_name", "hook_event_name", "hookEventName", "event", "type") or "").strip()
    lowered = event.lower()
    if lowered not in ("post_cascade_response", "post_cascade_response_with_transcript"):
        return {"skip": "unsupported windsurf event %r (configure the post-response hooks)" % event}
    tool_info = _get(payload, "tool_info", "toolInfo")
    if not isinstance(tool_info, dict):
        tool_info = payload
    answer = ""
    if lowered == "post_cascade_response_with_transcript":
        path = _get(tool_info, "transcript_path", "transcriptPath", "transcript")
        if path:
            path = os.path.expanduser(str(path))
            if not os.path.isabs(path):
                path = os.path.join(_cwd_of(payload), path)
            answer = _windsurf_last_response(path)
    if not answer.strip():
        answer = _stringify_content(_get(tool_info, "response", "text", "content", "message"))
    return {
        "session_id": str(_get(payload, "trajectory_id", "trajectoryId", "session_id", "sessionId") or _session_from(payload, args, "windsurf")).strip(),
        "turn_id": str(_get(payload, "execution_id", "executionId", "turn_id", "turnId") or "").strip(),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event,
    }


def _extract_kiro(payload, args):
    event = str(args.event or _get(payload, "hook_event_name", "hookEventName", "event", "type") or "").strip()
    if event and event.lower() not in ("stop", "agentstop", "agent_stop"):
        return {"skip": "unsupported kiro event %r (configure the Stop trigger)" % event}
    answer = _assistant_from_payload_or_transcript(
        payload,
        _cwd_of(payload),
        ("last_assistant_message", "lastAssistantMessage", "assistant_message", "assistantMessage", "response", "text"),
    )
    if not answer.strip() and os.environ.get("SEAN_TURN_HOOK_TRANSCRIPT"):
        answer = _transcript_last_assistant(os.path.expanduser(os.environ["SEAN_TURN_HOOK_TRANSCRIPT"]))
    return {
        "session_id": _session_from(payload, args, "kiro"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event or "Stop",
    }


def _cline_last_assistant(task_id):
    """Locate Cline's persisted UI messages and return the final result text."""
    if not task_id:
        return ""
    home = os.path.expanduser("~")
    candidates = []
    env_dir = os.environ.get("SEAN_TURN_HOOK_CLINE_DATA_DIR")
    if env_dir:
        candidates += [
            os.path.join(env_dir, "tasks", task_id, "ui_messages.json"),
            os.path.join(env_dir, task_id, "ui_messages.json"),
        ]
    candidates += [
        os.path.join(home, ".cline", "data", "tasks", task_id, "ui_messages.json"),
        os.path.join(home, ".cline", "data", "sessions", task_id, "ui_messages.json"),
    ]
    for root in (
        os.path.join(home, "Library", "Application Support"),
        os.path.join(home, ".config"),
        os.environ.get("APPDATA", ""),
    ):
        if not root:
            continue
        for variant in (
            "Code",
            "Code - Insiders",
            "Cursor",
            "Windsurf",
            "VSCodium",
            "Trae",
            "Trae CN",
        ):
            candidates.append(
                os.path.join(root, variant, "User", "globalStorage", "saoudrizwan.claude-dev", "tasks", task_id, "ui_messages.json")
            )
    for path in candidates:
        if not os.path.isfile(path):
            continue
        try:
            with open(path, "r", encoding="utf-8") as handle:
                data = json.load(handle)
        except (OSError, ValueError):
            continue
        entries = data if isinstance(data, list) else _messages_from_document(data)
        fallback = ""
        for entry in reversed(entries):
            if not isinstance(entry, dict) or entry.get("partial") is True:
                continue
            text = _stringify_content(_get(entry, "text", "content", "message"))
            if not text.strip():
                continue
            say = str(_get(entry, "say", "type", "kind") or "").lower()
            if say == "completion_result":
                return text
            if say == "text" and not fallback:
                fallback = text
        if fallback:
            return fallback
    return ""


def _extract_cline(payload, args):
    event = str(args.event or _get(payload, "hookName", "hook_event_name", "hookEventName", "event", "type") or "").strip()
    if event and event.lower() not in ("taskcomplete", "task_complete"):
        return {"skip": "unsupported cline event %r (configure TaskComplete)" % event}
    task_complete = _get(payload, "taskComplete", "task_complete")
    metadata = _get(task_complete, "taskMetadata", "task_metadata") if isinstance(task_complete, dict) else None
    task_id = ""
    if isinstance(metadata, dict):
        task_id = str(_get(metadata, "taskId", "task_id", "id", "ulid") or "").strip()
    if not task_id:
        task_id = str(_get(payload, "taskId", "task_id", "session_id", "sessionId") or "").strip()
    answer = _assistant_from_payload_or_transcript(
        payload,
        _cwd_of(payload),
        ("last_assistant_message", "assistant_message", "assistantMessage", "response", "final_message", "completion_result"),
    )
    if not answer.strip():
        answer = _cline_last_assistant(task_id)
    return {
        "session_id": task_id or _session_from(payload, args, "cline"),
        "turn_id": str(_get(metadata, "ulid") if isinstance(metadata, dict) else "") or task_id,
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event or "TaskComplete",
    }


def _extract_grok_build(payload, args):
    event = str(args.event or _get(payload, "hook_event_name", "hookEventName", "event", "type") or "").strip()
    if event and event.lower() != "stop":
        return {"skip": "unsupported grok-build event %r (configure Stop)" % event}
    reason = _get(payload, "reason", "stop_reason", "stopReason")
    if isinstance(reason, dict):
        reason = _get(reason, "kind", "type", "value")
    if reason and str(reason).strip().lower() not in ("end_turn", "endturn", "completed", "complete", "success", "stop"):
        return {"skip": "grok-build stop reason %r is not a completed turn" % reason}
    # Grok Build marks nested-agent stops with subagentType; agent_id/agentId are
    # not part of the documented Stop contract and may appear on main sessions.
    if _get(payload, "subagentType", "subagent_type"):
        return {"skip": "grok-build subagent stop is ignored"}
    answer = _assistant_from_payload_or_transcript(
        payload,
        _cwd_of(payload),
        ("lastAssistantMessage", "last_assistant_message", "assistantMessage", "assistant_message", "response", "text"),
    )
    return {
        "session_id": _session_from(payload, args, "grok-build"),
        "turn_id": _turn_id_from(payload, args),
        "turn_seq": None,
        "assistant_text": answer,
        "cwd": _cwd_of(payload),
        "event": event or "Stop",
    }


# Platform-specific extractors are registered here. More platforms are added as
# their native hook payloads are documented in platforms/<name>/README.md.
EXTRACTORS = {
    "claude-code": _extract_claude_code,
    "codex": _extract_codex,
    "gemini-cli": _extract_gemini_cli,
    "qwen-code": _extract_qwen_code,
    "copilot-cli": _extract_copilot_cli,
    "trae": _extract_trae,
    "workbuddy": _extract_workbuddy,
    "codebuddy": _extract_codebuddy,
    "continue": _extract_continue,
    "amp": _extract_amp,
    "opencode": _extract_opencode,
    "windsurf": _extract_windsurf,
    "kiro": _extract_kiro,
    "cline": _extract_cline,
    "grok-build": _extract_grok_build,
    "aider": _extract_generic,
    "roo-code": _extract_generic,
    "zed": _extract_generic,
    "generic": _extract_generic,
}


def _detect_platform(payload, explicit):
    if explicit and explicit != "auto":
        return explicit
    event = _event_name(payload).lower()
    if event in ("afteragent", "after_agent") or "prompt_response" in payload or "promptResponse" in payload:
        return "gemini-cli"
    if event in ("agentstop", "agent_stop"):
        return "copilot-cli"
    if event in ("afteragentresponse", "after_agent_response"):
        return "cursor"
    if "post_cascade_response" in event:
        return "windsurf"
    if event in ("taskcomplete", "task_complete"):
        return "cline"
    if event in ("agent.end", "agent_end"):
        return "amp"
    if event.startswith("session.") or event.startswith("session_"):
        return "opencode"
    if "agent-turn-complete" in event or "last-assistant-message" in payload or ("last_assistant_message" in payload and "thread-id" in payload):
        return "codex" if ("thread-id" in payload or "turn-id" in payload) else "claude-code"
    if "stop_hook_active" in payload or "last_assistant_message" in payload or "transcript_path" in payload:
        return "claude-code"
    return "generic"


def _state_key(platform, base_url, session_id):
    return "%s|%s|%s" % (platform, base_url, session_id)


@contextlib.contextmanager
def _state_lock(path):
    directory = os.path.dirname(os.path.abspath(path))
    os.makedirs(directory, mode=0o700, exist_ok=True)
    lock_path = path + ".lock"
    handle = open(lock_path, "a+")
    try:
        if fcntl is not None:
            fcntl.flock(handle.fileno(), fcntl.LOCK_EX)
        elif msvcrt is not None:  # pragma: no cover - Windows
            handle.seek(0)
            msvcrt.locking(handle.fileno(), msvcrt.LK_LOCK, 1)
        yield
    finally:
        try:
            if fcntl is not None:
                fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
            elif msvcrt is not None:  # pragma: no cover - Windows
                handle.seek(0)
                msvcrt.locking(handle.fileno(), msvcrt.LK_UNLCK, 1)
        finally:
            handle.close()


def _read_state(path):
    try:
        with open(path, "r", encoding="utf-8") as handle:
            data = json.load(handle)
        if isinstance(data, dict) and isinstance(data.get("sessions"), dict):
            return data
    except (OSError, ValueError):
        pass
    return {"version": 1, "sessions": {}}


def _write_state(path, state):
    directory = os.path.dirname(os.path.abspath(path))
    os.makedirs(directory, mode=0o700, exist_ok=True)
    # Bound stale state growth; keep sessions updated in the last 30 days.
    cutoff = time.time() - 30 * 24 * 3600
    sessions = state.get("sessions", {})
    state["sessions"] = {
        key: value
        for key, value in sessions.items()
        if isinstance(value, dict) and float(value.get("updated_at", 0) or 0) >= cutoff
    }
    fd, tmp_path = tempfile.mkstemp(prefix=".state-", dir=directory)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(state, handle, ensure_ascii=False, sort_keys=True)
        try:
            os.chmod(tmp_path, 0o600)
        except OSError:
            pass
        os.replace(tmp_path, path)
    finally:
        try:
            if os.path.exists(tmp_path):
                os.unlink(tmp_path)
        except OSError:
            pass


def _body_for(platform, session_id, turn_seq, answer, args):
    content = answer.strip()
    digest = re.sub(r"\s+", " ", content).strip()[: args.digest_chars]
    body = {
        "session_id": session_id,
        "turn_seq": int(turn_seq),
        "conclusion_digest": digest,
        "content": content[: args.content_max],
    }
    if args.project_id:
        body["project_id"] = args.project_id
    if args.knowledge_domain:
        body["knowledge_domain"] = args.knowledge_domain
    return body


def _post_event(base_url, api_key, body, timeout):
    url = base_url.rstrip("/") + "/api/events/turn-concluded"
    data = json.dumps(body, ensure_ascii=False).encode("utf-8")
    request = urllib.request.Request(
        url,
        data=data,
        headers={
            "Accept": "application/json",
            "Content-Type": "application/json",
            "Authorization": "Bearer " + api_key,
        },
        method="POST",
    )
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            raw = response.read().decode("utf-8", "replace")
            parsed = json.loads(raw) if raw.strip() else {}
            return response.status, parsed
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", "replace")
        try:
            parsed = json.loads(raw)
        except ValueError:
            parsed = {"raw": raw[:500]}
        return exc.code, parsed
    except Exception as exc:  # network / timeout: fail-open for the agent
        return None, {"error": str(exc)}


def _print_dry_run(platform, body, event, skipped):
    if skipped:
        print(json.dumps({"platform": platform, "skipped": skipped, "event": event}, ensure_ascii=False, indent=2))
    else:
        print(json.dumps({"platform": platform, "event": event, "body": body}, ensure_ascii=False, indent=2))


def _base_url(args):
    base_url = (args.base_url or os.environ.get("SEAN_BASE_URL") or DEFAULT_BASE_URL).strip().rstrip("/")
    if os.environ.get("SEAN_TURN_HOOK_ENDPOINT"):
        base_url = os.environ["SEAN_TURN_HOOK_ENDPOINT"].strip().rstrip("/")
        if base_url.endswith("/api/events/turn-concluded"):
            base_url = base_url[: -len("/api/events/turn-concluded")]
    return base_url


def _submit_answer(platform, session_id, turn_id, answer, args, base_url, event_name):
    """Post one completed turn, maintaining a per-session turn_seq."""
    fingerprint = hashlib.sha256(
        ("%s|%s|%s|%s" % (platform, session_id, turn_id or "", answer.strip())).encode("utf-8")
    ).hexdigest()
    state_key = _state_key(platform, base_url, session_id)
    now = time.time()
    if args.dry_run:
        state = _read_state(args.state_file)
        entry = state["sessions"].get(state_key, {})
        if entry.get("last_fingerprint") == fingerprint and now - float(entry.get("updated_at", 0) or 0) <= args.dedupe_seconds:
            _print_dry_run(platform, None, event_name, "duplicate fingerprint within dedupe window")
            return 0
        seq = int(args.turn_seq) if args.turn_seq else int(entry.get("last_seq", 0) or 0) + 1
        body = _body_for(platform, session_id, seq, answer, args)
        _print_dry_run(platform, body, event_name, None)
        return 0
    if not (args.api_key or os.environ.get("SEAN_AGENT_KEY")):
        raise HookError("SEAN_AGENT_KEY is not set")
    api_key = (args.api_key or os.environ.get("SEAN_AGENT_KEY") or "").strip()
    with _state_lock(args.state_file):
        state = _read_state(args.state_file)
        entry = state["sessions"].get(state_key, {})
        if entry.get("last_fingerprint") == fingerprint and now - float(entry.get("updated_at", 0) or 0) <= args.dedupe_seconds:
            return 0
        if args.turn_seq:
            seq = int(args.turn_seq)
        else:
            seq = int(entry.get("last_seq", 0) or 0) + 1
        if seq <= 0:
            raise HookError("turn_seq must be positive")
        body = _body_for(platform, session_id, seq, answer, args)
        status, response = _post_event(base_url, api_key, body, args.timeout)
        if status is None or status < 200 or status >= 300:
            # Fail-open: do not advance the state, so a later retry can reuse
            # the same sequence number.
            if args.strict:
                raise HookError("POST /api/events/turn-concluded failed: status=%r response=%r" % (status, response))
            return 0
        entry.update(
            {
                "last_seq": max(int(entry.get("last_seq", 0) or 0), seq),
                "last_fingerprint": fingerprint,
                "last_turn_id": turn_id,
                "updated_at": now,
            }
        )
        state["sessions"][state_key] = entry
        _write_state(args.state_file, state)
    return 0


def _run_cursor(payload, args):
    """Cursor hooks split turn capture into afterAgentResponse (text) + stop (flush)."""
    event = str(args.event or _event_name(payload) or "").strip()
    lowered = event.lower()
    cwd = _cwd_of(payload)
    session_id = _session_from(payload, args, "cursor")
    base_url = _base_url(args)
    state_key = _state_key("cursor", base_url, session_id)
    if lowered in ("afteragentresponse", "after_agent_response"):
        answer = _assistant_from_payload_or_transcript(
            payload,
            cwd,
            ("text", "assistant_message", "last_assistant_message", "response"),
        )
        if not answer.strip():
            if args.dry_run:
                _print_dry_run("cursor", None, event, "no assistant message")
            return 0
        if args.dry_run:
            _print_dry_run("cursor", None, event, "cached for stop (dry-run)")
            return 0
        with _state_lock(args.state_file):
            state = _read_state(args.state_file)
            entry = state["sessions"].get(state_key, {})
            entry["pending_text"] = answer
            entry["pending_turn_id"] = _turn_id_from(payload, args)
            entry["updated_at"] = time.time()
            entry["last_fingerprint"] = ""
            state["sessions"][state_key] = entry
            _write_state(args.state_file, state)
        return 0
    if lowered != "stop":
        if args.dry_run:
            _print_dry_run("cursor", None, event, "unsupported cursor event (configure afterAgentResponse and stop)")
        return 0
    status = _get(payload, "status", "stop_status", "stopStatus")
    if status is not None and str(status).strip().lower() not in ("completed", "complete", "success", "succeeded", "ok"):
        if not args.dry_run:
            with _state_lock(args.state_file):
                state = _read_state(args.state_file)
                entry = state["sessions"].get(state_key)
                if entry:
                    entry["pending_text"] = ""
                    entry["last_fingerprint"] = ""
                    entry["updated_at"] = time.time()
                    _write_state(args.state_file, state)
        if args.dry_run:
            _print_dry_run("cursor", None, event, "stop status=%r is not completed" % status)
        return 0
    entry = _read_state(args.state_file)["sessions"].get(state_key, {})
    answer = str(entry.get("pending_text") or "")
    if not answer.strip():
        answer = _transcript_last_assistant(_transcript_path(payload, cwd))
    if not answer.strip():
        if args.dry_run:
            _print_dry_run("cursor", None, event, "no cached or transcript assistant message")
        return 0
    if len(answer.strip()) < args.min_chars:
        if args.dry_run:
            _print_dry_run("cursor", None, event, "assistant message shorter than min_chars (%d)" % args.min_chars)
        return 0
    failure = _failure_reason(payload)
    if failure:
        if args.dry_run:
            _print_dry_run("cursor", None, event, "non-completed turn: " + failure)
        return 0
    turn_id = _turn_id_from(payload, args) or str(entry.get("pending_turn_id") or "")
    return _submit_answer("cursor", session_id, turn_id, answer, args, base_url, event)


def run(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.platform not in PLATFORMS:
        raise HookError("unknown platform %r" % args.platform)
    if args.payload and not args.event_file:
        raw_input = args.payload
    elif args.event_file:
        raw_input = open(args.event_file, "r", encoding="utf-8").read()
    else:
        raw_input = ""
        if not sys.stdin.isatty():
            raw_input = sys.stdin.read()
    payload = {}
    if raw_input.strip():
        try:
            parsed = json.loads(raw_input)
            payload = parsed if isinstance(parsed, dict) else {"data": parsed}
        except ValueError:
            payload = {"_raw_text": raw_input}
    if not payload and not (args.message or args.message_file):
        raise HookError("no hook payload received on stdin/argv")
    platform = _detect_platform(payload, args.platform)
    if platform == "cursor":
        return _run_cursor(payload, args)
    extractor = EXTRACTORS.get(platform, _extract_generic)
    extracted = extractor(payload, args) or {}
    if extracted.get("skip"):
        if args.dry_run:
            _print_dry_run(platform, None, extracted.get("event", ""), extracted["skip"])
        return 0
    answer = ""
    if args.message:
        answer = args.message
    elif args.message_file:
        answer = open(args.message_file, "r", encoding="utf-8").read()
    else:
        answer = extracted.get("assistant_text", "")
    if not answer.strip() and isinstance(payload.get("_raw_text"), str):
        answer = payload["_raw_text"]
    if not answer.strip():
        if args.dry_run:
            _print_dry_run(platform, None, extracted.get("event", ""), "no assistant message")
        return 0
    if len(answer.strip()) < args.min_chars:
        if args.dry_run:
            _print_dry_run(platform, None, extracted.get("event", ""), "assistant message shorter than min_chars (%d)" % args.min_chars)
        return 0
    failure = _failure_reason(payload)
    if failure:
        if args.dry_run:
            _print_dry_run(platform, None, extracted.get("event", ""), "non-completed turn: " + failure)
        return 0
    session_id = str(extracted.get("session_id") or "").strip()
    if not session_id:
        raise HookError("no session id found in hook payload")
    turn_id = str(extracted.get("turn_id") or "").strip()
    return _submit_answer(platform, session_id, turn_id, answer, args, _base_url(args), extracted.get("event", ""))


def build_parser():
    parser = argparse.ArgumentParser(description="Cross-platform turn-end hook for SEAN.")
    parser.add_argument("payload", nargs="?", default=None, help="raw hook JSON (alternative to stdin; used by Codex notify)")
    parser.add_argument("--platform", default=os.environ.get("SEAN_TURN_HOOK_PLATFORM", "auto"), choices=PLATFORMS)
    parser.add_argument("--event", default=None, help="override hook event name (e.g. Cursor afterAgentResponse/stop)")
    parser.add_argument("--event-file", default=None, help="read hook JSON from a file instead of stdin")
    parser.add_argument("--session-id", default=None, help="override session id")
    parser.add_argument("--turn-id", default=None, help="override turn/message id")
    parser.add_argument("--turn-seq", type=int, default=None, help="override turn_seq (normally managed in the state file)")
    parser.add_argument("--message", default=None, help="explicit assistant message override")
    parser.add_argument("--message-file", default=None, help="read assistant message from a file")
    parser.add_argument("--project-id", default=os.environ.get("SEAN_TURN_HOOK_PROJECT_ID", ""), help="optional project id")
    parser.add_argument("--knowledge-domain", default=os.environ.get("SEAN_TURN_HOOK_KNOWLEDGE_DOMAIN", ""), help="optional knowledge domain")
    parser.add_argument("--min-chars", type=int, default=int(os.environ.get("SEAN_TURN_HOOK_MIN_CHARS", str(DEFAULT_MIN_CHARS))))
    parser.add_argument("--content-max", type=int, default=DEFAULT_CONTENT_MAX)
    parser.add_argument("--digest-chars", type=int, default=DEFAULT_DIGEST_CHARS)
    parser.add_argument("--base-url", default=None, help="SEAN base URL (default: SEAN_BASE_URL or http://127.0.0.1:8000)")
    parser.add_argument("--api-key", default=None, help="agent API key (prefer SEAN_AGENT_KEY env)")
    parser.add_argument("--timeout", type=float, default=float(os.environ.get("SEAN_TURN_HOOK_TIMEOUT", str(DEFAULT_TIMEOUT))))
    parser.add_argument("--state-file", default=os.environ.get("SEAN_TURN_HOOK_STATE", DEFAULT_STATE_FILE))
    parser.add_argument("--dedupe-seconds", type=int, default=int(os.environ.get("SEAN_TURN_HOOK_DEDUPE_SECONDS", str(DEFAULT_DEDUPE_SECONDS))))
    parser.add_argument("--dry-run", action="store_true", help="print the normalized request (never the key) without posting")
    parser.add_argument("--strict", action="store_true", help="return non-zero on errors (not recommended for native hooks)")
    parser.add_argument("--debug", action="store_true", help="print diagnostics to stderr")
    return parser


def main(argv=None):
    args = None
    result = 0
    try:
        parser = build_parser()
        args = parser.parse_args(argv)
        result = run(argv)
    except SystemExit as exc:
        result = int(exc.code or 0)
    except Exception as exc:
        if args is not None and args.strict:
            print("sean-turn-hook error: %s" % exc, file=sys.stderr)
            result = 1
        elif args is not None and args.debug:
            print("sean-turn-hook warning: %s" % exc, file=sys.stderr)
            result = 0
        else:
            # Native hooks must fail open: never break the agent because SEAN is down.
            result = 0
    finally:
        # Cline's hook protocol expects a JSON decision line; print it even when
        # the SEAN POST failed, and never print cancel:true.
        if args is not None and args.platform == "cline" and not args.dry_run:
            try:
                sys.stdout.write('{"cancel": false}\n')
                sys.stdout.flush()
            except Exception:
                pass
    return result


if __name__ == "__main__":
    sys.exit(main())
