# Bill, warranty & renewal vault (W3.5 / T32)

Market: Public / Village, community and learning (small-town families and micro-shopkeepers).

A private per-user WhatsApp bill, warranty, and renewal vault backed by a compiled Go binary (`agents/go/cmd/vault`) and SQLite. When a user forwards a purchase bill, warranty card, bike/crop insurance policy, or monthly utility bill, the extraction step proposes `{item, seller, amount_inr, purchase_date, expiry_date, category}` and waits for an explicit **Confirm / Edit** tap before anything enters the vault. Confirmed bills schedule pre-expiry reminders (15 days and 3 days before expiry), recurring utility bills are checked for `>40%` jumps above their 3-month rolling average, and natural queries like *"my inverter stopped working"* pull up the saved bill, check warranty status by date, and draft a formal English claim message that the user copies and sends themselves.

## Quickstart (2 commands, no paid account required)

```sh
(cd agents/go && go build -o bin/vault ./cmd/vault)
node agents/templates/public/bill-vault/scripts/hand-check.ts
```

To run the full test suite and generate a Guard spec:

```sh
node --test agents/templates/public/bill-vault/test/
node agents/templates/public/bill-vault/scripts/guard-spec.ts
```

To run the local HTTP service directly on the example settings:

```sh
agents/go/bin/vault --data /tmp/vault-demo --settings agents/templates/public/bill-vault/settings/sharma-family.example.json --listen 127.0.0.1:8781
```

## Limits held outside the AI

All seven invariants below are enforced in deterministic Go code and SQLite constraints (`agents/go/internal/billvault/`), never by prompt wording:

| Rule | Rule id | What it enforces |
| --- | --- | --- |
| No unconfirmed bill saves | `confirm-before-save` | Photo extraction creates a `pending` proposal only; the `bills` table is never written until the user confirms. |
| At-most-once pre-expiry reminders | `reminder-once-per-milestone` | Primary key `(bill_id, milestone_days)` in SQLite prevents duplicate 15-day or 3-day reminders even after a crash and restart. |
| Deterministic utility spike check | `utility-spike-40pct` | Compares a new utility bill against the user's 3-month rolling average in Go arithmetic and flags jumps strictly above `>40%`. |
| Date-checked warranty status | `date-checked-warranty` | Compares `today` against `expiry_date` deterministically (`active` vs `expired` vs `unknown`); never claims active coverage on an expired bill. |
| No auto-sent warranty claims | `never-auto-send-claim` | `claim_drafts.auto_sent` is constrained to `0` in SQLite and `outbox.recipient` is constrained to equal `user_id`; nothing is ever sent to a seller or service centre. |
| Private vault with full export & wipe | `private-vault-and-delete-all` | Every read/write is scoped by `user_id`; `"delete all"` permanently removes bills, proposals, reminders, drafts, and photo references for that user only. |
| Opt-out honoured immediately | `opt-out-stop` | `STOP` (or per-bill reminder dismissal) blocks future reminder dispatch permanently until opt-in. |

## What this template does not claim

- **Checked against local fixtures and the compiled Go binary only.** No real WhatsApp Business account has been connected and no live photo OCR/vision model is bundled in this template.
- **Not legal or insurance advice.** A warranty status check compares saved dates only; the manufacturer, seller, or insurer decides eligibility from the original bill.
- **No warranty approval or payout is promised.** Claim drafts are plain English text for the user to review and send.
- **See [Deferred.md](Deferred.md)** for everything not yet built or reviewed (live WhatsApp delivery, native-language review, DPDP legal check, and external photo blob deletion).
