// W1.3 — Bakery production sheet (inside Orders), verified end-to-end against the compiled Go binary (`go/bin/orders`)
// using `settings/sweet-crumb-bakery.example.json`:
//   1. Unpaid advance orders never leak into confirmed baking totals; they appear only under "Pending advance (do not bake yet)".
//   2. Chronological pickup/delivery schedule lists order ref, customer name, item/qty, and payment state.
//   3. Cancelled orders disappear immediately on the next production sheet read.
//   4. Owner WhatsApp commands ("tomorrow", "kal", "batch", "today", "aaj", "batch YYYY-MM-DD") all return exact sheets.
//   5. Scheduled evening digest (batchSheet.sendAtHour = 20) skips 0-order days and fires at most once per date across restarts.
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { OWNER_LINK_FILE, newOwnerToken, ownerLinkFile } from "../../../../modules/channels/owner-link.ts";
import { OWNER_GRANTS_FILE, SETUP_MS, newSetupToken, setupHash } from "../../../../modules/channels/owner-grants.ts";
import { handleHash, newHandle } from "../../../../modules/channels/handle.ts";
import { TEST_CLOCK_FILE, TEST_SWITCH } from "../../../../modules/runtime/test-clock.ts";
import { zonedToMs } from "../../../../modules/core/time.ts";
import { startRuntimeProcess, callRuntime } from "../../../../modules/test/contract/runtime-process.ts";
import type { RuntimeProcess } from "../../../../modules/test/contract/runtime-process.ts";
import { freePort, hex, sleep } from "../../../../modules/test/contract/net.ts";
import { makeTestClockFile } from "../../../../modules/test/contract/test-clock-file.ts";

const here = dirname(fileURLToPath(import.meta.url));
const REPO = join(here, "..", "..", "..", "..");
const GO_BIN = process.env.ORDERS_GO_BIN ?? join(REPO, "go", "bin", "orders");
const SKIP = !existsSync(GO_BIN) ? `Go orders binary not found at ${GO_BIN} (build with: cd agents/go && go build -o bin/orders ./cmd/orders)` : undefined;
const BAKERY_SETTINGS_PATH = join(here, "..", "settings", "sweet-crumb-bakery.example.json");
const VERSION = (JSON.parse(readFileSync(join(here, "..", "package.json"), "utf8")) as { version: string }).version;

const TZ = "Asia/Kolkata";
const MIN = 60_000;
const OWNER = "+919800000010";

interface BakeryShop {
  root: string;
  dataDir: string;
  start(): Promise<void>;
  stop(): Promise<void>;
  cleanup(): Promise<void>;
  settle(): Promise<void>;
  advance(ms: number): void;
  now(): number;
  log(): string;
  inbound(from: string, text: string): Promise<void>;
  webOrder(o: { lines: { itemId: string; qty: number }[]; date: string; mode: "pickup" | "delivery"; slotId: string; name: string; phone: string; address?: string }): Promise<{ hash: string }>;
  cancelWebOrder(hash: string): Promise<void>;
  markDepositReceived(orderRef: string): Promise<void>;
  record(): { action: string; outcome: string; booking: string | null; conversation: string; refs: Record<string, string> }[];
  whatsappTo(to: string): string[];
}

const activeShops: BakeryShop[] = [];
after(async () => {
  for (const s of activeShops) {
    await s.stop();
    await s.cleanup();
  }
});

