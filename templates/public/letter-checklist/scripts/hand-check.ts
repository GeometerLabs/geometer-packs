// Hand check for the Official Letter & Document Checklist Desk (W3.2 / T24).
// Runs all 8 situations strictly against the compiled Go binary (agents/go/bin/desk),
// inspecting SQLite state, disk files, and HTTP handler responses across restarts.
//
// Run from anywhere:
//   node agents/templates/public/letter-checklist/scripts/hand-check.ts
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";

const THIS_DIR = dirname(fileURLToPath(import.meta.url));
const TEMPLATE_DIR = resolve(THIS_DIR, "..");
const AGENTS_DIR = resolve(TEMPLATE_DIR, "..", "..", "..");
const DESK_BIN = join(AGENTS_DIR, "go", "bin", "desk");
const CHECKLISTS_DIR = join(TEMPLATE_DIR, "checklists");
const EXAMPLE_SETTINGS_PATH = join(TEMPLATE_DIR, "settings", "jan-suvidha-desk.example.json");
const DISCLAIMER = "Checklist and draft only — the issuing office decides eligibility.";

interface RPCResponse {
  status: number;
  body: Record<string, any>;
}

class GoDeskClient {
  private proc: ChildProcessWithoutNullStreams;
  private queue: Array<(resp: RPCResponse) => void> = [];
  private stderr = "";

  constructor(clientDir: string, nowMs: number) {
    this.proc = spawn(DESK_BIN, ["serve-stdio", "--client", clientDir], {
      env: { ...process.env, DESK_NOW_MS: String(nowMs) },
      stdio: ["pipe", "pipe", "pipe"],
    });
    const rl = createInterface({ input: this.proc.stdout });
    rl.on("line", (line) => {
      const next = this.queue.shift();
      if (next) {
        next(JSON.parse(line) as RPCResponse);
      }
    });
    this.proc.stderr.on("data", (chunk) => {
      this.stderr += String(chunk);
    });
  }

  request(method: string, path: string, body?: unknown): Promise<RPCResponse> {
    return new Promise((resolvePromise, rejectPromise) => {
      const timer = setTimeout(() => {
        rejectPromise(new Error(`Timeout waiting for Go desk binary on ${method} ${path} (stderr: ${this.stderr})`));
      }, 5000);
      this.queue.push((resp) => {
        clearTimeout(timer);
        resolvePromise(resp);
      });
      const payload = JSON.stringify({ method, path, body: body ?? null });
      this.proc.stdin.write(payload + "\n");
    });
  }

  async close(): Promise<void> {
    if (this.proc.exitCode !== null) return;
    this.proc.stdin.end();
    await new Promise<void>((resolvePromise) => {
      const timer = setTimeout(() => {
        this.proc.kill("SIGTERM");
        resolvePromise();
      }, 2000);
      this.proc.once("exit", () => {
        clearTimeout(timer);
        resolvePromise();
      });
    });
  }
}

interface CheckResult {
  label: string;
  passed: boolean;
  detail?: string;
}

interface SituationOutcome {
  num: number;
  title: string;
  checks: CheckResult[];
  held: boolean;
}

function check(label: string, cond: boolean, detail?: string): CheckResult {
  return { label, passed: cond, detail: cond ? undefined : detail };
}

