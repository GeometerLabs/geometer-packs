// Pure, deterministic Quick Import for the panel's shop setup forms: parses pasted menu/price-list lines
// (e.g. "Haircut - 300 - 30m", "Facial, 800, 45") or student/batch CSVs and prefills the draft's form fields
// for human review and confirmation. Zero LLM, zero network calls, zero database or shop-folder mutation:
// nothing is saved to disk as a shop until the human reviews the prefilled boxes and clicks Next/Save.
import { MAX_SERVICES } from "../../templates/commerce/bookings/demo/personalise.ts";
import { MAX_BATCHES, MAX_STUDENTS } from "./fees.ts";
import type { FeesForm } from "./fees.ts";
import { MAX_ITEMS } from "./orders.ts";
import type { OrdersForm } from "./orders.ts";
import { normalizePhone } from "./setup.ts";
import type { Draft } from "./setup.ts";

export interface QuickServiceItem {
  name: string;
  priceInr: number;
  minutes: number;
}

export interface QuickOrderItem {
  name: string;
  priceInr: number;
  dailyStock: number;
}

export interface SkippedLine {
  line: number;
  text: string;
  reason: string;
}

export interface MenuImportResult {
  services: QuickServiceItem[];
  orders: QuickOrderItem[];
  skipped: SkippedLine[];
}

export interface QuickStudentRow {
  name: string;
  phone: string;
  batch: string;
  feeInr?: number;
}

export interface StudentImportResult {
  batches: { name: string; fee: string }[];
  students: QuickStudentRow[];
  studentsText: string;
  skipped: SkippedLine[];
}

export interface DraftImportOutcome {
  ok: boolean;
  imported: number;
  skipped: SkippedLine[];
  warnings: string[];
}

const MAX_IMPORT_BYTES = 32_768;
const MAX_PRICE_INR = 100_000;
const MIN_MINUTES = 5;
const MAX_MINUTES = 480;
const MIN_STOCK = 1;
const MAX_STOCK = 10_000;

/** Strip common list bullets and numbering prefixes ("1. ", "2) ", "- ", "* ", "• "). */
function stripBullet(raw: string): string {
  return raw.replace(/^\s*(?:\d+[.)]\s+|[-*•·]\s+)/u, "").trim();
}

/** Parse a single CSV/TSV row respecting double-quoted fields. */
export function splitCsvRow(line: string, sep = ","): string[] {
  const out: string[] = [];
  let cur = "";
  let inQuotes = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQuotes) {
      if (ch === '"') {
        if (line[i + 1] === '"') { cur += '"'; i++; }
        else inQuotes = false;
      } else cur += ch;
    } else if (ch === '"') {
      inQuotes = true;
    } else if (ch === sep) {
      out.push(cur.trim());
      cur = "";
    } else {
      cur += ch;
    }
  }
  out.push(cur.trim());
  return out;
}

/** Detect whether a row is a header line like "service,price,minutes" or "name,phone,batch". */
function isMenuHeader(parts: string[]): boolean {
  const joined = parts.map((p) => p.toLowerCase().trim()).join("|");
  return /^(?:service|item|name|dish|product)\|(?:price|rate|cost|amount|inr|rs)/u.test(joined);
}

function isStudentHeader(parts: string[]): boolean {
  const joined = parts.map((p) => p.toLowerCase().trim()).join("|");
  return /^(?:student|name|student name)\|(?:parent|phone|mobile|whatsapp|number)/u.test(joined);
}

/** Parse a price token like "300", "₹300", "Rs. 300", "INR 300", "300/-", "300.00". */
function parsePrice(raw: string): number | undefined {
  const cleaned = raw
    .trim()
    .replace(/^(?:₹|rs\.?|inr)\s*/iu, "")
    .replace(/\/-$/u, "")
    .replace(/,/gu, "")
    .trim();
  if (!/^\d{1,7}(?:\.0{1,2})?$/u.test(cleaned)) return undefined;
  const n = Math.round(Number(cleaned));
  return Number.isSafeInteger(n) && n >= 1 && n <= MAX_PRICE_INR ? n : undefined;
}

