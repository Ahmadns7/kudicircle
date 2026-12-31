#!/bin/sh
# KudiCircle weekly security audit — READ-ONLY, flag-only.
# Runs deploy/security-audit.py against the live site and a shallow
# clone of the public repo. Emails MercuReal ONLY when high findings
# exist (script exit 2). Never exploits, bans, freezes, or moves money.
# Fixes go through PR + MercuReal approval.
set -u

APP_DIR="${APP_DIR:-/home/ubuntu/mercureal-chat}"
REPO_DIR="${SECURITY_AUDIT_REPO:-$APP_DIR/security-audit-repo}"
REPORT_DIR="${SECURITY_AUDIT_REPORTS:-$APP_DIR/security-audit-reports}"
ADMIN_EMAIL="${ADMIN_EMAIL:-sadiqahmadnasir7@gmail.com}"
SMTP_ENV_FILE="${SMTP_ENV_FILE:-$APP_DIR/smtp.env}"
REPO_URL="${SECURITY_AUDIT_REPO_URL:-https://github.com/Ahmadns7/kudicircle.git}"

mkdir -p "$REPORT_DIR"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
REPORT="$REPORT_DIR/security-audit-$STAMP.md"
LOG="$REPORT_DIR/security-audit.log"

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*" | tee -a "$LOG"; }

# Refresh the source clone (public repo, shallow). Failure is not fatal:
# fall back to live-only checks rather than false "guard not found" noise.
REPO_ARGS="--repo $REPO_DIR"
if [ -d "$REPO_DIR/.git" ]; then
  if ! git -C "$REPO_DIR" pull --ff-only --quiet >>"$LOG" 2>&1; then
    log "WARN repo pull failed; auditing existing clone"
  fi
else
  if ! git clone --depth 1 --quiet "$REPO_URL" "$REPO_DIR" >>"$LOG" 2>&1; then
    log "WARN repo clone failed; live-only audit"
    REPO_ARGS="--skip-repo"
  fi
fi

# shellcheck disable=SC2086
python3 "$APP_DIR/deploy/security-audit.py" $REPO_ARGS --out "$REPORT" >/dev/null
RC=$?

# Keep the newest 12 weekly reports.
ls -1t "$REPORT_DIR"/security-audit-*.md 2>/dev/null | tail -n +13 | while read -r old; do
  rm -f "$old"
done

if [ "$RC" -eq 0 ]; then
  log "OK no high findings; report $REPORT"
  exit 0
fi

if [ "$RC" -ne 2 ]; then
  log "ERROR security-audit.py exited $RC; report $REPORT"
  exit "$RC"
fi

# High findings: email alert (SMTP settings from $SMTP_ENV_FILE, same
# pattern as synthetic-check.sh; password never logged or printed).
log "HIGH findings present; alerting $ADMIN_EMAIL; report $REPORT"
ALERT_REPORT="$REPORT" ADMIN_EMAIL="$ADMIN_EMAIL" SMTP_ENV_FILE="$SMTP_ENV_FILE" python3 - <<'PYEOF'
import os, smtplib, ssl, sys
from email.message import EmailMessage

def fail(msg):
    print("security-audit: email failed: " + msg, file=sys.stderr)
    sys.exit(1)

env = {}
try:
    with open(os.environ["SMTP_ENV_FILE"], encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                k, v = line.split("=", 1)
                env[k.strip()] = v.strip().strip('"').strip("'")
except OSError as exc:
    fail("cannot read SMTP env file: %s" % exc)

host = env.get("SMTP_HOST", "")
user = env.get("SMTP_USER", "")
password = env.get("SMTP_PASS", "")
sender = env.get("SMTP_FROM", "") or user
try:
    port = int(env.get("SMTP_PORT", "587") or "587")
except ValueError:
    fail("SMTP_PORT is not a number")
if not (host and user and password):
    fail("SMTP_HOST/SMTP_USER/SMTP_PASS missing in SMTP env file")

try:
    with open(os.environ["ALERT_REPORT"], encoding="utf-8") as fh:
        report = fh.read()
except OSError:
    report = "(report file unreadable on VM)"

high = [ln for ln in report.splitlines() if "**[HIGH]**" in ln]
body = (
    "KudiCircle weekly security audit found HIGH findings.\n"
    "Read-only, flag-only: nothing was exploited, banned, frozen, or moved.\n"
    "Fixes go through PR + your approval.\n\n"
    + ("\n".join(high) if high else "(see full report below)")
    + "\n\nFull report (also on VM):\n\n" + report
)

msg = EmailMessage()
msg["From"] = sender
msg["To"] = os.environ["ADMIN_EMAIL"]
msg["Subject"] = "[KudiCircle] Security audit: HIGH findings"
msg.set_content(body)

ctx = ssl.create_default_context()
try:
    if port == 465:
        with smtplib.SMTP_SSL(host, port, timeout=30, context=ctx) as server:
            server.login(user, password)
            server.send_message(msg)
    else:
        with smtplib.SMTP(host, port, timeout=30) as server:
            server.starttls(context=ctx)
            server.login(user, password)
            server.send_message(msg)
except Exception as exc:  # noqa: BLE001 - report, never leak credentials
    fail(str(exc)[:300])
print("security-audit: alert email sent to %s" % os.environ["ADMIN_EMAIL"])
PYEOF
EMAIL_RC=$?
if [ "$EMAIL_RC" -ne 0 ]; then
  log "ERROR alert email failed rc=$EMAIL_RC"
  exit "$EMAIL_RC"
fi
# High findings were found and alerted: exit 2 so systemd/journal show it.
exit 2
