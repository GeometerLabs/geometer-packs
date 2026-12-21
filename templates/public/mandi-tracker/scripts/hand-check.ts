// Hand check for Mandi net-price & season cost tracker (W3.6 / T22).
// Runs all 7 situations strictly against the compiled Go binary (agents/go/bin/mandi)
// with real SQLite persistence, dated CSV feeds, and process restart verification.
// Run: node agents/templates/public/mandi-tracker/scripts/hand-check.ts [--details]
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
const GO_BIN = resolve(TEMPLATE_DIR, "../../../go/bin/mandi");
const SETTINGS_PATH = resolve(TEMPLATE_DIR, "settings/indore-fpo.example.json");
const FRESH_CSV_PATH = resolve(TEMPLATE_DIR, "fixtures/mandi-rates-fresh.csv");
const STALE_CSV_PATH = resolve(TEMPLATE_DIR, "fixtures/mandi-rates-stale.csv");
const EXPENSES_FIXTURE_PATH = resolve(TEMPLATE_DIR, "fixtures/sample-expenses.json");
const CHECK_NOW = "2026-12-09T12:00:00Z";

interface RpcResponse {
  status: number;
  body: any;
}

class MandiProcess {
  private proc: ReturnType<typeof spawn>;
  private rl: ReturnType<typeof createInterface>;
  private waiters: Array<(line: string) => void> = [];
  private buffered: string[] = [];

  constructor(binPath: string, dataDir: string, settingsPath: string, ratesPath?: string) {
    const args = ["--stdio", "--data", dataDir, "--settings", settingsPath];
    if (ratesPath) args.push("--rates", ratesPath);
    this.proc = spawn(binPath, args, { stdio: ["pipe", "pipe", "pipe"] });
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
      const onExit = (code: number | null) => rejectLine(new Error(`mandi exited early (code=${code})`));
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
    throw new Error(`Compiled Go binary not found at ${GO_BIN}. Build it first: (cd agents/go && go build -o bin/mandi ./cmd/mandi)`);
  }
  const sha256 = createHash("sha256").update(readFileSync(GO_BIN)).digest("hex");
  const settings = JSON.parse(readFileSync(settingsPath, "utf8")) as { name: string };
  const fx = JSON.parse(readFileSync(EXPENSES_FIXTURE_PATH, "utf8"));
  const results: SituationResult[] = [];
  const tempRoots: string[] = [];

  const freshDir = () => {
    const d = mkdtempSync(join(tmpdir(), "geometer-mandi-hc-"));
    tempRoots.push(d);
    return d;
  };

