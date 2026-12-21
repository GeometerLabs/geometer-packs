// Tests for Invoice follow-up (W1.1): TypeScript settings validator, 4-language panel words,
// Fees invoices form + round-trip + "Start without WhatsApp" -> deliveryMode: "manual",
// go-live & wa-templates bypass for manual one-tap WhatsApp delivery, and composable parts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { LANGUAGES } from "../../../modules/language/languages.ts";
import { highestDueInr, parseSettings, validateSettings } from "../../../templates/education/fees/src/settings.ts";
import { partVariantOf, validateSettings as validateParts } from "../../../templates/commerce/parts/src/settings.ts";
import { applyFeesBusiness, applyFeesRules, buildFeesSettings, feesDraftFromShop, feesLimitLines, invoiceLine, newFeesDraft, newInvoicesForm } from "../fees.ts";
import { applyAccounts } from "../setup.ts";
import { SETUPS } from "../setups.ts";
import { KEEP, keepHidden } from "../keep.ts";
import { INVOICES_WORDS } from "../words-invoices.ts";
import { WORDS } from "../languages.ts";
import { createGoLive, isManualInvoices } from "../golive.ts";
import { createWaTemplates, waConfirmLines } from "../wa-templates.ts";
import { createShops } from "../shops.ts";
import { createStore } from "../store.ts";
import { plainVault } from "../vault.ts";
import { feesBusinessBody, feesRulesBody, messageCeiling, summaryFees } from "../views-fees.ts";
import { html } from "../html.ts";
import type { Template } from "../templates.ts";

const readJson = (rel: string): any => JSON.parse(readFileSync(new URL(rel, import.meta.url), "utf8"));
const example = parseSettings(readJson("../../../templates/education/fees/settings/bright-tuition-upi.example.json"));
const feesTpl: Template = { id: "fees", version: "0.2.0", setup: "fees", steps: ["business", "deposit", "languages", "accounts", "character", "checks"], accounts: ["whatsapp", "payment"], folder: "", settingsExample: "" };
const NOW = "2026-12-13T05:00:00Z";

function baseInvoiceSettings(override: Record<string, unknown> = {}) {
  return {
    name: "Kaveri Distributors",
    timezone: "Asia/Kolkata",
    languages: ["en", "hi"],
    invoices: {
      companyName: "Kaveri Distributors Pvt Ltd",
      gstin: "29ABCDE1234F1Z5",
      defaultDueDays: 15,
      reminderScheduleDays: [-3, 0, 5, 10],
      reminderHour: 10,
      maxRemindersPerInvoice: 4,
      requireBatchApproval: true,
      allowBillAttachment: false,
      maxInvoiceInr: 500_000,
      deliveryMode: "manual",
      seed: [
        { invoiceNo: "INV-101", buyerName: "Balaji Hardware", buyerPhone: "+919845011111", amountInr: 18500, dueDate: "2026-12-20", billRef: "PO-9", language: "en" },
      ],
    },
    refund: { limitInr: 500 },
    payment: { module: "upi", upi: { id: "kaveri@okicici", payee: "Kaveri Distributors" } },
    owner: { whatsapp: "+919876543210", language: "en" },
    ...override,
  };
}

