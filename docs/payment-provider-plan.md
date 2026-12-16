# KudiCircle payment provider plan (PLAN ONLY — no real money yet)

Status: draft for Lee's approval, 16 Dec 2026. Nothing in this document is
implemented. KudiCircle money stays **test mode** (simulated wallet/escrow)
until Lee explicitly approves a provider, pricing, and go-live checklist.
No API keys are stored in this repo; when approved, keys go only into a
mode-0600 env file on the VM (same pattern as smtp.env / oauth.env).

## Recommendation

Primary: **Paystack** (Nigeria-first, cards + bank transfer + USSD, good
docs, subaccounts/split payments, refunds API, test mode with test cards).
Fallback / second rail: **Flutterwave** (broader African coverage, useful if
KudiCircle expands beyond Nigeria). Avoid holding client funds in a plain
company account: escrow must be structured so KudiCircle is not illegally
holding third-party funds — see Legal below.

Indicative pricing to re-verify at signup (do not quote publicly until
confirmed on the provider's current pricing page):
- Paystack Nigeria local cards: ~1.5% + ₦100 (fee capped), bank transfer
  pricing differs; payouts to bank accounts carry a per-transfer fee.
- Flutterwave Nigeria: ~1.4% local cards, similar transfer fees.
These eat into the current 5% commission model — model net margin per
contract size before setting live fees (small contracts may need a minimum
commission or deposit-fee pass-through, disclosed upfront).

## Architecture (when approved)

1. **Deposits**: user pays via provider checkout → webhook (signature
   verified, idempotent by provider reference) credits wallet ledger
   (`external:paystack` account replaces `external:test-funding`).
   Never credit on browser redirect alone.
2. **Escrow**: funds stay in wallet ledger escrow account as today;
   contract release/refund/dispute logic unchanged (already double-entry,
   idempotent, tested). Provider is only the on/off ramp.
3. **Cash-out**: provider Transfers API to verified bank account
   (name-enquiry match against account name), admin approval queue already
   exists; add daily limits, velocity checks, 2FA step-up for payout
   account changes, cooling period after bank-detail change.
4. **Refunds**: deposit refunds back to source via provider refund API;
   contract refunds stay internal ledger moves.
5. **Reconciliation**: daily job comparing provider transactions vs ledger
   `external:*` entries; admin alert on mismatch; settlement reports
   archived.
6. **Webhooks**: dedicated endpoint, signature verification, replay
   protection, raw payload archived (no card data ever touches our server —
   PCI scope stays with provider hosted checkout).

## Prerequisites before any live key

- [ ] Lee approves provider + live fee schedule (commission, deposit,
      cash-out) with margin model.
- [ ] Business bank account in MercuReal Tech Solutions name; CAC docs,
      TIN, BVN/director KYC submitted to provider; business verification
      approved by provider.
- [ ] Legal review: escrow/fund-holding structure in Nigeria (CBN
      licensing boundaries), terms of service, refund policy, dispute
      policy, NDPC data-protection compliance, AML/KYC tiers and limits.
- [ ] Terms/privacy/fee pages published in-app (EN + Hausa).
- [ ] Fraud playbook: chargeback handling, stolen-card deposits, mule
      cash-outs, account-takeover payout changes.
- [ ] Test-mode integration first: provider test keys in VM env file,
      full deposit → escrow → release → cash-out cycle on test cards,
      webhook failure/replay drills, reconciliation report clean.
- [ ] Gradual rollout: admin-only → invited users with low limits →
      public, with kill-switch (maintenance/test mode already exists).
- [ ] Support process + response times for money complaints; NDPC/CBN
      complaint channels documented.

## What stays unchanged

Ledger, escrow state machine, dispute resolution, referral credit
(non-withdrawable), Kudi Points (non-withdrawable), test-mode banner until
go-live. Real-money balances must be segregated from test balances:
either reset test wallets at launch (announced) or migrate with a clear
one-time conversion — Lee's decision, announced to users in advance.

## Open decisions for Lee

1. Paystack first, or Flutterwave first?
2. Who absorbs deposit fees — user, freelancer, or platform?
3. Minimum cash-out and daily limits at launch?
4. Test-balance treatment at launch (reset vs convert)?
5. Launch scope: Nigeria only, or diaspora cards too?
