// The phone setup for a shop, as plain functions: what each step takes from the form, what it refuses (in the person's language), and how the steps
// become the same client folder a builder would write. The shop form is the demo's (templates/commerce/bookings/demo/personalise.ts), grown into six steps (item 11i added the shop's assistant); it is
// not copied. It asks only for what the template's manifest says the template uses, and `validateSettings` is the last gate on everything.
import { calendarModule, validateSettings } from "../../templates/commerce/bookings/src/settings.ts";
import { LANGUAGES } from "../../modules/language/languages.ts";
import type { Settings } from "../../templates/commerce/bookings/src/settings.ts";
import type { Language } from "../../modules/language/languages.ts";
import { formatInr } from "../../modules/language/format.ts";
import { MAX_SERVICES, formFromSettings, settingsFromForm } from "../../templates/commerce/bookings/demo/personalise.ts";
import type { ShopForm } from "../../templates/commerce/bookings/demo/personalise.ts";
import { normaliseVpa, payeeProblem, vpaProblem } from "../../modules/payments/providers/index.ts";
import type { PaymentSettings } from "../../modules/payments/providers/index.ts";
import { checkSecret } from "./secrets.ts";
import { KEEP, keepHidden } from "./keep.ts";
import { GUPSHUP_APP_NAME, GUPSHUP_SELFSERVE_APP_ID } from "../../modules/messaging/gupshup-selfserve.ts";
import { META_WABA_ID } from "../../modules/messaging/providers.ts";
import { waWords } from "./wa-templates.ts";
import { DEFAULT_PROVIDER, gatewayOf, ownerMarkedOf, providerById } from "../../modules/payments/providers/index.ts";
import type { SecretName } from "./contract.ts";
import type { Template } from "./templates.ts";
import type { Words } from "./words.ts";
import type { ShopMeta } from "./shops.ts";
import type { CharacterDraft } from "./character.ts";
import { applyDiscountBoxes, discountBlock, discountDraftOf, newDiscountDraft, withDiscounts } from "./discounts.ts";
import type { DiscountDraft } from "./discounts.ts";
import { validateUpiId } from "./upi-validate.ts";
import { NO_NUMBER } from "../../templates/commerce/listings/src/settings.ts";

/** Sentinel stored in `owner.whatsapp` for Web+UPI-only shops where the owner gave no WhatsApp number (never dialled; passes E.164-shaped settings checks across TS and Go). */
export const NO_OWNER_NUMBER = NO_NUMBER;
export const hasOwnerNumber = (whatsapp: string | undefined): boolean => Boolean(whatsapp && whatsapp !== NO_OWNER_NUMBER);
export const ownerNumberDisplay = (whatsapp: string | undefined): string => (hasOwnerNumber(whatsapp) ? whatsapp! : "");
export const draftHasWhatsApp = (d: Pick<Draft, "whatsapp">): boolean => !d.whatsapp.none && (d.whatsapp.numberId !== "" || d.whatsapp.businessNumber !== "");
export const ownerWhatsappForSettings = (d: Pick<Draft, "ownerNumber" | "whatsapp">): string => (d.ownerNumber !== "" ? d.ownerNumber : d.whatsapp.none ? NO_OWNER_NUMBER : "");

export type Body = Record<string, string | undefined>;

