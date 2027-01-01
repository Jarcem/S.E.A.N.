"""Antigravity Stop-hook handling for the SEAN client adapter.

The native Antigravity Stop hook is filtered strictly (error / termination /
subagent / idle flags) and the final PLANNER_RESPONSE text is read from the
Antigravity JSONL transcript before being forwarded through the existing
sean_turn_hook.py collector.
"""

import json
import os
import sys
import tempfile
import time

from common import clean_str, first_present, run_collector

HOOK_PATH = "/v1/hooks/antigravity/stop"

FULL_TRANSCRIPT = "transcript_full.jsonl"
PLAIN_TRANSCRIPT = "transcript.jsonl"
HOME_TRANSCRIPT_DIRS = ("antigravity-ide", "antigravity", "antigravity-cli")
POLL_INTERVAL_SECONDS = 0.25

# Content blocks that must never be treated as the final assistant reply.
SKIP_BLOCK_TYPES = frozenset(
    (
        "thinking",
        "thought",
        "reasoning",
        "redacted_thinking",
        "tool_use",
        "tool_call",
        "tool_calls",
        "function_call",
        "functioncall",
        "tool_result",
        "tool_response",
    )
)


def handle_request(config, raw_body):
    """Filter and forward one Antigravity Stop payload. Never raises."""
    logger = config.logger
    try:
        payload = json.loads(raw_body.decode("utf-8"))
    except (UnicodeDecodeError, ValueError, TypeError):
        logger.info("antigravity: skipping body that is not valid JSON")
        return
    if not isinstance(payload, dict):
        logger.info("antigravity: skipping non-object JSON payload")
        return
    event = _event_name(payload)
    if event != "Stop":
        logger.info("antigravity: skipping event %r", event or "<missing>")
        return
    reason = filter_reason(payload)
    if reason:
        logger.info("antigravity: skipping payload (%s)", reason)
        return
    conversation_id = clean_str(first_present(payload, "conversationId", "conversation_id"))
    reply = find_reply(payload, conversation_id, config.transcript_wait, logger)
    if not reply:
        logger.info(
            "antigravity: no final reply found for conversation %s", conversation_id
        )
        return
    logger.info(
        "antigravity: forwarding reply for conversation %s (%d chars)",
        conversation_id,
        len(reply),
    )
    forward(config, raw_body, conversation_id, reply)


def _event_name(payload):
    for key in ("hookEventName", "hook_event_name"):
        if key in payload:
            text = clean_str(payload[key])
            if text:
                return text
    return ""


def _is_nonempty(value):
    if value is None or value is False:
        return False
    if isinstance(value, str):
        return bool(value.strip())
    if isinstance(value, (list, tuple, dict, set)):
        return bool(value)
    if isinstance(value, (int, float)):
        return value != 0
    return True


def _to_int(value, default=None):
    if value is None:
        return default
    if isinstance(value, bool):
        return int(value)
    try:
        return int(value)
    except (TypeError, ValueError):
        pass
    try:
        text = str(value).strip()
        if not text:
            return default
        return int(float(text))
    except (TypeError, ValueError, OverflowError):
        return default


def filter_reason(payload):
    """Return a skip reason for filtered Antigravity payloads, else empty string."""
    if _is_nonempty(payload.get("error")):
        return "error is non-empty"
    termination = first_present(payload, "terminationReason", "termination_reason")
    if _is_nonempty(termination) and clean_str(termination) != "NO_TOOL_CALL":
        return "terminationReason=%s" % clean_str(termination)
    if first_present(payload, "fullyIdle", "fully_idle") is False:
        return "fullyIdle=false"
    if first_present(payload, "continuationActive", "continuation_active") is True:
        return "continuationActive=true"
    execution_num = _to_int(first_present(payload, "executionNum", "execution_num"), 0)
    if execution_num and execution_num > 0:
        return "executionNum=%s" % execution_num
    conversation_id = clean_str(first_present(payload, "conversationId", "conversation_id"))
    root_id = clean_str(
        first_present(payload, "rootConversationId", "root_conversation_id")
    )
    if not conversation_id:
        return "empty conversationId"
    if root_id and root_id != conversation_id:
        return "subagent conversation"
    return ""


def _content_text(content):
    """Extract only text content from a PLANNER_RESPONSE content field."""
    if isinstance(content, str):
        return content.strip()
    if isinstance(content, dict):
        blocks = [content]
    elif isinstance(content, (list, tuple)):
        blocks = list(content)
    else:
        return ""
    parts = []
    for block in blocks:
        if isinstance(block, str):
            if block.strip():
                parts.append(block)
            continue
        if not isinstance(block, dict):
            continue
        kind = block.get("type", block.get("kind", ""))
        if isinstance(kind, str) and kind.strip().lower() in SKIP_BLOCK_TYPES:
            continue
        text = block.get("text")
        if not isinstance(text, str):
            alt = block.get("content")
            if isinstance(alt, str) and not kind:
                text = alt
        if isinstance(text, str) and text.strip():
            parts.append(text)
    return "\n".join(parts).strip()


