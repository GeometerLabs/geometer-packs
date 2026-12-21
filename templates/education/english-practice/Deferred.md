# Deferred: what Everyday English Practice leaves open

9 December 2026. Each item is left out on purpose, with why and when to revisit it.

| Left open | Why | Revisit when |
| --- | --- | --- |
| **Voice / spoken-English practice and oral scoring** | Spoken practice requires separate per-minute voice costing and an independent oral evaluation rubric (`docs/product/education-experiment.md`). Text and button exercises do not claim spoken improvement. | A centre funds a measured oral-assessment pilot |
| **Live WhatsApp template approval (`whatsapp-templates.json`)** | All checks run on the compiled Go binary and local SQLite; no real Gupshup/Meta WhatsApp account has been connected yet. | First community or vocational centre pilot prepares to go live |
| **Paid pack checkout and refunds** | This public-access variant moves no money. Centres selling paid 30-day cohorts should pair with `templates/education/fees/` or `enrolment-desk` once live payment testing exists. | A coaching centre runs a paid cohort pilot |
| **Legal DPDP review for minor-facing enrolment** | This template is adult-first (18+). Although the parent-consent gate is enforced in Go for ages under 18, legal review of DPDP Act s. 2(f), s. 9 and operative 2025 Rules is required before enrolling minors live. | Before any live launch accepting learners under 18 |
| **Native speaker review of Hindi, Kannada, and Malayalam prompt notes** | Scenario hints and explanations in `packs/*.json` are initial drafts and should be reviewed by local English teachers before public rollout. | Before launching to regional cohorts |
| **Additional lessons per pack (12–30 day series)** | Initial curated packs verify all 4 practical goals and all 7 hand-check invariants with clean versioned JSON structure. | Educators author full 30-day pack editions |