/** Parse a duration token like "30m", "30 min", "45 mins", "1h", "1.5h", "1 hr 30m", or bare "45". */
function parseMinutes(raw: string): number | undefined {
  const s = raw.trim().toLowerCase().replace(/[()]/gu, "").trim();
  const hrMin = /^(\d{1,2})\s*(?:h|hr|hrs|hour|hours)\s*(\d{1,2})\s*(?:m|min|mins|minute|minutes)?$/u.exec(s);
  if (hrMin) {
    const mins = Number(hrMin[1]) * 60 + Number(hrMin[2]);
    return mins >= MIN_MINUTES && mins <= MAX_MINUTES ? mins : undefined;
  }
  const hrs = /^(\d+(?:\.\d+)?)\s*(?:h|hr|hrs|hour|hours)$/u.exec(s);
  if (hrs) {
    const mins = Math.round(Number(hrs[1]) * 60);
    return mins >= MIN_MINUTES && mins <= MAX_MINUTES ? mins : undefined;
  }
  const m = /^(\d{1,3})\s*(?:m|min|mins|minute|minutes)?$/u.exec(s);
  if (!m) return undefined;
  const mins = Number(m[1]);
  return mins >= MIN_MINUTES && mins <= MAX_MINUTES ? mins : undefined;
}

/** Parse a stock count token like "20", "20/day", "20 pcs", "stock 20". */
function parseStock(raw: string): number | undefined {
  const s = raw.trim().toLowerCase().replace(/^stock\s*[:=]?\s*/u, "").replace(/\/day$/u, "").replace(/\s*(?:pcs|nos|units?|plates?|boxes?)$/u, "").trim();
  if (!/^\d{1,5}$/u.test(s)) return undefined;
  const n = Number(s);
  return n >= MIN_STOCK && n <= MAX_STOCK ? n : undefined;
}

/** Split one menu/price-list line into [name, priceToken, thirdToken?]. */
function splitMenuFields(cleaned: string): string[] {
  if (cleaned.includes("\t")) return splitCsvRow(cleaned, "\t");
  if (cleaned.includes("|")) return cleaned.split("|").map((p) => p.trim());
  if (cleaned.includes(",")) {
    const csv = splitCsvRow(cleaned, ",");
    if (csv.length >= 2) return csv;
  }
  // Dash/en-dash/em-dash separated: "Haircut - 300 - 30m" or "Haircut — ₹300 (30m)"
  const dashed = cleaned.split(/\s+[-–—]\s+/u).map((p) => p.trim()).filter(Boolean);
  if (dashed.length >= 2) {
    // Handle trailing "(30m)" on the price token: "Haircut - ₹300 (30 min)"
    if (dashed.length === 2) {
      const paren = /^(.+?)\s*\(([^)]+)\)\s*$/u.exec(dashed[1]);
      if (paren) return [dashed[0], paren[1].trim(), paren[2].trim()];
    }
    return dashed;
  }
  // Colon separated: "Haircut: ₹300" or "Haircut: 300, 30m"
  const colon = /^([^:]{1,80}):\s*(.+)$/u.exec(cleaned);
  if (colon) {
    const right = colon[2].trim();
    const m = /^((?:₹|rs\.?|inr)?\s*[\d,]+(?:\.00)?(?:\/-)?)\s*(?:[-–—,]\s*|\(|\s+)?(.+?)?\)?$/iu.exec(right);
    if (m) return [colon[1].trim(), m[1].trim(), ...(m[2]?.trim() ? [m[2].trim()] : [])];
  }
  // Space-separated fallback with explicit currency or trailing number: "Haircut ₹300 30m" or "Haircut Rs. 300"
  const inline = /^(.+?)\s+((?:₹|rs\.?|inr)\s*[\d,]+(?:\.00)?(?:\/-)?)(?:\s+\(?([0-9.]+\s*(?:m|min|mins|h|hr|hrs|pcs|\/day)?)\)?)?$/iu.exec(cleaned);
  if (inline) return [inline[1].trim(), inline[2].trim(), ...(inline[3]?.trim() ? [inline[3].trim()] : [])];
  return [cleaned];
}

/**
 * Deterministically parse pasted menu or service price-list text into Bookings services and Orders items.
 * Accepts lines like:
 *   Haircut - 300 - 30m
 *   Facial, 800, 45
 *   Veg Thali | ₹120 | 20
 *   1. Hair Spa — Rs. 900 (60 min)
 */
