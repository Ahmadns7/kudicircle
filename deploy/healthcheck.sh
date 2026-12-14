#!/usr/bin/env bash
# KudiCircle healthcheck: probe /healthz (process up) and /readyz
# (process up AND database reachable). No external service required.
#
# Environment:
#   BASE_URL                  Base URL to probe
#                             (default: http://127.0.0.1:8080, i.e. the
#                             server directly, bypassing any proxy/tunnel)
#   TIMEOUT_SECONDS           Per-request timeout (default: 5)
#   HEALTHCHECK_WEBHOOK_URL   Optional. On failure only, POST a small JSON
#                             payload to this URL. The payload contains
#                             only the service name, status, base URL,
#                             failed check names and a timestamp — never
#                             secrets. The webhook URL itself is never
#                             logged (it may embed a token).
#
# Exit codes: 0 = both checks returned HTTP 200, 1 = a check failed,
# 2 = misconfiguration (missing curl, bad TIMEOUT_SECONDS).
set -euo pipefail

BASE_URL="${BASE_URL:-http://127.0.0.1:8080}"
BASE_URL="${BASE_URL%/}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-5}"
WEBHOOK_URL="${HEALTHCHECK_WEBHOOK_URL:-}"

log() { printf '[%s] healthcheck: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*"; }
err() { printf '[%s] healthcheck: ERROR: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >&2; }

case "$TIMEOUT_SECONDS" in
  ''|*[!0-9]*|0)
    err "TIMEOUT_SECONDS must be a positive integer, got '$TIMEOUT_SECONDS'"
    exit 2
    ;;
esac

if ! command -v curl >/dev/null 2>&1; then
  err "curl not found; install it (e.g. 'sudo apt install curl')"
  exit 2
fi

# Minimal JSON string escaping (backslash, quote, control chars we can meet).
json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  s="${s//$'\n'/\\n}"
  s="${s//$'\r'/\\r}"
  s="${s//$'\t'/\\t}"
  printf '%s' "$s"
}

FAILED=()
for path in /healthz /readyz; do
  url="$BASE_URL$path"
  # -sS: quiet but show errors; body discarded, we only need the status.
  set +e
  http_code="$(curl -sS --max-time "$TIMEOUT_SECONDS" \
    --connect-timeout "$TIMEOUT_SECONDS" \
    -o /dev/null -w '%{http_code}' "$url" 2>/dev/null)"
  curl_rc=$?
  set -e
  if [ "$curl_rc" -eq 0 ] && [ "$http_code" = "200" ]; then
    log "OK   $url -> HTTP 200"
  else
    if [ "$curl_rc" -ne 0 ]; then
      err "FAIL $url -> curl exit $curl_rc (timeout, refused, DNS, ...)"
    else
      err "FAIL $url -> HTTP $http_code (expected 200)"
    fi
    FAILED+=("$path")
  fi
done

if [ "${#FAILED[@]}" -eq 0 ]; then
  log "healthy: $BASE_URL"
  exit 0
fi

err "unhealthy: $BASE_URL (failed:${FAILED[*]/#/ })"

if [ -n "$WEBHOOK_URL" ]; then
  failed_json=""
  for path in "${FAILED[@]}"; do
    [ -n "$failed_json" ] && failed_json="$failed_json,"
    failed_json="$failed_json\"$(json_escape "$path")\""
  done
  payload="$(printf '{"service":"kudicircle","status":"failed","base_url":"%s","failed_checks":[%s],"timestamp":"%s"}' \
    "$(json_escape "$BASE_URL")" \
    "$failed_json" \
    "$(date -u '+%Y-%m-%dT%H:%M:%SZ')")"
  if curl -sS --max-time 10 -o /dev/null \
       -H 'Content-Type: application/json' \
       -d "$payload" "$WEBHOOK_URL" 2>/dev/null; then
    log "failure webhook delivered"
  else
    err "failure webhook delivery failed (URL not logged)"
  fi
fi

exit 1
