#!/usr/bin/env python3
"""End-to-end tests for the SEAN Agent adapters (stdlib only).

Each test starts the real run_adapter.py HTTP service on 127.0.0.1:0 and
invokes a temporary fake collector so argv / stdin / env / message-file content
can be inspected without a real SEAN server or real client.
"""

import http.client
import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from urllib.parse import urlsplit

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUN_ADAPTER = os.path.join(ROOT, "run_adapter.py")

ANTIGRAVITY_HOOK = "/v1/hooks/antigravity/stop"
MUSE_HOOK = "/v1/hooks/muse/stop"

_UNSET = object()

FAKE_COLLECTOR_LINES = [
    "#!/usr/bin/env python3",
    "# Fake SEAN collector for adapter tests: record argv/stdin/env/message then exit.",
    "import json",
    "import os",
    "import sys",
    "",
    "log_path = os.environ.get(\"FAKE_COLLECTOR_LOG\")",
    "record = {",
    "    \"argv\": sys.argv[1:],",
    "    \"stdin\": sys.stdin.buffer.read().decode(\"utf-8\", \"replace\"),",
    "    \"env\": dict(os.environ),",
    "}",
    "argv = sys.argv[1:]",
    "if \"--message-file\" in argv:",
    "    index = argv.index(\"--message-file\")",
    "    path = argv[index + 1] if index + 1 < len(argv) else \"\"",
    "    try:",
    "        with open(path, \"r\", encoding=\"utf-8\") as handle:",
    "            record[\"message_file_content\"] = handle.read()",
    "    except Exception as exc:",
    "        record[\"message_file_error\"] = \"%s: %s\" % (type(exc).__name__, exc)",
    "if log_path:",
    "    with open(log_path, \"a\", encoding=\"utf-8\") as handle:",
    "        print(json.dumps(record), file=handle)",
    "exit_code = int(os.environ.get(\"FAKE_COLLECTOR_EXIT\", \"0\") or \"0\")",
    "print(\"fake collector exit=%s\" % exit_code, file=sys.stderr)",
    "sys.exit(exit_code)",
]
FAKE_COLLECTOR_SOURCE = "\n".join(FAKE_COLLECTOR_LINES) + "\n"


def read_text(path):
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            return handle.read()
    except OSError:
        return ""


class Response(object):
    def __init__(self, status, headers, body):
        self.status = status
        self.headers = headers
        self.body = body

    def header(self, name):
        target = name.lower()
        for key, value in self.headers.items():
            if key.lower() == target:
                return value
        return None


class AdapterHandle(object):
    def __init__(self, client, proc, stdout_path, stderr_path, stdout_file, stderr_file):
        self.client = client
        self.proc = proc
        self.stdout_path = stdout_path
        self.stderr_path = stderr_path
        self.stdout_file = stdout_file
        self.stderr_file = stderr_file
        self.base_url = None

    def stderr_text(self):
        return read_text(self.stderr_path)

    def stdout_text(self):
        return read_text(self.stdout_path)

    def stop(self, timeout=8.0):
        if self.proc.poll() is None:
            try:
                self.proc.terminate()
            except OSError:
                pass
            try:
                self.proc.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                try:
                    self.proc.wait(timeout=5.0)
                except subprocess.TimeoutExpired:
                    pass
        for handle in (self.stdout_file, self.stderr_file):
            try:
                handle.close()
            except Exception:
                pass
        return self.proc.returncode


