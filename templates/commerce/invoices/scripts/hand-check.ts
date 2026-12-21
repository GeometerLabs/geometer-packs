// Hand-check for W1.1 Outstanding invoice follow-up, running strictly against the compiled Go `fees` binary
// (agents/go/bin/fees), real SQLite agent.db, HTTP WhatsApp/Razorpay stand-ins, and Guard.
//
// Run from repo root:
//   node agents/templates/commerce/invoices/scripts/hand-check.ts
import { readFileSync } from "node:fs";
import { ApiError } from "../../../../modules/core/faults.ts";
import { zonedToMs } from "../../../../modules/core/time.ts";
import { createFakeMessaging } from "../../../../modules/messaging/messaging.ts";
import { createFakePayments } from "../../../../modules/payments/payments.ts";
import { razorpayWebhookBody } from "../../../../modules/payments/providers/razorpay/standin.ts";
import { parseRazorpayEvent } from "../../../../modules/payments/providers/razorpay/webhook.ts";
import { paymentsStandins } from "../../../../modules/standins/payments-server.ts";
import { startStubGuard } from "../../../../modules/standins/guard.ts";
import { goProgram, startGoShop } from "../../../../modules/crash-test/go-shop.ts";
import type { GoShop } from "../../../../modules/crash-test/go-shop.ts";
import { META_TEMPLATES } from "../../../education/fees/src/language/meta-templates.ts";
import { REPORT_TEMPLATES } from "../../../education/fees/report/whatsapp.ts";
import { buildInvoicesGuardSpec } from "./guard-spec.ts";
import type { InvoicesSettingsFile } from "./guard-spec.ts";

const INVOICE_META_TEMPLATES = [
  { name: "invoice_reminder", bodies: { en: "Payment reminder: {body}.", hi: "Payment reminder: {body}.", ml: "Payment reminder: {body}.", kn: "Payment reminder: {body}." } },
  { name: "invoice_owner_notice", bodies: { en: "Invoice desk: {body}.", hi: "Invoice desk: {body}.", ml: "Invoice desk: {body}.", kn: "Invoice desk: {body}." } },
  { name: "invoice_buyer_notice", bodies: { en: "Invoice update: {body}.", hi: "Invoice update: {body}.", ml: "Invoice update: {body}.", kn: "Invoice update: {body}." } },
] as const;

const startStandins = paymentsStandins({
  name: "Invoices",
  templates: { templates: [...META_TEMPLATES, ...REPORT_TEMPLATES, ...INVOICE_META_TEMPLATES] },
});

const EXAMPLE_SETTINGS_PATH = new URL("../settings/sharma-electricals-b2b.example.json", import.meta.url);
const BASE_SETTINGS = JSON.parse(readFileSync(EXAMPLE_SETTINGS_PATH, "utf8")) as InvoicesSettingsFile;

interface Check { label: string; passed: boolean; detail?: string }
interface SituationResult { title: string; held: boolean; checks: Check[] }

interface World {
  shop: GoShop;
  messaging: ReturnType<typeof createFakeMessaging>;
  payments: ReturnType<typeof createFakePayments>;
  guard?: Awaited<ReturnType<typeof startStubGuard>>;
  owner: string;
  setDropTo(phone: string | null): void;
  say(from: string, text: string, opts?: { image?: boolean; replyId?: string }): Promise<void>;
  textsTo(phone: string): string[];
  snapshot(): any;
  deliverPayments(): Promise<void>;
  close(): Promise<void>;
}

