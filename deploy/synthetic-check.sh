#!/usr/bin/env bash
# KudiCircle synthetic check (hourly): is the site actually usable,
# not just the process alive? Complements uptime-alert.sh (5-min
# healthz/disk/services) with end-to-end public-route checks.
#
# Checks:
#   DOWN if any fail:
#     local  GET $LOCAL_BASE/healthz  == {"status":"ok"}
#     local  GET $LOCAL_BASE/readyz   == {"status":"ready"}
#     public GET $PUBLIC_BASE/login   200, KudiCircle title marker,
#                                     /assets/*.js reference present
#     public GET that JS asset        200
#     public GET /api/public/jobs     JSON with "jobs" list
#     public GET /api/public/landing  JSON with "stats" object
#     public GET /api/public/fees     JSON with "fees" + "items"
#     public GET /api/ops/ping-status JSON with latest_event_id +
#                                     unacked_sev1/2/3
#   DEGRADED if any fail (site up, needs attention soon):
#     SSL cert days left < $SSL_WARN_DAYS (default 21; openssl probe,
#       unprobeable cert = degraded, never silently ok)
#     disk $DISK_PATH >= $DISK_THRESHOLD_PCT% (default 85)
#     RAM MemAvailable < $RAM_MIN_MIB MiB (default 100)
#     public /login latency > $LATENCY_MAX_SEC s (default 3)
#
# Email: same pattern as uptime-alert.sh -- SMTP settings from
# $SMTP_ENV_FILE (default ~/mercureal-chat/smtp.env, keys SMTP_HOST /
# SMTP_PORT / SMTP_USER / SMTP_PASS / SMTP_FROM), sent to $ADMIN_EMAIL
# ONLY when the state signature (ok | degraded:<names> | down:<names>)
# changes vs $STATE_FILE. One email per change, one on recovery. If
# sending fails the state file is left unchanged so the next run
# retries. The SMTP password is never logged or printed.
#
# This script NEVER restarts anything -- the outage guard owns
# restarts; this only observes and alerts.
#
# Usage:
#   deploy/synthetic-check.sh            normal run (timer uses this)
#   deploy/synthetic-check.sh --dry-run  checks + print only: no email,
#                                        state file untouched
#
# Environment overrides: APP_DIR, LOCAL_BASE (default
# http://127.0.0.1:8080), PUBLIC_BASE (default https://kudicircle.qd.je),
# SSL_HOST (default: host part of PUBLIC_BASE), SSL_WARN_DAYS,
# DISK_PATH, DISK_THRESHOLD_PCT, RAM_MIN_MIB, LATENCY_MAX_SEC,
# ADMIN_EMAIL, SMTP_ENV_FILE, STATE_FILE, LOG_FILE,
# TIMEOUT_SECONDS (per HTTP check, default 10), DRY_RUN=1.
#
# Exit codes: 0 = ok, 1 = degraded, 2 = down, 3 = bad usage/setup
# (also 3 if a state-change email could not be sent while otherwise ok;
# a down/degraded exit code takes precedence over the email failure).
set -uo pipefail
umask 077

APP_DIR="${APP_DIR:-$HOME/mercureal-chat}"
LOCAL_BASE="${LOCAL_BASE:-http://127.0.0.1:8080}"; LOCAL_BASE="${LOCAL_BASE%/}"
PUBLIC_BASE="${PUBLIC_BASE:-https://kudicircle.qd.je}"; PUBLIC_BASE="${PUBLIC_BASE%/}"
SSL_HOST="${SSL_HOST:-}"
SSL_WARN_DAYS="${SSL_WARN_DAYS:-21}"
DISK_PATH="${DISK_PATH:-/}"
DISK_THRESHOLD_PCT="${DISK_THRESHOLD_PCT:-85}"
RAM_MIN_MIB="${RAM_MIN_MIB:-100}"
LATENCY_MAX_SEC="${LATENCY_MAX_SEC:-3}"
ADMIN_EMAIL="${ADMIN_EMAIL:-sadiqahmadnasir7@gmail.com}"
SMTP_ENV_FILE="${SMTP_ENV_FILE:-$APP_DIR/smtp.env}"
STATE_FILE="${STATE_FILE:-$APP_DIR/.synthetic-state}"
LOG_FILE="${LOG_FILE:-$APP_DIR/logs/synthetic.log}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-10}"
DRY_RUN="${DRY_RUN:-0}"

