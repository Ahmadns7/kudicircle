#!/usr/bin/env bash
# KudiCircle database restore: replace DATA_DIR/circle.db with a backup
# made by deploy/backup.sh (circle-YYYYMMDDTHHMMSSZ.db.gz; legacy
# uncompressed circle-YYYYMMDDTHHMMSSZ.db backups also work). See
# deploy/BACKUP.md for the full restore runbook.
#
# Usage:
#   deploy/restore.sh /path/to/circle-20261214T030000Z.db.gz
#
# Safety behaviour:
#   * The backup file is a required, explicit argument.
#   * If a <backup>.sha256 sidecar exists it is verified first, and a
#     .db.gz backup is decompressed to a temp file (gzip -t checked)
#     before anything else happens.
#   * The backup is integrity-checked before anything is touched
#     (sqlite3 CLI or python3; if neither exists the restore refuses
#     unless FORCE=1, and warns loudly).
#   * Refuses to run while a circle-server process is running, or while
#     the systemd unit $SERVICE_NAME is active. Stop the server first.
#   * Without FORCE=1 it asks for interactive confirmation (typing
#     RESTORE); in a non-interactive shell it refuses and explains.
#   * The current database (plus any -wal/-shm sidecars) is kept as
#     circle.db.pre-restore-<timestamp> in DATA_DIR before replacing it.
#     Delete that copy only after the restored server checks out.
#   * Stale circle.db-wal / circle.db-shm from the old database are
#     removed after being copied aside; leaving them would corrupt the
#     restored database.
#
# Environment:
#   DATA_DIR             Target data directory
#                        (default: ~/mercureal-chat/data)
#   FORCE=1              Skip the interactive confirmation (still refuses
#                        while the server process/unit is running)
#   SERVICE_NAME         systemd unit to check (default: mercureal-chat;
#                        set this to your real unit name if different)
#   SKIP_SERVICE_CHECK=1 Skip the process/unit running checks (only when
#                        you are certain the server is stopped some
#                        other way, e.g. restoring on a fresh machine)
#   AGE_IDENTITY_FILE    age identity (private key) file, required to
#                        restore a *.age backup. Keep it OFF the VM
#                        day-to-day; bring it only for a restore/drill.
#   BACKUP_PASSPHRASE_FILE / BACKUP_PASSPHRASE
#                        Passphrase for a *.enc (openssl) backup.
#
# Encrypted backups (circle-<timestamp>.db.gz.age / .db.gz.enc, made
# by deploy/backup.sh with BACKUP_ENCRYPTION set) are decrypted to a
# temp file first; checksum, integrity and confirmation checks then
# run exactly as for plaintext backups.
#
# This script restores the database only. Encrypted uploads archives
# decrypt the same way first, e.g.:
#   age -d -i "$AGE_IDENTITY_FILE" -o uploads-<timestamp>.tar.gz \
#       uploads-<timestamp>.tar.gz.age
# To also restore uploads, stop the server and extract the matching
# archives, e.g.:
#   tar -xzf ~/mercureal-chat/backups/uploads-<timestamp>.tar.gz \
#       -C ~/mercureal-chat/data
#   tar -xzf ~/mercureal-chat/backups/private_uploads-<timestamp>.tar.gz \
#       -C ~/mercureal-chat/data
set -euo pipefail
umask 077

DATA_DIR="${DATA_DIR:-$HOME/mercureal-chat/data}"
SERVICE_NAME="${SERVICE_NAME:-mercureal-chat}"
TARGET_DB="$DATA_DIR/circle.db"
TMP_DB=""
DECOMPRESSED=""
DECRYPTED=""
cleanup_tmps() { rm -f "$TMP_DB" "$DECOMPRESSED" "$DECRYPTED"; }
trap cleanup_tmps EXIT

