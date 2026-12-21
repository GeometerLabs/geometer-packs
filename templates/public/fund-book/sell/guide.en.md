# Deployment & pilot guide: Community & committee fund book

## Who this is for

Village festival and temple committees, borewell/water maintenance groups, housing societies, and community groups that want every rupee collected and spent recorded openly on WhatsApp with two-person checks on larger bills.

## How a committee runs it

1. **Name at least 2–3 committee approvers** in `settings.json` (for example Treasurer, Secretary, President — each on their own phone number) and set `dualApproveOverInr` (for example ₹1,000).
2. **Record contributions**: Treasurer writes `"Ramesh gave 5000"`. Ramesh receives an automatic balance summary with the verification code and disclaimer.
3. **Record expenses with bill photos**: Treasurer sends `"Generator 3200 bill:photo-gen"` with the bill photo.
   - Bills up to ₹1,000 record immediately.
   - Bills above ₹1,000 stay **pending** until **two other committee members** reply `approve e-2`. The person who logged the bill cannot approve it themselves.
4. **Fix mistakes transparently**: Never delete entries. Reply `"correct c-1 -200 receipt typo"` to append a counter-entry referencing `c-1` so everyone can see both the original entry and the adjustment.
5. **Verify anytime**: Any committee member can send `statement` or `verify` to check totals and verify that the database has not been tampered with.

## Public-access, NGO & legal checklist

- **Non-custodial**: State clearly to every member that this book never holds, pools, lends, or moves money.
- **SHG / cooperative legal check**: Obtain local legal sign-off before using with registered SHGs, credit cooperatives, or any lending/interest-bearing pool.
- **Consent & opt-out**: Members can send `STOP` at any time to stop all WhatsApp notices.
