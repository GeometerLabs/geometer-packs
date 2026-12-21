# Deferred — Mandi net-price & season cost tracker (W3.6 / T22)

What is not built or tested yet in this initial release:

| Item | Current state | What is needed before live FPO / village rollout |
| --- | --- | --- |
| Scheduled Agmarknet / e-NAM live fetcher | Reads dated CSV and JSON files (`LoadRatesCSV` / `LoadRatesJSON`) with strict 48h staleness cutoff | Add a scheduled fetcher for official data.gov.in Agmarknet API / e-NAM / state APMC feeds with operator fallback CSV upload. |
| Rural dialect voice-note transcription | Text parsing (`"DAP 2400"`, `"Tractor 3 hrs 1800"`) tested in Go | Connect bounded voice-note transcription (`internal/voice`) with a confirmation step before logging expenses from audio. |
| Live WhatsApp Business / Gupshup wiring | Tested locally via HTTP and stdio JSON-lines on `go/bin/mandi` | Wire Meta/Gupshup webhook and approved daily mandi-alert utility template. |
| Native-language wording review (`hi`, `ml`, `kn`) | Summary text and warnings are currently in English | Add Hindi, Malayalam, and Kannada fixed templates and complete native-speaker review with local farmers/FPOs. |
| Multi-lot / staggered harvest tracking | Single harvest yield total per crop season | Support partial harvest sales (e.g., selling 5 quintals now and holding 10 quintals in storage) with remaining-lot break-even. |
| Real `geo-guard` live sidecar qualification | `scripts/guard-spec.ts` emits schema-1 limits spec and `guard.toml` | Compile and verify with licensed `geo-guard` in staging before connecting live WhatsApp or upstream feed credentials. |
