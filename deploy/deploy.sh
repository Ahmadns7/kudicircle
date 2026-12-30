#!/usr/bin/env bash
# KudiCircle deploy (runs ON the VM): install a release tarball,
# restart, smoke-test, and roll back ONCE automatically if smoke fails.
#
# Tarball layout (build it like this; .tar.gz / .tgz / .tar):
#   circle-server        Go binary at the tarball ROOT
#   dist/index.html      built frontend (dist/ at root), OR
#   web/dist/index.html  same thing under web/ -- both accepted
# Optional sidecar: <tarball>.sha256 next to the tarball; if present
# its first field must match the tarball's sha256 or deploy aborts
# before touching anything.
#
# Usage:
#   deploy/deploy.sh <tarball> [--dry-run]
#   deploy/deploy.sh --dry-run <tarball>
#
# --dry-run validates the tarball contents (circle-server +
# dist/index.html present, sha256 sidecar if any) and prints the plan.
# It changes NOTHING: no lock, no backup, no extraction left behind.
#
# Real run, in order:
#   1. flock $APP_DIR/.deploy.lock (a second deploy refuses to start)
#   2. preflight: disk space for staging+snapshots, disk < 90% used,
#      RAM available reported (warns < 100MiB; restart frees the old
#      process, so low RAM alone does not abort)
#   3. sha256 sidecar verify (if present)
#   4. online DB backup via python3 sqlite3 backup API to
#      backups/circle-pre-deploy-<ts>.db.gz (WAL-safe; NEVER cp the live
#      DB) + integrity_check. Failure aborts before any change.
#   5. snapshot current circle-server -> circle-server.prev-<ts> and
#      $DIST_TARGET -> $DIST_TARGET.prev-<ts> (whichever exist)
#   6. install binary by atomic rename; swap dist via dist.new-<ts>
#      rename (old dist renamed aside, new renamed in, old deleted)
#   7. systemctl restart $SERVICE (falls back to sudo -n systemctl
#      if plain systemctl is refused; set SYSTEMCTL to override)
#   8. deploy/smoke.sh $SMOKE_BASE (default http://127.0.0.1:8080)
#   9. smoke FAIL -> restore prev binary+dist ONCE, restart, re-smoke,
#      print an ALERT line, exit non-zero either way. The failed dist
#      is kept as $DIST_TARGET.failed-<ts> for inspection.
#      The DATABASE IS NEVER RESTORED by this script: a bad deploy
#      must not rewind live money/users. The pre-deploy DB backup is
#      for a human decision only (see deploy/BACKUP.md / restore.sh).
#  10. prune prev snapshot sets, keep newest $KEEP_PREV (default 3)
#
# Environment: APP_DIR (default ~/mercureal-chat), SERVICE
# (mercureal-chat), DB_PATH ($APP_DIR/data/circle.db), BACKUP_DIR
# ($APP_DIR/backups), SMOKE_BASE, SMOKE_SCRIPT (default: smoke.sh next
# to this script, else $APP_DIR/deploy/smoke.sh), SYSTEMCTL, DIST_TARGET,
# KEEP_PREV (3).
#
# Exit codes: 0 deployed+smoke ok (or dry-run valid), 1 deploy failed
# (rolled back if possible), 2 bad usage / invalid tarball / preflight
# refusal before any change.
set -uo pipefail
umask 077

APP_DIR="${APP_DIR:-$HOME/mercureal-chat}"
SERVICE="${SERVICE:-mercureal-chat}"
DB_PATH="${DB_PATH:-$APP_DIR/data/circle.db}"
BACKUP_DIR="${BACKUP_DIR:-$APP_DIR/backups}"
# Live frontend dir: systemd WEB_DIR on the VM is $APP_DIR/dist, while
# a dev checkout serves web/dist. Prefer an existing $APP_DIR/dist,
# else web/dist; DIST_TARGET overrides. Installing into the wrong
# one would smoke-pass the OLD frontend, so this must match WEB_DIR.
if [ -n "${DIST_TARGET:-}" ]; then
  :
elif [ -d "$APP_DIR/dist" ]; then
  DIST_TARGET="$APP_DIR/dist"
else
  DIST_TARGET="$APP_DIR/web/dist"
