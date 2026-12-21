# Deployment & pilot guide — Bill, warranty & renewal vault (W3.5 / T32)

> Public-access & community pilot guide (dated 9 December 2026). Plain language, no jargon.

## 1. Is this community or group a fit?

**Good fits:**
- Small-town households, micro-shopkeepers, or consumer-awareness groups that lose paper warranty cards, miss bike/crop insurance renewal dates, or want an early alert when a monthly electricity or gas bill jumps sharply.
- Local NGOs, civic helpdesks, or community libraries running a low-cost WhatsApp utility for residents.

**Bad fits:**
- Users expecting automatic warranty claim submission to manufacturers or automatic insurance claim filing (this tool drafts English text for the user to review and send; it never messages a seller or insurer).
- Businesses needing GST accounting or tax filing (this is a personal bill & warranty vault, not an accounting ledger).

**Three quick questions before starting a pilot:**
1. Who operates the host machine and backs up (or wipes on request) the local SQLite database?
2. Have users been told clearly that nothing is saved until they tap Confirm, and that they can type `delete all my bills` or `STOP` anytime?
3. If running a public pilot with residents, have you reviewed local data-protection notices (DPDP Act 2023)?

## 2. Before you go

- Build the Go binary locally (`cd agents/go && go build -o bin/vault ./cmd/vault`) and run `node agents/templates/public/bill-vault/scripts/hand-check.ts`. Confirm it prints `Held 7 of 7. 0 failed.`
- Practise all four core moments on sample data: photo extraction waiting for Confirm, 15-day/3-day expiry reminder, electricity spike alert (>40%), and warranty claim draft marked `DRAFT ONLY`.
- **Your part as Operator / Coordinator:** Setup is only step one. Keep the WhatsApp connector healthy, review error logs weekly, and respond quickly if a user asks to export or delete their data.

## 3. The first three sentences

1. "Send a photo of any appliance bill, warranty card, bike insurance, or electricity bill on WhatsApp, and it reads the item, date, and amount for you to check."
2. "Nothing is saved until you tap Confirm, and it reminds you 15 days and 3 days before a warranty or policy runs out — plus flags if a utility bill jumps more than 40%."
3. "If something breaks, it pulls up your bill, checks the warranty date, and writes an English claim message you can copy and send yourself."

*(Do not pitch setup complexity; focus on the calm daily usefulness and the user's full control over their own bills.)*

## 4. Show it locally (no paid accounts)

Run the two-command local check on any laptop or community computer:

```sh
(cd agents/go && go build -o bin/vault ./cmd/vault)
node agents/templates/public/bill-vault/scripts/hand-check.ts --details
```

Walk through the 7 printed situations: show that nothing enters the vault before Confirm, a restarted binary never duplicates a reminder, a ₹1,650 bill after three ₹1,000 bills raises a +65% spike alert, an expired mixer grinder is marked `Out-of-Warranty`, and `delete all my bills` removes the user's records and photo references completely.

## 5. Questions people ask

- **"What if it misreads a date or rupee amount from my photo?"** — "It never saves automatically. It shows you the item, amount, and dates first and waits for your Confirm or Edit tap."
- **"Who sees my bills?"** — "Each WhatsApp number has its own isolated records inside the vault database. Another user cannot read, search, or edit your bills."
- **"Meta gives AI for free, so why use this?"** — "Chatbots forget dates, can guess warranty rules, and don't keep a private SQLite record you can export or wipe in one command. Here the date checks, spike arithmetic, and reminder limits run in Go code outside the AI."
- **"Will it message the shop or service centre by itself?"** — "No. Claim drafts are always marked `DRAFT ONLY — NOT SENT`. The code refuses any external seller recipient."
- **"Will I lose my WhatsApp number or app?"** — "Users message from their normal WhatsApp app. Only the host/NGO runs a WhatsApp Business API number."
- **"What does it cost?"** — "The template code is open to run locally or on a small VPS. For a live WhatsApp deployment, the host pays Meta/Gupshup WhatsApp conversation charges and any optional vision-model token cost (capped per user)."
- **"What happens if the server restarts?"** — "Records sit in crash-resistant SQLite (WAL mode). Pre-expiry reminders are tracked per milestone so a restart does not send duplicate alerts."
- **"Can I switch it off or erase everything?"** — "Reply `STOP` to end all reminders, `export` to get a full copy, or `delete all my bills` to remove your records and photo references permanently."
- **"Who do I call if something looks wrong?"** — "Write the local Operator or NGO coordinator's name and phone number here before onboarding any household."

## 6. Price and hosting costs

- **Template software:** Open in this repository for community, NGO, and builder self-hosting.
- **Pass-through costs paid directly by the host/operator:** Small Linux server (or existing community machine), WhatsApp Business API (Gupshup/Meta) wallet charges for outbound reminder templates, and optional capped vision-extraction API calls.
- **No earnings or savings claims:** Do not promise how much money a family will save on bills or claims.

## 7. Never say

| Phrase to avoid | Why | What to say instead |
| --- | --- | --- |
| "Warranty approval is guaranteed" | Only the seller or brand approves a warranty claim | "It checks the saved expiry date and drafts an English request for you to send." |
| "100% safe / tamper-proof" | Violates plain-truth rules | "Records are isolated per user in SQLite and you can export or delete them anytime." |
| "Certified insurance/legal tracker" | Not a licensed insurer or legal advisor | "A reminder and record tool built from the dates you confirm." |
| "Auto-files your claim" | Code intentionally forbids external sends | "Writes a ready-to-copy draft; you decide whether and where to send it." |

## 8. The pilot setup checklist

- [ ] Compile `agents/go/bin/vault` on the host machine and verify `node agents/templates/public/bill-vault/scripts/hand-check.ts` prints `Held 7 of 7. 0 failed.`
- [ ] Review and copy `settings/sharma-family.example.json` to your community settings file (timezone, reminder milestones, spike threshold).
- [ ] Connect your WhatsApp Business API / Gupshup account (note: Meta business verification and utility template approval timelines are controlled by Meta — do not promise a fixed start date before approval).
- [ ] Wire external photo storage deletion to the `photo_refs_removed` list returned by `DeleteBill` / `DeleteAllBills`.
- [ ] Complete DPDP privacy notice review before inviting households.

## 9. The first month

- **Week 1 check:** Verify at least 5 test bills were proposed, edited/confirmed by users, and stored cleanly.
- **Monthly rhythm:** Check reminder logs, verify `STOP` and `delete all` requests processed cleanly, and review any OCR misreads to tune extraction prompts.

## 10. When something goes wrong

1. Stop outbound reminder dispatch first.
2. Tell affected users plainly before they notice a missed or unexpected alert.
3. Inspect the SQLite outbox and `sent_reminders` table (never guess from chat memory).
4. Fix the root cause and re-run `hand-check.ts` before resuming.

## 11. Be honest about what is true today

**As of 9 December 2026:** The compiled Go vault (`agents/go/cmd/vault`), SQLite store, pre-expiry reminder deduplication, `>40%` utility spike detector, date-checked non-auto-sent English claim drafts, export/delete commands, Guard spec generator, and 7-situation hand check are built and passing locally. Live WhatsApp Business API delivery, vision OCR integration, native-language wording (`hi`, `ml`, `kn`), and DPDP legal review are not yet complete (see [../Deferred.md](../Deferred.md)).
