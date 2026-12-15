#!/usr/bin/env bash
# KudiCircle uptime / error alerting.
#
# Every run checks:
#   1. local app health    GET $LOCAL_URL   (default http://localhost:8080/healthz)
#   2. public health       GET $PUBLIC_URL  (default https://kudicircle.duckdns.org/healthz)
#   3. disk usage          $DISK_PATH must be below $DISK_THRESHOLD_PCT % used
#   4. systemd services    each unit in $SERVICES must be active
#                          (default "mercureal-chat caddy"; empty skips)
#
# An email is sent to $ADMIN_EMAIL via the SMTP settings in
# $SMTP_ENV_FILE (default ~/mercureal-chat/smtp.env, keys SMTP_HOST /
# SMTP_PORT / SMTP_USER / SMTP_PASS / SMTP_FROM — same file/format the
# app uses) ONLY when the set of failing checks changes compared with
# the previous run, which is recorded in $STATE_FILE. A steady outage
# therefore sends one DOWN email, not one every 5 minutes, and recovery
# sends one RECOVERED email. If sending the alert fails, the state file
# is left unchanged so the next run retries the alert.
#
# Every run appends to $LOG_FILE (default ~/mercureal-chat/logs/uptime.log).
# The SMTP password is never logged or printed.
#
# Usage:
#   deploy/uptime-alert.sh              normal run (timer uses this)
#   deploy/uptime-alert.sh --dry-run    checks + log only: no email,
#                                       state file untouched; prints
#                                       whether an alert WOULD be sent
#   deploy/uptime-alert.sh --test-alert send one clearly labelled TEST
#                                       email (state file untouched)
#
# Environment overrides: LOCAL_URL, PUBLIC_URL, SERVICES, DISK_PATH,
# DISK_THRESHOLD_PCT, ADMIN_EMAIL, SMTP_ENV_FILE, STATE_FILE, LOG_FILE,
# TIMEOUT_SECONDS (per HTTP check, default 10), DRY_RUN=1 (= --dry-run).
#
# Exit codes: 0 = all checks healthy (or --test-alert delivered),
# 1 = a check failed or an alert could not be sent, 2 = bad usage.
set -uo pipefail
umask 077

APP_DIR="${APP_DIR:-$HOME/mercureal-chat}"
LOCAL_URL="${LOCAL_URL:-http://localhost:8080/healthz}"
PUBLIC_URL="${PUBLIC_URL:-https://kudicircle.duckdns.org/healthz}"
SERVICES="${SERVICES-mercureal-chat caddy}"
DISK_PATH="${DISK_PATH:-/}"
DISK_THRESHOLD_PCT="${DISK_THRESHOLD_PCT:-85}"
ADMIN_EMAIL="${ADMIN_EMAIL:-sadiqahmadnasir7@gmail.com}"
SMTP_ENV_FILE="${SMTP_ENV_FILE:-$APP_DIR/smtp.env}"
STATE_FILE="${STATE_FILE:-$APP_DIR/.uptime-state}"
LOG_FILE="${LOG_FILE:-$APP_DIR/logs/uptime.log}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-10}"
DRY_RUN="${DRY_RUN:-0}"
TEST_ALERT=0

for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    --test-alert) TEST_ALERT=1 ;;
    -h|--help) sed -n '2,40p' "$0"; exit 0 ;;
    *) printf 'uptime-alert: unknown argument: %s (try --help)\n' "$arg" >&2; exit 2 ;;
  esac
done

case "$DISK_THRESHOLD_PCT" in
  ''|*[!0-9]*) printf 'uptime-alert: DISK_THRESHOLD_PCT must be an integer\n' >&2; exit 2 ;;
esac
case "$TIMEOUT_SECONDS" in
  ''|*[!0-9]*|0) printf 'uptime-alert: TIMEOUT_SECONDS must be a positive integer\n' >&2; exit 2 ;;
esac

mkdir -p "$(dirname "$LOG_FILE")" "$(dirname "$STATE_FILE")" 2>/dev/null || true

