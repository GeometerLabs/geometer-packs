// Settings validation for the Repair & alteration job card template (W2.1).
// Mirrors agents/go/internal/jobs/settings_check.go so scripts/guard-spec.ts, hand-check.ts and tests read one shape.
import { readPaymentSettings } from "../../../../modules/payments/providers/index.ts";
import type { PaymentSettings } from "../../../../modules/payments/providers/types.ts";

export type JobsMode = "repair" | "alteration";
export const SUPPORTED_LANGUAGES = ["en", "hi", "ml", "kn"] as const;
export type Language = (typeof SUPPORTED_LANGUAGES)[number];

export interface ServiceFact {
  id: string;
  name: string;
  names?: Record<string, string[]>;
  basePriceInr?: number;
  notes?: string;
}

export interface VisitSettings {
  enabled: boolean;
  slotMinutes: number;
  openHour: string;
  closeHour: string;
  advanceInr: number;
  technicians: Array<{ id: string; name: string; whatsapp?: string }>;
}

export interface StaffMember {
  id: string;
  name: string;
  whatsapp: string;
  role: "owner" | "technician" | "tailor" | "manager";
  canEstimate: boolean;
  canMarkReady: boolean;
  canHandover: boolean;
}

export interface JobsSettings {
  mode: JobsMode;
  name: string;
  address: string;
  timezone: string;
  languages: Language[];
  owner: { whatsapp: string; language: Language };
  facts: {
    visitChargeInr: number;
    brands?: string[];
    garments?: string[];
    serviceArea: string;
    hours: string;
    note?: string;
    services?: ServiceFact[];
  };
  visit?: VisitSettings;
  estimate: {
    requireCustomerApproval: boolean;
    reminderAfterHours: number;
    allowDiscounts: boolean;
  };
  discounts?: {
    capPercent: number;
    capInr: number;
    floors: Record<string, number>;
  };
  staff: StaffMember[];
  payment: PaymentSettings & { maxLinkInr?: number };
  refund: { limitInr: number };
  /** Optional warranty and service reminders (repair mode only). Absent or all zeros = off. Mirrors AftercareSettings in go/internal/jobs/settings.go. */
  aftercare?: { warrantyDays: number; serviceEveryMonths: number; remindDaysBefore: number };
}

const E164_RE = /^\+[1-9]\d{7,14}$/;
const HHMM_RE = /^([01]\d|2[0-3]):[0-5]\d$/;
const ROLES = new Set(["owner", "technician", "tailor", "manager"]);

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
const isWhole = (v: unknown): v is number => typeof v === "number" && Number.isInteger(v);

