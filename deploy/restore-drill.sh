#!/usr/bin/env bash
# KudiCircle restore drill: prove a backup actually restores, without
# touching the live database.
#
# Copies the newest backup (or the file given as $1) into a fresh temp
# directory, verifies its .sha256 sidecar, decrypts it if it is an
# encrypted copy, decompresses it, then runs PRAGMA integrity_check,
# PRAGMA foreign_key_check and per-table row counts on the COPY.
# Nothing under DATA_DIR is read or written; the temp directory is
# deleted afterwards (KEEP_DRILL_DIR=1 keeps it for inspection).
#
# Usage:
#   deploy/restore-drill.sh                 # newest backup in BACKUP_DIR
#   deploy/restore-drill.sh /path/to/circle-20261215T002336Z.db.gz.enc
#
# Environment:
#   BACKUP_DIR           Where backups live
#                        (default: ~/mercureal-chat/backups)
#   AGE_IDENTITY_FILE    age identity (private key) file for *.age
#   BACKUP_PASSPHRASE_FILE / BACKUP_PASSPHRASE
#                        Passphrase for *.enc (openssl) backups
#   KEEP_DRILL_DIR=1     Keep the temp dir (contains a plaintext DB
#                        copy — delete it yourself when done)
#
# Exit status: 0 = drill passed. Non-zero = checksum, decryption,
# integrity check or sanity check failed — treat as "backups are
# broken" and investigate before you need them for real.
# Run it monthly, after any backup/key/target change, and before
# relying on a backup for a migration. See deploy/BACKUP.md.
set -euo pipefail
umask 077

BACKUP_DIR="${BACKUP_DIR:-$HOME/mercureal-chat/backups}"

