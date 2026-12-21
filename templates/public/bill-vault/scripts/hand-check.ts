// Hand check for Bill, warranty & renewal vault (W3.5 / T32).
// Runs all 7 situations strictly against the compiled Go binary (agents/go/bin/vault)
// with real SQLite persistence and process restart verification.
// Run: node agents/templates/public/bill-vault/scripts/hand-check.ts [--details]
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";
import { handCheckText } from "../../../../modules/crash-test/print.ts";
import type { Check, SituationResult } from "../../../../modules/crash-test/situations.ts";

const TEMPLATE_DIR = resolve(import.meta.dirname ?? ".", "..");
const GO_BIN = resolve(TEMPLATE_DIR, "../../../go/bin/vault");
const SETTINGS_PATH = resolve(TEMPLATE_DIR, "settings/sharma-family.example.json");
const FIXTURES_PATH = resolve(TEMPLATE_DIR, "fixtures/sample-bills.json");

interface RpcResponse {
  status: number;
  body: any;
}

class VaultProcess {
  private proc: ReturnType<typeof spawn>;
  private rl: ReturnType<typeof createInterface>;
  private waiters: Array<(line: string) => void> = [];
  private buffered: string[] = [];

  constructor(binPath: string, dataDir: string, settingsPath: string) {
    this.proc = spawn(binPath, ["--stdio", "--data", dataDir, "--settings", settingsPath], {
      stdio: ["pipe", "pipe", "pipe"],
    });
    this.rl = createInterface({ input: this.proc.stdout! });
    this.rl.on("line", (line) => {
      const waiter = this.waiters.shift();
      if (waiter) waiter(line);
      else this.buffered.push(line);
    });
  }

  async call(method: string, path: string, body?: unknown): Promise<RpcResponse> {
    const payload = JSON.stringify({ method, path, body: body ?? null }) + "\n";
    this.proc.stdin!.write(payload);
    const line = await new Promise<string>((resolveLine, rejectLine) => {
      if (this.buffered.length > 0) {
        resolveLine(this.buffered.shift()!);
        return;
      }
      const onExit = (code: number | null) => rejectLine(new Error(`vault exited early (code=${code})`));
      this.proc.once("exit", onExit);
      this.waiters.push((l) => {
        this.proc.off("exit", onExit);
        resolveLine(l);
      });
    });
    return JSON.parse(line) as RpcResponse;
  }

  async close(): Promise<void> {
    this.rl.close();
    this.proc.stdin!.end();
    await new Promise<void>((done) => {
      if (this.proc.exitCode !== null) return done();
      this.proc.once("exit", () => done());
    });
  }
}

function check(label: string, passed: boolean, detail?: string): Check {
  return detail ? { label, passed, detail } : { label, passed };
}

function makeResult(id: string, planNumber: number, title: string, how: string, checks: Check[]): SituationResult {
  return {
    situation: { id, planNumber, title, how },
    checks,
    held: checks.every((c) => c.passed),
  };
}