export function validateSettings(raw: unknown): { ok: true; settings: JobsSettings } | { ok: false; errors: string[] } {
  const errors: string[] = [];
  if (!isObj(raw)) return { ok: false, errors: ["settings.json must be a JSON object."] };

  const mode = raw.mode;
  if (mode !== "repair" && mode !== "alteration") {
    errors.push(`"mode" must be "repair" or "alteration".`);
  }
  const name = typeof raw.name === "string" ? raw.name.trim() : "";
  if (!name) errors.push(`"name" must be the shop's name.`);
  const address = typeof raw.address === "string" ? raw.address.trim() : "";
  if (!address) errors.push(`"address" must give the shop's address.`);
  const timezone = typeof raw.timezone === "string" ? raw.timezone.trim() : "";
  if (!timezone) {
    errors.push(`"timezone" must be a valid IANA time zone (for example "Asia/Kolkata").`);
  } else {
    try { Intl.DateTimeFormat(undefined, { timeZone: timezone }); } catch { errors.push(`"timezone" ${JSON.stringify(timezone)} is not a valid IANA time zone.`); }
  }

  const languages: Language[] = [];
  if (!Array.isArray(raw.languages) || raw.languages.length === 0) {
    errors.push(`"languages" must list at least one supported language ("en", "hi", "ml", "kn").`);
  } else {
    for (const l of raw.languages) {
      if (typeof l === "string" && (SUPPORTED_LANGUAGES as readonly string[]).includes(l)) {
        if (!languages.includes(l as Language)) languages.push(l as Language);
      } else {
        errors.push(`"languages" contains unsupported language ${JSON.stringify(l)}.`);
      }
    }
  }

  let owner = { whatsapp: "", language: "en" as Language };
  if (!isObj(raw.owner)) {
    errors.push(`"owner" must be an object with "whatsapp" and "language".`);
  } else {
    const wa = typeof raw.owner.whatsapp === "string" ? raw.owner.whatsapp.trim() : "";
    const lang = typeof raw.owner.language === "string" ? raw.owner.language.trim() : "";
    if (!E164_RE.test(wa)) errors.push(`"owner.whatsapp" must be a valid E.164 phone number.`);
    if (!(SUPPORTED_LANGUAGES as readonly string[]).includes(lang)) errors.push(`"owner.language" must be one of en, hi, ml, kn.`);
    owner = { whatsapp: wa, language: (lang || "en") as Language };
  }

  let facts: JobsSettings["facts"] = { visitChargeInr: 0, serviceArea: "", hours: "" };
  if (!isObj(raw.facts)) {
    errors.push(`"facts" must be an object with approved intake facts.`);
  } else {
    const vc = raw.facts.visitChargeInr;
    if (!isWhole(vc) || vc < 0) errors.push(`"facts.visitChargeInr" must be a whole number of rupees, 0 or more.`);
    const area = typeof raw.facts.serviceArea === "string" ? raw.facts.serviceArea.trim() : "";
    if (!area) errors.push(`"facts.serviceArea" must state the area the shop serves.`);
    const hours = typeof raw.facts.hours === "string" ? raw.facts.hours.trim() : "";
    if (!hours) errors.push(`"facts.hours" must state the shop's working hours.`);
    const brands = Array.isArray(raw.facts.brands) ? raw.facts.brands.filter((x): x is string => typeof x === "string" && x.trim() !== "") : undefined;
    const garments = Array.isArray(raw.facts.garments) ? raw.facts.garments.filter((x): x is string => typeof x === "string" && x.trim() !== "") : undefined;
    if (mode === "repair" && (!brands || brands.length === 0)) errors.push(`In "repair" mode, "facts.brands" must list at least one brand or item type.`);
    if (mode === "alteration" && (!garments || garments.length === 0)) errors.push(`In "alteration" mode, "facts.garments" must list at least one garment type.`);
    facts = {
      visitChargeInr: isWhole(vc) ? vc : 0,
      brands,
      garments,
      serviceArea: area,
      hours,
      note: typeof raw.facts.note === "string" ? raw.facts.note.trim() : undefined,
      services: Array.isArray(raw.facts.services) ? (raw.facts.services as ServiceFact[]) : undefined,
    };
  }

  let visit: VisitSettings | undefined;
  if (raw.visit !== undefined && raw.visit !== null) {
    if (!isObj(raw.visit)) {
      errors.push(`"visit" must be an object or omitted.`);
    } else {
      const enabled = raw.visit.enabled === true;
      if (enabled && mode === "alteration") {
        errors.push(`Technician visit slots ("visit.enabled": true) are only allowed in "repair" mode.`);
      }
      if (enabled) {
        const sm = raw.visit.slotMinutes;
        if (!isWhole(sm) || sm < 15 || sm > 480) errors.push(`"visit.slotMinutes" must be a whole number between 15 and 480.`);
        const oh = typeof raw.visit.openHour === "string" ? raw.visit.openHour : "";
        const ch = typeof raw.visit.closeHour === "string" ? raw.visit.closeHour : "";
        if (!HHMM_RE.test(oh) || !HHMM_RE.test(ch) || oh >= ch) errors.push(`"visit.openHour" and "visit.closeHour" must be valid HH:MM times.`);
        const adv = raw.visit.advanceInr ?? 0;
        if (!isWhole(adv) || adv < 0) errors.push(`"visit.advanceInr" must be a whole number of rupees, 0 or more.`);
        const techs = Array.isArray(raw.visit.technicians) ? raw.visit.technicians : [];
        if (techs.length === 0) errors.push(`"visit.technicians" must list at least one technician.`);
        visit = {
          enabled: true,
          slotMinutes: isWhole(sm) ? sm : 60,
          openHour: oh,
          closeHour: ch,
          advanceInr: isWhole(adv) ? adv : 0,
          technicians: techs as VisitSettings["technicians"],
        };
      }
    }
  }

  let estimate = { requireCustomerApproval: true, reminderAfterHours: 24, allowDiscounts: false };
  if (isObj(raw.estimate)) {
    if (raw.estimate.requireCustomerApproval === false) {
      errors.push(`"estimate.requireCustomerApproval" must be true.`);
    }
    const rem = raw.estimate.reminderAfterHours ?? 24;
    if (!isWhole(rem) || rem < 1 || rem > 168) errors.push(`"estimate.reminderAfterHours" must be between 1 and 168.`);
    estimate = {
      requireCustomerApproval: raw.estimate.requireCustomerApproval !== false,
      reminderAfterHours: isWhole(rem) ? rem : 24,
      allowDiscounts: raw.estimate.allowDiscounts === true,
    };
  }

  const staff: StaffMember[] = [];
  if (!Array.isArray(raw.staff) || raw.staff.length === 0) {
    errors.push(`"staff" must list at least one authorized staff member.`);
  } else {
    for (const st of raw.staff) {
      if (!isObj(st)) { errors.push(`Each staff entry must be an object.`); continue; }
      const wa = typeof st.whatsapp === "string" ? st.whatsapp.trim() : "";
      const role = typeof st.role === "string" ? st.role.trim() : "";
      if (!E164_RE.test(wa)) errors.push(`Staff member "${st.id ?? "?"}" needs a valid E.164 whatsapp number.`);
      if (!ROLES.has(role)) errors.push(`Staff member "${st.id ?? "?"}" has unknown role "${role}".`);
      staff.push({
        id: String(st.id ?? ""),
        name: String(st.name ?? ""),
        whatsapp: wa,
        role: role as StaffMember["role"],
        canEstimate: st.canEstimate === true,
        canMarkReady: st.canMarkReady === true,
        canHandover: st.canHandover === true,
      });
    }
  }

  let payment: (PaymentSettings & { maxLinkInr?: number }) | undefined;
  if (!isObj(raw.payment)) {
    errors.push(`"payment" must be an object specifying "module": "upi" or "razorpay".`);
  } else {
    const { maxLinkInr, ...providerFields } = raw.payment;
    const p = readPaymentSettings(providerFields, errors);
    if (maxLinkInr !== undefined && (!isWhole(maxLinkInr) || maxLinkInr < 1)) {
      errors.push(`"payment.maxLinkInr" must be a whole number of rupees, 1 or more.`);
    }
    if (p) payment = { ...p, ...(isWhole(maxLinkInr) ? { maxLinkInr } : {}) };
  }

  let refund = { limitInr: 0 };
  if (!isObj(raw.refund) || !isWhole(raw.refund.limitInr) || raw.refund.limitInr < 0) {
    errors.push(`"refund.limitInr" must be a whole number of rupees, 0 or more.`);
  } else {
    refund = { limitInr: raw.refund.limitInr };
  }

  // Optional aftercare block: same limits and plain reasons as readAftercare in settings_check.go.
  let aftercare: JobsSettings["aftercare"];
  if (raw.aftercare !== undefined && raw.aftercare !== null) {
    if (!isObj(raw.aftercare)) {
      errors.push(`"aftercare" must be an object such as {"warrantyDays": 90, "serviceEveryMonths": 6, "remindDaysBefore": 7}.`);
    } else if (mode !== "repair") {
      errors.push(`"aftercare" is only for "repair" mode. Alteration shops have no warranty or service reminders.`);
    } else {
      const field = (key: string, max: number, unit: string): number => {
        const v = (raw.aftercare as Record<string, unknown>)[key];
        if (v === undefined) return 0;
        if (!isWhole(v) || v < 0 || v > max) {
          errors.push(`"aftercare.${key}" must be a whole number of ${unit} between 0 (off) and ${max}.`);
          return 0;
        }
        return v;
      };
      const warrantyDays = field("warrantyDays", 3650, "days");
      const serviceEveryMonths = field("serviceEveryMonths", 120, "months");
      const remind = field("remindDaysBefore", 60, "days");
      if (warrantyDays > 0 || serviceEveryMonths > 0) {
        aftercare = { warrantyDays, serviceEveryMonths, remindDaysBefore: remind > 0 ? remind : 7 };
      }
    }
  }

  if (errors.length > 0 || !payment) return { ok: false, errors };
  return {
    ok: true,
    settings: {
      mode: mode as JobsMode,
      name,
      address,
      timezone,
      languages,
      owner,
      facts,
      visit,
      estimate,
      discounts: isObj(raw.discounts) ? (raw.discounts as JobsSettings["discounts"]) : undefined,
      staff,
      payment,
      refund,
      ...(aftercare ? { aftercare } : {}),
    },
  };
}

export function parseSettings(raw: unknown): JobsSettings {
  const res = validateSettings(raw);
  if (!res.ok) throw new Error(`settings.json needs fixing:\n- ${res.errors.join("\n- ")}`);
  return res.settings;
}
