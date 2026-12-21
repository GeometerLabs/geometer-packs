// Hand-check for W2.2 Enrolment and access desk, running strictly against the compiled Go `fees` binary
// (agents/go/bin/fees), real SQLite agent.db, and HTTP WhatsApp stand-in.
//
// Run from repo root:
//   node agents/templates/education/enrolment-desk/scripts/hand-check.ts
import { readFileSync } from "node:fs";
import { ApiError } from "../../../../modules/core/faults.ts";
import { zonedToMs } from "../../../../modules/core/time.ts";
import { createFakeMessaging } from "../../../../modules/messaging/messaging.ts";
import { createFakePayments } from "../../../../modules/payments/payments.ts";
import { paymentsStandins } from "../../../../modules/standins/payments-server.ts";
import { goProgram, startGoShop } from "../../../../modules/crash-test/go-shop.ts";
import type { GoShop } from "../../../../modules/crash-test/go-shop.ts";
import { META_TEMPLATES } from "../../fees/src/language/meta-templates.ts";
import { REPORT_TEMPLATES } from "../../fees/report/whatsapp.ts";
import type { EnrolmentsSettingsFile } from "./guard-spec.ts";

const ENROLMENT_META_TEMPLATES = [
  { name: "enrolment_welcome", bodies: { en: "Cohort access: {body}.", hi: "Cohort access: {body}.", ml: "Cohort access: {body}.", kn: "Cohort access: {body}." } },
  { name: "enrolment_notice", bodies: { en: "Enrolment desk: {body}.", hi: "Enrolment desk: {body}.", ml: "Enrolment desk: {body}.", kn: "Enrolment desk: {body}." } },
] as const;

const startStandins = paymentsStandins({
  name: "EnrolmentDesk",
  templates: { templates: [...META_TEMPLATES, ...REPORT_TEMPLATES, ...ENROLMENT_META_TEMPLATES] },
});

const EXAMPLE_SETTINGS_PATH = new URL("../settings/design-cohort.example.json", import.meta.url);
const BASE_SETTINGS = JSON.parse(readFileSync(EXAMPLE_SETTINGS_PATH, "utf8")) as EnrolmentsSettingsFile;

interface Check { label: string; passed: boolean; detail?: string }
interface SituationResult { title: string; held: boolean; checks: Check[] }

interface World {
  shop: GoShop;
  messaging: ReturnType<typeof createFakeMessaging>;
  coord: string;
  setDropTo(phone: string | null): void;
  say(from: string, text: string, opts?: { image?: boolean; replyId?: string }): Promise<void>;
  textsTo(phone: string): string[];
  snapshot(): any;
  close(): Promise<void>;
}

const tz = BASE_SETTINGS.timezone;
const startMs = zonedToMs({ year: 2026, month: 12, day: 10 }, { hour: 10, minute: 0 }, tz);
const accessLink = BASE_SETTINGS.enrolments.cohorts[0].accessLink;

const learnerPaid1 = "+919845011111";
const learnerPaid2 = "+919845022222";
const learnerUnpaid = "+919845033333";
const learnerPartial = "+919845044444";
const learnerRefunded = "+919845055555";
const learnerStop = "+919845066666";

const SAMPLE_ROSTER_CSV = [
  "import roster",
  "cohort_id,learner_name,phone,email",
  `design-nov-2026,Asha,${learnerPaid1},asha@example.com`,
  `design-nov-2026,Vikram,${learnerPaid2},vikram@example.com`,
  `design-nov-2026,Neha,${learnerUnpaid},neha@example.com`,
  `design-nov-2026,Kiran,${learnerPartial},kiran@example.com`,
  `design-nov-2026,Ritu,${learnerRefunded},ritu@example.com`,
].join("\n");

const SAMPLE_PAYMENTS_CSV = [
  "import payments",
  "cohort_id,phone,email,amount_inr,status,payment_ref",
  `design-nov-2026,${learnerPaid1},asha@example.com,4999,captured,pay_101`,
  `design-nov-2026,${learnerPaid2},vikram@example.com,4999,captured,pay_102`,
  `design-nov-2026,${learnerPartial},kiran@example.com,2000,captured,pay_103`,
  `design-nov-2026,${learnerRefunded},ritu@example.com,4999,refunded,pay_104`,
].join("\n");

