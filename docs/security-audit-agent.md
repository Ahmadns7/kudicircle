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