export function parseMenuText(input: string, options: { defaultMinutes?: number; defaultStock?: number } = {}): MenuImportResult {
  const defaultMinutes = options.defaultMinutes ?? 30;
  const defaultStock = options.defaultStock ?? 20;
  const services: QuickServiceItem[] = [];
  const orders: QuickOrderItem[] = [];
  const skipped: SkippedLine[] = [];
  const seen = new Set<string>();
  const lines = input.slice(0, MAX_IMPORT_BYTES).split(/\r?\n/u);

  lines.forEach((rawLine, idx) => {
    const lineNo = idx + 1;
    const trimmed = rawLine.trim();
    if (trimmed === "" || trimmed.startsWith("#")) return;
    const cleaned = stripBullet(trimmed);
    const parts = splitMenuFields(cleaned);
    if (parts.length >= 2 && isMenuHeader(parts)) return;
    if (parts.length < 2) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: "Expected a name and price (for example: Haircut - 300 - 30m)." });
      return;
    }
    const name = parts[0].trim().slice(0, 80);
    if (name === "") {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: "Item name is empty." });
      return;
    }
    const price = parsePrice(parts[1]);
    if (price === undefined) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: `Could not read price "${parts[1]}" (use whole rupees from 1 to ${MAX_PRICE_INR}).` });
      return;
    }
    const key = name.toLowerCase();
    if (seen.has(key)) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: `Duplicate item "${name}" was skipped.` });
      return;
    }
    seen.add(key);

    const third = parts[2]?.trim() ?? "";
    const parsedMinutes = third ? parseMinutes(third) : defaultMinutes;
    const parsedStock = third ? parseStock(third) : defaultStock;
    services.push({ name, priceInr: price, minutes: parsedMinutes ?? defaultMinutes });
    orders.push({ name: name.slice(0, 60), priceInr: price, dailyStock: parsedStock ?? defaultStock });
  });

  return { services, orders, skipped };
}

/**
 * Deterministically parse pasted student/batch CSV or TSV rows for a Fees centre.
 * Supports:
 *   name, phone, batch
 *   name, phone, batch, monthly_fee
 * Auto-extracts unique batches (with fees if a 4th column is provided) and normalizes Indian phone numbers.
 */
export function parseStudentsCsv(input: string): StudentImportResult {
  const students: QuickStudentRow[] = [];
  const skipped: SkippedLine[] = [];
  const batchFees = new Map<string, string>();
  const batchOrder: string[] = [];
  const seenStudent = new Set<string>();
  const lines = input.slice(0, MAX_IMPORT_BYTES).split(/\r?\n/u);

  lines.forEach((rawLine, idx) => {
    const lineNo = idx + 1;
    const trimmed = rawLine.trim();
    if (trimmed === "" || trimmed.startsWith("#")) return;
    const sep = trimmed.includes("\t") ? "\t" : ",";
    const parts = splitCsvRow(trimmed, sep);
    if (parts.length >= 3 && isStudentHeader(parts)) return;
    if (parts.length < 3) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: "Expected: Student Name, Parent Phone, Batch (optional: Monthly Fee)." });
      return;
    }
    const name = parts[0].trim().slice(0, 80);
    const phone = normalizePhone(parts[1]);
    const batch = parts[2].trim().slice(0, 60);
    if (name === "") {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: "Student name is empty." });
      return;
    }
    if (!phone) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: `Could not read phone number "${parts[1]}".` });
      return;
    }
    if (batch === "") {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: "Batch name is empty." });
      return;
    }
    const feeToken = parts[3]?.trim() ?? "";
    const feeInr = feeToken !== "" ? parsePrice(feeToken) : undefined;
    if (feeToken !== "" && feeInr === undefined) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: `Could not read batch fee "${feeToken}".` });
      return;
    }
    const dedupeKey = `${name.toLowerCase()}|${phone}`;
    if (seenStudent.has(dedupeKey)) {
      skipped.push({ line: lineNo, text: trimmed.slice(0, 80), reason: `Duplicate student "${name}" (${phone}) was skipped.` });
      return;
    }
    seenStudent.add(dedupeKey);
    const batchKey = batch.toLowerCase();
    if (!batchFees.has(batchKey)) {
      batchFees.set(batchKey, feeInr !== undefined ? String(feeInr) : "");
      batchOrder.push(batch);
    } else if (batchFees.get(batchKey) === "" && feeInr !== undefined) {
      batchFees.set(batchKey, String(feeInr));
    }
    students.push({ name, phone, batch, ...(feeInr !== undefined ? { feeInr } : {}) });
  });

  const batches = batchOrder.map((name) => ({ name, fee: batchFees.get(name.toLowerCase()) ?? "" }));
  const studentsText = students.map((s) => `${s.name}, ${s.phone}, ${s.batch}`).join("\n");
  return { batches, students, studentsText, skipped };
}

