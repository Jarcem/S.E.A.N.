#!/usr/bin/env python3
"""Tests for the cross-platform SEAN turn-end hook (stdlib only)."""

import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPT = os.path.join(ROOT, "sean_turn_hook.py")
LONG_ANSWER = (
    "The deployment checklist is approved for the 10:00 UTC staging window. "
    "The release owner reviewed the rollback plan and signed off on the verification steps. "
    "This synthetic answer is intentionally longer than the default minimum length of 120 characters "
    "so the turn-hook tests exercise the real submission path without special overrides."
)


class HookServer:
    def __init__(self):
        self.requests = []
        self.status = 202
        self.response = {"event_id": "turn_test", "status": "queued", "duplicate": False}
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length") or "0")
                raw = self.rfile.read(length)
                body = json.loads(raw.decode("utf-8"))
                outer.requests.append(
                    {
                        "path": self.path,
                        "authorization": self.headers.get("Authorization"),
                        "body": body,
                    }
                )
                payload = json.dumps(outer.response).encode("utf-8")
                self.send_response(outer.status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def log_message(self, *args):
                return

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    @property
    def base_url(self):
        return "http://127.0.0.1:%d" % self.httpd.server_address[1]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


class TurnHookTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.state = os.path.join(self.tmp.name, "state.json")
        self.server = HookServer()

    def tearDown(self):
        self.server.close()
        self.tmp.cleanup()

    def env(self, **extra):
        env = os.environ.copy()
        env.update(
            {
                "SEAN_AGENT_KEY": "test-agent-key",
                "SEAN_BASE_URL": self.server.base_url,
                "SEAN_TURN_HOOK_STATE": self.state,
                "SEAN_TURN_HOOK_MIN_CHARS": "20",
            }
        )
        env.update(extra)
        return env

    def run_hook(self, payload, *args, stdin=True, env=None, platform="claude-code", event=None):
        argv = [sys.executable, SCRIPT, "--platform", platform] + list(args)
        if event:
            argv += ["--event", event]
        input_text = json.dumps(payload) if stdin and payload is not None else None
        if payload is not None and not stdin:
            argv.append(json.dumps(payload))
        proc = subprocess.run(
            argv,
            input=input_text,
            text=True,
            capture_output=True,
            env=env or self.env(),
            timeout=20,
        )
        return proc

    def test_claude_stop_posts_and_omits_optional_scope(self):
        payload = {
            "session_id": "claude-sess-1",
            "transcript_path": "/tmp/does-not-exist.jsonl",
            "cwd": "/tmp/project",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout, "")
        self.assertEqual(len(self.server.requests), 1)
        req = self.server.requests[0]
        self.assertEqual(req["path"], "/api/events/turn-concluded")
        self.assertEqual(req["authorization"], "Bearer test-agent-key")
        self.assertEqual(req["body"]["session_id"], "claude-sess-1")
        self.assertEqual(req["body"]["turn_seq"], 1)
        self.assertEqual(req["body"]["content"], LONG_ANSWER.strip())
        self.assertNotIn("project_id", req["body"])
        self.assertNotIn("knowledge_domain", req["body"])

    def test_claude_transcript_fallback(self):
        transcript = os.path.join(self.tmp.name, "transcript.jsonl")
        with open(transcript, "w", encoding="utf-8") as handle:
            handle.write(json.dumps({"type": "user", "message": {"role": "user", "content": "old prompt"}}) + "\n")
            handle.write(
                json.dumps(
                    {
                        "type": "assistant",
                        "message": {
                            "role": "assistant",
                            "content": [{"type": "text", "text": LONG_ANSWER}],
                        },
                    }
                )
                + "\n"
            )
            handle.write(json.dumps({"type": "assistant", "isSidechain": True, "message": {"role": "assistant", "content": "subagent"}}) + "\n")
        payload = {
            "session_id": "claude-sess-transcript",
            "transcript_path": transcript,
            "cwd": self.tmp.name,
            "hook_event_name": "Stop",
            "stop_hook_active": False,
        }
        proc = self.run_hook(payload)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_claude_stop_hook_active_is_skipped(self):
        payload = {
            "session_id": "claude-active",
            "hook_event_name": "Stop",
            "stop_hook_active": True,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload)
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(self.server.requests, [])

    def test_codex_notify_argv_payload(self):
        payload = {
            "type": "agent-turn-complete",
            "thread-id": "codex-thread-1",
            "turn-id": "turn-abc",
            "input-messages": ["please ship it"],
            "last-assistant-message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, "--platform", "codex", stdin=False)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        body = self.server.requests[0]["body"]
        self.assertEqual(body["session_id"], "codex-thread-1")
        self.assertEqual(body["turn_seq"], 1)
        self.assertEqual(body["content"], LONG_ANSWER.strip())

    def test_turn_sequence_increments_and_duplicate_is_deduped(self):
        payload = {
            "session_id": "claude-seq",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        self.run_hook(payload)
        self.run_hook(payload)  # same fingerprint within dedupe window
        self.assertEqual(len(self.server.requests), 1)
        second = dict(payload)
        second["last_assistant_message"] = LONG_ANSWER + " One more sentence for a distinct second turn."
        self.run_hook(second)
        self.assertEqual(len(self.server.requests), 2)
        self.assertEqual([r["body"]["turn_seq"] for r in self.server.requests], [1, 2])

    def test_short_answer_is_skipped(self):
        payload = {
            "session_id": "claude-short",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": "done",
        }
        proc = self.run_hook(payload, env=self.env(SEAN_TURN_HOOK_MIN_CHARS="120"))
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(self.server.requests, [])

    def test_non_terminal_generic_event_is_skipped(self):
        payload = {
            "session_id": "cursor-sess",
            "hook_event_name": "PostToolUse",
            "assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, "--platform", "cursor")
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(self.server.requests, [])

    def test_dry_run_prints_without_posting_or_state(self):
        payload = {
            "session_id": "claude-dry",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, "--dry-run")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        out = json.loads(proc.stdout)
        self.assertEqual(out["body"]["session_id"], "claude-dry")
        self.assertEqual(out["body"]["turn_seq"], 1)
        self.assertEqual(self.server.requests, [])
        self.assertFalse(os.path.exists(self.state))

    def test_missing_key_fails_open_by_default_and_strict_errors(self):
        payload = {
            "session_id": "claude-nokey",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        env = self.env(SEAN_AGENT_KEY="")
        proc = self.run_hook(payload, env=env)
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(self.server.requests, [])
        proc = self.run_hook(payload, "--strict", env=env)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("SEAN_AGENT_KEY", proc.stderr)

    def test_http_failure_fails_open_and_does_not_advance_sequence(self):
        payload = {
            "session_id": "claude-fail",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        self.server.status = 500
        proc = self.run_hook(payload)
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(len(self.server.requests), 1)
        self.server.status = 202
        proc = self.run_hook(payload)
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(len(self.server.requests), 2)
        self.assertEqual(self.server.requests[1]["body"]["turn_seq"], 1)

    def write_transcript(self, name, lines):
        path = os.path.join(self.tmp.name, name)
        with open(path, "w", encoding="utf-8") as handle:
            for line in lines:
                handle.write(json.dumps(line) + "\n")
        return path

    def test_codex_native_stop_hook(self):
        payload = {
            "session_id": "codex-native-1",
            "turn_id": "turn-native-1",
            "transcript_path": None,
            "cwd": self.tmp.name,
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, platform="codex")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "codex-native-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_gemini_after_agent(self):
        payload = {
            "session_id": "gemini-1",
            "transcript_path": None,
            "cwd": self.tmp.name,
            "hook_event_name": "AfterAgent",
            "timestamp": "2026-12-30T00:00:00Z",
            "prompt": "ship it",
            "prompt_response": LONG_ANSWER,
            "stop_hook_active": False,
        }
        proc = self.run_hook(payload, platform="gemini-cli")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "gemini-1")

    def test_qwen_stop_uses_last_assistant_message(self):
        payload = {
            "session_id": "qwen-1",
            "prompt_id": "prompt-1",
            "last_assistant_message": LONG_ANSWER,
            "stop_hook_active": False,
            "hook_event_name": "Stop",
            "cwd": self.tmp.name,
        }
        proc = self.run_hook(payload, platform="qwen-code")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_copilot_agent_stop_reads_transcript(self):
        transcript = self.write_transcript(
            "copilot.jsonl",
            [
                {"type": "user", "message": {"role": "user", "content": "deploy"}},
                {"type": "assistant", "message": {"role": "assistant", "content": [{"type": "text", "text": LONG_ANSWER}]}},
            ],
        )
        payload = {
            "sessionId": "copilot-1",
            "timestamp": 1767139200000,
            "cwd": self.tmp.name,
            "transcriptPath": transcript,
            "stopReason": "end_turn",
            "stop_hook_active": False,
            "hook_event_name": "agentStop",
        }
        proc = self.run_hook(payload, platform="copilot-cli")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "copilot-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_trae_stop(self):
        payload = {
            "session_id": "trae-1",
            "cwd": self.tmp.name,
            "workspace_roots": [self.tmp.name],
            "hook_event_name": "Stop",
            "stop_hook_active": False,
            "loop_count": 0,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, platform="trae")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "trae-1")

    def test_workbuddy_stop_reads_transcript(self):
        transcript = self.write_transcript(
            "workbuddy.jsonl",
            [
                {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "deploy"}]},
                {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": LONG_ANSWER}]},
            ],
        )
        payload = {
            "session_id": "workbuddy-1",
            "transcript_path": transcript,
            "permission_mode": "default",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
        }
        proc = self.run_hook(payload, platform="workbuddy")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_codebuddy_stop_uses_generation_id(self):
        transcript = self.write_transcript(
            "codebuddy.jsonl",
            [
                {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": LONG_ANSWER}]},
            ],
        )
        payload = {
            "session_id": "codebuddy-1",
            "transcript_path": transcript,
            "generation_id": "gen-1",
            "hook_event_name": "Stop",
            "stop_hook_active": False,
        }
        proc = self.run_hook(payload, platform="codebuddy")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "codebuddy-1")

    def test_cursor_after_agent_response_then_stop(self):
        first = {
            "conversation_id": "cursor-1",
            "generation_id": "gen-1",
            "hook_event_name": "afterAgentResponse",
            "text": LONG_ANSWER,
            "cwd": self.tmp.name,
        }
        proc = self.run_hook(first, platform="cursor", event="afterAgentResponse")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.server.requests, [])
        stop = {
            "conversation_id": "cursor-1",
            "generation_id": "gen-1",
            "hook_event_name": "stop",
            "status": "completed",
            "loop_count": 0,
            "cwd": self.tmp.name,
        }
        proc = self.run_hook(stop, platform="cursor", event="stop")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "cursor-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())
        second = dict(first)
        second["generation_id"] = "gen-2"
        second["text"] = LONG_ANSWER + " A second distinct turn."
        self.run_hook(second, platform="cursor", event="afterAgentResponse")
        stop2 = dict(stop)
        stop2["generation_id"] = "gen-2"
        self.run_hook(stop2, platform="cursor", event="stop")
        self.assertEqual(len(self.server.requests), 2)
        self.assertEqual([r["body"]["turn_seq"] for r in self.server.requests], [1, 2])

    def test_cursor_aborted_stop_does_not_post(self):
        self.run_hook(
            {
                "conversation_id": "cursor-abort",
                "generation_id": "gen-a",
                "hook_event_name": "afterAgentResponse",
                "text": LONG_ANSWER,
            },
            platform="cursor",
            event="afterAgentResponse",
        )
        proc = self.run_hook(
            {
                "conversation_id": "cursor-abort",
                "generation_id": "gen-a",
                "hook_event_name": "stop",
                "status": "aborted",
            },
            platform="cursor",
            event="stop",
        )
        self.assertEqual(proc.returncode, 0)
        self.assertEqual(self.server.requests, [])

    def test_windsurf_post_cascade_response(self):
        payload = {
            "agent_action_name": "post_cascade_response",
            "trajectory_id": "windsurf-1",
            "execution_id": "exec-1",
            "timestamp": "2026-12-30T00:00:00Z",
            "tool_info": {"response": LONG_ANSWER},
        }
        proc = self.run_hook(payload, platform="windsurf")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "windsurf-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_windsurf_transcript_extracts_last_planner_response(self):
        transcript = self.write_transcript(
            "cascade.jsonl",
            [
                {"status": "done", "type": "user_input", "user_input": {"user_response": "create a file"}},
                {"status": "done", "type": "planner_response", "planner_response": {"response": "I will create it."}},
                {"status": "done", "type": "code_action", "code_action": {"path": "/tmp/x"}},
                {"status": "done", "type": "planner_response", "planner_response": {"response": LONG_ANSWER}},
            ],
        )
        payload = {
            "agent_action_name": "post_cascade_response_with_transcript",
            "trajectory_id": "windsurf-2",
            "execution_id": "exec-2",
            "tool_info": {"transcript_path": transcript},
        }
        proc = self.run_hook(payload, platform="windsurf")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_kiro_stop_without_text_fails_open(self):
        payload = {"hook_event_name": "Stop", "cwd": self.tmp.name, "session_id": "kiro-1"}
        proc = self.run_hook(payload, platform="kiro")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.server.requests, [])

    def test_cline_task_complete_reads_ui_messages_and_outputs_cancel_false(self):
        data_dir = os.path.join(self.tmp.name, "cline-data")
        task_dir = os.path.join(data_dir, "tasks", "task-1")
        os.makedirs(task_dir)
        with open(os.path.join(task_dir, "ui_messages.json"), "w", encoding="utf-8") as handle:
            json.dump(
                [
                    {"type": "say", "say": "text", "text": "working", "partial": False},
                    {"type": "say", "say": "completion_result", "text": LONG_ANSWER, "partial": False},
                ],
                handle,
            )
        payload = {
            "clineVersion": "3.36.0",
            "hookName": "TaskComplete",
            "timestamp": "2026-12-30T00:00:00Z",
            "taskId": "task-1",
            "workspaceRoots": [self.tmp.name],
            "taskComplete": {"taskMetadata": {"taskId": "task-1", "ulid": "ulid-1"}},
        }
        env = self.env(SEAN_TURN_HOOK_CLINE_DATA_DIR=data_dir)
        proc = self.run_hook(payload, platform="cline", env=env)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout.strip(), '{"cancel": false}')
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "task-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_grok_build_stop_and_skip_reasons(self):
        payload = {
            "hook_event_name": "Stop",
            "sessionId": "grok-1",
            "cwd": self.tmp.name,
            "reason": "end_turn",
            "lastAssistantMessage": LONG_ANSWER,
        }
        proc = self.run_hook(payload, platform="grok-build")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        closed = dict(payload)
        closed["sessionId"] = "grok-2"
        closed["reason"] = "channel_closed"
        self.run_hook(closed, platform="grok-build")
        self.assertEqual(len(self.server.requests), 1)
        sub = dict(payload)
        sub["sessionId"] = "grok-3"
        sub["subagentType"] = "explore"
        self.run_hook(sub, platform="grok-build")
        self.assertEqual(len(self.server.requests), 1)
        # Only subagentType marks a nested-agent stop; an unrelated agentId on a
        # main-session payload must not suppress capture.
        main_with_agent = dict(payload)
        main_with_agent["sessionId"] = "grok-4"
        main_with_agent["agentId"] = "agent-main-1"
        proc = self.run_hook(main_with_agent, platform="grok-build")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 2)

    def test_amp_agent_end_extracts_last_assistant_message(self):
        payload = {
            "type": "agent.end",
            "thread": {"id": "amp-thread-1"},
            "id": "msg-1",
            "status": "done",
            "messages": [
                {"role": "user", "content": "ship it"},
                {"role": "assistant", "stopReason": "tool_use", "content": [{"type": "text", "text": "intermediate"}]},
                {"role": "assistant", "stopReason": "end_turn", "content": [{"type": "text", "text": LONG_ANSWER}]},
            ],
        }
        proc = self.run_hook(payload, platform="amp")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "amp-thread-1")
        self.assertEqual(self.server.requests[0]["body"]["content"], LONG_ANSWER.strip())

    def test_opencode_plugin_normalized_payload(self):
        payload = {
            "type": "session.idle",
            "session_id": "opencode-1",
            "turn_id": "msg-1",
            "assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, platform="opencode")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "opencode-1")

    def test_continue_stop_captures_even_with_stop_hook_active(self):
        payload = {
            "session_id": "continue-1",
            "transcript_path": "",
            "cwd": self.tmp.name,
            "hook_event_name": "Stop",
            "stop_hook_active": True,
            "last_assistant_message": LONG_ANSWER,
        }
        proc = self.run_hook(payload, platform="continue")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)

    def test_generic_message_file_wrapper_for_aider(self):
        message_file = os.path.join(self.tmp.name, "answer.txt")
        with open(message_file, "w", encoding="utf-8") as handle:
            handle.write(LONG_ANSWER)
        proc = self.run_hook(
            None,
            "--session-id",
            "aider-wrapper-1",
            "--message-file",
            message_file,
            platform="aider",
            stdin=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(self.server.requests), 1)
        self.assertEqual(self.server.requests[0]["body"]["session_id"], "aider-wrapper-1")


if __name__ == "__main__":
    unittest.main()
