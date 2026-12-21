// A shop's template parts in the panel (decision 65): add a part to a live shop, take one out, and the rules both follow. Pure over the shop's files (the panel writes them;
// the deployer then runs the shop on go/cmd/parts). The rules, each conservative and each the owner's to confirm (go/TRIAL.md § decision 65):
//   * ADD. A single-template shop that takes a second part becomes a parts shop: its settings are split into the shop's keys and the old template's block (templates/commerce/
//     parts/src/settings.ts asParts), that template stays FIRST and is the `carried` part (its saved state and its record lines from before are read as its own), and its pin
//     becomes parts@<version>. A parts shop takes a template it does not have. The new settings must pass every part's own check, and the number of parts the plan allows
//     (lib/parts-limit.ts, one setting in the price list in force; none there is no limit).
//   * REMOVE. Only from a parts shop, never its last part, never the carried part (the shop's history from before it had parts is read as that part's), and never a part that
//     still has cases open (the runtime's own count of them, by state; a state this does not know as finished counts as open). The removed part's saved state stays in the
//     shop's store and its lines in the record: nothing of its history is thrown away. A shop left with one part stays a parts shop.
import { PART_TEMPLATES, asParts, isPartName, partVariantOf, validateSettings } from "../../templates/commerce/parts/src/settings.ts";
import type { PartName, PartVariant } from "../../templates/commerce/parts/src/settings.ts";
import type { Language } from "../../modules/language/languages.ts";
import { pathwayVersion as partsVersion } from "../../templates/commerce/parts/server/config.ts";
import { parseJoined } from "../../templates/education/fees/src/joining.ts";
import {
  INVOICE_DEFAULT_DUE_DAYS,
  INVOICE_DEFAULT_MAX_INR,
  INVOICE_DEFAULT_MAX_REMINDERS,
  INVOICE_DEFAULT_REMINDER_HOUR,
  INVOICE_DEFAULT_REMINDER_SCHEDULE,
  INVOICE_MAX_SEED_COUNT,
} from "../../templates/education/fees/src/settings.ts";
import { partsProblem } from "../lib/parts-limit.ts";
import { idsFrom, invoiceLine } from "./fees.ts";
import { menuLine, slotLine } from "./orders.ts";
import { normalizePhone } from "./setup.ts";

type Obj = Record<string, unknown>;
const isObj = (x: unknown): x is Obj => typeof x === "object" && x !== null && !Array.isArray(x);


export type PartsChange = { ok: true; settings: Obj; lock: string } | { ok: false; errors: string[] };

/** The shop's parts, in order, from its pin and settings (a single-template shop: its one template). */
export function partsOf(settings: Obj, lock: string): string[] {
  const pathway = lock.split("@")[0];
  if (pathway === "parts") return isObj(settings.parts) ? Object.keys(settings.parts) : [];
  return [pathway];
}

/** The concrete variant for each part this shop runs (e.g. fees -> invoices | creditBook | classes | fees; orders -> hold | orders). */
export function partVariantsOf(settings: Obj, lock: string): Record<string, PartVariant> {
  const pathway = lock.split("@")[0];
  const out: Record<string, PartVariant> = {};
  if (pathway === "parts" && isObj(settings.parts)) {
    for (const [name, block] of Object.entries(settings.parts)) {
      if (isPartName(name)) out[name] = partVariantOf(name, block);
    }
  } else if (isPartName(pathway)) {
    out[pathway] = partVariantOf(pathway, settings);
  }
  return out;
}

/** The templates that could be added to this shop. */
export function addable(settings: Obj, lock: string): PartName[] {
  const have = partsOf(settings, lock);
  if (lock.split("@")[0] !== "parts" && !isPartName(lock.split("@")[0])) return [];
  return (Object.keys(PART_TEMPLATES) as PartName[]).filter((p) => !have.includes(p));
}

