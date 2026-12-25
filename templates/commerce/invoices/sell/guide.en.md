# Operator guide: Outstanding invoice follow-up

## Who this is for

Wholesalers, electrical/hardware distributors, local B2B suppliers, and bookkeepers managing 20 to 200 overdue bills every month.

## How a normal day works

1. **Load open bills**: Upload a CSV (`buyer_name,phone,invoice_no,amount,due_date,bill_ref`) or message the agent on WhatsApp. Any bad phone number, invalid date, or duplicate bill number is rejected with the exact line number so bad data never goes out.
2. **Approve the morning list**: At the scheduled hour (for example 10:00), the owner receives one WhatsApp summary listing the exact bills and total rupees ready to remind today. **Nothing goes to any buyer until the owner replies `approve batch-1`.**
3. **Buyers reply cleanly**:
   - **Already paid / screenshot**: The agent checks the payment record, leaves the bill open, and alerts the owner to verify the NEFT/UPI UTR. It never marks a bill paid on a buyer's word.
   - **Raise dispute**: Reminders pause immediately and the owner gets the dispute note. Clearing the dispute later still needs the owner's approval in the next batch.
   - **STOP**: Stops all future reminders to that buyer permanently.
4. **Mark NEFT/UPI receipts**: Reply `paid inv-1` (full) or `paid inv-1 8500 neft` (partial). Paid bills stop receiving reminders; partial payments carry only the exact remaining balance.

## Boundaries to state plainly to the owner

- This agent sends polite reminders and tracks recorded payments — it does **not** calculate GST, file returns, or guarantee payment.
- No reminder leaves without the owner's batch approval (when `requireBatchApproval` is on).
- Overpayment refunds above `refund.limitInr` are held by Guard for an explicit owner approval code.