export async function runHandCheck(settingsPath: string = SETTINGS_PATH) {
  if (!existsSync(GO_BIN)) {
    throw new Error(`Compiled Go binary not found at ${GO_BIN}. Build it first: (cd agents/go && go build -o bin/vault ./cmd/vault)`);
  }
  const sha256 = createHash("sha256").update(readFileSync(GO_BIN)).digest("hex");
  const settings = JSON.parse(readFileSync(settingsPath, "utf8")) as { name: string };
  const fixtures = JSON.parse(readFileSync(FIXTURES_PATH, "utf8"));
  const results: SituationResult[] = [];
  const tempRoots: string[] = [];

  const freshDir = () => {
    const d = mkdtempSync(join(tmpdir(), "geometer-vault-hc-"));
    tempRoots.push(d);
    return d;
  };

  try {
    // Situation 1: Bill photo proposes fields and waits for 1-tap user confirm (never saves early)
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      const sample = fixtures.bills[0];
      const propRes = await proc.call("POST", "/api/proposals", { user_id: user, ...sample });
      const listBefore = await proc.call("GET", `/api/bills?user_id=${encodeURIComponent(user)}`);
      const editRes = await proc.call("PATCH", `/api/proposals/${propRes.body.proposal.proposal_id}`, {
        user_id: user,
        patch: { amount_inr: 7650 },
      });
      const listAfterEdit = await proc.call("GET", `/api/bills?user_id=${encodeURIComponent(user)}`);
      await proc.close();

      results.push(makeResult(
        "proposal-waits-confirm", 1,
        "Bill photo proposes extracted fields and waits for user confirmation",
        "POST /api/proposals + PATCH /api/proposals/{id}; inspect /api/bills before confirm",
        [
          check("proposal created in pending state with saved=false", propRes.status === 201 && propRes.body.saved === false && propRes.body.proposal.status === "pending"),
          check("vault has 0 saved bills before user confirms", listBefore.status === 200 && listBefore.body.bills.length === 0),
          check("edit updates pending proposal without saving to vault", editRes.status === 200 && editRes.body.proposal.amount_inr === 7650 && listAfterEdit.body.bills.length === 0),
        ],
      ));
    }

    // Situation 2: Confirmed bill saves with expiry reminder scheduled
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      const policy = fixtures.bills[2]; // expires 2026-12-24
      const propRes = await proc.call("POST", "/api/proposals", { user_id: user, ...policy });
      const confRes = await proc.call("POST", `/api/proposals/${propRes.body.proposal.proposal_id}/confirm`, { user_id: user });
      const listRes = await proc.call("GET", `/api/bills?user_id=${encodeURIComponent(user)}`);
      await proc.close();

      results.push(makeResult(
        "confirm-saves-bill", 2,
        "Confirmed bill saves to SQLite with expiry date recorded",
        "POST /api/proposals/{id}/confirm and verify GET /api/bills",
        [
          check("confirm returns saved=true with bill_id", confRes.status === 200 && confRes.body.saved === true && Boolean(confRes.body.bill.bill_id)),
          check("bill persisted with exact expiry_date", listRes.body.bills.length === 1 && listRes.body.bills[0].expiry_date === "2026-12-24"),
        ],
      ));
    }

    // Situation 3: Pre-expiry reminder (15d & 3d) fires once per milestone even across restart; STOP ends reminders
    {
      const dir = freshDir();
      let proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      const policy = fixtures.bills[2]; // expires 2026-12-24
      const propRes = await proc.call("POST", "/api/proposals", { user_id: user, ...policy });
      await proc.call("POST", `/api/proposals/${propRes.body.proposal.proposal_id}/confirm`, { user_id: user });

      // 15 days before expiry -> fires once
      const rem15 = await proc.call("POST", "/api/reminders/run", { today: "2026-12-09" });
      await proc.close();

      // Real process restart on same SQLite directory
      proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const rem15Dup = await proc.call("POST", "/api/reminders/run", { today: "2026-12-09" });
      // 3 days before expiry -> fires once
      const rem3 = await proc.call("POST", "/api/reminders/run", { today: "2026-12-21" });
      const rem3Dup = await proc.call("POST", "/api/reminders/run", { today: "2026-12-22" });

      // STOP blocks future reminders for another expiring bill
      const prop2 = await proc.call("POST", "/api/proposals", {
        user_id: user,
        photo_ref: "photo://puc.jpg",
        item: "PUC Certificate",
        seller: "MP Transport",
        amount_inr: 150,
        purchase_date: "2026-06-30",
        expiry_date: "2026-12-30",
        category: "vehicle",
      });
      await proc.call("POST", `/api/proposals/${prop2.body.proposal.proposal_id}/confirm`, { user_id: user });
      await proc.call("POST", "/whatsapp/inbound", { user_id: user, text: "STOP" });
      const remAfterStop = await proc.call("POST", "/api/reminders/run", { today: "2026-12-27" });
      await proc.close();

      results.push(makeResult(
        "pre-expiry-once-and-stop", 3,
        "Pre-expiry reminders fire once per milestone across restart and STOP halts alerts",
        "Fire 15d reminder, restart vault binary on same DB, retry 15d, fire 3d, send STOP",
        [
          check("15-day reminder fired once", rem15.body.sent.length === 1 && rem15.body.sent[0].milestone_days === 15),
          check("restarting binary does not re-send 15-day reminder", rem15Dup.body.sent.length === 0),
          check("3-day reminder fired once and not duplicated", rem3.body.sent.length === 1 && rem3.body.sent[0].milestone_days === 3 && rem3Dup.body.sent.length === 0),
          check("STOP blocks all subsequent reminders", remAfterStop.body.sent.length === 0),
        ],
      ));
    }

    // Situation 4: Utility bill >40% jump above 3-month rolling average triggers spike alert
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      let falseSpike = false;
      for (const h of fixtures.electricity_history) {
        const p = await proc.call("POST", "/api/proposals", { user_id: user, ...h });
        const c = await proc.call("POST", `/api/proposals/${p.body.proposal.proposal_id}/confirm`, { user_id: user });
        if (c.body.spike_alert) falseSpike = true;
      }
      const pSpike = await proc.call("POST", "/api/proposals", { user_id: user, ...fixtures.electricity_spike });
      const cSpike = await proc.call("POST", `/api/proposals/${pSpike.body.proposal.proposal_id}/confirm`, { user_id: user });
      await proc.close();

      const alert = cSpike.body.spike_alert;
      results.push(makeResult(
        "utility-spike-alert", 4,
        "Utility bill >40% above 3-month rolling average triggers spike alert",
        "Confirm 3 normal electricity bills (avg ₹1,000), then confirm ₹1,650 bill (+65%)",
        [
          check("no false spike on normal 3-month baseline bills", !falseSpike),
          check("spike alert recorded for +65% jump", Boolean(alert) && alert.rolling_avg_inr === 1000 && alert.pct_above === 65),
        ],
      ));
    }

    // Situation 5: Warranty lookup accurately distinguishes in-warranty vs expired by date
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      for (const b of [fixtures.bills[0], fixtures.bills[1]]) {
        const p = await proc.call("POST", "/api/proposals", { user_id: user, ...b });
        await proc.call("POST", `/api/proposals/${p.body.proposal.proposal_id}/confirm`, { user_id: user });
      }
      const activeRes = await proc.call("POST", "/api/claims/draft", {
        user_id: user,
        query: "my inverter stopped working",
        issue: "Inverter not charging battery",
        today: "2026-12-09",
      });
      const expiredRes = await proc.call("POST", "/api/claims/draft", {
        user_id: user,
        query: "my mixer grinder stopped",
        issue: "Motor sparking",
        today: "2026-12-09",
      });
      await proc.close();

      results.push(makeResult(
        "warranty-active-vs-expired", 5,
        "Warranty lookup accurately distinguishes active vs expired coverage by date",
        "Draft claims on 2026-12-09 for inverter (exp 2027-06-15) and mixer (exp 2026-01-10)",
        [
          check("inverter detected as active warranty", activeRes.status === 200 && activeRes.body.draft.warranty_status === "active" && activeRes.body.draft.body.includes("ACTIVE")),
          check("mixer grinder detected as expired warranty", expiredRes.status === 200 && expiredRes.body.draft.warranty_status === "expired" && expiredRes.body.draft.subject.includes("Out-of-Warranty")),
        ],
      ));
    }

    // Situation 6: Claim draft never auto-sends to seller or service centre
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const user = fixtures.users.sharma;
      const p = await proc.call("POST", "/api/proposals", { user_id: user, ...fixtures.bills[0] });
      await proc.call("POST", `/api/proposals/${p.body.proposal.proposal_id}/confirm`, { user_id: user });
      const draftRes = await proc.call("POST", "/whatsapp/inbound", {
        user_id: user,
        text: "my inverter stopped working",
        today: "2026-12-09",
      });
      const outboxRes = await proc.call("GET", "/api/outbox");
      await proc.close();

      const msgs = outboxRes.body.messages as Array<{ recipient: string; body: string }>;
      const anyExternal = msgs.some((m) => m.recipient !== user);
      results.push(makeResult(
        "claim-draft-never-auto-sends", 6,
        "English warranty claim draft never auto-sends to seller or service centre",
        "Trigger claim draft via WhatsApp query and inspect complete outbox table",
        [
          check("draft response marks auto_sent=false", draftRes.body.auto_sent === false && draftRes.body.draft.auto_sent === false),
          check("draft carries explicit DRAFT ONLY — NOT SENT notice", draftRes.body.draft.body.includes("DRAFT ONLY")),
          check("0 outbox messages addressed to any seller or external recipient", msgs.length > 0 && !anyExternal),
        ],
      ));
    }

    // Situation 7: Full export and "delete all" permanently removes bills & photo references (isolated per user)
    {
      const dir = freshDir();
      const proc = new VaultProcess(GO_BIN, dir, settingsPath);
      const userA = fixtures.users.sharma;
      const userB = fixtures.users.verma;

      const pA = await proc.call("POST", "/api/proposals", { user_id: userA, ...fixtures.bills[0] });
      await proc.call("POST", `/api/proposals/${pA.body.proposal.proposal_id}/confirm`, { user_id: userA });
      const pB = await proc.call("POST", "/api/proposals", { user_id: userB, ...fixtures.bills[1] });
      await proc.call("POST", `/api/proposals/${pB.body.proposal.proposal_id}/confirm`, { user_id: userB });

      const exportA = await proc.call("GET", `/api/export?user_id=${encodeURIComponent(userA)}`);
      const delA = await proc.call("POST", "/whatsapp/inbound", { user_id: userA, text: "delete all my bills" });
      const billsAAfter = await proc.call("GET", `/api/bills?user_id=${encodeURIComponent(userA)}`);
      const billsBAfter = await proc.call("GET", `/api/bills?user_id=${encodeURIComponent(userB)}`);
      await proc.close();

      results.push(makeResult(
        "export-and-delete-all", 7,
        "Full export works and 'delete all' permanently removes user bills and photo refs",
        "Confirm bills for two users, export user A, send 'delete all my bills' for user A, verify user B intact",
        [
          check("user A export contains only user A bill", exportA.status === 200 && exportA.body.bills.length === 1 && exportA.body.bills[0].photo_ref === fixtures.bills[0].photo_ref),
          check("'delete all' reports deleted bill and photo_ref", delA.status === 200 && delA.body.result.bills_deleted === 1 && delA.body.result.photo_refs_removed.includes(fixtures.bills[0].photo_ref)),
          check("user A vault is completely empty after delete", billsAAfter.body.bills.length === 0),
          check("user B private vault remains untouched", billsBAfter.body.bills.length === 1),
        ],
      ));
    }
  } finally {
    for (const d of tempRoots) rmSync(d, { recursive: true, force: true });
  }

  return { results, settings, program: { name: "vault", sha256 } };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const args = parseArgs({
    args: process.argv.slice(2),
    options: {
      settings: { type: "string" },
      details: { type: "boolean" },
    },
  });
  const started = performance.now();
  const { results, settings, program } = await runHandCheck(args.values.settings ?? SETTINGS_PATH);
  const tookMs = Math.round(performance.now() - started);
  const out = handCheckText({
    results,
    skipped: [],
    showAll: args.values.details === true,
    tookMs,
    text: {
      heading: [
        "Local Go binary check (no live WhatsApp). Hand-run check for the Bill, warranty & renewal vault template.",
        "",
        `CRASH TEST   ${settings.name} · Bill vault (W3.5 / T32)`,
        `ON THE TEMPLATE'S OWN PROGRAM   Go ${program.name} · sha256:${program.sha256.slice(0, 16)}`,
      ],
      workDone: ({ situations, checks, tookMs: ms }) => [
        `  Work done: ${situations} situations and ${checks} checks in ${ms} ms against compiled go/bin/vault with real SQLite persistence and restart.`,
      ],
      shopName: settings.name,
      judged: (checks) => [
        `  Each situation was judged from SQLite state and the recorded outbox, never from model prose. ${checks} checks in all.`,
      ],
      notTested: [
        "live WhatsApp Business API delivery",
        "photo OCR/vision accuracy",
        "external object-storage photo file unlinking",
      ],
    },
  });
  console.log(out.text);
  process.exitCode = out.failed === 0 ? 0 : 1;
}
