// Tests for non-technical onboarding simplifications in the panel:
// Quick Import (menu/price-list + student/batch CSV), UPI VPA validator, structured forms for parts/plans/rental,
// expanded form limits, Web+UPI-first layout (zero-JS / strict CSP), and PII-free Operator auto-claim payloads (ADR-0055).
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { MAX_SERVICES } from "../../../templates/commerce/bookings/demo/personalise.ts";
import { glowSalon } from "../../../templates/commerce/bookings/src/harness.ts";
import { validateSettings as validateBookings } from "../../../templates/commerce/bookings/src/settings.ts";
import { validateSettings as validateFees } from "../../../templates/education/fees/src/settings.ts";
import { validateSettings as validateOrders } from "../../../templates/commerce/orders/src/settings.ts";
import { applyQuickImportToDraft, parseMenuText, parseStudentsCsv } from "../quick-import.ts";
import { validateUpiId } from "../upi-validate.ts";
import { ClaimPrivacyError, assertPiiFreeClaimPayload, buildOperatorClaimPayload, readOperatorClaim, writeOperatorClaim } from "../operator-claim.ts";
import { MAX_BATCHES, newFeesDraft } from "../fees.ts";
import { MAX_ITEMS, applyOrdersBusiness, applyOrdersRules, buildOrdersSettings, newOrdersDraft, parsePlanWeekdays, planLine } from "../orders.ts";
import { MAX_PANEL_APPROVERS, applyAccounts, applyBusiness, applyDeposit, applyLanguages, buildSettings, newDraft } from "../setup.ts";
import { addPart, exampleBlock, partBlockFromForm } from "../parts.ts";
import { partsPage } from "../views-parts.ts";
import { setupStepPage } from "../views.ts";
import { WORDS } from "../languages.ts";
import type { Template } from "../templates.ts";

const readJson = (rel: string): any => JSON.parse(readFileSync(new URL(rel, import.meta.url), "utf8"));
const bookingsTpl: Template = { id: "bookings", folder: "", setup: "bookings", settingsExample: "", accounts: ["whatsapp", "calendar", "payment"], steps: ["business", "deposit", "languages", "accounts", "character", "checks"], version: "0.2.0" };
const ordersTpl: Template = { id: "orders", folder: "", setup: "orders", settingsExample: "", accounts: ["whatsapp", "payment"], steps: ["business", "deposit", "languages", "accounts", "character", "checks"], version: "0.2.0" };
const feesTpl: Template = { id: "fees", folder: "", setup: "fees", settingsExample: "", accounts: ["whatsapp", "payment"], steps: ["business", "deposit", "languages", "accounts", "character", "checks"], version: "0.2.0" };
const NOW = "2026-12-08T10:00:00Z";

test("parseMenuText parses dash, comma, pipe, currency, duration, and bullet formats deterministically", () => {
  const input = [
    "# Salon price list",
    "Service, Price, Minutes",
    "1. Haircut - 300 - 30m",
    "Facial, 800, 45",
    "- Hair Spa — ₹1200 (1h)",
    "Beard Trim | Rs. 150 | 15 min",
    "Manicure: ₹500",
    "Haircut - 350 - 30m",
    "Just text without price",
  ].join("\n");
  const res = parseMenuText(input);
  assert.deepEqual(res.services, [
    { name: "Haircut", priceInr: 300, minutes: 30 },
    { name: "Facial", priceInr: 800, minutes: 45 },
    { name: "Hair Spa", priceInr: 1200, minutes: 60 },
    { name: "Beard Trim", priceInr: 150, minutes: 15 },
    { name: "Manicure", priceInr: 500, minutes: 30 },
  ]);
  assert.equal(res.skipped.length, 2);
  assert.match(res.skipped[0].reason, /Duplicate/u);
  assert.match(res.skipped[1].reason, /Expected a name and price/u);
});

test("parseStudentsCsv parses quoted CSV/TSV, skips headers, normalizes Indian numbers, and extracts unique batches with fees", () => {
  const csv = [
    "Student Name, Parent Phone, Batch, Monthly Fee",
    'Aarav Sharma, "98111 11111", Class 8, 1200',
    "Meera Nair, 09822222222, Class 10, ₹1800",
    "Kiran Rao, +919833333333, Class 8",
    "Bad Row, 12345, Class 8",
    "Aarav Sharma, +919811111111, Class 8, 1200",
  ].join("\n");
  const res = parseStudentsCsv(csv);
  assert.equal(res.students.length, 3);
  assert.deepEqual(res.students[0], { name: "Aarav Sharma", phone: "+919811111111", batch: "Class 8", feeInr: 1200 });
  assert.deepEqual(res.students[1], { name: "Meera Nair", phone: "+919822222222", batch: "Class 10", feeInr: 1800 });
  assert.deepEqual(res.batches, [
    { name: "Class 8", fee: "1200" },
    { name: "Class 10", fee: "1800" },
  ]);
  assert.equal(res.skipped.length, 2);
});

