#!/usr/bin/env bash
# KudiCircle daily backup: WAL-safe SQLite online backup, gzipped, with
# a SHA-256 checksum sidecar, plus uploads archives. See deploy/BACKUP.md.
#
# Output files (timestamped UTC, mode 0600):
#   circle-YYYYMMDDTHHMMSSZ.db.gz            gzipped database backup
#   circle-YYYYMMDDTHHMMSSZ.db.gz.sha256     checksum sidecar
#   uploads-YYYYMMDDTHHMMSSZ.tar.gz[.sha256]
#   private_uploads-YYYYMMDDTHHMMSSZ.tar.gz[.sha256]
#
# Environment:
#   DATA_DIR         Directory holding circle.db, uploads/, private_uploads/
#                    (default: ~/mercureal-chat/data)
#   BACKUP_DIR       Where backups are written
#                    (default: ~/mercureal-chat/backups)
#   RETENTION_COUNT  Keep this many newest backup sets, delete older ones
#                    (default: 14; 0 keeps everything)
#   RETENTION_DAYS   Optional extra age limit in days; unset (default)
#                    means count-based rotation only. When set, backups
#                    older than this are also deleted.
#   DB_PATH          Database file (default: $DATA_DIR/circle.db)
#   STOPPED_COPY=1   Last-resort fallback: assert the server is stopped and
#                    plain-copy the DB. Only used when neither the sqlite3
#                    CLI nor python3 is available. The copy cannot be
#                    integrity-checked in that case, is saved uncompressed
#                    with an ".unverified" suffix, and this script exits
#                    non-zero so the failure is visible in the journal.
#
# Method, in order of preference:
#   1. sqlite3 CLI ".backup"      (online backup API, WAL-safe)
#   2. python3 sqlite3 backup API (online backup API, WAL-safe)
#   3. STOPPED_COPY=1 plain copy  (server MUST be stopped first; copying a
#      live WAL database file-by-file can produce a corrupt/inconsistent
#      backup, so this script refuses to do it without that assertion)
#
# The finished copy is verified with PRAGMA integrity_check, then
# gzipped (gzip -t verified) and checksummed (sha256sum -c verified)
# before the backup is reported complete. uploads/ and
# private_uploads/ (if present) are archived as tar.gz next to the DB
# backup. Backups contain private delivery files and password hashes,
# so they are created mode 0600 under umask 077; keep BACKUP_DIR
# private and copy backups off the VM (see deploy/BACKUP.md).
set -euo pipefail
umask 077

DATA_DIR="${DATA_DIR:-$HOME/mercureal-chat/data}"
BACKUP_DIR="${BACKUP_DIR:-$HOME/mercureal-chat/backups}"
RETENTION_COUNT="${RETENTION_COUNT:-14}"
RETENTION_DAYS="${RETENTION_DAYS:-}"
DB_PATH="${DB_PATH:-$DATA_DIR/circle.db}"

log() { printf '[%s] backup: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*"; }
err() { printf '[%s] backup: ERROR: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >&2; }

case "$RETENTION_COUNT" in
  ''|*[!0-9]*)
    err "RETENTION_COUNT must be a non-negative integer, got '$RETENTION_COUNT'"
    exit 2
    ;;
esac
case "$RETENTION_DAYS" in
  ''|*[!0-9]*)
    if [ -n "$RETENTION_DAYS" ]; then
      err "RETENTION_DAYS must be a non-negative integer, got '$RETENTION_DAYS'"
      exit 2
    fi
    ;;
esac

if [ ! -f "$DB_PATH" ]; then
  err "database not found: $DB_PATH (set DATA_DIR or DB_PATH)"
  exit 1
fi
if ! command -v gzip >/dev/null 2>&1; then
  err "gzip not found; install it (e.g. 'sudo apt install gzip')"
  exit 2
fi

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR" 2>/dev/null || true

# Refuse to run two backups at once (e.g. timer + manual run overlapping).
if command -v flock >/dev/null 2>&1; then
  exec 9>"$BACKUP_DIR/.backup.lock"
  if ! flock -n 9; then
    err "another backup is already running (lock: $BACKUP_DIR/.backup.lock)"
    exit 1
  fi
fi

TIMESTAMP="$(date -u '+%Y%m%dT%H%M%SZ')"
DB_BACKUP="$BACKUP_DIR/circle-$TIMESTAMP.db.gz"
# Avoid clobbering a backup taken in the same second.
if [ -e "$DB_BACKUP" ]; then
  DB_BACKUP="$BACKUP_DIR/circle-$TIMESTAMP-$$.db.gz"
