#!/usr/bin/env bash
# KudiCircle smoke test: read-only GETs against a base URL, retrying
# for up to $SMOKE_TIMEOUT_SEC (default 30s) so a just-restarted
# server has time to come up. Used by deploy.sh after a restart and
# runnable by hand against local or public base.
#
# Usage:
#   deploy/smoke.sh [base]     default base: http://127.0.0.1:8080
#   deploy/smoke.sh https://kudicircle.qd.je
#
# Checks (all must pass):
#   GET /healthz              == {"status":"ok"}
#   GET /readyz               == {"status":"ready"}
#   GET /login                200 + KudiCircle title marker +
#                             /assets/*.js reference, asset GETs 200
#   GET /api/public/jobs      JSON "jobs" list
#   GET /api/public/landing   JSON "stats" object
#   GET /api/public/fees      JSON "fees" + "items"
#   GET /api/ops/ping-status  JSON latest_event_id + unacked_sev1/2/3
#   systemctl is-active $SERVICE          (only if systemctl exists
#                             AND the unit is known on this machine;
#                             otherwise SKIP -- e.g. run from a laptop
#                             against the public URL)
#   journalctl -u $SERVICE since last start: no panic/fatal lines
#                             (same guard; SKIP if unavailable or
#                             unreadable, FAIL if found)
#
# Retries: the HTTP suite repeats every $SMOKE_RETRY_SEC (default 2s)
# until it passes or the deadline hits. systemctl/journal checks run
# once, after the HTTP suite passes or finally fails. Only the final
# attempt's lines are printed as the verdict (earlier attempts print
# one progress line each), so FAIL lines always describe the end state.
#
# Environment: SMOKE_TIMEOUT_SEC (30), SMOKE_RETRY_SEC (2),
# TIMEOUT_SECONDS per request (5), SERVICE (mercureal-chat),
# SKIP_SYSTEMD=1 to skip systemctl/journal checks entirely.
#
# Exit codes: 0 = smoke passed, 1 = smoke failed, 2 = bad usage/setup.
# Read-only: no writes anywhere except a temp dir for response bodies.
set -uo pipefail

BASE="${1:-http://127.0.0.1:8080}"; BASE="${BASE%/}"
if [ "$#" -gt 1 ]; then
  printf 'smoke: usage: %s [base-url]\n' "$0" >&2; exit 2
fi
case "$BASE" in
  http://*|https://*) : ;;
  *) printf 'smoke: base must start with http:// or https:// (got %s)\n' "$BASE" >&2; exit 2 ;;
esac
SMOKE_TIMEOUT_SEC="${SMOKE_TIMEOUT_SEC:-30}"
SMOKE_RETRY_SEC="${SMOKE_RETRY_SEC:-2}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-5}"
SERVICE="${SERVICE:-mercureal-chat}"
for v in SMOKE_TIMEOUT_SEC SMOKE_RETRY_SEC TIMEOUT_SECONDS; do
  case "${!v}" in
    ''|*[!0-9]*|0) printf 'smoke: %s must be a positive integer\n' "$v" >&2; exit 2 ;;
  esac
done
command -v curl >/dev/null 2>&1 || { printf 'smoke: FAIL curl not found\n' >&2; exit 2; }
command -v python3 >/dev/null 2>&1 || { printf 'smoke: FAIL python3 not found\n' >&2; exit 2; }

TMPDIR_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kc-smoke.XXXXXX")" || exit 2
trap 'rm -rf "$TMPDIR_WORK"' EXIT

LINES=()
FAILED=0
ok()   { LINES+=("OK   $1"); }
fail() { FAILED=1; LINES+=("FAIL $1 -- $2"); }
skip() { LINES+=("SKIP $1 -- $2"); }

fetch() { # url bodyfile -> prints http_code, rc=curl rc
  curl -sS --max-time "$TIMEOUT_SECONDS" --connect-timeout "$TIMEOUT_SECONDS" \
    -o "$2" -w '%{http_code}' "$1" 2>/dev/null
}

json_check() { # name bodyfile; prints reason on failure
  python3 - "$1" "$2" <<'PYEOF'
import json, sys
name, path = sys.argv[1], sys.argv[2]
try:
    with open(path, encoding="utf-8", errors="replace") as fh:
        data = json.load(fh)
except Exception as exc:
    print("invalid JSON (%s)" % exc); sys.exit(1)
def need(cond, what):
    if not cond:
        print("missing/wrong %s" % what); sys.exit(1)
if name == "healthz":
    need(data == {"status": "ok"}, 'exact {"status":"ok"}')
elif name == "readyz":
    need(data == {"status": "ready"}, 'exact {"status":"ready"}')
elif name == "jobs":
    need(isinstance(data, dict) and isinstance(data.get("jobs"), list),
         '"jobs" list')
elif name == "landing":
    stats = data.get("stats") if isinstance(data, dict) else None
    need(isinstance(stats, dict), '"stats" object')
    for key in ("users", "freelancers", "services", "openJobs"):
        need(isinstance(stats.get(key), (int, float)),
             '"stats.%s" number' % key)
elif name == "fees":
    need(isinstance(data, dict) and "fees" in data
         and isinstance(data.get("items"), list), '"fees" + "items" list')
elif name == "ping":
    need(isinstance(data, dict), "JSON object")
    for key in ("latest_event_id", "unacked_sev1", "unacked_sev2",
                "unacked_sev3"):
        need(key in data, '"%s"' % key)
sys.exit(0)
PYEOF
}