fi
SMOKE_BASE="${SMOKE_BASE:-http://127.0.0.1:8080}"
SYSTEMCTL="${SYSTEMCTL:-systemctl}"
KEEP_PREV="${KEEP_PREV:-3}"
SCRIPT_DIR="$(cd "$(dirname "$0")" 2>/dev/null && pwd || echo "$APP_DIR/deploy")"
SMOKE_SCRIPT="${SMOKE_SCRIPT:-}"
if [ -z "$SMOKE_SCRIPT" ]; then
  if [ -f "$SCRIPT_DIR/smoke.sh" ]; then SMOKE_SCRIPT="$SCRIPT_DIR/smoke.sh"
  else SMOKE_SCRIPT="$APP_DIR/deploy/smoke.sh"; fi
fi

TARBALL=""
DRY_RUN=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help) sed -n '2,55p' "$0"; exit 0 ;;
    -*) printf 'deploy: unknown option: %s (try --help)\n' "$arg" >&2; exit 2 ;;
    *)
      if [ -n "$TARBALL" ]; then
        printf 'deploy: exactly one tarball expected\n' >&2; exit 2
      fi
      TARBALL="$arg" ;;
  esac
done
[ -n "$TARBALL" ] || { printf 'deploy: usage: %s <tarball> [--dry-run]\n' "$0" >&2; exit 2; }
case "$KEEP_PREV" in
  ''|*[!0-9]*) printf 'deploy: KEEP_PREV must be a non-negative integer\n' >&2; exit 2 ;;
esac
[ -f "$TARBALL" ] || { printf 'deploy: FAIL tarball not found: %s\n' "$TARBALL" >&2; exit 2; }
command -v tar >/dev/null 2>&1 || { printf 'deploy: FAIL tar not found\n' >&2; exit 2; }
# Absolute tarball path: later steps cd around.
TARBALL="$(cd "$(dirname "$TARBALL")" && pwd)/$(basename "$TARBALL")"

log()  { printf '[%s] deploy: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*"; }
err()  { printf '[%s] deploy: ERROR: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >&2; }
alert() { printf 'ALERT deploy: %s\n' "$*" >&2; }

# --- tarball validation (shared by dry-run and real run) ---
# Sets DIST_PREFIX to "dist" or "web/dist" as found in the tarball.
DIST_PREFIX=""
validate_tarball() {
  local listing
  if ! listing="$(tar -tf "$TARBALL" 2>/dev/null)"; then
    err "cannot list tarball (corrupt or not a tar archive): $TARBALL"
    return 1
  fi
  # Reject absolute paths and .. traversal outright.
  if printf '%s\n' "$listing" | grep -qE '^/|\.\./|/\.\.$'; then
    err "tarball contains absolute or .. paths; refusing"
    return 1
  fi
  # Normalise a leading ./ for matching.
  local norm
  norm="$(printf '%s\n' "$listing" | sed 's|^\./||')"
  if ! printf '%s\n' "$norm" | grep -qx 'circle-server'; then
    err "tarball has no circle-server at its root (layout: circle-server + dist/ or web/dist/)"
    return 1
  fi
  if printf '%s\n' "$norm" | grep -qx 'dist/index.html'; then
    DIST_PREFIX="dist"
  elif printf '%s\n' "$norm" | grep -qx 'web/dist/index.html'; then
    DIST_PREFIX="web/dist"
  else
    err "tarball has no dist/index.html (or web/dist/index.html)"
    return 1
  fi
  return 0
}

verify_sidecar() {
  local sidecar="$TARBALL.sha256" expected actual
  if [ ! -f "$sidecar" ]; then
    log "no sha256 sidecar ($sidecar); skipping checksum verify"
    return 0
  fi
  command -v sha256sum >/dev/null 2>&1 || { err "sha256sum not found but sidecar exists"; return 1; }
  expected="$(awk 'NR==1 {print $1}' "$sidecar")"
  actual="$(sha256sum "$TARBALL" | awk '{print $1}')"
  if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
    err "sha256 mismatch: sidecar=$expected actual=$actual -- refusing to deploy"
    return 1
  fi
  log "sha256 sidecar verified"
  return 0
}

if ! validate_tarball; then exit 2; fi

TS="$(date -u '+%Y%m%dT%H%M%SZ')"

if [ "$DRY_RUN" = "1" ]; then
  verify_sidecar || exit 2
  log "dry-run: tarball OK: $(basename "$TARBALL") (circle-server + $DIST_PREFIX/index.html)"
  log "dry-run plan (nothing will be changed):"
  log "  1. flock $APP_DIR/.deploy.lock; preflight disk/RAM"
  log "  2. online DB backup -> $BACKUP_DIR/circle-pre-deploy-$TS.db.gz (sqlite backup API, never cp live WAL)"
  log "  3. snapshot $APP_DIR/circle-server -> circle-server.prev-$TS; $DIST_TARGET -> $DIST_TARGET.prev-$TS"
  log "  4. atomic-install new circle-server; rename-swap $DIST_PREFIX -> $DIST_TARGET"
  log "  5. $SYSTEMCTL restart $SERVICE; smoke: $SMOKE_SCRIPT $SMOKE_BASE"
  log "  6. on smoke FAIL: restore prev binary+dist ONCE, restart, re-smoke, ALERT, exit non-zero; DB never restored"
  log "  7. prune prev snapshot sets, keep newest $KEEP_PREV"
  exit 0
fi

# --- real run ---
[ -d "$APP_DIR" ] || { err "APP_DIR not found: $APP_DIR"; exit 2; }
command -v python3 >/dev/null 2>&1 || { err "python3 not found (needed for WAL-safe DB backup)"; exit 2; }
[ -f "$SMOKE_SCRIPT" ] || { err "smoke script not found: $SMOKE_SCRIPT (set SMOKE_SCRIPT)"; exit 2; }

if command -v flock >/dev/null 2>&1; then
  exec 9>"$APP_DIR/.deploy.lock" || { err "cannot open $APP_DIR/.deploy.lock"; exit 2; }
  if ! flock -n 9; then
    err "another deploy holds $APP_DIR/.deploy.lock; refusing to run concurrently"
    exit 2
  fi
else
  err "flock not found; refusing to deploy without a lock"
  exit 2
fi

# Preflight disk/RAM.
tarball_bytes="$(stat -c '%s' "$TARBALL" 2>/dev/null || stat -f '%z' "$TARBALL" 2>/dev/null || echo 0)"
disk_pct="$(df -P "$APP_DIR" 2>/dev/null | awk 'NR==2 {gsub(/%/,"",$5); print $5}')"
avail_kib="$(df -Pk "$APP_DIR" 2>/dev/null | awk 'NR==2 {print $4}')"
case "$disk_pct" in
  ''|*[!0-9]*) err "could not read df for $APP_DIR"; exit 2 ;;
esac
if [ "$disk_pct" -ge 90 ]; then
  err "disk ${disk_pct}% used on $APP_DIR (>= 90%); free space before deploying"
  exit 2
fi
# Need roughly: staging extract + prev snapshots + DB backup. Require
# tarball*4 + 256MiB free as a floor.
need_kib=$(( tarball_bytes / 1024 * 4 + 262144 ))
case "$avail_kib" in
  ''|*[!0-9]*) err "could not read free space for $APP_DIR"; exit 2 ;;
