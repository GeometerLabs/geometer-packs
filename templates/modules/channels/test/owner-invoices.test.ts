// Tests for the reusable One-Tap WhatsApp Send UI & route (/send), Invoice Follow-up owner page section,
// /invoices add/CSV route, /answer invoice actions, CSRF enforcement, and cross-part customerBalances badge.
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import type { Server } from "node:http";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { frontHandler } from "../front.ts";
import type { ChannelBackend, Offer, OwnerCred, OwnerInvoicesView, OwnerOneTapItem, OwnerView } from "../backend.ts";
import { checkChannelEvent } from "../events.ts";
import type { ChannelEvent } from "../events.ts";
import { openOwnerAccess } from "../owner-access.ts";
import { OWNER_COOKIE, csrfFor } from "../owner-session.ts";
import { ownerPage } from "../owner-page.ts";
import { OWNER_INVOICES_WORDS } from "../owner-invoices.ts";
import { OWNER_CREDIT_WORDS, OWNER_KHATA_WORDS } from "../owner-credit.ts";
import { POSTER_WORDS, counterPosterPage } from "../poster.ts";
import { OWNER_CSS, POSTER_CSS } from "../look.ts";
import { PAGE_POLICY } from "../front.ts";
import { esc } from "../../core/html.ts";
import { LANGUAGES } from "../../language/languages.ts";
import type { PagesFile } from "../pages-file.ts";

const OWNER = "+919800000001";
const SERVER = "https://partners.example/s/acme";
const dir = mkdtempSync(join(tmpdir(), "owner-invoices-"));
const servers: Server[] = [];
after(() => { for (const s of servers) s.close(); rmSync(dir, { recursive: true, force: true }); });

const BANNED = /\b(safe|guaranteed|proves?|certified|100%|bot|earn|earning|income|leaderboard|streak|founder)\b/iu;

const D = (ch: string) => ch.repeat(32);

const OFFER: Offer = {
  shop: {
    name: "Acme Wholesale", timezone: "Asia/Kolkata", languages: ["en", "hi", "ml", "kn"],
    deposit: { amountInr: 100, holdMinutes: 60 }, cancellation: { windowHours: 24 },
    payment: { kind: "upi", payee: "Acme" }, paused: false,
  },
  services: [],
};

function sampleInvoices(overrides: Partial<OwnerInvoicesView> = {}): OwnerInvoicesView {
  return {
    companyName: "Acme Wholesale Pvt Ltd",
    gstin: "29ABCDE1234F1Z5",
    deliveryMode: "manual",
    prepareDigest: D("1"),
    pendingBatch: {
      batchId: "batch-1",
      date: "2026-12-13",
      totalInr: 18500,
      digest: D("2"),
      invoices: [
        { invoiceId: "inv-1", invoiceNo: "INV-142", buyerName: "Rajesh Hardware", balanceInr: 18500, dueDate: "2026-12-10" },
      ],
    },
    sendQueue: [
      {
        case: "batch-0:inv-1",
        batchId: "batch-0",
        invoiceId: "inv-1",
        invoiceNo: "INV-142",
        buyerName: "Rajesh Hardware",
        balanceInr: 18500,
        dueDate: "2026-12-10",
        message: "Acme Wholesale: Invoice INV-142 for Rajesh Hardware is due on 2026-12-10. Balance due: ₹18,500.",
        waUrl: "https://wa.me/919845011111?text=Acme%20Wholesale%3A%20Invoice%20INV-142",
        digest: D("3"),
      },
      {
        case: "batch-0:inv-2",
        batchId: "batch-0",
        invoiceId: "inv-2",
        invoiceNo: "INV-143",
        buyerName: "Kiran Traders",
        balanceInr: 5000,
        dueDate: "2026-12-11",
        message: "Acme Wholesale: Invoice INV-143 for Kiran Traders is due on 2026-12-11. Balance due: ₹5,000.",
        waUrl: "https://wa.me/919845022222?text=Acme%20Wholesale%3A%20Invoice%20INV-143",
        tappedAtMs: 1_765_600_000_000,
        digest: D("4"),
      },
    ],
    invoices: [
      { invoiceId: "inv-1", invoiceNo: "INV-142", buyerName: "Rajesh Hardware", amountInr: 18500, balanceInr: 18500, dueDate: "2026-12-10", status: "open", remindersSent: 1, digest: D("a") },
      { invoiceId: "inv-2", invoiceNo: "INV-143", buyerName: "Kiran Traders", amountInr: 5000, balanceInr: 5000, dueDate: "2026-12-11", status: "open", optedOut: true, digest: D("b") },
      { invoiceId: "inv-3", invoiceNo: "INV-144", buyerName: "Suresh Electric", amountInr: 12000, balanceInr: 12000, dueDate: "2026-12-08", status: "disputed", disputeReason: "short delivery of 2 cartons", digest: D("c") },
      { invoiceId: "inv-4", invoiceNo: "INV-140", buyerName: "Meena Stores", amountInr: 8000, balanceInr: 0, dueDate: "2026-12-01", status: "paid_owner_marked", digest: D("d") },
    ],
    counts: { open: 2, disputed: 1, paid: 1, totalOpenInr: 23500 },
    ...overrides,
  };
}

function sampleOneTap(inv: OwnerInvoicesView): OwnerOneTapItem[] {
  return [
    ...inv.sendQueue.map((r) => ({
      kind: "invoice_reminder",
      action: "invoice_send",
      case: r.case,
      digest: r.digest,
      label: `${r.invoiceNo} · ${r.buyerName}`,
      recipientName: r.buyerName,
      amountPaise: r.balanceInr * 100,
      message: r.message,
      waUrl: r.waUrl,
      ...(r.tappedAtMs !== undefined ? { tappedAtMs: r.tappedAtMs } : {}),
    })),
  ];
}

function baseView(overrides: Partial<OwnerView> = {}): OwnerView {
  const invoices = sampleInvoices();
  return {
    shop: { name: "Acme Wholesale", timezone: "Asia/Kolkata", ownerLanguage: "en" },
    kind: "fees",
    services: [],
    items: [],
    upcoming: [],
    invoices,
    oneTap: sampleOneTap(invoices),
    ...overrides,
  };
}

