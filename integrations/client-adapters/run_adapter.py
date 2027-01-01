#!/usr/bin/env python3
"""Local HTTP hook adapters for Antigravity and Muse Code (stdlib only, Python 3.8+).

Usage:
    python3 run_adapter.py --client antigravity --listen 127.0.0.1:18080 \
        --collector /ABS/PATH/sean_turn_hook.py --base-url http://127.0.0.1:8000

Native hooks curl their raw JSON into the adapter; the adapter filters and
normalizes it, then invokes the existing collector as a subprocess. Logs go to
stderr only.
"""

import argparse
import math
import os
import signal
import sys
import threading

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
if SCRIPT_DIR not in sys.path:
    sys.path.insert(0, SCRIPT_DIR)

from common import (
    DEFAULT_BASE_URL,
    DEFAULT_LISTEN,
    PARENT_POLL_SECONDS,
    AdapterConfig,
    build_child_env,
    create_server,
    load_agent_key,
    parse_listen,
    process_exists,
    setup_logging,
)
import antigravity
import muse

DEFAULT_COLLECTOR = os.path.normpath(
    os.path.join(SCRIPT_DIR, "..", "agent-turn-hook", "sean_turn_hook.py")
)
CLIENT_MODULES = {"antigravity": antigravity, "muse": muse}


def build_parser():
    parser = argparse.ArgumentParser(
        description="Local SEAN HTTP adapter for native Antigravity / Muse Code Stop hooks."
    )
    parser.add_argument("--client", required=True, choices=("antigravity", "muse"))
    parser.add_argument(
        "--listen",
        default=None,
        help=(
            "HOST:PORT (default: antigravity 127.0.0.1:18080, "
            "muse 127.0.0.1:18081; PORT 0 selects a free port)"
        ),
    )
    parser.add_argument(
        "--collector",
        default=DEFAULT_COLLECTOR,
        help="path to the existing sean_turn_hook.py collector",
    )
    parser.add_argument(
        "--base-url",
        default=os.environ.get("SEAN_BASE_URL") or DEFAULT_BASE_URL,
        help="SEAN base URL (default: SEAN_BASE_URL or http://127.0.0.1:8000)",
    )
    parser.add_argument("--state-file", default=None, help="optional collector state file")
    parser.add_argument(
        "--key-file",
        default=None,
        help="file containing SEAN_AGENT_KEY (used when the env var is empty)",
    )
    parser.add_argument(
        "--parent-pid",
        type=int,
        default=None,
        help="optional parent PID; exit 0 when that process is gone",
    )
    parser.add_argument(
        "--transcript-wait",
        type=float,
        default=3.0,
        help="seconds to wait for an Antigravity transcript (default 3.0; 0 disables polling)",
    )
    return parser


def _watch_parent(pid, stop_event, request_stop, logger):
    if os.name != "posix":
        logger.info("parent watchdog: os.kill(pid, 0) not used on this platform; skipping")
        return
    while not stop_event.is_set():
        try:
            alive = process_exists(pid)
        except Exception:
            alive = True
        if not alive:
            logger.info("parent process %s is gone; exiting", pid)
            request_stop("parent exited")
            return
        if stop_event.wait(PARENT_POLL_SECONDS):
            return


def _serve_forever(server, request_stop, logger):
    try:
        server.serve_forever(poll_interval=0.2)
    except Exception:
        logger.exception("HTTP server loop failed")
        request_stop("server error")


def main(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    logger = setup_logging()
    try:
        listen = args.listen if args.listen is not None else DEFAULT_LISTEN[args.client]
        host, port = parse_listen(listen)
    except ValueError as exc:
        parser.error("invalid --listen: %s" % exc)
    if (
        args.transcript_wait is None
        or not math.isfinite(args.transcript_wait)
        or args.transcript_wait < 0
    ):
        wait_seconds = 0.0
    else:
        wait_seconds = float(args.transcript_wait)
    base_url = args.base_url or DEFAULT_BASE_URL
    key, key_source = load_agent_key(args.key_file, logger)
    config = AdapterConfig(
        client=args.client,
        collector=args.collector,
        base_url=base_url,
        state_file=args.state_file,
        key=key,
        child_env=build_child_env(key),
        transcript_wait=wait_seconds,
        logger=logger,
    )
    client_module = CLIENT_MODULES[args.client]
    try:
        server = create_server(host, port, config, client_module.handle_request, logger)
    except OSError as exc:
        logger.error("failed to bind %s:%s: %s", host, port, exc)
        return 1
    address = server.server_address
    listen_host = address[0] if isinstance(address, tuple) else host
    listen_port = address[1] if isinstance(address, tuple) else port
    logger.info(
        "client=%s collector=%s base_url=%s key=%s",
        args.client,
        config.collector,
        config.base_url,
        key_source,
    )
    logger.info("listening on http://%s:%s", listen_host, listen_port)

    stop_event = threading.Event()
    previous_handlers = {}

    def request_stop(reason):
        if not stop_event.is_set():
            logger.info("shutting down (%s)", reason)
            stop_event.set()

    def on_signal(signum, frame):
        request_stop("signal %s" % signum)

    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            previous_handlers[sig] = signal.signal(sig, on_signal)
        except (ValueError, OSError):
            pass

    serve_thread = threading.Thread(
        target=_serve_forever,
        args=(server, request_stop, logger),
        name="adapter-http",
        daemon=True,
    )
    serve_thread.start()
    if args.parent_pid is not None:
        if args.parent_pid > 0:
            threading.Thread(
                target=_watch_parent,
                args=(args.parent_pid, stop_event, request_stop, logger),
                name="parent-watchdog",
                daemon=True,
            ).start()
        else:
            logger.warning("ignoring non-positive --parent-pid %s", args.parent_pid)
    try:
        while not stop_event.wait(0.2):
            if not serve_thread.is_alive():
                logger.error("HTTP server thread stopped unexpectedly")
                break
    except KeyboardInterrupt:
        request_stop("KeyboardInterrupt")
    finally:
        stop_event.set()
        try:
            server.shutdown()
        except Exception:
            pass
        try:
            server.server_close()
        except Exception:
            pass
        serve_thread.join(timeout=5.0)
        for sig, handler in previous_handlers.items():
            try:
                signal.signal(sig, handler if handler is not None else signal.SIG_DFL)
            except (ValueError, OSError):
                pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
