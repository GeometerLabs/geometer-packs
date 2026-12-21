// The supplier claim summary (report/supplier-claims.ts): short and wrong deliveries are counted supplier by supplier at the price on the
// order, only for deliveries marked in the month asked for, and the text the owner reads makes no claim the reports may not make.
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { bannedIn } from "../../../../modules/report/claims.ts";
import { zonedToMs } from "../../../../modules/core/time.ts";
import { readSettings, runCli } from "../report/cli.ts";
import type { PurchaseOrder } from "../src/order.ts";
import { claimsCsv, claimsText, rupees, supplierClaims } from "../report/supplier-claims.ts";

const settingsPath = new URL("../settings/glow-salon.example.json", import.meta.url).pathname;
const settings = readSettings(settingsPath);
const at = (day: number) => zonedToMs({ year: 2026, month: 12, day }, { hour: 11, minute: 0 }, "Asia/Kolkata");

function order(id: string, o: Partial<PurchaseOrder>): PurchaseOrder {
  return {
    id, requestId: `wa-${id}`, lowStock: false, supplier: "ravi-traders", line: "hair-colour|ravi-traders|box", item: "hair-colour", unit: "box",
    qty: 10, unitPaise: 45000, totalPaise: 450000, state: "sent", createdMs: at(1), ack: "accepted", receipt: "none", receivedQty: 0, asks: [], ...o,
  } as PurchaseOrder;
}

const orders: PurchaseOrder[] = [
  order("po-1", { receipt: "part", receivedQty: 6, receiptMs: at(5) }), // 4 short x 450 = 1,800
  order("po-2", { receipt: "full", receivedQty: 10, receiptMs: at(6) }), // nothing to claim
  order("po-3", { supplier: "meena-beauty", item: "shampoo", unit: "bottle", qty: 5, unitPaise: 20050, totalPaise: 100250, receipt: "wrong_item", receiptMs: at(7), paidOutsideMs: at(8) }),
  order("po-4", { receipt: "part", receivedQty: 2, receiptMs: zonedToMs({ year: 2026, month: 11, day: 30 }, { hour: 23, minute: 50 }, "Asia/Kolkata") }), // last month
  order("po-5", { receipt: "part", receivedQty: 10, receiptMs: at(9) }), // marked part, but all came
];

test("short and wrong deliveries are counted per supplier at the price on the order, for the month asked only", () => {
  const c = supplierClaims(settings, orders, "2026-12");
  assert.equal(c.totalPaise, 180000 + 100250);
  assert.deepEqual(c.suppliers.map((s) => [s.supplier, s.totalPaise]), [["Ravi Traders", 180000], ["Meena Beauty Supplies", 100250]]);
  assert.deepEqual(c.suppliers[0].lines.map((l) => [l.order, l.kind, l.ordered, l.received]), [["po-1", "short", 10, 6]]);
  assert.equal(c.suppliers[1].lines[0].markedPaid, true);
  assert.equal(supplierClaims(settings, orders, "2026-11").totalPaise, 8 * 45000);
  assert.equal(supplierClaims(settings, orders, "2027-01").suppliers.length, 0);
});

test("the text and CSV say the amounts plainly and make no claim the reports may not make", () => {
  const c = supplierClaims(settings, orders, "2026-12");
  const text = claimsText(c);
  assert.match(text, /Ravi Traders: ₹1,800 to claim/);
  assert.match(text, /po-1 {2}hair colour: ordered 10 box, received 6, 4 short x ₹450 = ₹1,800/);
  assert.match(text, /po-3 {2}shampoo: wrong item delivered, ordered 5 bottle x ₹200.50 = ₹1,002.50 \(you marked it paid, so ask for this back\)/);
  assert.match(text, /Total to claim: ₹2,802.50 from 2 suppliers\./);
  assert.deepEqual(bannedIn(text, "en"), []);
  assert.match(claimsText(supplierClaims(settings, orders, "2027-01")), /Nothing to claim\./);
  const csv = claimsCsv(c).trim().split("\n");
  assert.equal(csv[0], "supplier,order,item,unit,kind,ordered,received,unit_inr,claim_inr,marked_paid");
  assert.equal(csv[2], "Meena Beauty Supplies,po-3,shampoo,bottle,wrong_item,5,0,200.50,1002.50,true");
  assert.equal(rupees(120000), "₹1,200");
});

test("the claims command prints the summary and writes the CSV into --out only", async () => {
  const dir = mkdtempSync(join(tmpdir(), "claims-"));
  try {
    const ordersPath = join(dir, "orders.json");
    writeFileSync(ordersPath, JSON.stringify({ orders }));
    const printed: string[] = [];
    const log = console.log;
    console.log = (...a: unknown[]) => { printed.push(a.join(" ")); };
    let code;
    try { code = await runCli(["claims", "--settings", settingsPath, "--orders", ordersPath, "--month", "2026-12", "--out", join(dir, "out")]); } finally { console.log = log; }
    assert.equal(code, 0);
    assert.match(printed.join("\n"), /Total to claim: ₹2,802.50/);
    assert.match(readFileSync(join(dir, "out", "claims-2026-12.csv"), "utf8"), /^supplier,order,/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