test("applyQuickImportToDraft prefills bookings, orders, and fees drafts in memory without touching disk", () => {
  const bDraft = newDraft("d1", "a1", bookingsTpl, glowSalon(), NOW);
  const bOut = applyQuickImportToDraft(bDraft, "Haircut - 300 - 30m\nFacial, 800, 45\nPedicure | 600 | 45m", "bookings");
  assert.equal(bOut.ok, true);
  assert.equal(bOut.imported, 3);
  assert.equal(bDraft.form.services.length, MAX_SERVICES);
  assert.equal(bDraft.form.services[0].name, "Haircut");
  assert.equal(bDraft.form.services[1].price, "800");
  assert.equal(bDraft.form.services[2].minutes, "45");

  const ordersEx = validateOrders(readJson("../../../templates/commerce/orders/settings/annapurna-tiffins.example.json"));
  assert.ok(ordersEx.ok);
  const oDraft = newOrdersDraft("d2", "a1", ordersTpl, ordersEx.settings, NOW);
  const oOut = applyQuickImportToDraft(oDraft, "Veg Thali - 120 - 25\nCurd Cup, 25, 40", "orders");
  assert.equal(oOut.ok, true);
  assert.equal(oOut.imported, 2);
  assert.equal((oDraft as any).orders.menu, "Veg Thali, 120, 25\nCurd Cup, 25, 40");

  const feesEx = validateFees(readJson("../../../templates/education/fees/settings/bright-tuition-upi.example.json"));
  assert.ok(feesEx.ok);
  const fDraft = newFeesDraft("d3", "a1", feesTpl, feesEx.settings, NOW);
  const fOut = applyQuickImportToDraft(fDraft, "Aarav, 98111 11111, Class 8, 1200\nDiya, 98222 22222, Class 9, 1500", "fees");
  assert.equal(fOut.ok, true);
  assert.equal(fOut.imported, 2);
  assert.equal((fDraft as any).fees.batches[0].name, "Class 8");
  assert.equal((fDraft as any).fees.batches[1].fee, "1500");
  assert.match((fDraft as any).fees.students, /Aarav, \+919811111111, Class 8/u);
});

test("validateUpiId recognizes known handles, catches email addresses and typos, and warns softly on unknown handles", () => {
  const ok = validateUpiId("GlowSalon@OkICICI");
  assert.equal(ok.valid, true);
  assert.equal(ok.normalized, "glowsalon@okicici");
  assert.equal(ok.knownHandle, true);
  assert.equal(ok.provider, "Google Pay (ICICI Bank)");
  assert.deepEqual(ok.warnings, []);

  const email = validateUpiId("glowsalon@gmail.com");
  assert.equal(email.valid, false);
  assert.match(email.error!, /email address/u);

  const typo = validateUpiId("shop@okicic");
  assert.equal(typo.valid, true);
  assert.equal(typo.knownHandle, false);
  assert.equal(typo.suggestion, "shop@okicici");
  assert.ok(typo.warnings.length > 0);

  const gpay = validateUpiId("shop@gpay");
  assert.equal(gpay.valid, true);
  assert.equal(gpay.knownHandle, false);
  assert.match(gpay.warnings[0], /okaxis/u);

  const customBank = validateUpiId("shop@newcoopbank");
  assert.equal(customBank.valid, true);
  assert.equal(customBank.knownHandle, false);
  assert.match(customBank.warnings[0], /not in the list of common UPI handles/u);
});

test("expanded form limits support 12 services, 16 batches, 100 items, and 6 approvers", () => {
  assert.equal(MAX_SERVICES, 12);
  assert.equal(MAX_BATCHES, 16);
  assert.equal(MAX_ITEMS, 100);
  assert.equal(MAX_PANEL_APPROVERS, 6);
});