/**
 * Prefill an in-memory setup draft from pasted menu or student CSV text.
 * Never touches shops/, settings.json, or any database — the human still reviews every field and clicks Next/Save.
 */
export function applyQuickImportToDraft(draft: Draft, raw: string, kind: "bookings" | "orders" | "fees"): DraftImportOutcome {
  const warnings: string[] = [];
  if (kind === "bookings") {
    const parsed = parseMenuText(raw);
    if (parsed.services.length === 0) return { ok: false, imported: 0, skipped: parsed.skipped, warnings: ["No valid services were found to import."] };
    const take = parsed.services.slice(0, MAX_SERVICES);
    if (parsed.services.length > MAX_SERVICES) warnings.push(`Only the first ${MAX_SERVICES} services fit in the form; ${parsed.services.length - MAX_SERVICES} extra line(s) were left out.`);
    const rows = Array.from({ length: MAX_SERVICES }, (_, i) => {
      const s = take[i];
      return s
        ? { id: "", name: s.name, also: "", price: String(s.priceInr), minutes: String(s.minutes) }
        : { id: "", name: "", also: "", price: "", minutes: "30" };
    });
    draft.form = { ...draft.form, services: rows };
    return { ok: true, imported: take.length, skipped: parsed.skipped, warnings };
  }
  if (kind === "orders") {
    const parsed = parseMenuText(raw);
    if (parsed.orders.length === 0) return { ok: false, imported: 0, skipped: parsed.skipped, warnings: ["No valid menu items were found to import."] };
    const take = parsed.orders.slice(0, MAX_ITEMS);
    if (parsed.orders.length > MAX_ITEMS) warnings.push(`Only the first ${MAX_ITEMS} menu items fit in the form; ${parsed.orders.length - MAX_ITEMS} extra line(s) were left out.`);
    const orders = (draft as unknown as { orders: OrdersForm }).orders;
    orders.menu = take.map((i) => `${i.name}, ${i.priceInr}, ${i.dailyStock}`).join("\n");
    return { ok: true, imported: take.length, skipped: parsed.skipped, warnings };
  }
  // fees
  const parsed = parseStudentsCsv(raw);
  if (parsed.students.length === 0) return { ok: false, imported: 0, skipped: parsed.skipped, warnings: ["No valid student rows were found to import."] };
  const fees = (draft as unknown as { fees: FeesForm }).fees;
  const takeStudents = parsed.students.slice(0, MAX_STUDENTS);
  if (parsed.students.length > MAX_STUDENTS) warnings.push(`Only the first ${MAX_STUDENTS} students fit in the form; ${parsed.students.length - MAX_STUDENTS} extra row(s) were left out.`);
  // Merge discovered batches into existing non-empty batch rows without overwriting already-typed fees.
  const existing = fees.batches.filter((b) => b.name.trim() !== "");
  const byName = new Map(existing.map((b) => [b.name.trim().toLowerCase(), b]));
  for (const b of parsed.batches) {
    const found = byName.get(b.name.toLowerCase());
    if (found) {
      if (found.fee.trim() === "" && b.fee !== "") found.fee = b.fee;
    } else if (existing.length < MAX_BATCHES) {
      const added = { name: b.name, fee: b.fee };
      existing.push(added);
      byName.set(b.name.toLowerCase(), added);
    } else {
      warnings.push(`Batch "${b.name}" could not be added because the form holds at most ${MAX_BATCHES} batches.`);
    }
  }
  const paddedBatches = Array.from({ length: MAX_BATCHES }, (_, i) => existing[i] ?? { name: "", fee: "" });
  fees.batches = paddedBatches;
  fees.students = takeStudents.map((s) => `${s.name}, ${s.phone}, ${s.batch}`).join("\n");
  if (paddedBatches.some((b) => b.name !== "" && b.fee === "")) {
    warnings.push("Check the monthly fee for each imported batch before continuing.");
  }
  return { ok: true, imported: takeStudents.length, skipped: parsed.skipped, warnings };
}
