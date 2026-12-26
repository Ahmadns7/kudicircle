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
#   BACKUP_ENCRYPTION  none (default) | age | openssl. When set, every
#                    artifact also gets an encrypted copy
#                    (<file>.age / <file>.enc, plus .sha256 sidecar)
#                    next to the plaintext one. Plaintext stays on the
#                    VM (the admin backup download and local restore
#                    use it); only encrypted copies leave the VM.
#   AGE_RECIPIENT    age public key (age1...) for BACKUP_ENCRYPTION=age.
#                    Only the PUBLIC key lives on the VM; keep the
#                    identity (private key) off the VM.
#   AGE_RECIPIENT_FILE  File with one age recipient per line (instead
#                    of AGE_RECIPIENT).
#   BACKUP_PASSPHRASE_FILE  File whose first line is the passphrase for
#                    BACKUP_ENCRYPTION=openssl (mode 0600, never
#                    committed). Preferred over the env var below.
#   BACKUP_PASSPHRASE  Passphrase for BACKUP_ENCRYPTION=openssl.
#   OFFVM_TARGET     Off-VM destination: an rclone remote path
#                    (e.g. b2:kudicircle-backups) or an scp target
#                    (e.g. user@host:/srv/kudicircle-backups).
#   OFFVM_METHOD     rclone | scp | auto (default auto: target with
#                    '@' means scp, otherwise rclone).
#   OFFVM_SSH_IDENTITY  SSH key file for OFFVM_METHOD=scp (optional).
#   OFFVM_ALLOW_PLAINTEXT=1  Allow copying UNENCRYPTED backups off the
#                    VM. Without it, OFFVM_TARGET + no encryption
#                    refuses to copy (backups contain password hashes
#                    and private files) and the run exits non-zero.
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
BACKUP_ENCRYPTION="${BACKUP_ENCRYPTION:-none}"
OFFVM_TARGET="${OFFVM_TARGET:-}"
OFFVM_METHOD="${OFFVM_METHOD:-auto}"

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

# Validate encryption config up front: a misconfigured run must fail
# loudly here, never silently produce plaintext-only backups.
case "$BACKUP_ENCRYPTION" in
  none) ;;
  age)
    if ! command -v age >/dev/null 2>&1; then
      err "BACKUP_ENCRYPTION=age but 'age' is not installed (e.g. 'sudo apt install age')"
      exit 2
    fi
    if [ -z "${AGE_RECIPIENT:-}" ] && [ -z "${AGE_RECIPIENT_FILE:-}" ]; then
      err "BACKUP_ENCRYPTION=age needs AGE_RECIPIENT or AGE_RECIPIENT_FILE"
      exit 2
    fi
    if [ -n "${AGE_RECIPIENT_FILE:-}" ] && [ ! -f "$AGE_RECIPIENT_FILE" ]; then
      err "AGE_RECIPIENT_FILE not found: $AGE_RECIPIENT_FILE"
      exit 2
    fi
    ;;
  openssl)
    if ! command -v openssl >/dev/null 2>&1; then
      err "BACKUP_ENCRYPTION=openssl but 'openssl' is not installed"
      exit 2
    fi
    if [ -z "${BACKUP_PASSPHRASE:-}" ] && [ -z "${BACKUP_PASSPHRASE_FILE:-}" ]; then
      err "BACKUP_ENCRYPTION=openssl needs BACKUP_PASSPHRASE_FILE (preferred) or BACKUP_PASSPHRASE"
      exit 2
    fi
    if [ -n "${BACKUP_PASSPHRASE_FILE:-}" ] && [ ! -s "$BACKUP_PASSPHRASE_FILE" ]; then
      err "BACKUP_PASSPHRASE_FILE missing or empty: $BACKUP_PASSPHRASE_FILE"
      exit 2
    fi
    ;;
  *)
    err "BACKUP_ENCRYPTION must be none, age or openssl, got '$BACKUP_ENCRYPTION'"
    exit 2
    ;;
esac
case "$OFFVM_METHOD" in
  auto|rclone|scp) ;;
  *)
    err "OFFVM_METHOD must be auto, rclone or scp, got '$OFFVM_METHOD'"
    exit 2
    ;;
esac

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
ARTIFACTS=("$DB_BACKUP")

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
      ARTIFACTS+=("$archive")
    else
      err "failed to archive $DATA_DIR/$dir (file changed during read?)"
      rm -f "$tmp_tar"
      FAILURES=1
    fi
  else
    log "skipping $dir: $DATA_DIR/$dir does not exist"
  fi
done

