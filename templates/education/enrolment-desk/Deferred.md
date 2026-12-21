# Deferred items: Enrolment and access desk (`enrolment-desk`)

- **Direct Cosmofeed / Graphy webhook adapters**: Current intake uses deterministic CSV exports and Razorpay refund webhooks; platform-specific checkout webhooks can be added as adapters on top of `applyPaymentRows`.
- **Automatic group removal**: WhatsApp/Zoom/Discord API removal after a post-send refund is intentionally deferred; the coordinator receives an immediate revocation alert to remove the learner safely.
- **Native-speaker translations**: Fixed wording is English-verified; Hindi, Malayalam, and Kannada wording requires native-speaker review before live deployment.
- **Live Meta template approval**: `enrolment_welcome` and `enrolment_notice` must be approved on the live WhatsApp Business account before sending outside the 24-hour window.
