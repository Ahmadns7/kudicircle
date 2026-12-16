# Telegram welcome + affiliate groundwork

## Welcome messages
- **Bot first /start**: richer greeting once per Telegram user, then the
  optional @KudiCircleJobs promo (+25 Kudi Points, skippable).
- **Groups**: bot introduces itself when added; new human members get one
  short welcome (rate-limited 5/hour/chat). Privacy mode stays on.
- **Channel @KudiCircleJobs**: Telegram forbids cold DMs, so subscribers
  who already started/linked the bot get a DM welcome with a claim
  button; everyone else is welcomed by the pinned post. Admin: send
  `/welcome` to @KudiCircleBot in private chat to post it, then pin it.
- Webhook must allow `chat_member` + `my_chat_member` updates for
  channel/group join welcomes (set via setWebhook allowed_updates).

## Affiliate program (test mode, no real money yet)
Links (one code, automatic attribution):
- Site: `https://kudicircle.qd.je/?ref=CODE`
- Bot: `https://t.me/KudiCircleBot?start=ref_CODE`
- Mini App: `https://t.me/KudiCircleBot?startapp=ref_CODE`
  (signed initData `start_param` captured server-side; accounts older
  than 30 days get attribution tracking only, never a backdated referral)

Commission = share of **platform revenue**, never user funds:
- 25% of contract commission (site keeps 75%)
- 10% of verification / subscription / boost / Telegram Stars purchases
- Lifetime cap ₦25,000 per referee; events land `pending` in
  `affiliate_events` for admin review (held/approved/paid_test/rejected).
  Nothing pays out automatically.
- Existing referral bonus unchanged: ₦500 test credit each on the
  referee's first completed contract, with velocity/farming caps.

Telegram Stars: checkout is **declined** unless Lee sets
`TELEGRAM_STARS_ENABLED=1` in the VM `telegram.env`. When enabled,
successful payments record a pending 10% Stars commission event
(payload convention `aff_<CODE>_<product>`). Enabling real Stars also
needs: BotFather payments setup, product fulfilment, refund policy,
and Lee's explicit go-ahead — do not enable silently.

BotFather checklist for Lee (when ready):
1. `/setinline` + placeholder "Search jobs…" (inline already enabled)
2. Mini App: BotFather → Bot Settings → Menu Button / Main Mini App URL
   `https://kudicircle.qd.je/?tg=1`
3. Affiliate: BotFather → (bot) → Affiliate Programs — set commission %
   to match the 10% purchase share above before inviting affiliates.
4. Channel: pin the /welcome post; keep bot as admin (post permission).