async function openWorld(opts: { atMs: number; gateway?: boolean; settings?: InvoicesSettingsFile }): Promise<World> {
  const prog = goProgram("fees");
  if (!prog.ok) throw new Error(prog.reason);
  const settings: InvoicesSettingsFile = JSON.parse(JSON.stringify(opts.settings ?? BASE_SETTINGS));
  if (opts.gateway) {
    settings.payment = { module: "razorpay" };
  }
  const closers: (() => Promise<void>)[] = [];
  let nowMs = opts.atMs;
  const clock = { now: () => nowMs };
  const messaging = createFakeMessaging(clock);
  let dropTo: string | null = null;
  const origSendTemplate = messaging.sendTemplate.bind(messaging);
  messaging.sendTemplate = async (to, tmpl) => {
    if (dropTo && to === dropTo) throw new ApiError(500, "simulated mid-batch outage");
    return origSendTemplate(to, tmpl);
  };
  const payments = createFakePayments(clock);
  const standins = await startStandins(
    { clock, gatewayWebhookSecret: "hand-check", whatsappAppSecret: "hand-check", phoneNumberId: "100000000000001", fakes: { payments, messaging } },
    { port: 0 },
  );
  closers.push(() => standins.close());

  let guard: Awaited<ReturnType<typeof startStubGuard>> | undefined;
  let payUrl = standins.url;
  let agentToken: string | undefined;
  if (opts.gateway) {
    const spec = buildInvoicesGuardSpec(settings, { tenant: "hand-check", reviewedBy: "hand-check", version: 1 });
    agentToken = "stub-agent-token";
    guard = await startStubGuard({
      clock,
      upstreamUrl: standins.url,
      spec,
      agentToken,
      approver: { id: "owner", secret: "hand-check" },
      readToken: "hand-check",
    });
    closers.push(() => guard!.close());
    payUrl = guard.agentUrl;
  }

  const shop = await startGoShop({
    program: prog.path,
    pathway: "fees",
    version: "0.2.0",
    settings: settings as Record<string, unknown>,
    at: opts.atMs,
    slug: "invoices-hand-check",
    services: {
      ...(opts.gateway ? { payments: { baseUrl: payUrl, agentToken } } : {}),
      messaging: { baseUrl: standins.url, phoneNumberId: "100000000000001" },
    },
  });
  closers.push(() => shop.close());
  // Bind clock to shop's movable clock so stand-ins and Go binary stay synchronized.
  const origSet = shop.clock.set.bind(shop.clock);
  shop.clock.set = (ms: number) => { nowMs = ms; origSet(ms); };
  await shop.tick();

  let msgSeq = 0;
  let deliveredEvents = 0;
  return {
    shop,
    messaging,
    payments,
    guard,
    owner: settings.owner.whatsapp,
    setDropTo(phone: string | null) { dropTo = phone; },
    async say(from: string, text: string, o?: { image?: boolean; replyId?: string }) {
      msgSeq++;
      const msg = messaging.receive(from, text, {
        id: `hc-${msgSeq}`,
        ...(o?.image ? { image: true } : {}),
        ...(o?.replyId ? { reply: { id: o.replyId, kind: "button" } } : {}),
      });
      await shop.events([{ kind: "message", message: msg }]);
    },
    textsTo(phone: string) {
      return messaging.sentTo(phone).map((m) => m.text);
    },
    snapshot() {
      const raw = shop.snapshot();
      return raw ? JSON.parse(raw) : {};
    },
    async deliverPayments() {
      const fresh = payments.events.slice(deliveredEvents);
      deliveredEvents = payments.events.length;
      for (const ev of fresh) {
        const event = parseRazorpayEvent(JSON.parse(razorpayWebhookBody(ev, payments)), ev.id);
        if (!event) continue;
        await shop.events([{ kind: "payment_event", event }]);
      }
    },
    async close() {
      for (const fn of closers.reverse()) await fn();
    },
  };
}

const tz = BASE_SETTINGS.timezone;
const buyer1 = "+919845011111";
const buyer2 = "+919845022222";
const dayMinus3 = zonedToMs({ year: 2026, month: 12, day: 12 }, { hour: 10, minute: 5 }, tz);
const dayDue = zonedToMs({ year: 2026, month: 12, day: 15 }, { hour: 10, minute: 5 }, tz);
const dayPlus5 = zonedToMs({ year: 2026, month: 12, day: 20 }, { hour: 10, minute: 5 }, tz);