log() { printf '[%s] restore: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*"; }
err() { printf '[%s] restore: ERROR: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >&2; }

if [ "$#" -ne 1 ]; then
  err "usage: $0 /path/to/circle-<timestamp>.db.gz"
  err "backups are usually in ~/mercureal-chat/backups (see deploy/backup.sh)"
  exit 2
fi
BACKUP_FILE="$1"
ORIG_BACKUP_FILE="$1"

if [ ! -f "$BACKUP_FILE" ]; then
  err "backup file not found: $BACKUP_FILE"
  exit 1
fi

# Never restore a file onto itself.
if command -v realpath >/dev/null 2>&1; then
  if [ "$(realpath -m "$BACKUP_FILE")" = "$(realpath -m "$TARGET_DB")" ]; then
    err "backup file is the live database ($TARGET_DB); refusing"
    exit 1
  fi
fi

# --- checksum sidecar + decompression ---------------------------------------
if [ -f "$BACKUP_FILE.sha256" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    if (cd "$(dirname "$BACKUP_FILE")" && sha256sum -c --quiet "$(basename "$BACKUP_FILE").sha256"); then
      log "checksum verified: $BACKUP_FILE.sha256"
    else
      err "checksum verification FAILED for $BACKUP_FILE; refusing to restore it."
      exit 1
    fi
  else
    log "WARNING: $BACKUP_FILE.sha256 exists but sha256sum is not installed; skipping checksum verification"
  fi
fi

# --- decryption (encrypted off-VM copies) -----------------------------------
case "$BACKUP_FILE" in
  *.age|*.enc)
    mkdir -p "$DATA_DIR"
    case "$BACKUP_FILE" in
      *.gz.age|*.gz.enc) DECRYPTED="$DATA_DIR/.circle.db.restore-dec.$$.gz" ;;
      *) DECRYPTED="$DATA_DIR/.circle.db.restore-dec.$$" ;;
    esac
    case "$BACKUP_FILE" in
      *.age)
        if ! command -v age >/dev/null 2>&1; then
          err "'age' is not installed; cannot decrypt $BACKUP_FILE"
          exit 1
        fi
        if [ -z "${AGE_IDENTITY_FILE:-}" ] || [ ! -f "$AGE_IDENTITY_FILE" ]; then
          err "set AGE_IDENTITY_FILE to the age identity (private key) file"
          err "that matches the recipient used at backup time."
          exit 1
        fi
        if ! age -d -i "$AGE_IDENTITY_FILE" -o "$DECRYPTED" "$BACKUP_FILE"; then
          err "age decryption FAILED for $BACKUP_FILE (wrong identity file?)"
          exit 1
        fi
        ;;
      *.enc)
        if ! command -v openssl >/dev/null 2>&1; then
          err "'openssl' is not installed; cannot decrypt $BACKUP_FILE"
          exit 1
        fi
        if [ -n "${BACKUP_PASSPHRASE_FILE:-}" ]; then
          PASS_ARG="file:$BACKUP_PASSPHRASE_FILE"
        elif [ -n "${BACKUP_PASSPHRASE:-}" ]; then
          PASS_ARG="env:BACKUP_PASSPHRASE"
        else
          err "set BACKUP_PASSPHRASE_FILE (preferred) or BACKUP_PASSPHRASE"
          err "to the passphrase used at backup time."
          exit 1
        fi
        if ! openssl enc -d -aes-256-cbc -pbkdf2 -iter 600000 \
             -in "$BACKUP_FILE" -out "$DECRYPTED" -pass "$PASS_ARG"; then
          err "openssl decryption FAILED for $BACKUP_FILE (wrong passphrase?)"
          exit 1
        fi
        ;;
    esac
    chmod 600 "$DECRYPTED"
    log "decrypted $ORIG_BACKUP_FILE -> temp file for integrity check"
    BACKUP_FILE="$DECRYPTED"
    ;;
esac

case "$BACKUP_FILE" in
  *.gz)
    if ! command -v gzip >/dev/null 2>&1; then
      err "gzip not found; cannot decompress $BACKUP_FILE"
      exit 1
    fi
    mkdir -p "$DATA_DIR"
    DECOMPRESSED="$DATA_DIR/.circle.db.restore-gz.$$"
    if ! gzip -dc "$BACKUP_FILE" > "$DECOMPRESSED"; then
      err "gzip decompression FAILED for $BACKUP_FILE; refusing to restore it."
      exit 1
    fi
    chmod 600 "$DECOMPRESSED"
    log "decompressed $BACKUP_FILE -> temp file for integrity check"
    BACKUP_FILE="$DECOMPRESSED"
    ;;
esac

# --- integrity check of the backup -----------------------------------------
# Returns 0 = ok, 1 = check ran and failed, 2 = no tool available to check.
integrity_check() {
  local file="$1" result rc=2
  # Opening a WAL-mode database read-only can create -wal/-shm sidecars
  # next to it; remember which existed so we only remove ones we created.
  local had_wal=0 had_shm=0
  [ -e "$file-wal" ] && had_wal=1
  [ -e "$file-shm" ] && had_shm=1
  if command -v sqlite3 >/dev/null 2>&1; then
    if result="$(sqlite3 -readonly "$file" 'PRAGMA integrity_check;' 2>&1)" \
       && [ "$result" = "ok" ]; then
      rc=0
    else
      err "integrity_check output: $result"
      rc=1
    fi
  elif command -v python3 >/dev/null 2>&1; then
    if result="$(python3 - "$file" <<'PYEOF' 2>&1
import sqlite3, sys
from urllib.parse import quote
path = sys.argv[1]
con = sqlite3.connect("file:" + quote(path) + "?mode=ro", uri=True)
try:
    rows = [r[0] for r in con.execute("PRAGMA integrity_check")]
finally:
    con.close()
print("\n".join(rows))
PYEOF
)" && [ "$result" = "ok" ]; then
      rc=0
    else
      err "integrity_check output: $result"
      rc=1
    fi
  fi
  [ "$had_wal" -eq 0 ] && rm -f "$file-wal"
  [ "$had_shm" -eq 0 ] && rm -f "$file-shm"
  return "$rc"
}

