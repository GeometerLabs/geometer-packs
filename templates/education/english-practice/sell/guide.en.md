# Deployment & pilot guide: Everyday English Practice (W3.4)

**Updated:** 9 December 2026  
**Audience:** Local Operators, college placement coordinators, vocational trainers, NGO staff, and builders running an adult-first (18+) English practice pilot.

## 1. Is this organisation a fit?

**Good fits:**
- Small-town colleges, ITI / vocational centres, youth libraries, and NGOs supporting adults (18+) who want short daily written English practice for work emails, job interviews, customer replies, and everyday errands.
- Shopkeepers and front-desk staff who want 10-minute button-and-rewrite practice with zero ads and strict cost caps.

**Not a fit:**
- Centres wanting a spoken-accent coach or an accredited proficiency certificate.
- Anyone wanting to promise job placement based on button completion.

## 2. Before you go

1. Build the Go binary and run the hand-check (`Held 7 of 7. 0 failed.`):
   ```sh
   (cd agents/go && go build -o bin/study ./cmd/study)
   node agents/templates/education/english-practice/scripts/hand-check.ts
   ```
2. Read the 4 curated JSON packs (`packs/workplace-emails.json`, `job-interviews.json`, `customer-messages.json`, `everyday-phrases.json`) with the centre's teacher so they approve every sentence and rule.
3. Confirm the daily nudge hour (`english.dailyNudgeHour`) and per-user rewrite token cap (`dailyBudget.maxRewriteTokensPerDay`).

## 3. Plain introduction (first three sentences)

"This is a 10-minute daily written English practice desk for adults 18+ covering workplace emails, job interviews, customer replies, and everyday errands. Each day's lesson has 4 quick button checks and 1 short sentence rewrite, with strict daily limits that switch cleanly to button-only practice so running cost stays tiny. At the end, it records only how many practice sessions a learner completed — never a fluency certificate or job promise."

Setup is only the first step; looking after the pack versions, teacher review, and learner questions is what keeps a cohort working.

## 4. Show it locally (test run, nothing sent)

Run the compiled Go binary locally (`scripts/hand-check.ts --details`) and walk through three moments:
- A daily lesson delivered once at the chosen hour, and a duplicate webhook retry that does **not** consume a second session.
- A short rewrite answer returning `Original` / `Cleaner` / `Rule` within the daily token cap, followed by a clean switch to button-only mode once the cap is reached.
- A crash and restart of the SQLite database that keeps the learner's streak and completed count intact while never counting an unfinished lesson as completed.

## 5. Questions coordinators and learners ask

- **"Will this give me a fluency certificate or get me a job?"** — "No. The completion note only says how many practice sessions you completed. It is practice material, not an exam certificate or job placement promise."
- **"What if my phone has bad internet and sends the same message twice?"** — "Every lesson delivery and answer is deduplicated in SQLite. Retries never use up two sessions."
- **"Can school students under 18 join?"** — "This pilot is adult-first (18+). Under-18 learners require a parent's phone number, explicit parent consent, and legal DPDP review before a live minor-facing launch."
- **"Are there ads or user tracking?"** — "No. Zero ads, zero profiling, and zero tracking fields."
- **"Can a learner stop daily reminders?"** — "Yes. Replying `STOP` halts daily reminders immediately."

## 6. Never say

| Never say | Why | Say instead |
| --- | --- | --- |
| "Fluent in 30 days" | Text button practice cannot establish fluency | "Short daily written practice for common work and everyday messages" |
| "Job placement after completing the pack" | Practice completion does not guarantee hiring | "Practical phrases for interviews and workplace replies" |
| "Accredited English certificate" | Completion records only count finished sessions | "Plain session completion summary ('Completed N practice sessions')" |

## 7. Pilot checklist before any live launch

- [ ] Educator reviewed all 4 JSON packs in `packs/` and approved wording and rules.
- [ ] Confirmed adult-first (18+) enrolment; if minors are ever included, complete legal review under DPDP Act s. 2(f) & s. 9 first.
- [ ] Guard limits spec generated via `scripts/guard-spec.ts` and reviewed by the builder.
- [ ] Hand-check passed (`Held 7 of 7. 0 failed.`) on the exact settings file.

## 8. Be honest about what is true today (9 December 2026)

This template is built and verified on the compiled Go `study` binary with SQLite crash/restart persistence and four curated versioned packs (`Held 7 of 7. 0 failed.`). No vocational centre or live WhatsApp account is running on it yet, and regional-language hints await native teacher review.
