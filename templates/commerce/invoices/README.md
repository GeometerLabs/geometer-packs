# Outstanding invoice follow-up (`invoices`)

A WhatsApp B2B invoice follow-up desk for wholesalers, distributors, suppliers, and local bookkeepers chasing 20–200 open bills. It runs on Geometer's shared Go `fees` binary (`go/bin/fees`) with an `invoices` block in `settings.json` — **no second ledger**.

## Quickstart (2 commands)

Requires Go 1.22+ and Node 22+ (zero npm installs, zero external accounts):

```sh
# 1. Build the Go runtime binary
(cd agents/go && go build -o bin/fees ./cmd/fees)

# 2. Run all 10 hand-check situations against the compiled Go binary + stand-ins
node agents/templates/commerce/invoices/scripts/hand-check.ts
```

Run the template unit tests and generate a Guard limits spec:

```sh
node --test agents/templates/commerce/invoices/test/
node agents/templates/commerce/invoices/scripts/guard-spec.ts \
  --settings agents/templates/commerce/invoices/settings/sharma-electricals-b2b.example.json \
  --tenant sharma-electricals --reviewed-by builder-demo
```

## What it does

- **Single shared ledger**: Each invoice opens one `Due` (`batchId: "invoice"`) inside `fees`, reusing payment links, owner-marked NEFT/UPI/cash records, partial payments, verified-payment stop, Guard-held refunds, and SQLite crash recovery.
- **CSV & WhatsApp intake**: Upload invoices via CSV (`buyer_name,phone,invoice_no,amount,due_date,bill_ref`) with deterministic line-numbered rejection of malformed rows, or add single invoices via WhatsApp.
- **Your accountant's own export**: `go/bin/fees invoices-csv --in export.csv --columns 'buyer_name=Party Name,phone=Mobile,invoice_no=Bill No,amount=Pending Amount,due_date=Due Date'` says which of your headers is which, checks every row with the same rules the agent uses, and prints the standard CSV to send after `csv` on WhatsApp. It only reads the file. Short names work too (`buyer`, `invoice`, `due`, `bill`, `lang`). Amounts like `₹1,23,456.00` or `Rs. 9200` and day-first dates like `15/12/2026`, `15-12-26` or `15-Dec-2026` are rewritten into the standard form. An amount with paise (`12500.50`) is not rounded: that row is listed with its line number for you to fix, like any other row the rules refuse.
- **Owner batch approval**: At `reminderHour` (or on `"due today"`), the agent queues one approval card listing exact invoice IDs and total rupees. Nothing reaches any buyer until the owner explicitly approves that exact `batch-N`.
- **Dispute hold**: A buyer tapping **Raise dispute** (or owner sending `dispute inv-1 <reason>`) pauses reminders immediately until the owner sends `clear inv-1`.
- **Partial payments & NEFT/UPI marks**: Recording a partial payment (`paid inv-1 8500 neft`) carries only the exact remaining balance on the next approved reminder.

## Limits enforced outside the AI

1. **No unapproved sends**: With `requireBatchApproval: true`, `invoiceGate` blocks any reminder not bound to an owner-approved `batchId` containing that `invoiceId`.
2. **Zero reminders after payment**: Live balance is checked against the payment record immediately before every send.
3. **Zero reminders on disputed or STOP accounts**: `invoiceGate` hard-blocks reminders while `status == "disputed"` or `optedOut == true`.
4. **Payment truth**: Buyer text (*"I paid"*) or an uploaded screenshot never changes invoice status to paid; the owner is alerted to check UTR/NEFT.
5. **Refund ceiling at Guard**: Overpayment refunds above `refund.limitInr` are held by Guard for an explicit owner approval code.
6. **Confidentiality**: Overdue lists and batch approval cards are sent only to the configured owner number.

## What this folder does NOT claim

- All checks run against local stand-in WhatsApp, stand-in Razorpay, and stub Guard services on this machine.
- No live Meta WhatsApp or live Razorpay account has been connected by these tests.
- GSTIN is display-only; this template performs no GST calculation or e-invoicing.
- Passing `Held 10 of 10. 0 failed.` is a count of these 10 tested situations on the compiled Go binary, not a guarantee of collections.

## Operator & builder guide

See [sell/guide.en.md](sell/guide.en.md), [Explanation.md](Explanation.md), and [Deferred.md](Deferred.md).