test("fees settings.ts validates InvoicesSettings, fills defaults, enforces constraints, and sets highestDueInr", () => {
  const checked = validateSettings(baseInvoiceSettings());
  assert.ok(checked.ok, checked.ok ? "" : checked.errors.join("; "));
  assert.deepEqual([checked.settings.batches, checked.settings.students], [[], []]);
  assert.equal(checked.settings.invoices?.companyName, "Kaveri Distributors Pvt Ltd");
  assert.equal(checked.settings.invoices?.gstin, "29ABCDE1234F1Z5");
  assert.equal(checked.settings.invoices?.deliveryMode, "manual");
  assert.equal(checked.settings.invoices?.seed.length, 1);
  assert.equal(highestDueInr(checked.settings), 500_000);

  // defaults when minimal invoices block is given
  const minimal = validateSettings(baseInvoiceSettings({ invoices: {} }));
  assert.ok(minimal.ok, minimal.ok ? "" : minimal.errors.join("; "));
  assert.equal(minimal.settings.invoices?.companyName, "Kaveri Distributors");
  assert.equal(minimal.settings.invoices?.defaultDueDays, 15);
  assert.deepEqual(minimal.settings.invoices?.reminderScheduleDays, [-3, 0, 5, 10]);
  assert.equal(minimal.settings.invoices?.reminderHour, 10);
  assert.equal(minimal.settings.invoices?.maxRemindersPerInvoice, 4);
  assert.equal(minimal.settings.invoices?.requireBatchApproval, true);
  assert.equal(minimal.settings.invoices?.allowBillAttachment, false);
  assert.equal(minimal.settings.invoices?.maxInvoiceInr, 500_000);
  assert.equal(minimal.settings.invoices?.deliveryMode, undefined);
  assert.deepEqual(minimal.settings.invoices?.seed, []);

  // refusals
  const bad = (ov: Record<string, unknown>) => {
    const r = validateSettings(baseInvoiceSettings(ov));
    assert.equal(r.ok, false);
    return r.ok ? "" : r.errors.join(" | ");
  };
  assert.match(bad({ invoices: { deliveryMode: "sms" } }), /deliveryMode/u);
  assert.match(bad({ invoices: { defaultDueDays: 200 } }), /defaultDueDays/u);
  assert.match(bad({ invoices: { reminderScheduleDays: [0, 0] } }), /reminderScheduleDays/u);
  assert.match(bad({ invoices: { reminderHour: 3 } }), /reminderHour/u);
  assert.match(bad({ invoices: { maxRemindersPerInvoice: 0 } }), /maxRemindersPerInvoice/u);
  assert.match(bad({ invoices: { maxInvoiceInr: 0 } }), /maxInvoiceInr/u);
  assert.match(bad({ invoices: { seed: [{ invoiceNo: "INV-1", buyerName: "A", buyerPhone: "+919876543210", amountInr: 100, dueDate: "2026-12-20" }] } }), /owner's WhatsApp/u);
  assert.match(bad({ invoices: { seed: [{ invoiceNo: "INV-1", buyerName: "A", buyerPhone: "+919845011111", amountInr: 100, dueDate: "2026-02-30" }] } }), /dueDate/u);
  assert.match(bad({ invoices: { seed: [
    { invoiceNo: "INV-1", buyerName: "A", buyerPhone: "+919845011111", amountInr: 100, dueDate: "2026-12-20" },
    { invoiceNo: "inv-1", buyerName: "B", buyerPhone: "+919845022222", amountInr: 200, dueDate: "2026-12-21" },
  ] } }), /appears twice/u);
  assert.match(bad({ batches: [] }), /no batches or students/u);
  assert.match(bad({ classes: {} }), /no classes/u);
  assert.match(bad({ creditBook: { maxPerPersonInr: 50000, remindEveryDays: 7, people: [] } }), /only one mode block/u);
});

test("words-invoices.ts has all four languages in their own script with no banned claims", () => {
  const script: Record<string, RegExp> = { hi: /[ऀ-ॿ]/u, ml: /[ഀ-ൿ]/u, kn: /[ಀ-೿]/u };
  for (const l of LANGUAGES) {
    const w = INVOICES_WORDS[l];
    assert.ok(w.steps.business.length > 0 && w.steps.rules.length > 0);
    assert.ok(w.summary(3, "₹50,000").includes("3") && w.summary(3, "₹50,000").includes("₹50,000"));
    assert.ok(w.problems.lineBad(2).includes("2"));
    assert.ok(w.problems.tooMany(500).includes("500"));
    if (l !== "en") {
      assert.match(w.steps.business, script[l], `${l} uses its script`);
      assert.match(w.business.seed, script[l], `${l} seed label uses its script`);
      assert.match(w.rules.scheduleOptions.before3, script[l], `${l} before3 uses its script`);
      assert.match(w.rules.scheduleOptions.onDue, script[l], `${l} onDue uses its script`);
      assert.match(w.rules.scheduleOptions.after5, script[l], `${l} after5 uses its script`);
      assert.match(w.rules.scheduleOptions.after10, script[l], `${l} after10 uses its script`);
    } else {
      const flat = JSON.stringify(w);
      assert.doesNotMatch(flat, /\b(safe|safely|guarantee[ds]?|certified|100%|secure)\b/iu);
      assert.equal(w.rules.deliveryManual, "Send from your own WhatsApp");
      assert.equal(w.rules.deliveryWhatsapp, "Send automatically on WhatsApp");
      assert.doesNotMatch(w.rules.deliveryManual, /API|one-tap/iu);
      assert.equal(w.business.seed, "Paste bills from Tally or Excel (optional)");
      assert.ok(w.business.seedHelp.includes("Rajesh Hardware, 9845011111, INV-101, 18500, 2026-12-15"));
    }
  }
});

test("invoices form: parsing, Start without WhatsApp forces deliveryMode=manual, round-trip via feesDraftFromShop, keepHidden, and zero-JS views", () => {
  assert.deepEqual(invoiceLine("Balaji Hardware, 98450 11111, INV-101, ₹18500, 2026-12-20"), {
    buyerName: "Balaji Hardware", buyerPhone: "98450 11111", invoiceNo: "INV-101", amount: "18500", dueDate: "2026-12-20",
  });
  assert.equal(invoiceLine("Incomplete, 98450 11111, INV-101"), undefined);

  const d = newFeesDraft("d-inv", "a1", feesTpl, example, NOW);
  (d as any).fees.invoices = newInvoicesForm();
  assert.deepEqual(SETUPS.fees.titles(WORDS.en, d), INVOICES_WORDS.en.steps);

  assert.deepEqual(applyFeesBusiness(d, {
    name: "Kaveri Distributors",
    companyName: "Kaveri Distributors Pvt Ltd",
    gstin: "29ABCDE1234F1Z5",
    address: "Peenya",
    seed: "Balaji Hardware, 98450 11111, INV-101, 18500, 2026-12-20, PO-9",
  }, WORDS.en).problems, []);

  assert.deepEqual(applyFeesRules(d, {
    dueDays: "15",
    scheduleDays: "-3, 0, 5, 10",
    reminderHour: "10",
    maxReminders: "4",
    maxInvoice: "5,00,000",
    deliveryMode: "whatsapp",
    requireBatchApproval: "on",
    partAllowed: "on",
    partMin: "100",
    refund: "500",
  }, WORDS.en).problems, []);

  // "Start without WhatsApp" automatically switches deliveryMode to "manual"
  d.ownerNumber = "+919876543210";
  const acc = applyAccounts(d, { waNone: "1", payMod: "upi", upiId: "kaveri@okicici", upiPayee: "Kaveri Distributors" }, feesTpl, { schema: 1, receipts: {} }, false, WORDS.en);
  assert.deepEqual(acc.problems, []);
  assert.equal(d.whatsapp.none, true);
  assert.equal((d as any).fees.invoices.deliveryMode, "manual");

  const built = buildFeesSettings(d, example) as any;
  assert.ok(built.ok, built.errors?.join("; "));
  assert.equal(built.settings.invoices.deliveryMode, "manual");
  assert.equal(built.settings.invoices.seed[0].billRef, "PO-9");

  // round-trip through feesDraftFromShop
  const again = feesDraftFromShop("d2", "a1", "fees", "kaveri", built.settings, undefined, { schema: 1, receipts: {} } as never, NOW) as any;
  assert.equal(again.fees.invoices.companyName, "Kaveri Distributors Pvt Ltd");
  assert.equal(again.fees.invoices.gstin, "29ABCDE1234F1Z5");
  assert.equal(again.fees.invoices.deliveryMode, "manual");
  assert.match(again.fees.invoices.seed, /Balaji Hardware, \+919845011111, INV-101, 18500, 2026-12-20, PO-9/u);

  // keepHidden preserves unknown/unowned top-level keys (like assistant) while replacing owned invoices block
  const saved = { ...built.raw, assistant: { personality: "brief" } };
  const merged = keepHidden(built.raw, saved, KEEP.fees) as Record<string, unknown>;
  assert.deepEqual(merged.assistant, { personality: "brief" });
  assert.ok(KEEP.fees.owned.includes("invoices"));

  // views-fees renders zero-JS HTML + summary + ceiling + limit lines
  const ctx = { w: WORDS.en, lang: "en" as const, nonce: "n", who: { name: "Divya", role: "partner" as const }, csrf: "c", draftLanguage: false, path: "/setup/d-inv/1", canInvite: false };
  const h = { csrf: html`<input type="hidden" name="_csrf" value="c">`, text: (label: string, name: string, value: string) => html`<label>${label}<input name="${name}" value="${value}"></label>` };
  const bHtml = String(feesBusinessBody(ctx, d, "/setup/d-inv/1", "", html`<button>Next</button>`, h));
  const rHtml = String(feesRulesBody(ctx, d, "/setup/d-inv/2", "", html`<button>Next</button>`, feesLimitLines(d, example, "en"), h));
  assert.match(bHtml, /name="companyName"/u);
  assert.match(bHtml, /name="gstin"/u);
  assert.match(bHtml, /name="seed"/u);
  assert.ok(bHtml.includes("Paste bills from Tally or Excel (optional)"));
  assert.ok(bHtml.includes("Rajesh Hardware, 9845011111, INV-101, 18500, 2026-12-15"));
  assert.match(rHtml, /name="inv_sched_ui" value="1"/u);
  assert.match(rHtml, /name="inv_sched_-3" checked/u);
  assert.match(rHtml, /name="inv_sched_0" checked/u);
  assert.match(rHtml, /name="inv_sched_5" checked/u);
  assert.match(rHtml, /name="inv_sched_10" checked/u);
  assert.ok(rHtml.includes("3 days before") && rHtml.includes("On the due date") && rHtml.includes("5 days after") && rHtml.includes("10 days after"));
  assert.match(rHtml, /name="deliveryMode"/u);
  assert.ok(rHtml.includes("Send from your own WhatsApp") && rHtml.includes("Send automatically on WhatsApp"));
  assert.match(rHtml, /name="requireBatchApproval"/u);
  assert.doesNotMatch(bHtml + rHtml, /<script\b/iu);
  assert.match(summaryFees(ctx, built.settings).lines[0], /1 open bills/u);
  assert.ok(messageCeiling(ctx, built.settings, null).lines[0].includes("5"));

  // Reminder schedule checkboxes: ticked subset, empty rejection, and reminder_schedule fallback
  const dBox = newFeesDraft("d-box", "a1", feesTpl, example, NOW);
  (dBox as any).fees.invoices = newInvoicesForm();
  applyFeesBusiness(dBox, { name: "Kaveri Distributors" }, WORDS.en);
  assert.deepEqual(applyFeesRules(dBox, {
    dueDays: "15",
    inv_sched_ui: "1",
    "inv_sched_-3": "on",
    inv_sched_0: "on",
    inv_sched_10: "on",
    reminderHour: "10",
    maxReminders: "3",
    maxInvoice: "500000",
    deliveryMode: "manual",
    requireBatchApproval: "on",
    partAllowed: "on",
    partMin: "100",
    refund: "500",
  }, WORDS.en).problems, []);
  dBox.ownerNumber = "+919876543210";
  const builtBox = buildFeesSettings(dBox, example) as any;
  assert.ok(builtBox.ok, builtBox.errors?.join("; "));
  assert.deepEqual(builtBox.settings.invoices.reminderScheduleDays, [-3, 0, 10]);

  // Unchecking all boxes returns scheduleBad
  const noneBox = applyFeesRules(dBox, {
    dueDays: "15",
    inv_sched_ui: "1",
    reminderHour: "10",
    maxReminders: "3",
    maxInvoice: "500000",
    deliveryMode: "manual",
    requireBatchApproval: "on",
    partAllowed: "on",
    partMin: "100",
    refund: "500",
  }, WORDS.en);
  assert.deepEqual(noneBox.problems, [INVOICES_WORDS.en.problems.scheduleBad]);

  // Fallback to reminder_schedule when checkbox marker is absent
  assert.deepEqual(applyFeesRules(dBox, {
    dueDays: "15",
    reminder_schedule: "-3, 0, 5",
    reminderHour: "10",
    maxReminders: "3",
    maxInvoice: "500000",
    deliveryMode: "manual",
    requireBatchApproval: "on",
    partAllowed: "on",
    partMin: "100",
    refund: "500",
  }, WORDS.en).problems, []);
  assert.deepEqual((buildFeesSettings(dBox, example) as any).settings.invoices.reminderScheduleDays, [-3, 0, 5]);
});

test("golive and wa-templates allow manual one-tap WhatsApp invoice shops without WhatsApp Guard or template checks", async () => {
  const dir = mkdtempSync(join(tmpdir(), "inv-golive-"));
  try {
    const shopsDir = join(dir, "shops");
    const shopDir = join(shopsDir, "kaveri");
    mkdirSync(shopDir, { recursive: true });
    const raw = baseInvoiceSettings();
    writeFileSync(join(shopDir, "settings.json"), JSON.stringify(raw, null, 2));
    writeFileSync(join(shopDir, "pathway.lock"), "fees@0.2.0\n");
    writeFileSync(join(shopDir, "runtime.json"), JSON.stringify({ mode: "live", tickSeconds: 30, services: { timeoutMs: 20000 } }));

    const parsed = parseSettings(raw);
    assert.equal(isManualInvoices(parsed), true);
    assert.equal(isManualInvoices({ ...parsed, invoices: { ...parsed.invoices!, deliveryMode: "whatsapp" } }), false);

    // Composable parts check with invoices
    const partsRaw = {
      name: "Kaveri Desk",
      timezone: "Asia/Kolkata",
      languages: ["en", "hi"],
      owner: { whatsapp: "+919876543210", language: "en" },
      parts: {
        fees: {
          invoices: raw.invoices,
          refund: raw.refund,
          payment: raw.payment,
        },
      },
    };
    const partsChecked = validateParts(partsRaw);
    assert.ok(partsChecked.ok, partsChecked.ok ? "" : partsChecked.errors.join("; "));
    assert.equal(partVariantOf("fees", partsRaw.parts.fees), "invoices");
    assert.equal(isManualInvoices(partsChecked.settings), true);

    const store = createStore(join(dir, "panel-data"), plainVault);
    const config = {
      serverDir: dir,
      dataDir: join(dir, "panel-data"),
      shopsDir,
      handCheck: async () => ({ ok: true as const, summary: { held: 4, total: 4, checks: 12, failedTitles: [] } }),
    } as any;
    const shops = createShops(config, store);
    const goLive = createGoLive(config, shops, store);

    // Run checks WITHOUT config.guardUrl and WITHOUT WhatsApp in runtime.json
    const ran = await goLive.run("kaveri");
    assert.ok(ran);
    assert.deepEqual(ran.connections, [], "manual one-tap invoices shop needs no WhatsApp Guard connections");
    assert.ok(!goLive.unmet("kaveri", shops.settings("kaveri")).includes("connections"), "connections check is met without WhatsApp");

    // wa-templates skips template submission/read for manual invoices
    const wa = createWaTemplates(config, shops, store, () => [], () => {});
    await wa.sync("kaveri", "submit");
    assert.equal(wa.stored("kaveri"), undefined, "no WhatsApp template state stored for manual invoices");
    assert.match(waConfirmLines(wa.view("kaveri"), { manualInvoices: true }).said, /One-tap WhatsApp delivery mode/u);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
