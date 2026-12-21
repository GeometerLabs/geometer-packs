# Geometer Open-Source Agent Templates (`templates/`)

**All 16 open-source, Apache-2.0 Agent Templates — built for both global Builders and local Streetlist Operators.**

A **template** is a ready, tested agent for one recurring real-world job, tailored by a single JSON settings file and executed behind Geometer's limits, human approvals, and tamper-evident record. Everything under `templates/` is licensed under the **Apache License 2.0** (see [`../LICENSE`](../LICENSE)): fork it, self-host it, localize it, or ship it to local businesses with zero lock-in.

This directory is the single canonical open-source home for:

- **16 Agent Templates** across four categories (`commerce/`, `education/`, `support/`, `public/`, plus open design specs in `community/`).
- **12 Single-Binary Go Shop Desk Runtimes** in [`../go/`](../go/README.md): `cmd/bookings`, `cmd/orders`, `cmd/fees`, `cmd/stock-orders`, `cmd/parts`, `cmd/listings`, `cmd/refund-desk`, `cmd/jobs`, `cmd/desk`, `cmd/study`, `cmd/vault`, and `cmd/mandi`.
- **Shared Runtime Modules** in [`../modules/`](../modules/README.md) (accounting, approvals, channels, limits, payments, record, signing, stand-ins, voice).
- **Transparent Price Sheets** in [`../prices/`](../prices/README.md) used to render localized operator sell guides (`en`, `hi`, `ml`, `kn`).
- **Hosted Demo & Utility Scripts** in [`../scripts/`](../scripts/) (`build-demo.ts`, `demo-page.js`, `web-modules.ts`, `sync-terms.py`).
- **Turnkey Deployment Bundle** in [`../bundle/`](../bundle/README.md) for local and VPS deployments.

---

## 2-Command Quickstarts

### For Builders (build & test locally with zero paid accounts)

Every template runs offline on your own machine against local stand-in services (requires Go 1.24+ and Node 22+):

```sh
# 1. Build all single-binary Go Shop Desk runtimes
(cd go && GOWORK=off go build -o bin/ ./cmd/...)

# 2. Run any template's tests and compiled-binary hand-check (example: Repair & alteration job card)
node --test templates/commerce/jobs/test/ && node templates/commerce/jobs/scripts/hand-check.ts
```

### For Streetlist Operators (inspect & deploy a shop desk)

Use the included [`../bundle/`](../bundle/README.md), [`SELL-GUIDE.md`](SELL-GUIDE.md), and localized [`sell/guide.en.md`](commerce/jobs/sell/guide.en.md) guides to configure and deploy any desk for a local shop, coaching center, clinic, committee, or farm:

```sh
# 1. Build the Go binary for the desk you are deploying (example: Bookings desk)
(cd go && GOWORK=off go build -o bin/bookings ./cmd/bookings)

# 2. Review the example settings & operator guide, then apply via bundle/
cat templates/commerce/bookings/settings/*.example.json && cat bundle/README.md | head -n 60
```

---

## 1. Invoices, Dues, and Credit

| Template | Folder | Go Binary | Hand-Check | Docs & Guides |
| --- | --- | --- | --- | --- |
| **Outstanding invoice follow-up** | [commerce/invoices](commerce/invoices/README.md) | `go/cmd/fees` | `Held 10 of 10` | [README](commerce/invoices/README.md) · [Explanation](commerce/invoices/Explanation.md) · [Sell guide](commerce/invoices/sell/guide.en.md) · [Guard spec](commerce/invoices/scripts/guard-spec.ts) |
| **Credit book** (*khata* mode) | [education/fees](education/fees/README.md) | `go/cmd/fees` | `Held 5 of 5` | [README](education/fees/README.md) (`creditBook` settings block) |
| **Fee and dues collection** | [education/fees](education/fees/README.md) | `go/cmd/fees` | `Held 27 of 27` | [README](education/fees/README.md) · [Explanation](education/fees/Explanation.md) · [Guard spec](education/fees/scripts/guard-spec.ts) |

## 2. Jobs, Bookings, and Orders

| Template | Folder | Go Binary | Hand-Check | Docs & Guides |
| --- | --- | --- | --- | --- |
| **Repair & alteration job card** | [commerce/jobs](commerce/jobs/README.md) | `go/cmd/jobs` | `Held 12 of 12` | [README](commerce/jobs/README.md) · [Explanation](commerce/jobs/Explanation.md) · [Sell guide](commerce/jobs/sell/guide.en.md) · [Guard spec](commerce/jobs/scripts/guard-spec.ts) |
| **Bookings** *(incl. equipment rental)* | [commerce/bookings](commerce/bookings/README.md) | `go/cmd/bookings` | `Held 36 of 36` | [README](commerce/bookings/README.md) · [Explanation](commerce/bookings/Explanation.md) |
| **Orders** *(incl. bakery batch sheet & pickup holds)* | [commerce/orders](commerce/orders/README.md) | `go/cmd/orders` | Stand-in + batch-sheet tests | [README](commerce/orders/README.md) · [Explanation](commerce/orders/Explanation.md) · [Bakery example](commerce/orders/settings/sweet-crumb-bakery.example.json) |
| **Stock orders** | [commerce/stock-orders](commerce/stock-orders/README.md) | `go/cmd/stock-orders` | Stand-in checks | [README](commerce/stock-orders/README.md) · [Explanation](commerce/stock-orders/Explanation.md) |
| **Shop of several parts** | [commerce/parts](commerce/parts/README.md) | `go/cmd/parts` | Contract suite | [README](commerce/parts/README.md) |
| **Listings** *(free Streetlist shop page)* | [commerce/listings](commerce/listings/README.md) | `go/cmd/listings` | Stand-in checks | [README](commerce/listings/README.md) *(no WhatsApp, money, or Guard)* |