async function makeBakeryShop(opts: { atMs: number; tickSeconds?: number; ownerLanguage?: "en" | "hi" | "ml" | "kn" }): Promise<BakeryShop> {
  const root = mkdtempSync(join(tmpdir(), "orders-batch-sheet-"));
  const client = join(root, "client");
  const secrets = join(root, "secrets");
  const dataDir = join(root, "data");
  mkdirSync(client, { recursive: true });
  mkdirSync(secrets, { recursive: true });

  const port = await freePort();
  const internal = hex(24);
  const channel = hex(24);
  const ownerToken = newOwnerToken();
  const setupToken = newSetupToken();

  writeFileSync(join(secrets, "internal_token"), internal);
  writeFileSync(join(secrets, "channel_token"), channel);
  writeFileSync(join(secrets, "record_key"), hex(32));

  const settings = JSON.parse(readFileSync(BAKERY_SETTINGS_PATH, "utf8")) as Record<string, any>;
  if (opts.ownerLanguage) settings.owner.language = opts.ownerLanguage;
  writeFileSync(join(client, "settings.json"), JSON.stringify(settings));
  writeFileSync(join(client, "runtime.json"), JSON.stringify({
    mode: "fakes",
    host: "127.0.0.1",
    port,
    dataDir,
    tickSeconds: opts.tickSeconds ?? 3600,
  }));
  writeFileSync(join(client, OWNER_LINK_FILE), JSON.stringify(ownerLinkFile(ownerToken, new Date())));
  writeFileSync(join(client, "pages.json"), JSON.stringify({ schema: 1, base: "https://pages.example/bakery", ownerBase: "https://pages.example/owner", slug: "bakery", url: "https://pages.example/bakery" }));
  const now0 = Date.now();
  writeFileSync(join(client, OWNER_GRANTS_FILE), JSON.stringify({ schema: 1, setup: { sha256: setupHash(setupToken), createdAt: new Date(now0).toISOString(), expiresAt: new Date(now0 + SETUP_MS).toISOString() } }));
  writeFileSync(join(client, "pathway.lock"), `orders@${VERSION}\n`);

  const clock = makeTestClockFile(join(root, "clock"));
  clock.advance(opts.atMs - Date.now());

  const url = `http://127.0.0.1:${port}`;
  const printed = { text: "" };
  let proc: RuntimeProcess | undefined;
  let seq = 0;
  const uid = (p: string) => `${p}-${++seq}`;

  const call = (path: string, body?: unknown, isChannel = false, withOwner = false) =>
    callRuntime(url, path, {
      token: isChannel ? channel : internal,
      ...(withOwner ? { owner: ownerToken } : {}),
      ...(body !== undefined ? { body } : {}),
    });

  const shop: BakeryShop = {
    root,
    dataDir,
    async start() {
      await proc?.stop();
      proc = undefined;
      const env = {
        ...process.env,
        INTERNAL_TOKEN_FILE: join(secrets, "internal_token"),
        CHANNEL_TOKEN_FILE: join(secrets, "channel_token"),
        RECORD_KEY_FILE: join(secrets, "record_key"),
        [TEST_SWITCH]: "1",
        [TEST_CLOCK_FILE]: clock.file,
      };
      proc = await startRuntimeProcess(GO_BIN, ["--client", client], env, url, `bakery orders in ${root}`, printed);
    },
    async stop() {
      await proc?.stop();
      proc = undefined;
    },
    async cleanup() {
      rmSync(root, { recursive: true, force: true });
    },
    async settle() {
      for (let i = 0; i < 400; i++) {
        const s = await call("/status");
        if (s.status === 200 && s.body.tasks.pending === 0) return;
        await sleep(25);
      }
      throw new Error(`queue did not drain:\n${printed.text}`);
    },
    advance(ms: number) {
      clock.advance(ms);
    },
    now: () => clock.now(),
    log: () => printed.text,
    async inbound(from: string, text: string) {
      const a = await call("/internal/events", { events: [{ kind: "message", message: { id: uid("msg"), from, text, timestamp: clock.now() } }] });
      assert.equal(a.status, 200, `inbound failed: ${JSON.stringify(a.body)}`);
      await shop.settle();
    },
    async webOrder(o) {
      const hash = handleHash(newHandle());
      const a = await call("/internal/channel/events", {
        events: [{
          kind: "channel_request",
          id: uid("req"),
          channel: "web",
          op: "order",
          handle: hash,
          lines: o.lines,
          date: o.date,
          mode: o.mode,
          slotId: o.slotId,
          ...(o.address ? { address: o.address } : {}),
          name: o.name,
          phone: o.phone,
          language: "en",
        }],
      }, true);
      assert.equal(a.status, 200, `webOrder failed: ${JSON.stringify(a.body)}`);
      await shop.settle();
      return { hash };
    },
    async cancelWebOrder(hash: string) {
      const a = await call("/internal/channel/events", {
        events: [{ kind: "channel_request", id: uid("can"), channel: "web", op: "cancel", handle: hash }],
      }, true);
      assert.equal(a.status, 200, `cancelWebOrder failed: ${JSON.stringify(a.body)}`);
      await shop.settle();
    },
    async markDepositReceived(orderRef: string) {
      const view = await call("/internal/channel/owner", undefined, true, true);
      assert.equal(view.status, 200);
      const items = view.body.items as { kind: string; case: string; digest: string }[];
      const item = items.find((i) => i.kind === "deposit" && i.case === orderRef);
      assert.ok(item, `deposit item for ${orderRef} not found in ${JSON.stringify(items)}`);
      const a = await call("/internal/channel/events", {
        events: [{ kind: "owner_action", id: uid("act"), action: "received", case: item.case, digest: item.digest }],
      }, true, true);
      assert.equal(a.status, 200);
      await shop.settle();
    },
    record() {
      const db = new DatabaseSync(join(dataDir, "agent.db"), { readOnly: true });
      try {
        const rows = db.prepare("SELECT action, outcome, booking, conversation, entry FROM record ORDER BY seq").all() as {
          action: string; outcome: string; booking: string | null; conversation: string; entry: string;
        }[];
        return rows.map((r) => ({
          action: r.action,
          outcome: r.outcome,
          booking: r.booking,
          conversation: r.conversation,
          refs: (JSON.parse(r.entry) as { refs?: Record<string, string> }).refs ?? {},
        }));
      } finally {
        db.close();
      }
    },
    whatsappTo(to: string) {
      const marker = `[stand-in WhatsApp] to ${to}: `;
      const out: string[] = [];
      const lines = printed.text.split("\n");
      let cur: string[] | null = null;
      for (const line of lines) {
        if (line.includes("[stand-in WhatsApp] to ")) {
          if (cur !== null) out.push(cur.join("\n"));
          const idx = line.indexOf(marker);
          cur = idx >= 0 ? [line.slice(idx + marker.length)] : null;
        } else if (cur !== null) {
          // Stop accumulating when runtime prints a timestamp/log prefix or blank boundary before another log line
          if (/^\d{4}-\d{2}-\d{2}T|\[\w+/.test(line) && !line.startsWith("•") && !line.startsWith(" ")) {
            out.push(cur.join("\n"));
            cur = null;
          } else {
            cur.push(line);
          }
        }
      }
      if (cur !== null) out.push(cur.join("\n"));
      return out;
    },
  };

  activeShops.push(shop);
  await shop.start();
  return shop;
}

describe("W1.3 Bakery production sheet (end-to-end on Go orders binary)", () => {
  test("confirmed vs pending separation, chronological order, owner commands, and immediate removal on cancel", { skip: SKIP }, async () => {
    // Wed 9 Dec 2026 14:00 IST (cutoff for 10 Dec is 19:30 on 9 Dec)
    const startMs = zonedToMs({ year: 2026, month: 12, day: 9 }, { hour: 14, minute: 0 }, TZ);
    const s = await makeBakeryShop({ atMs: startMs });

    // 1. Place 3 orders for tomorrow (2026-12-10): evening confirmed, morning confirmed, morning UNPAID pending.
    await s.webOrder({
      lines: [{ itemId: "eggless-butterscotch-half", qty: 2 }],
      date: "2026-12-10",
      mode: "pickup",
      slotId: "evening",
      name: "Rohan",
      phone: "+919800000201",
    });
    const ananya = await s.webOrder({
      lines: [{ itemId: "chocolate-truffle-1kg", qty: 2 }],
      date: "2026-12-10",
      mode: "pickup",
      slotId: "morning",
      name: "Ananya",
      phone: "+919800000202",
    });
    await s.webOrder({
      lines: [{ itemId: "chocolate-truffle-1kg", qty: 1 }],
      date: "2026-12-10",
      mode: "pickup",
      slotId: "morning",
      name: "Vikram",
      phone: "+919800000203",
    });

    // Confirm o-1 (Rohan) and o-2 (Ananya); leave o-3 (Vikram) unpaid!
    await s.markDepositReceived("o-1");
    await s.markDepositReceived("o-2");

    // 2. Owner texts "tomorrow" -> receives production sheet.
    await s.inbound(OWNER, "tomorrow");
    const ownerMsgs1 = s.whatsappTo(OWNER);
    const sheet1 = ownerMsgs1.at(-1) ?? "";
    assert.ok(sheet1.includes("Production Sheet"), `expected Production Sheet header, got:\n${sheet1}`);
    assert.ok(sheet1.includes("Chocolate Truffle 1kg × 2"), `unpaid Vikram must NOT leak into confirmed total (want × 2), got:\n${sheet1}`);
    assert.ok(!sheet1.includes("Chocolate Truffle 1kg × 3"), `unpaid order leaked into confirmed totals:\n${sheet1}`);
    assert.ok(sheet1.includes("Eggless Butterscotch 0.5kg × 2"), `missing Rohan's confirmed total:\n${sheet1}`);
    assert.ok(sheet1.includes("Pending advance (do not bake yet)"), `missing separated pending section:\n${sheet1}`);
    assert.ok(sheet1.includes("Vikram"), `missing pending customer Vikram:\n${sheet1}`);

    // Chronological schedule: Ananya (10:00–12:00) MUST appear before Rohan (16:00–18:00).
    const idxAnanya = sheet1.indexOf("Ananya");
    const idxRohan = sheet1.indexOf("Rohan");
    assert.ok(idxAnanya > 0 && idxRohan > idxAnanya, `expected Ananya (morning) before Rohan (evening):\n${sheet1}`);
    assert.ok(sheet1.includes("Advance paid ₹1,200 · Balance ₹1,200"), `expected payment state on sheet:\n${sheet1}`);

    // 3. Test "kal", "today", "aaj", and "batch 2026-12-10" commands.
    await s.inbound(OWNER, "kal");
    assert.ok((s.whatsappTo(OWNER).at(-1) ?? "").includes("Chocolate Truffle 1kg × 2"));

    await s.inbound(OWNER, "today");
    assert.ok((s.whatsappTo(OWNER).at(-1) ?? "").includes("No confirmed or pending orders"));

    await s.inbound(OWNER, "aaj");
    assert.ok((s.whatsappTo(OWNER).at(-1) ?? "").includes("No confirmed or pending orders"));

    await s.inbound(OWNER, "batch 2026-12-10");
    assert.ok((s.whatsappTo(OWNER).at(-1) ?? "").includes("2026-12-10"));

    // 4. Ananya cancels -> next "batch" immediately removes her order from confirmed totals & schedule.
    await s.cancelWebOrder(ananya.hash);
    await s.inbound(OWNER, "batch");
    const sheetAfterCancel = s.whatsappTo(OWNER).at(-1) ?? "";
    assert.ok(!sheetAfterCancel.includes("Ananya"), `cancelled order Ananya leaked into sheet:\n${sheetAfterCancel}`);
    assert.ok(!sheetAfterCancel.includes("Chocolate Truffle 1kg × 2"), `cancelled order qty leaked into totals:\n${sheetAfterCancel}`);
    assert.ok(sheetAfterCancel.includes("Eggless Butterscotch 0.5kg × 2"), `Rohan must remain:\n${sheetAfterCancel}`);
    assert.ok(sheetAfterCancel.includes("Vikram"), `pending Vikram must remain:\n${sheetAfterCancel}`);

    // Verify audit record logged every batch_sheet command cleanly.
    const batchRecs = s.record().filter((r) => r.action === "batch_sheet" && r.outcome === "confirmed");
    assert.equal(batchRecs.length, 6, "expected 6 batch_sheet record entries for 6 owner commands");
  });

  test("scheduled evening digest skips 0-order days and fires at most once per date across restart", { skip: SKIP }, async () => {
    // Start at Wed 9 Dec 2026 20:05 IST (past sendAtHour=20) with tickSeconds=1 and 0 orders.
    const eveningMs = zonedToMs({ year: 2026, month: 12, day: 9 }, { hour: 20, minute: 5 }, TZ);
    const s = await makeBakeryShop({ atMs: eveningMs, tickSeconds: 1 });

    // Wait for a beat: 0 orders for tomorrow -> MUST skip digest.
    await sleep(2200);
    const zeroDigests = s.record().filter((r) => r.action === "batch_sheet_digest");
    assert.equal(zeroDigests.length, 0, "evening digest must skip when there are 0 orders for tomorrow");

    // Now test with a confirmed order placed BEFORE cutoff, then advance clock past 20:00.
    const afternoonMs = zonedToMs({ year: 2026, month: 12, day: 9 }, { hour: 15, minute: 0 }, TZ);
    const s2 = await makeBakeryShop({ atMs: afternoonMs, tickSeconds: 1 });

    await s2.webOrder({
      lines: [{ itemId: "sourdough-loaf", qty: 3 }],
      date: "2026-12-10",
      mode: "pickup",
      slotId: "morning",
      name: "Meera",
      phone: "+919800000209",
    });
    await s2.markDepositReceived("o-1");

    // Before 20:00 (at 15:00): tick must NOT send digest.
    await sleep(2200);
    assert.equal(s2.record().filter((r) => r.action === "batch_sheet_digest").length, 0, "must not fire before sendAtHour");

    // Advance clock to 20:05 -> digest fires ONCE.
    s2.advance(5 * 60 * MIN + 5 * MIN);
    await sleep(2400);
    const afterFirst = s2.record().filter((r) => r.action === "batch_sheet_digest" && r.outcome === "confirmed");
    assert.equal(afterFirst.length, 1, `expected exactly 1 evening digest, got ${afterFirst.length}`);
    assert.equal(afterFirst[0].refs.date, "2026-12-10");

    // Crash / restart process on the SAME SQLite agent.db, advance to 20:10, let ticks run -> MUST NOT fire again!
    await s2.stop();
    s2.advance(5 * MIN);
    await s2.start();
    await sleep(2400);
    const afterRestart = s2.record().filter((r) => r.action === "batch_sheet_digest" && r.outcome === "confirmed");
    assert.equal(afterRestart.length, 1, `scheduled evening digest fired again after restart: count=${afterRestart.length}`);
  });
});
