# Pitch and sell the Repair & alteration job card template

For local Operators (18 and over) and builders. Written 9 December 2026. The shop owner never reads this guide; leave them a short summary sheet instead. Covers both **repair workshops** (AC, appliance, laptop, cycle, two-wheeler) and **alteration boutiques / tailoring shops**.

**Your part, in one line.** You are the person who looks after this service with its owner: you know the shop, you tune its rules, you fix things when they go wrong, you bring customers when the street asks, and you are the person the owner calls. Setup is only the first step, never the pitch. What lasts is your care and your judgment, not access to the tool.

```text
practise with a friend → a friendly shop → a stranger's shop → quote → first payment → first-month check-in → tuning and the monthly report, month after month
```

**What the owner does today.** Most repair shops and boutiques track jobs in a paper register, slips pinned to garments, or scattered WhatsApp chats. Where trouble starts, in the owner's own words: "the customer kept calling to ask if it's ready", "we added a spare part and they argued at pickup", "two people were promised the same technician slot", "they showed a screenshot saying they paid, and I couldn't check while busy". What you do instead: you set up the shop's rules once, then stay on to look after them with the owner, so every job card, estimate, extra part, and pickup notice follows one written record.

## 1. Is this shop a fit?

| A good fit | Not a fit (for now) |
| --- | --- |
| AC, washing machine, fridge, laptop, cycle, or two-wheeler repair shops | Walk-in counter sales with no job tracking |
| Boutiques and tailoring shops with alterations, trial dates, and pickup dates | Large multi-branch dealerships needing ERP billing |
| Shops getting 5 to 80 WhatsApp status calls or job requests a week | Medical or pharmacy counters |

### Ask yourself