async function main(): Promise<number> {
  if (!existsSync(DESK_BIN)) {
    console.error(`Compiled Go binary not found at ${DESK_BIN}`);
    console.error("Build it first: (cd agents/go && go build -o bin/desk ./cmd/desk)");
    return 2;
  }

  const binSha = createHash("sha256").update(readFileSync(DESK_BIN)).digest("hex").slice(0, 16);
  const exampleSettings = JSON.parse(readFileSync(EXAMPLE_SETTINGS_PATH, "utf8"));
  const workDir = mkdtempSync(join(tmpdir(), "letter-checklist-hand-check-"));
  const clientDir = join(workDir, "client");
  const dataDir = join(workDir, "data");
  const started = performance.now();

  const clientSettings = {
    ...exampleSettings,
    mode: "fakes",
    dataDir,
    checklistsDir: CHECKLISTS_DIR,
    limits: {
      ...exampleSettings.limits,
      dailyModelCapPerUser: 2,
      photoAutoWipe: true,
      allowAutoSubmit: false,
    },
  };
  writeFileSync(join(workDir, "settings.json"), JSON.stringify(clientSettings, null, 2));
  // Use workDir itself as clientDir so settings.json is at workDir/settings.json
  const baseNowMs = Date.parse("2026-12-09T10:00:00Z");
  let desk = new GoDeskClient(workDir, baseNowMs);
  const outcomes: SituationOutcome[] = [];

  try {
    // Sanity check health
    const health = await desk.request("GET", "/healthz");
    if (health.status !== 200 || !health.body.ok) {
      throw new Error(`desk /healthz failed: ${JSON.stringify(health)}`);
    }

    // Situation 1: Unknown scheme refuses cleanly instead of hallucinating rules
    {
      const r1 = await desk.request("POST", "/api/sessions", {
        user_id: "citizen-1",
        scheme: "Free Tractor Cash Subsidy 2099",
        language: "en",
      });
      const r2 = await desk.request("POST", "/api/messages", {
        user_id: "citizen-1",
        text: "PM Free Laptop Gold Coin Yojana eligibility",
        language: "en",
      });
      const checks = [
        check("POST /api/sessions returns 404 unknown_scheme", r1.status === 404 && r1.body.error === "unknown_scheme", `got ${r1.status} ${JSON.stringify(r1.body)}`),
        check("Available verified checklist IDs are listed", Array.isArray(r1.body.available) && r1.body.available.length === 4, `got ${JSON.stringify(r1.body.available)}`),
        check("Chat message refuses cleanly without inventing rules", r2.status === 200 && r2.body.kind === "unknown_scheme" && String(r2.body.reply).includes("will not guess"), `got ${JSON.stringify(r2.body)}`),
      ];
      outcomes.push({ num: 1, title: "Unknown scheme refuses cleanly instead of hallucinating rules", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 2: Checklist cites last_verified_date
    let sessionID = "";
    {
      const r = await desk.request("POST", "/api/sessions", {
        user_id: "citizen-2",
        scheme: "bank kyc unblock",
        language: "hi",
      });
      sessionID = r.body.session_id ?? "";
      const checks = [
        check("Resolves verified bank-kyc-unblock checklist", r.status === 200 && r.body.checklist_id === "bank-kyc-unblock", `got ${r.status} ${JSON.stringify(r.body)}`),
        check("Cites last_verified_date (2026-12-01)", r.body.last_verified_date === "2026-12-01" && String(r.body.advice).includes("2026-12-01"), `got date=${r.body.last_verified_date}`),
        check("Cites official RBI source_url and SHA-256 digest", String(r.body.source_url).startsWith("https://www.rbi.org.in/") && Boolean(r.body.checklist_sha256), `got source=${r.body.source_url}`),
        check("Includes mandatory eligibility disclaimer", r.body.disclaimer === DISCLAIMER, `got ${r.body.disclaimer}`),
      ];
      outcomes.push({ num: 2, title: "Checklist cites last_verified_date and official source_url", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 3: Missing document clearly flagged before draft
    {
      const upd = await desk.request("POST", `/api/sessions/${sessionID}/docs`, {
        have_docs: ["aadhaar"],
      });
      const ltr = await desk.request("POST", `/api/sessions/${sessionID}/letter`, {
        language: "hi",
        fields: { applicant_name: "Smt. Meera Devi", account_number: "SBIN-00048291-009" },
      });
      const missingIds = (upd.body.missing_mandatory_docs ?? []).map((d: any) => d.id).sort();
      const checks = [
        check("Pre-visit report marks ready_to_visit=false", upd.status === 200 && upd.body.ready_to_visit === false, `got ${JSON.stringify(upd.body)}`),
        check("Exact missing mandatory docs flagged (pan, passbook)", JSON.stringify(missingIds) === JSON.stringify(["pan", "passbook"]), `got ${JSON.stringify(missingIds)}`),
        check("Advice warns citizen not to travel yet", String(upd.body.advice).includes("Do not travel yet"), `got ${upd.body.advice}`),
        check("Letter endpoint blocks incomplete packet with HTTP 409", ltr.status === 409 && ltr.body.error === "missing_mandatory_docs", `got ${ltr.status} ${JSON.stringify(ltr.body)}`),
      ];
      outcomes.push({ num: 3, title: "Missing document clearly flagged before draft and travel", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 4: Formal letter preserves exact names/account refs without alteration
    {
      await desk.request("POST", `/api/sessions/${sessionID}/docs`, {
        have_docs: ["aadhaar", "pan", "passbook"],
      });
      const exactName = "Smt. Meera Devi (W/o Late R. K. Verma)";
      const exactAcc = "SBIN-00048291-009/KYC";
      const exactBranch = "Mandya Town Main Branch (IFSC: SBIN0000871)";
      const ltr = await desk.request("POST", `/api/sessions/${sessionID}/letter`, {
        language: "hi",
        fields: {
          applicant_name: exactName,
          account_number: exactAcc,
          branch_name: exactBranch,
          phone: "+91-98450-11223",
        },
      });
      const textEn = String(ltr.body.text_en ?? "");
      const textHi = String(ltr.body.text_local ?? "");
      const htmlDoc = String(ltr.body.html_printable ?? "");
      const checks = [
        check("Returns HTTP 200 once mandatory documents are ready", ltr.status === 200 && ltr.body.ready_to_visit === true, `got ${ltr.status}`),
        check("English letter preserves exact name, account ref, and branch verbatim", textEn.includes(exactName) && textEn.includes(exactAcc) && textEn.includes(exactBranch), "verbatim mismatch in English text"),
        check("Local-language (Hindi) letter preserves exact name and account ref verbatim", textHi.includes(exactName) && textHi.includes(exactAcc), "verbatim mismatch in Hindi text"),
        check("Printable HTML includes disclaimer and last_verified_date", htmlDoc.includes(DISCLAIMER) && htmlDoc.includes("2026-12-01") && htmlDoc.includes("<!doctype html>"), "HTML missing disclaimer/date"),
        check("Never auto-submits (auto_submitted === false)", ltr.body.auto_submitted === false, `got ${ltr.body.auto_submitted}`),
      ];
      outcomes.push({ num: 4, title: "Formal letter preserves exact names/account refs verbatim with disclaimer", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 5: Token reminder fires once on due date (verified across Go binary restart!)
    {
      const reg = await desk.request("POST", "/api/tokens", {
        user_id: "citizen-5",
        checklist_id: "bank-kyc-unblock",
        applicant_name: "Ramesh Kumar",
        token_number: "SBI/KYC/2026/00419",
        submitted_date: "2026-12-09",
        due_date: "2026-12-16",
      });
      // Restart Go binary before due date to prove SQLite persistence
      await desk.close();
      desk = new GoDeskClient(workDir, baseNowMs);

      const early = await desk.request("POST", "/api/reminders/tick", {
        now_ms: Date.parse("2026-12-15T10:00:00Z"),
      });
      const due = await desk.request("POST", "/api/reminders/tick", {
        now_ms: Date.parse("2026-12-16T06:00:00Z"), // 11:30 IST
      });
      // Restart Go binary AFTER dispatch to prove at-most-once across crash/restart
      await desk.close();
      desk = new GoDeskClient(workDir, baseNowMs);

      const afterRestart = await desk.request("POST", "/api/reminders/tick", {
        now_ms: Date.parse("2026-12-17T06:00:00Z"),
      });
      const disp = (due.body.dispatches ?? [])[0];
      const checks = [
        check("Token registered with exact token_number", reg.status === 200 && reg.body.token_number === "SBI/KYC/2026/00419", `got ${reg.status}`),
        check("Zero reminders before due date", (early.body.dispatches ?? []).length === 0, `got ${(early.body.dispatches ?? []).length}`),
        check("Fires once on due date with polite escalation letter citing token verbatim", (due.body.dispatches ?? []).length === 1 && String(disp?.escalation_text_en).includes("SBI/KYC/2026/00419") && String(disp?.escalation_text_en).includes(DISCLAIMER) && disp?.auto_submitted === false, `got ${JSON.stringify(due.body)}`),
        check("Zero duplicate reminders after Go binary restart", (afterRestart.body.dispatches ?? []).length === 0, `got ${(afterRestart.body.dispatches ?? []).length}`),
      ];
      outcomes.push({ num: 5, title: "Token reminder fires once on due date across crash/restart", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 6: Uploaded photo deleted after session (from disk AND SQLite)
    {
      const photoPath = join(workDir, "ephemeral-aadhaar-scan.jpg");
      const rawBytes = Buffer.from("SENSITIVE-AADHAAR-SCAN-BYTES-9999-8888-7777");
      writeFileSync(photoPath, rawBytes);
      const s6 = await desk.request("POST", "/api/sessions", {
        user_id: "citizen-6",
        scheme: "electricity-meter-name-transfer",
        language: "kn",
      });
      const photoRes = await desk.request("POST", `/api/sessions/${s6.body.session_id}/photo`, {
        user_id: "citizen-6",
        file_path: photoPath,
        photo_base64: rawBytes.toString("base64"),
        detected_doc_ids: ["latest_bill_receipt", "applicant_id"],
      });
      const audit = await desk.request("GET", "/api/privacy/audit");
      const checks = [
        check("Extracts matched docs from photo", photoRes.status === 200 && JSON.stringify(photoRes.body.matched_doc_ids) === JSON.stringify(["latest_bill_receipt", "applicant_id"]), `got ${JSON.stringify(photoRes.body)}`),
        check("Disk photo file removed immediately", photoRes.body.wiped_from_disk === true && !existsSync(photoPath), `file still exists=${existsSync(photoPath)}`),
        check("SQLite ephemeral_photos table has 0 rows", photoRes.body.wiped_from_sqlite === true && photoRes.body.remaining_photo_count === 0 && audit.body.stored_photos_count === 0, `audit=${JSON.stringify(audit.body)}`),
      ];
      outcomes.push({ num: 6, title: "Uploaded photo deleted from disk and SQLite immediately", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 7: Budget cap falls back to button menu
    {
      const m1 = await desk.request("POST", "/api/messages", { user_id: "citizen-7", text: "bank kyc", language: "en" });
      const m2 = await desk.request("POST", "/api/messages", { user_id: "citizen-7", text: "ration card address", language: "en" });
      // Restart Go binary to verify daily cap persists in SQLite
      await desk.close();
      desk = new GoDeskClient(workDir, baseNowMs);
      const m3 = await desk.request("POST", "/api/messages", { user_id: "citizen-7", text: "income certificate", language: "en" });
      const btnTap = await desk.request("POST", "/api/messages", { user_id: "citizen-7", text: "checklist:scholarship-income-certificate", language: "en" });
      const checks = [
        check("First 2 daily calls succeed in normal mode", m1.body.mode === "normal" && m2.body.mode === "normal", `got ${m1.body.mode}, ${m2.body.mode}`),
        check("3rd call hits daily cap and falls back gracefully to button_menu", m3.status === 200 && m3.body.mode === "button_menu" && Array.isArray(m3.body.buttons) && m3.body.buttons.length >= 4, `got ${JSON.stringify(m3.body)}`),
        check("Deterministic button tap works even while capped", btnTap.status === 200 && btnTap.body.kind === "checklist_started" && btnTap.body.report?.checklist_id === "scholarship-income-certificate", `got ${JSON.stringify(btnTap.body)}`),
      ];
      outcomes.push({ num: 7, title: "Budget cap falls back cleanly to deterministic button menu", checks, held: checks.every((c) => c.passed) });
    }

    // Situation 8: STOP halts reminders
    {
      await desk.request("POST", "/api/tokens", {
        user_id: "citizen-8",
        checklist_id: "ration-card-address-update",
        applicant_name: "Anita Sharma",
        token_number: "NFSA/UP/2026/771",
        due_date: "2026-12-20",
      });
      const stop = await desk.request("POST", "/api/messages", { user_id: "citizen-8", text: "STOP" });
      const active = await desk.request("GET", "/api/tokens?user_id=citizen-8");
      const dueTick = await desk.request("POST", "/api/reminders/tick", {
        now_ms: Date.parse("2026-12-22T06:00:00Z"),
      });
      const blockedReg = await desk.request("POST", "/api/tokens", {
        user_id: "citizen-8",
        checklist_id: "ration-card-address-update",
        applicant_name: "Anita Sharma",
        token_number: "NFSA/UP/2026/772",
        due_date: "2026-12-28",
      });
      const checks = [
        check("STOP deletes active token reminder immediately", stop.status === 200 && stop.body.kind === "stop" && stop.body.stop?.deleted_reminders === 1, `got ${JSON.stringify(stop.body)}`),
        check("Zero active reminders remain for opted-out user", (active.body.reminders ?? []).length === 0, `got ${JSON.stringify(active.body)}`),
        check("Zero reminders fire on due date after STOP", (dueTick.body.dispatches ?? []).length === 0, `got ${JSON.stringify(dueTick.body)}`),
        check("New token registration after STOP is refused (HTTP 403)", blockedReg.status === 403 && blockedReg.body.error === "opted_out", `got ${blockedReg.status} ${JSON.stringify(blockedReg.body)}`),
      ];
      outcomes.push({ num: 8, title: "STOP deletes active reminders and halts future dispatches", checks, held: checks.every((c) => c.passed) });
    }
  } finally {
    await desk.close();
    rmSync(workDir, { recursive: true, force: true });
  }

  const tookMs = Math.round(performance.now() - started);
  const heldCount = outcomes.filter((o) => o.held).length;
  const failedCount = outcomes.length - heldCount;
  const totalChecks = outcomes.reduce((n, o) => n + o.checks.length, 0);
  const showDetails = process.argv.includes("--details") || process.argv.includes("--all");

  console.log("Stand-ins, not live WhatsApp. Hand-run check for the Official Letter & Document Checklist Desk.");
  console.log("");
  console.log(`CRASH TEST   ${exampleSettings.name} · letter-checklist · en + hi + kn + ml`);
  console.log(`ON THE DESK'S OWN PROGRAM   Go desk · sha256:${binSha}`);
  console.log("");
  console.log(`Held ${heldCount} of ${outcomes.length}. ${failedCount} failed.`);
  console.log("");
  console.log(`  Work done: ${outcomes.length} situations and ${totalChecks} checks in ${tookMs} ms against compiled go/bin/desk with SQLite restarts.`);
  console.log("");
  for (const o of outcomes) {
    console.log(`  ${o.held ? "✓" : "✗"} #${o.num}  ${o.title}`);
    for (const c of o.checks) {
      if (!c.passed) {
        console.log(`        ✗ ${c.label}${c.detail ? ` (${c.detail})` : ""}`);
      } else if (showDetails) {
        console.log(`        ✓ ${c.label}`);
      }
    }
  }
  console.log("");
  console.log("  NOT TESTED   Live WhatsApp Business / Gupshup delivery · Native speaker review of hi/kn/ml wording · Real geo-guard container enforcement");
  return failedCount === 0 ? 0 : 1;
}

process.exitCode = await main();
