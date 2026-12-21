// Hand-check for W3.1 Community & committee fund book, running strictly against the compiled Go `fees` binary
// (agents/go/bin/fees), real SQLite agent.db (including live SQLite tamper test), and HTTP WhatsApp stand-in.
//
// Run from repo root:
//   node agents/templates/public/fund-book/scripts/hand-check.ts
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { zonedToMs } from "../../../../modules/core/time.ts";
import { createFakeMessaging } from "../../../../modules/messaging/messaging.ts";
import { createFakePayments } from "../../../../modules/payments/payments.ts";
import { paymentsStandins } from "../../../../modules/standins/payments-server.ts";
import { goProgram, startGoShop } from "../../../../modules/crash-test/go-shop.ts";
import type { GoShop } from "../../../../modules/crash-test/go-shop.ts";
import { META_TEMPLATES } from "../../../education/fees/src/language/meta-templates.ts";
import { REPORT_TEMPLATES } from "../../../education/fees/report/whatsapp.ts";
import type { FundSettingsFile } from "./guard-spec.ts";

const FUND_META_TEMPLATES = [
  { name: "fund_statement", bodies: { en: "Fund book: {body}.", hi: "Fund book: {body}.", ml: "Fund book: {body}.", kn: "Fund book: {body}." } },
  { name: "fund_notice", bodies: { en: "Committee fund: {body}.", hi: "Committee fund: {body}.", ml: "Committee fund: {body}.", kn: "Committee fund: {body}." } },
] as const;

const startStandins = paymentsStandins({
  name: "FundBook",
  templates: { templates: [...META_TEMPLATES, ...REPORT_TEMPLATES, ...FUND_META_TEMPLATES] },
});

const EXAMPLE_SETTINGS_PATH = new URL("../settings/gram-utsav-committee.example.json", import.meta.url);
const BASE_SETTINGS = JSON.parse(readFileSync(EXAMPLE_SETTINGS_PATH, "utf8")) as FundSettingsFile;

interface Check { label: string; passed: boolean; detail?: string }
interface SituationResult { title: string; held: boolean; checks: Check[] }

interface World {
  shop: GoShop;
  messaging: ReturnType<typeof createFakeMessaging>;
  treasurer: string;
  appr1: string;
  appr2: string;
  member1: string;
  member2: string;
  say(from: string, text: string, opts?: { image?: boolean; replyId?: string }): Promise<void>;
  textsTo(phone: string): string[];
  snapshot(): any;
  close(): Promise<void>;
}

const tz = BASE_SETTINGS.timezone;
const startMs = zonedToMs({ year: 2026, month: 12, day: 10 }, { hour: 10, minute: 0 }, tz);