fi
TMP_DB="$BACKUP_DIR/.circle-$TIMESTAMP.$$.tmp"
TMP_GZ="$TMP_DB.gz"
TMP_TARS=()

cleanup() {
  rm -f "$TMP_DB" "$TMP_DB-wal" "$TMP_DB-shm" "$TMP_GZ"
  if [ "${#TMP_TARS[@]}" -gt 0 ]; then
    rm -f "${TMP_TARS[@]}"
  fi
}
trap cleanup EXIT

# --- checksum sidecar -------------------------------------------------------
# Writes <file>.sha256 next to the file and verifies it. Returns non-zero
# (without aborting the whole backup) if sha256sum is unavailable/fails.
write_checksum() {
  local file="$1" base
  base="$(basename "$file")"
  if ! command -v sha256sum >/dev/null 2>&1; then
    err "sha256sum not found; no checksum sidecar for $base"
    return 1
  fi
  (cd "$BACKUP_DIR" && sha256sum "$base" > "$base.sha256.tmp" \
     && chmod 600 "$base.sha256.tmp" && mv "$base.sha256.tmp" "$base.sha256")
  if (cd "$BACKUP_DIR" && sha256sum -c --quiet "$base.sha256"); then
    log "checksum: $base.sha256 (verified)"
  else
    err "checksum verification FAILED for $base"
    return 1
  fi
}

# --- integrity check -------------------------------------------------------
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

# --- database backup -------------------------------------------------------
METHOD=""
if command -v sqlite3 >/dev/null 2>&1; then
  METHOD="sqlite3 .backup"
  # .backup takes a quoted filename; escape single quotes by doubling them.
  ESCAPED_TMP="${TMP_DB//\'/\'\'}"
  sqlite3 "$DB_PATH" ".backup '$ESCAPED_TMP'"
elif command -v python3 >/dev/null 2>&1; then
  METHOD="python3 sqlite3 backup API"
  python3 - "$DB_PATH" "$TMP_DB" <<'PYEOF'
import sqlite3, sys
from urllib.parse import quote
src_path, dst_path = sys.argv[1], sys.argv[2]
src = sqlite3.connect("file:" + quote(src_path) + "?mode=ro", uri=True)
try:
    dst = sqlite3.connect(dst_path)
    try:
        src.backup(dst)
    finally:
        dst.close()
finally:
    src.close()
PYEOF
elif [ "${STOPPED_COPY:-}" = "1" ]; then
  METHOD="plain copy (STOPPED_COPY=1, server asserted stopped)"
  log "WARNING: no sqlite3 CLI or python3; plain-copying $DB_PATH."
  log "WARNING: this is only safe while the server is stopped."
  cp "$DB_PATH" "$TMP_DB"
else
  err "neither sqlite3 CLI nor python3 found; cannot take a WAL-safe backup."
  err "Install one of them (e.g. 'sudo apt install sqlite3'), or stop the"
  err "server and re-run with STOPPED_COPY=1 to plain-copy the database."
  exit 1
fi
log "database copied via $METHOD"

chmod 600 "$TMP_DB"

UNVERIFIED=0
FAILURES=0
set +e
integrity_check "$TMP_DB"
CHECK_RC=$?
set -e
case "$CHECK_RC" in
  0)
    log "integrity_check: ok"
    ;;
  2)
    UNVERIFIED=1
    DB_BACKUP="${DB_BACKUP%.gz}.unverified"
    err "no sqlite3 CLI or python3 available to integrity-check the copy;"
    err "saving it uncompressed as $DB_BACKUP and exiting non-zero."
    ;;
  *)
    err "integrity_check FAILED for backup of $DB_PATH; discarding the copy."
    exit 1
    ;;
esac

if [ "$UNVERIFIED" -eq 0 ]; then
  gzip -c "$TMP_DB" > "$TMP_GZ"
  chmod 600 "$TMP_GZ"
  gzip -t "$TMP_GZ"
  log "gzip: ok ($(stat -c '%s' "$TMP_DB" 2>/dev/null || stat -f '%z' "$TMP_DB") -> $(stat -c '%s' "$TMP_GZ" 2>/dev/null || stat -f '%z' "$TMP_GZ") bytes)"
  mv "$TMP_GZ" "$DB_BACKUP"
  rm -f "$TMP_DB"
else
  mv "$TMP_DB" "$DB_BACKUP"
fi
log "database backup: $DB_BACKUP ($(stat -c '%s' "$DB_BACKUP" 2>/dev/null || stat -f '%z' "$DB_BACKUP") bytes)"
write_checksum "$DB_BACKUP" || FAILURES=1

