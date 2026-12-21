// The supplier claim summary for month-end settlement (owner, 11 Dec 2026: sell the counted outcome, "never pay a supplier in full for a short
// delivery"). For one month it lists, supplier by supplier, every order the owner marked as received in part or as the wrong item, and the
// amount to take off before paying that supplier.
//
// Why a separate summary and not a line in the monthly report: the monthly report is a signed format with a Go twin and cross-checked
// vectors (go/internal/stockordersreport), so a new field there changes the signed format in two languages at once. This summary reads the
// same saved orders and signs nothing. The CSV and text here are English, for the accountant; the owner's WhatsApp "claims" reply (agent.ts
// tellClaims, Go internal/stockorders claims.go) counts with this same function and names items in the owner's language.
//
// Nothing here is estimated. A short delivery is (ordered - received) x the unit price on the order; a wrong item is the whole order, because
// none of what was ordered came. The unit price is the one the owner approved on the order, not today's catalogue price.
import { monthRange } from "../../../../modules/report/months.ts";
import type { PurchaseOrder } from "../src/order.ts";
import type { Settings } from "../src/settings.ts";

/** One order to claim against. Money is in paise, as on the order. */
export interface ClaimLine {
  order: string;
  item: string;
  unit: string;
  /** The item and unit ids, so a message can name them in the owner's language (the WhatsApp "claims" reply); item and unit above stay English for the CSV. */
  itemId: string;
  unitId: string;
  kind: "short" | "wrong_item";
  ordered: number;
  received: number;
  unitPaise: number;
  claimPaise: number;
  /** The owner noted "paid" on this order: the claim is then money to get back, not money to hold. */
  markedPaid: boolean;
}

export interface SupplierClaims {
  supplier: string;
  lines: ClaimLine[];
  totalPaise: number;
}

export interface ClaimsSummary {
  shop: string;
  month: string;
  suppliers: SupplierClaims[];
  totalPaise: number;
}

/** The claims for one month ("2026-12"), counted on the orders whose delivery was marked in that month (receiptMs, in the shop's time zone). */
export function supplierClaims(settings: Settings, orders: PurchaseOrder[], month: string): ClaimsSummary {
  const { from, to } = monthRange(month, settings.timezone);
  const english = (names: { en: string[] } | undefined, id: string) => names?.en[0] ?? id;
  const bySupplier = new Map<string, ClaimLine[]>();
  for (const o of orders) {
    if (o.receipt !== "part" && o.receipt !== "wrong_item") continue;
    const at = o.receiptMs ?? o.createdMs;
    if (at < from || at >= to) continue;
    const short = Math.max(0, o.qty - o.receivedQty);
    if (o.receipt === "part" && short === 0) continue; // marked part, but everything ordered came: nothing to claim
    const claimPaise = o.receipt === "wrong_item" ? o.totalPaise : short * o.unitPaise;
    const line: ClaimLine = {
      order: o.id,
      item: english(settings.items.find((i) => i.id === o.item)?.names, o.item),
      unit: english(settings.units.find((u) => u.id === o.unit)?.names, o.unit),
      itemId: o.item,
      unitId: o.unit,
      kind: o.receipt === "wrong_item" ? "wrong_item" : "short",
      ordered: o.qty,
      received: o.receipt === "wrong_item" ? 0 : o.receivedQty,
      unitPaise: o.unitPaise,
      claimPaise,
      markedPaid: o.paidOutsideMs !== undefined,
    };
    const name = settings.suppliers.find((s) => s.id === o.supplier)?.name ?? o.supplier;
    bySupplier.set(name, [...(bySupplier.get(name) ?? []), line]);
  }
  const suppliers = [...bySupplier.entries()]
    .map(([supplier, lines]) => ({ supplier, lines, totalPaise: lines.reduce((sum, l) => sum + l.claimPaise, 0) }))
    .sort((a, b) => b.totalPaise - a.totalPaise || a.supplier.localeCompare(b.supplier));
  return { shop: settings.name, month, suppliers, totalPaise: suppliers.reduce((sum, s) => sum + s.totalPaise, 0) };
}

/** Whole rupees without decimals, paise with two, in the Indian grouping: "₹1,200" or "₹1,200.50". */
export function rupees(paise: number): string {
  const whole = paise % 100 === 0;
  return "₹" + (paise / 100).toLocaleString("en-IN", { minimumFractionDigits: whole ? 0 : 2, maximumFractionDigits: 2 });
}

/** The summary as plain text for the owner or their accountant. */
export function claimsText(c: ClaimsSummary): string {
  const label = new Date(`${c.month}-01T00:00:00Z`).toLocaleString("en-IN", { month: "long", year: "numeric", timeZone: "UTC" });
  if (c.suppliers.length === 0) return `Supplier claims for ${label}, ${c.shop}\nNo short or wrong deliveries were marked this month. Nothing to claim.`;
  const out = [`Supplier claims for ${label}, ${c.shop}`, "Short or wrong deliveries, and the amount to take off before you pay each supplier.", ""];
  for (const s of c.suppliers) {
    out.push(`${s.supplier}: ${rupees(s.totalPaise)} to claim`);
    for (const l of s.lines) {
      const what = l.kind === "wrong_item"
        ? `wrong item delivered, ordered ${l.ordered} ${l.unit} x ${rupees(l.unitPaise)} = ${rupees(l.claimPaise)}`
        : `ordered ${l.ordered} ${l.unit}, received ${l.received}, ${l.ordered - l.received} short x ${rupees(l.unitPaise)} = ${rupees(l.claimPaise)}`;
      out.push(`  ${l.order}  ${l.item}: ${what}${l.markedPaid ? " (you marked it paid, so ask for this back)" : ""}`);
    }
    out.push("");
  }
  const n = c.suppliers.length;
  out.push(`Total to claim: ${rupees(c.totalPaise)} from ${n} supplier${n === 1 ? "" : "s"}.`);
  out.push("Counted from the deliveries you marked. Nothing is sent to any supplier.");
  return out.join("\n");
}

/** The summary as CSV, one row per order, for the accountant. Amounts in rupees with two decimals. */
export function claimsCsv(c: ClaimsSummary): string {
  const cell = (v: string | number | boolean) => {
    const s = String(v);
    return /[",\n]/.test(s) ? `"${s.replaceAll('"', '""')}"` : s;
  };
  const rows = [["supplier", "order", "item", "unit", "kind", "ordered", "received", "unit_inr", "claim_inr", "marked_paid"]];
  for (const s of c.suppliers)
    for (const l of s.lines)
      rows.push([s.supplier, l.order, l.item, l.unit, l.kind, String(l.ordered), String(l.received), (l.unitPaise / 100).toFixed(2), (l.claimPaise / 100).toFixed(2), String(l.markedPaid)]);
  return rows.map((r) => r.map(cell).join(",")).join("\n") + "\n";
}
