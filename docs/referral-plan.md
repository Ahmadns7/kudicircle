# KudiCircle Referral System Plan — "Always Benefits the Site"

**Prepared:** 16 Dec 2026 · **Owner:** Ahmad Nasir Sadiq / MercuReal Tech Solutions
**Status:** Plan only. No implementation yet (except existing system below). All rewards stay test credits until real-payments gates in the revenue plan pass.

> **Existing system (live):** every user has a referral code/link (`https://kudicircle.qd.je/?ref=CODE`); when a referee completes their **first contract**, both sides get **₦500 test credits** via the ledger (`referral_bonus`), capped at **50 rewarded referrals per referrer**. This plan builds on that foundation — it does not replace it.

> **Core rule:** *The site never pays for a signup. The site only shares money it has already earned from that referee.* Every reward is a fraction of revenue the referee generated, paid as locked platform credit, never cash. If the referee never earns/spends, the site pays ₦0 and still gained a user.

---

## 1. Design principles

1. **Reward revenue, not registration.** No reward for signup, profile completion alone, or posting. Rewards trigger only on money events: first completed contract, verification purchase, subscription, featured boost, marketplace sale, Protect escrow.
2. **Reward ≤ 25% of revenue earned from that referee** (target 10–20%). Site keeps ≥75% always. See cost model §6.
3. **Platform credit, never cash.** Rewards are "Kudi Credits": spendable only on KudiCircle (boosts, verification, subscription, commission offset), not withdrawable, not transferable, expire in 90 days. Unspent/expired credit = pure profit. Credit spent on boosts costs the site ~₦0 marginal (digital inventory).
4. **Both sides win, referrer wins more.** Referee gets a welcome discount (drives their first purchase); referrer gets the bigger credit (drives sharing).
5. **Caps everywhere.** Per-referrer caps, per-referee lifetime cap, monthly programme budget cap as % of revenue. The programme can never cost more than it brings in — enforced in code, not policy.
6. **WhatsApp-first, Hausa-friendly.** Sharing is one tap to WhatsApp with pre-written English/Hausa messages. Most Nigerian growth happens in WhatsApp groups/status, not email.
7. **Status rewards cost nothing.** Badges, leaderboard, early access — recognition drives sharing as much as money, at ₦0 cost.

---

## 2. Reward triggers (the money events)

| # | Referee action | Site revenue | Referee gets | Referrer gets | Site keeps |
|---|---|---|---|---|---|
| 1 | **First completed contract** (existing) | Commission 5% (e.g. ₦50k job = ₦2,500) | ₦500 credit | ₦500 credit | ≥₦1,500 + both credits locked in-platform |
| 2 | **Identity verification** ₦1,500 | ₦1,500 | ₦300 off (pays ₦1,200) | ₦300 credit | ₦900 cash + ₦300 locked credit |
| 3 | **Business verification** ₦5,000 | ₦5,000 | ₦500 off | ₦500 credit | ₦4,000 |
| 4 | **Plus subscription** ₦1,999/mo | ₦1,999/mo recurring | First month ₦999 (50% off) | ₦500 credit + **10% of referee's subscription for 6 months** as credit (₦200/mo) | ≥₦1,300/mo after |
| 5 | **Pro subscription** ₦4,999/mo | ₦4,999/mo | First month ₦2,999 | ₦1,000 credit + 10% × 6 months | ≥₦3,500/mo |
| 6 | **First featured boost** ₦1,000 | ₦1,000 | ₦200 off | ₦200 credit | ₦600, boost inventory is free |
| 7 | **Marketplace first sale** via escrow | 3% commission | Commission waived on first sale (cap ₦1,000) | ₦250 credit if sale ≥₦10,000 | Commission on all later sales |
| 8 | **KudiCircle Protect escrow** (off-platform deal) | 2.5% min ₦500 | Fee halved first time | ₦250 credit | ≥50% of fee + new escrow user |
| 9 | **Referee's lifetime commission milestone** | Cumulative | — | **5% of referee's commission** as credit, paid monthly, for 12 months, cap ₦25,000/referee | 95% of commission |

**Why this always profits:**
- Triggers 2–6: reward is a discount/credit smaller than the cash received. Worst case site keeps 60%.
- Trigger 1: ₦1,000 total credit against ₦2,500 commission on a ₦50k contract. **Guardrail:** if first contract < ₦20,000 (commission < ₦1,000), scale reward down: each side gets 10% of contract value in credit, min ₦100, max ₦500. Site can never pay more than commission earned.
- Triggers 4/5/9 (recurring share): referrer becomes a free salesforce paid only from money actually collected, stops automatically if referee cancels/stops earning.
- Credits expire (90 days) and can only be spent in-platform → breakage + forced re-engagement.