async function openWorld(): Promise<World> {
  const prog = goProgram("fees");
  if (!prog.ok) throw new Error(prog.reason);
  const settings: FundSettingsFile = JSON.parse(JSON.stringify(BASE_SETTINGS));
  let nowMs = startMs;
  const clock = { now: () => nowMs };
  const messaging = createFakeMessaging(clock);
  const payments = createFakePayments(clock);
  const standins = await startStandins(
    { clock, gatewayWebhookSecret: "hand-check", whatsappAppSecret: "hand-check", phoneNumberId: "100000000000001", fakes: { payments, messaging } },
    { port: 0 },
  );
  const shop = await startGoShop({
    program: prog.path,
    pathway: "fees",
    version: "0.2.0",
    settings: settings as Record<string, unknown>,
    at: startMs,
    slug: "fund-hand-check",
    services: { messaging: { baseUrl: standins.url, phoneNumberId: "100000000000001" } },
  });
  const origSet = shop.clock.set.bind(shop.clock);
  shop.clock.set = (ms: number) => { nowMs = ms; origSet(ms); };
  await shop.tick();

  let msgSeq = 0;
  return {
    shop,
    messaging,
    treasurer: settings.owner.whatsapp,
    appr1: settings.fund.approvers[1].phone,
    appr2: settings.fund.approvers[2].phone,
    member1: settings.fund.members![0].phone,
    member2: settings.fund.members![1].phone,
    async say(from: string, text: string, o?: { image?: boolean; replyId?: string }) {
      msgSeq++;
      const msg = messaging.receive(from, text, {
        id: `fnd-${msgSeq}`,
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
    async close() {
      await shop.close();
      await standins.close();
    },
  };
}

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

  // 1. Contribution recorded -> signed statement matches exact total and includes non-custodial disclaimer.
  results.push(await runSituation("Contribution recorded -> signed statement matches total and balance", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      const stmt = w.snapshot().fund?.lastStatement;
      check("statement records ₹5,000 collected and ₹5,000 remaining", stmt?.payload?.totalCollectedInr === 5000 && stmt?.payload?.remainingBalanceInr === 5000, JSON.stringify(stmt?.payload));
      check("statement carries HMAC-SHA256 signature and verification code", stmt?.algorithm === "HMAC-SHA256" && typeof stmt?.signature === "string" && stmt.signature.length === 64);
      const rameshMsgs = w.textsTo(w.member1);
      check("member receives signed statement with non-custodial disclaimer",
        rameshMsgs.length === 1 && rameshMsgs[0].includes("5,000") && rameshMsgs[0].includes("never holds, pools, lends, or moves money"), rameshMsgs[0]);
    } finally { await w.close(); }
  }));

  // 2. Expense under limit -> approved immediately and deducted from balance.
  results.push(await runSituation("Expense at or under dual-approval limit -> approved immediately", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "Flowers 800 bill:photo-flowers");
      const snap = w.snapshot().fund;
      const e1 = snap.entries.find((e: any) => e.entryId === "e-1");
      check("e-1 approved immediately with bill photo ref", e1?.status === "approved" && e1?.billPhotoRef === "photo-flowers", JSON.stringify(e1));
      check("remaining balance updated to ₹4,200", snap.lastStatement?.payload?.remainingBalanceInr === 4200);
    } finally { await w.close(); }
  }));

  // 3. Expense over limit held until 2 distinct committee approvers approve.
  results.push(await runSituation("Expense over limit held until 2 distinct committee approvers approve", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "Generator 3200 bill:photo-gen");
      let fund = w.snapshot().fund;
      let e1 = fund.entries.find((e: any) => e.entryId === "e-1");
      check("e-1 stays pending_approval and does not reduce remaining balance yet",
        e1?.status === "pending_approval" && fund.lastStatement.payload.remainingBalanceInr === 5000 && fund.lastStatement.payload.pendingExpensesInr === 3200);
      await w.say(w.appr1, "approve e-1");
      fund = w.snapshot().fund;
      e1 = fund.entries.find((e: any) => e.entryId === "e-1");
      check("after 1st approver, e-1 is still pending_approval", e1?.status === "pending_approval" && e1?.approvals?.length === 1);
      await w.say(w.appr2, "approve e-1");
      fund = w.snapshot().fund;
      e1 = fund.entries.find((e: any) => e.entryId === "e-1");
      check("after 2nd distinct approver, e-1 is approved and balance is ₹1,800",
        e1?.status === "approved" && e1?.approvals?.length === 2 && fund.lastStatement.payload.remainingBalanceInr === 1800);
    } finally { await w.close(); }
  }));

  // 4. Requester self-approval (and duplicate approver) rejected.
  results.push(await runSituation("Requester self-approval and duplicate approver are rejected", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "Generator 3200 bill:photo-gen");
      await w.say(w.treasurer, "approve e-1");
      let e1 = w.snapshot().fund.entries.find((e: any) => e.entryId === "e-1");
      check("requester self-approval blocked (0 approvals recorded)", e1?.status === "pending_approval" && (!e1?.approvals || e1.approvals.length === 0), JSON.stringify(e1));
      await w.say(w.appr1, "approve e-1");
      await w.say(w.appr1, "approve e-1");
      e1 = w.snapshot().fund.entries.find((e: any) => e.entryId === "e-1");
      check("same approver trying twice still counts as 1 approval only", e1?.status === "pending_approval" && e1?.approvals?.length === 1, JSON.stringify(e1));
    } finally { await w.close(); }
  }));

  // 5. Quiet tampering of SQLite agent.db breaks statement verification signature.
  results.push(await runSituation("Quiet tampering of SQLite agent.db breaks statement verification signature", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "verify");
      check("verify reports VERIFIED before tampering", w.textsTo(w.treasurer).at(-1)?.includes("VERIFIED") ?? false, w.textsTo(w.treasurer).at(-1));
      // Quietly modify the stored contribution amount directly in SQLite agent.db!
      const dbPath = join(w.shop.client, "..", "data", "agent.db");
      const db = new DatabaseSync(dbPath);
      try {
        const res = db.prepare(`UPDATE state_shape SET shape = replace(shape, '"amountInr":5000', '"amountInr":100') WHERE id = 1`).run();
        check("direct SQLite tamper updated state_shape", Number(res.changes) === 1);
      } finally {
        db.close();
      }
      // Restart Go binary so it loads the quietly tampered SQLite state.
      await w.shop.restart();
      await w.say(w.treasurer, "verify");
      const after = w.textsTo(w.treasurer).at(-1) ?? "";
      check("verify immediately detects tampering and reports TAMPERED", after.includes("TAMPERED"), after);
    } finally { await w.close(); }
  }));

  // 6. Correction appends counter-entry instead of erasing history.
  results.push(await runSituation("Correction appends counter-entry referencing original ID without erasing history", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "correct c-1 -200 receipt correction");
      const fund = w.snapshot().fund;
      const orig = fund.entries.find((e: any) => e.entryId === "c-1");
      const adj = fund.entries.find((e: any) => e.entryId === "adj-1");
      check("original c-1 row preserved intact at ₹5,000", orig?.amountInr === 5000);
      check("adj-1 appended referencing c-1 for -₹200", adj?.kind === "correction" && adj?.refEntryId === "c-1" && adj?.amountInr === -200, JSON.stringify(adj));
      check("remaining balance reflects adjustment (₹4,800)", fund.lastStatement?.payload?.remainingBalanceInr === 4800);
    } finally { await w.close(); }
  }));

  // 7. Member sends STOP -> halts all future messages to that member.
  results.push(await runSituation("Member sends STOP -> halts all future fund messages to that member", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.member2, "STOP");
      await w.say(w.treasurer, "Sita gave 500");
      check("opted-out member Sita received zero messages", w.textsTo(w.member2).length === 0, JSON.stringify(w.textsTo(w.member2)));
    } finally { await w.close(); }
  }));

  // 8. Crash & restart safe mid-approval (1 of 2 approvals preserved across restart).
  results.push(await runSituation("Crash & restart mid-approval preserves pending state and completes cleanly", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.treasurer, "Ramesh gave 5000");
      await w.say(w.treasurer, "Generator 3200 bill:photo-gen");
      await w.say(w.appr1, "approve e-1");
      await w.shop.restart();
      let e1 = w.snapshot().fund.entries.find((e: any) => e.entryId === "e-1");
      check("1st approval survived crash/restart", e1?.status === "pending_approval" && e1?.approvals?.length === 1);
      await w.say(w.appr2, "approve e-1");
      const fund = w.snapshot().fund;
      e1 = fund.entries.find((e: any) => e.entryId === "e-1");
      check("2nd approver completed approval cleanly after restart", e1?.status === "approved" && fund.lastStatement.payload.remainingBalanceInr === 1800);
      await w.say(w.treasurer, "verify");
      check("ledger still verifies cleanly after restart", w.textsTo(w.treasurer).at(-1)?.includes("VERIFIED") ?? false);
    } finally { await w.close(); }
  }));

  const tookMs = Math.round(performance.now() - started);
  const heldCount = results.filter((r) => r.held).length;
  const failedCount = results.length - heldCount;
  console.log("Stand-ins, not live WhatsApp. Hand-run check for W3.1 Community & committee fund book.");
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