/** Add `part` with its own settings `block`. */
export function addPart(o: { settings: Obj; lock: string; part: string; block: unknown; plan?: string | null; limit?: number }): PartsChange {
  const pathway = o.lock.split("@")[0];
  if (!isPartName(o.part)) return { ok: false, errors: [`"${o.part}" is not a template a shop can run as a part.`] };
  if (!isObj(o.block)) return { ok: false, errors: ["The part's settings are an object (its own keys, without the shop's name, time zone, languages, owner and assistant)."] };
  let next: Obj;
  if (pathway === "parts") {
    if (!isObj(o.settings.parts)) return { ok: false, errors: ["The shop's settings have no parts."] };
    if (o.part in o.settings.parts) return { ok: false, errors: [`The shop already runs ${o.part}.`] };
    next = { ...o.settings, parts: { ...o.settings.parts, [o.part]: o.block } };
  } else if (isPartName(pathway)) {
    if (pathway === o.part) return { ok: false, errors: [`The shop already runs ${o.part}.`] };
    next = asParts(pathway, o.settings, { others: { [o.part]: o.block }, carried: true });
  } else return { ok: false, errors: [`A ${pathway} shop cannot take parts (a shop of several parts runs ${Object.keys(PART_TEMPLATES).join(", ")}).`] };
  const checked = validateSettings(next);
  if (!checked.ok) return { ok: false, errors: checked.errors };
  const tooMany = partsProblem(checked.settings.parts.length, o.plan, o.limit);
  if (tooMany) return { ok: false, errors: [tooMany] };
  return { ok: true, settings: next, lock: `parts@${partsVersion()}` };
}

/** The states a part's cases end in, by template: any other state is a case still open (the runtime's /status counts them as "<part>:<state>"). */
const FINISHED: Record<PartName, readonly string[]> = {
  orders: ["completed", "cancelled", "expired"],
  fees: ["paid", "paid_verified", "paid_owner_marked", "waived", "closed", "cancelled"],
  "stock-orders": ["received", "cancelled", "declined", "closed", "done"],
};

/** How many of this part's cases are still open, from the runtime's case counts ("orders:confirmed": 2). */
export function openCasesOf(counts: Record<string, unknown> | undefined, part: string): number {
  if (!counts || !isPartName(part)) return 0;
  let open = 0;
  for (const [key, n] of Object.entries(counts)) {
    const [p, state] = key.split(":");
    if (p === part && typeof n === "number" && !FINISHED[part].includes(state ?? "")) open += n;
  }
  return open;
}

/** Take `part` out. `openCases`: the runtime's count of its cases still open (undefined: the runtime could not be asked, so nothing is taken out). */
export function removePart(o: { settings: Obj; lock: string; part: string; openCases: number | undefined }): PartsChange {
  if (o.lock.split("@")[0] !== "parts" || !isObj(o.settings.parts)) return { ok: false, errors: ["Only a shop of several parts has parts to take out."] };
  if (!(o.part in o.settings.parts)) return { ok: false, errors: [`The shop does not run ${o.part}.`] };
  if (Object.keys(o.settings.parts).length <= 1) return { ok: false, errors: ["A shop keeps at least one part."] };
  if (o.settings.carried === o.part) return { ok: false, errors: [`${o.part} is the part the shop was before it had parts: its history from then is read as its own, so it stays.`] };
  if (o.openCases === undefined) return { ok: false, errors: ["The shop's runtime could not be asked how many of the part's cases are still open, so nothing was taken out. Try again when the shop is running."] };
  if (o.openCases > 0) return { ok: false, errors: [`${o.part} still has ${o.openCases} open case${o.openCases === 1 ? "" : "s"}. Finish or cancel ${o.openCases === 1 ? "it" : "them"} first.`] };
  const { [o.part]: _gone, ...rest } = o.settings.parts;
  const next = { ...o.settings, parts: rest };
  const checked = validateSettings(next);
  if (!checked.ok) return { ok: false, errors: checked.errors };
  return { ok: true, settings: next, lock: o.lock };
}

/** A template's example settings as a part's block: what the "add a part" form starts from (its own keys only). */
export function exampleBlock(part: PartName, example: Obj): Obj {
  const made = asParts(part, example);
  return ((made.parts as Obj)[part] ?? {}) as Obj;
}