def extract_reply_from_file(path):
    """Read one JSONL transcript and return its final eligible reply, or empty."""
    candidates = []
    last_user_step = None
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            for order, line in enumerate(handle):
                line = line.strip()
                if not line:
                    continue
                try:
                    entry = json.loads(line)
                except ValueError:
                    continue
                if not isinstance(entry, dict):
                    continue
                entry_type = entry.get("type")
                if entry_type == "USER_INPUT":
                    step = _to_int(entry.get("step_index"))
                    if step is not None and (
                        last_user_step is None or step > last_user_step
                    ):
                        last_user_step = step
                    continue
                if entry_type != "PLANNER_RESPONSE":
                    continue
                status = entry.get("status")
                if status is not None and status != "DONE":
                    continue
                text = _content_text(entry.get("content"))
                if not text:
                    continue
                candidates.append((order, _to_int(entry.get("step_index")), text))
    except (OSError, UnicodeError):
        return ""
    if not candidates:
        return ""
    if last_user_step is None:
        # No usable USER_INPUT step index: relax to the last eligible reply.
        return candidates[-1][2]
    strict = [
        item
        for item in candidates
        if item[1] is not None and item[1] > last_user_step
    ]
    if strict:
        # Highest step_index wins; on ties the last occurrence in the file wins.
        return max(strict, key=lambda item: (item[1], item[0]))[2]
    relaxed = [item for item in candidates if item[1] is None]
    if relaxed:
        return relaxed[-1][2]
    return ""


def _safe_path_component(value):
    if not value or value in (".", ".."):
        return False
    if "/" in value or "\\" in value or "\x00" in value:
        return False
    return True


def candidate_paths(payload, conversation_id):
    """Return existing transcript files in the documented fallback order."""
    raw_path = first_present(payload, "transcriptPath", "transcript_path")
    candidates = []
    path_text = raw_path.strip() if isinstance(raw_path, str) else ""
    if path_text:
        expanded = os.path.expanduser(path_text)
        if not os.path.isabs(expanded):
            cwd = clean_str(payload.get("cwd")) or os.getcwd()
            if not os.path.isabs(cwd):
                cwd = os.path.abspath(cwd)
            expanded = os.path.join(cwd, expanded)
        candidates.append(expanded)
        if os.path.basename(expanded) != FULL_TRANSCRIPT:
            directory = os.path.dirname(expanded) or "."
            candidates.append(os.path.join(directory, FULL_TRANSCRIPT))
            candidates.append(os.path.join(directory, PLAIN_TRANSCRIPT))
    elif _safe_path_component(conversation_id):
        for variant in HOME_TRANSCRIPT_DIRS:
            directory = os.path.expanduser(
                os.path.join(
                    "~",
                    ".gemini",
                    variant,
                    "brain",
                    conversation_id,
                    ".system_generated",
                    "logs",
                )
            )
            candidates.append(os.path.join(directory, FULL_TRANSCRIPT))
            candidates.append(os.path.join(directory, PLAIN_TRANSCRIPT))
    result = []
    seen = set()
    for path in candidates:
        normalized = os.path.normpath(path)
        if normalized in seen:
            continue
        seen.add(normalized)
        try:
            if os.path.isfile(normalized):
                result.append(normalized)
        except OSError:
            continue
    return result


def find_reply(payload, conversation_id, wait_seconds, logger):
    """Poll transcripts until an eligible reply appears or the wait expires."""
    try:
        wait = float(wait_seconds)
    except (TypeError, ValueError):
        wait = 0.0
    if wait != wait or wait < 0:  # NaN or negative
        wait = 0.0
    deadline = time.monotonic() + wait
    while True:
        reply = ""
        try:
            for path in candidate_paths(payload, conversation_id):
                reply = extract_reply_from_file(path)
                if reply:
                    break
        except Exception as exc:
            logger.debug("antigravity: transcript scan failed: %s", exc)
            reply = ""
        if reply:
            return reply
        now = time.monotonic()
        if wait <= 0 or now >= deadline:
            return ""
        time.sleep(min(POLL_INTERVAL_SECONDS, max(0.0, deadline - now)))


def forward(config, raw_body, conversation_id, reply):
    """Write the reply to a temp file and invoke the collector as a subprocess."""
    fd, message_path = tempfile.mkstemp(prefix="sean-antigravity-", suffix=".txt")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(reply)
        command = [
            sys.executable,
            config.collector,
            "--platform",
            "generic",
            "--event",
            "Stop",
            "--session-id",
            conversation_id,
            "--message-file",
            message_path,
            "--base-url",
            config.base_url,
        ]
        if config.state_file:
            command.extend(["--state-file", config.state_file])
        run_collector(
            command, raw_body, config.child_env, config.logger, config.key, "antigravity"
        )
    finally:
        try:
            os.unlink(message_path)
        except OSError:
            pass
