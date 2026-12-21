# Explanation: Community & committee fund book (`fund-book`)

## Append-only ledger & tamper detection

`fund-book` runs inside `agents/go/internal/fees` (`fund_settings.go`, `fund_state.go`, `fund.go`) and persists its ledger in SQLite `agent.db` under the `fund` snapshot member.

Every ledger entry (`FundEntry`) carries:
- Monotonic sequence number `seq` (`1, 2, 3, ...`) and typed ID (`c-1`, `e-1`, `adj-1`)
- `prevHash` pointing to the prior entry's `entryHash` (`"genesis"` for entry 1)
- `entryHash = SHA-256(canonical creation fields + prevHash)`

In addition, `FundState.LedgerSeal` stores `HMAC-SHA256(signingKey, "geometer-fund-ledger-v1:" + canonicalJSON(entries))`, and every generated `FundStatement` stores `HMAC-SHA256(signingKey, "geometer-fund-statement-v1:" + canonicalJSON(payload))` along with a 12-character uppercase verification code.

If anyone edits an amount, status, or approver directly in SQLite `agent.db`, `VerifyFundState` and `VerifyFundStatement` detect BOTH the broken SHA-256 entry chain and the broken HMAC-SHA256 seal and report `TAMPERED`.

## Dual approval state machine

1. Expenses `<= dualApproveOverInr` are recorded as `approved` immediately.
2. Expenses `> dualApproveOverInr` are recorded as `pending_approval` and do not reduce `remainingBalanceInr` (they appear separately under `pendingExpensesInr`).
3. Only listed `fund.approvers` can approve/deny. If the sender matches `entry.RequestedBy`, the approval is hard-blocked (`self_approval`). If the sender already responded, it is hard-blocked (`duplicate_approver`).
4. Only after 2 distinct committee approvers approve does `entry.Status` transition to `approved` and deduct from `remainingBalanceInr`.
