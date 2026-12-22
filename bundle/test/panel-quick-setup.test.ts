// Dedicated unit & route-integration tests for the 3-Screen Quick Setup Mode:
// - Top 6 highlighted functional shop presets (Invoice Follow-Up, Repair & Alteration Job Card,
//   Enrolment & Access Desk, Bookings & Deposits, Bakery Orders, Tuition Fees) and smart defaults
// - 3-screen rendering (Job & basics -> WhatsApp & ping -> Test & go live), zero-JS / strict CSP
// - Step 2 exact webhook URLs, status indicator states, and write-only zero-secret-in-HTML invariant
// - Step 3 1 happy check + 1 blocked/held check summary and Go Live workflow
// - Collapsible Advanced-settings drawer separation (character pack, voice tuning, budget overrides, raw JSON)
// - Full in-memory `panelHandler` route integration (terms gate, CSRF, secret inbox 0600, cross-account 404)
import { test } from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import type { IncomingMessage, ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { glowSalon } from "../../templates/commerce/bookings/src/harness.ts";
import { validateSettings as validateBookings } from "../../templates/commerce/bookings/src/settings.ts";
import { validateSettings as validateFees } from "../../templates/education/fees/src/settings.ts";
import { validateSettings as validateOrders } from "../../templates/commerce/orders/src/settings.ts";
import { WORDS } from "../panel/languages.ts";
import { PHONE_TEMPLATES, PRESETS_DIR, loadPresets } from "../panel/presets.ts";
import {
  QUICK_SETUP_PRESETS,
  applyQuickStep1,
  applyQuickStep2,
  newQuickDraft,
  paymentSummaryLine,
  quickPresetById,
  quickWebhookUrl,
  sanitizePreviewJson,
  whatsappStatusOf,
} from "../panel/quick-setup.ts";
import { buildSettings } from "../panel/setup.ts";
import { SETUPS, setupOf } from "../panel/setups.ts";
import { makeInviteLink, panelHandler } from "../panel/server.ts";
import type { PanelConfig } from "../panel/config.ts";
import type { Template } from "../panel/templates.ts";
import { setupStartPage } from "../panel/views-presets.ts";
import { quickStep1Page, quickStep2Page, quickStep3Page } from "../panel/views-quick-setup.ts";
import { PRESET_WORDS } from "../panel/words-presets.ts";

const readJson = (rel: string): any => JSON.parse(readFileSync(new URL(rel, import.meta.url), "utf8"));
const panelPresets = loadPresets(PRESETS_DIR, PHONE_TEMPLATES);
const NOW = Date.parse("2026-12-22T10:00:00+05:30");
const NOW_ISO = new Date(NOW).toISOString();

const TEMPLATES: Record<string, Template> = {
  bookings: { id: "bookings", version: "0.2.0", setup: "bookings", steps: ["business", "deposit", "languages", "accounts", "character", "checks"], accounts: ["whatsapp", "calendar", "payment"], folder: "", settingsExample: "" },
  fees: { id: "fees", version: "0.2.0", setup: "fees", steps: ["business", "deposit", "languages", "accounts", "character", "checks"], accounts: ["whatsapp", "payment"], folder: "", settingsExample: "" },
  orders: { id: "orders", version: "0.2.0", setup: "orders", steps: ["business", "deposit", "languages", "accounts", "character", "checks"], accounts: ["whatsapp", "payment"], folder: "", settingsExample: "" },
};

const EXAMPLES = {
  bookings: glowSalon(),
  fees: (() => { const r = validateFees(readJson("../../templates/education/fees/settings/bright-tuition-upi.example.json")); assert.ok(r.ok); return r.settings; })(),
  orders: (() => { const r = validateOrders(readJson("../../templates/commerce/orders/settings/sweet-crumbs.example.json")); assert.ok(r.ok); return r.settings; })(),
};

const CTX = {
  w: WORDS.en,
  lang: "en" as const,
  nonce: "nonce-test-1",
  who: { name: "Divya", role: "partner" as const },
  csrf: "csrf-tok",
  draftLanguage: false,
  path: "/setup/quick",
  canInvite: false,
};

/** Assert zero-JS, zero-inline-style, zero-CDN, and honest-copy invariants on rendered HTML. */
function assertStrictHtml(doc: string, label: string) {
  const withoutStyleBlock = doc.replace(/<style\b[^>]*>[\s\S]*?<\/style>/giu, "");
  assert.doesNotMatch(withoutStyleBlock, /<script\b/iu, `${label}: no <script>`);
  assert.doesNotMatch(withoutStyleBlock, /\son[a-z]+\s*=/iu, `${label}: no inline event handlers`);
  assert.doesNotMatch(withoutStyleBlock, /\sstyle\s*=/iu, `${label}: no inline styles`);
  assert.doesNotMatch(doc, /https?:\/\/(?:cdn\.|unpkg\.|cdnjs\.)/iu, `${label}: no external CDN`);
}

test("Quick Setup highlights the 6 top functional shop presets in order and every preset builds valid settings with smart defaults", () => {
  assert.deepEqual(
    QUICK_SETUP_PRESETS.map((p) => p.title),
    [
      "Invoice Follow-Up",
      "Repair & Alteration Job Card",
      "Enrolment & Access Desk",
      "Bookings & Deposits",
      "Bakery Orders",
      "Tuition Fees",
    ],
  );

  for (const qp of QUICK_SETUP_PRESETS) {
    const tpl = TEMPLATES[qp.template];
    const ex = EXAMPLES[qp.template];
    const draft = newQuickDraft({
      id: `d-${qp.id}`,
      accountId: "acct-1",
      quickPreset: qp,
      template: tpl,
      example: ex,
      panelPresets,
      lang: "en",
      now: NOW_ISO,
    });

    // Smart defaults yield 2–3 plain limit fields with non-empty default values.
    const fields = qp.limitFields(draft);
    assert.ok(fields.length >= 2 && fields.length <= 3, `${qp.id}: 2–3 plain limits`);
    for (const f of fields) assert.ok(f.value !== "", `${qp.id}: ${f.name} has smart default`);

    // Filling ONLY Shop Name, Owner Phone, UPI ID, and keeping smart default limits passes validation!
    const body: Record<string, string> = {
      name: `Demo ${qp.title}`,
      ownerNumber: "98765 43210",
      payMod: "upi",
      upiId: "demoshop@okicici",
      ...(qp.needsFirstLearner ? { firstLearner: "Aarav Sharma, 98111 11111" } : {}),
    };
    for (const f of fields) body[f.name] = f.value;

    const step1 = applyQuickStep1(draft, qp, body, { schema: 1, receipts: {} }, WORDS.en, "en");
    assert.deepEqual(step1.problems, [], `${qp.id}: Step 1 accepts minimal basics`);
    assert.equal(draft.payment?.payee, `Demo ${qp.title}`, `${qp.id}: blank payee defaults to shop name`);

    const step2 = applyQuickStep2(draft, { waMode: "none" }, { schema: 1, receipts: {} }, WORDS.en, "en");
    assert.deepEqual(step2.problems, [], `${qp.id}: Step 2 Web+UPI skip succeeds`);

    // Built settings MUST pass the real template validator (`validateSettings`)!
    const own = setupOf(tpl.setup);
    const built = own ? own.build(draft, ex) : buildSettings(draft, ex);
    assert.ok(built.ok, `${qp.id}: settings validate cleanly (${built.ok ? "" : built.errors.join("; ")})`);
    if (qp.template === "bookings") assert.ok(validateBookings(built.settings).ok);

    // Every preset exposes both 1 happy check and 1 blocked/held check summary.
    const checks = qp.ruleChecks(draft);
    assert.ok(checks.happy.length > 20, `${qp.id}: happy check summary`);
    assert.ok(checks.blocked.length > 20, `${qp.id}: blocked/held check summary`);
  }
});

test("New Shop entry (/setup) highlights Quick Setup (3 Steps) first while preserving every existing trade button and template contract", () => {
  const page = setupStartPage(CTX, panelPresets);
  assertStrictHtml(page, "setupStartPage");
  assert.match(page, /Quick Setup \(3 Steps\)/u);
  assert.match(page, /href="\/setup\/quick"/u);

  // All 6 highlighted functional presets appear before the full trade list.
  const plain = page.replace(/&amp;/gu, "&");
  const firstFullPresetIdx = page.indexOf(`name="preset" value="${panelPresets[0].id}"`);
  assert.ok(firstFullPresetIdx > 0, "existing trade buttons still rendered");
  for (const qp of QUICK_SETUP_PRESETS) {
    const idx = page.indexOf(`href="/setup/quick?preset=${qp.id}"`);
    assert.ok(idx > 0 && idx < firstFullPresetIdx, `${qp.title} highlighted before full trade list`);
    assert.ok(plain.includes(qp.title), `${qp.title} title shown`);
  }

  // Preserves existing presets-flow.test.ts contracts across languages!
  assert.ok(page.includes(PRESET_WORDS.en.question));
  assert.ok(page.includes(PRESET_WORDS.en.other) && page.includes('href="/setup/other"'));
  assert.ok(!page.includes(WORDS.en.setup.templateNames.fees), "never shows templateNames.fees on /setup");
});

test("3-screen Quick Setup views render crisp steps, exact webhook URLs, status indicators, 1 happy + 1 blocked check, zero secrets, and a collapsed Advanced drawer", () => {
  const qp = quickPresetById("invoice-followup")!;
  const draft = newQuickDraft({
    id: "draftquick0001",
    accountId: "acct-1",
    quickPreset: qp,
    template: TEMPLATES.fees,
    example: EXAMPLES.fees,
    panelPresets,
    lang: "en",
    now: NOW_ISO,
  });
  draft.shopId = "kaveri-distributors";
  applyQuickStep1(draft, qp, {
    name: "Kaveri Distributors",
    ownerNumber: "+919876543210",
    payMod: "upi",
    upiId: "kaveri@okicici",
    limit_maxInvoice: "250000",
    limit_dueDays: "15",
    limit_refund: "500",
  }, { schema: 1, receipts: {} }, WORDS.en, "en");

  const built = SETUPS.fees.build(draft, EXAMPLES.fees);
  assert.ok(built.ok);
  const rawJson = sanitizePreviewJson((built as { raw?: unknown }).raw ?? built.settings);

  // Step 1 view
  const s1 = quickStep1Page(CTX, {
    preset: qp,
    draft,
    draftId: draft.id,
    problems: [],
    receipts: {},
    rawSettingsJson: rawJson,
  });
  assertStrictHtml(s1, "quickStep1Page");
  assert.match(s1, /Quick setup step 1 of 3/u);
  assert.match(s1, /Step 1: Pick the job &amp; fill basics/u);
  assert.match(s1, /name="name"[^>]*value="Kaveri Distributors"/u);
  assert.match(s1, /name="ownerNumber"/u);
  assert.match(s1, /name="payMod" value="upi"/u);
  assert.match(s1, /name="payMod" value="razorpay"/u);
  assert.match(s1, /name="limit_maxInvoice"/u);

  // Advanced drawer is present, separated, and collapsed by default (no `open` attribute).
  const advMatch1 = /<details class="what advanced-drawer"([^>]*)>/u.exec(s1);
  assert.ok(advMatch1, "Step 1 includes collapsible Advanced settings drawer");
  assert.ok(!/\bopen\b/u.test(advMatch1[1]), "Advanced drawer is collapsed by default");
  assert.match(s1, /Custom character pack/u);
  assert.match(s1, /Voice tuning/u);
  assert.match(s1, /Budget overrides/u);
  assert.match(s1, /Raw settings JSON/u);

  // Step 2 view: exact webhook URLs, status badges, and write-only zero-secret inputs
  const gupshupUrl = quickWebhookUrl({ publicUrl: "https://shops.example.test" }, draft.shopId, "gupshup-selfserve");
  const metaUrl = quickWebhookUrl({ publicUrl: "https://shops.example.test" }, draft.shopId, "meta");
  assert.equal(gupshupUrl, "https://shops.example.test/c/kaveri-distributors/webhooks/whatsapp/<your-secret-word>");
  assert.equal(metaUrl, "https://shops.example.test/c/kaveri-distributors/webhooks/whatsapp");

  const statusWeb = whatsappStatusOf(draft, {}, undefined);
  assert.equal(statusWeb.code, "web-only");
  const s2 = quickStep2Page(CTX, {
    preset: qp,
    draft,
    problems: [],
    status: statusWeb,
    gupshupWebhookUrl: gupshupUrl,
    metaWebhookUrl: metaUrl,
    receipts: { gupshup_apikey: NOW_ISO, whatsapp_path_token: NOW_ISO },
  });
  assertStrictHtml(s2, "quickStep2Page");
  assert.match(s2, /Quick setup step 2 of 3/u);
  assert.match(s2, /https:\/\/shops\.example\.test\/c\/kaveri-distributors\/webhooks\/whatsapp\/&lt;your-secret-word&gt;/u);
  assert.match(s2, /https:\/\/shops\.example\.test\/c\/kaveri-distributors\/webhooks\/whatsapp<\/code>/u);
  assert.match(s2, /Web \+ UPI only \(WhatsApp skipped\)/u);
  assert.match(s2, /Save &amp; run test ping/u);
  assert.doesNotMatch(s2, /name="waApiKey"[^>]*value=/u, "Gupshup API key input never has a value attribute");
  assert.doesNotMatch(s2, /name="waToken"[^>]*value=/u, "Meta token input never has a value attribute");
  assert.match(s2, /<details class="what advanced-drawer">/u, "Advanced drawer collapsed by default on Step 2");

  // Step 3 view: 1 happy check + 1 blocked/held check summary + Go live + Advanced drawer separation
  const s3 = quickStep3Page(CTX, {
    preset: qp,
    draft,
    ruleChecks: qp.ruleChecks(draft),
    limitLines: SETUPS.fees.limitLines(draft, EXAMPLES.fees, "en"),
    paymentSummary: paymentSummaryLine(draft),
    whatsappStatus: statusWeb,
    saved: true,
    problems: [],
    guardConfigured: true,
    unmet: [],
    ready: false,
    shopId: draft.shopId,
    rawSettingsJson: rawJson,
  });
  assertStrictHtml(s3, "quickStep3Page");
  assert.match(s3, /Quick setup step 3 of 3/u);
  assert.match(s3, /1 happy check \+ 1 blocked\/held check/u);
  assert.match(s3, /Happy check \(allowed\)/u);
  assert.match(s3, /Blocked \/ held check \(Guard limit\)/u);
  assert.match(s3, /₹2,50,000/u, "reflects shop's configured max invoice limit");
  assert.match(s3, /action="\/setup\/quick\/draftquick0001\/golive"/u, "Go live button wired");
  assert.match(s3, /<details class="what advanced-drawer">/u, "Advanced drawer collapsed by default on Step 3");
  assert.ok(s3.indexOf("Go live") < s3.indexOf('class="what advanced-drawer"'), "Go live action comes above Advanced drawer");
});

/** Minimal in-memory HTTP driver for `panelHandler` (no TCP sockets needed, runs cleanly inside sandbox). */
function inMemoryBrowser(handler: ReturnType<typeof panelHandler>) {
  const jar = new Map<string, string>();
  async function req(method: "GET" | "POST", path: string, form?: Record<string, string>) {
    const bodyStr = form ? new URLSearchParams(form).toString() : "";
    const bodyBuf = Buffer.from(bodyStr, "utf8");
    const cookie = [...jar].map(([k, v]) => `${k}=${v}`).join("; ");
    const reqObj = Object.assign(new EventEmitter(), {
      method,
      url: path,
      headers: {
        host: "panel.local",
        ...(cookie ? { cookie } : {}),
        ...(form ? { "content-type": "application/x-www-form-urlencoded", "content-length": String(bodyBuf.length) } : {}),
      },
      socket: { remoteAddress: "127.0.0.1" },
      destroy() {},
    }) as unknown as IncomingMessage;

    let status = 200;
    const headers: Record<string, string | string[]> = {};
    const chunks: Buffer[] = [];
    let finishResolve!: () => void;
    const finished = new Promise<void>((resolve) => { finishResolve = resolve; });
    const resObj = Object.assign(new EventEmitter(), {
      statusCode: 200,
      headersSent: false,
      writeHead(code: number, h: Record<string, string | string[]> = {}) {
        status = code;
        this.statusCode = code;
        this.headersSent = true;
        for (const [k, v] of Object.entries(h)) headers[k.toLowerCase()] = v;
        return this;
      },
      end(chunk?: string | Buffer) {
        if (chunk !== undefined) chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk), "utf8"));
        this.emit("finish");
        finishResolve();
      },
    }) as unknown as ServerResponse;

    const done = handler(reqObj, resObj);
    queueMicrotask(() => {
      if (bodyBuf.length > 0) reqObj.emit("data", bodyBuf);
      reqObj.emit("end");
    });
    await Promise.all([done, finished]);

    const rawCookies = headers["set-cookie"];
    for (const c of Array.isArray(rawCookies) ? rawCookies : rawCookies ? [rawCookies] : []) {
      const [pair, ...attrs] = c.split(";");
      const eq = pair.indexOf("=");
      const name = pair.slice(0, eq).trim();
      if (attrs.some((a) => /^\s*Max-Age=0\s*$/iu.test(a))) jar.delete(name);
      else jar.set(name, pair.slice(eq + 1).trim());
    }
    const text = Buffer.concat(chunks).toString("utf8");
    return { status, text, headers, location: typeof headers.location === "string" ? headers.location : undefined };
  }
  const csrfFrom = (htmlText: string) => {
    const m = /name="_csrf" value="([^"]+)"/u.exec(htmlText);
    assert.ok(m, `missing CSRF token in: ${htmlText.slice(0, 250)}`);
    return m[1];
  };
  return {
    get: (path: string) => req("GET", path),
    post: async (path: string, form: Record<string, string>, from = path) => {
      const page = await req("GET", from);
      return req("POST", path, { _csrf: csrfFrom(page.text), ...form });
    },
    rawPost: (path: string, form: Record<string, string>) => req("POST", path, form),
  };
}