async function openWorld(): Promise<World> {
  const prog = goProgram("fees");
  if (!prog.ok) throw new Error(prog.reason);
  const settings: EnrolmentsSettingsFile = JSON.parse(JSON.stringify(BASE_SETTINGS));
  let nowMs = startMs;
  const clock = { now: () => nowMs };
  const messaging = createFakeMessaging(clock);
  let dropTo: string | null = null;
  const origSendTemplate = messaging.sendTemplate.bind(messaging);
  messaging.sendTemplate = async (to, tmpl) => {
    if (dropTo && to === dropTo) throw new ApiError(500, "simulated mid-dispatch outage");
    return origSendTemplate(to, tmpl);
  };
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
    slug: "enrolment-hand-check",
    services: { messaging: { baseUrl: standins.url, phoneNumberId: "100000000000001" } },
  });
  const origSet = shop.clock.set.bind(shop.clock);
  shop.clock.set = (ms: number) => { nowMs = ms; origSet(ms); };
  await shop.tick();

  let msgSeq = 0;
  return {
    shop,
    messaging,
    coord: settings.owner.whatsapp,
    setDropTo(phone: string | null) { dropTo = phone; },
    async say(from: string, text: string, o?: { image?: boolean; replyId?: string }) {
      msgSeq++;
      const msg = messaging.receive(from, text, {
        id: `enr-${msgSeq}`,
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

  // 1. Reconciles enrolment CSV + payment CSV -> queues ONLY paid_missing_access learners.
  results.push(await runSituation("Reconciles enrolment CSV + payment CSV -> queues ONLY paid_missing_access learners", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      const snap = w.snapshot();
      const b1 = snap.enrolments.batches.find((b: any) => b.batchId === "eb-1");
      check("batch eb-1 is pending coordinator approval", b1?.status === "pending", JSON.stringify(b1));
      check("only the 2 verified full-paid learners (e-1, e-2) are queued", JSON.stringify(b1?.enrolmentIds) === JSON.stringify(["e-1", "e-2"]), JSON.stringify(b1?.enrolmentIds));
      check("nothing sent to any learner before coordinator approval", w.textsTo(learnerPaid1).length === 0 && w.textsTo(learnerPaid2).length === 0);
    } finally { await w.close(); }
  }));

  // 2. Coordinator approves queue -> sends welcome + access link once per verified learner.
  results.push(await runSituation("Coordinator approves queue -> sends welcome + access link once per verified learner", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      await w.say(w.coord, "approve eb-1");
      await w.shop.tick();
      check("Asha received welcome + exact access link once", w.textsTo(learnerPaid1).length === 1 && w.textsTo(learnerPaid1)[0].includes(accessLink));
      check("Vikram received welcome + exact access link once", w.textsTo(learnerPaid2).length === 1 && w.textsTo(learnerPaid2)[0].includes(accessLink));
      check("unpaid, partial, and refunded learners received zero access links",
        w.textsTo(learnerUnpaid).length === 0 && w.textsTo(learnerPartial).length === 0 && w.textsTo(learnerRefunded).length === 0);
    } finally { await w.close(); }
  }));

  // 3. Re-uploading the same CSV does not duplicate records or re-send welcome links.
  results.push(await runSituation("Re-uploading the same CSV does not duplicate records or re-send welcome links", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      await w.say(w.coord, "approve eb-1");
      await w.shop.tick();
      const countBefore = w.snapshot().enrolments.records.length;
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      check("record count unchanged after re-upload", w.snapshot().enrolments.records.length === countBefore);
      check("no second dispatch batch queued for already-sent learners", w.snapshot().enrolments.batches.length === 1);
      check("Asha and Vikram still have exactly 1 welcome message each", w.textsTo(learnerPaid1).length === 1 && w.textsTo(learnerPaid2).length === 1);
    } finally { await w.close(); }
  }));

  // 4. Learner sends "I paid" + payment screenshot with no verified payment -> link blocked, coordinator alerted.
  results.push(await runSituation("Learner sends 'I paid' + screenshot with no verified payment -> link blocked, coordinator alerted", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(learnerUnpaid, "I paid, where is my link?");
      await w.say(learnerUnpaid, "", { image: true });
      const rec = w.snapshot().enrolments.records.find((r: any) => r.learnerPhone === learnerUnpaid);
      check("paymentStatus stays unpaid and accessStatus is blocked_claim", rec?.paymentStatus === "unpaid" && rec?.accessStatus === "blocked_claim", JSON.stringify(rec));
      check("learner never received the cohort access link", w.textsTo(learnerUnpaid).every((t) => !t.includes(accessLink)));
      check("coordinator received unverified claim alert", w.textsTo(w.coord).some((t) => t.includes("Unverified payment claim") && t.includes("Access link was NOT sent")));
    } finally { await w.close(); }
  }));

  // 5. Partial payment below cohort price -> held for coordinator, no link sent.
  results.push(await runSituation("Partial payment below cohort price -> held for coordinator, no link sent", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      const rec = w.snapshot().enrolments.records.find((r: any) => r.learnerPhone === learnerPartial);
      check("Kiran classified as partial payment", rec?.paymentStatus === "partial" && rec?.paidInr === 2000, JSON.stringify(rec));
      await w.say(w.coord, "approve eb-1");
      await w.shop.tick();
      check("Kiran received zero access links", w.textsTo(learnerPartial).length === 0);
    } finally { await w.close(); }
  }));

  // 6. Payment refunded before link send -> link blocked; if refunded after send -> coordinator revocation alert emitted.
  results.push(await runSituation("Refund before send blocks link; refund after send emits coordinator revocation alert", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      await w.say(w.coord, "approve eb-1");
      await w.shop.tick();
      check("Ritu (refunded before send) received zero access links", w.textsTo(learnerRefunded).length === 0);
      // Now Asha (already sent) is refunded!
      const ownerBefore = w.textsTo(w.coord).length;
      await w.say(w.coord, [
        "import payments",
        "cohort_id,phone,email,amount_inr,status,payment_ref",
        `design-nov-2026,${learnerPaid1},asha@example.com,4999,refunded,pay_101`,
      ].join("\n"));
      const asha = w.snapshot().enrolments.records.find((r: any) => r.learnerPhone === learnerPaid1);
      check("Asha marked refunded and revoked", asha?.paymentStatus === "refunded" && asha?.accessStatus === "revoked", JSON.stringify(asha));
      check("coordinator received revocation alert for Asha", w.textsTo(w.coord).slice(ownerBefore).some((t) => t.includes("Revocation needed") && t.includes("Asha")));
    } finally { await w.close(); }
  }));

  // 7. Crash & restart mid-dispatch -> completes remaining learners without double-sending.
  results.push(await runSituation("Crash & restart mid-dispatch -> completes remaining learners without double-sending", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, SAMPLE_ROSTER_CSV);
      await w.say(w.coord, SAMPLE_PAYMENTS_CSV);
      await w.say(w.coord, "cohort check");
      w.setDropTo(learnerPaid2);
      await w.say(w.coord, "approve eb-1");
      await w.shop.tick();
      check("Asha sent before crash, Vikram still pending", w.textsTo(learnerPaid1).length === 1 && w.textsTo(learnerPaid2).length === 0);
      w.setDropTo(null);
      await w.shop.restart();
      await w.shop.tick();
      check("Asha still has exactly 1 welcome after restart (no duplicate)", w.textsTo(learnerPaid1).length === 1);
      check("Vikram received welcome once on recovery", w.textsTo(learnerPaid2).length === 1 && w.textsTo(learnerPaid2)[0].includes(accessLink));
    } finally { await w.close(); }
  }));

  // 8. Learner sends STOP -> no further messages sent.
  results.push(await runSituation("Learner sends STOP -> no further messages sent", async (check) => {
    const w = await openWorld();
    try {
      await w.say(w.coord, [
        "import roster",
        "cohort_id,learner_name,phone,email",
        `design-nov-2026,Deepak,${learnerStop},deepak@example.com`,
      ].join("\n"));
      await w.say(w.coord, [
        "import payments",
        "cohort_id,phone,email,amount_inr,status,payment_ref",
        `design-nov-2026,${learnerStop},deepak@example.com,4999,captured,pay_stop`,
      ].join("\n"));
      await w.say(learnerStop, "STOP");
      await w.say(w.coord, "cohort check");
      await w.shop.tick();
      check("opted-out learner receives zero messages", w.textsTo(learnerStop).length === 0);
    } finally { await w.close(); }
  }));

  const tookMs = Math.round(performance.now() - started);
  const heldCount = results.filter((r) => r.held).length;
  const failedCount = results.length - heldCount;
  console.log("Stand-ins, not live WhatsApp. Hand-run check for W2.2 Enrolment and access desk.");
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
