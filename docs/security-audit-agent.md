# Security audit agent (read-only, flag-only)

`deploy/security-audit.py` checks, without exploiting or changing anything:

- Live security headers, HTTP→HTTPS redirect, TLS expiry (direct socket;
  skipped behind an egress proxy — run on the VM for the cert check)
- Anonymous auth boundaries on private endpoints; sensitive paths
  (`.env`, `.git/config`, DB, env files) must not be public
- Source presence of money guards (cash-out admin approval, Paystack webhook
  signature, origin/CSRF, idempotency), rate limits (auth, mutation, login
  lockout), password hashing, HttpOnly sessions
- Dependency manifests present; secret patterns in source (file/line/type
  only — values are never printed)

Run: `python3 deploy/security-audit.py --repo . --out report.md`
Exit 2 when a high finding exists (cron alerting). Fixes go through PR +
MercuReal approval; the agent never bans, freezes, or moves money.
Internal ops tool — not user-facing, so no support-KB entry.

Weekly on the VM: `kudicircle-security-audit.timer` (Mon 03:30 UTC /
04:30 WAT, persistent) runs `deploy/security-audit-weekly.sh`, which
refreshes a shallow clone of the public repo at
`~/mercureal-chat/security-audit-repo`, writes reports to
`~/mercureal-chat/security-audit-reports/` (newest 12 kept), and emails
MercuReal via `smtp.env` **only** when high findings exist. Units live
in `deploy/kudicircle-security-audit.{service,timer}` and are installed
to `/etc/systemd/system/`.
