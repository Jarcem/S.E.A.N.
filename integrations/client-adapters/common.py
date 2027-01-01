"""Shared helpers for the stdlib-only SEAN client adapter service.

The adapters run as small local HTTP servers. Native client hooks POST their
raw payloads to the adapter; the adapter filters/normalizes the payload and
then invokes the existing cross-platform collector (sean_turn_hook.py) as a
subprocess. Nothing in this package imports third-party code.
"""

import errno
import json
import logging
import os
import subprocess
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

LOGGER_NAME = "sean.client_adapters"

DEFAULT_BASE_URL = "http://127.0.0.1:8000"

# Body handling limits. Bodies larger than MAX_BODY_BYTES are skipped (but the
# remaining bytes are drained, up to MAX_DRAIN_BYTES, so clients still receive
# their HTTP 200 response instead of a connection reset).
MAX_BODY_BYTES = 1024 * 1024
MAX_DRAIN_BYTES = 8 * 1024 * 1024

COLLECTOR_TIMEOUT_SECONDS = 15
PARENT_POLL_SECONDS = 2.0
LOG_STDERR_LIMIT = 500

DEFAULT_LISTEN = {
    "antigravity": "127.0.0.1:18080",
    "muse": "127.0.0.1:18081",
}

HOOK_PATHS = {
    "antigravity": "/v1/hooks/antigravity/stop",
    "muse": "/v1/hooks/muse/stop",
}


class AdapterConfig(object):
    """Runtime configuration shared by the HTTP server and client handlers."""

    def __init__(
        self,
        client,
        collector,
        base_url,
        state_file=None,
        key="",
        child_env=None,
        transcript_wait=3.0,
        logger=None,
    ):
        self.client = client
        self.collector = collector
        self.base_url = base_url
        self.state_file = state_file or None
        self.key = key or ""
        self.child_env = child_env if child_env is not None else os.environ.copy()
        self.transcript_wait = transcript_wait
        self.logger = logger or logging.getLogger(LOGGER_NAME)

    @property
    def hook_path(self):
        return HOOK_PATHS[self.client]

    @property
    def collector_ok(self):
        try:
            return os.path.isfile(self.collector)
        except OSError:
            return False


def setup_logging():
    """Configure the package logger to write only to stderr."""
    logger = logging.getLogger(LOGGER_NAME)
    logger.setLevel(logging.INFO)
    logger.propagate = False
    if not logger.handlers:
        handler = logging.StreamHandler(sys.stderr)
        handler.setFormatter(
            logging.Formatter("%(asctime)s %(levelname)s %(message)s")
        )
        logger.addHandler(handler)
    return logger


def parse_listen(value):
    """Parse a HOST:PORT listen value. IPv6 literals are intentionally unsupported."""
    text = (value or "").strip()
    if not text or ":" not in text:
        raise ValueError("expected HOST:PORT")
    host, _, port_text = text.rpartition(":")
    host = host.strip() or "127.0.0.1"
    try:
        port = int(port_text.strip())
    except (TypeError, ValueError):
        raise ValueError("port must be an integer between 0 and 65535")
    if port < 0 or port > 65535:
        raise ValueError("port must be between 0 and 65535")
    return host, port


def load_agent_key(key_file, logger):
    """Resolve the agent key: non-empty environment first, then --key-file."""
    env_value = (os.environ.get("SEAN_AGENT_KEY") or "").strip()
    if env_value:
        return env_value, "environment"
    if key_file:
        try:
            with open(os.path.expanduser(key_file), "r", encoding="utf-8") as handle:
                value = handle.read().strip()
        except (OSError, UnicodeError) as exc:
            logger.warning("could not read --key-file: %s", exc)
            return "", "missing"
        if value:
            return value, "key-file"
        logger.warning("--key-file is empty")
    return "", "none"


def build_child_env(key):
    """Copy os.environ and ensure the resolved key is exported to the collector."""
    child_env = os.environ.copy()
    if key:
        child_env["SEAN_AGENT_KEY"] = key
    return child_env


def clean_str(value):
    """Coerce JSON scalar values to a stripped string (containers become empty)."""
    if value is None:
        return ""
    if isinstance(value, str):
        return value.strip()
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)):
        return str(value).strip()
    return ""


def first_present(payload, *keys):
    """Return the value of the first key present in payload (even if null)."""
    for key in keys:
        if key in payload:
            return payload[key]
    return None


def redact(text, key):
    """Remove the agent key from text that may be logged."""
    if isinstance(text, bytes):
        text = text.decode("utf-8", "replace")
    if text is None:
        return ""
    if not isinstance(text, str):
        text = str(text)
    if key:
        text = text.replace(key, "***")
    return text