export interface Draft {
  id: string;
  accountId: string;
  template: string;
  createdAt: string;
  /** Chosen from the shop's name at step 1 for a new shop; the existing shop's id when editing. */
  shopId?: string;
  editing: boolean;
  saved: boolean;
  form: ShopForm;
  windowHours: string;
  primaryLanguage: string;
  otherLanguages: string[];
  ownerLanguage: string;
  ownerNumber: string;
  /** B37: up to MAX_PANEL_APPROVERS other people who approve refunds, and the amount above which two must. Optional; a draft from before has neither. */
  approvers?: { whatsapp: string; language: string }[];
  twoAboveInr?: string;
  /** Item 11c: `provider` "gupshup-selfserve" means the shop's own Gupshup account (with its `appName`); left out is Meta direct, as before. A draft from before has neither. */
  /** Item 11h: `none` when the Operator chose to start without WhatsApp (the number fields stay empty, and runtime.json names no messaging service). */
  /** 25 Nov 2026: `wabaId` (Meta direct) and `appId` (Gupshup) name the account the shop's message templates go to (wa-templates.ts); both optional, as a draft from before has neither. */
  whatsapp: { businessNumber: string; numberId: string; provider?: "gupshup-selfserve"; appName?: string; appId?: string; wabaId?: string; none?: true };
  /** B72: `use` is "own" (the shop's own booking list, the default) or "google" (a Google Calendar, which needs `id`). A draft saved before 12 Nov has no `use`: read as "own" for a new shop. */
  calendar: { id: string; use?: "own" | "google" };
  /** B71: the gateway key as typed, for a shop that chose a gateway: its mode and id. */
  gateway: { mode: string; keyId: string };
  /** How customers pay (B33). A new shop starts on UPI, and a draft with none is a UPI shop that has not given its UPI ID yet (B71): never a gateway shop. */
  payment?: PaymentDraft;
  expectedBookings: string;
  /** How many steps have been filled in (0 for a new draft). A later step and the save need the earlier ones. A draft made from an existing shop starts with all of them done. */
  done: number;
  /** Item 11i: the Character step's choices (character.ts). Made when the step is first shown; a draft from before has none. */
  character?: CharacterDraft;
  /** Fees: students whose old dues, joining day or adult mark were not carried over by the last save (the parent's number changed); the checks page says so, in the Operator's language. */
  lostDetails?: string[];
  /**
   * What the shop does (17 Nov 2026, presets.ts): a preset's id, or the trade the Operator typed under "Other" (cleaned and length-bounded). Kept in the shop's meta when it is saved,
   * never in settings.json and never sent to a customer. A draft from before, or a builder's, has none.
   */
  trade?: { preset?: string; typed?: string };
  /** A preset's suggested personality and signboard paint, applied when the Character step first rolls its faces (the Operator still chooses; `chosen` stays false). */
  suggestCharacter?: { personality?: string; paint?: string };
  /**
   * E1 (24 Nov 2026): the discount boxes of the Bookings deposit step and the Orders rules step (discounts.ts): off by default. A draft saved before the boxes has none, and
   * its shop's saved "discounts" block is kept as it was.
   */
  discounts?: DiscountDraft;
  /** Non-blocking UPI handle warnings from validateUpiId, shown to the human before saving. */
  upiWarnings?: string[];
  /** Banner summary from Quick Import (prefilled rows and any skipped lines), cleared on next step save. */
  quickImportNotice?: { imported: number; skipped: { line: number; text: string; reason: string }[]; warnings: string[] };
  /** Metadata for the 3-screen Quick Setup mode (which top functional preset started the draft, plus optional initial learner line). */
  quickSetup?: { presetId: string; firstLearner?: string };
}

/** The module is a provider's id (modules/payments/providers): UPI's ID and payee are kept here, a gateway's key in `Draft.gateway`. */
export interface PaymentDraft { module: string; upiId: string; payee: string }

/** The module a draft takes. No choice recorded is UPI (B71): the gateway is only ever what the person picked. */
export const paymentModuleOf = (d: Draft): string => d.payment?.module ?? DEFAULT_PROVIDER.id;

/** A new shop starts on UPI (no gateway account, no gateway fee, no paperwork). */
export const newPayment = (): PaymentDraft => ({ module: DEFAULT_PROVIDER.id, upiId: "", payee: "" });

/** The draft of a shop that exists: its payment block, or, with none, UPI with the ID still to give (the accounts step then asks for it, in the person's language). */
export function paymentFromSettings(p: PaymentSettings | undefined): PaymentDraft {
  const owner = ownerMarkedOf(p);
  if (p && owner) return { module: p.module, upiId: owner.payTo.id, payee: owner.payTo.name };
  return p && gatewayOf(p) ? { module: p.module, upiId: "", payee: "" } : newPayment();
}

/**
 * A stand-in UPI block for the limits shown on a step before the accounts step has asked for the real UPI ID (the lines do not depend on it). It is never saved: the save
 * cannot be reached before the accounts step has checked the shop's own UPI ID. It is UPI, not a gateway, so even a preview never shows a shop as on a gateway it did not pick.
 */
export const PREVIEW_PAYMENT: PaymentSettings = { module: "upi", upi: { id: "preview@upi", payee: "Preview" } };

/** The "payment" block the settings get: always written (B71), since a file without one is refused rather than read as a gateway shop. */
export function paymentBlock(d: Draft): PaymentSettings {
  const p = d.payment ?? newPayment();
  if (providerById(p.module)?.gateway) return { module: p.module };
  return { module: DEFAULT_PROVIDER.id, upi: { id: normaliseVpa(p.upiId), payee: p.payee.trim() } };
}

/** What the example settings of the template say, as the form's starting point. */
export function newDraft(id: string, accountId: string, template: Template, example: Settings, now: string): Draft {
  const form = formFromSettings(example);
  form.name = ""; // a new shop starts with no name and no prices of the example's: the Operator writes their own
  form.services = form.services.map(() => ({ id: "", name: "", also: "", price: "", minutes: "30" }));
  form.deposit = "";
  return {
    id, accountId, template: template.id, createdAt: now, editing: false, saved: false, form, windowHours: String(example.cancellation.windowHours),
    primaryLanguage: example.languages[0], otherLanguages: [], ownerLanguage: example.owner.language, ownerNumber: "",
    whatsapp: { businessNumber: "", numberId: "" }, calendar: { id: "", use: "own" }, gateway: { mode: "live", keyId: "" }, payment: newPayment(), expectedBookings: "", done: 0,
    discounts: newDiscountDraft(),
  };
}