esac
if [ "$avail_kib" -lt "$need_kib" ]; then
  err "only $((avail_kib/1024))MiB free on $APP_DIR, need ~$((need_kib/1024))MiB for staging+snapshots+DB backup"
  exit 2
fi
ram_mib=""
if [ -r /proc/meminfo ]; then
  ram_kib="$(awk '/^MemAvailable:/ {print $2; exit}' /proc/meminfo)"
  case "$ram_kib" in ''|*[!0-9]*) : ;; *) ram_mib=$((ram_kib / 1024)) ;; esac
fi
log "preflight: disk ${disk_pct}% used, $((avail_kib/1024))MiB free, RAM available ${ram_mib:-unknown}MiB"
if [ -n "$ram_mib" ] && [ "$ram_mib" -lt 100 ]; then
  log "WARNING: RAM available ${ram_mib}MiB (<100MiB, no swap); proceeding -- restart frees the old process, but watch smoke"
fi

verify_sidecar || exit 2

STAGE="$(mktemp -d "$APP_DIR/.deploy-stage-$TS.XXXXXX")" || { err "cannot create staging dir in $APP_DIR"; exit 1; }
cleanup_stage() { rm -rf "$STAGE"; }
trap cleanup_stage EXIT

log "extracting $(basename "$TARBALL") to staging"
if ! tar -xf "$TARBALL" -C "$STAGE"; then
  err "tar extract failed; nothing changed"
  exit 1
fi
# Layout was validated from the listing; re-check on disk (symlink tricks).
if [ ! -f "$STAGE/circle-server" ] || [ -L "$STAGE/circle-server" ]; then
  err "staged circle-server missing or a symlink; nothing changed"; exit 1
fi
if [ ! -f "$STAGE/$DIST_PREFIX/index.html" ]; then
  err "staged $DIST_PREFIX/index.html missing; nothing changed"; exit 1
