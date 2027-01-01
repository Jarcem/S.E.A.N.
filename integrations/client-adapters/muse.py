"""Muse Code Stop-hook handling for the SEAN client adapter.

Muse Code native hooks forward their raw Stop payload to the existing
sean_turn_hook.py collector under the claude-code extractor. The collector owns
further payload filtering (including stop_hook_active).
"""

import json
import sys

from common import clean_str, run_collector

HOOK_PATH = "/v1/hooks/muse/stop"

EVENT_KEYS = ("hook_event_name", "hookEventName", "event", "type")


def handle_request(config, raw_body):
    """Forward one Muse Stop payload unchanged. Never raises."""
    logger = config.logger
    try:
        payload = json.loads(raw_body.decode("utf-8"))
    except (UnicodeDecodeError, ValueError, TypeError):
        logger.info("muse: skipping body that is not valid JSON")
        return
    if not isinstance(payload, dict):
        logger.info("muse: skipping non-object JSON payload")
        return
    event = _event_name(payload)
    if event != "Stop":
        logger.info("muse: skipping event %r", event or "<missing>")
        return
    command = [
        sys.executable,
        config.collector,
        "--platform",
        "claude-code",
        "--base-url",
        config.base_url,
    ]
    if config.state_file:
        command.extend(["--state-file", config.state_file])
    logger.info("muse: forwarding Stop payload to collector")
    run_collector(command, raw_body, config.child_env, config.logger, config.key, "muse")


def _event_name(payload):
    for key in EVENT_KEYS:
        if key in payload:
            text = clean_str(payload[key])
            if text:
                return text
    return ""