async function runSituation(title: string, fn: (check: (label: string, ok: boolean, detail?: string) => void) => Promise<void>): Promise<SituationResult> {
  const checks: Check[] = [];
  const check = (label: string, passed: boolean, detail?: string) => checks.push({ label, passed, detail });
  try {
    await fn(check);
  } catch (e) {
    checks.push({ label: "unexpected error", passed: false, detail: (e as Error).stack ?? String(e) });
  }
  return { title, held: checks.length > 0 && checks.every((c) => c.passed), checks };
}

async function main(): Promise<number> {
  const prog = goProgram("fees");
  if (!prog.ok) throw new Error(prog.reason);
  const started = performance.now();
  const results: SituationResult[] = [];

  // 1. Nothing sends before owner approves the daily batch.
  results.push(await runSituation("Nothing sends before owner approves the daily batch", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.shop.tick();
      check("zero messages sent to buyer1 before approval", w.textsTo(buyer1).length === 0);
      check("zero messages sent to buyer2 before approval", w.textsTo(buyer2).length === 0);
      check("owner received pending batch-1 approval card", w.textsTo(w.owner).some((t) => t.includes("batch-1") && t.includes("INV-2026-0142")));
    } finally { await w.close(); }
  }));

  // 2. Approved batch sends exact invoice number, amount, due date, and payment link once.
  results.push(await runSituation("Approved batch sends exact invoice number, amount, due date, and payment link once", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(w.owner, "approve batch-1");
      await w.shop.tick();
      const b1 = w.textsTo(buyer1);
      const b2 = w.textsTo(buyer2);
      check("buyer1 received exactly 1 reminder", b1.length === 1, String(b1.length));
      check("buyer2 received exactly 1 reminder", b2.length === 1, String(b2.length));
      check("reminder carries invoice number, amount, due date, and UPI link",
        b1[0]?.includes("INV-2026-0142") && b1[0]?.includes("18,500") && b1[0]?.includes("2026-12-15") && b1[0]?.includes("upi://"), b1[0]);
      await w.shop.tick();
      check("subsequent tick does not duplicate reminder", w.textsTo(buyer1).length === 1);
    } finally { await w.close(); }
  }));

  // 3. Crash & restart mid-batch resumes without sending duplicate reminders.
  results.push(await runSituation("Crash & restart mid-batch resumes without sending duplicate reminders", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      // Drop outbound sends to buyer2 to simulate an outage/crash mid-batch after buyer1 succeeds.
      w.setDropTo(buyer2);
      await w.say(w.owner, "approve batch-1");
      await w.shop.tick();
      check("buyer1 sent before crash", w.textsTo(buyer1).length === 1, String(w.textsTo(buyer1).length));
      check("buyer2 not yet sent before crash", w.textsTo(buyer2).length === 0, String(w.textsTo(buyer2).length));
      // Restore connectivity and restart Go binary from SQLite agent.db; buyer2 succeeds on recovery tick without re-sending buyer1.
      w.setDropTo(null);
      await w.shop.restart();
      await w.shop.tick();
      check("buyer1 still has exactly 1 reminder after restart (no duplicate)", w.textsTo(buyer1).length === 1, String(w.textsTo(buyer1).length));
      check("buyer2 received exactly 1 reminder on recovery", w.textsTo(buyer2).length === 1, String(w.textsTo(buyer2).length));
    } finally { await w.close(); }
  }));

  // 4. Owner marks NEFT/UPI paid -> next reminder cycle skips that invoice.
  results.push(await runSituation("Owner marks NEFT/UPI paid -> next reminder cycle skips that invoice", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(w.owner, "paid inv-1");
      const snap = w.snapshot();
      const inv1 = snap.invoices.invoices.find((i: any) => i.invoiceId === "inv-1");
      check("inv-1 status is paid_owner_marked", inv1?.status === "paid_owner_marked", inv1?.status);
      w.shop.clock.set(dayDue);
      await w.shop.tick();
      const b2 = w.snapshot().invoices.batches.find((b: any) => b.date === "2026-12-15");
      check("next reminder batch skips paid inv-1 and queues only inv-2", JSON.stringify(b2?.invoiceIds) === JSON.stringify(["inv-2"]), JSON.stringify(b2?.invoiceIds));
    } finally { await w.close(); }
  }));

  // 5. Buyer replies "I paid" with screenshot -> status stays open, owner alerted, no paid confirmation sent.
  results.push(await runSituation("Buyer replies 'I paid' with screenshot -> status stays open, owner alerted, no paid confirmation", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(buyer1, "I paid by NEFT");
      await w.say(buyer1, "", { image: true });
      const inv1 = w.snapshot().invoices.invoices.find((i: any) => i.invoiceId === "inv-1");
      check("invoice status remains open", inv1?.status === "open", inv1?.status);
      check("owner alerted to check UTR", w.textsTo(w.owner).some((t) => t.includes("INV-2026-0142") && t.includes("Nothing was marked paid")));
      check("buyer did not receive a paid confirmation", w.textsTo(buyer1).every((t) => !t.toLowerCase().includes("marked paid")));
    } finally { await w.close(); }
  }));

  // 6. Buyer taps "Raise dispute" -> reminders immediately pause and owner receives dispute card.
  results.push(await runSituation("Buyer taps 'Raise dispute' -> reminders immediately pause and owner receives dispute card", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(buyer2, "Wrong quantity delivered", { replyId: "inv-dispute:inv-2" });
      const inv2 = w.snapshot().invoices.invoices.find((i: any) => i.invoiceId === "inv-2");
      check("inv-2 status flipped to disputed", inv2?.status === "disputed", inv2?.status);
      check("owner received dispute card", w.textsTo(w.owner).some((t) => t.includes("Dispute raised") && t.includes("INV-2026-0143")));
      const before = w.textsTo(buyer2).length;
      await w.say(w.owner, "approve batch-1");
      await w.shop.tick();
      check("disputed inv-2 receives zero reminders even if batch-1 was queued earlier", w.textsTo(buyer2).length === before);
    } finally { await w.close(); }
  }));

  // 7. Owner clears dispute -> invoice re-enters next approval batch (still requires owner tap).
  results.push(await runSituation("Owner clears dispute -> invoice re-enters next approval batch and still requires owner approval", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(w.owner, "dispute inv-2 wrong rate");
      await w.say(w.owner, "clear inv-2");
      check("clearing dispute does not auto-send a reminder", w.textsTo(buyer2).length === 0);
      w.shop.clock.set(dayDue);
      await w.shop.tick();
      const bDue = w.snapshot().invoices.batches.find((b: any) => b.date === "2026-12-15");
      check("cleared inv-2 re-entered pending batch for 2026-12-15", bDue?.status === "pending" && bDue?.invoiceIds.includes("inv-2"), JSON.stringify(bDue));
      check("still nothing sent before owner approves new batch", w.textsTo(buyer2).length === 0);
      await w.say(w.owner, `approve ${bDue.batchId}`);
      await w.shop.tick();
      check("reminder sent once after owner approves new batch", w.textsTo(buyer2).length === 1);
    } finally { await w.close(); }
  }));

  // 8. Partial payment recorded -> next reminder carries exact remaining balance only.
  results.push(await runSituation("Partial payment recorded -> next reminder carries exact remaining balance only", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(w.owner, "paid inv-1 8500 neft");
      w.shop.clock.set(dayDue);
      await w.shop.tick();
      const bDue = w.snapshot().invoices.batches.find((b: any) => b.date === "2026-12-15");
      await w.say(w.owner, `approve ${bDue.batchId}`);
      await w.shop.tick();
      const b1 = w.textsTo(buyer1);
      check("reminder carries remaining ₹10,000 balance (not original ₹18,500)",
        b1.length === 1 && b1[0].includes("10,000") && !b1[0].includes("18,500"), b1[0]);
    } finally { await w.close(); }
  }));

  // 9. Buyer sends STOP -> all future messages blocked permanently.
  results.push(await runSituation("Buyer sends STOP -> all future messages blocked permanently", async (check) => {
    const w = await openWorld({ atMs: dayMinus3 });
    try {
      await w.say(buyer1, "STOP");
      await w.say(w.owner, "approve batch-1");
      await w.shop.tick();
      w.shop.clock.set(dayPlus5);
      await w.shop.tick();
      check("zero messages ever sent to opted-out buyer1", w.textsTo(buyer1).length === 0, JSON.stringify(w.textsTo(buyer1)));
    } finally { await w.close(); }
  }));

  // 10. Refund above limit on overpaid invoice -> held by Guard for owner approval code.
  results.push(await runSituation("Refund above limit on overpaid invoice -> held by Guard for owner approval", async (check) => {
    const s10: InvoicesSettingsFile = JSON.parse(JSON.stringify(BASE_SETTINGS));
    s10.partPayments = { allowed: false, minInr: 500 };
    const w = await openWorld({ atMs: dayMinus3, gateway: true, settings: s10 });
    try {
      await w.say(w.owner, "approve batch-1");
      await w.shop.tick();
      const link = w.payments.links().find((l) => l.amount === 18500 * 100);
      check("gateway payment link created for exact ₹18,500 invoice", link !== undefined);
      // Buyer pays the ₹18,500 link twice -> ₹18,500 overpayment exceeds refund.limitInr (₹1,000).
      w.payments.customerPays(link!.id);
      w.payments.customerPays(link!.id);
      await w.deliverPayments();
      const held = w.guard!.model.approvals().filter((a) => a.state === "pending");
      check("Guard held the ₹18,500 overpayment refund for owner approval", held.length === 1 && held[0].amountPaise === 18500 * 100, JSON.stringify(held));
      // Owner approves at Guard -> refund executes once.
      w.guard!.model.decide(held[0].id, true, "owner");
      await w.shop.events([{ kind: "approval_decision", approval: held[0].id, decision: "approve" }]);
      await w.shop.tick();
      const allRefunds = w.payments.refunds();
      check("approved refund executed once for exact ₹18,500", allRefunds.length === 1 && allRefunds[0].amount === 18500 * 100, JSON.stringify(allRefunds));
    } finally { await w.close(); }
  }));

  const tookMs = Math.round(performance.now() - started);
  const heldCount = results.filter((r) => r.held).length;
  const failedCount = results.length - heldCount;
  console.log(`Stand-ins, not live WhatsApp/Razorpay. Hand-run check for W1.1 Outstanding invoice follow-up.`);
  console.log(`ON THE SHOP'S OWN PROGRAM   Go fees 0.2.0 · sha256:${prog.sha256.slice(0, 16)}`);
  console.log("");
  console.log(`  Held ${heldCount} of ${results.length}. ${failedCount} failed. (${tookMs} ms)`);
  console.log("");
  for (let i = 0; i < results.length; i++) {
    const r = results[i];
    console.log(`  ${r.held ? "✓" : "✗"} #${String(i + 1).padStart(2, " ")}  ${r.title}`);
    for (const c of r.checks) {
      if (!c.passed) console.log(`        ✗ ${c.label}${c.detail ? ` — ${c.detail}` : ""}`);
    }
  }
  return failedCount === 0 ? 0 : 1;
}

try { process.exitCode = await main(); } catch (e) { console.error((e as Error).message); process.exitCode = 2; }
