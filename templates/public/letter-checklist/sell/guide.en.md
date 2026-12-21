# Deployment Guide: Official Letter & Document Checklist Desk (`letter-checklist`)

**For:** Local CSC / Jan Seva / Jan Suvidha operators, Xerox & mobile-shop owners, gram panchayat helpdesks, and community NGOs.  
**Last updated:** 9 December 2026

**Your part.** Setting up the desk software is only day one. What makes this useful in a village or small town is a local operator who keeps the office checklists up to date when the tahsil office, bank branch, or electricity sub-division changes a form, prints the drafted letter cleanly, and answers when a citizen is unsure.

---

## 1. Is this desk a fit?

**Good fits:**
- Xerox / photocopy shops, cyber cafes, and CSC (Common Service Centre / Jan Seva / Setu / Nadakacheri-adjacent) counters where citizens come every day for bank KYC letters, meter name changes, ration card updates, or scholarship applications.
- Gram panchayat helpdesks and village library volunteers who help families avoid wasted bus trips to the taluka or district office.
- Community NGOs supporting senior citizens, migrant families, or first-generation students with paperwork.

**Not a fit:**
- Anyone looking for an agent that automatically logs into government or bank portals and submits forms on a citizen's behalf. This desk **never auto-submits forms**.
- Legal advice, court filings, land-title disputes, or scheme-eligibility promises. The desk only checks verified document lists and prepares clean formal drafts.

**Three quick questions before deploying:**
1. Which 3 to 5 local office errands cause the most repeat trips in your town or panchayat?
2. Can you verify the current document list against each office's official notice or website and keep `last_verified_date` current?
3. Are you willing to leave uploaded document photos off your computer (auto-wiped immediately) so citizens' Aadhaar/PAN copies are never stored?

---

## 2. Before you go

1. Build the Go binary once and run the offline hand-check twice on your own laptop or shop PC:
   - `(cd agents/go && go build -o bin/desk ./cmd/desk)`
   - `node agents/templates/public/letter-checklist/scripts/hand-check.ts`
2. Review the 4 sample checklists in `checklists/` and confirm the local state office names and URLs match your district before printing or sharing.
3. Practise walking a friend through one complete flow: pick a checklist, leave out one mandatory paper to see the pre-travel warning, then complete the list and print the bilingual A4 HTML letter.

---

## 3. The first three sentences

> "Every week people come back from the bank, BESCOM, or tahsil office because one photocopy was missing or the counter asked for a formal English letter. This local desk checks the dated document list before they travel and prints a clean English and local-language letter with their exact name and account number. It never stores their ID photos and never submits anything online without them."

Setup is only the first step; keeping the local checklists verified each quarter is what citizens rely on.

---

## 4. Show it on the operator's phone or shop counter

1. Start the local desk in test mode (`mode: "fakes"`) with zero real WhatsApp messages sent.
2. Run a demo query for an unknown scheme (for example, `"Free Tractor Subsidy 2099"`) so the operator sees it refuse cleanly instead of making up rules.
3. Run a real errand (`"bank kyc unblock"`):
   - Show the `last_verified_date` and official RBI source URL.
   - Tick only Aadhaar -> show the clear pre-travel warning flagging PAN and Passbook as missing.
   - Tick all 3 mandatory items -> render the English + local-language letter and open the printable A4 HTML showing the exact name, account number, and disclaimer *"Checklist and draft only — the issuing office decides eligibility."*
4. Upload a sample test image -> open `/api/privacy/audit` to show `stored_photos_count: 0`.

---

## 5. Questions operators and citizens ask

- **What if it gives wrong eligibility rules?**  
  "It only reads from the dated checklist files in your `checklists/` folder. If a citizen asks about a scheme that is not in that folder, it refuses instead of guessing, and every printout states that the issuing office decides eligibility."
- **Who sees citizens' Aadhaar or PAN photos?**  
  "Nobody keeps them. When a document photo is checked, the program overwrites and deletes the file from disk and deletes the temporary SQLite row immediately after checking off the document."
- **Does it submit applications to government portals or banks?**  
  "No. It only prepares the document checklist and printable letter. The citizen signs and submits the application themselves."
- **Why not just ask a free AI chat app?**  
  "A general chat app invents outdated rules, rewrites account numbers, forgets to cite when the rule was verified, and saves chat history on external servers. This desk uses pinned local checklists, preserves numbers verbatim, wipes photos immediately, and caps daily model cost."
- **Will I lose my WhatsApp number or my WhatsApp Business app?**  
  "No. Running it locally on your shop PC needs no WhatsApp account at all; if you later connect WhatsApp Business API via Gupshup, your own business account stays under your control."
- **What does it cost?**  
  "The software in this repository is open to run locally on your own computer at zero licence cost. If you connect WhatsApp Business API later, you pay only your own Gupshup/Meta message charges and any optional model usage under your daily cap."
