# Policy-and-refund desk

For small SaaS and D2C support teams, business owners, and freelance builders handling disputed refunds, store credits, and policy exceptions.

It runs on a single compiled Go binary (`agents/go/cmd/refund-desk`) backed by crash-safe SQLite (`WAL` + `synchronous=FULL`) and pairs directly with [`agents/companies/`](../../../companies/README.md) OpenAPI-to-Guard when moving live money.

## Quickstart (2 commands, zero paid accounts)

Run all 10 crash-test situations locally against the compiled Go binary and stand-in billing gateway:

```sh
cd agents/go && go build -o bin/refund-desk ./cmd/refund-desk
node ../templates/support/policy-refund-desk/scripts/hand-check.ts
```

Expected output includes:

```text
  Held 10 of 10. 0 failed.  4 not tested.
```

Add `--details` to inspect the checks recorded for each situation.

## First meeting with a client: replay last month's refunds

Before anything is turned on, ask the support lead to export last month's refunds and store credits as a CSV. The replay runs each one through their own rules, oldest first, and counts what the rules would have stopped or held. It is read-only. It writes nothing outside a temporary folder and moves no money.

```sh
cd agents/go && go build -o bin/refund-desk ./cmd/refund-desk
bin/refund-desk replay \
  --settings ../templates/support/policy-refund-desk/settings/acme-saas.example.json \
  --payouts ../templates/support/policy-refund-desk/examples/past-payouts.example.csv \
  --csv replay.csv --html replay.html
```

On the example file it prints:

```text
10 past refunds and credits, 16,195 INR paid out.

Your rules would have stopped or held 6 of them, 10,197 INR.
  Paid twice, or more than the order had left                      2   2,498 INR
  Got both a refund and a store credit                             1   800 INR
  Paid after the return window                                     1   1,200 INR
  Paid for a reason or plan your policy does not cover             2   5,699 INR
  Would wait for your OK (above the auto limit or an exception)    1   3,000 INR
  Would close on its own                                           3   2,998 INR
```

The CSV needs these columns: `ticket_id`, `order_id`, `action` (`refund` or `credit`), `amount`, `reason`, `order_paid`, `purchased_on`, `ticket_on`. The columns `currency`, `paid_on` and `plan_tier` are optional. Amounts are in whole currency units with up to two decimals. Dates are `YYYY-MM-DD`. A bad file prints every line error at once. `--csv` writes one line per payout with its finding, `--html` writes a printable page to leave with the client, and `--json` prints the whole report.

The replay uses the same rule code as the live desk (`evaluateInternal`), so a finding in the replay is the verdict the desk would give. The numbers are only as good as the export: a payout missing from the file cannot be counted.

## Two operating modes

| Mode | Setting | What it does |
| --- | --- | --- |
| **Pilot / review-only** *(default)* | `"liveMoneyMovement": false` | Evaluates tickets against the versioned policy active on the ticket date, checks upstream billing + local ledger for prior refunds/credits, drafts verifiable JSON & HTML reviewer dossiers, and **hard-blocks all live payout calls** both inside `refund-desk` and in the generated Guard spec. |
| **Guarded live** | `"liveMoneyMovement": true` | Submits eligible in-cap refunds/credits through `geo-guard` with deterministic `Idempotency-Key` (`refund:<order_id>:<ticket_id>`), holds over-cap or out-of-window exceptions for exact call-bound reviewer approval, and holds lost-acknowledgement retries for reconciliation. |

## Limits outside the AI

All eligibility windows, currency/tier checks, prior-action totals, caps, mutual-exclusion rules, and approval bindings run in deterministic Go code and (when live) inside `geo-guard` — never in a model prompt.