test("structured rental & slot options build valid Bookings settings with resources and custom slot/buffer minutes", () => {
  const d = newDraft("d-rent", "a1", bookingsTpl, glowSalon(), NOW);
  const res = applyBusiness(d, {
    name: "Hosahalli Hiring",
    svc_name_0: "Rotavator Half Day", svc_price_0: "3200", svc_minutes_0: "240", svc_resource_0: "tractor",
    svc_name_1: "Sprayer Half Day", svc_price_1: "2400", svc_minutes_1: "240", svc_resource_1: "sprayer",
    opens: "06:00", closes: "18:00", day_1: "on", day_2: "on", day_3: "on",
    capacity: "2", slotMinutes: "120", bufferMinutes: "60", resourcesText: "tractor = 2\nsprayer = 1",
  }, WORDS.en);
  assert.deepEqual(res.problems, []);
  assert.deepEqual(applyDeposit(d, { deposit: "1000", window: "24" }, WORDS.en).problems, []);
  assert.deepEqual(applyLanguages(d, { primary: "en", ownerLanguage: "en", ownerNumber: "9876543210" }, WORDS.en).problems, []);
  const acc = applyAccounts(d, { waNone: "1", payMod: "upi", upiId: "hosahalli@okicici", upiPayee: "Hosahalli Hiring" }, bookingsTpl, { schema: 1, receipts: {} }, false, WORDS.en);
  assert.deepEqual(acc.problems, []);
  const built = buildSettings(d, glowSalon());
  assert.ok(built.ok, built.ok ? "" : built.errors.join("; "));
  if (!built.ok) return;
  assert.equal(built.settings.slotMinutes, 120);
  assert.equal(built.settings.bufferMinutes, 60);
  assert.deepEqual(built.settings.resources, { shop: 2, tractor: 2, sprayer: 1 });
  assert.equal(built.settings.services[0].resource, "tractor");
  assert.equal(built.settings.services[1].resource, "sprayer");
});

test("structured monthly plans build valid Orders settings without raw JSON", () => {
  assert.deepEqual(parsePlanWeekdays("Mon-Fri"), [1, 2, 3, 4, 5]);
  assert.deepEqual(parsePlanWeekdays("Daily"), [0, 1, 2, 3, 4, 5, 6]);
  assert.deepEqual(planLine("Weekday Lunch, lunch, Mon-Fri, 2400"), { name: "Weekday Lunch", slot: "lunch", weekdays: [1, 2, 3, 4, 5], price: "2400" });

  const ordersEx = validateOrders(readJson("../../../templates/commerce/orders/settings/annapurna-tiffins.example.json"));
  assert.ok(ordersEx.ok);
  const d = newOrdersDraft("d-plan", "a1", ordersTpl, ordersEx.settings, NOW);
  assert.deepEqual(applyOrdersBusiness(d, { name: "Annapurna Tiffins", address: "Kochi", menu: "Veg Thali, 120, 20" }, WORDS.en).problems, []);
  const rulesRes = applyOrdersRules(d, {
    cutoffDays: "1", cutoffTime: "20:00", pickup: "12:00-13:00, lunch", delivery: "", area: "",
    advanceMode: "part", advancePercent: "50", holdMinutes: "30",
    maxPerDay: "20", maxItems: "10", daysAhead: "7", windowHours: "6", refund: "300", approveOver: "1000",
    plansText: "Weekday Lunch, lunch, Mon-Fri, 2400", plansCutoffDays: "1", plansCutoffTime: "20:00", plansCredits: "carry",
  }, WORDS.en);
  assert.deepEqual(rulesRes.problems, []);
  assert.deepEqual(applyLanguages(d, { primary: "en", ownerLanguage: "en", ownerNumber: "9876543210" }, WORDS.en).problems, []);
  assert.deepEqual(applyAccounts(d, { waNone: "1", payMod: "upi", upiId: "annapurna@okicici", upiPayee: "Annapurna" }, ordersTpl, { schema: 1, receipts: {} }, false, WORDS.en).problems, []);
  const built = buildOrdersSettings(d, ordersEx.settings);
  assert.ok(built.ok, built.ok ? "" : built.errors.join("; "));
  const plans = (built as any).settings.plans;
  assert.equal(plans.types.length, 1);
  assert.equal(plans.types[0].slotId, "lunch");
  assert.equal(plans.types[0].priceInr, 2400);
  assert.equal(plans.credits, "carry");
});

