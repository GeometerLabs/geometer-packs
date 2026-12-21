# Operator guide: Enrolment and access desk

## Who this is for

Cohort course creators, workshop hosts, and paid community coordinators onboarding 20 to 300 learners per batch who waste hours matching payment exports against WhatsApp screenshots.

## How cohort onboarding works

1. **Import your checkout roster**: Send `import roster` followed by your CSV (`cohort_id,learner_name,phone,email`).
2. **Import verified payments**: Send `import payments` followed by your gateway settlement/payment CSV (`cohort_id,phone,email,amount_inr,status,payment_ref`). You can re-upload updated CSVs anytime — existing records will never be duplicated or re-sent.
3. **Run `cohort check`**: The desk groups everyone into four clear counts (`paid_missing_access`, `unpaid_or_screenshot_claim`, `partial_or_refunded`, `verified_and_sent`) and queues **only verified full-paid learners** into `eb-1`.
4. **Approve once**: Reply `approve eb-1`. Each verified learner receives their welcome message and cohort link **once**.
5. **Handle exceptions safely**:
   - Learners sending *"I paid"* or a screenshot without a verified payment never receive the link; you get an alert with their note.
   - Partial payments stay held for your decision.
   - Refunded payments block access links automatically, and if someone was refunded after receiving the link, you get a revocation alert so you can remove them from the group.

## Boundaries to state plainly

- Screenshots never unlock a cohort link.
- Removing a refunded learner from an external WhatsApp/Zoom/Discord group remains a human coordinator step.