def summarize_stderr(stderr, key):
    """Return a short, single-line, key-free stderr summary for logs."""
    text = " ".join(redact(stderr, key).split())
    if not text:
        return "(empty)"
    if len(text) > LOG_STDERR_LIMIT:
        return text[:LOG_STDERR_LIMIT] + "...(truncated)"
    return text


def run_collector(command, raw_body, child_env, logger, key, label):
    """Invoke the collector, log a key-free summary, and never raise."""
    started = time.monotonic()
    if isinstance(raw_body, str):
        raw_body = raw_body.encode("utf-8")
    try:
        completed = subprocess.run(
            command,
            input=raw_body,
            capture_output=True,
            timeout=COLLECTOR_TIMEOUT_SECONDS,
            env=child_env,
            shell=False,
        )
    except subprocess.TimeoutExpired as exc:
        logger.warning(
            "%s: collector timed out after %ss (stderr=%s)",
            label,
            COLLECTOR_TIMEOUT_SECONDS,
            summarize_stderr(exc.stderr, key),
        )
        return False
    except Exception as exc:
        logger.warning(
            "%s: collector invocation failed: %s",
            label,
            redact("%s: %s" % (type(exc).__name__, exc), key),
        )
        return False
    elapsed = time.monotonic() - started
    logger.info(
        "%s: collector exit=%s duration=%.2fs stderr=%s",
        label,
        completed.returncode,
        elapsed,
        summarize_stderr(completed.stderr, key),
    )
    return completed.returncode == 0


def process_exists(pid):
    """Return True if pid appears alive; only meaningful on POSIX."""
    if os.name != "posix" or pid is None or pid <= 0:
        return True
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    except OSError as exc:
        return getattr(exc, "errno", None) != errno.ESRCH
    return True


class AdapterApp(object):
    def __init__(self, config, hook_handler, logger=None):
        self.config = config
        self.hook_handler = hook_handler
        self.logger = logger or config.logger


class AdapterHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True

    def __init__(self, server_address, handler_class, app):
        self.app = app
        ThreadingHTTPServer.__init__(self, server_address, handler_class)


