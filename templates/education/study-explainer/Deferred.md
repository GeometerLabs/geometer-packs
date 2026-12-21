# Deferred: what Study Explainer leaves open

9 December 2026. Each item is left out on purpose, with why and when to revisit it.

| Left open | Why | Revisit when |
| --- | --- | --- |
| **Legal review of DPDP Act (s. 2(f), s. 9) and 2025 Rules for minor-facing launch** | Verifiable parental consent and educational-institution exemptions are legal obligations, not purely software flags. The consent gate is implemented in Go, but no live minor-facing deployment should start without legal sign-off. | Before any live pilot involving learners under 18 |
| **Native speaker review of Hindi, Kannada, and Malayalam strings** | Initial translations in `sources/*.json`, `consent.go`, and `explainer.go` are machine-assisted drafts and need review by local schoolteachers. | Before distributing to regional schools |
| **Local Wikipedia ZIM archive reader** | Current offline support loads structured JSON snapshots (`sources/*.json`). Direct `.zim` (Kiwix) archive extraction would add heavy decompression dependencies. | A village library requests full offline Wikipedia search |
| **Live WhatsApp template submission (`whatsapp-templates.json`)** | All tests run against the compiled Go binary and local stand-ins; no Meta Business / Gupshup account has been connected yet. | First institutional or NGO pilot prepares for WhatsApp onboarding |
| **Voice-note input and audio explanations** | Voice transcription and TTS carry separate per-minute costs and accuracy checks that must be measured before offering them. | An institutional partner funds a measured voice pilot |
| **Expanded NCERT / State Board chapter pack** | Four sample chapters are bundled to validate the offline snapshot format and all 8 hand-check invariants. | Teachers or NGOs curate their full syllabus JSON pack |
