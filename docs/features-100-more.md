# KudiCircle — 100 more useful features (16 Dec 2026 autopilot)

Lee asked for the More/nav to be reorganised into smart categories
(Profile, Work, Money, Social, Discover, Fun, Admin) and for **100 more
useful features**: documented here, prioritised, with as many as feasible
implemented safely in the same run.

Rules honoured throughout: **Paystack payments only** (no payment gateway,
real payments via Paystack; card details only on Paystack checkout, payout bank details only in Wallet → Cash out — calculators are educational and
labelled), security non-negotiable (auth + ownership checks on every new
endpoint, origin check + rate limit on writes, input caps, no server-side
fetching of user URLs), and maintenance/ untouched.

Status key: ✅ implemented in this run · 📋 prioritised backlog (documented,
not yet built — mostly needs schema/product decisions or a licensed
payment provider). Priority: P0 = do first, P1 = next, P2 = later.

## Navigation & shell (1–10)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 1 | More reorganised into 7 smart categories with clear headers + one-line descriptions | P0 | ✅ |
| 2 | Search/filter inside the More menu (find any section by keyword) | P0 | ✅ |
| 3 | Pin favourite More entries (star, kept on-device) | P1 | ✅ |
| 4 | Recently-used More entries row (on-device) | P1 | ✅ |
| 5 | Collapsible More categories (remembered on-device) | P1 | ✅ |
| 6 | "← All categories" bar on every More sub-page | P0 | ✅ |
| 7 | Desktop nav decluttered: core links + one More entry | P1 | ✅ |
| 8 | Mobile bottom-nav More opens the category menu (not Discover) | P0 | ✅ |
| 9 | Deep-linkable category tools (`tools-profile`, `tools-work`, … tabs) | P1 | ✅ |
| 10 | Per-category keyboard shortcut hints in menu footer | P2 | 📋 |

## Profile & account (11–22)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 11 | Bio builder (role + skill + proof + call-to-action templates) | P0 | ✅ |
| 12 | Headline builder with character counter | P1 | ✅ |
| 13 | Username idea generator from name/skill | P1 | ✅ |
| 14 | Profile share text + WhatsApp / X / Telegram share links | P0 | ✅ |
| 15 | README starter template copier | P1 | ✅ |
| 16 | Passphrase generator (client-side crypto, never sent) | P0 | ✅ |
| 17 | Password strength checker (client-side only) | P0 | ✅ |
| 18 | Profile completeness nudge card in menu | P1 | 📋 |
| 19 | Custom profile accent colour | P2 | 📋 |
| 20 | Pronunciation / pronouns fields | P2 | 📋 |
| 21 | Downloadable profile card image (PNG) | P1 | 📋 |
| 22 | "Open to work" availability windows by weekday | P1 | 📋 |

## Work & freelancing (23–38)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 23 | Proposal builder (hook, plan, timeline, price, close) | P0 | ✅ |
| 24 | Rate calculator: hourly ↔ project ↔ monthly | P0 | ✅ |
| 25 | Delivery checklist generator | P1 | ✅ |
| 26 | Daily standup text builder | P1 | ✅ |
| 27 | Meeting agenda builder | P1 | ✅ |
| 28 | Invoice text generator ( watermarked, copy/print) | P0 | ✅ |
| 29 | Project brief builder (goals, scope, deadline, budget) | P0 | ✅ |
| 30 | Skill-tag cleaner (dedupe, title-case, comma list) | P1 | ✅ |
| 31 | Private task list with due dates + priorities (server) | P0 | ✅ |
| 32 | Clear-completed + overdue highlighting for tasks | P1 | ✅ |
| 33 | Proposal templates saved server-side | P1 | 📋 |
| 34 | Client CRM notes per contract | P1 | 📋 |
| 35 | Time-tracking export (CSV) for hourly contracts | P1 | 📋 |
| 36 | Portfolio case-study builder | P2 | 📋 |
| 37 | Interview question bank for hirers | P2 | 📋 |
| 38 | Availability calendar sync (iCal export) | P2 | 📋 |

## Money —  / educational (39–52)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 39 | Escrow fee calculator (commission + cash-out, ) | P0 | ✅ |
| 40 | Savings-goal calculator (target, months → per-month) | P0 | ✅ |
| 41 | 50/30/20 budget splitter | P1 | ✅ |
| 42 | Loan repayment calculator (educational) | P1 | ✅ |
| 43 | Naira amount-in-words converter | P1 | ✅ |
| 44 | Discount / sale-price calculator | P1 | ✅ |
| 45 | Profit-margin calculator | P1 | ✅ |
| 46 | Split-the-bill calculator | P1 | ✅ |
| 47 | Tip calculator | P2 | ✅ |
| 48 | Wallet summary counts in Toolbox (own data only) | P0 | ✅ |
| 49 | Recurring  savings auto-debit | P2 | 📋 |
| 50 | Group savings circles (ajo/esusu, ) | P1 | 📋 |
| 51 | Spending categories + monthly chart | P1 | 📋 |
| 52 | Real payments via licensed provider | P0 | 📋 (blocked: provider + Lee decision) |