fi
chmod +x "$STAGE/circle-server" || { err "cannot chmod +x staged binary"; exit 1; }

# Online DB backup (WAL-safe) BEFORE touching binary/dist.
mkdir -p "$BACKUP_DIR" && chmod 700 "$BACKUP_DIR" 2>/dev/null || true
DB_BACKUP="$BACKUP_DIR/circle-pre-deploy-$TS.db.gz"
if [ -f "$DB_PATH" ]; then
  log "online DB backup -> $DB_BACKUP (sqlite backup API)"
  if ! DB_PATH="$DB_PATH" DB_BACKUP="$DB_BACKUP" python3 - <<'PYEOF'
import os, sqlite3, sys
src = sqlite3.connect("file:%s?mode=ro" % os.environ["DB_PATH"], uri=True,
                      timeout=30)
dst = sqlite3.connect(os.environ["DB_BACKUP"] + ".tmp")
try:
    src.backup(dst)
    result = dst.execute("PRAGMA integrity_check").fetchone()[0]
finally:
    dst.close(); src.close()
if result != "ok":
    print("integrity_check: %s" % result, file=sys.stderr)
    sys.exit(1)
PYEOF
  then
    err "pre-deploy DB backup failed; aborting before any change"
    rm -f "$DB_BACKUP" "$DB_BACKUP.tmp"
    exit 1
  fi
  gzip -c "$DB_BACKUP.tmp" > "$DB_BACKUP" && rm -f "$DB_BACKUP.tmp" || { err "gzip pre-deploy backup failed"; rm -f "$DB_BACKUP" "$DB_BACKUP.tmp"; exit 1; }
  chmod 600 "$DB_BACKUP" 2>/dev/null || true
  # Encrypt when an age recipient is configured (public key only on VM;
  # MercuReal places it in deploy env himself, never in chat/PR).
  if [ -n "${AGE_RECIPIENT:-}" ] && command -v age >/dev/null 2>&1; then
    age -r "$AGE_RECIPIENT" -o "$DB_BACKUP.age" "$DB_BACKUP" && rm -f "$DB_BACKUP" && DB_BACKUP="$DB_BACKUP.age" && chmod 600 "$DB_BACKUP"
    log "pre-deploy snapshot encrypted: $DB_BACKUP"
  else
    log "WARNING: AGE_RECIPIENT not set; pre-deploy snapshot is gzipped+0600 only, not encrypted"
  fi
  # Rotate compressed pre-deploy snapshots: keep newest 3.
  ls -t "$BACKUP_DIR"/circle-pre-deploy-*.db.gz "$BACKUP_DIR"/circle-pre-deploy-*.db.gz.age 2>/dev/null | tail -n +4 | while IFS= read -r old; do rm -f "$old"; log "rotated pre-deploy snapshot: $old"; done
else
  log "WARNING: no DB at $DB_PATH; skipping pre-deploy DB backup"
  DB_BACKUP="(none)"
fi

# Snapshot current binary + dist.
PREV_BIN=""; PREV_DIST=""
if [ -f "$APP_DIR/circle-server" ]; then
  PREV_BIN="$APP_DIR/circle-server.prev-$TS"
  cp -a "$APP_DIR/circle-server" "$PREV_BIN" || { err "snapshot of current binary failed; aborting"; exit 1; }
  log "snapshot: $PREV_BIN"
fi
mkdir -p "$(dirname "$DIST_TARGET")"
if [ -d "$DIST_TARGET" ]; then
  PREV_DIST="$DIST_TARGET.prev-$TS"
  cp -a "$DIST_TARGET" "$PREV_DIST" || { err "snapshot of current dist failed; aborting"; exit 1; }
  log "snapshot: $PREV_DIST"
fi

install_binary() { # src
  local tmp="$APP_DIR/.circle-server.new-$TS.$$"
  cp -a "$1" "$tmp" && chmod +x "$tmp" && mv -f "$tmp" "$APP_DIR/circle-server"
}
install_dist() { # srcdir
  local new="$DIST_TARGET.new-$TS.$$" old="$DIST_TARGET.old-$TS.$$"
  rm -rf "$new" "$old"
  cp -a "$1" "$new" || return 1
  if [ -d "$DIST_TARGET" ]; then
    mv "$DIST_TARGET" "$old" || { rm -rf "$new"; return 1; }
  fi
  if ! mv "$new" "$DIST_TARGET"; then
    # Put the old dist back if the swap-in failed.
    [ -d "$old" ] && mv "$old" "$DIST_TARGET"
    rm -rf "$new"
    return 1
  fi
  rm -rf "$old"
  return 0
}
restart_service() {
  if $SYSTEMCTL restart "$SERVICE" 2>/dev/null; then return 0; fi
  log "$SYSTEMCTL restart refused; retrying with sudo -n"
  sudo -n $SYSTEMCTL restart "$SERVICE"
}
run_smoke() {
  log "smoke: bash $SMOKE_SCRIPT $SMOKE_BASE"
  SERVICE="$SERVICE" bash "$SMOKE_SCRIPT" "$SMOKE_BASE"
}