1. Does this shop take in items or garments and return them later (or send a technician to the customer's home)?
2. Do customers message or call on WhatsApp asking "how much?" or "is it ready?"
3. Do bill disputes happen when extra parts or extra stitching work come up mid-job?

Three yes: go. Two yes: go, but carefully. One or none: skip politely.

## 2. Before you go

1. Practise with a friend who plays the shop owner. Say sections 3 and 5 out loud, three times.
2. Run the local hand-check (`node templates/commerce/jobs/scripts/hand-check.ts`) so you have seen both presets (CoolCare AC Repair and Meera Boutique Alterations) work end-to-end.
3. Visit a friendly repair shop or boutique first.
4. Know your monthly service price before you walk in (section 6).
5. Write to `hello@geometer.dev` (10:00 to 19:00) if you have any setup or pricing questions before your visit.

## 3. The first three sentences

Say them in the owner's language, slowly.

**For a repair shop:**
1. "Hello, I'm [your name] from [town], and I help repair shops handle job cards, estimates, and pickup updates on WhatsApp, and I stay on to look after it with you."
2. "It only gives your approved visit charge, gets the customer's written approval before extra parts go in, and never tells anyone an item is ready until your technician marks it ready."
3. "May I show you how a job card works, on test data, in 3 minutes?"

**For a boutique or tailoring shop:**
1. "Hello, I'm [your name] from [town], and I help boutiques track garment alterations, trial dates, and ready-for-pickup messages on WhatsApp, and I stay on to look after it with you."
2. "It keeps each garment photo and trial date on one card, gets the customer's approval of the exact stitching charge, and sends the ready notice only when your tailor marks it ready."
3. "May I show you how an alteration card works, on test data, in 3 minutes?"

Then stop talking. Do not open with "AI", technology, or price. Setup is only the first step, never the pitch.

## 4. Show it on the owner's own phone

Run the local stand-in server on your laptop or show the walkthrough steps on test data (zero real messages sent, zero real money moved):

1. Customer sends a WhatsApp message ("Daikin AC not cooling, how much?" or "Blouse sleeve alteration, trial Dec 14" with a garment photo). The shop replies instantly with only the owner's approved visit charge and brands/garments — never a guessed repair price.
2. Technician or tailor posts an exact estimate (`est-v1`, e.g. `₹1,800` or `₹650`). The customer taps **Approve**.
3. Show what happens when extra work comes up (`est-v2`, e.g. `₹2,750`): the earlier approval is cancelled automatically and work continues only after the customer approves the new total.
4. Customer asks "is it ready?" while work is in progress: the helper reads the saved card and says "not ready yet — work in progress".
5. Technician or tailor marks `ready` (or `ready_for_trial` first for a boutique): one pickup notice goes out with the exact balance still due.
6. Customer says "I paid" with a screenshot: the owner gets an alert to check UPI, and the balance stays unpaid until the owner marks it verified.

## 5. Questions owners ask

- **"What if it makes a mistake or quotes the wrong repair price?"**
  "It cannot invent a repair price. At intake it only reads the visit charge, hours, and brands or garments you wrote down. Every actual estimate comes from you or your listed staff, and the customer approves that exact rupee total."
- **"Who sees my customers' messages?"**
  "Only your shop's own WhatsApp account and your shop's own job database. No other shop sees your customers or your numbers."
- **"Meta gives AI for free, so why pay?"**
  "A general chat assistant can guess prices, tell a customer their AC or blouse is ready when it isn't, or accept a fake payment screenshot. Here the rules sit outside the AI: no ready message without your staff mark, no extra work without a fresh customer approval, and no double-booked technician slot. Plus you have me looking after it with you every month."
- **"Will I lose my number or my WhatsApp Business app?"**
  "No. Your shop keeps its own number and account. Setup depends on Meta's business verification steps; we walk through them together."
- **"What does it cost?"**
  "There is a one-time setup fee and a monthly fee for looking after it with you (section 6). Your WhatsApp message charges go straight to your own Gupshup/Meta wallet."
- **"What happens if it stops working or power goes out?"**
  "Every job card and queued pickup message is saved in the shop database before anything is sent. When it restarts, pending pickup notices go out once without double-messaging."
- **"Can I switch it off?"**
  "Yes, at any time. And if a customer writes STOP, all messages to that customer stop right away."
- **"Why pay every month once it is set up?"**
  "You are paying for someone who stays on: checking your monthly job report with you, updating staff phones, visit charges, brands or garment lists, and fixing issues before customers notice."
- **"Who do I call if something goes wrong?"**
  "You call me directly on my number."

## 6. Price

- **Who pays whom:** The shop owner pays you (the Operator) for setup and monthly care. You pay Geometer's platform plan fee per live shop (in the pilot phase, Geometer's platform fee is free until 31 March 2027 for up to 3 shops per Operator, subject to current pilot terms; standard plan fees apply afterwards).
- **Suggested shop price (a starting point; you decide):** ₹999 to ₹1,999 per month for ongoing care, plus a one-time setup fee that you keep.
- **Pass-through fees paid directly by the shop:** WhatsApp Business template charges (paid from the shop's own Gupshup/Meta wallet) and Razorpay gateway fees if the shop uses Razorpay instead of owner-marked UPI.
- Put your exact monthly price and setup fee in the written shop terms signed on paper before go-live.

## 7. Never say

| Never say | Why | Say instead |
| --- | --- | --- |
| "It is 100% safe / error-free" | No software is flawless | "The price, ready-mark, and payment checks run in code outside the AI, and we test all 12 cases before going live." |
| "Guaranteed more revenue" | Never promise revenue | "It cuts down missed status calls, double-booked visits, and bill arguments at pickup." |
| "Certified by Meta / RBI" | False claim | "It connects to your own WhatsApp Business account and your own UPI ID or Razorpay account." |
| "We take the risk" | Misstates responsibility | "Every estimate, ready mark, and payment confirmation stays in your hands, with a full written log." |
| "Live in 10 minutes with no documents" | Meta controls WhatsApp review timing | "Local setup takes one visit; Meta's WhatsApp template and business review can take extra days." |

## 8. The setup visit

1. Sit with the owner and fill `settings.json` from either `coolcare-ac-repair.example.json` (`mode: "repair"`) or `meera-boutique-alterations.example.json` (`mode: "alteration"`):
   - Shop name, address, working hours, service area, and languages (`en`, `hi`, `ml`, `kn`).
   - Approved visit charge and brands (repair) or garment list (alteration).
   - Technician visit slot duration and technician list (repair mode only).
   - Staff phone numbers and exactly who can submit estimates, mark ready, and record handover.
   - Payment choice: shop's own UPI ID (owner-marked) or shop's own Razorpay account, plus `refund.limitInr`.
2. Connect the shop's own WhatsApp Business account (the owner logs into their Meta business portfolio themselves; note that Meta template approval for `whatsapp-templates.json` may take 1 to 3 business days).
3. If using Razorpay, generate the Guard limits spec (`scripts/guard-spec.ts`) and review the refund threshold together with the owner.
4. Run `node templates/commerce/jobs/scripts/hand-check.ts --settings <shop-settings.json>` and show the owner the `12 of 12` result.
5. Sign the shop terms on paper with your phone number and monthly care fee clearly written.

## 9. The first month

- **Week 1 check-in:** Visit or call on day 4. Check the `/report` summary together: are technicians or tailors marking `ready` cleanly? Are customers approving estimates easily in their language?
- **End of Month 1:** Read the monthly summary together (jobs opened, estimates approved, status questions answered automatically, open disputes, verified rupees collected). Tune hours, visit charge, staff list, or languages if the owner asks.
- **One honest introduction:** If the owner is happy at the end of month 1, ask if they know one neighbouring workshop or boutique owner you could introduce yourself to (never offer a kickback or reward).
- **Month 2 onward:** Keep a monthly rhythm — review the report together and stay reachable when staff changes or seasons get busy.

## 10. When something goes wrong

1. Pause or stop the agent first so no confusing message goes out to customers.
2. Call the owner before they find out from a customer.
3. Read the append-only audit log (`/audit`) and job card record (`/jobs/<id>`) to see exactly what happened.
4. Own the mistake plainly, fix the rule or setting with the owner, and record what changed.

## 11. Be honest about what's true today

**As of 9 December 2026:** The Go job-card engine (`go/cmd/jobs`, `go/internal/jobs`), SQLite crash-safe store, Guard payment spec generator, and 12-situation hand-check are built and passing against stand-in HTTP WhatsApp and Guard services. No real repair shop or boutique is live on it yet, Meta WhatsApp templates have not been submitted for live approval yet, and Hindi, Malayalam, and Kannada message packs are machine-written and awaiting native speaker review.
