# Deferred — Bill, warranty & renewal vault (W3.5 / T32)

What is intentionally left out of this initial build, so nothing is overstated:

| Item | Current state | What is needed before live community rollout |
| --- | --- | --- |
| Live WhatsApp Business / Gupshup webhook adapter | Tested via local HTTP & stdio JSON-lines against `go/bin/vault` | Wire Meta/Gupshup media download + interactive Confirm/Edit button payloads and approved utility templates. |
| Photo OCR / vision extractor | Structured extraction payload accepted by `/api/proposals`; no live vision model bundled | Connect a bounded, low-cost vision extraction step capped by `internal/budget` that feeds only into `ProposeFromPhoto`. |
| External photo blob deletion hook | `DeleteBill` / `DeleteAllBills` permanently remove SQLite rows and return `photo_refs_removed` | Connect local disk or object-storage deletion callback to physically unlink returned `photo_refs_removed`. |
| Native-language wording review (`hi`, `ml`, `kn`) | Prompts and claim drafts are currently in English | Add fixed word packs in Hindi, Malayalam, and Kannada and obtain native-speaker review before public launch. |
| DPDP Act 2023 privacy notice & legal check | Per-user SQLite isolation, export, and `"delete all"` are implemented in code | Review retention periods, consent text, and photo storage terms with legal counsel before onboarding households. |
| Real `geo-guard` live sidecar qualification | `scripts/guard-spec.ts` emits a schema-1 limits spec and `guard.toml` | Compile and run end-to-end against licensed `geo-guard` in staging before connecting live WhatsApp credentials. |