for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help) sed -n '2,52p' "$0"; exit 0 ;;
    *) printf 'synthetic-check: unknown argument: %s (try --help)\n' "$arg" >&2; exit 3 ;;
  esac
done
for v in SSL_WARN_DAYS DISK_THRESHOLD_PCT RAM_MIN_MIB TIMEOUT_SECONDS; do
  case "${!v}" in
    ''|*[!0-9]*) printf 'synthetic-check: %s must be a non-negative integer\n' "$v" >&2; exit 3 ;;
  esac
done
command -v curl >/dev/null 2>&1 || { printf 'synthetic-check: curl not found\n' >&2; exit 3; }
command -v python3 >/dev/null 2>&1 || { printf 'synthetic-check: python3 not found\n' >&2; exit 3; }
if [ -z "$SSL_HOST" ]; then
  SSL_HOST="${PUBLIC_BASE#*://}"; SSL_HOST="${SSL_HOST%%/*}"; SSL_HOST="${SSL_HOST%%:*}"
fi

[ "$DRY_RUN" = "1" ] || mkdir -p "$(dirname "$LOG_FILE")" "$(dirname "$STATE_FILE")" 2>/dev/null || true
if [ -f "$LOG_FILE" ]; then
  log_size="$(stat -c '%s' "$LOG_FILE" 2>/dev/null || stat -f '%z' "$LOG_FILE" 2>/dev/null || echo 0)"
  if [ "$log_size" -gt 1048576 ] 2>/dev/null; then
    tail -n 2000 "$LOG_FILE" > "$LOG_FILE.tmp" 2>/dev/null && mv "$LOG_FILE.tmp" "$LOG_FILE" || rm -f "$LOG_FILE.tmp"
  fi
fi

log() {
  local line
  line="[$(date -u '+%Y-%m-%dT%H:%M:%SZ')] synthetic: $*"
  printf '%s\n' "$line"
  # In dry-run, print only -- do not append to the real log either.
  [ "$DRY_RUN" = "1" ] || printf '%s\n' "$line" >> "$LOG_FILE" 2>/dev/null || true
}

# Never overlap with a previous (hung) run.
if command -v flock >/dev/null 2>&1 && [ "$DRY_RUN" != "1" ]; then
  exec 9>"$STATE_FILE.lock" 2>/dev/null || true
  if ! flock -n 9 2>/dev/null; then
    log "another synthetic check is already running; skipping"
    exit 0
  fi
fi

TMPDIR_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kc-synthetic.XXXXXX")" || exit 3
trap 'rm -rf "$TMPDIR_WORK"' EXIT

DOWN=()
DEGRADED=()
DETAILS=()
ok()   { DETAILS+=("OK       $1"); }
down() { DOWN+=("$1"); DETAILS+=("FAIL     $1 -- $2"); }
degr() { DEGRADED+=("$1"); DETAILS+=("DEGRADED $1 -- $2"); }

# fetch <url> <bodyfile> -> prints "<http_code> <time_total>", rc=curl rc
fetch() {
  curl -sS --max-time "$TIMEOUT_SECONDS" --connect-timeout "$TIMEOUT_SECONDS" \
    -o "$2" -w '%{http_code} %{time_total}' "$1" 2>/dev/null
}

# json_check <name> <bodyfile>: validates shape for the named route.
# Body arrives via file path in argv; prints reason on failure.
json_check() {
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
if name == "local_healthz":
    need(data == {"status": "ok"}, 'exact {"status":"ok"}')
elif name == "local_readyz":
    need(data == {"status": "ready"}, 'exact {"status":"ready"}')
elif name == "public_jobs":
    need(isinstance(data, dict) and isinstance(data.get("jobs"), list),
         '"jobs" list')
elif name == "public_landing":
    stats = data.get("stats") if isinstance(data, dict) else None
    need(isinstance(stats, dict), '"stats" object')
    for key in ("users", "freelancers", "services", "openJobs"):
        need(isinstance(stats.get(key), (int, float)), '"stats.%s" number' % key)
elif name == "public_fees":
    need(isinstance(data, dict) and "fees" in data
         and isinstance(data.get("items"), list), '"fees" + "items" list')
elif name == "public_ping":
    need(isinstance(data, dict), "JSON object")
    for key in ("latest_event_id", "unacked_sev1", "unacked_sev2",
                "unacked_sev3"):
        need(key in data, '"%s"' % key)
sys.exit(0)
PYEOF
}

