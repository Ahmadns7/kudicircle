# MercuReal Chat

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
  hashed; no email service is connected yet, so links are written to the
  server log via `sendAuthEmail` in `internal/app/auth.go` (the plug-in
  point for SMTP later) and pending resets are listed for admins at
  `GET /api/admin/password-resets`. Verification is non-blocking.
  Set `PUBLIC_BASE_URL` for correct links behind a proxy, and
  `TRUST_PROXY=true` to trust `X-Forwarded-For`/`CF-Connecting-IP` for
  rate limiting (the cookie `Secure` flag already honours
  `X-Forwarded-Proto`, e.g. behind the Cloudflare tunnel)
- Profiles: name, bio, location, status/mood, avatar upload, online presence
  (active within 5 minutes), profile pages with wall comments (guestbook)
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
- Groups: create, list, join/leave, group-only posting and group pages
- Friends: requests, accept, friend status on profiles
- Private messaging between members
- Notifications: friend requests/accepts, likes, reactions, comments and
  replies, shares, follows, mentions, event RSVPs, messages, pokes,
  wall comments, group joins — with unread count
- Pokes
- Search across people and posts
- Shoutbox: public sidebar messages
- Admin: the first account (or the demo account) is admin; admins can delete
  any post and ban/unban users (banned users cannot sign in)
- Demo mode seeding (`DEMO_MODE=true`)

## Freelancing, wallet & escrow (test mode)

**Test mode only — no real money, no payment gateway, never enter card or
bank details.** Amounts are integer kobo in a double-entry, append-only
ledger (entries sum to zero; corrections are reversals). Every money action
is one `BEGIN IMMEDIATE` transaction with conditional status changes and a
required idempotency key; money routes check Origin and are rate-limited.
Money moves between users only through contracts — no direct transfers.

- Wallet: available balance, escrow held/earning, pending cash-outs,
  paginated history. Add test money ₦100–₦100,000/day (1% deposit fee).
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

## Run

```bash
cd web && npm install && npm run build && cd ..
go build -o circle-server ./cmd/server
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
```

Environment: `ADDR`, `DATA_DIR` (SQLite db + `uploads/`), `WEB_DIR`,
`SECURE_COOKIES=true` behind HTTPS, `DEMO_MODE=true` to seed a demo admin
(`demo@mercureal.chat` / `demo-password`) on an empty database.

Docker: see `Dockerfile` / `compose.yaml`; GitHub Actions publishes
`ghcr.io/ahmadns7/mercureal-chat:main`.

## Contact

Ahmad Nasir Sadiq, MercuReal Tech Solutions — sadiqahmadnasir7@gmail.com ·
WhatsApp https://wa.me/2347083947529 · https://mercurealtechsolutions.gt.tc
