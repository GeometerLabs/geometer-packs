# Deployment & pilot guide — Mandi net-price & season cost tracker (W3.6 / T22)

> Public-access & FPO / rural community pilot guide (dated 9 December 2026). Plain language, no jargon.

## 1. Is this farmer group or FPO a fit?

**Good fits:**
- Farmer Producer Organisations (FPOs), village producer groups, or rural NGOs whose members sell crops at nearby APMC mandis or to local village traders and want clear break-even and net-in-hand numbers.
- Farmers who want a simple WhatsApp season cost notebook (*"DAP 2400"*, *"Tractor 3 hrs 1800"*) that stays private to their own phone number.

**Bad fits:**
- Groups looking for live auction bidding, produce brokerage, or a promised sale price (this tracker reads dated official modal rates only and never executes trades or moves money).
- Areas where neither Agmarknet/e-NAM nor a local FPO coordinator can update the daily mandi CSV at least once every 48 hours (by design, the tool refuses to quote stale rates older than 48 hours).

**Three quick questions before starting a pilot:**
1. Which 1–3 mandis and 2–4 crops matter most for your farmers this season?
2. Who uploads or refreshes the dated official rate CSV/JSON each morning?
3. Have you confirmed realistic per-quintal freight, hamali, and APMC commission % defaults with local farmers?

## 2. Before you go

- Build the Go binary locally (`cd agents/go && go build -o bin/mandi ./cmd/mandi`) and run `node agents/templates/public/mandi-tracker/scripts/hand-check.ts`. Confirm it prints `Held 7 of 7. 0 failed.`
- Practise logging 4–6 real season expenses, entering a harvest yield, and comparing an Indore APMC modal rate against a local trader offer below break-even.
- **Your part as FPO Operator / Coordinator:** Setup is only step one. Keep the daily official rate feed fresh (<48h), update local transport/commission defaults when diesel or mandi fees change, and answer member questions clearly.

## 3. The first three sentences

1. "Message your crop costs on WhatsApp all season — like 'DAP 2400' or 'Tractor 3 hrs 1800' — and your private notebook adds them up automatically."
2. "At harvest, enter your quintals and it tells you your exact break-even rupee price per quintal."
3. "Before you sell, it takes the dated official mandi modal rate, subtracts transport, hamali, and commission, and shows your estimated net rupees in hand beside the local trader's offer."