## 3. Cohorts and Support Desks

| Template | Folder | Go Binary | Hand-Check | Docs & Guides |
| --- | --- | --- | --- | --- |
| **Policy-and-refund desk** | [support/policy-refund-desk](support/policy-refund-desk/README.md) | `go/cmd/refund-desk` | `Held 10 of 10` | [README](support/policy-refund-desk/README.md) · [Explanation](support/policy-refund-desk/Explanation.md) · [Sell guide](support/policy-refund-desk/sell/guide.en.md) · [OpenAPI](support/policy-refund-desk/openapi/refunds-desk.openapi.json) |
| **Enrolment and access desk** | [education/enrolment-desk](education/enrolment-desk/README.md) | `go/cmd/fees` | `Held 8 of 8` | [README](education/enrolment-desk/README.md) · [Explanation](education/enrolment-desk/Explanation.md) · [Sell guide](education/enrolment-desk/sell/guide.en.md) · [Guard spec](education/enrolment-desk/scripts/guard-spec.ts) |

## 4. Village, Community, and Public-Access Learning

Low-cost templates designed for villages, small towns, committees, families, farmers, and students. Design specs open for public comment also live in [`community/`](community/README.md): [self-help-group](community/self-help-group/README.md), [community-fund](community/community-fund/README.md), [meeting-follow-through](community/meeting-follow-through/README.md).

| Template | Folder | Go Binary | Hand-Check | Docs & Guides |
| --- | --- | --- | --- | --- |
| **Community & committee fund book** | [public/fund-book](public/fund-book/README.md) | `go/cmd/fees` | `Held 8 of 8` | [README](public/fund-book/README.md) · [Explanation](public/fund-book/Explanation.md) · [Guide](public/fund-book/sell/guide.en.md) |
| **Official letter & document checklist desk** | [public/letter-checklist](public/letter-checklist/README.md) | `go/cmd/desk` | `Held 8 of 8` | [README](public/letter-checklist/README.md) · [Explanation](public/letter-checklist/Explanation.md) · [Guide](public/letter-checklist/sell/guide.en.md) |
| **Study explainer (Wikipedia & NCERT)** | [education/study-explainer](education/study-explainer/README.md) | `go/cmd/study` | `Held 8 of 8` | [README](education/study-explainer/README.md) · [Explanation](education/study-explainer/Explanation.md) · [Guide](education/study-explainer/sell/guide.en.md) |
| **Everyday English practice** | [education/english-practice](education/english-practice/README.md) | `go/cmd/study` | `Held 7 of 7` | [README](education/english-practice/README.md) · [Explanation](education/english-practice/Explanation.md) · [Guide](education/english-practice/sell/guide.en.md) |
| **Bill, warranty & renewal vault** | [public/bill-vault](public/bill-vault/README.md) | `go/cmd/vault` | `Held 7 of 7` | [README](public/bill-vault/README.md) · [Explanation](public/bill-vault/Explanation.md) · [Guide](public/bill-vault/sell/guide.en.md) |
| **Mandi net-price & season cost tracker** | [public/mandi-tracker](public/mandi-tracker/README.md) | `go/cmd/mandi` | `Held 7 of 7` | [README](public/mandi-tracker/README.md) · [Explanation](public/mandi-tracker/Explanation.md) · [Guide](public/mandi-tracker/sell/guide.en.md) |

---

## Directory Layout & Contributing

- [`SELL-GUIDE.md`](SELL-GUIDE.md) — Spec every template follows for its local selling and operator deployment guide.
- [`../go/`](../go/README.md) — The Go Shop Desk runtime source (`go.mod`: `github.com/GeometerLabs/agents/go`). Verify with `(cd go && GOWORK=off go test -count=1 ./...)`.
- [`../modules/`](../modules/README.md) — Shared TypeScript/spec runtime modules and stand-ins.
- [`../prices/`](../prices/README.md) — Dated price lists and renderer for localized operator guides.
- [`../scripts/`](../scripts/) — Hosted browser demo builder (`build-demo.ts`, `web-modules.ts`, `demo-page.js`) and terms sync (`sync-terms.py`).
- [`../bundle/`](../bundle/README.md) — Deployment CLI, operator control panel, backup, and update tooling.
- Note: The `refunddesk`, `bookings`, and `orders-jobs` `geo/2` state-space exploration worlds live alongside the Payments charter in [`../packs/payments/explore/`](../packs/payments/explore/).

Every runnable template follows the same layout: `package.json`, `template.json`, `README.md`, `Explanation.md`, `Deferred.md`, `settings/*.example.json`, `scripts/hand-check.ts`, `scripts/guard-spec.ts`, `sell/guide.en.md`, and `test/`.