# Keep the log bounded (~1 MB): trim to the last 2000 lines when oversized.
if [ -f "$LOG_FILE" ]; then
  log_size="$(stat -c '%s' "$LOG_FILE" 2>/dev/null || stat -f '%z' "$LOG_FILE" 2>/dev/null || echo 0)"
  if [ "$log_size" -gt 1048576 ] 2>/dev/null; then
    tail -n 2000 "$LOG_FILE" > "$LOG_FILE.tmp" 2>/dev/null && mv "$LOG_FILE.tmp" "$LOG_FILE" || rm -f "$LOG_FILE.tmp"
  fi
fi

log() {
  local line
  line="[$(date -u '+%Y-%m-%dT%H:%M:%SZ')] uptime: $*"
  printf '%s\n' "$line"
  printf '%s\n' "$line" >> "$LOG_FILE" 2>/dev/null || true
}

# Never overlap with a previous (hung) run.
if command -v flock >/dev/null 2>&1; then
  exec 9>"$STATE_FILE.lock" 2>/dev/null || true
  if ! flock -n 9 2>/dev/null; then
    log "another uptime check is already running; skipping"
    exit 0
  fi
fi

FAILED=()
DETAILS=()

check_url() { # name url
  local name="$1" url="$2" code rc
  code="$(curl -sS --max-time "$TIMEOUT_SECONDS" --connect-timeout "$TIMEOUT_SECONDS" \
            -o /dev/null -w '%{http_code}' "$url" 2>/dev/null)"
  rc=$?
  if [ "$rc" -eq 0 ] && [ "$code" = "200" ]; then
    DETAILS+=("OK   $name $url -> HTTP 200")
  else
    FAILED+=("$name")
    if [ "$rc" -ne 0 ]; then
      DETAILS+=("FAIL $name $url -> curl exit $rc (timeout, refused, DNS, TLS, ...)")
    else
      DETAILS+=("FAIL $name $url -> HTTP $code (expected 200)")
    fi
  fi
}

check_disk() {
  local pct avail
  pct="$(df -P "$DISK_PATH" 2>/dev/null | awk 'NR==2 {gsub(/%/,"",$5); print $5}')"
  avail="$(df -Ph "$DISK_PATH" 2>/dev/null | awk 'NR==2 {print $4}')"
  case "$pct" in
    ''|*[!0-9]*)
      FAILED+=("disk")
      DETAILS+=("FAIL disk $DISK_PATH -> could not read df output")
      ;;
    *)
      if [ "$pct" -ge "$DISK_THRESHOLD_PCT" ]; then
        FAILED+=("disk")
        DETAILS+=("FAIL disk $DISK_PATH -> ${pct}% used (threshold ${DISK_THRESHOLD_PCT}%, ${avail:-?} available)")
      else
        DETAILS+=("OK   disk $DISK_PATH -> ${pct}% used (${avail:-?} available, threshold ${DISK_THRESHOLD_PCT}%)")
      fi
      ;;
  esac
}

check_services() {
  local svc state
  for svc in $SERVICES; do
    if ! command -v systemctl >/dev/null 2>&1; then
      FAILED+=("service:$svc")
      DETAILS+=("FAIL service:$svc -> systemctl not found")
      continue
    fi
    state="$(systemctl is-active "$svc" 2>/dev/null || true)"
    if [ "$state" = "active" ]; then
      DETAILS+=("OK   service:$svc -> active")
    else
      FAILED+=("service:$svc")
      DETAILS+=("FAIL service:$svc -> ${state:-unknown}")
    fi
  done
}

check_url "local_healthz" "$LOCAL_URL"
check_url "public_healthz" "$PUBLIC_URL"
check_disk
check_services

if [ "${#FAILED[@]}" -eq 0 ]; then
  SIGNATURE="ok"
else
  SIGNATURE="$(IFS=,; printf '%s' "${FAILED[*]}")"
fi

PREV=""
[ -f "$STATE_FILE" ] && PREV="$(head -n 1 "$STATE_FILE" 2>/dev/null || true)"

detail_block() { printf '%s\n' "${DETAILS[@]}"; }

for line in "${DETAILS[@]}"; do log "$line"; done
log "state: current=$SIGNATURE previous=${PREV:-<none>}$([ "$DRY_RUN" = "1" ] && printf ' (dry-run)')"

