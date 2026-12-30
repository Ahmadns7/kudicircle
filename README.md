# KudiCircle

[![Setup manual](https://gitmanual.com/Ahmadns7/kudicircle/badge.svg)](https://gitmanual.com/Ahmadns7/kudicircle)

[![Repo City](https://img.shields.io/badge/Repo%20City-explore%20the%20codebase%20as%20a%20city-583714?style=for-the-badge)](https://ahmadns7.github.io/kudicircle/repo-city/)

> **🏙️ KudiCircle Repo City** — an explorable Three.js city built from this
> repository: one building per file (249 files), folders as districts,
> taller buildings for larger files. Tap a building to see its file.
> Explore it live: **https://ahmadns7.github.io/kudicircle/repo-city/**
> (source: [`docs/repo-city/index.html`](docs/repo-city/index.html), a single
> self-contained file you can also download and open offline).
> DEMO visualization — file names/sizes only, no code or secrets.

**English** | [Hausa](README.ha.md)

**Live: https://kudicircle.qd.je** (fallback: https://kudicircle.duckdns.org)

A modern social-network core built from scratch by Ahmad Nasir Sadiq of
MercuReal Tech Solutions. Original code and UI — Go API + React frontend,
SQLite storage, single binary deployment.

## Implemented features

- Accounts: signup (name, chosen username with availability check, email,
  password + confirm, strength meter, show/hide) and login by email OR
  username (case/whitespace-insensitive), remember-me (30-day) vs
  browser-session cookies, bcrypt passwords, hashed session tokens,
  session list/revoke + sign-out-everywhere, login throttling (CAPTCHA
  after 3 failures, 15-minute lockout after 10), generic errors that do
  not reveal whether an account exists
- Bot protection: self-hosted maths CAPTCHA (server-generated SVG, hashed
  single-use answers, 5-minute expiry, refresh) on signup, forgot-password
  and after failed logins, plus a honeypot field and minimum form-fill time
- Password reset + email verification: expiring single-use tokens stored
  hashed, sent by email over SMTP when configured (links fall back to the
  server log via `sendAuthEmail` in `internal/app/auth.go` when it is not),
  with pending resets listed for admins at
  `GET /api/admin/password-resets`. Verification is non-blocking. New
  sign-ins also trigger a security-alert email.
  Set `PUBLIC_BASE_URL` for correct links behind a proxy, and
  `TRUST_PROXY=true` to trust `X-Forwarded-For`/`CF-Connecting-IP` for
  rate limiting (the cookie `Secure` flag already honours
  `X-Forwarded-Proto`, e.g. behind the Cloudflare tunnel)
- Profiles: name, bio, location, status/mood, avatar upload, online presence,
  and a dedicated Profile Settings page (`/settings/profile`, header avatar
  or More → Profile settings) for photos, headline, links, per-section
  privacy, language and account links; log out lives there behind a
  confirmation, never on the header icon
  (active within 5 minutes), profile pages with wall comments (guestbook),
  a GitHub-style profile README (safe markdown, Write/Preview, templates),
  and badges — Founder/Admin standout for staff, earnable badges for admins
  and users (including Top Fan and Top Interaction), up to 10 shown on a
  profile with auto-shrinking chips
- Feed: posts, photo posts (jpg/png/gif/webp, max 5MB), reactions
  (like/love/haha/wow/sad/angry), threaded comments with replies,
  shares/reposts with comment, saved/bookmarked posts, post editing,
  audience selector (public/friends/only-me, enforced server-side),
  polls with voting and percentage results, 30-second new-post polling
- Stories: 24-hour photo/text stories with tray, view tracking, author
  view counts, delete own
- Usernames: unique @handle from email prefix, editable, @mentions in
  posts/comments/stories notify the mentioned user
- Follows: follow/unfollow separate from friends, follower/following counts
- Events: create, upcoming list, going/interested RSVPs with counts
- Marketplace: naira listings with photo/category, browse/search/filter,
  mark sold, message the seller
- Memories: on-this-day card (same month/day in past years, archive
  fallback for posts older than 30 days)
- Notes: long-form posts with a title
- Groups: create, list, join/leave, group-only posting and group pages,
  group rules, join approvals, and scoped group admin/moderator rights
  enforced server-side (no site or wallet access)
- Friends: requests, accept, friend status on profiles
- Private messaging between friends, with search-as-you-type people pickers
  (non-friends get an Add Friend option instead):
  reactions, pins, typing/read receipts, plus **DM media** — photos
  (5MB), video (25MB, ≤2 min), voice notes (≤5 min) and documents
  (PDF/TXT/MD/CSV/DOCX/XLSX/PPTX/ZIP, 10MB) via attach sheet,
  drag-and-drop or paste, with preview tray, upload progress and retry.
  Attachments are private by construction: stored under
  `private_uploads/dm/` (0600, random names) and served only to the
  sender/recipient of a live message (identical 404 for everyone else);
  type is sniffed from magic bytes against an allowlist (executables,
  scripts, HTML/SVG and double extensions refused), photos are
  re-encoded with EXIF/GPS stripped (GIF/WebP metadata chunks removed),
  ZIP-based documents are entry-scanned (no macros/executables/traversal,
  zip-bomb caps) and always download as `application/octet-stream`.
  No antivirus engine runs on the small VM — this is allowlist +
  structural scanning, not AV. Deleting a message purges its files
- Notifications: friend requests/accepts, likes, reactions, comments and
  replies, shares, follows, mentions, event RSVPs, messages, pokes,
  wall comments, group joins — with unread count
- Pokes
- Search across people and posts
- Shoutbox: public sidebar messages
- Admin: master admin panel (More → Master panel) with master/admin/
  moderator roles, step-up confirmation on dangerous actions, badge
  award/revoke, an escrow dashboard (search by traceable ID, detail
  timeline, release/refund/freeze), and an append-only audit log with
  tap-to-open detail cards. New signups follow the founder account by
  default.
- Landing page for logged-out visitors, installable PWA (manifest,
  service worker, offline page), and SEO meta / `robots.txt` /
  `sitemap.xml` (see "SEO" below)
- Demo content seeding (`SEED_DEMO=true` or `-seed`; see "Demo seed"
  below) plus the older single demo admin (`DEMO_MODE=true`)

## Freelancing, wallet & escrow

**Payments are live via Paystack. Card details go only on Paystack
checkout; payout bank details go only in Wallet → Cash out.** Amounts are integer kobo in a double-entry, append-only
ledger (entries sum to zero; corrections are reversals). Every money action
is one `BEGIN IMMEDIATE` transaction with conditional status changes and a
required idempotency key; money routes check Origin and are rate-limited.
Money moves between users only through contracts — no direct transfers.

- Wallet: available balance, escrow held/earning, pending cash-outs,
  paginated history. Add money from ₦100, no daily deposit or cash-out limit (1% deposit fee).
  Cash out from ₦500 (₦100 flat fee, admin approval, cancel while pending,
  reject with reason refunds in full)
- Freelancer profiles: headline, about, up to 10 skills, availability,
  up to 12 portfolio items; directory with keyword/skill search, linked from
  normal profiles, plus a **Recommended freelancers** section (featured
  first, then completed contracts, rating, recent activity)
- Services: ₦500–₦1,000,000, 1–90 day delivery, up to 3 images,
  active/paused. Hire funds escrow; freelancer accepts or declines
  (full refund); client can cancel before acceptance
- Jobs: budget, skills, optional deadline; one proposal per freelancer
  (editable/withdrawable while pending, visible only to client, that
  freelancer, admins). Hiring fills the job and notifies other applicants;
  after a refund the client can reopen
- Contracts & escrow: pending acceptance → in progress → delivered →
  completed/cancelled/disputed/resolved. Private delivery files (access
  checked on every download), request-changes loop, no auto-release
  (freelancer can ask an admin to decide 3 days after delivery), disputes
  freeze escrow with written statements, admin release/refund/split with a
  written reason (admins cannot resolve their own contracts). Commission
  5% from the freelancer's share on release, rate snapshotted at funding
- Ratings: 1–5 stars + review after a completed/resolved contract, one per
  party per contract, average/count on freelancer profiles and services
- Featured listings: feature a service or open job for ₦1,000 / 7 days
  (shown first with a label; rebuying extends; expiry checked in queries)
- Platform wallet & admin: balance, fee totals by type with date filter,
  history, cash-out and dispute queues, admin-editable fees (0–30%,
  ₦0–₦10,000 flat) with a change log, and a "Check books" ledger audit.
  Banned users cannot move money; admins can still settle their contracts
  and cash-outs

### Marketplace upgrades (top-platform features)

Inspired by Upwork, Fiverr, Freelancer.com, Toptal, PeoplePerHour, Guru,
Contra, 99designs, FlexJobs, and Truelancer — original implementation:

- **Milestones**: client splits escrow into milestones; freelancer submits,
  client approves for partial release (commission per milestone)
- **Service packages**: up to 3 tiers (Basic/Standard/Premium) with delivery
  days + revision counts, paid add-ons/extras, and per-service FAQ; hiring a
  package + add-ons funds the combined total into escrow
- **Hourly contracts + work diary**: custom hourly offers with rate and
  weekly limit; freelancer logs time with memos, client approves entries for
  payment from the escrow cap, ending refunds unused escrow
- **Contests**: prize funded into escrow up front, entries (optional blind
  mode), winner paid minus commission, cancel refunds the prize
- **Invites, shortlists, rehire**: invite freelancers to a job, favorite/
  shortlist profiles, one-click rehire offer after a completed contract
- **Saved searches, job alerts, matched jobs**: alerts notify freelancers
  when a matching job posts; recommended jobs ranked by skill overlap
- **Skill tests, badges, identity verification**: short original quizzes
  (80%+ earns a tested badge); admins grant identity-verified badges
- **Seller levels & success score**: New/Rising/Level 1/Level 2/Top Rated
  from completions, ratings, and success score, plus response-time stats
- **Earnings analytics**: 12-month in/out chart, proposal conversion,
  contract counts, repeat clients
- **Custom offers**: direct-hire offers and freelancer quotes (fixed or
  hourly); acceptance funds escrow and starts the contract

### Admin dashboard, push notifications & referrals

- **Admin dashboard** (admins only, `GET /api/admin/analytics`): totals
  (users, freelancers, services, jobs, open disputes, pending cash-outs,
  platform/escrow/paid-out balances, GMV + completed GMV, referrals,
  push subscriptions), contracts by state, platform earnings by fee type,
  30-day signup/contract chart, recent signups, and queue counts
  (disputes, cash-outs, password resets). Cash-out/dispute actions stay in
  the Wallet admin section.
- **Push notifications**: standards-based Web Push (RFC 8291
  `aes128gcm` payload encryption + RFC 8292 VAPID), implemented with the
  Go standard library — no push-service account or external dependency
  beyond the browser's own push service. VAPID keys come from
  `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` (base64url raw keys) if set,
  otherwise they are generated once and stored in the database
  (`app_settings`); `VAPID_SUBJECT` defaults to a `mailto:` contact.
  Users enable/disable per device from their profile or wallet; every
  in-app notification is also queued for push. Subscription endpoints are
  restricted to known browser push hosts (SSRF guard);
  `PUSH_ALLOW_LOCAL_ENDPOINTS=true` additionally allows localhost
  endpoints for local testing only — never enable it in production.
  Push requires HTTPS (or localhost) and, on iOS, an installed PWA.
- **Referrals**: every user has a referral code/link (`/?ref=CODE`, shown
  on profile and wallet with copy/share and stats). Signing up through a
  link records the referral; when the referee completes their **first**
  contract, referrer and referee each receive a ₦500 Kudi Credit bonus
  through the ledger (`referral_bonus` Kudi Credit, spendable inside
  KudiCircle only). Payment is idempotent (conditional status transition inside
  the contract-completion transaction), capped at 50 rewarded referrals
  per referrer, and self/invalid codes are ignored without blocking
  signup.

## 100-feature upgrade (Dec 2026)

Competitor research (Upwork/Fiverr/Freelancer/PeoplePerHour/Contra/Toptal/
Facebook/LinkedIn/X/Terawork/Jobberman/OPay/PalmPay/Chipper) and the full
checklist live in `docs/feature-research-100.md`. Implemented, grouped:
account security (TOTP 2FA + recovery codes enforced at login, security
events, step-up password/email change, deactivation, data export, privacy,
block/mute, reporting + moderation queue, panic freeze, checkup score);
profiles/discovery (completeness, availability, languages/timezone,
response/repeat stats, endorsements, recommendations, pins, views/PYMK,
trending skills/categories, faceted search, collections, share card);
jobs/contracts/messaging (screening questions, templates, comparison,
edit/withdraw, close/duplicate, timeline, revisions, tips via ledger,
notes, delivery versions, message reactions/edit/typing/receipts/pins/
search, quick replies, interviews); social/wallet (hashtags, bookmarks,
pinned/quote/drafts/scheduled posts, group rules/roles, event reminders,
comment reactions/edit, wallet search/CSV/statement, escrow explainer,
fee calculator, savings goals, payment requests and invoices,
trust score, scam detector); platform/design (notification prefs/quiet
hours/grouping/digest, admin users/audit/announcements/maintenance/flags,
feedback, help/rules/transparency, light/dark/system theme, text size,
reduced motion, data saver, keyboard shortcuts, offline drafts).
Hubs are under Discover / Work / Social / Security / Settings in the app.

## Trust & verification (Dec 2026)

- Every wallet transaction carries a unique, traceable `KC-TXN-…`
  reference; tapping a transaction opens a detail card with QR code,
  Share and Print receipt options
- Public verification at https://kudicircle.qd.je/verify — no account
  needed, paste a `KC-TXN-…` reference or an invoice verification link to
  confirm it is genuine; no private details are shown
- Invoices carry a QR code linking to their verification page
- Mobile-first UI: bottom-sheet action menus and a full responsive audit
  (no horizontal overflow, 44px tap targets, tables become cards on phones)

Contract escrow payments are processed via Paystack — see above.

## Latest additions (Dec 2026)

- Content translation: signed-in users can tap **🌐 Translate** on
  posts, jobs/services and messages to read them in Hausa, Yoruba,
  Igbo, Nigerian Pidgin or English (source auto-detected, original
  always one tap away). Text is sent to a translation provider only
  after that tap; public translations are cached by content hash,
  private message translations are not cached. Providers: Gemini
  when `GEMINI_API_KEY` is configured in the server environment,
  otherwise keyless MyMemory (Hausa/Yoruba/Igbo/English, limited
  anonymous quota) with a keyless fallback for Nigerian Pidgin.

- Social sign-in: Google and GitHub live (Facebook/X supported in code,
  enabled when their OAuth keys are configured), with secure account
  linking and a set-password step in onboarding for social signups
- Passkeys (WebAuthn): fingerprint/face/device-PIN sign-in and step-up
  confirmation; biometrics never leave the user's device. TOTP 2FA works
  with standard authenticator apps (QR setup)
- Telegram: @KudiCircleBot (verify transactions, browse jobs/services,
  fees, Ask Kudi assistant in English/Hausa, account linking and
  notifications, group commands, inline search, Mini App groundwork) and
  the @KudiCircleJobs channel, where new open jobs are posted; following
  the channel is an optional onboarding step that earns Kudi Points
- Ask Kudi / support agent: in-site AI assistant + Telegram `/support`
  with a versioned knowledge base (`internal/app/support_kb.json`,
  English/Hausa) that also generates the public Help FAQ — every
  feature PR must update it (see `docs/support-kb.md`). Signed-in
  (or Telegram-linked) users can check their own wallet, cash-out status,
  jobs, proposals, escrow and profile read-only; a stuck cash-out opens a
  sev3 ticket only if one is actually pending/failed (or the user insists),
  and other money/dispute problems open a support ticket and alert admins.
  It never moves money, bans/freezes anyone, or
  asks for passwords/OTPs/bank details
- Fun hub: daily check-in streaks, quiz, bonus wheel, weekly challenges
  and a leaderboard using non-withdrawable Kudi Points

## Categorised More menu + Toolbox (Dec 2026)

More is organised into smart categories — Profile & account (profile,
README, badges, verified, security, settings, master panel for staff),
Work, Money, Social, Discover, Fun and Admin (staff only) — with menu
search, pinned shortcuts, recents and collapsible sections. A further
100 useful features are documented and prioritised in
`docs/features-100-more.md`; 68 shipped in that run, including the
Toolbox (bio/proposal/invoice builders, rate/escrow/savings/budget
calculators —  planning only, caption/shoutout builders,
private notes, a task list and a reading list backed by
`/api/extras/*`, text/timezone/unit tools, Hausa phrase and proverb of
the day, pomodoro/breathing timers, and staff announcement/moderation
templates). Notes/tasks/links are private to each user, ownership-checked
on every request, and saved links are never fetched by the server.


## Ops, safety & growth automation (25 Dec 2026)

Live in production; money decisions always stay with a human admin.

- **Ops wake queue:** server records `ops_events` (cash-out requested,
  dispute, payout failed = severity 3 + Telegram DM to admin; escrow
  funded, deposit webhook failed, user report = severity 2; signup
  milestones 25/50/75/100 = digest). Public
  `GET /api/ops/ping-status` exposes opaque counts only, no user data.
- **Money reconciliation guard:** hourly ledger invariant checks plus
  a daily read-only Paystack balance snapshot (`recon_snapshots`);
  mismatch or unexplained-difference change raises severity 3. It
  never adjusts balances. Admin: `GET /api/admin/recon`, explainers
  via `POST /api/admin/recon/adjustments`.
- **Stuck-money watchdog:** hourly scan for cash-outs pending or
  approved-but-unpaid over 12h, disputes silent over 48h, escrow
  funded with no delivery over 7 days (or delivery window + 2).
  Alerts only; draft user messages (English/Hausa) at
  `GET /api/admin/stuck-money` are never auto-sent. The same loop
  reconciles pending Paystack admin actions and warns on stale
  backups / overdue restore drills.
- **Backups:** daily WAL-safe online backup, gzip + SHA-256,
  age-encrypted off-VM copy, weekly restore drill (Sun 04:00 WAT)
  that integrity-checks a restored copy without touching production.
  Encrypted sets are also pulled to the operator workspace daily;
  plaintext backups never leave the VM.
- **Fraud flags (flag-only):** hourly scan flags same bank account
  across accounts (HMAC hash, numbers never logged), rapid
  deposit-to-cash-out cycles, and referral-integrity problems into
  the existing admin abuse-flag queue. No automatic bans, freezes or
  user contact. Phone-based signals are not collected.
- **Digest & KPI:** daily 08:00 WAT ops digest and weekly Monday
  08:30 WAT KPI funnel (`deploy/ops-digest.py`, read-only). "Real"
  users exclude test/demo/banned/deactivated; the 100-user tracker
  count includes demo accounts and is always labelled separately.
- **Synthetic health check:** hourly systemd timer checks health,
  login shell + asset, public jobs/landing/fees, ping-status, SSL
  days left, disk and RAM; email only on state change. It never
  restarts anything (the outage guard owns restarts, max 3).
- **Deploy safety:** `deploy/deploy.sh` + `deploy/smoke.sh` —
  pre-deploy online DB backup, previous binary/dist snapshot,
  atomic swap, smoke test, one automatic rollback on failure.
  The database is never restored by rollback.
- **Job-match alerts:** new jobs instantly match opted-in
  freelancers by skill; saved-search, instant and hourly paths share
  one dedupe claim so nobody is notified twice. Telegram only goes
  to linked users with notifications enabled.
- **Activation segments:** admin-only segment counts (incomplete
  profile, verified with no job activity, dormant, last-seen
  unknown) with English/Hausa draft copy at
  `GET /api/admin/activation-segments`. Nothing is sent to users
  from this; sending needs explicit operator approval.
- **Trust signals:** `bank_verified` and `first_escrow` badges are
  computed on read; `GET /api/users/{id}/trust-signals` returns
  bank-name-verified as a boolean only (never bank details),
  completed escrow counts, and response time gated at 3+ responses.
  Phone verification is not collected, so there is no phone badge.
- **Telegram admin commands:** `/ops`, `/pending`, `/users` in a
  private chat for the admin-linked account only; aggregate counts,
  audit-logged, read-only. No money commands exist. The server
  registers them in the bot menu scoped to the admin chat only
  (public menu unchanged) at startup and on admin linking.
- **Admin money hardening:** Paystack admin release/refund require
  admin + origin check + per-user rate limit + step-up auth +
  written reason, claim a durable pending state before any external
  call, and reconcile idempotently after failures; admins cannot
  act on their own contracts. Mutating cookie-authenticated API
  requests without a same-origin Origin/Referer are rejected
  (machine webhooks keep their own signature/secret auth). Private
  file downloads re-check ownership/membership per request.

### Architecture decisions (KC-03/05/06)

- **Single instance is intentional.** One Go process + SQLite (WAL)
  on one small VM fits current scale and keeps operations simple.
  In-memory rate limiters, schedulers and dedupe assume one
  instance; running a second instance would double-fire jobs and
  split limiter state.
- **SQLite limits accepted for now:** one writer at a time
  (busy-timeout + small pool), no horizontal scaling. Move to
  Postgres + Redis (shared limiters/queues/locks) only before any
  multi-instance deployment, not as a rewrite for its own sake.
- **Passwords:** bcrypt at DefaultCost (10), measured ~73 ms per
  compare on the build machine, with dummy-hash comparison for
  unknown accounts. Argon2id with rehash-on-login is the planned
  future migration; no disruptive password migration now.

## Run

```bash
cd web && npm install && npm run build && cd ..
go build -o circle-server ./cmd/server
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
```

### Environment variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8080` | Listen address. Keep it on localhost behind a reverse proxy / tunnel; only bind wider deliberately. |
| `DATA_DIR` | `./data` | SQLite database (`circle.db`, WAL mode) plus `uploads/` (public images) and `private_uploads/` (contract delivery files). Back this directory up — see "Backups & monitoring". |
| `WEB_DIR` | `./web/dist` | Built frontend to serve. |
| `SECURE_COOKIES` | _(unset)_ | Set `true` behind HTTPS so session cookies get the `Secure` flag. |
| `PUBLIC_BASE_URL` | _(unset)_ | Public origin, e.g. `https://your-domain.example` (no trailing path). Used to build password-reset / email-verification links; set it whenever the site is reached through a proxy or tunnel so links point at the real domain. |
| `TRUST_PROXY` | _(unset)_ | Set `true` **only** when a trusted proxy/tunnel in front of the server sets `X-Forwarded-For` / `CF-Connecting-IP`, so rate limiting uses the real client IP. Leave unset if clients can reach the server directly — otherwise they can spoof those headers. |
| `SEED_DEMO` | _(unset)_ | Set `true` to seed demo users/content on startup (see "Demo seed"). Equivalent to the `-seed` flag. Turn it off again after seeding. |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` | _(generated + stored in DB)_ | Optional Web Push VAPID key pair (base64url raw: 65-byte public point, 32-byte private scalar). Set both to pin keys across database resets; invalid values fail startup. |
| `VAPID_SUBJECT` | `mailto:sadiqahmadnasir7@gmail.com` | VAPID `sub` claim (a `mailto:` or `https:` contact URL). |
| `PUSH_ALLOW_LOCAL_ENDPOINTS` | _(unset)_ | Local testing only: allow `http://localhost` push endpoints. Never enable in production. |
| `OAUTH_GOOGLE_CLIENT_ID` / `_SECRET`, `OAUTH_GITHUB_*`, `OAUTH_FACEBOOK_*`, `OAUTH_X_*` | _(unset)_ | Social sign-in (Google/GitHub/Facebook/X). A provider's button appears only when both its ID and secret are set. See `docs/social-login-setup.md`. |
| `DEMO_MODE` | _(unset)_ | Older single-account demo: on an **empty** database, seeds a demo admin (`demo@mercureal.chat` / `demo-password`). Never enable on a public instance without changing that password. |

Deployment helpers (daily backups, healthcheck, restore) live in
`deploy/` — see "Backups & monitoring" below.

## Landing page & PWA

Logged-out visitors get a public landing page explaining KudiCircle
(social + freelancing +  wallet/escrow) with sign-up / log-in
calls to action; signed-in users go straight into the app. The landing
page is the indexable public face of the site (see "SEO").

KudiCircle is an installable PWA: a web app manifest plus a service
worker with an offline page.

- **Install**: in a supporting browser, use "Install app" / "Add to Home
  Screen". Installation requires HTTPS (or `localhost` for development);
  it will not be offered over plain HTTP on a public address.
- **Offline behaviour**: the service worker caches the app shell and
  static assets, so repeat visits load fast and, with no connection, the
  cached shell / offline page is shown instead of a browser error.
  Anything that needs the server — feed, messages, wallet, uploads —
  requires a connection and simply fails/retries until you are back
  online; actions are not queued offline.
- **Cache policy**: static assets are cached by the service worker;
  authenticated API responses are not served from cache, so one user's
  data is never shown to another from a shared device cache. After a
  deploy, the new service worker takes over on a subsequent visit —
  if a client looks stale, close and reopen the app, or hard-refresh /
  clear site data for the domain.

## Demo seed

For demos and screenshots, seed sample accounts and content so the feed,
freelancer directory and marketplace are not empty:

```bash
SEED_DEMO=true ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
# or, equivalently, pass the flag when starting:
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server -seed
```

- Demo accounts are recognisable: usernames start with `demo_` and email
  addresses are on the `@demo.kudicircle.local` domain, with sample
  social/freelancing content attached to them.
- All demo money is the same **** money as the rest of the
  wallet — no real funds, no payment gateway.
- Seed a fresh/demo instance, not a production database with real users,
  and turn `SEED_DEMO` back off (drop `-seed`) once seeded so restarts
  do not re-seed.
- This is separate from `DEMO_MODE=true`, which only creates the single
  demo admin on an empty database (see the env table above).

### Removing demo data

Do not just delete demo rows. The wallet ledger is **append-only**
(double-entry; corrections are reversals), so deleting demo users or
ledger entries would unbalance the books and break the "Check books"
audit. Instead, ban/hide the demo accounts and leave the ledger intact:

```sql
-- Identify demo users first:
SELECT id, username, email, is_banned
FROM users
WHERE email LIKE '%@demo.kudicircle.local';

-- Ban them (prevents sign-in; banned users are excluded from people
-- lists, search and the freelancer directory) and kill their sessions.
-- The admin UI's ban action does the same thing.
UPDATE users SET is_banned = 1
WHERE email LIKE '%@demo.kudicircle.local';
DELETE FROM sessions
WHERE user_id IN (SELECT id FROM users
                  WHERE email LIKE '%@demo.kudicircle.local');
```

Run that with the server stopped, or use the admin UI. Demo posts,
services and jobs can be deleted/paused through the normal admin and
owner controls if you want them out of sight; any  balances
stay in the ledger as history. If you need a truly clean slate, restore
a pre-seed backup (see below) or start from a fresh `DATA_DIR` — that
is the only supported way to make demo money disappear.

## Backups & monitoring

Tooling lives in `deploy/`; full runbook in [`deploy/BACKUP.md`](deploy/BACKUP.md):

| File | Purpose |
| --- | --- |
| `deploy/backup.sh` | Daily backup: WAL-safe SQLite online backup (sqlite3 CLI `.backup`, else python3's sqlite3 backup API), `PRAGMA integrity_check` on the copy, gzipped with a SHA-256 sidecar, plus `uploads/` and `private_uploads/` as `tar.gz`. Keeps the newest 14 sets. Safe to run while the server is up. |
| `deploy/kudicircle-backup.service` / `.timer` | systemd oneshot + daily timer (`Persistent=true`, randomized delay) running the backup as `ubuntu`. |
| `deploy/healthcheck.sh` | Probes `/healthz` (process up) and `/readyz` (process + database) with a timeout; exit 0/1, optional failure webhook. |
| `deploy/restore.sh` | Restores a chosen backup DB (`.db.gz` or legacy `.db`) with checksum + integrity checks, confirmation, running-server refusal, and a kept pre-restore copy. |
| `deploy/uptime-alert.sh` + `kudicircle-uptime.service` / `.timer` | Every 5 minutes: local + public `/healthz`, disk, and service checks; emails the admin via `~/mercureal-chat/smtp.env` only on state change (one DOWN, one RECOVERED). Log: `~/mercureal-chat/logs/uptime.log`. |

Backup files are timestamped (UTC): `circle-YYYYMMDDTHHMMSSZ.db.gz`
(+ `.sha256` sidecar), `uploads-YYYYMMDDTHHMMSSZ.tar.gz`,
`private_uploads-YYYYMMDDTHHMMSSZ.tar.gz`, created mode `0600` —
`private_uploads` contains private contract delivery files, so treat
every backup as sensitive. Rotation keeps the newest 14 backup sets
and deletes only files matching those names. Admins can download the
latest DB backup from `GET /api/admin/backup/latest` (signed-in admin
only; audit-logged).

`backup.sh` environment: `DATA_DIR` (default `~/mercureal-chat/data`),
`BACKUP_DIR` (default `~/mercureal-chat/backups`), `RETENTION_COUNT`
(default `14`; `0` keeps everything), `RETENTION_DAYS` (optional extra
age limit, unset by default). If neither the sqlite3 CLI nor
python3 exists it refuses to copy a live WAL database; install sqlite3
(`sudo apt install sqlite3`), or stop the server and re-run with
`STOPPED_COPY=1` for an unverified plain copy (saved as
`*.db.unverified`, exit non-zero so you notice).

### Install the daily backup timer (VM)

Paths in the units assume the VM layout `/home/ubuntu/mercureal-chat/`
with data in `/home/ubuntu/mercureal-chat/data/`; edit the units first
if your checkout lives elsewhere.

```bash
cd ~/mercureal-chat
chmod +x deploy/backup.sh deploy/healthcheck.sh deploy/restore.sh deploy/uptime-alert.sh
sudo cp deploy/kudicircle-backup.service deploy/kudicircle-backup.timer \
        deploy/kudicircle-uptime.service deploy/kudicircle-uptime.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now kudicircle-backup.timer kudicircle-uptime.timer
systemctl list-timers 'kudicircle-*' --no-pager  # next scheduled runs
sudo systemctl start kudicircle-backup.service  # test run right now
journalctl -u kudicircle-backup.service -n 50 --no-pager
ls -lh ~/mercureal-chat/backups/
```

### Restore

The server unit on the VM is `mercureal-chat` (the script's default;
pass `SERVICE_NAME` if yours differs — the script also refuses
to run while a `circle-server` process is alive):

```bash
sudo systemctl stop mercureal-chat
FORCE=1 SERVICE_NAME=mercureal-chat \
  ~/mercureal-chat/deploy/restore.sh \
  ~/mercureal-chat/backups/circle-YYYYMMDDTHHMMSSZ.db.gz
# Optional: matching uploads from the same timestamp
tar -xzf ~/mercureal-chat/backups/uploads-YYYYMMDDTHHMMSSZ.tar.gz \
    -C ~/mercureal-chat/data
tar -xzf ~/mercureal-chat/backups/private_uploads-YYYYMMDDTHHMMSSZ.tar.gz \
    -C ~/mercureal-chat/data
sudo systemctl start mercureal-chat
~/mercureal-chat/deploy/healthcheck.sh
```

Without `FORCE=1` the script asks you to type `RESTORE` interactively
(and refuses in non-interactive shells). It integrity-checks the backup
before touching anything and keeps the replaced database as
`circle.db.pre-restore-<timestamp>` in `DATA_DIR` — delete that copy
only after the restored server checks out.

### Healthcheck

```bash
~/mercureal-chat/deploy/healthcheck.sh
# env: BASE_URL (default http://127.0.0.1:8080), TIMEOUT_SECONDS (default 5),
#      HEALTHCHECK_WEBHOOK_URL (optional; POSTs JSON on failure only,
#      containing service/status/base_url/failed_checks/timestamp — no secrets)
```

Cron example (every 5 minutes, log to a file):

```cron
*/5 * * * * BASE_URL=http://127.0.0.1:8080 /home/ubuntu/mercureal-chat/deploy/healthcheck.sh >> /home/ubuntu/mercureal-chat/healthcheck.log 2>&1
```

Or systemd: create `/etc/systemd/system/kudicircle-healthcheck.service`
(`Type=oneshot`, `User=ubuntu`,
`ExecStart=/home/ubuntu/mercureal-chat/deploy/healthcheck.sh`) and a
matching `.timer` with `OnCalendar=*:0/5` and
`WantedBy=timers.target`, then `sudo systemctl daemon-reload &&
sudo systemctl enable --now kudicircle-healthcheck.timer`. If you set
`HEALTHCHECK_WEBHOOK_URL`, prefer an `EnvironmentFile=` with mode `0600`
over putting a token-bearing URL directly in the unit. Check results
with `journalctl -u kudicircle-healthcheck.service`.

Note the default `BASE_URL` probes the server directly on localhost,
which is what you want for "is the app itself up". Point `BASE_URL` at
the public HTTPS URL instead if you also want to catch proxy/tunnel/DNS
failures.

### Uptime alerting (email on state change)

`deploy/uptime-alert.sh` runs every 5 minutes via
`kudicircle-uptime.timer`: local `http://localhost:8080/healthz`,
public `https://kudicircle.qd.je/healthz`, disk usage (<85%),
and the `mercureal-chat` + `caddy` units. It emails the admin using
`~/mercureal-chat/smtp.env` only when the set of failing checks
changes (one DOWN, one RECOVERED — no spam), logs every run to
`~/mercureal-chat/logs/uptime.log`, and keeps state in
`~/mercureal-chat/.uptime-state`. Test with
`deploy/uptime-alert.sh --dry-run` (no email) or `--test-alert`
(one labelled TEST email). It runs on the VM, so it cannot report a
total VM loss — add an external monitor for that. See
`deploy/BACKUP.md`.

### Copy backups off the VM

Backups on the same VM do not survive losing the VM. Regularly copy
`~/mercureal-chat/backups/` somewhere else — another machine, object
storage, a drive at home — e.g. from that other machine:

```bash
rsync -a ubuntu@YOUR_VM:~/mercureal-chat/backups/ ./kudicircle-backups/
```

Encrypt before putting backups on third-party storage (they contain
private delivery files and password hashes), keep at least one copy
that the VM itself cannot delete, and test a restore occasionally —
an untested backup is a hope, not a backup.

## SEO

The canonical public origin is **https://kudicircle.qd.je**. Absolute
URLs (canonical link, Open Graph / Twitter `og:url` and image, the
`Sitemap:` line in `robots.txt`, and every `<loc>` in `sitemap.xml`)
point there, and the server sets
`PUBLIC_BASE_URL=https://kudicircle.qd.je` so auth email, share and
invoice-verify links match. https://kudicircle.duckdns.org is kept
working only as a fallback address. Verify `/robots.txt` and
`/sitemap.xml` on the canonical domain after deploys. Authenticated
app routes are not public pages and do not belong in the sitemap.

## Contact

Ahmad Nasir Sadiq, MercuReal Tech Solutions — sadiqahmadnasir7@gmail.com ·
WhatsApp https://wa.me/2347083947529 · https://mercurealtechsolutions.gt.tc