/**
 * The phone step's draft from a shop that exists: its number, its number id and, for a shop on its own Gupshup account (item 11c), the provider and the app's name, so
 * editing it shows that choice and saving it writes it back (keepWhatsAppProvider). Bookings, Fees and Orders drafts all use this one.
 */
export function whatsappDraftOf(meta: ShopMeta, runtime: Record<string, any> | undefined): Draft["whatsapp"] {
  const m = runtime?.services?.messaging;
  // item 11h: a shop already saved with no messaging service started without WhatsApp
  if (runtime && !m) return { businessNumber: "", numberId: "", none: true };
  return { businessNumber: meta.whatsapp?.businessNumber ?? "", numberId: String(m?.phoneNumberId ?? ""), ...(m?.provider === "gupshup-selfserve" ? { provider: "gupshup-selfserve" as const, appName: String(m.appName ?? ""), ...(typeof m.appId === "string" ? { appId: m.appId } : {}) } : typeof m?.wabaId === "string" ? { wabaId: m.wabaId } : {}) };
}

/** A draft for a shop that already exists, so changing its settings is the same six steps. */
export function draftFromShop(id: string, accountId: string, templateId: string, shopId: string, settings: Settings, runtime: Record<string, any> | undefined, meta: ShopMeta, now: string): Draft {
  const form = formFromSettings(settings);
  return {
    id, accountId, template: templateId, createdAt: now, shopId, editing: true, saved: true, form, windowHours: String(settings.cancellation.windowHours),
    primaryLanguage: settings.languages[0], otherLanguages: settings.languages.slice(1), ownerLanguage: settings.owner.language, ownerNumber: ownerNumberDisplay(settings.owner.whatsapp),
    ...approversDraftOf(settings.approvers),
    whatsapp: whatsappDraftOf(meta, runtime),
    calendar: { id: String(runtime?.services?.calendar?.calendarId ?? ""), use: calendarModule(settings) }, gateway: { mode: meta.gateway?.mode ?? "live", keyId: meta.gateway?.keyId ?? "" },
    payment: paymentFromSettings(settings.payment),
    expectedBookings: meta.expectedBookings === undefined ? "" : String(meta.expectedBookings), done: Number.MAX_SAFE_INTEGER,
    discounts: discountDraftOf(settings.discounts, form.services.filter((r) => r.id !== "").map((r) => ({ id: r.id, name: r.name }))),
  };
}

const text = (v: string | undefined, max = 120) => (v ?? "").trim().slice(0, max);
const WHOLE = /^\d{1,9}$/u;
const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/u;
// Strips everything but digits, for comparing phone numbers and numeric form fields regardless of spacing or punctuation.
export const digitsOf = (s: string) => s.replace(/\D/gu, "");

/** "98765 43210", "+91 98765 43210", "09876543210", "919876543210" all become "+919876543210". Anything else is not a number we will message. */
export function normalizePhone(input: string): string | undefined {
  const raw = input.trim().replace(/[\s().-]/gu, "");
  if (/^\+\d{10,15}$/u.test(raw)) return raw;
  if (/^[6-9]\d{9}$/u.test(raw)) return `+91${raw}`;
  if (/^0[6-9]\d{9}$/u.test(raw)) return `+91${raw.slice(1)}`;
  if (/^91[6-9]\d{9}$/u.test(raw)) return `+${raw}`;
  return undefined;
}

export type StepResult = { problems: string[] };

// ---- step 1: the business ----------------------------------------------------------------------------------------------------------