**Stacking rule:** a referee can trigger multiple rows (verify → subscribe → contract) — that's intended, each is separately profitable. Lifetime referrer earnings per referee capped at ₦25,000 credit.

---

## 3. Referrer tiers (status + better rates)

| Tier | Requirement (rewarded referrals) | Perks |
|---|---|---|
| 🌱 Connector | 1+ | Base rewards, Connector badge progress |
| 🔗 Ambassador | 10+ | +10% on all referral credits, Ambassador badge |
| 📣 Community Builder | 25+ | +20% credits, free Plus while active (≥5 rewarded/quarter), featured in Find People |
| 👑 Circle Champion | 50+ (existing cap) | +30% credits, free Pro, Champion badge, early access, direct line to admin, invited to beta/grant showcases |

- Tier bonus is paid from the same ≤25% envelope (base rates set so Champion rate still ≤25% of revenue).
- Free Plus/Pro for top referrers costs ~₦0 marginal and locks in your best recruiters.
- Monthly leaderboard (More → 🏅 Badges / Referrals): top referrers by *rewarded* referrals, not raw signups — no spam incentive.
- Existing 50-cap becomes the Champion threshold; raise cap only for Champions (to 200) since their referrals are proven revenue.

---

## 4. Growth loops (beyond the link)

1. **Contract loop:** every completed contract shows both parties "Invite a friend, you both earn" + WhatsApp share card with KC-TXN-style receipt. Happy moment = best share moment.
2. **Invoice/QR loop:** invoices and transaction verify pages carry "Powered by KudiCircle — join free" + referrer code of the invoice issuer. Every WhatsApp deal advertises the platform; Protect escrow converts them.
3. **Group loop:** group owners get group invite links with their code; group subscription revenue share (10% platform fee) + referral credit on members who verify/subscribe. Coaches/communities recruit for you.
4. **Top Fan loop:** creators share profile README/link; fans who join via it and tip/subscribe generate creator referral credit. Recognition + money.
5. **Contest loop:** sponsored contests require/encourage sharing entry links; entrants recruit voters who become users.
6. **Badge loop:** "Invite 3 friends who complete a job" quests toward Connector/Ambassador badges — status seekers share for free.
7. **Hausa community loop:** Hausa share templates, Hausa landing copy for `?ref=` links, Ramadan/Eid and back-to-school campaigns, campus ambassador programme (free Plus + Champion path) in Kano/Abuja universities and tech hubs.
8. **Client loop:** clients who post jobs get "Invite your usual freelancer" — bringing off-platform workers into escrow (Protect). Client earns credit when that freelancer completes first contract.

Each loop ends in a §2 money event or costs nothing. No loop pays for vanity signups.

---

## 5. Anti-fraud & anti-gaming (non-negotiable)

| Attack | Defence |
|---|---|
| Self-referral (alt accounts) | Block same device fingerprint / IP cluster / phone / bank account / verified ID as referrer; reward only after referee's money event with a *different* counterparty; manual review queue for flagged pairs |
| Fake contracts (wash trading to farm ₦500) | Reward scaled to commission actually collected (§2 guardrail); contract must be with unrelated party, delivered + rated, funds held 7 days before credit releases; repeat pair contracts don't re-trigger |
| Refund/chargeback farming | Credit released after cooling period (7 days contracts, subscription after first renewal or 30 days); clawback on refund/dispute loss |
| Multi-account referee | One reward per verified identity / phone / payment instrument, forever; device+IP velocity limits |
| Spam sharing | No reward for clicks/signups = no spam incentive; share rate limits; report/block applies; banned referrer forfeits pending credit |
| Credit laundering | Credit non-transferable, non-withdrawable, spend-only, expires 90 days; can't pay cash-out fees to extract value |
| Bot signups | Existing captcha/honeypot/rate limits; referral attribution requires email verification + 24h account age before any trigger counts |
| Insider/admin abuse | All referral payouts in audit log + ledger with KC-TXN refs; master admin sees programme P&L; manual adjustments need step-up auth |

**Attribution rules:** last-click `?ref=` cookie/local storage 30 days; code can also be entered manually at signup (WhatsApp users often lose links); one referrer per user, set at signup, immutable; existing users can't be "re-referred."