async function startShop(o: {
  initialView: () => OwnerView;
  onSubmit?: (events: ChannelEvent[], getView: () => OwnerView, setView: (v: OwnerView) => void) => "saved" | "refused";
  waitMs?: number;
}) {
  const access = openOwnerAccess(join(dir, `access-${Math.random().toString(36).slice(2)}.sqlite`));
  const pages: PagesFile = { schema: 1, base: SERVER, ownerBase: `${SERVER}/owner`, slug: "acme", url: "https://pages.example/acme", pageUrl: "https://pages.example/p/acme123", whatsapp: "+919800000002", panelUrl: "https://partners.example/shops/acme" };
  const who = () => ({ owner: OWNER, base: pages.ownerBase });
  let current = o.initialView();
  const submitted: ChannelEvent[] = [];
  const isOwner = (c: OwnerCred | undefined) => typeof c === "object" && "session" in c && access.check(c.session, who(), Date.now()) !== undefined;
  const backend: ChannelBackend = {
    offer: async () => OFFER,
    submit: async (events, owner) => {
      if (!isOwner(owner)) return "refused";
      submitted.push(...events);
      if (o.onSubmit) return o.onSubmit(events, () => current, (v) => { current = v; });
      return "saved";
    },
    view: async () => null,
    owner: async (c) => (isOwner(c) ? current : null),
    linkState: async (link) => access.linkState(link, who(), Date.now()),
    signin: async (link) => { const r = access.consume(link, who(), Date.now()); return r.ok ? { session: r.session, expiresAtMs: r.expiresAt } : { state: r.state }; },
    signout: async (s) => { access.end(s, Date.now()); },
  };
  const server = createServer(frontHandler({ shops: { acme: { publicUrl: SERVER, backend, pages: () => pages } }, waitMs: o.waitMs ?? 30 }));
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  servers.push(server);
  const url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  const linkToken = access.issue({ ...who(), via: "page", now: Date.now() }).token;
  const signedIn = access.consume(linkToken, who(), Date.now());
  assert.ok(signedIn.ok);
  const session = signedIn.session;
  const csrf = csrfFor(session);
  const cookie = `${OWNER_COOKIE}=${session}`;
  const get = (path: string, headers: Record<string, string> = {}) => fetch(`${url}${path}`, { headers: { cookie, ...headers }, redirect: "manual" });
  const post = (path: string, params: Record<string, string>, headers: Record<string, string> = {}) =>
    fetch(`${url}${path}`, {
      method: "POST",
      body: new URLSearchParams(params).toString(),
      redirect: "manual",
      headers: { "content-type": "application/x-www-form-urlencoded", cookie, ...headers },
    });
  return { get, post, csrf, submitted, setView: (v: OwnerView) => { current = v; }, getView: () => current };
}

test("invoice words exist in all 4 languages, are translated, and contain no banned words", () => {
  const stringsOf = (l: (typeof LANGUAGES)[number]) => {
    const w = OWNER_INVOICES_WORDS[l];
    return [
      w.title, w.modeManual, w.modeAuto, w.openCount(2), w.totalDue("₹1,000"), w.disputedCount(1), w.paidCount(3),
      w.prepare, w.pendingTitle, w.pendingTotal("₹500"), w.approveBatch, w.sendQueueTitle, w.sendQueueNote,
      w.oneTapTitle, w.oneTapNote, w.ready, w.tapped, w.sendOnWa, w.sendAgain, w.invoicesTitle, w.noneInvoices,
      w.dueLabel("2026-12-15"), w.remindersCount(1), w.optedOut, w.status.open, w.status.disputed, w.status.paid,
      w.paidNeft, w.paidUpi, w.paidCash, w.partLabel, w.modeLabel, w.partButton, w.modeOptions.neft, w.modeOptions.upi,
      w.modeOptions.cash, w.modeOptions.bank, w.disputePlaceholder, w.disputeButton, w.disputeReason("short"), w.clearDispute, w.stopButton,
      w.sendReceiptWa, w.lastPaid("₹2,500", w.modeOptions.upi), w.promisedBadge("2026-12-20"), w.promisedDateTitle, w.promisedDateLabel,
      w.promisedNoteLabel, w.promisedNotePlaceholder, w.saveDate, w.clearDate, w.statementsTitle, w.openBillsList(2, "INV-1, INV-2"),
      w.sendStatementWa, w.cashbookTitle, w.receivedToday, w.spentToday, w.cashLabel, w.upiLabel, w.bankLabel, w.totalInLabel, w.totalOutLabel,
      w.cashInDrawer, w.netTotalLabel, w.addExpenseTitle, w.expenseAmountLabel, w.expenseModeLabel, w.expenseNoteLabel, w.expenseNotePlaceholder,
      w.addExpenseButton, w.expensesToday,
      w.addTitle, w.buyerLabel, w.phoneLabel, w.invoiceNoLabel, w.amountLabel, w.dueDateLabel, w.addButton,
      w.csvTitle, w.csvLabel, w.csvButton, w.unpaidBalance("₹2,400"),
    ];
  };
  const extraStringsOf = (l: (typeof LANGUAGES)[number]) => {
    const cw = OWNER_CREDIT_WORDS[l];
    const kw = OWNER_KHATA_WORDS[l];
    const pw = POSTER_WORDS[l];
    return [
      cw.title, cw.note, cw.boxLabel, cw.boxExample, cw.write, cw.none, cw.ask,
      kw.nameLabel, kw.namePlaceholder, kw.amountLabel, kw.gave, kw.got, kw.orType,
      pw.title("Acme"), pw.headline, pw.upiAccepted("Acme"), pw.printTip, pw.shareTitle, pw.printPoster, pw.shareOnWa, pw.shareMessage("Acme", "https://pages.example/acme"),
    ];
  };
  for (const lang of LANGUAGES) {
    const list = [...stringsOf(lang), ...extraStringsOf(lang)];
    for (const s of list) {
      assert.ok(s.trim().length > 0, `${lang}: non-empty`);
      assert.doesNotMatch(s, BANNED, `${lang}: ${s}`);
    }
    if (lang !== "en") assert.notDeepEqual(list, [...stringsOf("en"), ...extraStringsOf("en")], `${lang}: translated`);
  }
});