- **What happens if the power goes out or the PC restarts?**  
  "Active sessions and token reminders are stored in local SQLite (`desk.db`) with write-ahead logging. When the PC restarts, due token reminders still fire at most once and never spam citizens."
- **Can a citizen stop follow-up reminders?**  
  "Yes. Sending `STOP` (in English, Hindi, Kannada, or Malayalam) deletes all active token reminders for that person immediately."
- **Who do I call if something breaks?**  
  "Write to `hello@geometer.dev` (10:00 to 19:00 IST) or raise an issue in the repository with your checklist ID and error log."

---

## 6. Price and cost structure

- **Local GitHub / self-hosted desk:** Free to build and run on a shop PC, panchayat desktop, or NGO server.
- **Shop printout / operator fee:** A Xerox shop or CSC sets its own standard per-page print or service fee (for example, normal photocopy/printout rates — a starting point; you decide).
- **Pass-through platform costs (only if WhatsApp API is connected):** The operator or NGO pays their own WhatsApp Business API (Gupshup/Meta) wallet and any optional model API costs directly. Setting `dailyModelCapPerUser` keeps per-citizen costs bounded by falling back to the zero-cost button menu.
- **Public-interest / NGO / panchayat pilots:** Zero software fee for community and government-adjacent pilots; no ads, no data resale, and no user profiling.

---

## 7. Never say

| Never say | Why | Say instead |
| --- | --- | --- |
| "Guaranteed approval" or "guaranteed scholarship/unblock" | Only the bank or government office decides eligibility | "Checklist and draft only — the issuing office decides eligibility." |
| "Government certified" or "official government portal" | This is an independent preparation helper, not a government portal | "Uses checklists linked to official public notices with the date last verified." |
| "100% safe / tamper-proof" | Overstates technical claims | "Document photos are wiped from disk and SQLite immediately after checking, and you can verify `stored_photos_count: 0`." |
| "It submits your form automatically" | Auto-submission is hard-blocked in code and Guard | "It drafts and prints your letter; you sign and submit it at the office or portal." |
| "You will earn ₹X per month" | Never make earnings promises | "Operators charge their normal local print or assistance fee." |

---

## 8. The setup visit (checklist)

1. Confirm the shop PC or server has Go 1.22+ (or the prebuilt `desk` binary) and local disk storage for SQLite (`desk.db`).
2. Copy `settings/jan-suvidha-desk.example.json` to your client folder as `settings.json` and update `name`, `town`, `state`, `operator`, and `limits.dailyModelCapPerUser`.
3. Verify `limits.photoAutoWipe` is `true` and `limits.allowAutoSubmit` is `false`.
4. Review every file in `checklists/` against your local office's current notice and update `state`, `office`, `source_url`, and `last_verified_date`.
5. Run `node agents/templates/public/letter-checklist/scripts/hand-check.ts` and confirm `Held 8 of 8. 0 failed.`
6. Display a clear counter notice stating: *"Checklist and draft only — the issuing office decides eligibility. Document photos are not stored."*
7. *(Optional, for WhatsApp)* Connect the operator's own WhatsApp Business API account (Gupshup/Meta); allow time for Meta template approval before promising a WhatsApp go-live date.

---

## 9. The first month

- **Week 1:** Check the first 10 drafted packets with citizens returning from the bank or tahsil office. Note if any counter asked for an extra document not yet in the checklist and update the JSON file with a new `version` and `last_verified_date`.
- **Week 2–4:** Verify `GET /api/privacy/audit` shows `stored_photos_count: 0` and confirm overdue token reminders fired once and stopped cleanly when citizens sent `STOP`.
- **Monthly rhythm:** Re-check each checklist's `source_url` once a quarter so citizens never travel with outdated requirements.

---

## 10. When something goes wrong

1. If a local office changes its document rule and a checklist is out of date, stop using that checklist file immediately (move it out of `checklists/` until verified and updated).
2. If a citizen reports an error in a drafted letter, inspect the saved session fields, correct the draft, and reprint at no extra charge.
3. If any photo cleanup error appears in logs, halt photo uploads, inspect the working directory, and confirm zero residual image files remain before resuming.

---

## 11. Be honest about what is true today (9 December 2026)

- **Exists and tested today:** The Go binary (`agents/go/cmd/desk`), SQLite persistence, 4 sample checklists (`en`, `hi`, `kn`, `ml`), immediate disk+SQLite photo wipe, verbatim letter & printable A4 HTML rendering, at-most-once due-date token reminders across restarts, per-user daily budget cap with button-menu fallback, `STOP` opt-out, Guard spec generator, and the 8-situation hand-check running on the compiled Go binary.
- **Not tested or built yet:** Live WhatsApp Business / Gupshup webhook deployment, native-speaker clerk review of Hindi/Kannada/Malayalam letter wording, camera OCR / voice-note extraction, and a lawyer's formal DPDP compliance review for high-volume institutional deployments (see [Deferred.md](../Deferred.md)).
