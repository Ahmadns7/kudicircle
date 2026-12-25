#!/usr/bin/env python3
"""KudiCircle ops digest: compact aggregate-only plain-text report.

Runs ON the VM (copied there, or piped via `ssh mercureal-aws python3 - ...`).
Python 3 standard library only. Opens the SQLite DB read-only
(mode=ro + PRAGMA query_only) and never writes to it. Output contains
counts and sums only -- no names, emails, or per-user rows.

Usage:
  ops-digest.py --mode daily  [--db PATH] [--backup-dir DIR]
                              [--ssl-days N | --ssl-host HOST | --no-ssl]
                              [--json-out PATH] [--now "YYYY-MM-DD HH:MM:SS"]
  ops-digest.py --mode weekly [same options]

  --db          SQLite file (default: $DB_PATH or
                ~/mercureal-chat/data/circle.db). For tests, point this
                at a COPY of the database, never the live WAL file from
                another machine.
  --backup-dir  Where circle-*.db.gz* backups live (default: $BACKUP_DIR
                or <db dir>/../backups). Used only for backup age.
  --ssl-days    Days until the public cert expires, supplied by the
                caller. Without it, an openssl subprocess (5s timeout,
                failures ignored) probes --ssl-host (default
                kudicircle.qd.je:443). --no-ssl skips both.
  --json-out    Append one JSON line with the same metrics to PATH
                (weekly history file; also works for daily).
  --now         Override "now" (UTC text) -- for tests/replays only.

Definitions (printed in the report too):
  REAL user    is_test=0 AND is_banned=0 AND deactivated_at=''
               AND lower(email) NOT LIKE '%@demo%'
               (analytics.go realUser excludes '%@demo.kudicircle.local';
               this digest uses the broader '%@demo%' per ops spec.)
  TRACKER user is_test=0 AND is_banned=0 AND deactivated_at=''
               (demo accounts included; this is the /100 tracker count,
               which therefore differs from REAL -- both are labelled).
  Fees         SUM(fee_kobo) over ledger_transactions with fee_kobo>0
               AND a positive ledger_entries row on account 'platform'
               (i.e. fee actually collected, not just quoted).
  Escrow held  ledger_accounts balance of 'escrow'; platform likewise.
  Timestamps   TEXT UTC in the DB; WAT (Africa/Lagos) = UTC+1, applied
               as date(created_at,'+1 hour') for calendar-day buckets.

Missing tables/columns (older DB, partial copy) degrade to "n/a"
lines instead of crashing, except a missing users table, which is
fatal (exit 2). Exit codes: 0 ok, 2 usage/DB-open error.
"""
import argparse
import glob
import json
import os
import sqlite3
import subprocess
import sys
from datetime import datetime, timedelta, timezone

REAL = ("is_test=0 AND is_banned=0 AND deactivated_at='' "
        "AND lower(email) NOT LIKE '%@demo%'")
REAL_U = ("u.is_test=0 AND u.is_banned=0 AND u.deactivated_at='' "
          "AND lower(u.email) NOT LIKE '%@demo%'")
TRACKER = "is_test=0 AND is_banned=0 AND deactivated_at=''"
FEE_WHERE = ("t.fee_kobo>0 AND EXISTS (SELECT 1 FROM ledger_entries e "
             "WHERE e.tx_id=t.id AND e.account_id='platform' "
             "AND e.amount_kobo>0)")
ESCROW_KINDS = "('escrow_fund','paystack_escrow_fund')"


class DB:
    def __init__(self, path):
        uri = "file:%s?mode=ro" % path.replace("?", "%3f").replace("#", "%23")
        self.con = sqlite3.connect(uri, uri=True, timeout=10)
        self.con.execute("PRAGMA query_only=ON")
        self.tables = {r[0] for r in self.con.execute(
            "SELECT name FROM sqlite_master WHERE type='table'")}
        self._cols = {}

    def has(self, table, *cols):
        if table not in self.tables:
            return False
        if table not in self._cols:
            self._cols[table] = {r[1] for r in self.con.execute(
                "PRAGMA table_info(%s)" % table)}
        return all(c in self._cols[table] for c in cols)

    def one(self, sql, params=()):
        """First column of first row, or None on any SQL error."""
        try:
            row = self.con.execute(sql, params).fetchone()
        except sqlite3.Error:
            return None
        return None if row is None else row[0]

    def rows(self, sql, params=()):
        try:
            return self.con.execute(sql, params).fetchall()
        except sqlite3.Error:
            return None