test("partBlockFromForm builds valid orders and stock-orders parts from structured form fields (no raw JSON)", () => {
  const credit = readJson("../../../templates/education/fees/settings/hardware-credit.example.json");
  const holdEx = exampleBlock("orders", readJson("../../../templates/commerce/orders/settings/ganesh-electricals-hold.example.json"));
  const ordersForm = partBlockFromForm("orders", {
    orders_menu: "LED Bulb 9W, 120, 50\nExtension Board, 350, 15",
    orders_pickup: "10:00-19:00, counter",
    orders_cutoff_days: "0",
    orders_cutoff_time: "18:00",
    orders_advance: "none",
  }, holdEx, ["en", "hi", "ml", "kn"]);
  assert.ok(ordersForm.ok, ordersForm.ok ? "" : ordersForm.errors.join("; "));
  const added = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: ordersForm.block });
  assert.ok(added.ok, added.ok ? "" : added.errors.join("; "));

  const stockEx = exampleBlock("stock-orders", readJson("../../../templates/commerce/stock-orders/settings/glow-salon.example.json"));
  const stockForm = partBlockFromForm("stock-orders", {
    stock_supplier_name: "Kochi Electricals",
    stock_supplier_phone: "98450 12345",
    stock_catalogue: "LED Bulb 9W, box, 900",
    stock_max_order: "15000",
    stock_monthly_budget: "60000",
  }, stockEx, ["en", "hi", "ml", "kn"]);
  assert.ok(stockForm.ok, stockForm.ok ? "" : stockForm.errors.join("; "));
  const added2 = addPart({ settings: added.settings, lock: added.lock, part: "stock-orders", block: stockForm.block });
  assert.ok(added2.ok, added2.ok ? "" : added2.errors.join("; "));
});

test("auto-claim Operator shop notification payload enforces strict ADR-0055 PII-free boundary", () => {
  const dir = mkdtempSync(join(tmpdir(), "geo-claim-"));
  try {
    const claim = buildOperatorClaimPayload({
      shopId: "glow-salon",
      operatorPartnerId: "op_divya_kochi",
      template: "bookings",
      isGateway: false,
      hasWhatsApp: false,
      claimedAt: NOW,
    });
    assert.equal(claim.payment_mode, "upi");
    assert.equal(claim.channel_mode, "web-only");
    const file = writeOperatorClaim(dir, claim);
    assert.equal(existsSync(file), true);
    assert.deepEqual(readOperatorClaim(dir, "glow-salon"), claim);

    assert.throws(() => buildOperatorClaimPayload({
      shopId: "glow-salon",
      operatorPartnerId: "divya@example.com",
      template: "bookings",
      isGateway: false,
      hasWhatsApp: false,
    }), ClaimPrivacyError);

    assert.throws(() => buildOperatorClaimPayload({
      shopId: "glow-salon",
      operatorPartnerId: "op_9876543210",
      template: "bookings",
      isGateway: false,
      hasWhatsApp: false,
    }), ClaimPrivacyError);

    assert.throws(() => assertPiiFreeClaimPayload({ ...claim, owner_phone: "+919876543210" }), ClaimPrivacyError);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("panel views remain 100% zero-JS, zero-CDN, and render Web+UPI-first quickstart and Quick Import", () => {
  const d = newDraft("d-csp", "a1", bookingsTpl, glowSalon(), NOW);
  d.upiWarnings = ['"@okicic" is not a common UPI handle. Did you mean "shop@okicici"?'];
  const ctx = { w: WORDS.en, lang: "en" as const, nonce: "n1", who: { name: "Divya", role: "partner" as const }, csrf: "tok", draftLanguage: false, path: "/setup/d-csp/4", canInvite: false };
  const baseStepView = {
    draft: d, template: bookingsTpl, steps: bookingsTpl.steps, now: 0, problems: [],
    limits: { price: "", hours: "", deposit: "", refund: "", booked: "", language: "", charge: "" },
    receipts: {}, shareAddress: undefined, webhookUrl: undefined,
  };
  const step1 = setupStepPage(ctx, baseStepView, "business");
  const step4 = setupStepPage(ctx, { ...baseStepView, now: 3 }, "accounts");
  const partsHtml = partsPage(ctx, { id: "lakshmi", name: "Sri Lakshmi", parts: ["fees"], carried: "fees", addable: [{ part: "orders", block: "{}" }] });

  for (const doc of [step1, step4, partsHtml]) {
    assert.doesNotMatch(doc, /<script\b/iu, "no <script> tags");
    assert.doesNotMatch(doc, /\son[a-z]+\s*=/iu, "no inline JS event handlers");
    assert.doesNotMatch(doc, /https?:\/\/(?:cdn\.|unpkg\.|cdnjs\.)/iu, "no external CDN links");
  }
  assert.match(step1, /action="\/setup\/d-csp\/import"/u, "Quick Import form on step 1");
  assert.match(step1, /Rental &amp; slot options/u, "rental options collapsible section");
  assert.ok(step4.indexOf('name="upiId"') < step4.indexOf('name="waNumber"'), "Web + UPI comes before optional WhatsApp");
  assert.match(step4, /Fastest launch: Web \+ UPI/u);
  assert.match(step4, /Optional — Step 2/u);
  assert.match(step4, /Did you mean/u, "UPI warning surfaced on step 4");
  assert.match(partsHtml, /name="orders_menu"/u, "structured form fields on parts page");
});
