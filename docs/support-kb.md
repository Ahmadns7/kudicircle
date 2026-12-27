# Ask Kudi support knowledge base — how the bot learns

Single source of truth: `internal/app/support_kb.json` (version +
`updatedAt` + EN/Hausa entries). It is embedded in the Go binary and
loaded at startup. The same file powers:

- Ask Kudi web widget (`/api/support/chat`, `/api/assistant/chat`)
- Telegram `@KudiCircleBot /support` and `/ask`
- Public Help FAQ (`GET /api/public/help`, generated from the KB)

Admins can confirm what is live: `GET /api/admin/support/kb`
(version, updatedAt, entry count/IDs). Public suggestions/help also
return `kbVersion`.

## Update rule (every feature PR)

Any PR that changes user-facing behaviour MUST update the KB in the
same PR:

1. New/changed feature, fee, limit, route, policy or copy → add/edit
   the matching entry in `internal/app/support_kb.json` (EN **and**
   Hausa, with steps, limits, next action and link where useful).
2. Bump `version` (date-based, e.g. `2026.12.27.2`) and `updatedAt`.
3. Never hardcode fees/counts/status: use placeholders
   `{commission} {deposit} {cashout} {featured} {featuredDays}
   {depositMin} {cashoutMin} {cashoutAge} {realUsers}
   {verifiedUsers} {maintenanceStatus}` — filled live from DB/settings.
4. Money truth: KudiCircle deposits/escrow/cash-outs are **live via
   Paystack** (since 21 Dec 2026). AikiKudi `/earn/` points are
   **test credits, no real payout yet** — never blur the two.
   Demo-labelled content is excluded from real-user counts.
5. Unknown topics must ticket, never invent. Bot never moves money,
   bans/freezes, changes settings, or asks password/OTP/bank details.
6. Run `go test ./internal/app/ -run 'TestSupportKB|TestAssistant|TestSupportAgent'`.
   Coverage/routing/stale-copy tests fail if an area loses its entry.
7. Deploy (embedded KB loads at startup = bot learns), then smoke:
   Help FAQ + Ask Kudi sample EN/Hausa + maintenance/ops checks.

## Answer quality bar

Convincing = direct answer first, numbered steps, exact limits/fees
(dynamic), honest limits, next action, tappable link. Hausa answers
must carry the same facts as English — no "planned/not started"
leftovers when a feature is live.
