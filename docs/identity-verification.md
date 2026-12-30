# Identity verification (provider-ready, off by default)

Tiers: 0 email, 1 phone, 2 NIN, 3 business/CAC. Optional/skippable,
never gates basic use. Business document review already exists
(More → Grow); provider checks plug into `identityProvider` in
`internal/app/verification.go`.

## Safety defaults
- No provider configured = no phone/NIN/CAC collection at all. The UI
  hides the inputs and the API returns 503 before reading the value.
- Raw NIN/phone/CAC/TIN are never stored or logged. Stored: status,
  provider, provider reference, HMAC hash (duplicate flagging),
  last-4, name-match, consent time/version, expiry, review metadata.
- Duplicate subject hash on another account → admin review queue,
  flag-only. Never auto-ban/freeze/money action.
- Consent (EN/HA) is required before any provider call.

## Enabling a real provider later (MercuReal's steps)
1. Choose a licensed provider (e.g. Prembly, Dojah, Youverify, Smile
   ID); check NIMC licence, NDPA terms, per-check cost, retention.
2. Implement its adapter against `identityProvider` (sandbox first).
3. Put keys ONLY in the VM service environment file (mode 600),
   never in chat or the repo:
   - `IDENTITY_PROVIDER=<provider>`
   - `IDENTITY_API_KEY=...` (name may vary per adapter)
   - `IDENTITY_HASH_KEY=<long random secret>` (required; hashes break
     if rotated — plan a re-verify window)
   - `IDENTITY_ENV=production`
4. Restart, verify Tier UI shows the provider, test with admin first.

## Sandbox mock (tests/local only)
```
IDENTITY_PROVIDER=mock
IDENTITY_ENV=sandbox
IDENTITY_MOCK_ENABLED=true
IDENTITY_HASH_KEY=local-test-key
```
Mock: NIN/CAC ending `0000` rejects, `1111` goes to review, anything
else verifies; phone code is `123456`. The mock refuses to run
outside `IDENTITY_ENV=sandbox`.