---

## 6. Cost model — proof the site always profits

**Per-referee economics (typical active referee, year 1):**

| Item | Amount |
|---|---|
| Verification ₦1,500 (referee pays ₦1,200 after discount) | +₦1,200 cash |
| Plus 6 months × ₦1,999 (first month ₦999) | +₦10,994 cash |
| Contracts ₦300k GMV × 5% commission | +₦15,000 |
| 4 boosts × ₦1,000 | +₦4,000 |
| **Total site revenue** | **≈ ₦31,194** |
| Referrer credits (verify ₦300 + Plus ₦500 + 10%×6 ₦1,200 + contract ₦500 + commission share 5% ₦750) | −₦3,250 credit (≈₦0 marginal cost when spent on digital goods; ~30% expires unspent) |
| Referee discounts | −₦1,600 |
| **Site keeps** | **≈ ₦26,300+ (≥84%)** |

**Programme-level guardrails (enforced in master admin):**
- Monthly referral cost cap: **≤15% of previous month's revenue**; if hit, new credits queue to next month (users see "pending").
- Dashboard: referrals → activation → money-event conversion, cost per acquired paying user vs LTV, credit issued/redeemed/expired, fraud flags. Kill-switch per trigger.
- Break-even is trivially met: a referee who does *nothing* costs ₦0; a referee who does *anything* pays the site first.

**Test-mode now:** run the whole table in test credits to measure conversion (invite → signup → first contract) before real money exists. Data decides final rates.

---

## 7. User experience

- **Referrals page** (More → 🎁 Refer & Earn): personal link + QR code (printable for shops/campuses), WhatsApp/Telegram/X share buttons, pre-written EN/Hausa messages, stats (invited / joined / earned), pending vs available credit, tier progress bar, leaderboard.
- **Share messages (examples):**
  - EN: "I sell/work on KudiCircle — escrow protects your money. Join with my link and we both earn credit when you complete your first job: {link}"
  - Hausa: "Ina aiki/sayarwa a KudiCircle — escrow na kare kudinka. Shiga ta link dina, za mu samu credit idan ka kammala aiki na farko: {link}"
- **Referee landing:** `?ref=` link shows referrer's name/avatar/badges ("Ahmad invited you"), Hausa toggle prominent, welcome offer explained honestly ("₦500 credit after your first completed job — not free cash").
- **Notifications:** referrer notified on join ("your friend joined"), on money event ("you earned ₦500 credit 🎉"), credit expiry reminder at 7 days (re-engagement).
- **Transparency page:** how referral credit works, caps, expiry, anti-fraud — plain EN + Hausa summary. No "get rich" language, ever (trust + regulatory safety).

---

## 8. Rollout

| Phase | What | Gate |
|---|---|---|
| 0 — now | Existing ₦500 first-contract system; add referrals page stats + WhatsApp share + QR (test credits) | None — buildable today |
| 1 | Tier badges + leaderboard + quests; invoice/verify-page referral footer | Test-mode measurement |
| 2 | Verification/subscription/boost triggers in test credits; anti-fraud signals (device/phone/ID match); master-admin P&L dashboard + caps | Revenue features in test mode |
| 3 | Real-money credits (still non-withdrawable) | Revenue-plan Phase 1 gates: provider, KYC, legal, NDPC |
| 4 | Campus ambassadors, group-owner programme, seasonal Hausa campaigns | Programme ROI proven ≤15% cost |

**Metrics that decide:** K-factor (invites × conversion), % referees reaching a money event, CAC vs LTV, credit breakage, fraud rate. If a trigger's cost >25% of its revenue in practice, admin lowers it — rates are admin-editable settings, not hard-coded.

---

## 9. What NOT to do

- ❌ Pay cash or withdrawable balance for referrals (fraud magnet, regulatory risk).
- ❌ Reward signups/downloads/clicks (buys bots and dead accounts).
- ❌ Multi-level/pyramid structures (one level only; legal + trust).
- ❌ "Earn ₦X per friend" marketing without the money-event condition stated.
- ❌ Sell or boost referral rank in search (earned status only).
- ❌ Let credit pay for verification of a *different* person or be gifted/transferred.

---

*Summary: pay referrers a minority share of money their referees actually generate, in expiring platform credit, with caps and anti-fraud enforced in code. Every path either costs the site ₦0 or leaves it with ≥75% of new revenue — the referral system is a profit centre, not a marketing expense.*
