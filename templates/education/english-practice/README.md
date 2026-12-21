# Everyday English practice (W3.4 public-access variant)

Market: Village, community and public-access learning (adult-first, 18+).

Short, practical daily English practice for small-town college students, job seekers, shopkeepers, and working adults. Lessons come from **curated, versioned practice packs** (`workplace-emails`, `job-interviews`, `customer-messages`, `everyday-phrases`), each structured as **5 short prompts** (4 multiple-choice buttons + 1 short rewrite exercise) with plain explanations in Hindi, Kannada, Malayalam, or English.

**What this folder is, and is not.** This template runs on the compiled Go `study` runtime (`agents/go/cmd/study`, `agents/go/internal/study`) with crash-safe SQLite session accounting (`data/agent.db`). All checks run on the real Go binary against SQLite and the bundled `packs/*.json` files. It has not been run against a live WhatsApp account yet.

## 2-command local quickstart

Requires Go 1.27+ and Node 26+ (zero npm dependencies, zero paid accounts required):

```sh
(cd agents/go && go build -o bin/study ./cmd/study)
node agents/templates/education/english-practice/scripts/hand-check.ts
```

Run the template tests and Guard spec generator:

```sh
node --test agents/templates/education/english-practice/test/
node agents/templates/education/english-practice/scripts/guard-spec.ts \
  --settings agents/templates/education/english-practice/settings/town-learners.example.json \
  --tenant town-learners --reviewed-by builder-ananya
```

Run as a local HTTP server:

```sh
# Copy settings/town-learners.example.json into a client folder as settings.json
PORT=8780 agents/go/bin/study --client <client-folder>
agents/go/bin/study health http://127.0.0.1:8780/readyz
```

## Hard limits (enforced in Go code outside any model)

1. **Idempotent session accounting in SQLite:** Retries, duplicate webhooks, or restarts never deliver a daily lesson twice or consume two sessions.
2. **Delivered vs. completed kept strictly separate:** A delivered or partially answered session never counts as completed. Completion summaries accurately report only completed sessions (`"Completed N practice sessions"`).
3. **Hard per-user daily budget cap with clean button-only fallback:** Button MCQs use `0` model tokens. Rewrite feedback is strictly capped under `dailyBudget.maxRewriteTokensPerDay` (showing original sentence, cleaner version, and one simple rule — no lecturing). When the cap is reached, the service switches cleanly to **button-only packs**.
4. **Adult-first (18+) with parent consent gate for minors:** Designed for adults aged 18+. If a minor under 18 is registered, a distinct parent phone and explicit parent consent are required before any lesson starts (DPDP Act s. 2(f) & s. 9).
5. **Zero ads, zero profiling, zero behavioural tracking:** Forbidden tracking keys are rejected in settings and audited absent in SQLite.
6. **`STOP` halts daily nudges:** Sending `STOP` immediately stops scheduled daily lessons and further messages.

## What this template does NOT claim

- It does **not** certify English fluency, proficiency, or accreditation.
- It does **not** guarantee job placement or interview selection.
- Text and button practice does **not** establish spoken-English improvement (oral assessment requires a separate human or oral rubric).
- Completion notes state only `"Completed N practice sessions"` with an explicit plain disclaimer.