const trimLines = (s: string | undefined): string[] =>
  (s ?? "").split(/\r?\n/u).map((l) => l.trim()).filter((l) => l !== "");

/**
 * Build a part's settings block from structured plain-HTML form fields (no raw JSON required).
 * Starts from the part's template example so defaults stay valid, then overlays the operator's structured fields.
 */
export function partBlockFromForm(
  part: PartName,
  body: Record<string, string | undefined>,
  example: Obj,
  languages: readonly Language[],
): { ok: true; block: Obj } | { ok: false; errors: string[] } {
  const langs: Language[] = languages.length > 0 ? [...languages] : ["en"];
  const named = (label: string) => Object.fromEntries(langs.map((l) => [l, [label]]));
  const base = structuredClone(example);
  const errors: string[] = [];

  if (part === "orders") {
    const rawMenu = trimLines(body.orders_menu);
    if (rawMenu.length === 0) errors.push("Add at least one menu item (Name, price, daily stock).");
    const parsedMenu: { name: string; price: number; stock: number }[] = [];
    rawMenu.forEach((line, i) => {
      const m = menuLine(line);
      if (!m || !/^\d{1,6}$/u.test(m.price) || !/^\d{1,5}$/u.test(m.stock)) {
        errors.push(`Menu line ${i + 1}: write Name, price, daily stock (for example: Veg Thali, 120, 20).`);
        return;
      }
      parsedMenu.push({ name: m.name, price: Number(m.price), stock: Number(m.stock) });
    });
    const rawSlots = trimLines(body.orders_pickup);
    if (rawSlots.length === 0) errors.push("Add at least one pickup slot (for example: 12:00-13:00, lunch).");
    const parsedSlots: { from: string; to: string; name: string }[] = [];
    rawSlots.forEach((line, i) => {
      const s = slotLine(line);
      if (!s) {
        errors.push(`Pickup slot line ${i + 1}: write HH:MM-HH:MM, name (for example: 12:00-13:00, lunch).`);
        return;
      }
      parsedSlots.push(s);
    });
    if (errors.length > 0) return { ok: false, errors };
    const menuIds = idsFrom(parsedMenu.map((m) => m.name), "item");
    const slotIds = idsFrom(parsedSlots.map((s) => s.name || `${s.from}-${s.to}`), "slot");
    const adv = body.orders_advance === "full" ? "full" : body.orders_advance === "part" ? "part" : "none";
    const holdMinutes = Number((base.advance as Obj | undefined)?.holdMinutes ?? 30);
    const cutoffDays = /^\d{1,2}$/u.test((body.orders_cutoff_days ?? "").trim()) ? Number(body.orders_cutoff_days!.trim()) : Number((base.cutoff as Obj | undefined)?.daysBefore ?? 0);
    const cutoffTime = /^([01]\d|2[0-3]):[0-5]\d$/u.test((body.orders_cutoff_time ?? "").trim()) ? body.orders_cutoff_time!.trim() : String((base.cutoff as Obj | undefined)?.time ?? "18:00");
    return {
      ok: true,
      block: {
        ...base,
        menu: parsedMenu.map((m, i) => ({ id: menuIds[i], names: named(m.name), priceInr: m.price, dailyStock: m.stock })),
        pickup: { slots: parsedSlots.map((s, i) => ({ id: slotIds[i], from: s.from, to: s.to, ...(s.name ? { names: named(s.name) } : {}) })) },
        cutoff: { daysBefore: cutoffDays, time: cutoffTime },
        advance: adv === "part" ? { mode: "part", percent: 50, holdMinutes } : { mode: adv, holdMinutes },
      },
    };
  }

  if (part === "fees") {
    const mode = body.fees_mode === "invoices" ? "invoices" : body.fees_mode === "batches" ? "batches" : "credit";
    if (mode === "invoices") {
      const companyName = (body.fees_invoices_company ?? "").trim();
      const gstin = (body.fees_invoices_gstin ?? "").trim();
      const rawDueDays = (body.fees_invoices_due_days ?? "").trim();
      const dueDays = rawDueDays === "" ? INVOICE_DEFAULT_DUE_DAYS : Number(rawDueDays);
      if (rawDueDays !== "" && (!/^\d{1,3}$/u.test(rawDueDays) || dueDays < 0 || dueDays > 180)) {
        errors.push("Default due days must be a whole number from 0 to 180.");
      }
      const rawSched = (body.fees_invoices_schedule ?? "").trim();
      const schedParts = rawSched === "" ? [...INVOICE_DEFAULT_REMINDER_SCHEDULE] : rawSched.split(",").map((d) => d.trim()).filter((d) => d !== "").map(Number);
      const schedValid = rawSched === "" || (
        rawSched.split(",").map((d) => d.trim()).filter((d) => d !== "").every((d) => /^-?\d{1,3}$/u.test(d))
        && schedParts.length >= 1 && schedParts.length <= 12
        && schedParts.every((n) => n >= -30 && n <= 120)
        && new Set(schedParts).size === schedParts.length
      );
      if (!schedValid) errors.push("Reminder schedule must be 1 to 12 unique whole offsets from -30 to 120 (for example: -3, 0, 5, 10).");
      const rawHour = (body.fees_invoices_hour ?? "").trim();
      const reminderHour = rawHour === "" ? INVOICE_DEFAULT_REMINDER_HOUR : Number(rawHour);
      if (rawHour !== "" && (!/^\d{1,2}$/u.test(rawHour) || reminderHour < 6 || reminderHour > 21)) {
        errors.push("Reminder hour must be from 6 to 21.");
      }
      const rawMaxRem = (body.fees_invoices_max_reminders ?? "").trim();
      const maxReminders = rawMaxRem === "" ? INVOICE_DEFAULT_MAX_REMINDERS : Number(rawMaxRem);
      if (rawMaxRem !== "" && (!/^\d{1,2}$/u.test(rawMaxRem) || maxReminders < 1 || maxReminders > 12)) {
        errors.push("Max reminders per invoice must be from 1 to 12.");
      }
      const rawMaxAmt = (body.fees_invoices_max_inr ?? "").trim().replace(/[₹\s,]/gu, "");
      const maxInvoiceInr = rawMaxAmt === "" ? INVOICE_DEFAULT_MAX_INR : Number(rawMaxAmt);
      if (rawMaxAmt !== "" && (!/^\d{1,8}$/u.test(rawMaxAmt) || maxInvoiceInr < 1 || maxInvoiceInr > 10_000_000)) {
        errors.push("Max invoice amount must be whole rupees from 1 to 10000000.");
      }
      const rawDelivery = (body.fees_invoices_delivery ?? "").trim().toLowerCase();
      if (rawDelivery !== "" && rawDelivery !== "manual" && rawDelivery !== "whatsapp") {
        errors.push('Delivery mode must be "manual" (send from your own WhatsApp), "whatsapp" (send automatically), or empty.');
      }
      const requireBatchApproval = body.fees_invoices_approval === "off" || body.fees_invoices_approval === "false" ? false : true;
      const rows = trimLines(body.fees_invoices_seed);
      if (rows.length > INVOICE_MAX_SEED_COUNT) errors.push(`At most ${INVOICE_MAX_SEED_COUNT} initial invoices.`);
      const seed: { invoiceNo: string; buyerName: string; buyerPhone: string; amountInr: number; dueDate: string; billRef?: string }[] = [];
      const seenNo = new Set<string>();
      rows.forEach((line, i) => {
        const x = invoiceLine(line);
        if (!x) { errors.push(`Bill line ${i + 1}: write one bill per line like Rajesh Hardware, 9845011111, INV-101, 18500, 2026-12-15.`); return; }
        const phone = normalizePhone(x.buyerPhone);
        if (!phone) { errors.push(`Invoice line ${i + 1}: phone number "${x.buyerPhone}" is not valid.`); return; }
        if (!/^\d{1,8}$/u.test(x.amount) || Number(x.amount) < 1 || (Number.isFinite(maxInvoiceInr) && Number(x.amount) > maxInvoiceInr)) {
          errors.push(`Invoice line ${i + 1}: amount must be whole rupees from 1 to ${maxInvoiceInr}.`); return;
        }
        if (parseJoined(x.dueDate) === undefined) { errors.push(`Invoice line ${i + 1}: due date "${x.dueDate}" must be YYYY-MM-DD.`); return; }
        const key = x.invoiceNo.toLowerCase();
        if (seenNo.has(key)) { errors.push(`Invoice line ${i + 1}: invoice number "${x.invoiceNo}" appears twice.`); return; }
        seenNo.add(key);
        seed.push({ invoiceNo: x.invoiceNo, buyerName: x.buyerName, buyerPhone: phone, amountInr: Number(x.amount), dueDate: x.dueDate, ...(x.billRef ? { billRef: x.billRef } : {}) });
      });
      if (errors.length > 0) return { ok: false, errors };
      const { batches: _b, students: _s, due: _d, lateFeeInr: _l, waiver: _w, classes: _cl, creditBook: _cb, ...rest } = base;
      return {
        ok: true,
        block: {
          ...rest,
          reminders: { hour: reminderHour, maxPerMonth: maxReminders },
          invoices: {
            ...(companyName !== "" ? { companyName } : {}),
            ...(gstin !== "" ? { gstin } : {}),
            defaultDueDays: dueDays,
            reminderScheduleDays: schedParts,
            reminderHour,
            maxRemindersPerInvoice: maxReminders,
            requireBatchApproval,
            allowBillAttachment: false,
            maxInvoiceInr,
            ...(rawDelivery === "manual" || rawDelivery === "whatsapp" ? { deliveryMode: rawDelivery } : {}),
            seed,
          },
        },
      };
    }
    if (mode === "credit") {
      const rows = trimLines(body.fees_people);
      const people: { name: string; phone: string; amountInr: number }[] = [];
      rows.forEach((line, i) => {
        const parts = line.split(",").map((p) => p.trim());
        if (parts.length !== 3) { errors.push(`Person line ${i + 1}: write Name, Phone, Amount (for example: Ramesh, 98450 12345, 2400).`); return; }
        const phone = normalizePhone(parts[1]);
        const amount = parts[2].replace(/[₹\s]/gu, "");
        if (!phone) { errors.push(`Person line ${i + 1}: phone number "${parts[1]}" is not valid.`); return; }
        if (!/^\d{1,7}$/u.test(amount) || Number(amount) < 1) { errors.push(`Person line ${i + 1}: amount must be whole rupees above 0.`); return; }
        people.push({ name: parts[0], phone, amountInr: Number(amount) });
      });
      if (errors.length > 0) return { ok: false, errors };
      const { batches: _b, students: _s, due: _d, lateFeeInr: _l, waiver: _w, classes: _cl, invoices: _inv, ...rest } = base;
      const existingCredit = isObj(base.creditBook) ? base.creditBook : { remindEveryDays: 7, maxPerPersonInr: 25_000 };
      return {
        ok: true,
        block: {
          ...rest,
          creditBook: { ...existingCredit, people },
        },
      };
    }
    const batchLines = trimLines(body.fees_batches);
    if (batchLines.length === 0) errors.push("Add at least one batch (Batch Name, Monthly Fee).");
    const batches: { name: string; fee: number }[] = [];
    batchLines.forEach((line, i) => {
      const parts = line.split(",").map((p) => p.trim());
      if (parts.length < 2 || !/^\d{1,7}$/u.test(parts[parts.length - 1].replace(/^₹\s*/u, ""))) {
        errors.push(`Batch line ${i + 1}: write Batch Name, Monthly Fee (for example: Class 8, 1200).`);
        return;
      }
      batches.push({ name: parts.slice(0, -1).join(", "), fee: Number(parts[parts.length - 1].replace(/^₹\s*/u, "")) });
    });
    const batchIds = idsFrom(batches.map((b) => b.name), "batch");
    const batchByName = new Map(batches.map((b, i) => [b.name.toLowerCase(), batchIds[i]]));
    const studentLines = trimLines(body.fees_students);
    const students: { name: string; parent: string; batch: string }[] = [];
    studentLines.forEach((line, i) => {
      const parts = line.split(",").map((p) => p.trim());
      if (parts.length < 3) { errors.push(`Student line ${i + 1}: write Name, Parent Phone, Batch.`); return; }
      const phone = normalizePhone(parts[1]);
      const batchId = batchByName.get(parts[2].toLowerCase());
      if (!phone) { errors.push(`Student line ${i + 1}: phone number "${parts[1]}" is not valid.`); return; }
      if (!batchId) { errors.push(`Student line ${i + 1}: batch "${parts[2]}" does not match any batch above.`); return; }
      students.push({ name: parts[0], parent: phone, batch: batchId });
    });
    if (errors.length > 0) return { ok: false, errors };
    const { creditBook: _cb, invoices: _inv, ...rest } = base;
    return {
      ok: true,
      block: {
        ...rest,
        batches: batches.map((b, i) => ({ id: batchIds[i], names: named(b.name), monthlyFeeInr: b.fee })),
        students,
      },
    };
  }

  // stock-orders
  const supName = (body.stock_supplier_name ?? "").trim();
  const supPhone = normalizePhone((body.stock_supplier_phone ?? "").trim());
  if (!supName) errors.push("Add the supplier's name.");
  if (!supPhone) errors.push("Add the supplier's WhatsApp number.");
  const catLines = trimLines(body.stock_catalogue);
  if (catLines.length === 0) errors.push("Add at least one item line (Item, Unit, Price).");
  const parsedItems: { item: string; unit: string; price: number }[] = [];
  catLines.forEach((line, i) => {
    const parts = line.split(",").map((p) => p.trim());
    if (parts.length < 3) { errors.push(`Catalogue line ${i + 1}: write Item, Unit, Price (for example: Rice, bag, 1200).`); return; }
    const price = parts[2].replace(/^₹\s*/u, "");
    if (!/^\d{1,7}$/u.test(price) || Number(price) < 1) { errors.push(`Catalogue line ${i + 1}: price must be whole rupees above 0.`); return; }
    parsedItems.push({ item: parts[0], unit: parts[1], price: Number(price) });
  });
  const maxPerOrder = (body.stock_max_order ?? "").trim();
  const monthlyBudget = (body.stock_monthly_budget ?? "").trim();
  if (maxPerOrder !== "" && (!/^\d{1,8}$/u.test(maxPerOrder) || Number(maxPerOrder) < 1)) errors.push("Max per order must be whole rupees above 0.");
  if (monthlyBudget !== "" && (!/^\d{1,8}$/u.test(monthlyBudget) || Number(monthlyBudget) < 1)) errors.push("Monthly budget must be whole rupees above 0.");
  if (errors.length > 0) return { ok: false, errors };

  const supId = idsFrom([supName], "supplier")[0];
  const itemIds = idsFrom(parsedItems.map((x) => x.item), "item");
  const uniqueUnits = [...new Set(parsedItems.map((x) => x.unit))];
  const unitIds = idsFrom(uniqueUnits, "unit");
  const unitIdByName = new Map(uniqueUnits.map((u, i) => [u.toLowerCase(), unitIds[i]]));
  const baseLimits = isObj(base.limits) ? base.limits : { maxPerOrderInr: 10_000, monthlyBudgetInr: 50_000 };
  return {
    ok: true,
    block: {
      ...base,
      suppliers: [{ id: supId, name: supName, whatsapp: supPhone, approved: true }],
      items: parsedItems.map((x, i) => ({ id: itemIds[i], names: named(x.item) })),
      units: uniqueUnits.map((u, i) => ({ id: unitIds[i], names: named(u) })),
      catalogue: parsedItems.map((x, i) => ({ item: itemIds[i], supplier: supId, unit: unitIdByName.get(x.unit.toLowerCase())!, priceInr: x.price })),
      limits: {
        ...baseLimits,
        ...(maxPerOrder !== "" ? { maxPerOrderInr: Number(maxPerOrder) } : {}),
        ...(monthlyBudget !== "" ? { monthlyBudgetInr: Number(monthlyBudget) } : {}),
      },
    },
  };
}
