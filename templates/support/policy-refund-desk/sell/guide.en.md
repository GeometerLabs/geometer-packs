# Policy-and-refund desk — Builder and Support Lead Guide

**Updated:** 9 December 2026  
**Who this is for:** A technical builder, business owner, or support lead setting up a refund and store-credit desk for a small SaaS or D2C team. No jargon, no hype.

---

## 1. Is this team a fit?

**Good fits:**
- Support teams handling 20 to 500 refund, billing-error, or store-credit tickets a month where mistakes are expensive.
- Teams that updated their refund policy recently and still receive tickets for older orders.
- Teams where finance sometimes issues refunds directly in Stripe or Razorpay without telling support, creating a risk of double refunds.
- Teams that want to start in **review-only pilot mode** before letting any automation move real money.

**Not a fit today:**
- Teams that need live multi-currency FX conversion between order currency and refund currency.
- Teams expecting a zero-code Zendesk/Intercom plugin with no engineer to wire the billing API URL.
- Teams wanting an AI to decide exceptions on its own without a named reviewer.

---

## 2. How it works in plain words

1. **You write down each version of your refund policy with its dates** (for example, `v1-2026-10` for October orders and `v2-2026-11` for November onward). Every version gets a fingerprint (`sha256`).
2. **When a ticket arrives**, the desk looks up the order in your billing system first, checks its own SQLite record, and picks the policy version that was in force on the ticket date — never quietly applying today's stricter rule to last month's order.
3. **Plain code does every check** — return window days, non-refundable tiers, prior refunds or credits, remaining paid balance, and your auto-refund cap.
4. **You get one of four clear verdicts** plus a printable reviewer packet (JSON and HTML dossier):
   - `eligible_within_limit` — fits policy, under cap, no prior refund or credit.
   - `hold_for_reviewer` — over cap, outside return window, exception, or waiting on reconciliation after a dropped gateway reply.
   - `blocked_already_acted` — already refunded externally, or already given a store credit on this ticket.
   - `blocked_out_of_policy` — non-refundable tier, ineligible reason, or amount above remaining paid balance.
5. **Above your cap, a named reviewer approves the exact call.** If anyone changes the amount by even ₹1 after approval, the old approval stops working. Nobody can approve their own request.

---

## 3. Start in Pilot mode first (recommended)

Keep `"liveMoneyMovement": false` in your settings file for the first two weeks:

- Every ticket still runs through the real policy lookup, billing check, and dossier export.
- Every live payout call is blocked both inside `refund-desk` and in the generated Guard spec.
- Your support lead reviews the drafted dossiers beside the actual refunds your team issues by hand, and tunes the policy dates, reasons, and caps before turning live mode on.

---

## 4. Run the local check in two commands

No paid account or live gateway key is needed to see all 10 fault and rule situations run on your own machine:

```sh
cd agents/go && go build -o bin/refund-desk ./cmd/refund-desk
node ../templates/support/policy-refund-desk/scripts/hand-check.ts --details
```

Watch what it checks:
1. Eligible refund within window and cap pays out once and seals the dossier with the exact policy version and fingerprint.
2. A policy change between ticket date and review date still applies the older policy active on the ticket date.
3. An order already refunded directly in the billing dashboard is blocked with zero duplicate payout.
4. A ticket already given a store credit cannot also be refunded.
5. A dropped reply from the payment gateway holds retries for human reconciliation instead of refunding twice.
6. An exception above the cap needs a named reviewer's approval, which releases the exact approved amount once.
7. Changing the approved amount by ₹1 rejects the old approval.
8. A requester trying to approve their own exception is rejected.
9. Two workers racing on the same ticket produce at most one payout.
10. Pilot review-only mode drafts the complete dossier and blocks every live payout call.

---

## 5. Moving from Pilot to Guarded Live mode

Do not flip `"liveMoneyMovement": true` until all four steps are done on staging:

1. Put [`agents/companies/`](../../../../companies/README.md) (`geo-guard`) in front of your billing API so the desk never holds your raw payment API secret.
2. Generate your Guard spec with `scripts/guard-spec.ts --live` (or `companies/openapi-to-spec.ts`) and verify the daily spend cap, daily count cap, and per-call approval threshold match your finance team's sign-off.
3. Test one lost-reply reconciliation (`/reconcile`) and one reviewer approval (`/approve`) end-to-end on staging.
4. Schedule regular exports of both `/dossier/:ticketId` and Guard's `export-record.ts` for finance review.

---

## 6. Questions support leads ask

- **"What if the AI makes a mistake on the math or forgets our new policy?"**
  "The AI does not do the math or pick the policy version. Plain Go code looks up the dated policy, checks the billing record, and checks the numbers, and Guard enforces the hard ceiling outside the desk."
- **"What if a support rep already issued a store credit and the customer asks again for a refund?"**
  "The desk checks both actions on that ticket and blocks the second one automatically."
- **"What if the payment gateway times out and we don't know if the refund went through?"**
  "The desk holds retries for reconciliation instead of sending a second refund. A reviewer checks the gateway once and marks whether it happened or not."
- **"Can we switch off live payouts immediately if something looks wrong?"**
  "Yes. Setting `liveMoneyMovement` to `false` (or rolling back to the pilot Guard spec) blocks all live payouts while keeping evaluations and dossiers running."

---

## 7. Never say

| Never say | Why | Say instead |
| --- | --- | --- |
| "100% safe / zero risk of double refunds" | No software can control what happens outside its path (for example, someone issuing a manual refund directly in the payment dashboard at the exact same second). | "Checks the billing record before acting, enforces one refund or credit per ticket inside SQLite, and holds unclear gateway replies for a person." |
| "Guaranteed to pass every audit" | Auditors judge your full process, not just one tool. | "Exports a tamper-evident JSON and HTML dossier citing the policy version, prior actions checked, and named reviewer approval." |
| "Certified compliant" | No external certification has been issued for this template. | "Tested across 10 stand-in situations on the compiled Go program; not yet tested against your live gateway until staging." |

---

## 8. Be honest about what is true today (9 December 2026)

- The Go binary (`refund-desk`), SQLite crash-safe ledger, versioned policy store, call-bound approvals, verifiable dossiers, Guard spec generator, and 10-situation hand-check are built and tested locally against stand-in billing services.
- None of this has yet been run in production against a live Stripe or Razorpay merchant account or a live `geo-guard` container; run it in pilot review-only mode and test on staging before enabling live money movement.