# check_json_route <name> <url>
check_json_route() {
  local name="$1" url="$2" body="$TMPDIR_WORK/$1.body" out code rc reason
  out="$(fetch "$url" "$body")"; rc=$?
  code="${out%% *}"
  if [ "$rc" -ne 0 ]; then
    down "$name" "$url curl exit $rc (timeout/refused/DNS/TLS)"
  elif [ "$code" != "200" ]; then
    down "$name" "$url HTTP $code (expected 200)"
  elif reason="$(json_check "$name" "$body")"; then
    ok "$name $url"
  else
    down "$name" "$url HTTP 200 but $reason"
  fi
}

check_json_route local_healthz "$LOCAL_BASE/healthz"
check_json_route local_readyz  "$LOCAL_BASE/readyz"

# Public login page: SPA shell marker + hashed JS asset, then the asset.
login_body="$TMPDIR_WORK/login.body"
out="$(fetch "$PUBLIC_BASE/login" "$login_body")"; rc=$?
code="${out%% *}"; latency="${out##* }"
asset=""
if [ "$rc" -ne 0 ]; then
  down public_login "$PUBLIC_BASE/login curl exit $rc"
elif [ "$code" != "200" ]; then
  down public_login "$PUBLIC_BASE/login HTTP $code (expected 200)"
elif ! grep -qE '<title>[^<]*KudiCircle' "$login_body"; then
  down public_login "$PUBLIC_BASE/login HTTP 200 but KudiCircle title marker missing (wrong app / placeholder page?)"
else
  asset="$(grep -oE 'src="/assets/[^"]+\.js"' "$login_body" | head -n 1 | sed 's/^src="//; s/"$//')"
  if [ -z "$asset" ]; then
    down public_login "$PUBLIC_BASE/login has title marker but no /assets/*.js reference"
  else
    ok "public_login $PUBLIC_BASE/login (asset $asset, ${latency}s)"
  fi
fi
if [ -n "$asset" ]; then
  out="$(fetch "$PUBLIC_BASE$asset" "$TMPDIR_WORK/asset.body")"; rc=$?
  code="${out%% *}"
  if [ "$rc" -eq 0 ] && [ "$code" = "200" ]; then
    ok "public_asset $PUBLIC_BASE$asset"
  else
    down public_asset "$PUBLIC_BASE$asset curl exit $rc HTTP ${code:-none} (stale index.html pointing at a deleted bundle?)"
  fi
fi
# Latency is degraded-only, and only meaningful if login answered.
case "$latency" in
  ''|*[!0-9.]*) : ;;
  *)
    if awk -v t="$latency" -v m="$LATENCY_MAX_SEC" 'BEGIN{exit !(t>m)}'; then
      degr latency "public /login took ${latency}s (> ${LATENCY_MAX_SEC}s)"
    else
      ok "latency public /login ${latency}s (max ${LATENCY_MAX_SEC}s)"
    fi
    ;;
esac

check_json_route public_jobs    "$PUBLIC_BASE/api/public/jobs"
check_json_route public_landing "$PUBLIC_BASE/api/public/landing"
check_json_route public_fees    "$PUBLIC_BASE/api/public/fees"
check_json_route public_ping    "$PUBLIC_BASE/api/ops/ping-status"

# SSL days left (degraded). Only for https public base.
case "$PUBLIC_BASE" in
  https://*)
    ssl_days=""
    if command -v openssl >/dev/null 2>&1; then
      # Direct TLS probe (deliberately NOT via curl/proxy: a MITM proxy
      # would present its own cert and mask the real expiry).
      timeout_cmd=""
      command -v timeout >/dev/null 2>&1 && timeout_cmd="timeout 10"
      enddate="$(printf '' | $timeout_cmd openssl s_client \
        -connect "$SSL_HOST:443" -servername "$SSL_HOST" 2>/dev/null \
        | openssl x509 -noout -enddate 2>/dev/null | cut -d= -f2-)"
      if [ -n "$enddate" ]; then
        end_epoch="$(date -u -d "$enddate" +%s 2>/dev/null || true)"
        case "$end_epoch" in
          ''|*[!0-9]*) : ;;
          *) ssl_days=$(( (end_epoch - $(date -u +%s)) / 86400 )) ;;
        esac
      fi
    fi
    if [ -z "$ssl_days" ]; then
      degr ssl "could not probe certificate for $SSL_HOST:443 directly via openssl (openssl missing, or direct egress blocked/proxied -- expected only off-VM; on the VM this should succeed)"
    elif [ "$ssl_days" -lt "$SSL_WARN_DAYS" ]; then
      degr ssl "certificate for $SSL_HOST expires in ${ssl_days}d (< ${SSL_WARN_DAYS}d) -- renew now"
    else
      ok "ssl $SSL_HOST ${ssl_days}d left (warn < ${SSL_WARN_DAYS}d)"
    fi
    ;;
  *) DETAILS+=("SKIP     ssl (PUBLIC_BASE is not https)") ;;