set +e
integrity_check "$BACKUP_FILE"
CHECK_RC=$?
set -e
case "$CHECK_RC" in
  0)
    log "backup integrity_check: ok ($BACKUP_FILE)"
    ;;
  2)
    if [ "${FORCE:-}" != "1" ]; then
      err "no sqlite3 CLI or python3 to integrity-check $BACKUP_FILE."
      err "Install one, or re-run with FORCE=1 to restore unverified."
      exit 1
    fi
    log "WARNING: restoring WITHOUT integrity verification (FORCE=1)"
    ;;
  *)
    err "integrity_check FAILED for $BACKUP_FILE; refusing to restore it."
    exit 1
    ;;
esac

# --- refuse while the server is running ------------------------------------
if [ "${SKIP_SERVICE_CHECK:-}" != "1" ]; then
  if command -v pgrep >/dev/null 2>&1 && pgrep -x circle-server >/dev/null 2>&1; then
    err "a circle-server process is running. Stop it first, e.g.:"
    err "  sudo systemctl stop $SERVICE_NAME"
    err "(set SERVICE_NAME if your unit has a different name, or"
    err " SKIP_SERVICE_CHECK=1 only if you are sure it is stopped)"
    exit 1
  fi
  if command -v systemctl >/dev/null 2>&1 \
     && systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
    err "systemd unit '$SERVICE_NAME' is active. Stop it first:"
    err "  sudo systemctl stop $SERVICE_NAME"
    exit 1
  fi
else
  log "WARNING: SKIP_SERVICE_CHECK=1; not checking for a running server"
fi

# --- confirmation ------------------------------------------------------------
log "about to replace $TARGET_DB"
log "         with backup $ORIG_BACKUP_FILE"
if [ "${FORCE:-}" != "1" ]; then
  if [ -t 0 ]; then
    printf 'restore: type RESTORE to continue: '
    read -r answer
    if [ "$answer" != "RESTORE" ]; then
      err "confirmation not given; nothing changed"
      exit 1
    fi
  else
    err "non-interactive shell and FORCE is not 1; refusing."
    err "Stop the server, then re-run with FORCE=1 to confirm, e.g.:"
    err "  sudo systemctl stop $SERVICE_NAME"
    err "  FORCE=1 $0 $BACKUP_FILE"
    err "  sudo systemctl start $SERVICE_NAME"
    exit 1
  fi
fi

mkdir -p "$DATA_DIR"
TIMESTAMP="$(date -u '+%Y%m%dT%H%M%SZ')"

# --- keep a pre-restore copy -------------------------------------------------
if [ -f "$TARGET_DB" ]; then
  PRE_RESTORE="$TARGET_DB.pre-restore-$TIMESTAMP"
  cp "$TARGET_DB" "$PRE_RESTORE"
  chmod 600 "$PRE_RESTORE"
  log "pre-restore copy: $PRE_RESTORE"
  for sidecar in "$TARGET_DB-wal" "$TARGET_DB-shm"; do
    if [ -f "$sidecar" ]; then
      cp "$sidecar" "$sidecar.pre-restore-$TIMESTAMP"
      chmod 600 "$sidecar.pre-restore-$TIMESTAMP"
      log "pre-restore copy: $sidecar.pre-restore-$TIMESTAMP"
    fi
  done
else
  log "no existing database at $TARGET_DB; nothing to keep aside"
fi

# --- install the backup ------------------------------------------------------
TMP_DB="$DATA_DIR/.circle.db.restore.$$"
cp "$BACKUP_FILE" "$TMP_DB"
chmod 600 "$TMP_DB"
# Sidecars belong to the old database; they must not survive the swap.
rm -f "$TARGET_DB-wal" "$TARGET_DB-shm"
mv "$TMP_DB" "$TARGET_DB"
TMP_DB=""
log "restored: $TARGET_DB"

# Verify what we just installed (best effort; already checked pre-copy).
set +e
integrity_check "$TARGET_DB"
CHECK_RC=$?
set -e
if [ "$CHECK_RC" -eq 0 ]; then
  log "restored database integrity_check: ok"
elif [ "$CHECK_RC" -eq 1 ]; then
  err "restored database FAILED integrity_check."
  err "The pre-restore copy is still in $DATA_DIR; do not start the"
  err "server until you have investigated or restored another backup."
  exit 1
fi

log "done. Next steps:"
log "  1. (optional) extract matching uploads/private_uploads archives"
log "  2. sudo systemctl start $SERVICE_NAME"
log "  3. deploy/healthcheck.sh   # expect /healthz and /readyz OK"
log "  4. once verified, delete the .pre-restore-$TIMESTAMP copies"
