# Deferred items: Outstanding invoice follow-up (`invoices`)

- **Live WhatsApp & Razorpay runs**: Tested against local HTTP stand-ins and stub Guard only; real Meta template approval (`invoice_reminder`, `invoice_owner_notice`, `invoice_buyer_notice`) and live gateway credentials are required before live use.
- **Native-speaker translations**: English messages are deterministic and verified; Hindi, Malayalam, and Kannada invoice packs require native-speaker review before live deployment.
- **Private PDF bill viewer**: `billRef` is carried on reminders when `allowBillAttachment` is enabled; authenticated PDF file hosting via private tokens is deferred to the panel integration step.
- **Tally / Zoho Books auto-sync**: Current intake is deterministic CSV upload and WhatsApp commands; direct ERP connectors are out of scope for Wave 1.
- **Credit book merge**: Merging `creditBook` into `invoices` as `mode: "khata"` is deferred until both lanes have pilot feedback.
- **Ready presets for Tally, Zoho Books and Vyapar exports** (owner, 11 Dec 2026: "wait for the first client file", decision 70): not built. `fees invoices-csv --columns` maps any export's headers today; presets wait for real export headers, because a guessed preset maps the wrong column on a changed export. (Amounts like `18,500.00` and day-first dates are converted since 11 Dec 2026; amounts with paise are still reported by line, never rounded.)