log() { printf '[%s] drill: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*"; }
err() { printf '[%s] drill: ERROR: %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >&2; }

if [ "$#" -gt 1 ]; then
  err "usage: $0 [backup-file]"
  exit 2
fi

# --- pick the backup ---------------------------------------------------------
BACKUP_FILE="${1:-}"
if [ -z "$BACKUP_FILE" ]; then
  if [ ! -d "$BACKUP_DIR" ]; then
    err "backup dir not found: $BACKUP_DIR (set BACKUP_DIR or pass a file)"
    exit 1
  fi
  # Prefer an encrypted copy when a decryption key is configured (that
  # is the copy that would survive losing the VM, so it is the one to
  # prove); otherwise drill the plaintext copy.
  PATTERNS=('circle-*.db.gz')
  if [ -n "${AGE_IDENTITY_FILE:-}" ]; then
    PATTERNS=('circle-*.db.gz.age' 'circle-*.db.gz')
  elif [ -n "${BACKUP_PASSPHRASE_FILE:-}" ] || [ -n "${BACKUP_PASSPHRASE:-}" ]; then
    PATTERNS=('circle-*.db.gz.enc' 'circle-*.db.gz')
  fi
  for pattern in "${PATTERNS[@]}"; do
    # Newest first: the UTC timestamp in the name sorts chronologically.
    BACKUP_FILE="$(find "$BACKUP_DIR" -maxdepth 1 -type f -name "$pattern" -print | sort -r | head -n 1)"
    [ -n "$BACKUP_FILE" ] && break
  done
  if [ -z "$BACKUP_FILE" ]; then
    err "no circle-*.db.gz backup found in $BACKUP_DIR"
    exit 1
  fi
fi
if [ ! -f "$BACKUP_FILE" ]; then
  err "backup file not found: $BACKUP_FILE"
  exit 1
fi
case "$(basename "$BACKUP_FILE")" in
  circle.db|circle.db-wal|circle.db-shm)
    err "refusing to drill the live database file itself: $BACKUP_FILE"
    err "pass a backup file (circle-<timestamp>.db.gz[.age|.enc])"
    exit 1
    ;;
esac
log "drilling backup: $BACKUP_FILE"

# Warn (do not fail) if the newest backup is stale: the drill proves
# restorability, the age tells you whether backups are still running.
if MTIME="$(stat -c '%Y' "$BACKUP_FILE" 2>/dev/null || stat -f '%m' "$BACKUP_FILE" 2>/dev/null)"; then
  AGE_HOURS=$(( ($(date +%s) - MTIME) / 3600 ))
  log "backup age: ${AGE_HOURS}h"
  if [ "$AGE_HOURS" -gt 48 ]; then
    log "WARNING: backup is over 48h old — is kudicircle-backup.timer running?"
  fi
fi

# --- temp workspace (the only place anything is written) --------------------
DRILL_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kudicircle-drill.XXXXXX")"
cleanup() {
  if [ "${KEEP_DRILL_DIR:-}" = "1" ]; then
    log "KEEP_DRILL_DIR=1: plaintext drill copy kept in $DRILL_DIR (delete it when done)"
  else
    rm -rf "$DRILL_DIR"
  fi
}
trap cleanup EXIT
log "drill workspace: $DRILL_DIR (live data is not touched)"

WORK="$DRILL_DIR/$(basename "$BACKUP_FILE")"
cp "$BACKUP_FILE" "$WORK"
chmod 600 "$WORK"

# --- checksum sidecar ---------------------------------------------------------
if [ -f "$BACKUP_FILE.sha256" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    if (cd "$(dirname "$BACKUP_FILE")" && sha256sum -c --quiet "$(basename "$BACKUP_FILE").sha256"); then
      log "checksum verified: $BACKUP_FILE.sha256"
    else
      err "checksum verification FAILED for $BACKUP_FILE"
      exit 1
    fi
  else
    log "WARNING: sha256sum not installed; skipping checksum verification"
  fi
else
  log "WARNING: no .sha256 sidecar next to $BACKUP_FILE"
fi

# --- decrypt / decompress the copy -------------------------------------------
case "$WORK" in
  *.age)
    if ! command -v age >/dev/null 2>&1; then
      err "'age' is not installed; cannot decrypt $BACKUP_FILE"
      exit 1
    fi
    if [ -z "${AGE_IDENTITY_FILE:-}" ] || [ ! -f "$AGE_IDENTITY_FILE" ]; then
      err "set AGE_IDENTITY_FILE to the age identity (private key) file"
      exit 1
    fi
    age -d -i "$AGE_IDENTITY_FILE" -o "$DRILL_DIR/decrypted" "$WORK" || {
      err "age decryption FAILED (wrong identity file?)"; exit 1; }
    mv "$DRILL_DIR/decrypted" "$WORK.plain"
    WORK="$WORK.plain"
    log "decrypted (age)"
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
      exit 1
    fi
    openssl enc -d -aes-256-cbc -pbkdf2 -iter 600000 \
      -in "$WORK" -out "$WORK.plain" -pass "$PASS_ARG" || {
      err "openssl decryption FAILED (wrong passphrase?)"; exit 1; }
    WORK="$WORK.plain"
    log "decrypted (openssl)"
    ;;
esac

DB_COPY="$DRILL_DIR/circle.db"
# After decryption the payload is the original .db.gz (or legacy .db);
# detect gzip by magic bytes rather than trusting the filename.
if [ "$(head -c 2 "$WORK" | od -An -tx1 | tr -d ' \n')" = "1f8b" ]; then
  if ! command -v gzip >/dev/null 2>&1; then
    err "gzip not found; cannot decompress backup"
    exit 1
  fi
  gzip -dc "$WORK" > "$DB_COPY" || { err "gzip decompression FAILED"; exit 1; }
  log "decompressed (gzip)"
else
  cp "$WORK" "$DB_COPY"
fi
chmod 600 "$DB_COPY"
log "restored copy: $DB_COPY ($(stat -c '%s' "$DB_COPY" 2>/dev/null || stat -f '%z' "$DB_COPY") bytes)"

# --- integrity + row counts on the copy ---------------------------------------
# Prints "table=count" lines; exits non-zero unless integrity_check is
# ok and a users table exists. foreign_key_check violations are
# reported as a count (warning, not failure: legacy rows can violate
# FKs without the backup being corrupt).
check_db_python() {
  python3 - "$DB_COPY" <<'PYEOF'
import sqlite3, sys
from urllib.parse import quote
con = sqlite3.connect("file:" + quote(sys.argv[1]) + "?mode=ro", uri=True)
try:
    integrity = [r[0] for r in con.execute("PRAGMA integrity_check")]
    print("integrity_check=" + ",".join(integrity))
    if integrity != ["ok"]:
        sys.exit(1)
    fk = con.execute("PRAGMA foreign_key_check").fetchall()
    print(f"foreign_key_violations={len(fk)}")
    tables = [r[0] for r in con.execute(
        "SELECT name FROM sqlite_master WHERE type='table' "
        "AND name NOT LIKE 'sqlite_%' ORDER BY name")]
    if "users" not in tables:
        print("users table missing — not a KudiCircle database", file=sys.stderr)
        sys.exit(1)
    for t in tables:
        n = con.execute(f'SELECT COUNT(*) FROM "{t}"').fetchone()[0]
        print(f"{t}={n}")
finally:
    con.close()
PYEOF
}

check_db_sqlite3() {
  local result tables t count
  result="$(sqlite3 -readonly "$DB_COPY" 'PRAGMA integrity_check;')"
  echo "integrity_check=$result"
  [ "$result" = "ok" ] || return 1
  echo "foreign_key_violations=$(sqlite3 -readonly "$DB_COPY" 'PRAGMA foreign_key_check;' | wc -l | tr -d ' ')"
  tables="$(sqlite3 -readonly "$DB_COPY" \
    "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name;")"
  case "
$tables
" in
    *"
users
"*) ;;
    *) echo "users table missing — not a KudiCircle database" >&2; return 1 ;;
  esac
  while IFS= read -r t; do
    [ -n "$t" ] || continue
    count="$(sqlite3 -readonly "$DB_COPY" "SELECT COUNT(*) FROM \"$t\";")"
    echo "$t=$count"
  done <<EOF