class AdapterTestCase(unittest.TestCase):
    maxDiff = None

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="sean-adapter-test-")
        self.addCleanup(self.tmp.cleanup)
        self.tmpdir = self.tmp.name
        self.fake_collector = os.path.join(self.tmpdir, "fake_collector.py")
        with open(self.fake_collector, "w", encoding="utf-8") as handle:
            handle.write(FAKE_COLLECTOR_SOURCE)
        self.collector_log = os.path.join(self.tmpdir, "collector.jsonl")
        self.base_url = "http://127.0.0.1:18000"
        self._adapter_counter = 0
        self.handles = []

    # ------------------------------------------------------------------ helpers

    def _terminate_process(self, proc):
        if proc.poll() is None:
            try:
                proc.terminate()
            except OSError:
                pass
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    pass

    def write_text(self, path, text):
        directory = os.path.dirname(path)
        if directory:
            os.makedirs(directory, exist_ok=True)
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(text)
        return path

    def write_transcript(self, entries, path):
        lines = []
        for entry in entries:
            if isinstance(entry, str):
                lines.append(entry)
            else:
                lines.append(json.dumps(entry))
        text = "\n".join(lines)
        if text:
            text += "\n"
        return self.write_text(path, text)

    def request(self, base_url, method, path, body=None, headers=None, timeout=30.0):
        parts = urlsplit(base_url)
        conn = http.client.HTTPConnection(parts.hostname, parts.port, timeout=timeout)
        try:
            conn.request(method, path, body=body, headers=headers or {})
            response = conn.getresponse()
            data = response.read()
            return Response(response.status, dict(response.getheaders()), data)
        finally:
            conn.close()

    def post_json(self, handle, path, payload=None, raw=None):
        if raw is None:
            raw = json.dumps(payload).encode("utf-8")
        return self.request(
            handle.base_url,
            "POST",
            path,
            body=raw,
            headers={"Content-Type": "application/json"},
        )

    def health(self, handle):
        response = self.request(handle.base_url, "GET", "/healthz")
        self.assertEqual(response.status, 200)
        self.assertEqual(response.header("Content-Type"), "application/json")
        return json.loads(response.body.decode("utf-8"))

    def _wait_ready(self, handle):
        deadline = time.monotonic() + 15.0
        while time.monotonic() < deadline:
            if handle.proc.poll() is not None:
                self.fail(
                    "adapter %s exited before ready (code %s): %s"
                    % (handle.client, handle.proc.returncode, handle.stderr_text())
                )
            match = re.search(r"listening on (http://\S+)", handle.stderr_text())
            if match:
                handle.base_url = match.group(1)
                try:
                    response = self.request(handle.base_url, "GET", "/healthz", timeout=1.0)
                except OSError:
                    response = None
                if response is not None and response.status == 200:
                    return handle
            time.sleep(0.05)
        self.fail("adapter %s did not become ready: %s" % (handle.client, handle.stderr_text()))

    def start_adapter(
        self,
        client,
        key_env=_UNSET,
        key_file=None,
        env_extra=None,
        base_url=None,
        state_file=None,
        transcript_wait=None,
        parent_pid=None,
        collector=None,
        extra_args=None,
        wait_ready=True,
    ):
        env = os.environ.copy()
        for name in ("SEAN_AGENT_KEY", "SEAN_BASE_URL", "FAKE_COLLECTOR_EXIT", "SEAN_TURN_HOOK_STATE"):
            env.pop(name, None)
        if key_env is not _UNSET and key_env is not None:
            env["SEAN_AGENT_KEY"] = key_env
        if env_extra:
            env.update(env_extra)
        env["FAKE_COLLECTOR_LOG"] = self.collector_log
        self._adapter_counter += 1
        suffix = "%s-%d" % (client, self._adapter_counter)
        stdout_path = os.path.join(self.tmpdir, "adapter-%s.out" % suffix)
        stderr_path = os.path.join(self.tmpdir, "adapter-%s.err" % suffix)
        command = [
            sys.executable,
            RUN_ADAPTER,
            "--client",
            client,
            "--listen",
            "127.0.0.1:0",
            "--collector",
            collector or self.fake_collector,
        ]
        if base_url is not None:
            command.extend(["--base-url", base_url])
        if state_file:
            command.extend(["--state-file", state_file])
        if key_file:
            command.extend(["--key-file", key_file])
        if transcript_wait is not None:
            command.extend(["--transcript-wait", str(transcript_wait)])
        if parent_pid is not None:
            command.extend(["--parent-pid", str(parent_pid)])
        if extra_args:
            command.extend(list(extra_args))
        stdout_file = open(stdout_path, "wb")
        stderr_file = open(stderr_path, "wb")
        proc = subprocess.Popen(
            command,
            stdin=subprocess.DEVNULL,
            stdout=stdout_file,
            stderr=stderr_file,
            env=env,
            cwd=self.tmpdir,
        )
        handle = AdapterHandle(client, proc, stdout_path, stderr_path, stdout_file, stderr_file)
        self.handles.append(handle)
        self.addCleanup(handle.stop)
        if wait_ready:
            self._wait_ready(handle)
        return handle

    def collector_records(self):
        records = []
        for line in read_text(self.collector_log).splitlines():
            if not line.strip():
                continue
            records.append(json.loads(line))
        return records

    def clear_collector_records(self):
        try:
            os.remove(self.collector_log)
        except OSError:
            pass

    def assert_antigravity_response(self, response):
        self.assertEqual(response.status, 200)
        self.assertEqual(response.header("Content-Type"), "application/json")
        self.assertEqual(response.body, b"{}")

    def assert_muse_response(self, response):
        self.assertEqual(response.status, 200)
        self.assertEqual(response.body, b"")
        self.assertEqual(response.header("Content-Length"), "0")

    def assert_no_collector_calls(self):
        self.assertEqual(self.collector_records(), [])

    def antigravity_payload(self, transcript_path, **overrides):
        payload = {
            "hookEventName": "Stop",
            "conversationId": "conv-1",
            "rootConversationId": "conv-1",
            "transcriptPath": transcript_path,
            "cwd": self.tmpdir,
            "executionNum": 0,
            "fullyIdle": True,
            "continuationActive": False,
            "terminationReason": "NO_TOOL_CALL",
            "error": "",
        }
        payload.update(overrides)
        return payload

    # ------------------------------------------------------------- antigravity

    def test_antigravity_forwards_final_reply(self):
        transcript = os.path.join(self.tmpdir, "transcripts", "transcript.jsonl")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 1, "content": "Please do the task."},
                {
                    "type": "PLANNER_RESPONSE",
                    "step_index": 2,
                    "status": "DONE",
                    "content": [{"type": "thinking", "thinking": "hidden reasoning"}],
                    "tool_calls": [{"name": "read_file"}],
                },
                {
                    "type": "PLANNER_RESPONSE",
                    "step_index": 3,
                    "status": "DONE",
                    "content": [],
                    "tool_calls": [{"name": "write_file"}],
                },
                "this line is not valid json",
                {
                    "type": "PLANNER_RESPONSE",
                    "step_index": 4,
                    "status": "DONE",
                    "content": [
                        {"type": "thinking", "thinking": "more hidden reasoning"},
                        {"type": "text", "text": "Final Antigravity reply."},
                    ],
                },
                {"type": "PLANNER_RESPONSE", "step_index": 5, "status": "RUNNING", "content": "incomplete"},
            ],
            transcript,
        )
        secret = "test-secret-key"
        state_file = os.path.join(self.tmpdir, "state.json")
        handle = self.start_adapter(
            "antigravity",
            key_env=secret,
            state_file=state_file,
            transcript_wait=0,
            base_url=self.base_url,
        )
        health = self.health(handle)
        self.assertEqual(
            health,
            {
                "ok": True,
                "client": "antigravity",
                "collector_ok": True,
                "key_configured": True,
                "base_url": self.base_url,
            },
        )
        self.assertNotIn(secret, json.dumps(health))
        raw = json.dumps(self.antigravity_payload(transcript)).encode("utf-8")
        response = self.post_json(handle, ANTIGRAVITY_HOOK, raw=raw)
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        record = records[0]
        argv = record["argv"]
        self.assertEqual(argv[0:6], ["--platform", "generic", "--event", "Stop", "--session-id", "conv-1"])
        self.assertEqual(argv[6], "--message-file")
        self.assertTrue(os.path.basename(argv[7]).startswith("sean-antigravity-"))
        self.assertEqual(argv[8:12], ["--base-url", self.base_url, "--state-file", state_file])
        self.assertEqual(record.get("message_file_content"), "Final Antigravity reply.")
        self.assertEqual(record["stdin"], raw.decode("utf-8"))
        self.assertEqual(record["env"].get("SEAN_AGENT_KEY"), secret)
        self.assertNotIn(secret, " ".join(argv))
        self.assertNotIn("--api-key", argv)
        self.assertFalse(os.path.exists(argv[7]))
        handle.stop()
        self.assertEqual(handle.stdout_text(), "")
        self.assertNotIn(secret, handle.stderr_text())

    def test_antigravity_transcript_full_fallback_relative_to_cwd(self):
        logs_dir = os.path.join(self.tmpdir, "logs")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Full transcript fallback reply."},
            ],
            os.path.join(logs_dir, "transcript_full.jsonl"),
        )
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Plain transcript reply."},
            ],
            os.path.join(logs_dir, "transcript.jsonl"),
        )
        handle = self.start_adapter(
            "antigravity",
            key_env="fallback-key",
            transcript_wait=0,
            base_url=self.base_url,
        )
        payload = self.antigravity_payload("logs/custom.jsonl")
        payload["cwd"] = self.tmpdir
        response = self.post_json(handle, ANTIGRAVITY_HOOK, payload)
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0].get("message_file_content"), "Full transcript fallback reply.")
        self.assertNotIn("--state-file", records[0]["argv"])

    def test_antigravity_home_transcript_fallback(self):
        home = os.path.join(self.tmpdir, "home")
        transcript = os.path.join(
            home,
            ".gemini",
            "antigravity",
            "brain",
            "conv-home",
            ".system_generated",
            "logs",
            "transcript_full.jsonl",
        )
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Home fallback reply."},
            ],
            transcript,
        )
        handle = self.start_adapter(
            "antigravity",
            key_env="home-key",
            transcript_wait=0,
            env_extra={"HOME": home},
            base_url=self.base_url,
        )
        payload = self.antigravity_payload("")
        payload["conversationId"] = "conv-home"
        payload["rootConversationId"] = "conv-home"
        payload.pop("transcriptPath")
        response = self.post_json(handle, ANTIGRAVITY_HOOK, payload)
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0].get("message_file_content"), "Home fallback reply.")

    def test_antigravity_polls_for_delayed_transcript(self):
        transcript = os.path.join(self.tmpdir, "delayed", "transcript_full.jsonl")
        handle = self.start_adapter(
            "antigravity",
            key_env="delay-key",
            transcript_wait=2.5,
            base_url=self.base_url,
        )
        payload = self.antigravity_payload(transcript)
        raw = json.dumps(payload).encode("utf-8")

        def write_later():
            time.sleep(0.35)
            self.write_transcript(
                [
                    {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                    {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Delayed transcript reply."},
                ],
                transcript,
            )

        writer = threading.Thread(target=write_later, daemon=True)
        writer.start()
        try:
            response = self.post_json(handle, ANTIGRAVITY_HOOK, raw=raw)
        finally:
            writer.join(timeout=5.0)
        self.assertFalse(writer.is_alive())
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0].get("message_file_content"), "Delayed transcript reply.")

    def test_antigravity_no_reply_and_malformed_requests_are_skipped(self):
        empty = self.write_text(os.path.join(self.tmpdir, "empty.jsonl"), "")
        thinking_only = self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {
                    "type": "PLANNER_RESPONSE",
                    "step_index": 1,
                    "status": "DONE",
                    "content": [{"type": "thinking", "thinking": "thinking only"}],
                },
                {
                    "type": "PLANNER_RESPONSE",
                    "step_index": 2,
                    "status": "DONE",
                    "content": [],
                    "tool_calls": [{"name": "some_tool"}],
                },
            ],
            os.path.join(self.tmpdir, "thinking.jsonl"),
        )
        missing = os.path.join(self.tmpdir, "missing.jsonl")
        handle = self.start_adapter(
            "antigravity",
            key_env="skip-key",
            transcript_wait=0,
            base_url=self.base_url,
        )
        for index, path in enumerate((empty, thinking_only, missing)):
            with self.subTest("no-reply-%d" % index):
                response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(path))
                self.assert_antigravity_response(response)
                self.assert_no_collector_calls()
        raw_bodies = [b"{not json", b"[]", b"null", b"", b"\xff\xfe"]
        for index, raw in enumerate(raw_bodies):
            with self.subTest("bad-body-%d" % index):
                response = self.post_json(handle, ANTIGRAVITY_HOOK, raw=raw)
                self.assert_antigravity_response(response)
                self.assert_no_collector_calls()

    def test_antigravity_filters_skip_forwarding(self):
        transcript = os.path.join(self.tmpdir, "filter.jsonl")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Filtered control reply."},
            ],
            transcript,
        )
        handle = self.start_adapter(
            "antigravity",
            key_env="filter-key",
            transcript_wait=0,
            base_url=self.base_url,
        )
        filtered = [
            ("error", {"error": "boom"}),
            ("error-object", {"error": {"message": "boom"}}),
            ("canceled", {"terminationReason": "USER_CANCELED"}),
            ("error-reason", {"terminationReason": "ERROR"}),
            ("token-budget", {"terminationReason": "MAX_TOKEN_BUDGET_EXCEEDED"}),
            ("max-invocations", {"terminationReason": "MAX_INVOCATIONS"}),
            ("not-idle", {"fullyIdle": False}),
            ("continuation", {"continuationActive": True}),
            ("execution-num", {"executionNum": 1}),
            ("execution-num-string", {"executionNum": "2"}),
            ("subagent-root", {"rootConversationId": "conv-root-other"}),
            ("empty-conversation", {"conversationId": ""}),
            ("lowercase-stop", {"hookEventName": "stop"}),
            ("other-event", {"hookEventName": "SessionEnd"}),
        ]
        for name, patch in filtered:
            with self.subTest(name):
                response = self.post_json(
                    handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript, **patch)
                )
                self.assert_antigravity_response(response)
                self.assert_no_collector_calls()
        missing_conversation = self.antigravity_payload(transcript)
        missing_conversation.pop("conversationId")
        response = self.post_json(handle, ANTIGRAVITY_HOOK, missing_conversation)
        self.assert_antigravity_response(response)
        self.assert_no_collector_calls()
        missing_event = self.antigravity_payload(transcript)
        missing_event.pop("hookEventName")
        response = self.post_json(handle, ANTIGRAVITY_HOOK, missing_event)
        self.assert_antigravity_response(response)
        self.assert_no_collector_calls()
        control = self.antigravity_payload(
            transcript,
            error="   ",
            terminationReason="",
            rootConversationId="",
            fullyIdle=None,
            continuationActive=None,
            executionNum="0",
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, control)
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0].get("message_file_content"), "Filtered control reply.")
        snake_event = self.antigravity_payload(transcript)
        snake_event.pop("hookEventName")
        snake_event["hook_event_name"] = "Stop"
        response = self.post_json(handle, ANTIGRAVITY_HOOK, snake_event)
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 2)
        self.assertEqual(records[1].get("message_file_content"), "Filtered control reply.")

    def test_antigravity_old_round_and_step_index_selection(self):
        transcript = os.path.join(self.tmpdir, "rounds.jsonl")
        handle = self.start_adapter(
            "antigravity",
            key_env="round-key",
            transcript_wait=0,
            base_url=self.base_url,
        )
        old_entries = [
            {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Old round reply."},
            {"type": "PLANNER_RESPONSE", "step_index": 2, "status": "DONE", "content": "Reply at the user step."},
            {"type": "USER_INPUT", "step_index": 2, "content": "new question"},
        ]
        self.write_transcript(old_entries, transcript)
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        self.assert_no_collector_calls()
        self.write_transcript(
            old_entries
            + [{"type": "PLANNER_RESPONSE", "step_index": 3, "status": "DONE", "content": "New round reply."}],
            transcript,
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0].get("message_file_content"), "New round reply.")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "content": "q"},
                {"type": "PLANNER_RESPONSE", "status": "DONE", "content": "Step-less first."},
                {"type": "PLANNER_RESPONSE", "status": "DONE", "content": "Step-less last."},
            ],
            transcript,
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 2)
        self.assertEqual(records[1].get("message_file_content"), "Step-less last.")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 1, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 5, "status": "DONE", "content": "Max step reply."},
                {"type": "PLANNER_RESPONSE", "step_index": 4, "status": "DONE", "content": "Smaller step reply."},
            ],
            transcript,
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 3)
        self.assertEqual(records[2].get("message_file_content"), "Max step reply.")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "content": "Missing status reply."},
            ],
            transcript,
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 4)
        self.assertEqual(records[3].get("message_file_content"), "Missing status reply.")

    def test_antigravity_health_routes_and_body_limit(self):
        transcript = os.path.join(self.tmpdir, "limit.jsonl")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Limit reply."},
            ],
            transcript,
        )
        handle = self.start_adapter(
            "antigravity",
            key_env=None,
            transcript_wait=0,
            env_extra={"SEAN_BASE_URL": "http://127.0.0.1:19999"},
        )
        health = self.health(handle)
        self.assertEqual(
            health,
            {
                "ok": True,
                "client": "antigravity",
                "collector_ok": True,
                "key_configured": False,
                "base_url": "http://127.0.0.1:19999",
            },
        )
        cases = [
            ("POST", "/healthz", 405),
            ("GET", ANTIGRAVITY_HOOK, 405),
            ("PUT", ANTIGRAVITY_HOOK, 405),
            ("PATCH", ANTIGRAVITY_HOOK, 405),
            ("DELETE", "/healthz", 405),
            ("TRACE", "/healthz", 405),
            ("POST", MUSE_HOOK, 404),
            ("PROPFIND", MUSE_HOOK, 404),
            ("GET", "/unknown", 404),
        ]
        for method, path, expected in cases:
            with self.subTest("%s %s" % (method, path)):
                response = self.request(handle.base_url, method, path)
                self.assertEqual(response.status, expected)
        payload = self.antigravity_payload(transcript)
        payload["pad"] = "x" * (1024 * 1024 + 100)
        raw = json.dumps(payload).encode("utf-8")
        self.assertGreater(len(raw), 1024 * 1024)
        response = self.request(
            handle.base_url,
            "POST",
            ANTIGRAVITY_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_antigravity_response(response)
        self.assert_no_collector_calls()

    def test_key_file_and_env_precedence(self):
        key_file = self.write_text(os.path.join(self.tmpdir, "agent.key"), "  file-secret-key  \n")
        transcript = os.path.join(self.tmpdir, "key.jsonl")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Key reply."},
            ],
            transcript,
        )
        ag = self.start_adapter(
            "antigravity",
            key_env="",
            key_file=key_file,
            transcript_wait=0,
            base_url=self.base_url,
        )
        health = self.health(ag)
        self.assertTrue(health["key_configured"])
        self.assertNotIn("file-secret-key", json.dumps(health))
        response = self.post_json(ag, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0]["env"].get("SEAN_AGENT_KEY"), "file-secret-key")
        self.assertNotIn("file-secret-key", " ".join(records[0]["argv"]))
        ag.stop()
        self.assertNotIn("file-secret-key", ag.stderr_text())
        self.assertEqual(ag.stdout_text(), "")
        muse = self.start_adapter(
            "muse",
            key_env="env-secret-key",
            key_file=key_file,
            base_url=self.base_url,
        )
        raw = json.dumps({"hook_event_name": "Stop", "session_id": "muse-1"}).encode("utf-8")
        response = self.request(
            muse.base_url,
            "POST",
            MUSE_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_muse_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 2)
        self.assertEqual(records[1]["env"].get("SEAN_AGENT_KEY"), "env-secret-key")
        self.assertNotIn("env-secret-key", " ".join(records[1]["argv"]))
        muse.stop()
        self.assertNotIn("env-secret-key", muse.stderr_text())
        self.assertEqual(muse.stdout_text(), "")

    def test_antigravity_collector_failure_still_returns_empty_object(self):
        transcript = os.path.join(self.tmpdir, "failure.jsonl")
        self.write_transcript(
            [
                {"type": "USER_INPUT", "step_index": 0, "content": "q"},
                {"type": "PLANNER_RESPONSE", "step_index": 1, "status": "DONE", "content": "Failure reply."},
            ],
            transcript,
        )
        handle = self.start_adapter(
            "antigravity",
            key_env="fail-key",
            transcript_wait=0,
            env_extra={"FAKE_COLLECTOR_EXIT": "1"},
            base_url=self.base_url,
        )
        response = self.post_json(handle, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        handle.stop()
        self.assertIn("exit=1", handle.stderr_text())
        self.assertNotIn("fail-key", handle.stderr_text())
        missing_collector = os.path.join(self.tmpdir, "no-such-collector.py")
        broken = self.start_adapter(
            "antigravity",
            key_env="fail-key",
            transcript_wait=0,
            collector=missing_collector,
            base_url=self.base_url,
        )
        health = self.health(broken)
        self.assertFalse(health["collector_ok"])
        response = self.post_json(broken, ANTIGRAVITY_HOOK, self.antigravity_payload(transcript))
        self.assert_antigravity_response(response)
        broken.stop()
        self.assertIn("collector exit=", broken.stderr_text())
        self.assertIn("no-such-collector.py", broken.stderr_text())
        self.assertEqual(len(self.collector_records()), 1)

    @unittest.skipUnless(os.name == "posix", "parent watchdog uses POSIX process checks")
    def test_parent_watchdog_exits_zero_when_parent_gone(self):
        parent = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(self._terminate_process, parent)
        handle = self.start_adapter(
            "antigravity",
            key_env="watch-key",
            transcript_wait=0,
            parent_pid=parent.pid,
            base_url=self.base_url,
        )
        health = self.health(handle)
        self.assertEqual(health["client"], "antigravity")
        parent.terminate()
        parent.wait(timeout=5)
        try:
            returncode = handle.proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            self.fail("adapter did not exit after parent died: %s" % handle.stderr_text())
        self.assertEqual(returncode, 0)
        self.assertIn("parent process", handle.stderr_text())

    @unittest.skipUnless(os.name == "posix", "SIGTERM handling is POSIX-specific")
    def test_sigterm_exits_gracefully(self):
        handle = self.start_adapter(
            "antigravity",
            key_env="term-key",
            transcript_wait=0,
            base_url=self.base_url,
        )
        handle.proc.terminate()
        try:
            returncode = handle.proc.wait(timeout=8)
        except subprocess.TimeoutExpired:
            self.fail("adapter did not exit after SIGTERM: %s" % handle.stderr_text())
        self.assertEqual(returncode, 0)
        self.assertIn("shutting down (signal", handle.stderr_text())

    # -------------------------------------------------------------------- muse

    def test_muse_forwards_raw_stop_payload(self):
        secret = "muse-secret-key"
        state_file = os.path.join(self.tmpdir, "muse-state.json")
        handle = self.start_adapter(
            "muse",
            key_env=secret,
            state_file=state_file,
            base_url=self.base_url,
        )
        health = self.health(handle)
        self.assertEqual(
            health,
            {
                "ok": True,
                "client": "muse",
                "collector_ok": True,
                "key_configured": True,
                "base_url": self.base_url,
            },
        )
        self.assertNotIn(secret, json.dumps(health))
        payload = {
            "hook_event_name": "Stop",
            "session_id": "muse-session-1",
            "stop_hook_active": False,
            "last_assistant_message": "你好，Muse",
            "cwd": self.tmpdir,
        }
        raw = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        response = self.request(
            handle.base_url,
            "POST",
            MUSE_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_muse_response(response)
        self.assertIsNone(response.header("Content-Type"))
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        record = records[0]
        self.assertEqual(
            record["argv"],
            ["--platform", "claude-code", "--base-url", self.base_url, "--state-file", state_file],
        )
        self.assertEqual(record["stdin"], raw.decode("utf-8"))
        self.assertEqual(record["env"].get("SEAN_AGENT_KEY"), secret)
        self.assertNotIn(secret, " ".join(record["argv"]))
        self.assertNotIn("--api-key", record["argv"])
        handle.stop()
        self.assertEqual(handle.stdout_text(), "")
        self.assertNotIn(secret, handle.stderr_text())

    def test_muse_event_name_variants(self):
        handle = self.start_adapter("muse", key_env="muse-key", base_url=self.base_url)
        for key in ("hook_event_name", "hookEventName", "event", "type"):
            with self.subTest(key):
                self.clear_collector_records()
                raw = json.dumps({key: "Stop", "session_id": "s-" + key}).encode("utf-8")
                response = self.request(
                    handle.base_url,
                    "POST",
                    MUSE_HOOK,
                    body=raw,
                    headers={"Content-Type": "application/json"},
                )
                self.assert_muse_response(response)
                records = self.collector_records()
                self.assertEqual(len(records), 1)
                self.assertEqual(records[0]["stdin"], raw.decode("utf-8"))
                self.assertEqual(
                    records[0]["argv"],
                    ["--platform", "claude-code", "--base-url", self.base_url],
                )

    def test_muse_skips_non_stop_and_malformed_payloads(self):
        handle = self.start_adapter("muse", key_env="muse-key", base_url=self.base_url)
        payloads = [
            {"hook_event_name": "SessionEnd", "session_id": "m"},
            {"hook_event_name": "StopFailure", "session_id": "m"},
            {"hook_event_name": "SubagentStop", "session_id": "m"},
            {"hook_event_name": "stop", "session_id": "m"},
            {"session_id": "m"},
            {"event": "SessionEnd"},
        ]
        for index, payload in enumerate(payloads):
            with self.subTest("event-%d" % index):
                response = self.post_json(handle, MUSE_HOOK, payload)
                self.assert_muse_response(response)
                self.assert_no_collector_calls()
        raw_bodies = [b"{not json", b"[]", b"null", b"", b"\xff\xfe"]
        for index, raw in enumerate(raw_bodies):
            with self.subTest("body-%d" % index):
                response = self.post_json(handle, MUSE_HOOK, raw=raw)
                self.assert_muse_response(response)
                self.assert_no_collector_calls()

    def test_muse_stop_hook_active_is_left_to_collector(self):
        handle = self.start_adapter("muse", key_env="muse-key", base_url=self.base_url)
        raw = json.dumps(
            {"hook_event_name": "Stop", "stop_hook_active": True, "session_id": "muse-active"}
        ).encode("utf-8")
        response = self.request(
            handle.base_url,
            "POST",
            MUSE_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_muse_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0]["stdin"], raw.decode("utf-8"))

    def test_muse_health_routes_and_body_limit(self):
        handle = self.start_adapter("muse", key_env="muse-health-key", base_url=self.base_url)
        health = self.health(handle)
        self.assertEqual(
            health,
            {
                "ok": True,
                "client": "muse",
                "collector_ok": True,
                "key_configured": True,
                "base_url": self.base_url,
            },
        )
        self.assertNotIn("muse-health-key", json.dumps(health))
        cases = [
            ("POST", "/healthz", 405),
            ("GET", MUSE_HOOK, 405),
            ("PUT", MUSE_HOOK, 405),
            ("POST", ANTIGRAVITY_HOOK, 404),
            ("GET", "/unknown", 404),
            ("DELETE", "/healthz", 405),
            ("TRACE", MUSE_HOOK, 405),
        ]
        for method, path, expected in cases:
            with self.subTest("%s %s" % (method, path)):
                response = self.request(handle.base_url, method, path)
                self.assertEqual(response.status, expected)
        payload = {
            "hook_event_name": "Stop",
            "session_id": "muse-big",
            "pad": "x" * (1024 * 1024 + 100),
        }
        raw = json.dumps(payload).encode("utf-8")
        self.assertGreater(len(raw), 1024 * 1024)
        response = self.request(
            handle.base_url,
            "POST",
            MUSE_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_muse_response(response)
        self.assert_no_collector_calls()

    def test_muse_collector_failure_still_returns_empty_body(self):
        handle = self.start_adapter(
            "muse",
            key_env="muse-key",
            env_extra={"FAKE_COLLECTOR_EXIT": "1"},
            base_url=self.base_url,
        )
        raw = json.dumps({"hook_event_name": "Stop", "session_id": "muse-fail"}).encode("utf-8")
        response = self.request(
            handle.base_url,
            "POST",
            MUSE_HOOK,
            body=raw,
            headers={"Content-Type": "application/json"},
        )
        self.assert_muse_response(response)
        records = self.collector_records()
        self.assertEqual(len(records), 1)
        handle.stop()
        self.assertIn("exit=1", handle.stderr_text())
        self.assertEqual(handle.stdout_text(), "")


if __name__ == "__main__":
    unittest.main()
