# Official Letter & Document Checklist Desk: what was built, and why

**Built:** 9 December 2026 (Wave 3, deliverable W3.2 / T24).

## Why this exists

In small towns and villages, routine office errands — unblocking a bank account for Re-KYC, transferring an electricity meter name, correcting a ration card address, or requesting a revenue income certificate for a student scholarship — routinely fail on the first visit because one required paper is missing or a formal English application is needed at the counter. Each wasted trip costs travel money and a day of wages.

Local Xerox shops, CSCs (Jan Seva / Jan Suvidha Kendras), gram panchayat helpdesks, and NGOs already help citizens prepare these packets. This template gives them a low-cost, predictable Go desk program (`agents/go/cmd/desk`) backed by curated, dated JSON checklists so citizens check every mandatory paper before leaving home and print a clean bilingual formal letter.

## Architecture and key design choices

1. **Curated, versioned, dated checklists (`agents/go/internal/desk/checklists.go`)**
   - Every checklist is a plain JSON file on disk with `id`, `version`, `state`, `office`, `source_url`, `last_verified_date` (`YYYY-MM-DD`), `required_docs[]`, and multilingual `letter_template` blocks (`en`, `hi`, `kn`, `ml`).
   - Startup validation rejects any checklist missing a valid date, official URL, or English template, and computes a SHA-256 digest of each file.
   - `Registry.Resolve` matches only verified checklists by ID, exact title, or unambiguous keywords. Any unknown or ambiguous scheme returns `ErrUnknownScheme` cleanly instead of letting a language model invent eligibility criteria or required documents.

2. **Pre-visit check before letter generation (`agents/go/internal/desk/session.go`)**
   - A session records which required documents the citizen actually has. `PreVisitReport` splits missing papers into `missing_mandatory_docs` and `missing_optional_docs` and sets `ready_to_visit: true` only when zero mandatory documents are missing.
   - `RenderLetter` returns `ErrMissingMandatoryDocs` (HTTP `409`) if mandatory documents are still missing (unless a caller explicitly passes `allow_incomplete: true`), flagging every missing document before travel.
   - All user-provided strings (`applicant_name`, `account_number`, `consumer_number`, `ration_card_number`, `token_number`, addresses) are inserted via exact literal substitution (`strings.ReplaceAll`). Nothing alters spelling, punctuation, or digit grouping.
   - Every output carries the verbatim disclaimer *"Checklist and draft only — the issuing office decides eligibility."* plus `source_url` and `last_verified_date`, and sets `auto_submitted: false`.

3. **Ephemeral photo wipe (`agents/go/internal/desk/privacy.go`)**
   - Identity documents (Aadhaar, PAN, passbook, bills) are sensitive PII. Keeping them in a local shop database creates serious misuse and DPDP risk.
   - `ProcessDocumentPhoto` extracts checklist presence against the active verified checklist, then unconditionally overwrites any temporary disk file with zeros before unlinking it, deletes the transient row from SQLite `ephemeral_photos`, zeroes the in-memory slice, and writes a non-PII `photo_wiped` audit entry.
   - `StoredPhotoCount()` and `GET /api/privacy/audit` expose the exact count (invariant: `0`) so tests and operators can check it directly.

4. **Crash-safe at-most-once token reminders & `STOP`**
   - Citizens who submit their packet at an office can record the acknowledgement/token number and expected due date.
   - `ProcessDueReminders` runs inside a single SQLite `BEGIN IMMEDIATE` transaction (WAL mode, `synchronous = FULL`), filters out any opted-out user, transitions due `active` rows to `sent`, and drafts a polite status/escalation letter preserving the token number verbatim. Because the state flip commits before returning, retries or restarts cannot emit duplicate reminders.
   - `STOP` (in English, Hindi, Kannada, or Malayalam) writes the user to `opt_outs` and deletes all `active` rows from `token_reminders` in one transaction.

5. **Per-user daily budget cap with zero-cost button menu fallback**
   - Public-interest desks must stay near-zero cost per citizen so a village shop or NGO can afford to keep them running.
   - `daily_budget_usage` persists each user's daily free-text count in SQLite. Once `dailyModelCapPerUser` is reached, `HandleMessage` returns `mode: "button_menu"` with deterministic checklist buttons (`checklist:<id>`). Tapping a button starts a checklist without consuming model quota.

6. **Hand-check runs on the compiled Go binary**
   - `scripts/hand-check.ts` spawns the compiled `agents/go/bin/desk` binary against the real sample checklists in `checklists/`, drives all 8 situations through the binary's HTTP handler, inspects disk files and audit records directly, and kills/restarts the binary mid-test to verify SQLite durability across crashes.