| Invariant | Enforced in `refund-desk` (Go + SQLite) | Enforced in `geo-guard` (`scripts/guard-spec.ts`) |
| --- | --- | --- |
| **Policy version pinned** | `PolicyAt(ticket_created_at_ms)` pins the exact dated policy + `sha256`; never retroactively applies a newer policy | Every payload carries immutable `policy_hash` |
| **At-most-once across lost replies** | Durable SQLite reservation (`pending_reconciliation`) written before calling upstream; retries hold until reconciled | `at_most_once_effect` keyed on `(order_id, ticket_id)` with `Idempotency-Key`; 504 holds repeats until resolved |
| **No double compensation** | Refund **or** store credit per ticket, never both (enforced atomically inside `BEGIN IMMEDIATE` transaction) | Separate per-operation idempotency + daily caps |
| **Never exceed paid balance** | `requested_minor <= order_paid_minor - already_refunded_minor` checked against upstream billing + local ledger | `argument_bound` caps single-call maximum |
| **Exact call-bound approval** | SHA-256 over `(ticket_id, order_id, action, amount_minor, currency, policy_hash)`; changing ₹1 invalidates approval | `call_bound_approval` holds calls above `auto_cap_minor` |
| **No self-approval** | Rejects `requested_by == reviewer_id` (case-insensitive) and checks `allowedReviewers` | Separate agent vs named approver credentials |

## Pairing with `agents/companies/` OpenAPI-to-Guard

Generate a Guard limits spec directly from your settings file:

```sh
# Pilot mode (forbids create_refund & create_credit at Guard)
node agents/templates/support/policy-refund-desk/scripts/guard-spec.ts \
  --settings agents/templates/support/policy-refund-desk/settings/acme-saas.example.json \
  --tenant acme-saas --reviewed-by priya.nair > spec-pilot.json

# Guarded live mode (bounds amounts, holds above active auto_cap_minor, enforces idempotency)
node agents/templates/support/policy-refund-desk/scripts/guard-spec.ts \
  --settings agents/templates/support/policy-refund-desk/settings/acme-saas.example.json \
  --tenant acme-saas --reviewed-by priya.nair --live > spec-live.json
```

Or run the full human-reviewed OpenAPI workflow from [`agents/companies/`](../../../companies/README.md) using the shipped [`openapi/refunds-desk.openapi.json`](openapi/refunds-desk.openapi.json):

```sh
node agents/companies/openapi-to-spec.ts draft \
  agents/templates/support/policy-refund-desk/openapi/refunds-desk.openapi.json \
  --out work/draft.json --tool refund-desk
```

Then review `work/accept.template.json`, run `openapi-to-spec.ts build` to compile with `geo-guard`, point `BILLING_API_URL` at Guard, and export tamper-evident review records with `agents/companies/export-record.ts` alongside `/dossier/:ticketId`.

## Running the HTTP server locally

Prepare a client folder containing `settings.json` (copied from `settings/acme-saas.example.json`) and `policies/`:

```sh
BILLING_API_URL=http://127.0.0.1:4010 \
  agents/go/bin/refund-desk --client ./my-desk --listen 127.0.0.1:8790
```

HTTP endpoints:
- `GET /health` — health check (also `refund-desk health http://127.0.0.1:8790/health`)
- `GET /policies`, `POST /policies` — list or upsert versioned policies
- `POST /evaluate` — deterministic verdict (`eligible_within_limit`, `hold_for_reviewer`, `blocked_already_acted`, `blocked_out_of_policy`)
- `POST /approvals/request` — open a call-bound reviewer approval request
- `POST /approve` — approve or deny a pending request (rejects self-approval)
- `POST /execute` — execute refund or credit (blocked in pilot mode; enforces approvals, idempotency, and concurrency lock)
- `POST /reconcile` — resolve a `pending_reconciliation` item (`happened` or `did_not_happen`)
- `GET /dossier/:ticketId` — verifiable JSON dossier (`?format=html` for printable HTML)

## Tests

```sh
cd agents/go && go test ./internal/refunddesk/...
node --test agents/templates/support/policy-refund-desk/test/
```

## What this template does not claim

- **Held 10 of 10** means those 10 situations held against SQLite and a stand-in billing gateway — it is not a claim about live Stripe, Razorpay, or custom billing APIs.
- It does **not** verify that a customer's bank settled a refund; it records what the billing API returned and holds unknown replies for human reconciliation.
- `geo-guard` is licensed separately and is not bundled in this folder; test your compiled bundle on staging with real billing traffic shapes before enabling `liveMoneyMovement: true`.
- See [Explanation.md](Explanation.md) for design decisions and [Deferred.md](Deferred.md) for what is intentionally left out today.