## Social (53–64)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 53 | Caption builder + hashtag suggester | P0 | ✅ |
| 54 | Daily post-idea generator (deterministic by day) | P1 | ✅ |
| 55 | Shoutout / appreciation post builder | P1 | ✅ |
| 56 | Event invite text builder | P1 | ✅ |
| 57 | Group rules template copier | P1 | ✅ |
| 58 | Icebreaker question generator | P2 | ✅ |
| 59 | Poll question ideas | P2 | ✅ |
| 60 | Birthday / anniversary reminders for friends | P1 | 📋 |
| 61 | Close-friends story audience | P1 | 📋 |
| 62 | Group polls + pinned group posts UI polish | P2 | 📋 |
| 63 | Voice notes in messages | P1 | 📋 |
| 64 | Scheduled posts calendar view | P2 | 📋 |

## Discover & productivity (65–82)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 65 | Private notes (server, pinned, searchable) | P0 | ✅ |
| 66 | Reading list / saved links (server, http(s) only, no fetching) | P0 | ✅ |
| 67 | Toolbox summary (notes/tasks/links/saved/groups/contracts/points) | P0 | ✅ |
| 68 | Word / character / reading-time counter | P1 | ✅ |
| 69 | Case converter (upper/lower/title/sentence) | P1 | ✅ |
| 70 | Slug / URL-safe text maker | P1 | ✅ |
| 71 | Dedupe + sort lines tool | P1 | ✅ |
| 72 | Link cleaner (strip utm/tracking params) | P0 | ✅ |
| 73 | Timezone converter (WAT ↔ world, Intl-based) | P0 | ✅ |
| 74 | Deadline countdown / date-difference calculator | P1 | ✅ |
| 75 | Age calculator | P2 | ✅ |
| 76 | Unit converter (distance, weight, temperature, data) | P1 | ✅ |
| 77 | Colour palette generator (harmonies + hex copy) | P2 | ✅ |
| 78 | QR code generator for profile link | P1 | 📋 |
| 79 | Global search filters (people/jobs/posts tabs) | P1 | 📋 |
| 80 | Trending hashtags page | P1 | 📋 |
| 81 | Saved-search email alerts digest tuning | P2 | 📋 |
| 82 | Offline reading-list cache | P2 | 📋 |

## Fun (83–92)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 83 | Hausa phrase of the day (with meaning) | P0 | ✅ |
| 84 | Proverb of the day | P1 | ✅ |
| 85 | Breathing exercise timer (4-4-4) | P1 | ✅ |
| 86 | Pomodoro focus timer | P0 | ✅ |
| 87 | Dice roller + coin flip | P2 | ✅ |
| 88 | Random name picker (paste list, pick winner) | P1 | ✅ |
| 89 | Gratitude prompt of the day | P2 | ✅ |
| 90 | Daily affirmation | P2 | ✅ |
| 91 | Mini typing-speed test | P2 | 📋 |
| 92 | Two-player tic-tac-toe via messages | P2 | 📋 |

## Admin & trust (93–100)

| # | Feature | Pri | Status |
|---|---------|-----|--------|
| 93 | Announcement text builder (copy into admin banner) | P1 | ✅ |
| 94 | Moderation reply templates (warn/remove/appeal) | P1 | ✅ |
| 95 | Admin section in More (staff-only, master panel + fees + verify) | P0 | ✅ |
| 96 | Staff-only visibility: Admin category hidden from members | P0 | ✅ |
| 97 | Bulk moderation actions | P1 | 📋 |
| 98 | Scheduled announcements | P2 | 📋 |
| 99 | Admin 2FA enforcement report | P1 | 📋 |
| 100 | Public transparency stats page | P2 | 📋 |

## What shipped in this run

- **Nav**: `web/src/App.tsx` — categorised More menu (search, pins,
  recents, collapsible sections), desktop nav declutter, mobile More →
  menu, tools tabs.
- **Toolbox**: `web/src/Extras.tsx` — the ✅ tools above, grouped by the
  same 7 categories, all client-side except notes/tasks/links/summary.
- **Backend**: `internal/app/extras.go` — private notes, tasks and
  reading-list links (`kc_notes`, `kc_tasks`, `kc_links`) + summary.
  Auth required, ownership-checked (other users' rows are 404), origin
  check + rate limit on writes, length/count caps, link URLs restricted
  to http/https without embedded credentials, and the server never
  fetches user URLs (no SSRF surface). No money tables touched.
- **Tests**: `internal/app/extras_test.go` (auth, CRUD, ownership,
  validation, caps, summary) + full Go suite + web build.
