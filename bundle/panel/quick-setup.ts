/**
 * Quick Setup (3 Steps) domain model, top functional shop presets, validation,
 * and plain-language rule summaries for local Operators.
 *
 * Design principles:
 * - Zero new runtime/Guard semantics: every Quick Setup preset compiles down to
 *   the exact same `Draft`, `settings.json`, `runtime.json`, `pathway.lock`,
 *   and write-only `secrets-inbox` flow used by the classic 6-step wizard.
 * - Top 6 functional shop presets are highlighted first with sensible defaults
 *   so Operators only fill Shop Name, Owner Phone/WhatsApp, Payment Method
 *   (UPI or Razorpay), and 2–3 plain limits on Step 1.
 * - Write-only secret handling: secrets are validated via `checkSecret` and
 *   returned only in `secrets` for `inbox.put`; they are never placed back on
 *   the `Draft` or rendered into HTML.
 */
import { formatInr } from "../../modules/language/format.ts";
import type { Language } from "../../modules/language/languages.ts";
import { PERSONALITIES } from "../../modules/assistant/personality.ts";
import { DEFAULT_PROVIDER, providerById } from "../../modules/payments/providers/index.ts";
import { GUPSHUP_APP_NAME, GUPSHUP_SELFSERVE_APP_ID } from "../../modules/messaging/gupshup-selfserve.ts";
import { META_WABA_ID } from "../../modules/messaging/providers.ts";
import { MAX_SERVICES } from "../../templates/commerce/bookings/demo/personalise.ts";
import { newCharacterDraft } from "./character.ts";
import { webhookUrlFor } from "./config.ts";
import type { PanelConfig } from "./config.ts";
import type { SecretName } from "./contract.ts";
import type { StoredChecks } from "./golive.ts";
import { applyPreset } from "./presets.ts";
import type { Preset } from "./presets.ts";
import { checkSecret } from "./secrets.ts";
import { digitsOf, newDraft, normalizePhone, paymentModuleOf, upiProblems } from "./setup.ts";
import type { AccountsResult, Body, Draft, SecretToWrite } from "./setup.ts";
import { setupOf } from "./setups.ts";
import type { ShopMeta } from "./shops.ts";
import type { Template } from "./templates.ts";
import { validateUpiId } from "./upi-validate.ts";
import { waWords } from "./wa-templates.ts";
import type { Words } from "./words.ts";

/** Identifier for each of the 6 highlighted functional shop presets in Quick Setup. */
export type QuickPresetId =
  | "invoice-followup"
  | "repair-job-card"
  | "enrolment-access-desk"
  | "bookings-deposits"
  | "bakery-orders"
  | "tuition-fees";

/** One plain-language numeric limit input displayed on Quick Setup Step 1. */
export interface QuickLimitField {
  /** Form field name submitted on Step 1 (`limit_<key>`). */
  name: string;
  /** Short plain-language label shown to the Operator. */
  label: string;
  /** Short helper line explaining how Guard enforces this limit. */
  help: string;
  /** Default value prefilled when starting from this preset. */
  defaultValue: string;
  /** Current value read from the draft (falls back to `defaultValue`). */
  value: string;
}

/** One happy-path rule and one blocked/held safety limit shown on Quick Setup Step 3. */
export interface QuickRuleChecks {
  /** Example action that passes every limit cleanly. */
  happy: string;
  /** Example action that Guard blocks or holds for owner approval. */
  blocked: string;
}

/** Status summary rendered at the top of Quick Setup Step 2 (WhatsApp & test ping). */
export interface WhatsAppStatus {
  code: "web-only" | "connected" | "credentials-saved" | "needs-check" | "incomplete";
  label: string;
  detail: string;
}

/** Definition of one top-level functional shop preset in Quick Setup (3 Steps). */
export interface QuickPreset {
  id: QuickPresetId;
  /** Plain functional name shown first on New Shop and Quick Setup Step 1. */
  title: string;
  /** One-sentence description of what the shop desk handles. */
  tagline: string;
  /** Compact summary of the smart preset defaults applied automatically. */
  defaultsSummary: string;
  /** Underlying panel template id (`fees`, `bookings`, `orders`). */
  template: "fees" | "bookings" | "orders";
  /** Optional preset id from `bundle/panel/presets/` to prefill from. */
  panelPresetId?: string;
  /** Optional template variant label for clarity and Advanced-drawer hints. */
  variant?: "invoices" | "classes" | "repair-job-card";
  /** True when the underlying template requires at least one initial student/learner line. */
  needsFirstLearner?: boolean;
  /** Plain label for the initial learner/student input when `needsFirstLearner` is true. */
  firstLearnerLabel?: string;
  /** Plain helper example for the initial learner/student input. */
  firstLearnerHelp?: string;
  /** Apply preset-specific smart defaults onto a newly created draft. */
  applyDefaults(draft: Draft, lang: Language, panelPresets: readonly Preset[]): void;
  /** Read the 2–3 plain limit fields and their current draft values for Step 1. */
  limitFields(draft: Draft): QuickLimitField[];
  /** Validate and apply the 2–3 plain limits from Step 1 form input into the draft. */
  applyLimits(draft: Draft, body: Body, problems: string[]): void;
  /** Build the 1 happy check + 1 blocked/held check summary for Step 3. */
  ruleChecks(draft: Draft): QuickRuleChecks;
}