$tables
EOF
}

CHECK_OUT=""
if command -v python3 >/dev/null 2>&1; then
  if ! CHECK_OUT="$(check_db_python)"; then
    err "integrity/sanity check FAILED for $BACKUP_FILE"
    printf '%s\n' "$CHECK_OUT" >&2
    exit 1
  fi
elif command -v sqlite3 >/dev/null 2>&1; then
  if ! CHECK_OUT="$(check_db_sqlite3)"; then
    err "integrity/sanity check FAILED for $BACKUP_FILE"
    printf '%s\n' "$CHECK_OUT" >&2
    exit 1
  fi
else
  err "neither python3 nor sqlite3 CLI found; cannot verify the restored copy"
  exit 1
fi
log "integrity_check: ok"
printf '%s\n' "$CHECK_OUT" | while IFS= read -r line; do
  case "$line" in
    integrity_check=*) ;;
    foreign_key_violations=0) log "foreign_key_check: ok" ;;
    foreign_key_violations=*) log "WARNING: $line (legacy rows? investigate, backup itself is intact)" ;;
    *) log "rows: $line" ;;
  esac
done
USERS_COUNT="$(printf '%s\n' "$CHECK_OUT" | sed -n 's/^users=//p')"
if [ -z "$USERS_COUNT" ] || [ "$USERS_COUNT" -lt 1 ]; then
  err "restored copy has no users (users=${USERS_COUNT:-missing}); drill FAILED"
  exit 1
fi

# --- matching uploads archive (list only, never extract over live data) -----
TOKEN="$(basename "$BACKUP_FILE")"
TOKEN="${TOKEN#circle-}"
TOKEN="${TOKEN%.db.gz.age}"; TOKEN="${TOKEN%.db.gz.enc}"
TOKEN="${TOKEN%.db.gz}"; TOKEN="${TOKEN%.db}"
for dir in uploads private_uploads; do
  archive="$(dirname "$BACKUP_FILE")/$dir-$TOKEN.tar.gz"
  if [ -f "$archive" ]; then
    ENTRIES="$(tar -tzf "$archive" 2>/dev/null | wc -l | tr -d ' ')"
    log "$dir archive: $archive ($ENTRIES entries, listing ok)"
  elif [ -f "$archive.age" ] || [ -f "$archive.enc" ]; then
    log "$dir archive: encrypted copy present ($archive.age/.enc; decrypt in a drill dir to list)"
  else
    log "$dir archive: none for this backup set (ok if the dir was empty/absent)"
  fi
done

log "DRILL PASSED: $BACKUP_FILE restores cleanly (integrity ok, users=$USERS_COUNT)"
