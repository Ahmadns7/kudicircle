# KudiCircle backups, restore & uptime alerting

VM layout assumed throughout: app in `/home/ubuntu/mercureal-chat/`,
data in `~/mercureal-chat/data/` (`circle.db`, WAL mode), backups in
`~/mercureal-chat/backups/`, SMTP settings in `~/mercureal-chat/smtp.env`
(mode `0600`; never commit or print it).

## Automated daily backup

`deploy/backup.sh`, run daily by `kudicircle-backup.timer`
(`Persistent=true`, so a missed day catches up after downtime).

Each run:

1. Takes a WAL-safe online backup of `data/circle.db` (sqlite3 CLI
   `.backup` if present, else python3's sqlite3 backup API) — safe
   while the server is running; never a plain copy of a live WAL DB.
2. Verifies the copy with `PRAGMA integrity_check` (must return `ok`,
   otherwise the copy is discarded and the run fails).
3. Gzips it (`gzip -t` verified) and writes a SHA-256 sidecar
   (`sha256sum -c` verified).
4. Archives `data/uploads/` and `data/private_uploads/` as `tar.gz`,
   each with its own `.sha256` sidecar.
5. Rotates: keeps the newest **14** backup sets
   (`RETENTION_COUNT=14`), deletes older sets (DB + archives +
   checksums together). Only files matching the backup naming scheme
   are ever deleted.

Files (UTC timestamps, mode `0600`, backup dir mode `0700`):

```
~/mercureal-chat/backups/
  circle-20261215T002336Z.db.gz            gzipped database
  circle-20261215T002336Z.db.gz.sha256     checksum sidecar
  uploads-20261215T002336Z.tar.gz[.sha256]
  private_uploads-20261215T002336Z.tar.gz[.sha256]
```

Backups contain password hashes and private contract-delivery files:
treat every backup file as a secret. Backups on the same VM do not
survive losing the VM — use the encrypted off-VM copy below, and run
the restore drill regularly.

Useful commands:

```bash
systemctl list-timers kudicircle-backup.timer   # next scheduled run
sudo systemctl start kudicircle-backup.service  # run a backup now
journalctl -u kudicircle-backup.service -n 50 --no-pager
ls -lh ~/mercureal-chat/backups/
cd ~/mercureal-chat/backups && sha256sum -c circle-<timestamp>.db.gz.sha256
```

Environment overrides for `backup.sh`: `DATA_DIR`, `BACKUP_DIR`,
`RETENTION_COUNT` (default 14, `0` keeps everything), `RETENTION_DAYS`
(optional extra age limit, unset by default), `DB_PATH`. If neither
sqlite3 nor python3 exists it refuses to copy a live WAL database;
stop the server and use `STOPPED_COPY=1` for an unverified plain copy
(saved as `*.db.unverified`, exit non-zero so you notice).

## Encrypted off-VM copy

`backup.sh` can encrypt every artifact and copy the encrypted files
off the VM after each run. Plaintext artifacts stay in `BACKUP_DIR`
(the admin download and local restore use them); **only encrypted
files leave the VM**. If `OFFVM_TARGET` is set without encryption the
run refuses to copy plaintext and exits non-zero, unless you
explicitly set `OFFVM_ALLOW_PLAINTEXT=1`.

Encrypted files: `circle-<timestamp>.db.gz.age` (or `.enc`),
`uploads-<timestamp>.tar.gz.age`, etc., each with a `.sha256`
sidecar. They rotate together with their plaintext set.

### Option A: age (preferred)

Only the age **public** key (recipient) lives on the VM, so a VM
compromise cannot decrypt off-VM backups. Generate the keypair on
your own machine, keep the identity file in a password manager /
offline, and put only the recipient on the VM:

```bash
# On your own machine (not the VM):
age-keygen -o kudicircle-backup-identity.txt
# prints: Public key: age1...   <- this goes on the VM
# kudicircle-backup-identity.txt is the PRIVATE key: store it safely,
# never commit it, never leave it on the VM day-to-day.
```

### Option B: openssl passphrase

`BACKUP_ENCRYPTION=openssl` uses AES-256-CBC + PBKDF2 (600k
iterations). It works everywhere but has no AEAD and the passphrase
must live on the VM, so age is preferred. Put the passphrase in a
mode-`0600` file (`BACKUP_PASSPHRASE_FILE`), not in shell history.

### Configure (systemd)

Create `~/mercureal-chat/backup.env` (mode `0600`, never committed;
`kudicircle-backup.service` already loads it if present):

```ini
# age + rclone (e.g. Backblaze B2 / S3 / Drive remote named "b2"):
BACKUP_ENCRYPTION=age
AGE_RECIPIENT=age1replacewithyourpublickey
OFFVM_TARGET=b2:kudicircle-backups
OFFVM_METHOD=rclone
```

```ini
# openssl + scp to another machine:
BACKUP_ENCRYPTION=openssl
BACKUP_PASSPHRASE_FILE=/home/ubuntu/mercureal-chat/backup-passphrase.txt
OFFVM_TARGET=user@backup-host:/srv/kudicircle-backups
OFFVM_METHOD=scp
OFFVM_SSH_IDENTITY=/home/ubuntu/.ssh/id_ed25519
```

Then `sudo systemctl daemon-reload` (only if the unit file changed),
run one backup by hand, and confirm the encrypted files arrived:

```bash
chmod 600 ~/mercureal-chat/backup.env
sudo systemctl start kudicircle-backup.service
journalctl -u kudicircle-backup.service -n 50 --no-pager
# expect lines: encrypted: ...db.gz.age / off-VM copy: ... -> <target>
rclone ls b2:kudicircle-backups   # or check the scp destination
```

Exact environment variables (all optional; defaults in `backup.sh`):

| Variable | Meaning |
|---|---|
| `BACKUP_ENCRYPTION` | `none` (default), `age`, or `openssl` |
| `AGE_RECIPIENT` | age public key (`age1...`) on the VM |
| `AGE_RECIPIENT_FILE` | file with one age recipient per line |
| `BACKUP_PASSPHRASE_FILE` | file whose first line is the openssl passphrase (0600) |
| `BACKUP_PASSPHRASE` | openssl passphrase directly (file preferred) |
| `OFFVM_TARGET` | rclone remote path (`b2:kudicircle-backups`) or scp target (`user@host:/path`) |
| `OFFVM_METHOD` | `rclone`, `scp`, or `auto` (default: `@` in target → scp, else rclone) |
| `OFFVM_SSH_IDENTITY` | SSH key file for scp |
| `OFFVM_ALLOW_PLAINTEXT=1` | explicitly allow unencrypted off-VM copies (not recommended) |
| `AGE_IDENTITY_FILE` | age **private** key file — restore/drill only, keep off the VM |

A failed encryption or off-VM copy keeps the local backup but makes
the run exit non-zero, so it shows up in the journal instead of
failing silently. rclone remotes are configured once with
`rclone config` as the `ubuntu` user (its config holds storage
credentials — treat `~/.config/rclone/rclone.conf` as a secret).

## Restore drill (prove backups work)

`deploy/restore-drill.sh` copies the newest backup to a temp
directory, verifies checksum, decrypts/decompresses if needed, and
runs `integrity_check` + `foreign_key_check` + per-table row counts
on the **copy**. It never reads or writes live data, and deletes the
temp copy afterwards. Exit 0 = the backup restores cleanly.

```bash
# Plaintext latest backup:
~/mercureal-chat/deploy/restore-drill.sh

# Encrypted copy (bring the key only for the drill, remove after):
AGE_IDENTITY_FILE=~/kudicircle-backup-identity.txt \
  ~/mercureal-chat/deploy/restore-drill.sh
# or: BACKUP_PASSPHRASE_FILE=~/mercureal-chat/backup-passphrase.txt \
#       ~/mercureal-chat/deploy/restore-drill.sh

# A specific file (e.g. one downloaded from off-VM storage):
~/mercureal-chat/deploy/restore-drill.sh /tmp/circle-20261215T002336Z.db.gz.age
```

Expect a final `DRILL PASSED` line with row counts (including
`users=N`). Run it **monthly**, after changing backup
encryption/keys/targets, and before relying on a backup for a
migration. A failed drill means backups are broken — fix that before
you need them. Also drill an off-VM copy occasionally (download one
first): that proves the remote copy and the key, not just the local
files.

## Restoring an encrypted backup

Same runbook as below; `restore.sh` decrypts `.age`/`.enc` inputs
first (checksum is verified on the encrypted file, integrity on the
decrypted database):

```bash
sudo systemctl stop mercureal-chat
AGE_IDENTITY_FILE=~/kudicircle-backup-identity.txt FORCE=1 \
  ~/mercureal-chat/deploy/restore.sh \
  ~/mercureal-chat/backups/circle-20261215T002336Z.db.gz.age
# openssl instead: BACKUP_PASSPHRASE_FILE=... with a .db.gz.enc file
sudo systemctl start mercureal-chat
~/mercureal-chat/deploy/healthcheck.sh
```

Encrypted uploads archives decrypt the same way before extracting:
`age -d -i "$AGE_IDENTITY_FILE" -o uploads-<timestamp>.tar.gz uploads-<timestamp>.tar.gz.age`
(or `openssl enc -d -aes-256-cbc -pbkdf2 -iter 600000 -pass file:...`).

## Download the latest backup (admin only)

```
GET /api/admin/backup/latest
```

Requires a signed-in **admin** account (401 signed out, 403 non-admin,
404 when no backup exists yet). Serves the newest
`circle-<timestamp>.db.gz` from `$BACKUP_DIR` (default: `backups/`
next to `DATA_DIR`) as an attachment with `Cache-Control: no-store`;
the download is recorded in the admin audit log. There is no
user-supplied path, so only files matching the backup naming scheme
can ever be served. Verify what you downloaded against its sidecar
(`sha256sum -c`) before relying on it.

## Restore

Pick a backup set, verify it, stop the server, restore, restart,
health-check. `deploy/restore.sh` does the safety checks for you: it
verifies the `.sha256` sidecar when present, decompresses `.db.gz`,
integrity-checks the result, refuses to run while the server is up,
asks for confirmation (or `FORCE=1`), and keeps the replaced database
as `circle.db.pre-restore-<timestamp>` in `DATA_DIR`.

```bash
cd ~/mercureal-chat/backups
sha256sum -c circle-20261215T002336Z.db.gz.sha256   # expect: OK

sudo systemctl stop mercureal-chat
FORCE=1 SERVICE_NAME=mercureal-chat \
  ~/mercureal-chat/deploy/restore.sh \
  ~/mercureal-chat/backups/circle-20261215T002336Z.db.gz

# Optional: matching uploads from the same timestamp
tar -xzf ~/mercureal-chat/backups/uploads-20261215T002336Z.tar.gz \
    -C ~/mercureal-chat/data
tar -xzf ~/mercureal-chat/backups/private_uploads-20261215T002336Z.tar.gz \
    -C ~/mercureal-chat/data

sudo systemctl start mercureal-chat
~/mercureal-chat/deploy/healthcheck.sh        # /healthz + /readyz OK
curl -s https://kudicircle.duckdns.org/healthz
```

Legacy uncompressed `circle-<timestamp>.db` backups restore the same
way. Once the restored server checks out (sign in, spot-check data),
delete the `circle.db.pre-restore-*` copies in `~/mercureal-chat/data/`.
Never restore a backup whose checksum or integrity check fails — pick
the next older set instead.

Manual integrity check of any backup copy, without restoring:

```bash
gunzip -c ~/mercureal-chat/backups/circle-<timestamp>.db.gz > /tmp/check.db
python3 -c "import sqlite3; print(sqlite3.connect('/tmp/check.db').execute('PRAGMA integrity_check').fetchall())"
# expect: [('ok',)]
rm /tmp/check.db
```

## Uptime / error alerting

`deploy/uptime-alert.sh`, run every 5 minutes by
`kudicircle-uptime.timer`. Each run checks:

- `GET http://localhost:8080/healthz` (app itself)
- `GET https://kudicircle.duckdns.org/healthz` (public path: DNS,
  Caddy, TLS)
- disk usage of `/` below 85%
- `mercureal-chat` and `caddy` systemd units active

Email goes to the admin (`sadiqahmadnasir7@gmail.com`) via the SMTP
settings in `~/mercureal-chat/smtp.env` **only when the set of failing
checks changes**: one `[KudiCircle] DOWN: ...` email when something
breaks, one `[KudiCircle] RECOVERED: ...` when everything passes
again — no repeat spam during a steady outage. The previous state is
kept in `~/mercureal-chat/.uptime-state`; if sending an alert fails,
the state is left unchanged so the next run retries. Every run is
appended to `~/mercureal-chat/logs/uptime.log` (trimmed at ~1 MB).
The SMTP password is never logged.

```bash
systemctl list-timers kudicircle-uptime.timer
journalctl -u kudicircle-uptime.service -n 20 --no-pager
tail -n 20 ~/mercureal-chat/logs/uptime.log
~/mercureal-chat/deploy/uptime-alert.sh --dry-run     # checks only, no email, state untouched
~/mercureal-chat/deploy/uptime-alert.sh --test-alert  # one labelled TEST email
```

A failing check exits non-zero, so `systemctl status
kudicircle-uptime.service` shows the failure; the timer keeps firing
every 5 minutes regardless. Overrides: `LOCAL_URL`, `PUBLIC_URL`,
`SERVICES`, `DISK_PATH`, `DISK_THRESHOLD_PCT`, `ADMIN_EMAIL`,
`SMTP_ENV_FILE`, `STATE_FILE`, `LOG_FILE`, `TIMEOUT_SECONDS`.

Note: this alerting runs on the VM itself, so it cannot report a total
VM/network loss (the public check catches app/proxy/DNS failures, but
if the VM is down the checker is down too). For that, add an external
uptime monitor pinging `https://kudicircle.duckdns.org/healthz`.

## Install / update the timers on the VM

```bash
cd ~/mercureal-chat
chmod +x deploy/backup.sh deploy/restore.sh deploy/restore-drill.sh deploy/healthcheck.sh deploy/uptime-alert.sh
sudo cp deploy/kudicircle-backup.service deploy/kudicircle-backup.timer \
        deploy/kudicircle-uptime.service deploy/kudicircle-uptime.timer \
        /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now kudicircle-backup.timer kudicircle-uptime.timer
systemctl list-timers 'kudicircle-*' --no-pager
```
