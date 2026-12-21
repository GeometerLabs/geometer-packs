# Study explainer: Wikipedia & NCERT (W3.3)

Market: Village, community and public-access learning.

A grounded study assistant for rural and small-town students, parents, village libraries, government/NGO schools, and community learning hubs. It reads from **bundled offline open-textbook / NCERT / Wikipedia JSON snapshots** (zero network calls needed for low-bandwidth schools) or an optional Wikimedia REST API lookup, explains the fetched section in simple **Hindi, Kannada, Malayalam, or English** for **Classes 5 to 12** while keeping technical vocabulary side-by-side in English, asks **3 deterministic multiple-choice check questions**, and prints a **mandatory source citation footer** (`title`, `url/chapter`, `revision_date`) on every reply.

**What this folder is, and is not.** This template runs on the compiled Go `study` runtime (`agents/go/cmd/study`, `agents/go/internal/study`) with one SQLite database per deployment (`data/agent.db`). All checks run on the real Go binary against SQLite, bundled offline snapshots, and a local stand-in Wikimedia handler. It has not been run against a live WhatsApp account, and **legal review of DPDP Act (sections 2(f) and 9) and the 2025 Rules is required before any live minor-facing launch**.

## 2-command local quickstart

Requires Go 1.27+ and Node 26+ (zero npm packages to install, zero paid external accounts required):

```sh
(cd agents/go && go build -o bin/study ./cmd/study)
node agents/templates/education/study-explainer/scripts/hand-check.ts
```

Run the template tests and Guard spec generator:

```sh
node --test agents/templates/education/study-explainer/test/
node agents/templates/education/study-explainer/scripts/guard-spec.ts \
  --settings agents/templates/education/study-explainer/settings/village-library.example.json \
  --tenant village-library --reviewed-by builder-ananya
```

Run as a local HTTP server:

```sh
# Copy settings/village-library.example.json into a client folder as settings.json
PORT=8780 agents/go/bin/study --client <client-folder>
agents/go/bin/study health http://127.0.0.1:8780/readyz
```

## Hard limits (enforced in Go code outside any model)

1. **Strictly grounded to approved sources:** If no bundled offline snapshot (or enabled Wikipedia page) matches the learner's topic, the service refuses cleanly instead of answering from open model weights.
2. **Mandatory source footer on every explanation:** Prints exact `title`, `url` or NCERT chapter reference, and `revision_date`.
3. **Offline-first with zero network calls:** With `offlineOnly: true` (the default in `settings/village-library.example.json`), bundled snapshots in `sources/*.json` answer with `0` outbound HTTP requests.
4. **Parent-facing consent for minors under 18 (DPDP):** Learners with `ageYears < 18` must register a distinct `parentPhone`, and all lessons stay blocked until that parent phone records explicit consent.
5. **Zero ads, zero profiling, zero behavioural tracking:** Settings validation rejects tracking/ad/profiling keys, and the SQLite schema is audited to hold only minimal functional columns.
6. **Hard per-user daily budget cap:** Once a learner hits `dailyBudget.maxMessagesPerDay` or `maxTokensPerDay`, the service returns a graceful limit notice in their language without crashing.
7. **`STOP` ends the session:** Sending `STOP` immediately closes active sessions and halts further replies.

## What this template does NOT claim

- It does **not** replace a school teacher or classroom instruction.
- It does **not** guarantee exam scores, board pass rates, or admissions.
- It does **not** certify DPDP compliance on its own — any organisation launching to minors must complete legal review of verifiable parental consent and applicable rules before going live.
- Offline JSON snapshots are sample open-licensed study excerpts; schools and NGOs should verify curriculum alignment and revision dates for their state board.