// Step 1: takes the business fields from the form into the draft; problems come back in the person's language. The draft keeps what was typed even when there are problems, so the form refills instead of emptying.
export function applyBusiness(draft: Draft, body: Body, w: Words): StepResult {
  const s = w.setup.problems;
  const problems: string[] = [];
  const name = text(body.name, 80);
  const services = Array.from({ length: MAX_SERVICES }, (_, i) => ({
    id: text(body[`svc_id_${i}`], 40), name: text(body[`svc_name_${i}`], 80), also: text(body[`svc_also_${i}`], 200), price: text(body[`svc_price_${i}`], 12), minutes: text(body[`svc_minutes_${i}`], 6) || "30",
    ...(text(body[`svc_resource_${i}`], 40) !== "" ? { resource: text(body[`svc_resource_${i}`], 40) } : {}),
  }));
  if (name === "") problems.push(s.nameEmpty);
  let used = 0;
  services.forEach((r, i) => {
    if (r.name === "" && r.price === "") return;
    used++;
    if (r.name === "") problems.push(s.serviceNameEmpty(i + 1));
    if (!WHOLE.test(r.price) || Number(r.price) < 1) problems.push(s.priceBad(i + 1));
  });
  if (used === 0) problems.push(s.noService);
  const opens = text(body.opens, 5);
  const closes = text(body.closes, 5);
  const days = [0, 1, 2, 3, 4, 5, 6].map((d) => body[`day_${d}`] === "on");
  if (!CLOCK.test(opens) || !CLOCK.test(closes) || opens >= closes) problems.push(s.hoursBad);
  if (!days.some(Boolean)) problems.push(s.noDay);
  // 17 Nov: how many bookings may run at the same time (the shared pool); a form from before this field leaves it empty, which is one
  const capacity = text(body.capacity, 2) || "1";
  if (!WHOLE.test(capacity) || Number(capacity) < 1 || Number(capacity) > 50) problems.push(w.setup.business.capacityBad);
  // Optional structured rental & slot options (slotMinutes, bufferMinutes, named equipment pools)
  const slotMinutes = body.slotMinutes !== undefined ? text(body.slotMinutes, 4) : draft.form.slotMinutes;
  const bufferMinutes = body.bufferMinutes !== undefined ? text(body.bufferMinutes, 4) : draft.form.bufferMinutes;
  const resourcesText = body.resourcesText !== undefined ? body.resourcesText.slice(0, 1000) : draft.form.resourcesText;
  if (slotMinutes !== undefined && slotMinutes !== "" && (!WHOLE.test(slotMinutes) || Number(slotMinutes) < 5 || Number(slotMinutes) > 480)) {
    problems.push("Slot step minutes must be a whole number from 5 to 480.");
  }
  if (bufferMinutes !== undefined && bufferMinutes !== "" && (!WHOLE.test(bufferMinutes) || Number(bufferMinutes) < 0 || Number(bufferMinutes) > 240)) {
    problems.push("Buffer minutes between bookings must be a whole number from 0 to 240.");
  }
  if (resourcesText && resourcesText.trim() !== "") {
    resourcesText.split(/\r?\n/u).forEach((rawLine, idx) => {
      const line = rawLine.trim();
      if (!line) return;
      if (!/^[a-z0-9_-]{1,40}\s*(?:=|:|,|\s)\s*[1-9]\d{0,2}$/iu.test(line)) {
        problems.push(`Equipment pool line ${idx + 1}: write name = count (for example: tractor = 2).`);
      }
    });
  }
  // Kept even when something is wrong, so the form comes back as it was typed.
  draft.form = {
    ...draft.form, name, services, opens, closes, days, capacity,
    ...(slotMinutes !== undefined ? { slotMinutes } : {}),
    ...(bufferMinutes !== undefined ? { bufferMinutes } : {}),
    ...(resourcesText !== undefined ? { resourcesText } : {}),
  };
  delete draft.quickImportNotice;
  return { problems };
}

// ---- step 2: deposit and cancellation -------------------------------------------------------------------------------------------------

// Step 2: the deposit and the cancellation window into the draft. A deposit above the cheapest service is refused here because it would make a booking cost less than its deposit.
export function applyDeposit(draft: Draft, body: Body, w: Words): StepResult {
  const s = w.setup.problems;
  const problems: string[] = [];
  const deposit = text(body.deposit, 12);
  const window = text(body.window, 4);
  if (!WHOLE.test(deposit) || Number(deposit) < 1) problems.push(s.depositBad);
  else {
    const prices = draft.form.services.filter((r) => WHOLE.test(r.price)).map((r) => Number(r.price));
    const cheapest = prices.length > 0 ? Math.min(...prices) : undefined;
    if (cheapest !== undefined && Number(deposit) > cheapest) problems.push(s.depositTooBig(formatInr(Number(deposit)), formatInr(cheapest)));
  }
  if (!/^\d{1,3}$/u.test(window) || Number(window) > 720) problems.push(s.windowBad);
  // E1: the discount boxes, checked by readDiscounts against the services as typed, with the deposit as the least a floor may be (Guard holds the deposit link to exactly it)
  const services = draft.form.services.filter((r) => !(r.name === "" && r.price === "")).map((r) => ({ name: r.name, priceInr: WHOLE.test(r.price) ? Number(r.price) : undefined }));
  const boxes = applyDiscountBoxes(body, services, "service", WHOLE.test(deposit) && Number(deposit) >= 1 ? { inr: Number(deposit), name: "the deposit" } : undefined);
  problems.push(...boxes.problems);
  draft.discounts = boxes.draft;
  draft.form = { ...draft.form, deposit };
  draft.windowHours = window;
  return { problems };
}

// ---- step 3: languages and the owner's number ------------------------------------------------------------------------------------------