esac

# Disk (degraded).
disk_pct="$(df -P "$DISK_PATH" 2>/dev/null | awk 'NR==2 {gsub(/%/,"",$5); print $5}')"
case "$disk_pct" in
  ''|*[!0-9]*) degr disk "could not read df for $DISK_PATH" ;;
  *)
    if [ "$disk_pct" -ge "$DISK_THRESHOLD_PCT" ]; then
      degr disk "$DISK_PATH ${disk_pct}% used (>= ${DISK_THRESHOLD_PCT}%)"
    else
      ok "disk $DISK_PATH ${disk_pct}% used (threshold ${DISK_THRESHOLD_PCT}%)"
    fi
    ;;
esac

# RAM available (degraded; no swap on this VM, so headroom matters).
ram_mib=""
if [ -r /proc/meminfo ]; then
  ram_kib="$(awk '/^MemAvailable:/ {print $2; exit}' /proc/meminfo)"
  case "$ram_kib" in ''|*[!0-9]*) : ;; *) ram_mib=$((ram_kib / 1024)) ;; esac
fi
if [ -z "$ram_mib" ]; then
  DETAILS+=("SKIP     ram (/proc/meminfo MemAvailable unavailable)")
elif [ "$ram_mib" -lt "$RAM_MIN_MIB" ]; then
  degr ram "MemAvailable ${ram_mib}MiB (< ${RAM_MIN_MIB}MiB, no swap)"
else
  ok "ram MemAvailable ${ram_mib}MiB (min ${RAM_MIN_MIB}MiB)"
fi

# --- state signature + state-change email (uptime-alert.sh pattern) ---
if [ "${#DOWN[@]}" -gt 0 ]; then
  STATUS="down"; SIGNATURE="down:$(IFS=,; printf '%s' "${DOWN[*]}")"
  [ "${#DEGRADED[@]}" -gt 0 ] && SIGNATURE="$SIGNATURE+degraded:$(IFS=,; printf '%s' "${DEGRADED[*]}")"
  EXIT_CODE=2
elif [ "${#DEGRADED[@]}" -gt 0 ]; then
  STATUS="degraded"; SIGNATURE="degraded:$(IFS=,; printf '%s' "${DEGRADED[*]}")"
  EXIT_CODE=1
else
  STATUS="ok"; SIGNATURE="ok"; EXIT_CODE=0
fi

PREV=""
[ -f "$STATE_FILE" ] && PREV="$(head -n 1 "$STATE_FILE" 2>/dev/null || true)"

detail_block() { printf '%s\n' "${DETAILS[@]}"; }
for line in "${DETAILS[@]}"; do log "$line"; done
log "state: current=$SIGNATURE previous=${PREV:-<none>}$([ "$DRY_RUN" = "1" ] && printf ' (dry-run)')"

