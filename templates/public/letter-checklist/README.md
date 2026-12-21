# Official Letter & Document Checklist Desk (`letter-checklist`, W3.2 / T24)

Target users: **Small-town & village households, local Xerox / cyber-cafe / CSC / mobile-shop operators, gram panchayat helpdesks, and NGOs.**

A WhatsApp and local-desk helper that cuts wasted office trips. Citizens pick a curated, dated checklist (bank KYC unblock, electricity meter name transfer, ration card address update, or scholarship income certificate), walk through required documents **before travelling** so missing papers are caught at home, get a clean formal letter in **English + local language** (plain text + printable A4 HTML for a ₹5 Xerox printout) preserving exact names and account/token references verbatim, and optionally track an office acknowledgement token for a single polite due-date follow-up and escalation draft.

> **Important boundary:** *Checklist and draft only — the issuing office decides eligibility.* This desk never auto-submits government or bank forms, never invents rules for unverified schemes, and wipes uploaded document photos from disk and SQLite immediately after checklist extraction.

---

## 2-command GitHub quickstart (zero paid accounts required)

Requires **Go 1.22+** and **Node 22+**. Runs completely offline on your own laptop or shop PC:

```sh
# 1. Build the Go desk binary (uses only stdlib + pure-Go SQLite)
(cd agents/go && go build -o bin/desk ./cmd/desk)

# 2. Run the template tests and full 8-situation hand-check against the compiled Go binary
node --test agents/templates/public/letter-checklist/test/ && node agents/templates/public/letter-checklist/scripts/hand-check.ts
```

To start the local HTTP desk server on the example Xerox/CSC configuration:

```sh
# Prepare a local client folder and launch the Go desk server on http://127.0.0.1:8785
agents/go/bin/desk --client /path/to/your-desk-folder
# Health check (exit 0 on HTTP 200):
agents/go/bin/desk health http://127.0.0.1:8785/healthz
```

---

## Limits held outside the AI

All safety, privacy, and non-hallucination boundaries are enforced deterministically in Go code (`agents/go/internal/desk/`) and the Guard spec (`scripts/guard-spec.ts`), never left to model prompts:

| Rule | Rule ID | What it enforces |
| --- | --- | --- |
| Verified checklists only | `verified-checklists-only` | Loads only versioned, dated JSON files with a valid `source_url` and `last_verified_date` (`YYYY-MM-DD`). Unknown or unverified schemes are refused cleanly rather than inventing rules. |
| Missing docs flagged before travel | `missing-docs-before-draft` | Walks through mandatory documents and blocks final visit-ready letter generation (HTTP `409`) when mandatory documents are missing, naming each missing item clearly before the citizen travels. |
| Exact verbatim identity & reference fields | `verbatim-letter-fields` | Substitutes applicant names, account numbers, consumer numbers, ration card numbers, and token numbers verbatim with exact string replacement — never paraphrased or altered. |
| Mandatory eligibility disclaimer | `eligibility-disclaimer` | Prints *"Checklist and draft only — the issuing office decides eligibility."* plus `source_url` and `last_verified_date` on every pre-visit summary, plain-text letter, printable HTML sheet, and escalation draft. |
| Zero automatic portal submission | `no-auto-submission` | `allowAutoSubmit` is hard-rejected if `true`; the binary and Guard spec never call any bank, utility, or government submission endpoint. |
| Immediate ephemeral photo wipe | `ephemeral-photo-wipe` | Any uploaded document photo reference (disk file and transient SQLite row) is overwritten with zeros and deleted immediately after checklist extraction (`stored_photos_count == 0`). |
| At-most-once token follow-up | `single-token-reminder` | Marks each due token `sent` inside one SQLite transaction so a token reminder + escalation draft fires at most once per token, even across retries or process restarts. |
| Per-user daily cap -> button menu | `daily-budget-cap` | Enforces a SQLite-persisted per-user daily free-text cap (`limits.dailyModelCapPerUser`) and falls back cleanly to a zero-cost deterministic button menu when reached. |
| Immediate `STOP` opt-out | `opt-out-deletes-reminders` | `STOP` (in English, Hindi, Kannada, or Malayalam) opts the user out immediately, deletes all active token reminders for that user, and blocks future reminders. |

---

## Privacy & non-submission guarantees

1. **Zero long-term PII photo storage:** Document photos (Aadhaar, PAN, passbook, ration card, bills) are never retained on disk or in SQLite after extraction. `GET /api/privacy/audit` exposes `stored_photos_count` so an operator or auditor can verify it stays `0`.
2. **No government/bank submission:** The citizen prints or copies the drafted letter and submits it in person or on the official portal themselves.
3. **Local SQLite state only:** Sessions, letter drafts, budget counters, opt-outs, and token reminders live in `<dataDir>/desk.db` in WAL mode (`synchronous = FULL`).
4. **No ads, no profiling, no third-party tracking.**

---

## Included verified-format sample checklists (`checklists/`)

| ID | Office / Errand | Jurisdiction | Last verified |
| --- | --- | --- | --- |
| `bank-kyc-unblock` | Bank KYC Update & Account Unblock | All India (RBI Regulated Banks) | `2026-12-01` |
| `electricity-meter-name-transfer` | Electricity Meter Name Transfer | Karnataka (BESCOM / State ESCOMs) | `2026-12-01` |
| `ration-card-address-update` | Ration Card Address Update / Correction | Uttar Pradesh (Food & Civil Supplies — NFSA) | `2026-12-01` |
| `scholarship-income-certificate` | Income Certificate for Student Scholarship | Maharashtra (Revenue Dept / Aaple Sarkar) | `2026-12-01` |

*Operators should periodically re-verify each state/office checklist against its official `source_url` and bump `version` and `last_verified_date` when local office rules change.*

---

## Folder layout

| Path | What it is |
| --- | --- |
| `template.json` | Builder-setup template manifest (`runtime: "go"`, `program: "desk"`) |
| `package.json` | Node scripts (`test`, `hand-check`, `guard-spec`) — zero npm dependencies |
| `checklists/*.json` | 4 curated, dated, multilingual (`en`, `hi`, `kn`, `ml`) sample checklists |
| `settings/jan-suvidha-desk.example.json` | Example CSC / Xerox helpdesk configuration |
| `scripts/guard-spec.ts` | Generates the Guard policy spec & `guard.toml` boundary snippet |
| `scripts/hand-check.ts` | Runs all 8 situations against the compiled `agents/go/bin/desk` binary |
| `sell/guide.en.md` | Deployment guide for CSC/Xerox operators, gram panchayats, and NGOs |
| `test/` | Unit tests for checklists, settings, Guard spec, and deployment guide |
| `Explanation.md` | Design decisions and invariants |
| `Deferred.md` | Honest list of what is not built yet |