# --- uploads archives ------------------------------------------------------
for dir in uploads private_uploads; do
  if [ -d "$DATA_DIR/$dir" ]; then
    archive="$BACKUP_DIR/$dir-$TIMESTAMP.tar.gz"
    if [ -e "$archive" ]; then
      archive="$BACKUP_DIR/$dir-$TIMESTAMP-$$.tar.gz"
    fi
    tmp_tar="$BACKUP_DIR/.$dir-$TIMESTAMP.$$.tar.gz.tmp"
    TMP_TARS+=("$tmp_tar")
    # tar exits non-zero if a file changes while being read (possible for
    # uploads on a live server). Keep the DB backup, drop the partial
    # archive, and report failure at the end instead of aborting here.
    if tar -czf "$tmp_tar" -C "$DATA_DIR" "$dir"; then
      chmod 600 "$tmp_tar"
      mv "$tmp_tar" "$archive"
      log "$dir archive: $archive"
      write_checksum "$archive" || FAILURES=1
    else
      err "failed to archive $DATA_DIR/$dir (file changed during read?)"
      rm -f "$tmp_tar"
      FAILURES=1
    fi
  else
    log "skipping $dir: $DATA_DIR/$dir does not exist"
  fi
done

# --- rotation: keep the newest RETENTION_COUNT backup sets ------------------
# A "set" is one database backup (circle-<token>.db.gz, or legacy
# circle-<token>.db / .db.unverified) plus the uploads archives and
# checksum sidecars sharing its <token>. Only files matching this
# script's own naming scheme are ever deleted.
delete_set() {
  local db_file="$1" base token f
  base="$(basename "$db_file")"
  token="${base#circle-}"
  token="${token%.db.gz}"
  token="${token%.db.unverified}"
  token="${token%.db}"
  for f in "$BACKUP_DIR/circle-$token.db.gz" \
           "$BACKUP_DIR/circle-$token.db.gz.sha256" \
           "$BACKUP_DIR/circle-$token.db" \
           "$BACKUP_DIR/circle-$token.db.sha256" \
           "$BACKUP_DIR/circle-$token.db.unverified" \
           "$BACKUP_DIR/circle-$token.db.unverified.sha256" \
           "$BACKUP_DIR/uploads-$token.tar.gz" \
           "$BACKUP_DIR/uploads-$token.tar.gz.sha256" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz.sha256"; do
    if [ -f "$f" ]; then
      rm -f "$f"
      log "rotated out: $f"
    fi
  done
}

if [ "$RETENTION_COUNT" -eq 0 ]; then
  log "count rotation disabled (RETENTION_COUNT=0)"
else
  # Newest first: the UTC timestamp in the name sorts chronologically.
  mapfile -t DB_BACKUPS < <(
    find "$BACKUP_DIR" -maxdepth 1 -type f \
      \( -name 'circle-*.db.gz' -o -name 'circle-*.db' \
         -o -name 'circle-*.db.unverified' \) -print | sort -r
  )
  log "rotation: keeping newest $RETENTION_COUNT backup set(s); ${#DB_BACKUPS[@]} present"
  if [ "${#DB_BACKUPS[@]}" -gt "$RETENTION_COUNT" ]; then
    for old in "${DB_BACKUPS[@]:$RETENTION_COUNT}"; do
      delete_set "$old"
    done
  fi
fi

# Optional extra age-based rotation (only when explicitly configured).
if [ -n "$RETENTION_DAYS" ] && [ "$RETENTION_DAYS" -gt 0 ]; then
  RETENTION_MINUTES=$((RETENTION_DAYS * 1440))
  log "also rotating backups older than $RETENTION_DAYS day(s) in $BACKUP_DIR"
  find "$BACKUP_DIR" -maxdepth 1 -type f \
    \( -name 'circle-*.db.gz' -o -name 'circle-*.db.gz.sha256' \
       -o -name 'circle-*.db' -o -name 'circle-*.db.sha256' \
       -o -name 'circle-*.db.unverified' \
       -o -name 'circle-*.db.unverified.sha256' \
       -o -name 'uploads-*.tar.gz' -o -name 'uploads-*.tar.gz.sha256' \
       -o -name 'private_uploads-*.tar.gz' \
       -o -name 'private_uploads-*.tar.gz.sha256' \) \
    -mmin +"$RETENTION_MINUTES" -print -delete |
    while IFS= read -r deleted; do
      log "rotated out (age): $deleted"
    done
fi

if [ "$UNVERIFIED" -ne 0 ]; then
  err "backup saved WITHOUT integrity verification: $DB_BACKUP"
  exit 1
fi
if [ "$FAILURES" -ne 0 ]; then
  err "database backup succeeded but an archive/checksum step failed (see above)"
  exit 1
fi

log "backup complete"