# Send one email via python3/smtplib, credentials from $SMTP_ENV_FILE.
# Subject/body/recipient via environment; password scrubbed from errors.
# (Same approach as uptime-alert.sh send_email.)
send_email() { # subject body
  ALERT_SUBJECT="$1" ALERT_BODY="$2" ADMIN_EMAIL="$ADMIN_EMAIL" \
  SMTP_ENV_FILE="$SMTP_ENV_FILE" python3 - <<'PYEOF'
import os, smtplib, ssl, sys
from email.message import EmailMessage
from email.utils import parseaddr

def fail(msg):
    print("synthetic: email failed: " + msg, file=sys.stderr)
    sys.exit(1)

env = {}
try:
    with open(os.environ["SMTP_ENV_FILE"], encoding="utf-8") as fh:
        for raw in fh:
            line = raw.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, _, value = line.partition("=")
            value = value.strip()
            if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
                value = value[1:-1]
            env[key.strip()] = value
except OSError as exc:
    fail("cannot read SMTP env file: %s" % exc)

host = env.get("SMTP_HOST", "").strip()
user = env.get("SMTP_USER", "").strip()
password = env.get("SMTP_PASS", "")
sender = env.get("SMTP_FROM", "").strip() or user
try:
    port = int(env.get("SMTP_PORT", "587") or "587")
except ValueError:
    fail("SMTP_PORT is not a number")
if not host or not user or not password:
    fail("SMTP_HOST/SMTP_USER/SMTP_PASS missing in SMTP env file")

msg = EmailMessage()
msg["From"] = sender
msg["To"] = os.environ["ADMIN_EMAIL"]
msg["Subject"] = os.environ["ALERT_SUBJECT"]
msg.set_content(os.environ["ALERT_BODY"])
from_addr = parseaddr(sender)[1] or user

try:
    if port == 465:
        server = smtplib.SMTP_SSL(host, port, timeout=30,
                                  context=ssl.create_default_context())
    else:
        server = smtplib.SMTP(host, port, timeout=30)
    with server:
        if port != 465:
            server.starttls(context=ssl.create_default_context())
        server.login(user, password)
        server.send_message(msg, from_addr=from_addr,
                            to_addrs=[os.environ["ADMIN_EMAIL"]])
except Exception as exc:  # never leak the password via an error string
    fail(str(exc).replace(password, "***") if password else str(exc))
print("synthetic: email sent to %s" % os.environ["ADMIN_EMAIL"])
PYEOF
}

write_state() {
  local tmp="$STATE_FILE.tmp.$$"
  printf '%s\n' "$SIGNATURE" > "$tmp" && chmod 600 "$tmp" && mv "$tmp" "$STATE_FILE"
}

HOSTNAME_SHORT="$(hostname 2>/dev/null || echo unknown)"
NOW_UTC="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"

ALERT_KIND=""
if [ "$SIGNATURE" != "$PREV" ]; then
  if [ "$SIGNATURE" != "ok" ]; then
    ALERT_KIND="$(printf '%s' "$STATUS" | tr '[:lower:]' '[:upper:]')"
  elif [ -n "$PREV" ]; then
    ALERT_KIND="RECOVERED"
  fi
  # First ever run and healthy: record state silently, no email.
fi

if [ -z "$ALERT_KIND" ]; then
  if [ "$DRY_RUN" = "1" ]; then
    log "dry-run: no state change, no email would be sent"
  else
    write_state || log "ERROR: could not write state file $STATE_FILE"
    log "no state change, no email sent"
  fi
  exit "$EXIT_CODE"
fi

subject="[KudiCircle] SYNTHETIC $ALERT_KIND: $SIGNATURE ($HOSTNAME_SHORT)"
body="KudiCircle synthetic check state changed on $HOSTNAME_SHORT at $NOW_UTC.

State: ${PREV:-<none>} -> $SIGNATURE
(down = a user-facing route is broken; degraded = site up but SSL/disk/RAM/latency needs attention)

Checks:
$(detail_block)

Public site: $PUBLIC_BASE/
This script never restarts anything (outage guard owns restarts).
One email per state change; recovery sends one RECOVERED email.
Log: $LOG_FILE"

if [ "$DRY_RUN" = "1" ]; then
  log "dry-run: state change ${PREV:-<none>} -> $SIGNATURE; WOULD email $ADMIN_EMAIL (subject: $subject); state file untouched"
  exit "$EXIT_CODE"
fi

if send_email "$subject" "$body" >>"$LOG_FILE" 2>&1; then
  log "$ALERT_KIND alert emailed to $ADMIN_EMAIL"
  write_state || log "ERROR: alert sent but could not write state file $STATE_FILE (may re-alert next run)"
else
  # Leave state unchanged so the next run retries the alert.
  log "ERROR: $ALERT_KIND alert email failed; state left as ${PREV:-<none>} so the next run retries (see $LOG_FILE)"
  [ "$EXIT_CODE" -eq 0 ] && EXIT_CODE=3
fi
exit "$EXIT_CODE"