  try {
    // Situation 1: Season expenses sum accurately to cost/acre and exact break-even per quintal
    {
      const dir = freshDir();
      let proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const farmer = fx.farmers.ramesh;
      const createRes = await proc.call("POST", "/api/seasons", { farmer_id: farmer, ...fx.season });
      const seasonId = createRes.body.season.season_id;
      for (const text of fx.expenses) {
        const expRes = await proc.call("POST", "/whatsapp/inbound", {
          farmer_id: farmer,
          season_id: seasonId,
          text,
          date: "2026-07-15",
        });
        if (expRes.status !== 200) throw new Error(`Expense log failed: ${JSON.stringify(expRes)}`);
      }
      await proc.close();

      // Restart process to prove SQLite persistence before entering yield
      proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const yieldRes = await proc.call("POST", `/api/seasons/${seasonId}/yield`, {
        farmer_id: farmer,
        yield_quintals: fx.season.yield_quintals,
      });
      await proc.close();

      const summary = yieldRes.body.summary;
      results.push(makeResult(
        "season-expenses-break-even", 1,
        "Season input expenses sum accurately to exact break-even per quintal",
        "Log 6 WhatsApp expenses ('DAP 2400', 'Tractor 3 hrs 1800', ...), restart binary, enter harvest yield",
        [
          check("total cost equals ₹18,000 exactly", summary.total_cost_inr === fx.expected.total_cost_inr),
          check("cost per acre equals ₹4,500 exactly", summary.cost_per_acre_inr === fx.expected.cost_per_acre_inr),
          check("exact break-even per quintal equals ₹4,500", summary.has_yield === true && summary.break_even_per_quintal_inr === fx.expected.break_even_per_quintal_inr),
        ],
      ));
    }

    // Situation 2: Net-price comparison deducts freight, hamali, and commission % deterministically
    {
      const dir = freshDir();
      const proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const cmpRes = await proc.call("POST", "/api/compare", {
        crop: "Soybean",
        mandi_name: "Indore APMC",
        quantity_quintals: 10,
        local_trader_offer_inr: 4400,
        now: CHECK_NOW,
      });
      await proc.close();

      const cmp = cmpRes.body.comparison;
      results.push(makeResult(
        "net-price-deductions", 2,
        "Net-price comparison deducts freight, hamali, and commission % deterministically",
        "Compare Indore APMC modal ₹4,800 minus ₹120 freight, ₹40 hamali, 2% (₹96) commission vs ₹4,400 trader",
        [
          check("2% commission on ₹4,800 is ₹96", cmpRes.status === 200 && cmp.commission_per_quintal_inr === 96),
          check("total deductions equal ₹256/quintal", cmp.total_deductions_inr === 256),
          check("mandi net in hand equals ₹4,544/quintal (₹45,440 for 10 qtl)", cmp.mandi_net_per_quintal_inr === 4544 && cmp.mandi_net_total_inr === 45440),
          check("mandi vs local trader difference is +₹144/quintal", cmp.better_option === "mandi" && cmp.mandi_vs_trader_per_quintal === 144),
        ],
      ));
    }

    // Situation 3: Stale mandi feed (>48h) or missing feed is refused instead of guessing
    {
      const dir = freshDir();
      const procStale = new MandiProcess(GO_BIN, dir, settingsPath, STALE_CSV_PATH);
      const staleRes = await procStale.call("POST", "/api/compare", {
        crop: "Soybean",
        mandi_name: "Indore APMC",
        now: CHECK_NOW,
      });
      await procStale.call("POST", "/api/rates/load", { format: "clear" });
      const missingRes = await procStale.call("POST", "/api/compare", {
        crop: "Soybean",
        mandi_name: "Indore APMC",
        now: CHECK_NOW,
      });
      await procStale.close();

      results.push(makeResult(
        "stale-and-missing-feed-refused", 3,
        "Stale (>48h) or missing mandi feed is refused instead of guessing",
        "Query stale CSV (102h old) and empty feed; both must return HTTP 422 without quoting",
        [
          check("stale (>48h) feed refused with HTTP 422 code=feed_stale", staleRes.status === 422 && staleRes.body.code === "feed_stale"),
          check("missing feed refused with HTTP 422 code=feed_missing", missingRes.status === 422 && missingRes.body.code === "feed_missing"),
        ],
      ));
    }

    // Situation 4: Source, mandi_name, crop/grade, unit, quote_date, and disclaimer ALWAYS shown
    {
      const dir = freshDir();
      const proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const cmpRes = await proc.call("POST", "/api/compare", {
        crop: "Wheat",
        mandi_name: "Sehore",
        now: CHECK_NOW,
      });
      await proc.close();

      const cmp = cmpRes.body.comparison;
      results.push(makeResult(
        "mandatory-attribution-and-disclaimer", 4,
        "Source, mandi name, crop/grade, unit, quote date, and disclaimer always shown",
        "Inspect comparison payload and summary_text for Sehore Wheat (e-NAM)",
        [
          check("source, mandi_name, crop, grade, unit, quote_date all populated",
            cmp.source === "e-NAM" && cmp.mandi_name === "Sehore Mandi" && cmp.crop === "Wheat" &&
            cmp.grade === "Sharbati" && cmp.unit === "quintal" && Boolean(cmp.quote_date)),
          check("explicit disclaimer present in field and summary text",
            cmp.disclaimer.toLowerCase().includes("past mandi modal rate is not a guaranteed sale price") &&
            cmp.summary_text.toLowerCase().includes("past mandi modal rate is not a guaranteed sale price")),
        ],
      ));
    }

    // Situation 5: Local trader offer below break-even clearly highlighted
    {
      const dir = freshDir();
      const proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const farmer = fx.farmers.ramesh;
      const createRes = await proc.call("POST", "/api/seasons", { farmer_id: farmer, ...fx.season });
      const seasonId = createRes.body.season.season_id;
      for (const text of fx.expenses) {
        await proc.call("POST", "/whatsapp/inbound", { farmer_id: farmer, season_id: seasonId, text, date: "2026-07-15" });
      }
      await proc.call("POST", `/api/seasons/${seasonId}/yield`, { farmer_id: farmer, yield_quintals: fx.season.yield_quintals });

      const cmpRes = await proc.call("POST", "/api/compare", {
        farmer_id: farmer,
        season_id: seasonId,
        local_trader_offer_inr: 4200,
        now: CHECK_NOW,
      });
      await proc.close();

      const cmp = cmpRes.body.comparison;
      results.push(makeResult(
        "trader-below-break-even-highlighted", 5,
        "Local trader offer below break-even cost is clearly highlighted",
        "Compare ₹4,200 local trader offer against ₹4,500 recorded break-even cost",
        [
          check("trader_below_break_even flagged true with -₹300 margin", cmp.trader_below_break_even === true && cmp.trader_margin_per_quintal === -300),
          check("explicit BELOW BREAK-EVEN warning printed in warnings & summary",
            cmp.warnings.some((w: string) => w.includes("BELOW BREAK-EVEN")) && cmp.summary_text.includes("BELOW BREAK-EVEN")),
        ],
      ));
    }

    // Situation 6: Private per-farmer cost ledger isolation
    {
      const dir = freshDir();
      const proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const farmerA = fx.farmers.ramesh;
      const farmerB = fx.farmers.kavita;
      const createA = await proc.call("POST", "/api/seasons", { farmer_id: farmerA, ...fx.season });
      const seasonA = createA.body.season.season_id;
      await proc.call("POST", "/whatsapp/inbound", { farmer_id: farmerA, season_id: seasonA, text: "DAP 2400", date: "2026-07-15" });

      const readByB = await proc.call("GET", `/api/seasons/${seasonA}/summary?farmer_id=${encodeURIComponent(farmerB)}`);
      const writeByB = await proc.call("POST", "/whatsapp/inbound", { farmer_id: farmerB, season_id: seasonA, text: "Labour 500", date: "2026-07-16" });
      const listB = await proc.call("GET", `/api/seasons?farmer_id=${encodeURIComponent(farmerB)}`);
      await proc.close();

      results.push(makeResult(
        "per-farmer-ledger-isolation", 6,
        "Private season cost ledger is strictly isolated per farmer",
        "Farmer B attempts to read and write Farmer A's season; both must return HTTP 403",
        [
          check("cross-farmer summary read refused with HTTP 403", readByB.status === 403),
          check("cross-farmer expense write refused with HTTP 403", writeByB.status === 403),
          check("Farmer B sees 0 of Farmer A's seasons", listB.status === 200 && listB.body.seasons.length === 0),
        ],
      ));
    }

    // Situation 7: STOP ends daily mandi rate alerts and persists across restart
    {
      const dir = freshDir();
      let proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const farmer = fx.farmers.ramesh;
      const alertBefore = await proc.call("POST", "/api/alerts/daily", {
        farmer_id: farmer,
        crop: "Soybean",
        mandi_name: "Indore APMC",
        now: CHECK_NOW,
      });
      const stopRes = await proc.call("POST", "/whatsapp/inbound", { farmer_id: farmer, text: "STOP" });
      await proc.close();

      // Restart process to prove STOP persists in SQLite
      proc = new MandiProcess(GO_BIN, dir, settingsPath, FRESH_CSV_PATH);
      const alertAfter = await proc.call("POST", "/api/alerts/daily", {
        farmer_id: farmer,
        crop: "Soybean",
        mandi_name: "Indore APMC",
        now: CHECK_NOW,
      });
      const listAlerts = await proc.call("GET", `/api/alerts?farmer_id=${encodeURIComponent(farmer)}`);
      await proc.close();

      results.push(makeResult(
        "stop-halts-daily-alerts", 7,
        "STOP halts daily mandi rate alerts permanently across restart",
        "Send 1 daily alert, send STOP, restart binary, attempt second alert",
        [
          check("alert before STOP succeeds with disclaimer", alertBefore.status === 200 && alertBefore.body.sent === true && alertBefore.body.alert.body.includes("Past mandi modal rate")),
          check("STOP acknowledged", stopRes.status === 200 && stopRes.body.action === "stopped"),
          check("alert after STOP + restart blocked with HTTP 409 code=stopped", alertAfter.status === 409 && alertAfter.body.code === "stopped"),
          check("total recorded alerts remains 1", listAlerts.body.alerts.length === 1),
        ],
      ));
    }
  } finally {
    for (const d of tempRoots) rmSync(d, { recursive: true, force: true });
  }

  return { results, settings, program: { name: "mandi", sha256 } };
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
        "Local Go binary check (dated CSV fixtures, no live Agmarknet/WhatsApp). Hand-run check for the Mandi tracker template.",
        "",
        `CRASH TEST   ${settings.name} · Mandi tracker (W3.6 / T22)`,
        `ON THE TEMPLATE'S OWN PROGRAM   Go ${program.name} · sha256:${program.sha256.slice(0, 16)}`,
      ],
      workDone: ({ situations, checks, tookMs: ms }) => [
        `  Work done: ${situations} situations and ${checks} checks in ${ms} ms against compiled go/bin/mandi with real SQLite persistence and restart.`,
      ],
      shopName: settings.name,
      judged: (checks) => [
        `  Each situation was judged from SQLite state, deterministic Go arithmetic, and HTTP status codes, never from model prose. ${checks} checks in all.`,
      ],
      notTested: [
        "live Agmarknet/e-NAM API ingestion",
        "live WhatsApp Business API delivery",
        "rural dialect voice-note transcription",
      ],
    },
  });
  console.log(out.text);
  process.exitCode = out.failed === 0 ? 0 : 1;
}