# --- encryption + off-VM copy ----------------------------------------------
# Encrypted copies sit next to the plaintext artifacts; only encrypted
# files (or, with OFFVM_ALLOW_PLAINTEXT=1, plaintext) are copied off
# the VM. Failures here keep the local backup but exit non-zero.
ENC_ARTIFACTS=()
encrypt_file() {
  local src="$1" out tmp
  case "$BACKUP_ENCRYPTION" in
    age)
      out="$src.age"; tmp="$out.tmp.$$"
      if [ -n "${AGE_RECIPIENT_FILE:-}" ]; then
        age -R "$AGE_RECIPIENT_FILE" -o "$tmp" "$src" || { rm -f "$tmp"; return 1; }
      else
        age -r "$AGE_RECIPIENT" -o "$tmp" "$src" || { rm -f "$tmp"; return 1; }
      fi
      # The identity key is deliberately NOT on this VM, so a decrypt
      # round-trip cannot be verified here; check the age header.
      # deploy/restore-drill.sh verifies decryption where the key lives.
      if ! head -c 64 "$tmp" | grep -q 'age-encryption.org'; then
        err "encrypted file $out has no age header; discarding"
        rm -f "$tmp"; return 1
      fi
      ;;
    openssl)
      out="$src.enc"; tmp="$out.tmp.$$"
      # NOTE: openssl enc has no AEAD mode; age is preferred. PBKDF2
      # with a high iteration count + AES-256-CBC is the fallback.
      if [ -n "${BACKUP_PASSPHRASE_FILE:-}" ]; then
        openssl enc -aes-256-cbc -salt -pbkdf2 -iter 600000 \
          -in "$src" -out "$tmp" -pass "file:$BACKUP_PASSPHRASE_FILE" \
          || { rm -f "$tmp"; return 1; }
      else
        openssl enc -aes-256-cbc -salt -pbkdf2 -iter 600000 \
          -in "$src" -out "$tmp" -pass env:BACKUP_PASSPHRASE \
          || { rm -f "$tmp"; return 1; }
      fi
      if [ "$(head -c 8 "$tmp")" != "Salted__" ]; then
        err "encrypted file $out has no openssl Salted__ header; discarding"
        rm -f "$tmp"; return 1
      fi
      ;;
    *) return 0 ;;
  esac
  chmod 600 "$tmp"
  mv "$tmp" "$out"
  log "encrypted: $out"
  write_checksum "$out" || FAILURES=1
  ENC_ARTIFACTS+=("$out")
}

if [ "$BACKUP_ENCRYPTION" != "none" ]; then
  for artifact in "${ARTIFACTS[@]}"; do
    if ! encrypt_file "$artifact"; then
      err "encryption FAILED for $artifact"
      FAILURES=1
    fi
  done
fi

copy_offvm() {
  local file="$1" method="$OFFVM_METHOD"
  if [ "$method" = "auto" ]; then
    case "$OFFVM_TARGET" in
      *@*) method="scp" ;;
      *) method="rclone" ;;
    esac
  fi
  case "$method" in
    rclone)
      if ! command -v rclone >/dev/null 2>&1; then
        err "OFFVM_TARGET set but rclone is not installed"
        return 1
      fi
      rclone copy "$file" "$OFFVM_TARGET" --no-traverse
      ;;
    scp)
      if ! command -v scp >/dev/null 2>&1; then
        err "OFFVM_TARGET set but scp is not installed"
        return 1
      fi
      local scp_args=(-p)
      if [ -n "${OFFVM_SSH_IDENTITY:-}" ]; then
        scp_args+=(-i "$OFFVM_SSH_IDENTITY")
      fi
      scp "${scp_args[@]}" "$file" "${OFFVM_TARGET%/}/"
      ;;
  esac
}

if [ -n "$OFFVM_TARGET" ]; then
  OFFVM_FILES=()
  if [ "$BACKUP_ENCRYPTION" != "none" ]; then
    for artifact in "${ENC_ARTIFACTS[@]}"; do
      OFFVM_FILES+=("$artifact")
      [ -f "$artifact.sha256" ] && OFFVM_FILES+=("$artifact.sha256")
    done
    if [ "${#OFFVM_FILES[@]}" -eq 0 ]; then
      err "encryption produced no files; nothing copied off-VM"
      FAILURES=1
    fi
  elif [ "${OFFVM_ALLOW_PLAINTEXT:-}" = "1" ]; then
    log "WARNING: copying UNENCRYPTED backups off-VM (OFFVM_ALLOW_PLAINTEXT=1)"
    for artifact in "${ARTIFACTS[@]}"; do
      OFFVM_FILES+=("$artifact")
      [ -f "$artifact.sha256" ] && OFFVM_FILES+=("$artifact.sha256")
    done
  else
    err "OFFVM_TARGET is set but BACKUP_ENCRYPTION=none; refusing to copy"
    err "plaintext backups (password hashes + private files) off the VM."
    err "Set BACKUP_ENCRYPTION=age (preferred) or openssl, or explicitly"
    err "accept the risk with OFFVM_ALLOW_PLAINTEXT=1."
    FAILURES=1
  fi
  if [ "${#OFFVM_FILES[@]}" -gt 0 ]; then
    for file in "${OFFVM_FILES[@]}"; do
      if copy_offvm "$file"; then
        log "off-VM copy: $(basename "$file") -> $OFFVM_TARGET"
      else
        err "off-VM copy FAILED: $file -> $OFFVM_TARGET"
        FAILURES=1
      fi
    done
  fi