*(Never pitch live trading or promised mandi prices; focus on honest numbers in the farmer's own hands.)*

## 4. Show it locally (no paid accounts)

Run the two-command local check on any laptop or FPO office computer:

```sh
(cd agents/go && go build -o bin/mandi ./cmd/mandi)
node agents/templates/public/mandi-tracker/scripts/hand-check.ts --details
```

Walk through the 7 printed situations: show how 6 expenses sum to ₹18,000 (₹4,500/quintal break-even), how Indore APMC modal ₹4,800 minus ₹120 freight, ₹40 hamali, and 2% (₹96) commission yields ₹4,544 net in hand, how a 4-day-old feed is refused instead of guessed, how a ₹4,200 trader offer triggers `BELOW BREAK-EVEN`, and how `STOP` ends daily alerts.

## 5. Questions farmers and FPO leaders ask

- **"Will I definitely get that mandi price when I take my trolley there?"** — "No. Every quote says plainly: *Past mandi modal rate is not a guaranteed sale price.* Moisture, grain quality, and day-of-sale arrivals change the final auction rate."
- **"What if the mandi rate website is down for three days?"** — "The tracker refuses to quote any rate older than 48 hours and says the feed is stale, rather than guessing or showing an outdated number."
- **"Can other farmers or the trader see my season expenses?"** — "No. Each farmer's cost ledger is isolated by their WhatsApp number in SQLite. Even another farmer on the same server cannot read your seasons or expenses."
- **"Meta gives AI for free, so why use this?"** — "General chatbots can make arithmetic mistakes on percentages or invent mandi prices. Here every rupee total, break-even, freight/commission deduction, and 48-hour staleness check runs in Go code outside the AI."
- **"Will I lose my WhatsApp number or app?"** — "Farmers message from their existing WhatsApp app. Only the FPO or host runs a WhatsApp Business API number."
- **"What does it cost?"** — "The template code is open to self-host. For a live FPO rollout, the host pays its small server plus Gupshup/Meta WhatsApp template charges for daily rate alerts."
- **"What happens if the server restarts?"** — "All logged expenses, yields, and `STOP` preferences are stored in WAL-mode SQLite and survive restarts intact."
- **"Can a farmer switch off daily rate messages?"** — "Yes. Reply `STOP` at any time and daily rate alerts stop immediately."
- **"Who do I call if a mandi rate or freight setting looks wrong?"** — "Write the local FPO coordinator's name and phone number here before onboarding members."

## 6. Price and hosting costs

- **Template software:** Open in this repository for FPO, NGO, agricultural-extension, and builder self-hosting.
- **Pass-through costs paid directly by the host/FPO:** Small Linux server (or FPO office machine) and WhatsApp Business API (Gupshup/Meta) wallet charges for outbound daily rate alerts.
- **No earnings claims:** Never promise how much extra money a farmer will earn at a mandi versus a village trader.

## 7. Never say

| Phrase to avoid | Why | What to say instead |
| --- | --- | --- |
| "Guaranteed mandi price" | Auction prices vary by lot quality and daily arrivals | "Dated official modal rate from Agmarknet/e-NAM, not a final auction price." |
| "Guaranteed higher profit" | Markets move and transport/waiting costs vary | "Shows your break-even cost and estimated net in hand after freight and commission so you can compare." |
| "Safe / certified market advisory" | Not a licensed commodity advisor or broker | "A private cost notebook and dated official rate calculator." |
| "Works even without fresh mandi data" | Code intentionally refuses feeds >48h old | "Refuses to quote if official rates are older than 48 hours." |

## 8. The pilot setup checklist

- [ ] Compile `agents/go/bin/mandi` on the host machine and verify `node agents/templates/public/mandi-tracker/scripts/hand-check.ts` prints `Held 7 of 7. 0 failed.`
- [ ] Copy `settings/indore-fpo.example.json` and adjust default mandi, per-quintal transport, hamali, and local APMC commission %.
- [ ] Set up the daily dated official CSV/JSON update workflow (Agmarknet / e-NAM / FPO morning upload) so rates stay under the 48-hour cutoff.
- [ ] Connect your WhatsApp Business API / Gupshup account (Meta verification and utility template timelines are controlled by Meta — do not promise a launch date before approval).
- [ ] Confirm with members that cost ledgers stay private per phone number and explain `STOP` clearly.

## 9. The first month

- **Week 1 check:** Verify 5–10 pilot farmers can log short input costs and view their running total without confusion.
- **Monthly rhythm:** Audit feed freshness logs (zero stale-feed surprises), verify local transport/commission defaults with farmers, and review `STOP` requests.

## 10. When something goes wrong

1. Pause outbound daily rate alerts first.
2. Tell affected farmers plainly if a rate feed was stale or a freight default was misconfigured.
3. Inspect the loaded CSV/JSON feed and SQLite `alerts_log` / `expenses` tables directly.
4. Fix the root cause and re-run `hand-check.ts` before resuming alerts.

## 11. Be honest about what is true today

**As of 9 December 2026:** The compiled Go tracker (`agents/go/cmd/mandi`), private per-farmer SQLite season cost ledger, exact break-even calculator, dated CSV/JSON modal-rate adapter with >48h staleness refusal, deterministic net-in-hand comparison, `STOP` durability, Guard spec generator, and 7-situation hand check are built and passing locally. Scheduled live Agmarknet/e-NAM API fetching, rural voice-note transcription, live WhatsApp Business delivery, and native-language wording (`hi`, `ml`, `kn`) are not yet built (see [../Deferred.md](../Deferred.md)).