const WHOLE = /^\d{1,9}$/u;
const text = (v: string | undefined, max = 120) => (v ?? "").trim().slice(0, max);
const cleanMoney = (v: string | undefined, max = 12) => text(v, max).replace(/[₹,\s]/gu, "");
const inr = (v: string, fallback: number) => formatInr(WHOLE.test(v) ? Number(v) : fallback);

/** Parse a compact "Name, Phone" learner line into normalized parts. */
export function parseFirstLearner(raw: string): { name: string; phone: string } | undefined {
  const parts = raw.split(",").map((p) => p.trim());
  if (parts.length < 2 || parts[0] === "") return undefined;
  const phone = normalizePhone(parts.slice(1).join(" "));
  if (!phone) return undefined;
  return { name: parts[0].slice(0, 60), phone };
}

/**
 * The 6 highlighted functional shop presets ordered by everyday Operator demand:
 * Invoice Follow-Up, Repair & Alteration Job Card, Enrolment & Access Desk,
 * Bookings & Deposits, Bakery Orders, and Tuition Fees.
 */
export const QUICK_SETUP_PRESETS: readonly QuickPreset[] = [
  {
    id: "invoice-followup",
    title: "Invoice Follow-Up",
    tagline: "Chase open B2B bills with owner-approved reminder batches and payment tracking.",
    defaultsSummary: "15-day due terms, reminders on days -3, 0, +5, +10 at 10:00, batch approval required.",
    template: "fees",
    panelPresetId: "distributor-invoices",
    variant: "invoices",
    applyDefaults(draft, lang, panelPresets) {
      const preset = panelPresets.find((p) => p.id === "distributor-invoices");
      if (preset) applyPreset(draft, preset, lang);
      const fees = (draft as unknown as Record<string, any>).fees;
      if (fees?.invoices) fees.invoices.deliveryMode = "manual";
    },
    limitFields(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      const inv = fees.invoices ?? {};
      return [
        {
          name: "limit_maxInvoice",
          label: "Max single bill amount (₹)",
          help: "Guard refuses payment links above this rupee amount.",
          defaultValue: "500000",
          value: String(inv.maxInvoice ?? "500000"),
        },
        {
          name: "limit_dueDays",
          label: "Default payment due days",
          help: "Days from invoice date before a bill becomes overdue (0–180).",
          defaultValue: "15",
          value: String(inv.dueDays ?? "15"),
        },
        {
          name: "limit_refund",
          label: "Refund approval limit (₹)",
          help: "Overpayment refunds above this wait for the owner's approval.",
          defaultValue: "500",
          value: String(fees.refund ?? "500"),
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const fees = (draft as unknown as Record<string, any>).fees;
      if (!fees?.invoices) return;
      const maxInvoice = cleanMoney(body.limit_maxInvoice, 12);
      const dueDays = text(body.limit_dueDays, 4);
      const refund = cleanMoney(body.limit_refund, 9);
      if (!WHOLE.test(maxInvoice) || Number(maxInvoice) < 1 || Number(maxInvoice) > 10_000_000) {
        problems.push("Max single bill amount must be whole rupees between 1 and 1,00,00,000.");
      }
      if (!WHOLE.test(dueDays) || Number(dueDays) > 180) {
        problems.push("Default payment due days must be a whole number from 0 to 180.");
      }
      if (!WHOLE.test(refund) || Number(refund) > 1_000_000) {
        problems.push("Refund approval limit must be whole rupees from 0 to 10,00,000.");
      }
      fees.invoices.maxInvoice = maxInvoice || fees.invoices.maxInvoice;
      fees.invoices.dueDays = dueDays || fees.invoices.dueDays;
      fees.refund = refund || fees.refund;
    },
    ruleChecks(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      const inv = fees.invoices ?? {};
      const maxAmt = inr(String(inv.maxInvoice ?? "500000"), 500_000);
      const refundAmt = inr(String(fees.refund ?? "500"), 500);
      return {
        happy: `Owner approves today's batch and reminders go out for open bills up to ${maxAmt} with exact balance.`,
        blocked: `Paid, disputed, or STOP accounts are blocked from reminders; buyer "I paid" texts never clear balance; refunds above ${refundAmt} are held for owner approval.`,
      };
    },
  },
  {
    id: "repair-job-card",
    title: "Repair & Alteration Job Card",
    tagline: "Book repair visits or alteration drop-offs with fixed inspection charges and deposit rules.",
    defaultsSummary: "Visit/Inspection ₹250 (30m), Standard Repair ₹800 (60m), Alteration ₹400 (45m), Mon–Sat 09:30–19:30.",
    template: "bookings",
    variant: "repair-job-card",
    applyDefaults(draft) {
      const defaults = [
        { id: "", name: "Visit & Inspection", also: "visit, checkup, inspection", price: "250", minutes: "30" },
        { id: "", name: "Standard Repair", also: "repair, service, fix", price: "800", minutes: "60" },
        { id: "", name: "Garment Alteration", also: "alteration, stitching, tailoring", price: "400", minutes: "45" },
      ];
      draft.form.services = [
        ...defaults,
        ...Array.from({ length: Math.max(0, MAX_SERVICES - defaults.length) }, () => ({ id: "", name: "", also: "", price: "", minutes: "30" })),
      ];
      draft.form.deposit = "200";
      draft.windowHours = "12";
      draft.form.opens = "09:30";
      draft.form.closes = "19:30";
      draft.form.days = [false, true, true, true, true, true, true];
      draft.form.capacity = "2";
      draft.trade = { typed: "Repair & Alteration Job Card" };
      draft.suggestCharacter = { personality: "brief", paint: "blue" };
    },
    limitFields(draft) {
      return [
        {
          name: "limit_deposit",
          label: "Job / visit deposit (₹)",
          help: "Collected to lock a visit or job slot (must not exceed the lowest service price).",
          defaultValue: "200",
          value: draft.form.deposit || "200",
        },
        {
          name: "limit_window",
          label: "Free cancellation window (hours)",
          help: "Hours before the scheduled slot a customer can cancel for a deposit refund (0–720).",
          defaultValue: "12",
          value: draft.windowHours || "12",
        },
        {
          name: "limit_capacity",
          label: "Parallel jobs / technicians",
          help: "Maximum bookings allowed in the same time slot (1–50).",
          defaultValue: "2",
          value: draft.form.capacity || "2",
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const deposit = cleanMoney(body.limit_deposit, 9);
      const windowHours = text(body.limit_window, 4);
      const capacity = text(body.limit_capacity, 3) || "2";
      const prices = draft.form.services.filter((r) => WHOLE.test(r.price)).map((r) => Number(r.price));
      const cheapest = prices.length > 0 ? Math.min(...prices) : undefined;
      if (!WHOLE.test(deposit) || Number(deposit) < 1) {
        problems.push("Job / visit deposit must be whole rupees above 0.");
      } else if (cheapest !== undefined && Number(deposit) > cheapest) {
        problems.push(`Job / visit deposit (${formatInr(Number(deposit))}) cannot exceed the lowest listed job price (${formatInr(cheapest)}).`);
      }
      if (!/^\d{1,3}$/u.test(windowHours) || Number(windowHours) > 720) {
        problems.push("Free cancellation window must be whole hours from 0 to 720.");
      }
      if (!WHOLE.test(capacity) || Number(capacity) < 1 || Number(capacity) > 50) {
        problems.push("Parallel jobs / technicians must be a whole number from 1 to 50.");
      }
      draft.form = { ...draft.form, deposit: deposit || draft.form.deposit, capacity };
      draft.windowHours = windowHours || draft.windowHours;
    },
    ruleChecks(draft) {
      const dep = inr(draft.form.deposit || "200", 200);
      const hrs = draft.windowHours || "12";
      return {
        happy: `Customer books an open repair or alteration slot within working hours and pays the exact ${dep} deposit.`,
        blocked: `Booking outside open hours, double-booking a full slot, or refunding above ${dep} (or within ${hrs}h) is blocked or held for owner approval.`,
      };
    },
  },
  {
    id: "enrolment-access-desk",
    title: "Enrolment & Access Desk",
    tagline: "Manage cohort seats, monthly access fees, and payment-gated class links.",
    defaultsSummary: "Starter Cohort ₹2,500, Weekend Workshop ₹1,500, Mon/Wed 18:00 schedule, unpaid dues hold class links.",
    template: "fees",
    variant: "classes",
    needsFirstLearner: true,
    firstLearnerLabel: "First learner (Name, Phone)",
    firstLearnerHelp: "One real learner to start the roster, e.g. Aarav Sharma, 98111 11111 (add the full roster anytime in Advanced settings).",
    applyDefaults(draft) {
      const fees = (draft as unknown as Record<string, any>).fees;
      if (!fees) return;
      fees.batches[0] = { name: "Starter Cohort", fee: "2500" };
      fees.batches[1] = { name: "Weekend Workshop", fee: "1500" };
      fees.dueDay = "5";
      fees.graceDays = "5";
      fees.lateFee = "0";
      fees.refund = "500";
      fees.timetable = "Starter Cohort, Mon, 18:00, 60\nStarter Cohort, Wed, 18:00, 60\nWeekend Workshop, Sat, 11:00, 90";
      fees.oldDuesStopLink = true;
      draft.trade = { typed: "Enrolment & Access Desk" };
      draft.suggestCharacter = { personality: "warm", paint: "green" };
    },
    limitFields(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      const fee0 = fees.batches?.[0]?.fee || "2500";
      return [
        {
          name: "limit_batchFee",
          label: "Primary cohort fee (₹)",
          help: "Fee charged for the Starter Cohort batch (whole rupees).",
          defaultValue: "2500",
          value: String(fee0),
        },
        {
          name: "limit_dueDay",
          label: "Monthly due day (1–28)",
          help: "Day of the month cohort fees fall due.",
          defaultValue: "5",
          value: String(fees.dueDay ?? "5"),
        },
        {
          name: "limit_refund",
          label: "Refund approval limit (₹)",
          help: "Refunds above this rupee amount wait for owner approval.",
          defaultValue: "500",
          value: String(fees.refund ?? "500"),
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const fees = (draft as unknown as Record<string, any>).fees;
      if (!fees) return;
      const batchFee = cleanMoney(body.limit_batchFee, 9);
      const dueDay = text(body.limit_dueDay, 3);
      const refund = cleanMoney(body.limit_refund, 9);
      if (!WHOLE.test(batchFee) || Number(batchFee) < 1 || Number(batchFee) > 1_000_000) {
        problems.push("Primary cohort fee must be whole rupees between 1 and 10,00,000.");
      } else {
        fees.batches[0] = { name: fees.batches[0]?.name || "Starter Cohort", fee: batchFee };
      }
      if (!WHOLE.test(dueDay) || Number(dueDay) < 1 || Number(dueDay) > 28) {
        problems.push("Monthly due day must be a whole number from 1 to 28.");
      }
      if (!WHOLE.test(refund) || Number(refund) > 1_000_000) {
        problems.push("Refund approval limit must be whole rupees from 0 to 10,00,000.");
      }
      fees.dueDay = dueDay || fees.dueDay;
      fees.refund = refund || fees.refund;
    },
    ruleChecks(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      const feeAmt = inr(String(fees.batches?.[0]?.fee ?? "2500"), 2500);
      const refundAmt = inr(String(fees.refund ?? "500"), 500);
      return {
        happy: `Verified payment of ${feeAmt} marks the learner enrolled and allows cohort reminders and class access.`,
        blocked: `Unpaid learners or "I paid" screenshots never unlock access links; refunds above ${refundAmt} wait for owner approval.`,
      };
    },
  },
  {
    id: "bookings-deposits",
    title: "Bookings & Deposits",
    tagline: "Take appointments for salons, clinics, or studios with slot locks and deposits.",
    defaultsSummary: "Haircut ₹300, Facial ₹800, Hair spa ₹1,200, Manicure ₹500; Mon–Sat 10:00–20:00, ₹100 deposit.",
    template: "bookings",
    panelPresetId: "salon",
    applyDefaults(draft, lang, panelPresets) {
      const preset = panelPresets.find((p) => p.id === "salon");
      if (preset) applyPreset(draft, preset, lang);
    },
    limitFields(draft) {
      return [
        {
          name: "limit_deposit",
          label: "Booking deposit (₹)",
          help: "Exact deposit collected per booking (at most the lowest service price).",
          defaultValue: "100",
          value: draft.form.deposit || "100",
        },
        {
          name: "limit_window",
          label: "Free cancellation window (hours)",
          help: "Hours before the booking a customer can cancel without losing the deposit.",
          defaultValue: "12",
          value: draft.windowHours || "12",
        },
        {
          name: "limit_capacity",
          label: "Simultaneous chairs / slots",
          help: "How many bookings can run at the same time (1–50).",
          defaultValue: "2",
          value: draft.form.capacity || "2",
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const deposit = cleanMoney(body.limit_deposit, 9);
      const windowHours = text(body.limit_window, 4);
      const capacity = text(body.limit_capacity, 3) || "2";
      const prices = draft.form.services.filter((r) => WHOLE.test(r.price)).map((r) => Number(r.price));
      const cheapest = prices.length > 0 ? Math.min(...prices) : undefined;
      if (!WHOLE.test(deposit) || Number(deposit) < 1) {
        problems.push("Booking deposit must be whole rupees above 0.");
      } else if (cheapest !== undefined && Number(deposit) > cheapest) {
        problems.push(`Booking deposit (${formatInr(Number(deposit))}) cannot exceed the cheapest service (${formatInr(cheapest)}).`);
      }
      if (!/^\d{1,3}$/u.test(windowHours) || Number(windowHours) > 720) {
        problems.push("Free cancellation window must be whole hours from 0 to 720.");
      }
      if (!WHOLE.test(capacity) || Number(capacity) < 1 || Number(capacity) > 50) {
        problems.push("Simultaneous chairs / slots must be a whole number from 1 to 50.");
      }
      draft.form = { ...draft.form, deposit: deposit || draft.form.deposit, capacity };
      draft.windowHours = windowHours || draft.windowHours;
    },
    ruleChecks(draft) {
      const dep = inr(draft.form.deposit || "100", 100);
      const hrs = draft.windowHours || "12";
      return {
        happy: `Customer books an open slot within shop hours and pays the exact ${dep} deposit.`,
        blocked: `Double-booked slots, bookings outside shop hours, or refunds above ${dep} (or within ${hrs}h) are refused or held for owner approval.`,
      };
    },
  },
  {
    id: "bakery-orders",
    title: "Bakery Orders",
    tagline: "Pre-orders for cakes, sweets, and home kitchens with daily stock caps and pickup slots.",
    defaultsSummary: "Cake 1 kg ₹800, Cupcakes ₹300, Cookies ₹200; morning & evening pickup, 1-day 18:00 cutoff, 50% advance.",
    template: "orders",
    panelPresetId: "bakery",
    applyDefaults(draft, lang, panelPresets) {
      const preset = panelPresets.find((p) => p.id === "bakery");
      if (preset) applyPreset(draft, preset, lang);
    },
    limitFields(draft) {
      const orders = (draft as unknown as Record<string, any>).orders ?? {};
      return [
        {
          name: "limit_advancePercent",
          label: "Advance payment (%)",
          help: "Percentage of the order collected upfront before baking starts (1–99).",
          defaultValue: "50",
          value: String(orders.advancePercent ?? "50"),
        },
        {
          name: "limit_maxItems",
          label: "Max items per order",
          help: "Caps bulk orders so daily kitchen capacity is never exceeded (1–100).",
          defaultValue: "5",
          value: String(orders.maxItems ?? "5"),
        },
        {
          name: "limit_refund",
          label: "Refund approval limit (₹)",
          help: "Refunds above this amount wait for owner approval.",
          defaultValue: "300",
          value: String(orders.refund ?? "300"),
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const orders = (draft as unknown as Record<string, any>).orders;
      if (!orders) return;
      const advancePercent = text(body.limit_advancePercent, 3);
      const maxItems = text(body.limit_maxItems, 4);
      const refund = cleanMoney(body.limit_refund, 9);
      if (!WHOLE.test(advancePercent) || Number(advancePercent) < 1 || Number(advancePercent) > 99) {
        problems.push("Advance payment percentage must be a whole number from 1 to 99.");
      }
      if (!WHOLE.test(maxItems) || Number(maxItems) < 1 || Number(maxItems) > 100) {
        problems.push("Max items per order must be a whole number from 1 to 100.");
      }
      if (!WHOLE.test(refund) || Number(refund) > 1_000_000) {
        problems.push("Refund approval limit must be whole rupees from 0 to 10,00,000.");
      }
      orders.advanceMode = "part";
      orders.advancePercent = advancePercent || orders.advancePercent;
      orders.maxItems = maxItems || orders.maxItems;
      orders.refund = refund || orders.refund;
    },
    ruleChecks(draft) {
      const orders = (draft as unknown as Record<string, any>).orders ?? {};
      const pct = orders.advancePercent || "50";
      const maxItems = orders.maxItems || "5";
      const refundAmt = inr(String(orders.refund ?? "300"), 300);
      return {
        happy: `Pre-order within daily stock and before cutoff locks a pickup slot with ${pct}% advance.`,
        blocked: `Orders above ${maxItems} items, past cutoff, out of stock, or refunds above ${refundAmt} are refused or held for owner approval.`,
      };
    },
  },
  {
    id: "tuition-fees",
    title: "Tuition Fees",
    tagline: "Monthly class fee reminders, late-fee rules, and parent payment receipts.",
    defaultsSummary: "Class 8 ₹1,200, Class 9 ₹1,500, Class 10 ₹1,800; Mon–Sat timetable, due 5th, 5-day grace.",
    template: "fees",
    panelPresetId: "tuition",
    variant: "classes",
    needsFirstLearner: true,
    firstLearnerLabel: "First student (Name, Parent Phone)",
    firstLearnerHelp: "One real student to start the roster, e.g. Aarav Sharma, 98111 11111 (import CSV anytime in Advanced settings).",
    applyDefaults(draft, lang, panelPresets) {
      const preset = panelPresets.find((p) => p.id === "tuition");
      if (preset) applyPreset(draft, preset, lang);
    },
    limitFields(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      return [
        {
          name: "limit_dueDay",
          label: "Monthly due day (1–28)",
          help: "Day of each month when tuition fees are due.",
          defaultValue: "5",
          value: String(fees.dueDay ?? "5"),
        },
        {
          name: "limit_lateFee",
          label: "Late fee after grace period (₹)",
          help: "Added once the grace period ends (0 up to the lowest batch fee).",
          defaultValue: "100",
          value: String(fees.lateFee ?? "100"),
        },
        {
          name: "limit_refund",
          label: "Refund approval limit (₹)",
          help: "Fee refunds above this amount wait for owner approval.",
          defaultValue: "500",
          value: String(fees.refund ?? "500"),
        },
      ];
    },
    applyLimits(draft, body, problems) {
      const fees = (draft as unknown as Record<string, any>).fees;
      if (!fees) return;
      const dueDay = text(body.limit_dueDay, 3);
      const lateFee = cleanMoney(body.limit_lateFee, 9);
      const refund = cleanMoney(body.limit_refund, 9);
      const cheapest = Math.min(
        ...((fees.batches ?? []) as { fee: string }[]).filter((b) => WHOLE.test(b.fee) && Number(b.fee) >= 1).map((b) => Number(b.fee)),
        1_000_000,
      );
      if (!WHOLE.test(dueDay) || Number(dueDay) < 1 || Number(dueDay) > 28) {
        problems.push("Monthly due day must be a whole number from 1 to 28.");
      }
      if (!WHOLE.test(lateFee) || Number(lateFee) > cheapest) {
        problems.push(`Late fee must be whole rupees from 0 to ${formatInr(cheapest)}.`);
      }
      if (!WHOLE.test(refund) || Number(refund) > 1_000_000) {
        problems.push("Refund approval limit must be whole rupees from 0 to 10,00,000.");
      }
      fees.dueDay = dueDay || fees.dueDay;
      fees.lateFee = lateFee || fees.lateFee;
      fees.refund = refund || fees.refund;
    },
    ruleChecks(draft) {
      const fees = (draft as unknown as Record<string, any>).fees ?? {};
      const dueDay = fees.dueDay || "5";
      const refundAmt = inr(String(fees.refund ?? "500"), 500);
      return {
        happy: `Monthly fee reminder goes out around day ${dueDay} and stops automatically once payment is verified.`,
        blocked: `Fee waivers above limit or refunds above ${refundAmt} are held for owner approval; duplicate payment reminders are blocked.`,
      };
    },
  },
];

/** Look up a Quick Setup preset by id; returns undefined for unknown ids. */
export const quickPresetById = (id: string | undefined): QuickPreset | undefined =>
  QUICK_SETUP_PRESETS.find((p) => p.id === id);

/** Default Quick Setup preset when no `?preset=` query parameter is provided. */
export const defaultQuickPreset = (): QuickPreset => QUICK_SETUP_PRESETS[0];

/**
 * Create a new `Draft` pre-populated with a Quick Setup preset's smart defaults.
 * Starts in Web + UPI mode (`whatsapp.none = true`) so the shop can launch
 * immediately or connect WhatsApp on Step 2.
 */
export function newQuickDraft(o: {
  id: string;
  accountId: string;
  quickPreset: QuickPreset;
  template: Template;
  example: any;
  panelPresets: readonly Preset[];
  lang: Language;
  now: string;
}): Draft {
  const own = setupOf(o.template.setup);
  const draft = own
    ? own.newDraft(o.id, o.accountId, o.template, o.example, o.now)
    : newDraft(o.id, o.accountId, o.template, o.example, o.now);
  o.quickPreset.applyDefaults(draft, o.lang, o.panelPresets);
  draft.primaryLanguage = o.lang;
  draft.ownerLanguage = o.lang;
  draft.otherLanguages = o.lang === "en" ? [] : ["en"];
  draft.whatsapp = { businessNumber: "", numberId: "", none: true };
  draft.quickSetup = { presetId: o.quickPreset.id };
  return draft;
}

/**
 * Validate and apply Quick Setup Step 1 (Shop Name, Owner Phone/WhatsApp,
 * Payment Method UPI or Razorpay, 2–3 plain limits, optional First Learner,
 * and optional Advanced drawer overrides).
 *
 * Payment secrets are validated via `checkSecret` and returned only in
 * `secrets` so the caller can write them write-only to `secrets-inbox/`.
 */
export function applyQuickStep1(
  draft: Draft,
  quickPreset: QuickPreset,
  body: Body,
  meta: ShopMeta,
  w: Words,
  lang: Language = "en",
): AccountsResult {
  const problems: string[] = [];
  const secrets: SecretToWrite[] = [];

  // 1. Shop Name
  const name = text(body.name, 80);
  if (name === "") problems.push(w.setup.problems.nameEmpty);
  draft.form = { ...draft.form, name };

  // 2. Owner Phone / WhatsApp (optional for Web+UPI-only shops, validated strictly when typed)
  const rawOwner = text(body.ownerNumber, 30);
  if (rawOwner !== "") {
    const phone = normalizePhone(rawOwner);
    if (!phone) problems.push(w.setup.problems.ownerNumberBad);
    else if (draft.whatsapp.businessNumber && digitsOf(phone) === digitsOf(draft.whatsapp.businessNumber)) {
      problems.push(w.setup.problems.sameNumber);
    }
    draft.ownerNumber = phone ?? rawOwner;
  } else {
    draft.ownerNumber = "";
  }

  // 3. Payment method (UPI default, or Razorpay / registered gateway)
  const chosen = providerById(String(body.payMod ?? ""));
  const module = chosen?.gateway ? chosen : DEFAULT_PROVIDER;
  const beforePay = draft.payment;
  draft.payment = {
    module: module.id,
    upiId: body.upiId === undefined ? beforePay?.upiId ?? "" : text(body.upiId, 80),
    payee: body.upiPayee === undefined ? beforePay?.payee ?? "" : text(body.upiPayee, 80),
  };
  if (!module.gateway) {
    // Default payee name to Shop Name when the Operator left payee blank to reduce typing.
    if (draft.payment.payee === "" && name !== "") draft.payment.payee = name;
    problems.push(...upiProblems(draft.payment.upiId, draft.payment.payee, w));
    const upiCheck = validateUpiId(draft.payment.upiId);
    if (!upiCheck.valid && upiCheck.error && problems.length === 0) problems.push(upiCheck.error);
    draft.upiWarnings = upiCheck.valid && upiCheck.warnings.length > 0 ? upiCheck.warnings : undefined;
  } else {
    draft.upiWarnings = undefined;
    const setup = module.gateway.setup;
    const gwWords = setup.words[lang];
    const mode = text(body.gwMode, 5) || "live";
    const keyId = text(body.gwKeyId, 60);
    if (mode !== "live" && mode !== "test") problems.push(w.setup.problems.modeBad);
    if (!setup.keyId.test(keyId)) problems.push(gwWords.accounts.keyIdBad);
    else if ((mode === "live" || mode === "test") && setup.modeOf(keyId) !== mode) problems.push(gwWords.checks.wrongMode);
    draft.gateway = { mode: mode === "test" ? "test" : "live", keyId };

    const keySecret = (body.gwKeySecret ?? "").trim();
    const keyChanged = meta.gateway?.keyId !== keyId || meta.gateway?.provider !== module.id;
    if (keySecret === "" && (keyChanged || meta.receipts[setup.secrets.key] === undefined)) {
      problems.push(w.setup.problems.secretMissing(gwWords.accounts.keySecret));
    } else if (keySecret !== "" && setup.keyId.test(keyId)) {
      const checked = checkSecret(setup.secrets.key, `${keyId}:${keySecret}`);
      if (checked.ok) secrets.push({ name: setup.secrets.key, text: checked.text });
      else problems.push(w.setup.problems.secretShape(gwWords.accounts.keySecret));
    }

    const webhook = (body.gwWebhook ?? "").trim();
    if (webhook === "") {
      if (meta.receipts[setup.secrets.webhook] === undefined) {
        problems.push(w.setup.problems.secretMissing(gwWords.accounts.webhookSecret));
      }
    } else {
      const checked = checkSecret(setup.secrets.webhook, webhook);
      if (checked.ok) secrets.push({ name: setup.secrets.webhook, text: checked.text });
      else problems.push(w.setup.problems.secretShape(gwWords.accounts.webhookSecret));
    }
  }

  // 4. Preset-specific 2–3 plain limits
  quickPreset.applyLimits(draft, body, problems);

  // 5. Initial learner/student line when required by class-based Fees presets
  if (quickPreset.needsFirstLearner) {
    const rawLearner = text(body.firstLearner, 120);
    draft.quickSetup = { presetId: quickPreset.id, firstLearner: rawLearner };
    const parsed = parseFirstLearner(rawLearner);
    if (!parsed) {
      problems.push("Add one first student/learner as: Name, Phone (for example: Aarav Sharma, 98111 11111).");
    } else if (draft.ownerNumber && digitsOf(parsed.phone) === digitsOf(draft.ownerNumber)) {
      problems.push("The student/learner's phone number must be different from the owner's number.");
    } else {
      const fees = (draft as unknown as Record<string, any>).fees;
      const firstBatch = fees?.batches?.[0]?.name || "Class 8";
      if (fees && (!fees.students || fees.students.trim() === "" || draft.quickSetup.firstLearner !== undefined)) {
        fees.students = `${parsed.name}, ${parsed.phone}, ${firstBatch}`;
      }
    }
  } else {
    draft.quickSetup = { presetId: quickPreset.id };
  }

  // 6. Optional Advanced-drawer fields (character personality/name, expected monthly volume)
  const advName = text(body.advCharacterName, 24);
  const advPersonality = text(body.advPersonality, 16);
  if (advName !== "" || (advPersonality !== "" && (PERSONALITIES as readonly string[]).includes(advPersonality))) {
    const ch = draft.character ?? newCharacterDraft(draft.shopId ?? "shop", draft.suggestCharacter);
    if (advName !== "") ch.name = advName;
    if ((PERSONALITIES as readonly string[]).includes(advPersonality)) {
      ch.personality = advPersonality as typeof ch.personality;
    }
    ch.chosen = true;
    draft.character = ch;
  }
  const expected = text(body.expectedBookings, 6);
  if (expected !== "") {
    if (!WHOLE.test(expected)) problems.push(w.setup.problems.expectedBad);
    else draft.expectedBookings = expected;
  }

  return { problems, secrets };
}

/**
 * Validate and apply Quick Setup Step 2 (Connect WhatsApp & test ping).
 * Supports three plain choices:
 * - `none`: Web + UPI only (skip WhatsApp for now; sets invoices `deliveryMode = "manual"`)
 * - `gupshup-selfserve`: Shop's own Gupshup account (write-only API key + callback secret word)
 * - `meta`: Meta Cloud API direct (write-only permanent token + app secret)
 *
 * Preserves the strict zero-secret-in-HTML invariant: secrets are checked via
 * `checkSecret` and returned only in `secrets` for `inbox.put`.
 */
export function applyQuickStep2(
  draft: Draft,
  body: Body,
  meta: ShopMeta,
  w: Words,
  lang: Language = "en",
): AccountsResult {
  const problems: string[] = [];
  const secrets: SecretToWrite[] = [];
  const label = w.setup.accounts;
  const s = w.setup.problems;

  const take = (name: SecretName, value: string | undefined, what: string) => {
    const v = (value ?? "").trim();
    if (v === "") {
      if (meta.receipts[name] === undefined) problems.push(s.secretMissing(what));
      return;
    }
    const checked = checkSecret(name, v);
    if (!checked.ok) {
      problems.push(s.secretShape(what));
      return;
    }
    secrets.push({ name, text: checked.text });
  };

  const mode = text(body.waMode, 24) || "none";
  if (mode === "none") {
    draft.whatsapp = { businessNumber: "", numberId: "", none: true };
    const inv = (draft as unknown as { fees?: { invoices?: { deliveryMode?: string } } }).fees?.invoices;
    if (inv) inv.deliveryMode = "manual";
    return { problems, secrets };
  }

  // Connecting WhatsApp requires an owner phone number so approval requests reach the owner.
  const typedOwner = text(body.ownerNumber, 30);
  if (typedOwner !== "") {
    const normOwner = normalizePhone(typedOwner);
    if (!normOwner) problems.push(s.ownerNumberBad);
    else draft.ownerNumber = normOwner;
  }
  if (draft.ownerNumber === "") problems.push(s.ownerNumberBad);

  const business = normalizePhone(text(body.waNumber, 30));
  if (!business) problems.push(s.businessNumberBad);
  else if (draft.ownerNumber && digitsOf(business) === digitsOf(draft.ownerNumber)) problems.push(s.sameNumber);

  if (mode === "gupshup-selfserve") {
    const appName = text(body.waAppName, 64);
    if (!GUPSHUP_APP_NAME.test(appName)) problems.push(s.appNameBad);
    const appId = text(body.waAppId, 64);
    if (appId !== "" && !GUPSHUP_SELFSERVE_APP_ID.test(appId)) problems.push(waWords(lang).setup.appIdBad);
    draft.whatsapp = {
      businessNumber: business ?? text(body.waNumber, 30),
      numberId: business ? digitsOf(business) : "",
      provider: "gupshup-selfserve",
      appName,
      ...(appId ? { appId } : {}),
    };
    take("gupshup_apikey", body.waApiKey, label.whatsapp.selfServe.apiKey);
    take("whatsapp_path_token", body.waPathToken, label.whatsapp.selfServe.pathToken);
  } else {
    const numberId = text(body.waNumberId, 30);
    if (!/^\d{6,20}$/u.test(numberId)) problems.push(s.numberIdBad);
    const wabaId = text(body.waWabaId, 30);
    if (wabaId !== "" && !META_WABA_ID.test(wabaId)) problems.push(waWords(lang).setup.wabaIdBad);
    draft.whatsapp = {
      businessNumber: business ?? text(body.waNumber, 30),
      numberId,
      ...(wabaId ? { wabaId } : {}),
    };
    take("whatsapp_token", body.waToken, label.whatsapp.token);
    take("whatsapp_app_secret", body.waAppSecret, label.whatsapp.appSecret);
  }

  // If an invoices shop connects WhatsApp API, allow automatic WhatsApp reminders.
  const inv = (draft as unknown as { fees?: { invoices?: { deliveryMode?: string } } }).fees?.invoices;
  if (inv && problems.length === 0) inv.deliveryMode = "whatsapp";

  return { problems, secrets };
}

/** Exact WhatsApp webhook URL to paste into Gupshup or Meta settings. */
export function quickWebhookUrl(
  config: Pick<PanelConfig, "webhookUrl" | "publicUrl">,
  shopId: string | undefined,
  provider: "gupshup-selfserve" | "meta",
): string {
  const id = shopId || "<shop-id>";
  const base = webhookUrlFor(config as PanelConfig, id, "whatsapp")
    ?? (config.publicUrl ? `${config.publicUrl.replace(/\/+$/u, "")}/c/${id}/webhooks/whatsapp` : `/c/${id}/webhooks/whatsapp`);
  return provider === "gupshup-selfserve" ? `${base}/<your-secret-word>` : base;
}

/** Compute the plain-language WhatsApp connection status badge for Quick Setup Step 2. */
export function whatsappStatusOf(
  draft: Draft,
  receipts: Partial<Record<string, string>>,
  checks: StoredChecks | undefined,
): WhatsAppStatus {
  if (draft.whatsapp.none) {
    return {
      code: "web-only",
      label: "Web + UPI only (WhatsApp skipped)",
      detail: "Customers use your shop web page and UPI right away. You can connect WhatsApp anytime.",
    };
  }
  const waCheck = checks?.connections?.find((c) => c.service === "whatsapp");
  if (waCheck?.ok) {
    return {
      code: "connected",
      label: "WhatsApp connected & verified",
      detail: waCheck.confirmed?.appName
        ? `Gupshup app "${waCheck.confirmed.appName}" answered the read-only ping through Guard.`
        : waCheck.confirmed?.displayNumber
          ? `Meta number ${waCheck.confirmed.displayNumber} answered the read-only ping through Guard.`
          : "WhatsApp provider answered the read-only ping through Guard.",
    };
  }
  if (waCheck && !waCheck.ok) {
    return {
      code: "needs-check",
      label: "WhatsApp ping needs attention",
      detail: `Last read-only check returned: ${waCheck.code.replace(/_/gu, " ")}. Check the webhook URL and credentials below.`,
    };
  }
  const hasGupshup = draft.whatsapp.provider === "gupshup-selfserve" && Boolean(receipts.gupshup_apikey) && Boolean(receipts.whatsapp_path_token);
  const hasMeta = !draft.whatsapp.provider && Boolean(receipts.whatsapp_token) && Boolean(receipts.whatsapp_app_secret);
  if (hasGupshup || hasMeta) {
    return {
      code: "credentials-saved",
      label: "Credentials received — ready to ping",
      detail: "Keys are held in the write-only Guard inbox (never shown back). Click \"Save & test ping\" or continue to Step 3.",
    };
  }
  return {
    code: "incomplete",
    label: "Not connected yet",
    detail: "Choose Gupshup self-serve or Meta below and enter the write-only keys, or keep Web + UPI only.",
  };
}

/** Build a secret-free JSON preview of the shop settings for the collapsible Advanced drawer. */
export function sanitizePreviewJson(settings: unknown): string {
  if (!settings || typeof settings !== "object") return "{}";
  return JSON.stringify(settings, null, 2);
}

/** Return the Quick Preset attached to a draft (falling back cleanly by template/trade). */
export function quickPresetForDraft(draft: Draft): QuickPreset {
  const direct = quickPresetById(draft.quickSetup?.presetId);
  if (direct) return direct;
  if (draft.trade?.preset === "distributor-invoices") return QUICK_SETUP_PRESETS[0];
  if (draft.trade?.preset === "salon") return QUICK_SETUP_PRESETS[3];
  if (draft.trade?.preset === "bakery") return QUICK_SETUP_PRESETS[4];
  if (draft.trade?.preset === "tuition") return QUICK_SETUP_PRESETS[5];
  if (draft.template === "orders") return QUICK_SETUP_PRESETS[4];
  if (draft.template === "bookings") return QUICK_SETUP_PRESETS[3];
  return QUICK_SETUP_PRESETS[0];
}

/** Summary line of the selected payment method for Step 3 review. */
export function paymentSummaryLine(draft: Draft): string {
  const mod = paymentModuleOf(draft);
  const gw = providerById(mod)?.gateway;
  if (gw) return `${providerById(mod)!.displayName} (${draft.gateway.mode} mode · key ${draft.gateway.keyId || "not set"})`;
  return draft.payment?.upiId ? `UPI (${draft.payment.upiId} · ${draft.payment.payee || draft.form.name})` : "UPI (instant, zero gateway fee)";
}
