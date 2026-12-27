#!/bin/sh
# SEAN Agent Usage Contract v1 self-check.
# Checks GET /api/agent/guide and POST /api/agent/selftest using the API key in
# SEAN_AGENT_KEY. The key is never printed. Requires curl and python3.
set -eu

if [ -z "${SEAN_AGENT_KEY:-}" ]; then
  echo "error: set SEAN_AGENT_KEY to the agent API key (never commit or log it)" >&2
  exit 2
fi
BASE_URL="${SEAN_BASE_URL:-http://127.0.0.1:8000}"
BASE_URL="${BASE_URL%/}"
TIMEOUT="${SEAN_TIMEOUT:-15}"

if ! command -v curl >/dev/null 2>&1; then
  echo "error: check_contract.sh requires curl" >&2
  exit 2
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "error: check_contract.sh requires python3" >&2
  exit 2
fi

echo "SEAN base URL: $BASE_URL"

GUIDE="$(curl -fsS --max-time "$TIMEOUT" "$BASE_URL/api/agent/guide")" || {
  echo "FAIL: GET $BASE_URL/api/agent/guide failed" >&2
  exit 1
}
printf '%s' "$GUIDE" | python3 -c '
import json, sys

guide = json.load(sys.stdin)
if guide.get("contract_version") != "1":
    raise SystemExit("contract_version = %r, want \"1\"" % (guide.get("contract_version"),))
endpoints = guide.get("endpoints") or {}
required = ["search_http", "recall", "selftest", "wiki_hint", "feedback_http"]
missing = [key for key in required if not endpoints.get(key)]
if missing:
    raise SystemExit("guide endpoints missing: %s" % ", ".join(missing))
markdown = guide.get("instructions_markdown") or ""
for needle in ("/api/agent/search", "/api/agent/wiki-hint", "/api/agent/selftest", "X-SEAN-Session-Id"):
    if needle not in markdown:
        raise SystemExit("instructions_markdown missing %s" % needle)
print("guide: ok (contract_version=1, %d endpoints)" % len(endpoints))
' || {
  echo "FAIL: /api/agent/guide contract check failed" >&2
  exit 1
}

BODY_FILE="$(mktemp)"
trap 'rm -f "$BODY_FILE"' EXIT

STATUS="$(curl -sS --max-time "$TIMEOUT" -o "$BODY_FILE" -w '%{http_code}' \
  -X POST "$BASE_URL/api/agent/selftest" \
  -H "Authorization: Bearer $SEAN_AGENT_KEY" \
  -H "Content-Type: application/json" \
  -d '{}')" || {
  echo "FAIL: POST $BASE_URL/api/agent/selftest failed (network error)" >&2
  exit 1
}

python3 - "$STATUS" "$BODY_FILE" <<'PY'
import json
import sys

status, path = sys.argv[1], sys.argv[2]
try:
    with open(path, encoding="utf-8") as handle:
        body = json.load(handle)
except Exception as exc:  # noqa: BLE001 - report any malformed response
    print("selftest: FAIL (HTTP %s, non-JSON body: %s)" % (status, exc), file=sys.stderr)
    sys.exit(1)

if status == "401":
    print("selftest: FAIL (401 invalid or missing key; check SEAN_AGENT_KEY)", file=sys.stderr)
    sys.exit(1)
if status != "200":
    print("selftest: FAIL (HTTP %s): %s" % (status, body), file=sys.stderr)
    sys.exit(1)

print("selftest: contract_version=%s ok=%s timestamp=%s" % (
    body.get("contract_version"), body.get("ok"), body.get("timestamp")))
for step in body.get("steps") or []:
    marker = "ok" if step.get("ok") else "FAIL"
    print("  [%s] %-20s %s" % (marker, step.get("name"), step.get("detail")))
sys.exit(0 if body.get("ok") is True else 1)
PY
