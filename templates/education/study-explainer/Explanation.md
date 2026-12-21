# Explanation: how Study Explainer (W3.3) works, and why

9 December 2026. This explains the design choices in `agents/go/internal/study/` (`source.go`, `explainer.go`, `consent.go`, `budget.go`) and `agents/templates/education/study-explainer/`. Read [README.md](README.md) first for how to run it; [Deferred.md](Deferred.md) lists what is left open.

## Core design decisions

1. **Offline-first grounded snapshots (`sources/*.json`).** Village libraries and government/NGO schools often have intermittent or expensive mobile data. Every bundled chapter carries its own `id`, `kind`, `title`, `sourceRef`, `revisionDate`, `license`, `keyTerms`, grade-banded `explanations` (`en`, `hi`, `kn`, `ml`), and 3 deterministic `checkQuestions`. When `offlineOnly: true`, the Go binary makes zero outbound network calls.
2. **Clean refusal over open-weight guessing.** If a topic does not match any approved local snapshot (and online Wikipedia lookup is either disabled or returns 404), `SourceLoader.Lookup` returns `ErrNoGroundedSource` and the learner receives a plain-language refusal instead of a hallucinated answer.
3. **English technical terms kept side-by-side.** Explanations in Hindi, Kannada, and Malayalam preserve key scientific/technical vocabulary in English (for example, `Chlorophyll`, `Stomata`, `Displacement`, `Ohm's Law`) so students preparing for higher classes learn the standard terms alongside plain local-language intuition.
4. **Parent-facing consent gate (`consent.go`).** Following `docs/product/education-experiment.md`, learners under 18 cannot start a lesson until a distinct `parentPhone` on file grants consent. A minor or third-party phone number cannot approve consent (`ErrParentMismatch`).
5. **Minimal SQLite schema audited for zero tracking (`store.go`).** `AuditSchemaNoTracking()` inspects `sqlite_master` and `PRAGMA table_info` at runtime to verify that no advertising, profiling, behavioural analytics, device fingerprint, or location columns exist.
6. **Hard per-user daily caps (`budget.go`).** Daily message and token usage are enforced atomically inside SQLite transactions so a single active user or burst of messages cannot run up hosting bills.
7. **Single Go binary (`cmd/study`).** Both W3.3 (`mode: "explainer"`) and W3.4 (`mode: "english"`) compile into one zero-dependency Go binary (`agents/go/bin/study`) backed by `modernc.org/sqlite`.
