# Community & committee fund book (`fund-book`)

A transparent, append-only WhatsApp record book for village festival/temple committees, borewell/water groups, women's self-help groups (SHGs), and housing societies. It runs on Geometer's shared Go `fees` binary (`go/bin/fees`) with a `fund` block in `settings.json`.

**Non-custodial boundary:** This agent is strictly a record-keeping book. It **never holds, pools, lends, or moves money**.

## Quickstart (2 commands)

Requires Go 1.22+ and Node 22+ (zero npm installs, zero external accounts):

```sh
# 1. Build the Go runtime binary
(cd agents/go && go build -o bin/fees ./cmd/fees)

# 2. Run all 8 hand-check situations against the compiled Go binary + SQLite tamper test
node agents/templates/public/fund-book/scripts/hand-check.ts
```

Run the template unit tests and generate a Guard limits spec (zero money-movement calls permitted):

```sh
node --test agents/templates/public/fund-book/test/
node agents/templates/public/fund-book/scripts/guard-spec.ts \
  --settings agents/templates/public/fund-book/settings/gram-utsav-committee.example.json \
  --tenant gram-utsav --reviewed-by builder-demo
```

## What it does

- **Append-only contributions & expenses**: Treasurer logs contributions (`"Ramesh gave 5000"`) and expenses with a bill photo (`"Generator 3200 bill:photo-gen"`).
- **Dual committee approval above limit**: Any expense above `fund.dualApproveOverInr` (default ₹1,000) stays `pending_approval` until **two distinct committee approvers** approve it. The requester can never approve their own entry, and one approver cannot approve twice.
- **No silent erasures**: Corrections (`"correct c-1 -200 receipt typo"`) append a counter-entry referencing the original entry ID — earlier rows remain intact in the ledger forever.
- **Tamper-evident signed statements**: Every entry is SHA-256 hash-chained and sealed with HMAC-SHA256. Members receive a signed balance statement with a verification code. Quietly editing `agent.db` (SQLite) immediately breaks verification (`verify` reports `TAMPERED`).

## Limits enforced outside the AI

1. **Zero money movement**: No payment links, payouts, or refunds are ever issued (`guard-spec.ts` denies all payment/payout operations).
2. **Dual approval & no self-approval**: Enforced in Go code (`onFundApproval`) before an expense over `dualApproveOverInr` can enter approved expenses or reduce remaining balance.
3. **Append-only history**: No delete or overwrite command exists; corrections only append.
4. **Tamper detection**: SHA-256 entry hash chain + HMAC-SHA256 ledger seal + statement signature catch any silent SQLite edit.
5. **STOP opt-out**: Blocks all future messages to that member immediately.

## What this folder does NOT claim

- All 8 hand-check situations run against local stand-in WhatsApp and local SQLite on this machine.
- Live deployment for registered SHGs, cooperatives, or chit-adjacent pools requires local legal/regulatory review before launch.
- Passing `Held 8 of 8. 0 failed.` is a count of these 8 tested situations on the compiled Go binary, not a legal or audit certification.

## Operator & deployment guide

See [sell/guide.en.md](sell/guide.en.md), [Explanation.md](Explanation.md), and [Deferred.md](Deferred.md).