test("ownerPage renders invoices section cleanly in all 4 languages, escapes HTML, and stays CSP-safe", () => {
  for (const language of LANGUAGES) {
    const view = baseView();
    view.invoices!.invoices[0].buyerName = 'Rajesh <script>alert(1)</script> Hardware';
    view.invoices!.sendQueue[0].message = 'Msg with <b>html</b> & "quotes"';
    const page = ownerPage({ base: `${SERVER}/owner`, language, view, relayAsks: [], csrf: D("f") });
    const w = OWNER_INVOICES_WORDS[language];
    assert.ok(!/<script|style="/iu.test(page), `${language}: no script or inline style`);
    assert.ok(page.includes('id="invoices-h"'), `${language}: section anchor`);
    assert.ok(page.includes(w.title) && page.includes(w.modeManual) && page.includes(w.prepare), `${language}: summary bar`);
    assert.ok(page.includes("₹23,500") && page.includes("29ABCDE1234F1Z5"), `${language}: totals and GSTIN`);
    assert.ok(page.includes('name="action" value="invoice_prepare"') && page.includes(`name="digest" value="${D("1")}"`), `${language}: prepare form`);
    assert.ok(page.includes(esc(w.approveBatch)) && page.includes('name="action" value="invoice_approve"') && page.includes(`name="case" value="batch-1"`), `${language}: pending batch`);
    assert.ok(page.includes(`action="${SERVER}/owner/send"`) && page.includes('name="action" value="invoice_send"'), `${language}: one-tap /send form`);
    assert.ok(page.includes(w.ready) && page.includes(w.sendOnWa), `${language}: ready row`);
    assert.ok(page.includes(w.tapped) && page.includes(w.sendAgain), `${language}: tapped row`);
    assert.ok(!page.includes("https://wa.me/"), `${language}: raw wa.me link is never exposed directly; must go through /send gate`);
    assert.ok(page.includes("&lt;script&gt;alert(1)&lt;/script&gt;") && page.includes("&lt;b&gt;html&lt;/b&gt;"), `${language}: escaped untrusted text`);
    // Open invoice actions
    assert.ok(page.includes(w.paidNeft) && page.includes(w.paidUpi) && page.includes(w.paidCash), `${language}: full paid buttons`);
    assert.ok(page.includes('name="via" value="neft"') && page.includes('name="via" value="upi"') && page.includes('name="via" value="cash"'), `${language}: payment mode hidden fields`);
    assert.ok(page.includes('<select name="via">') && page.includes(w.partButton), `${language}: partial payment form`);
    assert.ok(page.includes('name="action" value="invoice_dispute"') && page.includes('name="reason"'), `${language}: dispute form`);
    assert.ok(page.includes('name="action" value="invoice_stop"'), `${language}: STOP button for non-opted-out buyer`);
    // Disputed invoice shows reason & Clear dispute
    assert.ok(page.includes("short delivery of 2 cartons") && page.includes('name="action" value="invoice_clear"') && page.includes(w.clearDispute), `${language}: disputed row`);
    // Add & CSV forms
    assert.ok(page.includes(`action="${SERVER}/owner/invoices"`) && page.includes('name="mode" value="single"') && page.includes('name="mode" value="csv"'), `${language}: add/import forms`);
    assert.ok(page.includes(`name="csrf" value="${D("f")}"`), `${language}: csrf present`);
    // Invoice reminders are NOT duplicated in generic oneTapSection
    assert.ok(!page.includes('id="onetap-h"'), `${language}: no duplicate generic section for invoice_reminder`);
  }

  // Delivery mode "whatsapp" shows plain automatic pill, and English copy stays free of technical jargon
  const enPage = ownerPage({ base: `${SERVER}/owner`, language: "en", view: baseView(), relayAsks: [] });
  assert.ok(enPage.includes("Unpaid bills") && enPage.includes("Today&#39;s reminder list") && enPage.includes("Approve today&#39;s list"));
  assert.ok(enPage.includes("Send from your own WhatsApp") && enPage.includes("Paste bills from Tally or Excel"));
  assert.ok(enPage.includes("Rajesh Hardware, 9845011111, INV-101, 18500, 2026-12-15"));
  assert.ok(!enPage.includes("One-tap WhatsApp") && !enPage.includes("Approve batch") && !enPage.includes("Import CSV"));

  const autoView = baseView({ invoices: sampleInvoices({ deliveryMode: "whatsapp", sendQueue: [] }), oneTap: [] });
  const autoPage = ownerPage({ base: `${SERVER}/owner`, language: "en", view: autoView, relayAsks: [] });
  assert.ok(autoPage.includes("Sent automatically on WhatsApp") && !autoPage.includes("Send from your own WhatsApp"));
});

test("generic reusable oneTapSection renders non-invoice oneTap items and skips invoice_reminder items", () => {
  const view = baseView({
    oneTap: [
      ...sampleOneTap(sampleInvoices()),
      {
        kind: "credit_reminder",
        action: "credit_ask",
        case: "c-ramesh",
        digest: D("9"),
        label: "Credit book · Ramesh",
        recipientName: "Ramesh",
        amountPaise: 240000,
        message: "Hi Ramesh, balance ₹2,400 due at Acme.",
        waUrl: "https://wa.me/919845099999?text=Hi%20Ramesh",
      },
    ],
  });
  const page = ownerPage({ base: `${SERVER}/owner`, language: "en", view, relayAsks: [], csrf: D("f") });
  assert.ok(page.includes('id="onetap-h"'), "generic oneTap section rendered");
  assert.ok(page.includes("Credit book · Ramesh") && page.includes("₹2,400"), "label and amount");
  assert.ok(page.includes('name="action" value="credit_ask"') && page.includes('name="case" value="c-ramesh"'), "posts to /send with item action/case");
  assert.equal(page.split('name="case" value="batch-0:inv-1"').length - 1, 1, "invoice_reminder appears once (only in invoices sendQueue)");
});

test("cross-part customerBalances badge appears on waiting item cards only when balancePaise > 0", () => {
  const view: OwnerView = {
    shop: { name: "Acme", timezone: "Asia/Kolkata", ownerLanguage: "en" },
    kind: "orders",
    services: [],
    items: [
      { kind: "big_order", case: "o-1", digest: D("a"), actions: ["approve", "deny"], amountPaise: 50000, customer: { phone: "+919845011111", name: "Rajesh" }, channel: "whatsapp", what: "10 bags cement" },
      { kind: "big_order", case: "o-2", digest: D("b"), actions: ["approve", "deny"], amountPaise: 30000, customer: { phone: "+919845033333", name: "Priya" }, channel: "whatsapp", what: "5 bags paint" },
    ],
    upcoming: [],
    customerBalances: {
      "+919845011111": { name: "Rajesh", balancePaise: 1850000, source: "invoices" },
      "+919845033333": { name: "Priya", balancePaise: 0, source: "invoices" },
    },
  };
  for (const language of LANGUAGES) {
    const page = ownerPage({ base: `${SERVER}/owner`, language, view, relayAsks: [] });
    assert.ok(page.includes(OWNER_INVOICES_WORDS[language].unpaidBalance("₹18,500")), `${language}: shows unpaid balance badge`);
    assert.equal(page.split(OWNER_INVOICES_WORDS[language].unpaidBalance("₹18,500")).length - 1, 1, `${language}: only for customer with positive balance`);
  }
});

test("CSRF and same-origin enforcement on /send, /invoices, and /answer", async () => {
  const s = await startShop({ initialView: () => baseView() });
  // Missing CSRF -> 403
  assert.equal((await s.post("/s/acme/owner/send", { action: "invoice_send", case: "batch-0:inv-1", digest: D("3") })).status, 403);
  assert.equal((await s.post("/s/acme/owner/invoices", { mode: "csv", csv: "a,+919845011111,INV-1,500,2026-12-20" })).status, 403);
  assert.equal((await s.post("/s/acme/owner/answer", { source: "runtime", action: "invoice_approve", case: "batch-1", digest: D("2") })).status, 403);
  // Wrong CSRF -> 403
  assert.equal((await s.post("/s/acme/owner/send", { csrf: "wrong", action: "invoice_send", case: "batch-0:inv-1", digest: D("3") })).status, 403);
  // Cross-origin POST -> 403
  assert.equal((await s.post("/s/acme/owner/send", { csrf: s.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("3") }, { origin: "https://evil.example" })).status, 403);
  assert.equal(s.submitted.length, 0, "no event reached backend");
});

test("POST /send runs live gate via runtime, confirms tappedAtMs/digest update, and 303 redirects to https://wa.me/...", async () => {
  let tapClock = 1_765_610_000_000;
  const s = await startShop({
    initialView: () => baseView(),
    onSubmit: (events, getView, setView) => {
      const ev = events[0];
      if (ev.kind === "owner_action" && ev.action === "invoice_send") {
        const cur = getView();
        const nextOneTap = (cur.oneTap ?? []).map((x) =>
          x.case === ev.case && x.digest === ev.digest
            ? { ...x, tappedAtMs: ++tapClock, digest: D("7") }
            : x,
        );
        setView({ ...cur, oneTap: nextOneTap });
      }
      return "saved";
    },
  });

  // 1. First tap succeeds -> 303 redirect to verified wa.me URL
  const r1 = await s.post("/s/acme/owner/send", { csrf: s.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("3") });
  assert.equal(r1.status, 303);
  assert.equal(r1.headers.get("location"), "https://wa.me/919845011111?text=Acme%20Wholesale%3A%20Invoice%20INV-142");
  assert.equal(s.submitted.length, 1);
  assert.deepEqual(
    { kind: s.submitted[0].kind, action: (s.submitted[0] as { action: string }).action, case: (s.submitted[0] as { case: string }).case, digest: (s.submitted[0] as { digest: string }).digest },
    { kind: "owner_action", action: "invoice_send", case: "batch-0:inv-1", digest: D("3") },
  );

  // 2. Re-tap with rotated digest succeeds -> 303 redirect to wa.me URL
  const r2 = await s.post("/s/acme/owner/send", { csrf: s.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("7") });
  assert.equal(r2.status, 303);
  assert.equal(r2.headers.get("location"), "https://wa.me/919845011111?text=Acme%20Wholesale%3A%20Invoice%20INV-142");
});

test("POST /send blocks and NEVER redirects to WhatsApp when stale, paid/disappeared, unchanged, or invalid waUrl", async () => {
  // Case A: Stale digest (does not even submit)
  const sStale = await startShop({ initialView: () => baseView() });
  const rStale = await sStale.post("/s/acme/owner/send", { csrf: sStale.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("9") });
  assert.equal(rStale.status, 303);
  assert.equal(rStale.headers.get("location"), `${SERVER}/owner?lang=en&n=changed#invoices-h`);
  assert.equal(sStale.submitted.length, 0);

  // Case B: Bill gets paid during live gate -> item disappears from oneTap -> blocked, never opens WhatsApp
  const sPaid = await startShop({
    initialView: () => baseView(),
    onSubmit: (_events, getView, setView) => {
      const cur = getView();
      setView({ ...cur, oneTap: (cur.oneTap ?? []).filter((x) => x.case !== "batch-0:inv-1") });
      return "saved";
    },
  });
  const rPaid = await sPaid.post("/s/acme/owner/send", { csrf: sPaid.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("3") });
  assert.equal(rPaid.status, 303);
  assert.equal(rPaid.headers.get("location"), `${SERVER}/owner?lang=en&n=changed#invoices-h`);
  assert.ok(!String(rPaid.headers.get("location")).includes("wa.me"));

  // Case C: Runtime blocks gate (item stays unchanged until waitMs expires) -> blocked, never opens WhatsApp
  const sUnchanged = await startShop({ initialView: () => baseView(), waitMs: 20 });
  const rUnchanged = await sUnchanged.post("/s/acme/owner/send", { csrf: sUnchanged.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("3") });
  assert.equal(rUnchanged.status, 303);
  assert.equal(rUnchanged.headers.get("location"), `${SERVER}/owner?lang=en&n=changed#invoices-h`);

  // Case D: Invalid / non-wa.me URL -> rejected before submit
  const badView = baseView();
  badView.oneTap![0].waUrl = "https://evil.example/919845011111?text=phish";
  const sBadUrl = await startShop({ initialView: () => badView });
  const rBadUrl = await sBadUrl.post("/s/acme/owner/send", { csrf: sBadUrl.csrf, action: "invoice_send", case: "batch-0:inv-1", digest: D("3") });
  assert.equal(rBadUrl.status, 303);
  assert.equal(rBadUrl.headers.get("location"), `${SERVER}/owner?lang=en&n=changed#invoices-h`);
  assert.equal(sBadUrl.submitted.length, 0);
});

test("POST /invoices supports single bill add and CSV import, normalises phone, and ignores invalid input", async () => {
  const s = await startShop({ initialView: () => baseView() });

  // Single bill with Indian 10-digit phone -> normalised to +91...
  const r1 = await s.post("/s/acme/owner/invoices", {
    csrf: s.csrf,
    mode: "single",
    buyer: "  Rajesh   Hardware ",
    phone: "98450 11111",
    invoiceNo: "INV-142",
    amount: "18500",
    dueDate: "2026-12-15",
  });
  assert.equal(r1.status, 303);
  assert.equal(r1.headers.get("location"), `${SERVER}/owner?lang=en#invoices-h`);
  assert.equal(s.submitted.length, 1);
  assert.equal(s.submitted[0].kind, "owner_message");
  assert.equal((s.submitted[0] as { text: string }).text, "add Rajesh Hardware +919845011111 INV-142 18500 due 2026-12-15");

  // CSV paste -> prepends csv\n
  const csvRows = "buyer_name,phone,invoice_no,amount,due_date\nKiran Traders,+919845022222,INV-143,5000,2026-12-20";
  const r2 = await s.post("/s/acme/owner/invoices", { csrf: s.csrf, mode: "csv", csv: csvRows });
  assert.equal(r2.status, 303);
  assert.equal(r2.headers.get("location"), `${SERVER}/owner?lang=en#invoices-h`);
  assert.equal(s.submitted.length, 2);
  assert.equal((s.submitted[1] as { text: string }).text, `csv\n${csvRows}`);

  // CSV paste that already starts with csv\n -> does not double-prefix
  const r3 = await s.post("/s/acme/owner/invoices", { csrf: s.csrf, mode: "csv", csv: `csv\n${csvRows}` });
  assert.equal(r3.status, 303);
  assert.equal((s.submitted[2] as { text: string }).text, `csv\n${csvRows}`);

  // Invalid single bill (bad date) -> does not submit
  const rBad = await s.post("/s/acme/owner/invoices", {
    csrf: s.csrf, mode: "single", buyer: "Rajesh", phone: "+919845011111", invoiceNo: "INV-1", amount: "100", dueDate: "15-12-2026",
  });
  assert.equal(rBad.status, 303);
  assert.equal(s.submitted.length, 3);

  // Shop without invoices -> 404
  const sNone = await startShop({ initialView: () => baseView({ invoices: undefined, oneTap: undefined }) });
  assert.equal((await sNone.post("/s/acme/owner/invoices", { csrf: sNone.csrf, mode: "csv", csv: csvRows })).status, 404);
});

test("POST /answer handles invoice_prepare, invoice_approve, invoice_paid (full & partial), invoice_dispute, invoice_clear, and invoice_stop", async () => {
  let rot = 0;
  const s = await startShop({
    initialView: () => baseView(),
    onSubmit: (events, getView, setView) => {
      const ev = events[0];
      if (ev.kind !== "owner_action") return "saved";
      const cur = getView();
      const inv = cur.invoices!;
      const nextDigest = String(++rot).padStart(32, "0");
      if (ev.action === "invoice_prepare") {
        setView({ ...cur, invoices: { ...inv, prepareDigest: nextDigest } });
      } else if (ev.action === "invoice_approve") {
        setView({ ...cur, invoices: { ...inv, pendingBatch: undefined } });
      } else if (ev.action === "invoice_paid" || ev.action === "invoice_dispute" || ev.action === "invoice_clear" || ev.action === "invoice_stop") {
        setView({
          ...cur,
          invoices: {
            ...inv,
            invoices: inv.invoices.map((row) =>
              row.invoiceId === ev.case ? { ...row, digest: nextDigest } : row,
            ),
          },
        });
      }
      return "saved";
    },
  });

  // 1. invoice_prepare
  const rPrep = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_prepare", case: "invoices", digest: D("1") });
  assert.equal(rPrep.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);

  // 2. invoice_approve
  const rApp = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_approve", case: "batch-1", digest: D("2") });
  assert.equal(rApp.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);

  // 3. invoice_paid partial (amount + via)
  const rPart = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_paid", case: "inv-1", digest: D("a"), amount: "5000", via: "upi" });
  assert.equal(rPart.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
  const paidEv = s.submitted.at(-1) as { action: string; amountPaise?: number; via?: string };
  assert.equal(paidEv.action, "invoice_paid");
  assert.equal(paidEv.amountPaise, 500000);
  assert.equal(paidEv.via, "upi");

  // 4. Stale digest on inv-1 after rotation -> n=changed, nothing submitted
  const beforeCount = s.submitted.length;
  const rStale = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_paid", case: "inv-1", digest: D("a"), via: "neft" });
  assert.equal(rStale.headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal(s.submitted.length, beforeCount);

  // 5. Out-of-bounds partial amount (> balance) -> n=changed, nothing submitted
  const inv1Digest = s.getView().invoices!.invoices[0].digest;
  const rTooMuch = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_paid", case: "inv-1", digest: inv1Digest, amount: "999999", via: "cash" });
  assert.equal(rTooMuch.headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal(s.submitted.length, beforeCount);

  // 6. invoice_dispute forwarding reason
  const rDisp = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_dispute", case: "inv-1", digest: inv1Digest, reason: "damaged goods" });
  assert.equal(rDisp.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
  assert.equal((s.submitted.at(-1) as { reason?: string }).reason, "damaged goods");

  // 7. invoice_clear on disputed inv-3
  const rClr = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_clear", case: "inv-3", digest: D("c") });
  assert.equal(rClr.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);

  // 8. invoice_stop on inv-2 (already optedOut: true) -> rejected as changed
  const countBeforeStop = s.submitted.length;
  const rStopOpted = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_stop", case: "inv-2", digest: D("b") });
  assert.equal(rStopOpted.headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal(s.submitted.length, countBeforeStop);

  // 9. invoice_stop on inv-1 (not optedOut) -> done
  const inv1Digest2 = s.getView().invoices!.invoices[0].digest;
  const rStopOk = await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "invoice_stop", case: "inv-1", digest: inv1Digest2 });
  assert.equal(rStopOk.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
});

test("checkChannelEvent accepts invoice owner_actions including batch:inv case format, via, amountPaise, and reason", () => {
  assert.ok(checkChannelEvent({ kind: "owner_action", id: "o-1", action: "invoice_prepare", case: "invoices", digest: D("1") }).ok);
  assert.ok(checkChannelEvent({ kind: "owner_action", id: "o-2", action: "invoice_approve", case: "batch-1", digest: D("2") }).ok);
  assert.ok(checkChannelEvent({ kind: "owner_action", id: "o-3", action: "invoice_send", case: "batch-1:inv-1", digest: D("3") }).ok);
  const paid = checkChannelEvent({ kind: "owner_action", id: "o-4", action: "invoice_paid", case: "inv-1", digest: D("4"), amountPaise: 500000, via: "upi" });
  assert.ok(paid.ok && paid.event.kind === "owner_action" && paid.event.amountPaise === 500000 && paid.event.via === "upi");
  const disp = checkChannelEvent({ kind: "owner_action", id: "o-5", action: "invoice_dispute", case: "inv-1", digest: D("5"), reason: "  wrong qty " });
  assert.ok(disp.ok && disp.event.kind === "owner_action" && disp.event.reason === "wrong qty");
  assert.ok(checkChannelEvent({ kind: "owner_action", id: "o-6", action: "invoice_clear", case: "inv-1", digest: D("6") }).ok);
  assert.ok(checkChannelEvent({ kind: "owner_action", id: "o-7", action: "invoice_stop", case: "inv-1", digest: D("7") }).ok);

  // invoice_promise: set date, clear date (""), trim reason max 120, reject bad date
  const prom = checkChannelEvent({ kind: "owner_action", id: "o-8", action: "invoice_promise", case: "inv-1", digest: D("8"), promisedDate: "2026-12-20", reason: `  ${"x".repeat(150)}  ` });
  assert.ok(prom.ok && prom.event.kind === "owner_action" && prom.event.promisedDate === "2026-12-20" && prom.event.reason?.length === 120);
  const clrProm = checkChannelEvent({ kind: "owner_action", id: "o-9", action: "invoice_promise", case: "inv-1", digest: D("8"), promisedDate: "" });
  assert.ok(clrProm.ok && clrProm.event.kind === "owner_action" && clrProm.event.promisedDate === "");
  assert.equal(checkChannelEvent({ kind: "owner_action", id: "o-10", action: "invoice_promise", case: "inv-1", digest: D("8"), promisedDate: "20-12-2026" }).ok, false);

  // cashbook_expense: requires amountPaise, allows cash|upi, trims reason max 120
  const exp = checkChannelEvent({ kind: "owner_action", id: "o-11", action: "cashbook_expense", case: "2026-12-14", digest: D("9"), amountPaise: 35000, via: "cash", reason: "  Tea and snacks " });
  assert.ok(exp.ok && exp.event.kind === "owner_action" && exp.event.amountPaise === 35000 && exp.event.via === "cash" && exp.event.reason === "Tea and snacks");
  assert.equal(checkChannelEvent({ kind: "owner_action", id: "o-12", action: "cashbook_expense", case: "2026-12-14", digest: D("9"), via: "cash" }).ok, false);
  assert.equal(checkChannelEvent({ kind: "owner_action", id: "o-13", action: "cashbook_expense", case: "2026-12-14", digest: D("9"), amountPaise: 10000, via: "neft" }).ok, false);
});

test("Khatabook UI: receipts, promised dates, customer statements, today's cashbook, 2-button mobile Khata, quick-share bar, and counter QR poster", () => {
  assert.ok(POSTER_CSS.includes("@media print"), "poster stylesheet includes @media print");
  assert.ok(OWNER_CSS.includes(".cash-grid") && OWNER_CSS.includes(".khata-quick") && OWNER_CSS.includes(".share-bar"));
  assert.ok(!POSTER_CSS.includes("data-theme") && !/url\(|@import|gradient|blur\(/iu.test(POSTER_CSS));

  const richInvoices = sampleInvoices({
    invoices: [
      {
        invoiceId: "inv-1", invoiceNo: "INV-142", buyerName: "Rajesh Hardware", amountInr: 18500, balanceInr: 16000,
        dueDate: "2026-12-10", status: "open", remindersSent: 1, digest: D("a"),
        promisedDate: "2026-12-20", promisedNote: "Will pay after bank transfer",
        lastPayment: { amountInr: 2500, via: "upi", atMs: 1_765_620_000_000, remainingInr: 16000, paymentId: "pay-1" },
        receiptWaUrl: "https://wa.me/919845011111?text=Receipt%20for%20INV-142",
      },
      {
        invoiceId: "inv-2", invoiceNo: "INV-143", buyerName: "Kiran Traders", amountInr: 5000, balanceInr: 5000,
        dueDate: "2026-12-11", status: "open", optedOut: true, digest: D("b"),
        lastPayment: { amountInr: 1000, via: "cash", atMs: 1_765_620_000_000, remainingInr: 5000, paymentId: "pay-2" },
        receiptWaUrl: "javascript:alert(1)", // unsafe URL must never render
      },
    ],
    buyers: [
      {
        buyerKey: "b-rajesh", buyerName: "Rajesh Hardware", openCount: 2, totalBilledInr: 25000, totalPaidInr: 9000,
        balanceInr: 16000, openInvoiceNos: ["INV-142", "INV-145"],
        statementWaUrl: "https://wa.me/919845011111?text=Statement%20for%20Rajesh",
      },
      {
        buyerKey: "b-bad", buyerName: "Unsafe Link Buyer", openCount: 1, totalBilledInr: 1000, totalPaidInr: 0,
        balanceInr: 1000, openInvoiceNos: ["INV-146"],
        statementWaUrl: "https://evil.example/phish",
      },
    ],
    cashbook: {
      date: "2026-12-14",
      cashInInr: 4500, upiInInr: 8000, bankInInr: 12000, totalInInr: 24500,
      cashOutInr: 600, upiOutInr: 400, totalOutInr: 1000,
      netCashInr: 3900, netTotalInr: 23500,
      digest: D("e"),
      expenses: [
        { id: "ex-1", date: "2026-12-14", amountInr: 600, via: "cash", note: "Tea & courier", atMs: 1_765_620_000_000 },
      ],
    },
  });

  const view: OwnerView = {
    ...baseView({ invoices: richInvoices, oneTap: [] }),
    credit: [
      { ref: "c-1", name: "Ramesh", amountPaise: 240000, consent: "none", stopped: false, askable: true, digest: D("f") },
    ],
  };

  for (const language of LANGUAGES) {
    const page = ownerPage({
      base: `${SERVER}/owner`,
      language,
      view,
      relayAsks: [],
      csrf: D("c"),
      publicShopUrl: SERVER,
      shareShopUrl: "https://pages.example/p/acme123",
    });
    const w = OWNER_INVOICES_WORDS[language];
    const cw = OWNER_CREDIT_WORDS[language];
    const kw = OWNER_KHATA_WORDS[language];
    const pw = POSTER_WORDS[language];
    assert.ok(!/<script|style="/iu.test(page), `${language}: zero JS and zero inline style`);
    // 1. Receipt confirmation + 1-tap WhatsApp receipt (valid URL rendered, unsafe URL dropped)
    assert.ok(page.includes(w.lastPaid("₹2,500", w.modeOptions.upi)), `${language}: last paid line`);
    assert.ok(page.includes('href="https://wa.me/919845011111?text=Receipt%20for%20INV-142"'), `${language}: valid receipt waUrl`);
    assert.ok(page.includes(w.sendReceiptWa), `${language}: send receipt label`);
    assert.ok(!page.includes("javascript:alert(1)"), `${language}: unsafe receipt URL never rendered`);
    // 2. Promised date badge + Save date & Clear date forms
    assert.ok(page.includes(w.promisedBadge("2026-12-20")), `${language}: promised badge`);
    assert.ok(page.includes('class="inv-more"') && page.includes('name="action" value="invoice_promise"'), `${language}: promise form`);
    assert.ok(page.includes('type="date" value="2026-12-20"') && page.includes(w.saveDate) && page.includes(w.clearDate), `${language}: save & clear date`);
    assert.ok(page.includes('name="promisedDate" value=""'), `${language}: clear date hidden empty value`);
    // 3. Customer statements
    assert.ok(page.includes(w.statementsTitle) && page.includes("INV-142, INV-145"), `${language}: statements card`);
    assert.ok(page.includes('href="https://wa.me/919845011111?text=Statement%20for%20Rajesh"') && page.includes(w.sendStatementWa), `${language}: valid statement waUrl`);
    assert.ok(!page.includes("https://evil.example/phish"), `${language}: unsafe statement URL never rendered`);
    // 4. Today's cashbook
    assert.ok(page.includes(esc(w.cashbookTitle)) && page.includes("₹4,500") && page.includes("₹8,000") && page.includes("₹12,000") && page.includes("₹24,500"), `${language}: cashbook receipts`);
    assert.ok(page.includes("₹600") && page.includes("₹400") && page.includes("₹1,000") && page.includes("₹3,900") && page.includes("₹23,500"), `${language}: cashbook expenses & net`);
    assert.ok(page.includes('name="action" value="cashbook_expense"') && page.includes('name="case" value="2026-12-14"') && page.includes("Tea &amp; courier"), `${language}: expense form & list`);
    // 5. 2-button mobile Khata + legacy free-text box
    assert.ok(page.includes('class="khata-quick"') && page.includes('name="name"') && page.includes('name="amount"'), `${language}: 2-button khata inputs`);
    assert.ok(page.includes('name="kind" value="gave"') && page.includes(kw.gave), `${language}: gave credit button`);
    assert.ok(page.includes('name="kind" value="got"') && page.includes(kw.got), `${language}: got payment button`);
    assert.ok(page.includes('name="text"') && page.includes(cw.write), `${language}: free-text credit box preserved`);
    // 6. Owner quick-share bar
    assert.ok(page.includes('class="card share-bar"') && page.includes(esc(pw.shareTitle)), `${language}: share bar`);
    assert.ok(page.includes(`href="${SERVER}/poster?lang=${language}"`) && page.includes(pw.printPoster), `${language}: poster link`);
    assert.ok(page.includes('href="https://wa.me/?text=') && page.includes(pw.shareOnWa), `${language}: whatsapp share link`);

    // 7. Counter QR poster page
    const poster = counterPosterPage({
      shopName: "Acme <Wholesale>",
      address: "12 MG Road, Bengaluru",
      upiPayee: "Acme Traders",
      qrTarget: "https://pages.example/p/acme123",
      posterUrl: `${SERVER}/poster`,
      language,
    });
    assert.ok(!/<script|style="/iu.test(poster), `${language}: poster zero JS and zero inline style`);
    assert.ok(poster.includes("Acme &lt;Wholesale&gt;") && poster.includes("12 MG Road, Bengaluru"), `${language}: poster name escaped and address`);
    assert.ok(poster.includes(pw.headline) && poster.includes("<svg") && poster.includes("https://pages.example/p/acme123"), `${language}: poster headline, QR SVG, and URL`);
    assert.ok(poster.includes(pw.upiAccepted("Acme Traders")), `${language}: poster UPI payee`);
  }
});

test("HTTP routes: invoice_promise, cashbook_expense, 2-button mobile Khata /credit, GET /poster, and owner quick-share bar", async () => {
  let rot = 0;
  const s = await startShop({
    initialView: () => ({
      ...baseView({
        invoices: sampleInvoices({
          cashbook: {
            date: "2026-12-14",
            cashInInr: 1000, upiInInr: 2000, bankInInr: 0, totalInInr: 3000,
            cashOutInr: 0, upiOutInr: 0, totalOutInr: 0, netCashInr: 1000, netTotalInr: 3000,
            digest: D("e"),
            expenses: [],
          },
        }),
      }),
      credit: [{ ref: "c-1", name: "Ramesh", amountPaise: 120000, consent: "none", stopped: false, askable: true, digest: D("f") }],
    }),
    onSubmit: (events, getView, setView) => {
      const ev = events[0];
      if (ev.kind !== "owner_action") return "saved";
      const cur = getView();
      const inv = cur.invoices!;
      const nextDigest = String(++rot).padStart(32, "0");
      if (ev.action === "invoice_promise") {
        setView({
          ...cur,
          invoices: {
            ...inv,
            invoices: inv.invoices.map((row) =>
              row.invoiceId === ev.case ? { ...row, promisedDate: ev.promisedDate || undefined, digest: nextDigest } : row,
            ),
          },
        });
      } else if (ev.action === "cashbook_expense" && inv.cashbook) {
        setView({
          ...cur,
          invoices: { ...inv, cashbook: { ...inv.cashbook, digest: nextDigest } },
        });
      }
      return "saved";
    },
  });

  // 1. invoice_promise set date + note
  const rProm = await s.post("/s/acme/owner/answer", {
    csrf: s.csrf, source: "runtime", action: "invoice_promise", case: "inv-1", digest: D("a"), promisedDate: "2026-12-22", reason: "  Friday morning ",
  });
  assert.equal(rProm.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
  const promEv = s.submitted.at(-1) as { action: string; promisedDate?: string; reason?: string };
  assert.equal(promEv.action, "invoice_promise");
  assert.equal(promEv.promisedDate, "2026-12-22");
  assert.equal(promEv.reason, "Friday morning");

  // 2. invoice_promise clear date ("")
  const dAfter = s.getView().invoices!.invoices[0].digest;
  const rClr = await s.post("/s/acme/owner/answer", {
    csrf: s.csrf, source: "runtime", action: "invoice_promise", case: "inv-1", digest: dAfter, promisedDate: "",
  });
  assert.equal(rClr.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
  assert.equal((s.submitted.at(-1) as { promisedDate?: string }).promisedDate, "");

  // 3. invoice_promise invalid date -> rejected as changed, nothing submitted
  const dAfter2 = s.getView().invoices!.invoices[0].digest;
  const beforeBad = s.submitted.length;
  const rBadDate = await s.post("/s/acme/owner/answer", {
    csrf: s.csrf, source: "runtime", action: "invoice_promise", case: "inv-1", digest: dAfter2, promisedDate: "not-a-date",
  });
  assert.equal(rBadDate.headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal(s.submitted.length, beforeBad);

  // 4. cashbook_expense valid (UPI) + invalid mode/amount rejected
  const rExp = await s.post("/s/acme/owner/answer", {
    csrf: s.csrf, source: "runtime", action: "cashbook_expense", case: "2026-12-14", digest: D("e"), amount: "250", via: "upi", reason: "Delivery boy",
  });
  assert.equal(rExp.headers.get("location"), `${SERVER}/owner?lang=en&n=done`);
  const expEv = s.submitted.at(-1) as { action: string; amountPaise?: number; via?: string; reason?: string };
  assert.deepEqual({ action: expEv.action, amountPaise: expEv.amountPaise, via: expEv.via, reason: expEv.reason }, { action: "cashbook_expense", amountPaise: 25000, via: "upi", reason: "Delivery boy" });

  const cbDigest2 = s.getView().invoices!.cashbook!.digest;
  const beforeBadExp = s.submitted.length;
  assert.equal((await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "cashbook_expense", case: "2026-12-14", digest: cbDigest2, amount: "0", via: "cash" })).headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal((await s.post("/s/acme/owner/answer", { csrf: s.csrf, source: "runtime", action: "cashbook_expense", case: "2026-12-14", digest: cbDigest2, amount: "100", via: "neft" })).headers.get("location"), `${SERVER}/owner?lang=en&n=changed`);
  assert.equal(s.submitted.length, beforeBadExp);

  // 5. POST /credit: 2-button mobile Khata (gave -> owes, got -> paid) + legacy text + validation
  const rGave = await s.post("/s/acme/owner/credit", { csrf: s.csrf, kind: "gave", name: "  Ramesh   K ", amount: "1500" });
  assert.equal(rGave.status, 303);
  assert.equal((s.submitted.at(-1) as { text: string }).text, "Ramesh K owes 1500");

  const rGot = await s.post("/s/acme/owner/credit", { csrf: s.csrf, kind: "got", name: "Ramesh K", amount: "500" });
  assert.equal(rGot.status, 303);
  assert.equal((s.submitted.at(-1) as { text: string }).text, "Ramesh K paid 500");

  const rText = await s.post("/s/acme/owner/credit", { csrf: s.csrf, text: "Suresh owes 900" });
  assert.equal(rText.status, 303);
  assert.equal((s.submitted.at(-1) as { text: string }).text, "Suresh owes 900");

  const beforeBadCredit = s.submitted.length;
  await s.post("/s/acme/owner/credit", { csrf: s.csrf, kind: "gave", name: "Ramesh\nEvil", amount: "500" });
  await s.post("/s/acme/owner/credit", { csrf: s.csrf, kind: "gave", name: "Ramesh", amount: "0" });
  await s.post("/s/acme/owner/credit", { csrf: s.csrf, kind: "bad", name: "Ramesh", amount: "500" });
  assert.equal(s.submitted.length, beforeBadCredit, "invalid 2-button credit posts do not submit");

  // 6. GET /owner includes quick-share bar pointing to /poster and WhatsApp share
  const ownerRes = await s.get("/s/acme/owner");
  assert.equal(ownerRes.status, 200);
  const ownerHtml = await ownerRes.text();
  assert.ok(ownerHtml.includes(`${SERVER}/poster?lang=en`) && ownerHtml.includes("https://wa.me/?text="));

  // 7. GET /poster renders CSP-safe printable Counter QR Poster in requested language
  const posterRes = await s.get("/s/acme/poster?lang=hi");
  assert.equal(posterRes.status, 200);
  assert.equal(posterRes.headers.get("content-security-policy"), PAGE_POLICY);
  const posterHtml = await posterRes.text();
  assert.ok(!/<script|style="/iu.test(posterHtml));
  assert.ok(posterHtml.includes("Acme Wholesale") && posterHtml.includes("<svg") && posterHtml.includes("https://pages.example/p/acme123") && posterHtml.includes(POSTER_WORDS.hi.headline));
});

test("GET /poster works across shop kinds (stock, listings, fees, orders) and falls back cleanly when offer fails", async () => {
  const failingBackend: ChannelBackend = {
    offer: async () => { throw new Error("runtime unavailable"); },
    submit: async () => "saved",
    view: async () => null,
    owner: async () => null,
  };
  const server = createServer(frontHandler({
    shops: {
      stockshop: { publicUrl: "https://partners.example/s/stockshop", backend: failingBackend, kind: "stock" },
      listshop: { publicUrl: "https://partners.example/s/listshop", backend: failingBackend, kind: "listings" },
    },
  }));
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  servers.push(server);
  const baseUrl = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  for (const slug of ["stockshop", "listshop"]) {
    const r = await fetch(`${baseUrl}/s/${slug}/poster?lang=en`);
    assert.equal(r.status, 200, `${slug}: poster 200`);
    const body = await r.text();
    assert.ok(body.includes(slug) && body.includes("<svg") && body.includes(POSTER_WORDS.en.headline), `${slug}: fallback poster content`);
  }
});