def fmt_n(v):
    return "n/a" if v is None else "{:,}".format(int(v))


def fmt_money(kobo):
    if kobo is None:
        return "n/a"
    sign = "-" if kobo < 0 else ""
    kobo = abs(int(kobo))
    return "%sNGN %s.%02d" % (sign, "{:,}".format(kobo // 100), kobo % 100)


def pct(part, whole):
    if part is None or not whole:
        return "n/a"
    return "%.1f%%" % (100.0 * part / whole)


def system_stats(db_path, backup_dir):
    """disk %, RAM available MiB, newest backup age hours. None = n/a."""
    disk_pct = ram_mib = backup_age_h = None
    backup_name = None
    try:
        st = os.statvfs(os.path.dirname(os.path.abspath(db_path)) or "/")
        if st.f_blocks:
            disk_pct = round(100.0 * (st.f_blocks - st.f_bfree) / st.f_blocks)
    except OSError:
        pass
    try:
        with open("/proc/meminfo", encoding="utf-8") as fh:
            for line in fh:
                if line.startswith("MemAvailable:"):
                    ram_mib = int(line.split()[1]) // 1024
                    break
    except (OSError, ValueError, IndexError):
        pass
    try:
        cands = [p for p in glob.glob(os.path.join(backup_dir, "circle-*.db.gz*"))
                 if not p.endswith(".sha256")]
        if cands:
            newest = max(cands, key=os.path.getmtime)
            backup_name = os.path.basename(newest)
            backup_age_h = round(
                (datetime.now(timezone.utc).timestamp()
                 - os.path.getmtime(newest)) / 3600.0, 1)
    except OSError:
        pass
    return disk_pct, ram_mib, backup_age_h, backup_name


def ssl_days_left(host):
    """Days until cert expiry via openssl; None if anything goes wrong."""
    try:
        proc = subprocess.run(
            ["openssl", "s_client", "-connect", "%s:443" % host,
             "-servername", host],
            input=b"", capture_output=True, timeout=5)
        cert = subprocess.run(
            ["openssl", "x509", "-noout", "-enddate"],
            input=proc.stdout, capture_output=True, timeout=5)
        text = cert.stdout.decode("utf-8", "replace").strip()
        # notAfter=Mar 15 12:00:00 2027 GMT
        raw = text.split("=", 1)[1].strip()
        expiry = datetime.strptime(raw, "%b %d %H:%M:%S %Y %Z")
        expiry = expiry.replace(tzinfo=timezone.utc)
        return (expiry - datetime.now(timezone.utc)).days
    except Exception:
        return None


def user_counts(db):
    real = db.one("SELECT COUNT(*) FROM users WHERE " + REAL)
    tracker = db.one("SELECT COUNT(*) FROM users WHERE " + TRACKER)
    verified = None
    if db.has("users", "email_verified"):
        verified = db.one("SELECT COUNT(*) FROM users WHERE " + REAL
                          + " AND email_verified=1")
    return real, tracker, verified


def fees(db, extra_where="", params=()):
    if not (db.has("ledger_transactions", "fee_kobo")
            and db.has("ledger_entries", "account_id", "amount_kobo")):
        return None
    return db.one("SELECT COALESCE(SUM(t.fee_kobo),0) "
                  "FROM ledger_transactions t WHERE " + FEE_WHERE
                  + extra_where, params)


def daily(db, now_utc):
    # Previous WAT calendar day: WAT date of (now), minus one day.
    wat_today = (now_utc + timedelta(hours=1)).date()
    day = wat_today - timedelta(days=1)
    day_s = day.isoformat()
    on_day = "date(created_at,'+1 hour')=?"
    m = {"mode": "daily", "wat_day": day_s}
    lines = ["KudiCircle daily digest -- %s (WAT, previous calendar day)"
             % day_s]

    real, tracker, verified = user_counts(db)
    m.update(real_users=real, tracker_users=tracker, verified_real=verified)
    signups = db.one("SELECT COUNT(*) FROM users WHERE " + REAL
                     + " AND " + on_day, (day_s,))
    m["signups"] = signups
    lines.append("Users: real %s | tracker %s/100 (incl. demo) | "
                 "email-verified real %s"
                 % (fmt_n(real), fmt_n(tracker), fmt_n(verified)))
    lines.append("Signups (real, %s WAT): %s" % (day_s, fmt_n(signups)))

    # Active: distinct REAL actors that day across the simplified
    # activity tables (subset of analytics.go activityUnion).
    parts = []
    for table, col in (("posts", "author_id"), ("comments", "author_id"),
                       ("messages", "from_id"), ("jobs", "client_id"),
                       ("proposals", "freelancer_id"),
                       ("contracts", "client_id"),
                       ("contracts", "freelancer_id")):
        if db.has(table, col, "created_at"):
            parts.append("SELECT %s AS user_id, created_at FROM %s"
                         % (col, table))
    active = None
    if parts:
        active = db.one(
            "SELECT COUNT(DISTINCT a.user_id) FROM (%s) a "
            "JOIN users u ON u.id=a.user_id WHERE %s "
            "AND date(a.created_at,'+1 hour')=?"
            % (" UNION ALL ".join(parts), REAL_U), (day_s,))
    m["active_real"] = active
    lines.append("Active real users that day (posts/comments/messages/"
                 "jobs/proposals/contracts): %s" % fmt_n(active))

    created = {}
    for label, table in (("jobs", "jobs"), ("proposals", "proposals"),
                         ("contracts", "contracts")):
        created[label] = (db.one("SELECT COUNT(*) FROM %s WHERE %s"
                                 % (table, on_day), (day_s,))
                          if db.has(table, "created_at") else None)
    m["created"] = created
    lines.append("Created that day: jobs %s | proposals %s | contracts %s"
                 % (fmt_n(created["jobs"]), fmt_n(created["proposals"]),
                    fmt_n(created["contracts"])))

    dep_count = dep_sum = None
    if db.has("ledger_transactions", "kind", "gross_kobo", "created_at"):
        dep_count = db.one("SELECT COUNT(*) FROM ledger_transactions "
                           "WHERE kind='deposit' AND " + on_day, (day_s,))
        dep_sum = db.one("SELECT COALESCE(SUM(gross_kobo),0) "
                         "FROM ledger_transactions WHERE kind='deposit' "
                         "AND " + on_day, (day_s,))
    fee_day = fees(db, " AND date(t.created_at,'+1 hour')=?", (day_s,))
    m.update(deposits_count=dep_count, deposits_gross_kobo=dep_sum,
             fees_kobo=fee_day)
    lines.append("Deposits that day: %s totalling %s gross | fees "
                 "collected: %s"
                 % (fmt_n(dep_count), fmt_money(dep_sum),
                    fmt_money(fee_day)))

    def queue(table, where):
        return (db.one("SELECT COUNT(*) FROM %s WHERE %s" % (table, where))
                if db.has(table, "status") else None)

    disputes = queue("contracts", "status='disputed'")
    cashouts = queue("cashout_requests", "status='pending'")
    reports = queue("reports", "status='open'")
    abuse = queue("abuse_flags", "status='open'")
    m["queues"] = {"disputes": disputes, "cashouts_pending": cashouts,
                   "reports_open": reports, "abuse_open": abuse}
    lines.append("Queues now: disputes %s | cashouts pending %s | "
                 "reports open %s | abuse flags open %s"
                 % (fmt_n(disputes), fmt_n(cashouts), fmt_n(reports),
                    fmt_n(abuse)))

    ops = {1: None, 2: None, 3: None}
    if db.has("ops_events", "severity", "acked_at"):
        ops = {1: 0, 2: 0, 3: 0}
        for sev, n in db.rows("SELECT severity,COUNT(*) FROM ops_events "
                              "WHERE acked_at IS NULL GROUP BY severity") or []:
            if sev in ops:
                ops[sev] = n
    m["ops_unacked"] = {"sev%d" % k: v for k, v in ops.items()}
    lines.append("Ops unacked: sev3 %s | sev2 %s | sev1 %s"
                 % (fmt_n(ops[3]), fmt_n(ops[2]), fmt_n(ops[1])))

    escrow = platform = None
    if db.has("ledger_accounts", "id", "balance_kobo"):
        escrow = db.one("SELECT balance_kobo FROM ledger_accounts "
                        "WHERE id='escrow'")
        platform = db.one("SELECT balance_kobo FROM ledger_accounts "
                          "WHERE id='platform'")
    m.update(escrow_held_kobo=escrow, platform_balance_kobo=platform)
    lines.append("Money held: escrow %s | platform balance %s"
                 % (fmt_money(escrow), fmt_money(platform)))
    return lines, m


def weekly(db, now_utc):
    since = (now_utc - timedelta(days=7)).strftime("%Y-%m-%d %H:%M:%S")
    m = {"mode": "weekly", "since_utc": since}
    lines = ["KudiCircle weekly digest -- last 7 days to %s UTC"
             % now_utc.strftime("%Y-%m-%d %H:%M")]

    real, tracker, verified = user_counts(db)
    profile = None
    if db.has("users", "avatar_url", "bio", "location") \
            and db.has("freelancer_profiles", "user_id", "headline"):
        profile = db.one(
            "SELECT COUNT(*) FROM users u WHERE " + REAL_U
            + " AND TRIM(u.avatar_url)<>'' AND TRIM(u.bio)<>'' "
              "AND TRIM(u.location)<>'' AND EXISTS (SELECT 1 FROM "
              "freelancer_profiles fp WHERE fp.user_id=u.id "
              "AND TRIM(fp.headline)<>'')")
    posters = funders = None
    if db.has("jobs", "client_id"):
        posters = db.one("SELECT COUNT(DISTINCT j.client_id) FROM jobs j "
                         "JOIN users u ON u.id=j.client_id WHERE " + REAL_U)
    if db.has("ledger_transactions", "kind", "actor_id"):
        funders = db.one(
            "SELECT COUNT(DISTINCT t.actor_id) FROM ledger_transactions t "
            "JOIN users u ON u.id=t.actor_id WHERE t.kind IN "
            + ESCROW_KINDS + " AND " + REAL_U)
    funnel = [("signups (real, all-time)", real),
              ("email verified", verified),
              ("core profile complete (avatar+bio+location+"
               "freelancer headline)", profile),
              ("posted >=1 job", posters),
              ("funded escrow >=1 time", funders)]
    m["funnel"] = {label.split(" (")[0].replace(" ", "_"): v
                   for label, v in funnel}
    lines.append("Funnel (all-time, REAL users; each step is a current-"
                 "state count, not a tracked cohort):")
    prev = None
    for label, value in funnel:
        lines.append("  %-58s %6s  (%s of signups, %s of previous step)"
                     % (label, fmt_n(value), pct(value, real),
                        pct(value, prev) if prev is not None else "-"))
        prev = value
    lines.append("  Caveats: no verified_at / profile-completed_at "
                 "timestamps exist, so steps 2-3 cannot be dated or "
                 "ordered; a user can appear in a later step without "
                 "an earlier one (e.g. funded escrow without a "
                 "freelancer headline). Read as snapshots, not flow.")

    signups7 = db.one("SELECT COUNT(*) FROM users WHERE " + REAL
                      + " AND created_at>=?", (since,))
    jobs7 = (db.one("SELECT COUNT(*) FROM jobs WHERE created_at>=?",
                    (since,)) if db.has("jobs", "created_at") else None)
    posters7 = funders7 = None
    if db.has("jobs", "client_id", "created_at"):
        posters7 = db.one(
            "SELECT COUNT(DISTINCT j.client_id) FROM jobs j "
            "JOIN users u ON u.id=j.client_id WHERE " + REAL_U
            + " AND j.created_at>=?", (since,))
    if db.has("ledger_transactions", "kind", "actor_id", "created_at"):
        funders7 = db.one(
            "SELECT COUNT(DISTINCT t.actor_id) FROM ledger_transactions t "
            "JOIN users u ON u.id=t.actor_id WHERE t.kind IN "
            + ESCROW_KINDS + " AND " + REAL_U + " AND t.created_at>=?",
            (since,))
    gmv7 = (db.one("SELECT COALESCE(SUM(amount_kobo),0) FROM contracts "
                   "WHERE created_at>=?", (since,))
            if db.has("contracts", "amount_kobo", "created_at") else None)
    m.update(signups_7d=signups7, jobs_7d=jobs7, posters_7d=posters7,
             funders_7d=funders7, gmv_7d_kobo=gmv7,
             real_users=real, tracker_users=tracker)
    lines.append("Last 7d: signups (real) %s | jobs created %s by %s "
                 "distinct real posters | %s distinct real escrow "
                 "funders" % (fmt_n(signups7), fmt_n(jobs7),
                              fmt_n(posters7), fmt_n(funders7)))
    lines.append("Last 7d GMV (SUM contracts.amount_kobo created, all "
                 "statuses): %s" % fmt_money(gmv7))

    fee_rows = None
    if db.has("ledger_transactions", "kind", "fee_kobo", "created_at") \
            and db.has("ledger_entries", "account_id", "amount_kobo"):
        fee_rows = db.rows(
            "SELECT t.kind, SUM(t.fee_kobo) FROM ledger_transactions t "
            "WHERE " + FEE_WHERE + " AND t.created_at>=? "
            "GROUP BY t.kind ORDER BY 2 DESC", (since,))
    if fee_rows is None:
        lines.append("Last 7d fees collected by kind: n/a")
        m["fees_7d_by_kind_kobo"] = None
    elif not fee_rows:
        lines.append("Last 7d fees collected by kind: none")
        m["fees_7d_by_kind_kobo"] = {}
    else:
        m["fees_7d_by_kind_kobo"] = {k: v for k, v in fee_rows}
        lines.append("Last 7d fees collected by kind: " + " | ".join(
            "%s %s" % (k, fmt_money(v)) for k, v in fee_rows)
            + " | total %s" % fmt_money(sum(v for _, v in fee_rows)))

    lines.append("Users: real %s | tracker %s/100 (incl. demo; tracker "
                 "definition differs from real -- see header)"
                 % (fmt_n(real), fmt_n(tracker)))
    return lines, m


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--mode", choices=("daily", "weekly"), default="daily")
    ap.add_argument("--db", default=os.environ.get(
        "DB_PATH", os.path.expanduser("~/mercureal-chat/data/circle.db")))
    ap.add_argument("--backup-dir", default=os.environ.get("BACKUP_DIR"))
    ap.add_argument("--ssl-days", type=int, default=None)
    ap.add_argument("--ssl-host", default="kudicircle.qd.je")
    ap.add_argument("--no-ssl", action="store_true")
    ap.add_argument("--json-out", default=None)
    ap.add_argument("--now", default=None,
                    help='UTC "YYYY-MM-DD HH:MM:SS" override (tests)')
    args = ap.parse_args(argv)

    if args.now:
        try:
            now_utc = datetime.strptime(
                args.now, "%Y-%m-%d %H:%M:%S").replace(tzinfo=timezone.utc)
        except ValueError:
            print("ops-digest: --now must be 'YYYY-MM-DD HH:MM:SS' (UTC)",
                  file=sys.stderr)
            return 2
    else:
        now_utc = datetime.now(timezone.utc)

    if not os.path.isfile(args.db):
        print("ops-digest: DB not found: %s" % args.db, file=sys.stderr)
        return 2
    try:
        db = DB(args.db)
    except sqlite3.Error as exc:
        print("ops-digest: cannot open DB read-only: %s" % exc,
              file=sys.stderr)
        return 2
    if "users" not in db.tables:
        print("ops-digest: no users table in %s -- wrong file?" % args.db,
              file=sys.stderr)
        return 2

    backup_dir = args.backup_dir or os.path.join(
        os.path.dirname(os.path.abspath(args.db)), "..", "backups")
    lines, metrics = (daily if args.mode == "daily" else weekly)(db, now_utc)

    disk_pct, ram_mib, backup_age_h, backup_name = system_stats(
        args.db, backup_dir)
    if args.no_ssl:
        ssl = None
    elif args.ssl_days is not None:
        ssl = args.ssl_days
    else:
        ssl = ssl_days_left(args.ssl_host)
    metrics.update(disk_pct=disk_pct, ram_avail_mib=ram_mib,
                   backup_age_hours=backup_age_h, backup_file=backup_name,
                   ssl_days_left=ssl,
                   generated_at_utc=now_utc.strftime("%Y-%m-%dT%H:%M:%SZ"))
    lines.append(
        "System: disk %s used | RAM available %s | newest backup %s | "
        "SSL %s" % (
            ("%d%%" % disk_pct) if disk_pct is not None else "n/a",
            ("%d MiB" % ram_mib) if ram_mib is not None else "n/a",
            ("%.1fh old (%s)" % (backup_age_h, backup_name))
            if backup_age_h is not None else "none found",
            ("%d days left" % ssl) if ssl is not None else "n/a"))
    lines.append("Definitions: REAL = is_test=0, not banned/deactivated, "
                 "email not *@demo*; TRACKER = same but demo included. "
                 "Fees = fee_kobo collected to platform account.")
    print("\n".join(lines))

    if args.json_out:
        try:
            with open(args.json_out, "a", encoding="utf-8") as fh:
                fh.write(json.dumps(metrics, sort_keys=True) + "\n")
        except OSError as exc:
            print("ops-digest: cannot append --json-out: %s" % exc,
                  file=sys.stderr)
            return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
