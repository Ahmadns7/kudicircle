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
survive losing the VM — copy `~/mercureal-chat/backups/` off the VM
regularly (e.g. `rsync -a ubuntu@VM:~/mercureal-chat/backups/ ./`),
encrypt before third-party storage, and test a restore occasionally.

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
chmod +x deploy/backup.sh deploy/restore.sh deploy/healthcheck.sh deploy/uptime-alert.sh
sudo cp deploy/kudicircle-backup.service deploy/kudicircle-backup.timer \
        deploy/kudicircle-uptime.service deploy/kudicircle-uptime.timer \
        /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now kudicircle-backup.timer kudicircle-uptime.timer
systemctl list-timers 'kudicircle-*' --no-pager
```