// Step 3: the shop's languages and the owner's WhatsApp number; the owner's number must differ from the business number, or the agent would be messaging itself.
export function applyLanguages(draft: Draft, body: Body, w: Words): StepResult {
  const s = w.setup.problems;
  const problems: string[] = [];
  const known = (l: string | undefined) => (LANGUAGES as readonly string[]).includes(l ?? "");
  const primary = text(body.primary, 4);
  if (!known(primary)) problems.push(s.noLanguage);
  const others = LANGUAGES.filter((l) => body[`lang_${l}`] === "on" && l !== primary);
  const ownerLanguage = known(text(body.ownerLanguage, 4)) ? text(body.ownerLanguage, 4) : primary;
  const rawOwner = text(body.ownerNumber, 30);
  const phone = normalizePhone(rawOwner);
  // Web+UPI-only shops (and listings-only shops) may leave the owner's WhatsApp number blank: the owner signs in with a passkey on their phone.
  // Require a valid number when WhatsApp is already configured on this shop, or whenever any value is typed.
  const noNumberOk = rawOwner === "" && !draftHasWhatsApp(draft);
  if ((!phone || phone === NO_OWNER_NUMBER) && !noNumberOk) problems.push(s.ownerNumberBad);
  if (phone && phone !== NO_OWNER_NUMBER && draft.whatsapp.businessNumber && digitsOf(phone) === digitsOf(draft.whatsapp.businessNumber)) problems.push(s.sameNumber);
  if (known(primary)) { draft.primaryLanguage = primary; draft.otherLanguages = others; }
  draft.ownerLanguage = known(ownerLanguage) ? ownerLanguage : draft.primaryLanguage;
  draft.ownerNumber = rawOwner === "" ? "" : (phone ?? rawOwner);
  // B37: other people who approve refunds, each from their own phone, and the amount above which two of them must. Both optional.
  const approvers: { whatsapp: string; language: string }[] = [];
  const taken = new Set([phone, draft.whatsapp.businessNumber].filter((n): n is string => !!n).map(digitsOf));
  for (let i = 0; i < MAX_PANEL_APPROVERS; i++) {
    const given = text(body[`approver_${i}`], 30);
    if (given === "") continue;
    const number = normalizePhone(given);
    const language = known(text(body[`approverLang_${i}`], 4)) ? text(body[`approverLang_${i}`], 4) : draft.ownerLanguage;
    if (!number) problems.push(s.approverNumberBad(i + 1));
    else if (taken.has(digitsOf(number))) problems.push(s.approverNumberTaken(i + 1));
    else taken.add(digitsOf(number));
    approvers.push({ whatsapp: number ?? given, language });
  }
  const twoAbove = text(body.twoAbove, 9);
  if (twoAbove !== "" && !WHOLE.test(twoAbove)) problems.push(s.twoAboveBad);
  if (twoAbove !== "" && approvers.length === 0) problems.push(s.twoAboveAlone);
  draft.approvers = approvers;
  draft.twoAboveInr = twoAbove;
  return { problems };
}

/** How many other approvers the setup asks for (matches modules/approvals/people.ts max of 6). */
export const MAX_PANEL_APPROVERS = 6;

/** The approvers part of a draft, from saved settings (so editing a shop shows them). */
export function approversDraftOf(a: Settings["approvers"]): Pick<Draft, "approvers" | "twoAboveInr"> {
  return a ? { approvers: a.people.map((p) => ({ whatsapp: p.whatsapp, language: p.language })), twoAboveInr: a.twoAboveInr === undefined ? "" : String(a.twoAboveInr) } : {};
}

/** The approvers part of the settings, from a draft: each person gets the id `approver-<n>` (a name Guard and the relay can show), in the order given. */
export function approversFromDraft(d: Pick<Draft, "approvers" | "twoAboveInr">): { approvers?: { people: { id: string; whatsapp: string; language: string }[]; twoAboveInr?: number } } {
  const people = (d.approvers ?? []).filter((p) => p.whatsapp !== "").map((p, i) => ({ id: `approver-${i + 1}`, whatsapp: p.whatsapp, language: p.language }));
  if (people.length === 0) return {};
  return { approvers: { people, ...(d.twoAboveInr && WHOLE.test(d.twoAboveInr) ? { twoAboveInr: Number(d.twoAboveInr) } : {}) } };
}

// ---- step 4: the shop's accounts, and the secrets that go with them -----------------------------------------------------------------------

export interface SecretToWrite { name: SecretName; text: string }
export interface AccountsResult extends StepResult { secrets: SecretToWrite[]; clientEmail?: string }

/**
 * Every account the template uses, checked together. A secret left empty is kept if one already arrived (and a changed key id needs its secret
 * again). Nothing is returned for the page to show back: the caller writes `secrets` to the inbox only when `problems` is empty.
 */
