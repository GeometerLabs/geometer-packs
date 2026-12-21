# Explanation: how Everyday English Practice (W3.4) works, and why

9 December 2026. This explains the design choices in `agents/go/internal/study/` (`packs.go`, `english.go`, `budget.go`, `consent.go`) and `agents/templates/education/english-practice/`. Read [README.md](README.md) first; [Deferred.md](Deferred.md) lists what is left open.

## Core design decisions

1. **Curated, versioned packs (`packs/*.json`).** Every pack (`workplace-emails`, `job-interviews`, `customer-messages`, `everyday-phrases`) carries an explicit `id`, `version`, and `updatedDate`. Each lesson has exactly 5 prompts: 4 deterministic multiple-choice button prompts (0 model tokens) plus 1 short rewrite exercise.
2. **Bounded rewrite feedback + button-only fallback.** Short rewrite feedback always follows the same compact 3-line structure (`Original` / `Cleaner` / `Rule`, no lecturing) and is metered against `dailyBudget.maxRewriteTokensPerDay`. Once a learner reaches the daily rewrite token cap, the runtime switches cleanly to `button_only` mode so practice continues at zero model cost.
3. **Crash-safe, idempotent SQLite session accounting (`store.go`, `english.go`).** Both `english_deliveries(idempotency_key)` and `UNIQUE(learner_id, pack_id, day)` guarantee that retried webhooks or server restarts never double-count a session or double-charge a learner's daily allowance.
4. **Delivered, started, and completed tracked separately.** Per `docs/product/education-experiment.md`, a delivery receipt is never a completed exercise. `GetProgress` counts only `status = 'completed'` sessions toward `CompletedSessions` and `StreakDays`, and prints the plain note `"Completed N practice sessions"` alongside an explicit non-certification disclaimer.
5. **Adult-first scope (18+) with minor consent protection.** Adults aged 18+ start immediately; learners under 18 remain blocked until a distinct registered parent phone records consent, with zero ads, profiling, or behavioural tracking anywhere in the database.
