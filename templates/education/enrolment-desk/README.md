# Enrolment and access desk (`enrolment-desk`)

A WhatsApp cohort enrolment and access desk for course creators, cohort educators, and paid community coordinators (WhatsApp, Zoom, Discord, or private-link cohorts using Razorpay, Cosmofeed, Graphy, or verified UPI). It runs on Geometer's shared Go `fees` binary (`go/bin/fees`) with an `enrolments` block in `settings.json`.

## Quickstart (2 commands)

Requires Go 1.22+ and Node 22+ (zero npm installs, zero external accounts):

```sh
# 1. Build the Go runtime binary
(cd agents/go && go build -o bin/fees ./cmd/fees)

# 2. Run all 8 hand-check situations against the compiled Go binary + stand-ins
node agents/templates/education/enrolment-desk/scripts/hand-check.ts
```

Run the template unit tests and generate a Guard limits spec:

```sh
node --test agents/templates/education/enrolment-desk/test/
node agents/templates/education/enrolment-desk/scripts/guard-spec.ts \
  --settings agents/templates/education/enrolment-desk/settings/design-cohort.example.json \
  --tenant design-cohort --reviewed-by builder-demo
```

## What it does

- **Deterministic CSV reconciliation**: Imports cohort roster CSV (`cohort_id,learner_name,phone,email`) and verified payment export CSV (`cohort_id,phone,email,amount_inr,status,payment_ref`) and matches learners by phone, email, or payment ref.
- **Four actionable coordinator buckets** (`cohort check`):
  1. `paid_missing_access` — verified full payment, access link not yet sent (queued for coordinator approval).
  2. `unpaid_or_screenshot_claim` — unpaid learners or learners who messaged *"I paid"* / sent a screenshot (blocked; coordinator alerted).
  3. `partial_or_refunded` — partial payments below cohort price or refunded payments (held; revocation alert raised if link was already sent).
  4. `verified_and_sent` — complete; excluded from future dispatches.
- **One-tap coordinator approval**: Approving `eb-1` dispatches each verified learner's welcome message and cohort access link **once**, with crash-safe resume in SQLite.

## Limits enforced outside the AI

1. **No screenshot unlocks**: Learner text (*"I paid"*) or an image attachment can NEVER set `paymentStatus = verified_paid` or send an access link.
2. **Entitlement bound to verified payment**: `enrolmentGate` verifies `paymentStatus == "verified_paid" && paidInr >= cohort.priceInr && paymentStatus != "refunded"` right before send.
3. **At-most-once welcome delivery**: Re-importing the same CSV or restarting mid-dispatch never sends duplicate welcome links to `verified_and_sent` learners.
4. **Refund stops & flags access**: Refunds block delivery before send and emit a coordinator revocation alert if refunded after send.
5. **STOP opt-out**: Blocks all further cohort messages permanently.

## What this folder does NOT claim

- All 8 hand-check situations run against local stand-in WhatsApp and SQLite on this machine.
- This agent cannot automatically remove someone from a WhatsApp/Discord/Zoom group after a post-send refund — it blocks further messages and raises an immediate revocation alert for the coordinator to remove them manually.
- Passing `Held 8 of 8. 0 failed.` is a count of these 8 tested situations on the compiled Go binary, not a guarantee of live platform behaviour.

## Operator & builder guide

See [sell/guide.en.md](sell/guide.en.md), [Explanation.md](Explanation.md), and [Deferred.md](Deferred.md).