fi

# --- rotation: keep the newest RETENTION_COUNT backup sets ------------------
# A "set" is one daily database backup made by this script
# (circle-YYYYMMDDTHHMMSSZ.db.gz, or the same timestamped token with a
# legacy .db / .db.unverified suffix) plus the uploads archives and
# checksum sidecars sharing its token. The token must start with a
# digit: pre-deploy/manual snapshots such as circle-pre-*.db live in
# the same directory but are NOT daily backups. They must never count
# toward retention (lexically, "circle-pre" sorts after "circle-2026",
# so counting them once rotated out every real daily backup) and this
# script must never delete them.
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
           "$BACKUP_DIR/private_uploads-$token.tar.gz.sha256" \
           "$BACKUP_DIR/circle-$token.db.gz.age" \
           "$BACKUP_DIR/circle-$token.db.gz.age.sha256" \
           "$BACKUP_DIR/circle-$token.db.gz.enc" \
           "$BACKUP_DIR/circle-$token.db.gz.enc.sha256" \
           "$BACKUP_DIR/circle-$token.db.unverified.age" \
           "$BACKUP_DIR/circle-$token.db.unverified.age.sha256" \
           "$BACKUP_DIR/circle-$token.db.unverified.enc" \
           "$BACKUP_DIR/circle-$token.db.unverified.enc.sha256" \
           "$BACKUP_DIR/uploads-$token.tar.gz.age" \
           "$BACKUP_DIR/uploads-$token.tar.gz.age.sha256" \
           "$BACKUP_DIR/uploads-$token.tar.gz.enc" \
           "$BACKUP_DIR/uploads-$token.tar.gz.enc.sha256" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz.age" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz.age.sha256" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz.enc" \
           "$BACKUP_DIR/private_uploads-$token.tar.gz.enc.sha256"; do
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
  # Digit-leading token only, so circle-pre-*.db snapshots are excluded
  # from both the count and deletion (see rotation note above).
  mapfile -t DB_BACKUPS < <(
    find "$BACKUP_DIR" -maxdepth 1 -type f \
      \( -name 'circle-[0-9]*.db.gz' -o -name 'circle-[0-9]*.db' \
         -o -name 'circle-[0-9]*.db.unverified' \) -print | sort -r
  )
  log "rotation: keeping newest $RETENTION_COUNT daily backup set(s); ${#DB_BACKUPS[@]} present"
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
  # Digit-leading timestamp token only: age rotation likewise never
  # touches circle-pre-*.db snapshots or other manual files.
  find "$BACKUP_DIR" -maxdepth 1 -type f \
    \( -name 'circle-[0-9]*.db.gz' -o -name 'circle-[0-9]*.db.gz.sha256' \
       -o -name 'circle-[0-9]*.db' -o -name 'circle-[0-9]*.db.sha256' \
       -o -name 'circle-[0-9]*.db.unverified' \
       -o -name 'circle-[0-9]*.db.unverified.sha256' \
       -o -name 'uploads-[0-9]*.tar.gz' -o -name 'uploads-[0-9]*.tar.gz.sha256' \
       -o -name 'private_uploads-[0-9]*.tar.gz' \
       -o -name 'private_uploads-[0-9]*.tar.gz.sha256' \
       -o -name 'circle-[0-9]*.age' -o -name 'circle-[0-9]*.age.sha256' \
       -o -name 'circle-[0-9]*.enc' -o -name 'circle-[0-9]*.enc.sha256' \
       -o -name 'uploads-[0-9]*.age' -o -name 'uploads-[0-9]*.age.sha256' \
       -o -name 'uploads-[0-9]*.enc' -o -name 'uploads-[0-9]*.enc.sha256' \
       -o -name 'private_uploads-[0-9]*.age' -o -name 'private_uploads-[0-9]*.age.sha256' \
       -o -name 'private_uploads-[0-9]*.enc' -o -name 'private_uploads-[0-9]*.enc.sha256' \) \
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
  err "database backup succeeded but an archive/checksum/encryption/off-VM step failed (see above)"
  exit 1
fi

log "backup complete"