export function applyAccounts(draft: Draft, body: Body, template: Template, meta: ShopMeta, calendarShared: boolean, w: Words, lang: Language = "en"): AccountsResult {
  const s = w.setup.problems;
  const problems: string[] = [];
  const secrets: SecretToWrite[] = [];
  let clientEmail: string | undefined;
  const label = w.setup.accounts;
  const take = (name: SecretName, value: string | undefined, what: string, required: boolean) => {
    const v = (value ?? "").trim();
    if (v === "") { if (required && meta.receipts[name] === undefined) problems.push(s.secretMissing(what)); return; }
    const checked = checkSecret(name, v);
    if (!checked.ok) { problems.push(name === "google_service_account.json" ? s.jsonBad : s.secretShape(what)); return; }
    secrets.push({ name, text: checked.text });
    if (checked.clientEmail) clientEmail = checked.clientEmail;
  };

  // Item 11h (decision 45): "start without WhatsApp": nothing about WhatsApp is asked; customers book and pay on the page, and the owner signs in with a passkey.
  // For an invoice follow-up shop, starting without WhatsApp automatically sets deliveryMode to "manual" (one-tap WhatsApp).
  if (template.accounts.includes("whatsapp") && body.waNone === "1") {
    draft.whatsapp = { businessNumber: "", numberId: "", none: true };
    const inv = (draft as unknown as { fees?: { invoices?: { deliveryMode?: string } } }).fees?.invoices;
    if (inv) inv.deliveryMode = "manual";
  }
  else if (template.accounts.includes("whatsapp")) {
    if (draft.ownerNumber === "") problems.push(s.ownerNumberBad);
    const business = normalizePhone(text(body.waNumber, 30));
    if (!business) problems.push(s.businessNumberBad);
    else if (draft.ownerNumber && digitsOf(business) === digitsOf(draft.ownerNumber)) problems.push(s.sameNumber);
    if (body.waProvider === "gupshup-selfserve") {
      // Item 11c: the shop's own Gupshup account. Gupshup shows no Meta phone number id, so the number itself stands in for it (generate/shop.ts does the same). The API key and
      // the callback's secret word are write-only, like every key; the token and app secret of Meta are not asked for.
      const appName = text(body.waAppName, 64);
      if (!GUPSHUP_APP_NAME.test(appName)) problems.push(s.appNameBad);
      // 25 Nov 2026: the app's id, optional: Gupshup's create call needs it, so without it the panel can read the templates' state but not submit them (wa-templates.ts)
      const appId = text(body.waAppId, 64);
      if (appId !== "" && !GUPSHUP_SELFSERVE_APP_ID.test(appId)) problems.push(waWords(lang).setup.appIdBad);
      draft.whatsapp = { businessNumber: business ?? text(body.waNumber, 30), numberId: business ? digitsOf(business) : "", provider: "gupshup-selfserve", appName, ...(appId ? { appId } : {}) };
      take("gupshup_apikey", body.waApiKey, label.whatsapp.selfServe.apiKey, true);
      take("whatsapp_path_token", body.waPathToken, label.whatsapp.selfServe.pathToken, true);
    } else {
      const numberId = text(body.waNumberId, 30);
      if (!/^\d{6,20}$/u.test(numberId)) problems.push(s.numberIdBad);
      // 25 Nov 2026: the WhatsApp Business Account the shop's templates go to, optional: Meta documents no way to read it from the number id, so it is asked here
      const wabaId = text(body.waWabaId, 30);
      if (wabaId !== "" && !META_WABA_ID.test(wabaId)) problems.push(waWords(lang).setup.wabaIdBad);
      draft.whatsapp = { businessNumber: business ?? text(body.waNumber, 30), numberId, ...(wabaId ? { wabaId } : {}) };
      take("whatsapp_token", body.waToken, label.whatsapp.token, true);
      take("whatsapp_app_secret", body.waAppSecret, label.whatsapp.appSecret, true);
    }
  }
  if (template.accounts.includes("calendar")) {
    // B72: the shop's own booking list is the default and asks for nothing. A form that ticks "also use Google Calendar" (calUse=google) must give a calendar id (and the key
    // file, where the server has no shared address). A form without the field (not a browser) is the default.
    const use = body.calUse === "google" ? "google" : "own";
    if (use === "google") {
      const id = text(body.calId, 200);
      if (id === "" || /[\s/?#]/u.test(id)) problems.push(s.calendarIdBad);
      draft.calendar = { id, use };
      // A server with its own shared address needs nothing more; without one, the shop's own key file is needed once.
      take("google_service_account.json", body.calJson, label.calendar.json, !calendarShared);
    } else draft.calendar = { id: "", use };
  }
  if (template.accounts.includes("payment")) {
    // The choice comes from the form: a provider's id. A form without one (not a browser), or with one this checkout does not have, is UPI (B71), so its UPI ID is
    // asked for: a gateway is never picked for anyone. Typed UPI boxes are kept when the form is sent back.
    const chosen = providerById(String(body.payMod ?? ""));
    const module = chosen?.gateway ? chosen : DEFAULT_PROVIDER;
    const before = draft.payment;
    draft.payment = { module: module.id, upiId: body.upiId === undefined ? before?.upiId ?? "" : text(body.upiId, 80), payee: body.upiPayee === undefined ? before?.payee ?? "" : text(body.upiPayee, 80) };
    if (!module.gateway) {
      problems.push(...upiProblems(draft.payment.upiId, draft.payment.payee, w));
      const check = validateUpiId(draft.payment.upiId);
      if (!check.valid && check.error && problems.length === 0) problems.push(check.error);
      draft.upiWarnings = check.valid && check.warnings.length > 0 ? check.warnings : undefined;
    } else {
      draft.upiWarnings = undefined;
      // a gateway's key, in the shape its own folder says (B71); its words come from the same place
      const setup = module.gateway.setup;
      const words = setup.words[lang];
      const mode = text(body.gwMode, 5);
      const keyId = text(body.gwKeyId, 60);
      if (mode !== "live" && mode !== "test") problems.push(s.modeBad);
      if (!setup.keyId.test(keyId)) problems.push(words.accounts.keyIdBad);
      else if ((mode === "live" || mode === "test") && setup.modeOf(keyId) !== mode) problems.push(words.checks.wrongMode);
      draft.gateway = { mode: mode === "test" ? "test" : "live", keyId: setup.keyId.test(keyId) ? keyId : text(body.gwKeyId, 60) };
      const secret = (body.gwKeySecret ?? "").trim();
      const keyChanged = meta.gateway?.keyId !== keyId || meta.gateway?.provider !== module.id;
      if (secret === "" && (keyChanged || meta.receipts[setup.secrets.key] === undefined)) problems.push(s.secretMissing(words.accounts.keySecret));
      else if (secret !== "" && setup.keyId.test(keyId)) {
        const checked = checkSecret(setup.secrets.key, `${keyId}:${secret}`);
        if (checked.ok) secrets.push({ name: setup.secrets.key, text: checked.text }); else problems.push(s.secretShape(words.accounts.keySecret));
      }
      take(setup.secrets.webhook, body.gwWebhook, words.accounts.webhookSecret, true);
    }
  }
  const expected = text(body.expectedBookings, 6);
  if (expected !== "" && !WHOLE.test(expected)) problems.push(s.expectedBad);
  draft.expectedBookings = WHOLE.test(expected) ? expected : "";
  return { problems, secrets, ...(clientEmail ? { clientEmail } : {}) };
}

/** The shop's UPI ID and payee name, refused in the person's language. The shared checks (modules/payments/providers/upi/link.ts) decide; this only picks the sentence that says why. */
export function upiProblems(id: string, payee: string, w: Words): string[] {
  const u = w.upi.problems;
  const out: string[] = [];
  if (vpaProblem(id) !== null) out.push(id.trim() === "" ? u.idEmpty : !id.includes("@") ? u.idNoAt(id.trim()) : u.idShape(id.trim()));
  if (payeeProblem(payee) !== null) out.push(payee.trim() === "" ? u.payeeEmpty : /[\p{Cc}\n\r\t]/u.test(payee) ? u.payeeOneLine : u.payeeLong);
  return out;
}

// ---- the settings, and the folder ---------------------------------------------------------------------------------------------------------

/** `lost`: names of saved students whose hidden details could not be carried over (keep.ts studentsWithoutSafeMatch); only Fees sets it. */
export type Built = { ok: true; settings: Settings; lost?: string[] } | { ok: false; errors: string[] };

/**
 * The demo's own form-to-settings, then this step's languages, owner and window on top; validateSettings is the last word. `saved` is the shop's settings.json as written, for a shop
 * being changed (17 Nov, item 7): the form then starts from what the shop has (its hold minutes, reminders, slots, per-day hours and a service's chair, not the example's), and what
 * the form does not show is put back by keepHidden before the check. Left out (a new shop, a preview): the example is the start, as before.
 */
export function buildSettings(draft: Draft, example: Settings, saved?: unknown): Built {
  const checkedSaved = saved === undefined ? undefined : validateSettings(saved);
  // The base is checked again by settingsFromForm (applyLanguage), so it must be valid as INPUT: a checked `assistant` block (`morningAt`) is not (assistantSettingsJson says why).
  // The block is not the form's, so it is left out of the base and comes back from the saved file in keepHidden (and withCharacter at the save).
  const { assistant: _assistant, ...checkedBase } = (checkedSaved?.ok ? checkedSaved.settings : example) as Settings;
  const base = checkedBase as Settings;
  const first = settingsFromForm({ ...draft.form, language: draft.primaryLanguage }, base);
  if (!first.ok) return first;
  const s = first.settings;
  const deposit = s.deposit.amountInr;
  const languages: Language[] = [draft.primaryLanguage as Language, ...(draft.otherLanguages as Language[])];
  const raw = {
    ...s,
    calendar: { module: draft.calendar?.use === "google" ? "google" : "own" }, // B72
    payment: paymentBlock(draft),
    languages,
    owner: { whatsapp: ownerWhatsappForSettings(draft), language: draft.ownerLanguage },
    ...approversFromDraft(draft),
    cancellation: { windowHours: WHOLE.test(draft.windowHours) ? Number(draft.windowHours) : s.cancellation.windowHours, refundLimitInr: Math.max(base.cancellation.refundLimitInr, deposit) },
  };
  // `approvers` is the form's own: left out of `raw` when the Operator gave none, so keepHidden deletes the saved ones too
  const written = (saved === undefined ? raw : keepHidden(raw, saved, KEEP.bookings)) as Record<string, unknown>;
  // E1: the discount block from the boxes, its floors on the ids the services got now (the form's rows that are not empty, in order, are settingsFromForm's services)
  const rows = draft.form.services.filter((r) => !(r.name === "" && r.price === ""));
  const shown = s.services.map((sv, i) => ({ id: sv.id, name: rows[i]?.name ?? "" }));
  return validateSettings(withDiscounts(written, discountBlock(draft.discounts, shown, written, saved, "services")));
}

/**
 * Item 11b: the WhatsApp provider runtime.json already names (`"provider": "gupshup"` and its `appId`), carried into a runtime.json the panel writes again. The panel has
 * no step for it yet (modules/Deferred.md), so a shop moved to Gupshup by hand keeps it when someone edits it here. A runtime.json with no provider is left as made.
 */
export function keepWhatsAppProvider(runtime: Record<string, unknown>, before: unknown, whatsapp?: Draft["whatsapp"]): Record<string, unknown> {
  const services = runtime.services as { messaging?: Record<string, unknown> };
  if (!services.messaging) return runtime; // item 11h: a shop with no WhatsApp has no provider to keep
  // Item 11c: the setup now has the step for it. A shop whose draft picked its own Gupshup account is written as one; its number is `sourceNumber` (digits, with the country code).
  // 25 Nov 2026: the app's id from the step when it was given there, else the one runtime.json had (a draft from before the step asked for it)
  if (whatsapp?.provider === "gupshup-selfserve") {
    const prior = (before as { services?: { messaging?: { appId?: unknown } } } | undefined)?.services?.messaging;
    const appId = whatsapp.appId ?? prior?.appId;
    return { ...runtime, services: { ...services, messaging: { ...services.messaging, provider: "gupshup-selfserve", appName: whatsapp.appName, sourceNumber: digitsOf(whatsapp.businessNumber), ...(appId !== undefined ? { appId } : {}) } } };
  }
  const m = (before as { services?: { messaging?: { provider?: unknown; appId?: unknown; wabaId?: unknown } } } | undefined)?.services?.messaging;
  // 25 Nov 2026: a Meta direct shop's WhatsApp Business Account (its templates' account): the step's, else the one it had
  const wabaId = whatsapp?.wabaId ?? (m?.provider === undefined && typeof m?.wabaId === "string" ? m.wabaId : undefined);
  const asMeta = wabaId ? { ...runtime, services: { ...services, messaging: { ...services.messaging, wabaId } } } : runtime;
  // no provider named before, or a self-serve shop whose draft now says Meta direct (the Operator switched it on purpose): written as Meta, as made
  if (!m || m.provider === undefined || m.provider === "gupshup-selfserve") return asMeta;
  return { ...runtime, services: { ...services, messaging: { ...services.messaging, provider: m.provider, ...(m.appId !== undefined ? { appId: m.appId } : {}) } } };
}

/**
 * runtime.json: who things are. Where they are (hosts, ports, token files) is the deployer's. A payments service is named only for a shop that chose a gateway (B71).
 * Item 11h (decision 45): no WhatsApp number (the Operator ticked "start without WhatsApp"), no messaging service: the shop runs on its page alone.
 */
export function runtimeFor(calendarId: string, phoneNumberId: string, serverModel?: { wire: string; model: string }, gateway = false): Record<string, unknown> {
  return {
    mode: "live", tickSeconds: 30,
    // B72: no calendar id means the shop's own booking list, and runtime.json names no calendar at all
    services: { ...(gateway ? { payments: {} } : {}), ...(calendarId !== "" ? { calendar: { calendarId } } : {}), ...(phoneNumberId !== "" ? { messaging: { phoneNumberId } } : {}), timeoutMs: 20_000 },
    ...(serverModel ? { parser: { wire: serverModel.wire, model: serverModel.model } } : {}),
  };
}
