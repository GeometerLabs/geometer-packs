# Deployment & pilot guide: Study Explainer (Wikipedia & NCERT)

**Updated:** 9 December 2026  
**Audience:** Local Operators, NGO coordinators, village library volunteers, and builders setting up a community study pilot.

## 1. Is this organisation a fit?

**Good fits:**
- Village libraries, panchayat reading rooms, and NGO community learning centres serving Classes 5–12.
- Low-bandwidth rural schools that want offline NCERT/open-textbook revision notes with 3 quick check questions.
- Parents and teachers who want a plain study aid with zero ads, zero tracking, and fixed daily limits.

**Not a fit:**
- Coaching centres looking for exam-rank promises or automated grading of long subjective essays.
- Anyone unwilling to collect parent consent for learners under 18 before starting.

## 2. Before you go

1. Build the Go binary and run the hand-check yourself (`Held 8 of 8. 0 failed.`):
   ```sh
   (cd agents/go && go build -o bin/study ./cmd/study)
   node agents/templates/education/study-explainer/scripts/hand-check.ts
   ```
2. Review the bundled `sources/*.json` files with the schoolteacher or library coordinator so they confirm the chapters match what students are studying.
3. Confirm the daily per-user message cap (`dailyBudget.maxMessagesPerDay`) and confirm `offlineOnly: true` if connectivity is poor.

## 3. Plain introduction (first three sentences)

"This is a small offline study helper built on open NCERT chapters and Wikipedia snapshots, with zero ads and zero tracking. A student asks for a chapter in Hindi, Kannada, Malayalam, or English, gets a simple explanation keeping the English science words alongside, and checks their understanding with 3 buttons. For any student under 18, the service asks the parent's phone for consent before the first lesson."

Setup is only the first step; looking after the chapter list, teacher review, and parent questions is what keeps a community desk useful.

## 4. Show it locally (test run, nothing sent)

Run the compiled Go binary locally against the example settings (`settings/village-library.example.json`) or run the hand-check with `--details`. Show three things clearly:
- An offline NCERT chapter answered with `0` network calls and an exact chapter + revision date footer.
- An out-of-scope topic cleanly refused instead of guessed.
- An under-18 student blocked until the registered parent phone grants consent.

## 5. Questions coordinators and parents ask

- **"What if it makes up a wrong answer?"** — "It only answers from approved NCERT or Wikipedia files you put in its folder. If a topic is not in those files, it says it does not have a verified source instead of guessing."
- **"Are there ads or tracking of our children?"** — "No. There are zero ads, zero profiling fields, and zero behavioural tracking columns in the database."
- **"How is a child under 18 protected?"** — "Every learner under 18 requires a parent's phone number and explicit parent consent before the first lesson. A live minor-facing launch also requires legal review under the DPDP Act."
- **"Can we switch it off?"** — "Yes. Any parent or learner can reply `STOP` to end their session immediately, and the coordinator can stop the single local program at any time."
- **"What does it cost to run?"** — "The software is open and runs offline on one small server or local computer. With `offlineOnly: true` and hard daily message caps, model spend is zero; if connected to WhatsApp, only the organisation's own WhatsApp/Gupshup wallet charges apply."

## 6. Never say

| Never say | Why | Say instead |
| --- | --- | --- |
| "Guaranteed higher marks" | No tool can guarantee exam outcomes | "A plain revision aid grounded in approved chapters" |
| "DPDP-certified for children" | Software flags do not substitute for legal review | "Built with parent consent gates and zero tracking; complete legal review before live minor launch" |
| "Replaces a teacher" | Teachers teach; this only summarises verified pages | "Helps students revise between classes" |

## 7. DPDP & pilot checklist before any live launch

- [ ] School/NGO coordinator reviewed every JSON file in `sources/` for syllabus accuracy and licence attribution.
- [ ] Legal review completed for DPDP Act (sections 2(f), 9) and operative 2025 Rules before enrolling learners under 18.
- [ ] Native speaker review completed for Hindi, Kannada, and Malayalam text used by the community.
- [ ] Guard limits spec generated via `scripts/guard-spec.ts` and reviewed by the builder.
- [ ] Hand-check passed (`Held 8 of 8. 0 failed.`) on the exact settings file.

## 8. Be honest about what is true today (9 December 2026)

This template is built and verified on the compiled Go `study` binary with SQLite persistence, four bundled offline snapshots, and a local stand-in Wikimedia handler (`Held 8 of 8. 0 failed.`). No village school or live WhatsApp account is live on it yet, and regional-language strings await native teacher review.