check_json_route() { # name path
  local name="$1" url="$BASE$2" body="$TMPDIR_WORK/$1.body" code rc reason
  code="$(fetch "$url" "$body")"; rc=$?
  if [ "$rc" -ne 0 ]; then
    fail "$name" "$url curl exit $rc (timeout/refused/DNS/TLS)"
  elif [ "$code" != "200" ]; then
    fail "$name" "$url HTTP $code (expected 200)"
  elif reason="$(json_check "$name" "$body")"; then
    ok "$name $url"
  else
    fail "$name" "$url HTTP 200 but $reason"
  fi
}

http_suite() {
  LINES=(); FAILED=0
  check_json_route healthz /healthz
  check_json_route readyz /readyz

  local body="$TMPDIR_WORK/login.body" code rc asset=""
  code="$(fetch "$BASE/login" "$body")"; rc=$?
  if [ "$rc" -ne 0 ]; then
    fail login "$BASE/login curl exit $rc"
  elif [ "$code" != "200" ]; then
    fail login "$BASE/login HTTP $code (expected 200)"
  elif ! grep -qE '<title>[^<]*KudiCircle' "$body"; then
    fail login "$BASE/login HTTP 200 but KudiCircle title marker missing"
  else
    asset="$(grep -oE 'src="/assets/[^"]+\.js"' "$body" | head -n 1 | sed 's/^src="//; s/"$//')"
    if [ -z "$asset" ]; then
      fail login "$BASE/login has title marker but no /assets/*.js reference"
    else
      ok "login $BASE/login (asset $asset)"
    fi
  fi
  if [ -n "$asset" ]; then
    code="$(fetch "$BASE$asset" "$TMPDIR_WORK/asset.body")"; rc=$?
    if [ "$rc" -eq 0 ] && [ "$code" = "200" ]; then
      ok "asset $BASE$asset"
    else
      fail asset "$BASE$asset curl exit $rc HTTP ${code:-none}"
    fi
  fi

  check_json_route jobs    /api/public/jobs
  check_json_route landing /api/public/landing
  check_json_route fees    /api/public/fees
  check_json_route ping    /api/ops/ping-status
  # Help FAQ is generated from the support KB: must say money is live,
  # never stale test-mode copy.
  code="$(fetch "$BASE/api/public/help?q=money%20live" "$TMPDIR_WORK/help.body")"; rc=$?
  if [ "$rc" -ne 0 ] || [ "$code" != "200" ]; then
    fail help "$BASE/api/public/help curl exit $rc HTTP ${code:-none}"
  elif grep -qi 'not yet. KudiCircle' "$TMPDIR_WORK/help.body"; then
    fail help "stale test-mode FAQ copy"
  elif grep -q 'kbVersion' "$TMPDIR_WORK/help.body"; then
    ok "help $BASE/api/public/help (KB-generated, money live)"
  else
    fail help "kbVersion missing"
  fi
  [ "$FAILED" -eq 0 ]
}

deadline=$(( $(date +%s) + SMOKE_TIMEOUT_SEC ))
attempt=1
while :; do
  if http_suite; then
    break
  fi
  now="$(date +%s)"
  if [ "$now" -ge "$deadline" ]; then
    break
  fi
  printf 'smoke: attempt %d failed, retrying in %ss (deadline %ss)...\n' \
    "$attempt" "$SMOKE_RETRY_SEC" "$SMOKE_TIMEOUT_SEC"
  attempt=$((attempt + 1))
  sleep "$SMOKE_RETRY_SEC"
done

# --- systemd checks (guarded; SKIP off-VM) ---
if [ "${SKIP_SYSTEMD:-0}" = "1" ]; then
  skip "service:$SERVICE" "SKIP_SYSTEMD=1"
  skip "journal:$SERVICE" "SKIP_SYSTEMD=1"
elif ! command -v systemctl >/dev/null 2>&1; then
  skip "service:$SERVICE" "systemctl not found on this machine"
  skip "journal:$SERVICE" "systemctl not found on this machine"
elif ! systemctl cat "$SERVICE" >/dev/null 2>&1 && ! sudo -n systemctl cat "$SERVICE" >/dev/null 2>&1; then
  skip "service:$SERVICE" "unit $SERVICE not known on this machine (not the VM?)"
  skip "journal:$SERVICE" "unit $SERVICE not known on this machine"
else
  state="$(systemctl is-active "$SERVICE" 2>/dev/null || true)"
  if [ "$state" = "active" ]; then
    ok "service:$SERVICE active"
  else
    fail "service:$SERVICE" "systemctl is-active = ${state:-unknown} (expected active)"
  fi
  if ! command -v journalctl >/dev/null 2>&1; then
    skip "journal:$SERVICE" "journalctl not found"
  else
    since="$(systemctl show "$SERVICE" -p ActiveEnterTimestamp --value 2>/dev/null || true)"
    journal_args=(-u "$SERVICE" --no-pager -n 500)
    [ -n "$since" ] && journal_args+=(--since "$since")
    if journal_out="$(journalctl "${journal_args[@]}" 2>/dev/null)"; then
      bad="$(printf '%s\n' "$journal_out" | grep -iE 'panic|fatal' | head -n 3 || true)"
      if [ -n "$bad" ]; then
        fail "journal:$SERVICE" "panic/fatal since restart (${since:-last 500 lines}): $(printf '%s' "$bad" | head -n 1)"
      else
        ok "journal:$SERVICE no panic/fatal since restart (${since:-last 500 lines})"
      fi
    else
      skip "journal:$SERVICE" "journalctl unreadable (permissions?)"
    fi
  fi
fi

printf '%s\n' "${LINES[@]}"
if [ "$FAILED" -eq 0 ]; then
  printf 'smoke: PASS %s (attempt %d)\n' "$BASE" "$attempt"
  exit 0
fi
printf 'smoke: FAIL %s after %d attempt(s), %ss budget\n' \
  "$BASE" "$attempt" "$SMOKE_TIMEOUT_SEC" >&2
exit 1
