# KudiCircle — Fun features + Security & Responsiveness Audit (16 Dec 2026)

Order per Lee: fun interactive retention features first, then general security audit + responsiveness audit, fixing what needed fixing. Coordinated with tap-navigation (bc4fd43) and social-login (3465d14) agents running concurrently.

## 1. Fun hub (🎡 More → Fun, feed entry card)

Kudi Points only — non-withdrawable score, no convert/transfer/spend endpoint, wallet untouched. EN/Hausa, mobile-first.

- **Daily check-in streak** (WAT day): +10, +20 bonus every 7th consecutive day, idempotent.
- **Daily quiz**: 14 rotating EN/Hausa questions (money safety, escrow, Hausa, Nigeria), answer key never sent before answering, +15 correct / +2 participation, one per day, % correct today.
- **Daily Bonus Wheel**: once/day, server-side crypto/rand, guaranteed 5–30 points, no stakes/losses framing, reduced-motion respected.
- **Weekly challenges** (server-verified real actions): post +20, comment on others' posts ×3 +15 (self-comments excluded), follow someone new +10 (test/demo/banned excluded), check in 3 days +15.
- **Achievements**: first post, complete profile, first friend, 7-day streak, 5 correct quizzes.
- **Weekly leaderboard** (WAT Mon–Sun): top 10 + own rank, excludes test/demo/banned/deactivated, tappable profiles.
- Anti-gaming: `UNIQUE(user_id,kind,ref)` points ledger, PK(user,day) quiz/wheel, auth + origin check + rate limits, banned/deactivated blocked.

Endpoints: `GET /api/fun`, `POST /api/fun/checkin|quiz/answer|wheel/spin|challenges/{key}/claim|achievements/{key}/claim`.

## 2. Security audit — 20 findings, all fixed

High: escrow-freeze bypass via non-admin payout paths (now central check in release/refund/partial + tips/milestone/hourly/dispute, admin refund escape hatch); backup download now POST + master step-up, pending TOTP expires 15 min, **TOTP secrets encrypted at rest** (AES-256-GCM, `TOTP_ENCRYPTION_KEY` generated on VM in `~/mercureal-chat/totp.env` mode 600 — Lee should copy it to his password manager; losing it makes encrypted secrets unreadable); TOTP disable/recovery-regen require second factor + session revocation.

Med-high: auth-link base fail-closed to allowlisted hosts; auth links no longer logged in prod; discovery privacy/blocks/deactivation enforced; custom-offer payer-state + 7-day expiry; data-export step-up; reactivation shares login lockout/captcha/TOTP with generic responses.

Medium: idempotency fingerprint (409 on mismatch); credential-change token/session invalidation; assistant exact-host link allowlist + global LLM cap; referral requires ≥₦1,000 released; content guards on quote/draft-publish/message-edit + banned scheduled authors skipped; blocked-pair notification/push suppression + interview/payment-request block checks; offline outbox user-bound + cleared on logout; skill tests 3/24h cap; forgot-password per-account cooldown; step-up limiter counts failures only; report action atomic claim + step-up for ban.

Deferred (noted): OAuth set-password token invalidation (oauth.go, concurrent agent), engage-digest unsubscribe link routing. Skill-test exact score retained (UI displays it).

Verified-good (no action): CSP/headers/CSRF, bcrypt+lockout+captcha, hashed tokens/sessions, OAuth PKCE/JWKS, parameterized SQL, no dangerouslySetInnerHTML, upload validation, integer-kobo double-entry ledger, append-only audit, public-verify limits, SSRF allowlists, minimal deps, CI govulncheck/audit/gitleaks.

## 3. Responsiveness audit — P1/P2/P3 all fixed

P1: desktop header nav wraps (17 items overflowed 768–1024); landing header nav xl-only + 320px CTA no longer clipped; coarse-pointer 44px rule scoped with `.kc-compact` (badge chips/toggle/camera/avatar density restored); escrow/shortcuts modals max-h + scroll.
P2: icon-only sign-out on mobile; bottom-nav small-screen sizing; People cards 2-col; post-header identity flex; captcha stacks; job dialog portalled; reaction picker 44px + backdrop close; Market inputs fluid.
P3: profile counts, compare dt, messages short-screen height, overflow-wrap for span/div/headings, svg height auto (layered), code inputs fluid, footer link targets.

## Verification & deploy

- `go vet` clean, full `go test ./...` PASS (incl. 8 fun tests + 11 audit-fix tests), `tsc -b` + vite build clean.
- Encrypted backup run before deploy; previous binary/dist kept (`circle-server.prev`, `dist.prev`).
- Live: https://kudicircle.qd.je + DuckDNS healthz 200, new bundle serving, `/api/fun` unauthenticated 401, backup GET 404 (POST+step-up only).
- Caveat: no headless browser — Lee to hard-refresh and tap More → 🎡 Fun at phone width.