# Send one email via python3/smtplib, reading credentials from
# $SMTP_ENV_FILE. Subject/body/recipient arrive via the environment so
# nothing sensitive appears in argv. The password is scrubbed from any
# error text before it is printed.
send_email() { # subject body
  ALERT_SUBJECT="$1" ALERT_BODY="$2" ADMIN_EMAIL="$ADMIN_EMAIL" \
  SMTP_ENV_FILE="$SMTP_ENV_FILE" python3 - <<'PYEOF'
import os, smtplib, ssl, sys
from email.message import EmailMessage
from email.utils import parseaddr

def fail(msg):
    print("uptime: email failed: " + msg, file=sys.stderr)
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
print("uptime: email sent to %s" % os.environ["ADMIN_EMAIL"])
PYEOF
}

write_state() {
  local tmp="$STATE_FILE.tmp.$$"
  printf '%s\n' "$SIGNATURE" > "$tmp" && chmod 600 "$tmp" && mv "$tmp" "$STATE_FILE"
}

HOSTNAME_SHORT="$(hostname 2>/dev/null || echo unknown)"
NOW_UTC="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"

if [ "$TEST_ALERT" -eq 1 ]; then
  subject="[KudiCircle] TEST uptime alert (no action needed)"
  body="This is a TEST alert from deploy/uptime-alert.sh on $HOSTNAME_SHORT at $NOW_UTC.
It only proves SMTP alerting works; it does not mean anything is down.

Current checks:
$(detail_block)

State file was not changed. Real alerts are sent only when the set of
failing checks changes (one DOWN email, one RECOVERED email)."
  if [ "$DRY_RUN" = "1" ]; then
    log "dry-run: would send TEST email to $ADMIN_EMAIL (subject: $subject)"
    [ "$SIGNATURE" = "ok" ] && exit 0 || exit 1
  fi
  if send_email "$subject" "$body" >>"$LOG_FILE" 2>&1; then
    log "TEST alert email sent to $ADMIN_EMAIL"
    exit 0
  fi
  log "ERROR: TEST alert email could not be sent (see $LOG_FILE)"
  exit 1
fi

# Decide whether this run is a state change worth an email.
ALERT_KIND=""
if [ "$SIGNATURE" != "$PREV" ]; then
  if [ "$SIGNATURE" != "ok" ]; then
    ALERT_KIND="DOWN"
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
  [ "$SIGNATURE" = "ok" ] && exit 0 || exit 1
fi

if [ "$ALERT_KIND" = "DOWN" ]; then
  subject="[KudiCircle] DOWN: $SIGNATURE ($HOSTNAME_SHORT)"
  body="KudiCircle health checks are FAILING on $HOSTNAME_SHORT at $NOW_UTC.

Failing: $SIGNATURE
Previous state: ${PREV:-<none>}

Checks:
$(detail_block)

Public site: https://kudicircle.duckdns.org/
This email is sent once per state change; you will get one RECOVERED
email when all checks pass again. Log: $LOG_FILE"
else
  subject="[KudiCircle] RECOVERED: all checks passing ($HOSTNAME_SHORT)"
  body="KudiCircle health checks are passing again on $HOSTNAME_SHORT at $NOW_UTC.

Previous failing state: $PREV

Checks:
$(detail_block)

Public site: https://kudicircle.duckdns.org/
Log: $LOG_FILE"
fi

if [ "$DRY_RUN" = "1" ]; then
  log "dry-run: state change ${PREV:-<none>} -> $SIGNATURE; WOULD email $ADMIN_EMAIL (subject: $subject); state file untouched"
  [ "$SIGNATURE" = "ok" ] && exit 0 || exit 1
fi

if send_email "$subject" "$body" >>"$LOG_FILE" 2>&1; then
  log "$ALERT_KIND alert emailed to $ADMIN_EMAIL"
  write_state || log "ERROR: alert sent but could not write state file $STATE_FILE (may re-alert next run)"
else
  # Leave the state file unchanged so the next run retries the alert.
  log "ERROR: $ALERT_KIND alert email failed; state left as ${PREV:-<none>} so the next run retries (see $LOG_FILE)"
  exit 1
fi

[ "$SIGNATURE" = "ok" ] && exit 0 || exit 1