test("Quick Setup routes enforce terms gate, write-only Gupshup secrets (0600, never in HTML/logs), save valid shop folder, and isolate drafts across accounts", async () => {
  const dir = mkdtempSync(join(tmpdir(), "geo-quick-panel-"));
  const logs: string[] = [];
  const config: PanelConfig = {
    serverDir: dir,
    mode: "own",
    host: "127.0.0.1",
    port: 0,
    publicUrl: "https://shops.example.test",
    trustProxy: false,
    templatesDir: new URL("../../templates/", import.meta.url).pathname,
    staleMinutes: 30,
    now: () => NOW,
    handCheck: async () => ({ ok: true as const, summary: { held: 4, total: 4, checks: 12, failedTitles: [] } }),
  };
  const handler = panelHandler(config, { log: (l) => logs.push(l) });

  try {
    // Sign up Operator Divya through a real invite link
    const divya = inMemoryBrowser(handler);
    const invLink = makeInviteLink(config, "partner", "quick-test");
    const invPath = new URL(invLink).pathname;
    const joinPage = await divya.get(invPath);
    const csrfJoin = /name="_csrf" value="([^"]+)"/u.exec(joinPage.text)![1];
    const joined = await divya.rawPost("/join", {
      _csrf: csrfJoin,
      token: invPath.slice("/join/".length),
      name: "Divya Nair",
      company: "Kochi Ops",
      handle: "divya",
      passphrase: "a long enough passphrase",
      language: "en",
    });
    assert.equal(joined.status, 303);

    // Unaccepted user hitting /setup/quick is guided through Terms first
    const gate = await divya.get("/setup/quick");
    assert.equal(gate.status, 303);
    assert.equal(gate.location, "/setup/welcome?next=%2Fsetup%2Fquick");

    // Accept terms
    const acc = await divya.post("/terms/accept", { acceptedBy: "Divya Nair", agree: "yes", next: "/setup/quick" }, "/terms");
    assert.equal(acc.status, 303);
    assert.equal(acc.location, "/setup/quick");

    // Step 1 GET renders Invoice Follow-Up preset by default
    const step1Get = await divya.get("/setup/quick?preset=invoice-followup");
    assert.equal(step1Get.status, 200);
    assertStrictHtml(step1Get.text, "GET /setup/quick");
    assert.match(step1Get.text, /Invoice Follow-Up/u);

    // Step 1 POST creates draft and redirects to Step 2
    const step1Post = await divya.post("/setup/quick", {
      quickPreset: "invoice-followup",
      name: "Kaveri Distributors",
      ownerNumber: "+91 98765 43210",
      payMod: "upi",
      upiId: "kaveri@okicici",
      limit_maxInvoice: "300000",
      limit_dueDays: "15",
      limit_refund: "500",
    }, "/setup/quick?preset=invoice-followup");
    assert.equal(step1Post.status, 303);
    assert.match(step1Post.location ?? "", /^\/setup\/quick\/[a-f0-9]+\/2$/u);
    const draftId = step1Post.location!.split("/")[3];

    // Step 2 GET shows exact webhook URL and status indicator
    const step2Get = await divya.get(`/setup/quick/${draftId}/2`);
    assert.equal(step2Get.status, 200);
    assertStrictHtml(step2Get.text, "GET step 2");
    assert.match(step2Get.text, /https:\/\/shops\.example\.test\/c\/kaveri-distributors\/webhooks\/whatsapp/u);

    // Step 2 POST with Gupshup self-serve writes secrets 0600 to secrets-inbox/ and NEVER echoes them!
    const secretApiKey = "MARKER_GUPSHUP_APIKEY_987654321";
    const secretPathToken = "MARKER-WEBHOOK-PATH-SECRET-42";
    const step2Bad = await divya.post(`/setup/quick/${draftId}/2`, {
      waMode: "gupshup-selfserve",
      waNumber: "+91 90000 11111",
      waAppName: "bad app name with spaces",
      waApiKey: secretApiKey,
      waPathToken: secretPathToken,
      act: "next",
    }, `/setup/quick/${draftId}/2`);
    assert.equal(step2Bad.status, 400);
    assert.ok(!step2Bad.text.includes(secretApiKey), "bad Step 2 never echoes API key");
    assert.ok(!step2Bad.text.includes(secretPathToken), "bad Step 2 never echoes path token");
    assert.equal(existsSync(join(dir, "secrets-inbox", "kaveri-distributors")), false, "bad Step 2 writes nothing to inbox");

    const step2Ok = await divya.post(`/setup/quick/${draftId}/2`, {
      waMode: "gupshup-selfserve",
      waNumber: "+91 90000 11111",
      waAppName: "kaveridistwa",
      waApiKey: secretApiKey,
      waPathToken: secretPathToken,
      act: "next",
    }, `/setup/quick/${draftId}/2`);
    assert.equal(step2Ok.status, 303);
    assert.equal(step2Ok.location, `/setup/quick/${draftId}/3`);

    const inboxDir = join(dir, "secrets-inbox", "kaveri-distributors");
    assert.deepEqual(readdirSync(inboxDir).sort(), ["gupshup_apikey", "whatsapp_path_token"]);
    assert.equal(readFileSync(join(inboxDir, "gupshup_apikey"), "utf8").trim(), secretApiKey);
    assert.equal(statSync(join(inboxDir, "gupshup_apikey")).mode & 0o777, 0o600);

    // Step 2 revisited shows "Credentials received" and ZERO secret values!
    const step2Again = await divya.get(`/setup/quick/${draftId}/2`);
    assert.match(step2Again.text, /Credentials received/u);
    assert.ok(!step2Again.text.includes(secretApiKey));
    assert.ok(!step2Again.text.includes(secretPathToken));

    // Step 3 GET shows 1 happy + 1 blocked/held check summary & Save button
    const step3Pre = await divya.get(`/setup/quick/${draftId}/3`);
    assert.equal(step3Pre.status, 200);
    assertStrictHtml(step3Pre.text, "GET step 3 pre-save");
    assert.match(step3Pre.text, /Happy check \(allowed\)/u);
    assert.match(step3Pre.text, /Blocked \/ held check \(Guard limit\)/u);
    assert.match(step3Pre.text, /Save shop &amp; prepare test/u);
    assert.ok(!step3Pre.text.includes(secretApiKey));
    assert.ok(!step3Pre.text.includes(secretPathToken));

    // Step 3 Save writes real settings.json, runtime.json, pathway.lock, owner.json!
    const saved = await divya.post(`/setup/quick/${draftId}/save`, {}, `/setup/quick/${draftId}/3`);
    assert.equal(saved.status, 303);
    assert.equal(saved.location, `/setup/quick/${draftId}/3`);

    const shopDir = join(dir, "shops", "kaveri-distributors");
    const savedSettings = JSON.parse(readFileSync(join(shopDir, "settings.json"), "utf8"));
    const savedRuntime = JSON.parse(readFileSync(join(shopDir, "runtime.json"), "utf8"));
    assert.equal(savedSettings.name, "Kaveri Distributors");
    assert.equal(savedSettings.invoices.maxInvoiceInr, 300000);
    assert.equal(savedSettings.invoices.deliveryMode, "whatsapp");
    assert.equal(savedRuntime.services.messaging.provider, "gupshup-selfserve");
    assert.equal(savedRuntime.services.messaging.appName, "kaveridistwa");

    // Secrets NEVER leaked into panel data, shop folder, or logs!
    const allLogs = logs.join("\n");
    assert.ok(!allLogs.includes(secretApiKey) && !allLogs.includes(secretPathToken), "no secrets in logs");
    assert.ok(!JSON.stringify(savedSettings).includes(secretApiKey), "no secrets in settings.json");
    assert.ok(!JSON.stringify(savedRuntime).includes(secretApiKey), "no secrets in runtime.json");

    // Cross-account isolation: another Operator gets 404 on Divya's Quick Setup draft
    const other = inMemoryBrowser(handler);
    const inv2 = makeInviteLink(config, "partner", "other");
    const inv2Path = new URL(inv2).pathname;
    const j2 = await other.get(inv2Path);
    const c2 = /name="_csrf" value="([^"]+)"/u.exec(j2.text)![1];
    await other.rawPost("/join", {
      _csrf: c2,
      token: inv2Path.slice("/join/".length),
      name: "Meena",
      company: "",
      handle: "meena",
      passphrase: "another long passphrase",
      language: "en",
    });
    assert.equal((await other.get(`/setup/quick/${draftId}/2`)).status, 404);
    assert.equal((await other.get(`/setup/quick/${draftId}/3`)).status, 404);
  } finally {
    await handler.settled?.();
    rmSync(dir, { recursive: true, force: true });
  }
});