log "installing new binary (atomic rename) + dist (rename swap)"
if ! install_binary "$STAGE/circle-server"; then
  err "binary install failed; previous binary still in place, service not restarted"
  exit 1
fi
if ! install_dist "$STAGE/$DIST_PREFIX"; then
  err "dist install failed after binary swap; restoring prev binary"
  [ -n "$PREV_BIN" ] && install_binary "$PREV_BIN"
  alert "deploy $TS failed during dist install; prev binary restored, service NOT restarted, DB untouched (backup: $DB_BACKUP)"
  exit 1
fi

deploy_failed=0
if ! restart_service; then
  err "restart of $SERVICE failed"
  deploy_failed=1
elif ! run_smoke; then
  err "smoke failed after deploy"
  deploy_failed=1
fi

if [ "$deploy_failed" -eq 1 ]; then
  if [ -z "$PREV_BIN" ] && [ -z "$PREV_DIST" ]; then
    alert "deploy $TS FAILED smoke/restart and there is NO previous snapshot to roll back to (first deploy?). New binary/dist left in place. DB NOT restored (pre-deploy backup: $DB_BACKUP). Manual intervention needed."
    exit 1
  fi
  log "rolling back ONCE to prev snapshot $TS (DB is never restored)"
  # Keep the failed dist for inspection before overwriting it.
  if [ -d "$DIST_TARGET" ]; then
    mv "$DIST_TARGET" "$DIST_TARGET.failed-$TS" 2>/dev/null || true
  fi
  rollback_ok=1
  if [ -n "$PREV_BIN" ]; then
    install_binary "$PREV_BIN" || rollback_ok=0
  fi
  if [ -n "$PREV_DIST" ]; then
    install_dist "$PREV_DIST" || rollback_ok=0
  fi
  if [ "$rollback_ok" -eq 1 ] && restart_service && run_smoke; then
    alert "deploy $TS FAILED; rolled back to previous binary+dist and re-smoke PASSED. Site is on the old version. Failed dist kept at $DIST_TARGET.failed-$TS. DB NOT restored (pre-deploy backup: $DB_BACKUP)."
  else
    alert "deploy $TS FAILED and rollback/re-smoke ALSO FAILED. Site may be down or on a broken build. Prev snapshot: ${PREV_BIN:-none} ${PREV_DIST:-none}. DB NOT restored (pre-deploy backup: $DB_BACKUP). Manual intervention needed NOW: systemctl status $SERVICE; journalctl -u $SERVICE -n 100"
  fi
  exit 1
fi

# Prune prev snapshot sets: only deploy-created ISO-timestamp stamps
# (legacy labelled snapshots like prev-seo are never touched), keep
# newest KEEP_PREV, and never prune the snapshot just created.
prune_prev() {
  local stamps stamp count=0
  stamps="$(ls -1 "$APP_DIR" 2>/dev/null | sed -n 's/^circle-server\.prev-//p' \
    | grep -E '^[0-9]{8}T[0-9]{6}Z$' | sort -ru)"
  for stamp in $stamps; do
    count=$((count + 1))
    if [ "$count" -gt "$KEEP_PREV" ] && [ "$stamp" != "$TS" ]; then
      rm -f "$APP_DIR/circle-server.prev-$stamp"
      rm -rf "$DIST_TARGET.prev-$stamp"
      log "pruned prev snapshot $stamp (keep newest $KEEP_PREV)"
    fi
  done
}
prune_prev

log "deploy OK: $(basename "$TARBALL") live, smoke passed"
log "rollback if needed later: cp -a circle-server.prev-$TS .circle-server.new && mv .circle-server.new circle-server; swap $DIST_TARGET.prev-$TS in; $SYSTEMCTL restart $SERVICE"
log "pre-deploy DB backup (human use only, never auto-restored): $DB_BACKUP"
exit 0