class AdapterRequestHandler(BaseHTTPRequestHandler):
    """Minimal router with fail-open hook endpoints."""

    protocol_version = "HTTP/1.1"
    server_version = "SEANClientAdapter/1.0"
    timeout = 30

    @property
    def app(self):
        return self.server.app

    def log_message(self, fmt, *args):
        # Route http.server request logs to stderr via logging at debug level.
        try:
            self.app.logger.debug("%s %s", self.address_string(), fmt % args)
        except Exception:
            pass

    def do_GET(self):
        self._dispatch("GET")

    def do_POST(self):
        self._dispatch("POST")

    def do_PUT(self):
        self._dispatch("PUT")

    def do_DELETE(self):
        self._dispatch("DELETE")

    def do_PATCH(self):
        self._dispatch("PATCH")

    def do_HEAD(self):
        self._dispatch("HEAD")

    def do_OPTIONS(self):
        self._dispatch("OPTIONS")

    def __getattr__(self, name):
        # Route any other HTTP method (TRACE, PROPFIND, ...) through the same
        # router so unknown paths return 404 and wrong methods return 405.
        if name.startswith("do_"):
            method = name[3:]

            def handler():
                self._dispatch(method)

            return handler
        raise AttributeError(name)

    def _dispatch(self, method):
        try:
            path = urlsplit(self.path).path
        except Exception:
            path = self.path.split("?", 1)[0]
        try:
            if path == "/healthz":
                if method == "GET":
                    self._handle_health()
                else:
                    self._mark_unread_body()
                    self._send_json(405, {"error": "method_not_allowed"}, [("Allow", "GET")])
                return
            if path == self.app.config.hook_path:
                if method == "POST":
                    self._handle_hook()
                else:
                    self._mark_unread_body()
                    self._send_json(405, {"error": "method_not_allowed"}, [("Allow", "POST")])
                return
            self._mark_unread_body()
            self._send_json(404, {"error": "not_found"})
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True
        except Exception:
            try:
                self.app.logger.exception("unhandled error serving %s %s", method, path)
            except Exception:
                pass
            self.close_connection = True
            try:
                if path == self.app.config.hook_path and method == "POST":
                    self._send_hook_success()
                else:
                    self._send_json(500, {"error": "internal_error"})
            except Exception:
                pass

    def _handle_health(self):
        config = self.app.config
        payload = {
            "ok": True,
            "client": config.client,
            "collector_ok": config.collector_ok,
            "key_configured": bool(config.key),
            "base_url": config.base_url,
        }
        self._send_json(200, payload)

    def _handle_hook(self):
        config = self.app.config
        raw_body = None
        too_large = False
        try:
            raw_body, too_large = self._read_body(MAX_BODY_BYTES)
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True
            return
        except Exception:
            config.logger.exception("%s: failed to read request body", config.client)
            raw_body = None
        if raw_body is not None and not too_large:
            try:
                self.app.hook_handler(config, raw_body)
            except Exception:
                config.logger.exception("%s: hook handler failed", config.client)
        else:
            config.logger.info(
                "%s: request body missing or exceeds %d bytes; skipping",
                config.client,
                MAX_BODY_BYTES,
            )
        try:
            self._send_hook_success()
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True

    def _read_body(self, limit):
        transfer = (self.headers.get("Transfer-Encoding") or "").lower()
        if "chunked" in transfer:
            return self._read_chunked_body(limit)
        raw_length = self.headers.get("Content-Length")
        if raw_length is None:
            return b"", False
        try:
            length = int(str(raw_length).strip())
        except (TypeError, ValueError):
            self.close_connection = True
            return b"", False
        if length <= 0:
            return b"", False
        if length <= limit:
            return self._read_exact(length), False
        self._drain(length)
        return b"", True

    def _read_exact(self, length):
        chunks = []
        remaining = length
        while remaining > 0:
            chunk = self.rfile.read(min(remaining, 65536))
            if not chunk:
                break
            chunks.append(chunk)
            remaining -= len(chunk)
        return b"".join(chunks)

    def _drain(self, length):
        remaining = length
        drained = 0
        while remaining > 0 and drained < MAX_DRAIN_BYTES:
            size = min(65536, remaining, MAX_DRAIN_BYTES - drained)
            chunk = self.rfile.read(size)
            if not chunk:
                break
            remaining -= len(chunk)
            drained += len(chunk)
        if remaining > 0:
            self.close_connection = True

    def _read_chunked_body(self, limit):
        chunks = []
        total = 0
        too_large = False
        drained = 0
        while True:
            line = self.rfile.readline(65536)
            if not line:
                self.close_connection = True
                break
            token = line.strip().split(b";", 1)[0].strip()
            try:
                size = int(token, 16)
            except ValueError:
                self.close_connection = True
                break
            if size == 0:
                for _ in range(64):
                    trailer = self.rfile.readline(65536)
                    if trailer in (b"\r\n", b"\n", b""):
                        break
                break
            remaining = size
            while remaining > 0:
                if drained >= MAX_DRAIN_BYTES:
                    self.close_connection = True
                    return b"", True
                chunk = self.rfile.read(min(65536, remaining))
                if not chunk:
                    self.close_connection = True
                    return b"", True
                remaining -= len(chunk)
                drained += len(chunk)
                if not too_large and total + len(chunk) <= limit:
                    chunks.append(chunk)
                    total += len(chunk)
                else:
                    too_large = True
            self.rfile.read(2)
        if too_large:
            return b"", True
        return b"".join(chunks), False

    def _mark_unread_body(self):
        transfer = (self.headers.get("Transfer-Encoding") or "").lower()
        length = (self.headers.get("Content-Length") or "").strip()
        if "chunked" in transfer or (length and length != "0"):
            self.close_connection = True

    def _send_hook_success(self):
        client = self.app.config.client
        if client == "antigravity":
            # Antigravity native Stop treats {} as "allow stop".
            self._send(200, b"{}", "application/json")
        else:
            # Muse accepts empty stdout.
            self._send(200, b"")

    def _send_json(self, status, payload, extra_headers=None):
        body = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        self._send(status, body, "application/json", extra_headers)

    def _send(self, status, body=b"", content_type=None, extra_headers=None):
        if isinstance(body, str):
            body = body.encode("utf-8")
        try:
            self.send_response(status)
            if content_type:
                self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            if self.close_connection:
                self.send_header("Connection", "close")
            for name, value in (extra_headers or []):
                self.send_header(name, value)
            self.end_headers()
            if self.command != "HEAD" and body:
                self.wfile.write(body)
                self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True


def create_server(host, port, config, hook_handler, logger=None):
    """Create (but do not start) the threaded adapter HTTP server."""
    logger = logger or config.logger
    config.logger = logger
    app = AdapterApp(config, hook_handler, logger)
    return AdapterHTTPServer((host, port), AdapterRequestHandler, app)
