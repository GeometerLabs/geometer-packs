/**
 * Zero-JS, strict-CSP HTML views for the Operator 3-Screen Quick Setup flow:
 * - New Shop entry section (`quickSetupEntrySection`) highlighting the 6 top
 *   functional presets right at the top of `/setup`
 * - Step 1: Pick the job & fill basics (`quickStep1Page`)
 * - Step 2: Connect WhatsApp & test ping (`quickStep2Page`)
 * - Step 3: Try one test & go live (`quickStep3Page`)
 * - Collapsible "Advanced settings" drawer (`advancedSettingsDrawer`) keeping
 *   custom character packs, voice tuning, budget overrides, and raw JSON out of
 *   the primary 3-step flow.
 *
 * Security invariants:
 * - Zero `<script>`, zero inline `style=""`, zero `on*=` attributes.
 * - Secret fields are strictly write-only (`type="password"`, never prefilled).
 * - All interpolated text passes through `html` auto-escaping.
 */
import { PERSONALITIES } from "../../modules/assistant/personality.ts";
import { DEFAULT_PROVIDER, GATEWAYS, providerById } from "../../modules/payments/providers/index.ts";
import { STRINGS } from "../../templates/commerce/bookings/report/strings.ts";
import type { CheckResult } from "./checks.ts";
import type { StoredChecks, Unmet } from "./golive.ts";
import { html, raw } from "./html.ts";
import type { Raw } from "./html.ts";
import { QUICK_SETUP_PRESETS } from "./quick-setup.ts";
import type { QuickPreset, QuickRuleChecks, WhatsAppStatus } from "./quick-setup.ts";
import { paymentModuleOf } from "./setup.ts";
import type { Draft } from "./setup.ts";
import { csrf, layout, when } from "./views.ts";
import type { Ctx } from "./views.ts";
import { activationBanner } from "./views-wizard.ts";
import type { ActivationView } from "./views-wizard.ts";
import { waChecksLine } from "./wa-templates.ts";
import type { WaView } from "./wa-templates.ts";

export type QuickStep = 1 | 2 | 3;

const QUICK_STEPS: readonly { n: QuickStep; label: string }[] = [
  { n: 1, label: "Job & basics" },
  { n: 2, label: "WhatsApp & ping" },
  { n: 3, label: "Test & go live" },
];

/** 3-step progress bar for Quick Setup (zero-JS, accessible `aria-current="step"`). */
export function quickWizardBar(current: QuickStep): Raw {
  return html`<ol class="wizard-steps quick-steps" aria-label="Quick setup step ${current} of 3">${QUICK_STEPS.map((s) => {
    const cls = s.n < current ? "done" : s.n === current ? "now" : "todo";
    const mark = s.n < current ? "✓ " : `${s.n}. `;
    return html`<li class="${cls}" ${s.n === current ? raw('aria-current="step"') : ""}>${mark}${s.label}</li>`;
  })}</ol>`;
}

/**
 * Default "Quick Setup (3 Steps)" card rendered at the top of `/setup`.
 * Highlights the 6 top functional shop presets first so Operators can start in
 * one tap without navigating through the 6-step form.
 */
export function quickSetupEntrySection(): Raw {
  return html`<section class="quick-setup-card" aria-label="Quick Setup (3 Steps)">
  <div class="quick-header">
    <h2>Quick Setup (3 Steps)</h2>
    <p class="note">Pick the job, connect WhatsApp (optional), try one test, and go live — smart defaults filled in for you.</p>
  </div>
  <div class="quick-preset-grid">${QUICK_SETUP_PRESETS.map((p) => html`<a class="quick-preset" href="/setup/quick?preset=${p.id}">
    <span class="quick-preset-title">${p.title}</span>
    <span class="quick-preset-desc">${p.tagline}</span>
  </a>`)}</div>
  <p class="mt"><a class="btn primary wide" href="/setup/quick">Start Quick Setup (3 Steps)</a></p>
</section>`;
}

const textInput = (
  label: string,
  name: string,
  value: string,
  o: { type?: string; help?: string; mode?: string; max?: number; placeholder?: string; required?: boolean } = {},
): Raw => html`<label class="field"><span>${label}</span><input name="${name}" type="${o.type ?? "text"}" value="${value}" ${o.mode ? raw(`inputmode="${o.mode}"`) : ""} ${o.placeholder ? html`placeholder="${o.placeholder}"` : ""} autocomplete="off" maxlength="${o.max ?? 120}" ${o.required ? raw("required") : ""}>${o.help ? html`<p class="help">${o.help}</p>` : ""}</label>`;

/** Write-only secret input: never renders a value attribute, only shows when a receipt arrived. */
const secretInput = (c: Ctx, label: string, name: string, receivedAt: string | undefined): Raw => html`<label class="field"><span>${label}</span>
  <input name="${name}" type="password" autocomplete="new-password" spellcheck="false" maxlength="2000">
  <p class="help">${receivedAt ? html`✓ ${c.w.setup.accounts.received(when(receivedAt, c.lang))} ${c.w.setup.accounts.keepEmpty}` : c.w.setup.accounts.neverShown}</p></label>`;

const errorsBlock = (problems: readonly string[]): Raw =>
  problems.length === 0 ? raw("") : html`<div class="errors" role="alert"><b>Please fix before continuing</b><ul>${problems.map((p) => html`<li>${p}</li>`)}</ul></div>`;

export interface AdvancedDrawerView {
  draftId?: string;
  shopId?: string;
  /** Optional inline form inputs rendered inside the drawer on Step 1. */
  step1Fields?: { characterName: string; personality: string; expectedBookings: string };
  /** Optional provider template IDs rendered inside the drawer on Step 2. */
  step2Fields?: { appId: string; wabaId: string };
  /** Sanitized, secret-free settings JSON preview (shown when settings build cleanly). */
  rawSettingsJson?: string;
  /** Optional note for templates that also ship a dedicated builder CLI preset (e.g. `jobs`). */
  builderNote?: string;
}

/**
 * Collapsible "Advanced settings" drawer separated from the 3-step primary form.
 * Always rendered collapsed by default (`<details class="advanced-drawer">`) so
 * custom character packs, voice tuning, budget overrides, and raw JSON never
 * clutter the main Operator workflow.
 */
export function advancedSettingsDrawer(v: AdvancedDrawerView): Raw {
  const fullSetupHref = v.draftId ? `/setup/${v.draftId}/1` : "/setup/other";
  const characterHref = v.draftId ? `/setup/${v.draftId}/5` : undefined;
  const voiceHref = v.shopId ? `/shops/${v.shopId}/voice` : undefined;
  const partsHref = v.shopId ? `/shops/${v.shopId}/parts` : undefined;
  return html`<details class="what advanced-drawer">
  <summary>Advanced settings (character pack, voice tuning, budget overrides, raw JSON)</summary>
  <div class="advanced-drawer-body">
    ${v.step1Fields ? html`<h3>Custom character pack</h3>
    ${textInput("Assistant name (optional)", "advCharacterName", v.step1Fields.characterName, { max: 24, help: "Leave blank to use the shop's own name." })}
    <label class="field"><span>Assistant personality</span><select name="advPersonality">
      ${PERSONALITIES.map((p) => html`<option value="${p}" ${p === v.step1Fields!.personality ? raw("selected") : ""}>${p}</option>`)}
    </select></label>
    <h3>Budget &amp; volume</h3>
    ${textInput("Expected bookings or orders per month (optional)", "expectedBookings", v.step1Fields.expectedBookings, { mode: "numeric", max: 6, help: "Used only for the running-cost estimate. Per-shop AI budget overrides are set by the server admin with geometer shop budget <shop>." })}` : ""}
    ${v.step2Fields ? html`<h3>Provider template IDs (optional)</h3>
    ${textInput("Gupshup App ID (optional)", "waAppId", v.step2Fields.appId, { max: 64, help: "Only needed if you submit WhatsApp message templates from this panel." })}
    ${textInput("Meta WABA ID (optional)", "waWabaId", v.step2Fields.wabaId, { mode: "numeric", max: 20, help: "WhatsApp Business Account ID for reading/submitting Meta templates." })}` : ""}
    <h3>Optional power tools</h3>
    <ul class="plain">
      <li class="info"><span class="mark">·</span><span><b>Custom character pack:</b> ${characterHref ? html`<a href="${characterHref}">Open full character &amp; signboard picker</a>` : "Available once you continue past Step 1."}</span></li>
      <li class="info"><span class="mark">·</span><span><b>Voice tuning:</b> ${voiceHref ? html`<a href="${voiceHref}">Configure voice notes for this shop</a>` : "Voice notes stay off by default; configure on the shop page after saving."}</span></li>
      <li class="info"><span class="mark">·</span><span><b>Budget overrides:</b> Server admins can set per-shop monthly rupee caps with <code>geometer shop budget ${v.shopId ?? "<shop>"} --monthly-inr N</code>.</span></li>
      <li class="info"><span class="mark">·</span><span><b>Full 6-step editor:</b> <a href="${fullSetupHref}">Edit every service, batch, menu item, discount, and approver</a>${partsHref ? html` · <a href="${partsHref}">Composable parts</a>` : ""}.</span></li>
      ${v.builderNote ? html`<li class="info"><span class="mark">·</span><span><b>Builder CLI option:</b> ${v.builderNote}</span></li>` : ""}
    </ul>
    ${v.rawSettingsJson ? html`<details class="what"><summary>Raw settings JSON (read-only preview, zero secrets)</summary><pre>${v.rawSettingsJson}</pre></details>` : ""}
  </div>
</details>`;
}

// ---- Step 1: Pick the job & fill basics --------------------------------------------------------------------------------------

export interface QuickStep1View {
  preset: QuickPreset;
  draft: Draft;
  draftId?: string;
  problems: string[];
  receipts: Partial<Record<string, string>>;
  rawSettingsJson?: string;
}

/** Quick Setup Step 1 — Pick the job & fill basics (Shop Name, Owner Phone, Payment Method, 2–3 plain limits). */
export function quickStep1Page(c: Ctx, v: QuickStep1View): string {
  const d = v.draft;
  const p = v.preset;
  const paying = paymentModuleOf(d);
  const action = v.draftId ? `/setup/quick/${v.draftId}/1` : "/setup/quick";
  const limits = p.limitFields(d);
  const builderNote = p.id === "repair-job-card"
    ? "Builders running the standalone Go jobs binary can also deploy templates/commerce/jobs directly."
    : p.id === "enrolment-access-desk"
      ? "Builders using CSV cohort reconciliation can also run templates/education/enrolment-desk."
      : undefined;

  return layout(
    c,
    "Step 1: Job & basics · Quick Setup",
    html`${quickWizardBar(1)}
<h1>Step 1: Pick the job &amp; fill basics</h1>
<p class="note">Start with a preset — only the shop basics and 3 plain limits are needed.</p>
${errorsBlock(v.problems)}
<section aria-label="Choose a shop job">
  <h2>Top shop jobs</h2>
  <div class="quick-preset-grid compact">${QUICK_SETUP_PRESETS.map((item) => {
    const active = item.id === p.id;
    const href = v.draftId ? `/setup/quick?preset=${item.id}` : `/setup/quick?preset=${item.id}`;
    return html`<a class="quick-preset ${active ? "active" : ""}" href="${href}" ${active ? raw('aria-current="true"') : ""}>
      <span class="quick-preset-title">${active ? "✓ " : ""}${item.title}</span>
      <span class="quick-preset-desc">${item.tagline}</span>
    </a>`;
  })}</div>
  <div class="notice"><p><b>${p.title} defaults loaded:</b> ${p.defaultsSummary}</p></div>
</section>
<form method="post" action="${action}" autocomplete="off">${csrf(c)}
  <input type="hidden" name="quickPreset" value="${p.id}">
  <h2>Shop basics</h2>
  ${textInput("Shop name", "name", d.form.name, { max: 80, placeholder: "e.g. Kaveri Distributors", required: true })}
  ${textInput("Owner phone / WhatsApp", "ownerNumber", d.ownerNumber, { type: "tel", mode: "tel", max: 30, placeholder: "+91 98765 43210", help: "Used for owner approval codes and alerts. Optional if you launch Web + UPI only." })}
  ${p.needsFirstLearner ? textInput(p.firstLearnerLabel ?? "First learner (Name, Phone)", "firstLearner", d.quickSetup?.firstLearner ?? "", { max: 120, placeholder: "Aarav Sharma, 98111 11111", help: p.firstLearnerHelp }) : ""}

  <h2>Payment method</h2>
  ${d.upiWarnings && d.upiWarnings.length > 0 ? html`<div class="notice warn" role="status"><ul>${d.upiWarnings.map((w) => html`<li>${w}</li>`)}</ul></div>` : ""}
  <fieldset class="field"><legend>How customers pay</legend>
    <label class="choice"><input type="radio" name="payMod" value="${DEFAULT_PROVIDER.id}" ${!providerById(paying)?.gateway ? raw("checked") : ""}><span><b>UPI (instant, zero gateway fee)</b><small>Payments go straight to the shop's own UPI ID; owner marks received.</small></span></label>
    ${GATEWAYS.map((g) => html`<label class="choice"><input type="radio" name="payMod" value="${g.id}" ${paying === g.id ? raw("checked") : ""}><span><b>${g.displayName}</b><small>Automatic payment confirmation and Guard-enforced refund limits.</small></span></label>`)}
  </fieldset>
  ${textInput("Shop UPI ID", "upiId", d.payment?.upiId ?? "", { max: 80, placeholder: "shopname@okicici", help: "Required when UPI is selected." })}
  ${textInput("Payee name on UPI (optional)", "upiPayee", d.payment?.payee ?? "", { max: 80, help: "Defaults to the shop name if left blank." })}
  ${GATEWAYS.map((g) => {
    const gw = g.gateway!.setup;
    const ga = gw.words[c.lang].accounts;
    return html`<details class="what" ${paying === g.id ? raw("open") : ""}><summary>${g.displayName} keys (only if ${g.displayName} is selected)</summary>
      <div class="field"><span>${ga.mode}</span><div class="days">
        <label><input type="radio" name="gwMode" value="live" ${d.gateway.mode === "live" ? raw("checked") : ""}> ${ga.modeLive}</label>
        <label><input type="radio" name="gwMode" value="test" ${d.gateway.mode === "test" ? raw("checked") : ""}> ${ga.modeTest}</label>
      </div></div>
      ${textInput(ga.keyId, "gwKeyId", paying === g.id ? d.gateway.keyId : "", { max: 60 })}
      ${secretInput(c, ga.keySecret, "gwKeySecret", v.receipts[gw.secrets.key])}
      ${secretInput(c, ga.webhookSecret, "gwWebhook", v.receipts[gw.secrets.webhook])}
    </details>`;
  })}

  <h2>Plain limits (${limits.length} rules Guard holds)</h2>
  ${limits.map((lim) => textInput(lim.label, lim.name, lim.value, { mode: "numeric", max: 12, help: lim.help }))}

  ${advancedSettingsDrawer({
    ...(v.draftId ? { draftId: v.draftId } : {}),
    ...(d.shopId ? { shopId: d.shopId } : {}),
    step1Fields: {
      characterName: d.character?.name ?? "",
      personality: d.character?.personality ?? d.suggestCharacter?.personality ?? "warm",
      expectedBookings: d.expectedBookings,
    },
    ...(v.rawSettingsJson ? { rawSettingsJson: v.rawSettingsJson } : {}),
    ...(builderNote ? { builderNote } : {}),
  })}

  <p class="mt"><button class="btn primary wide" type="submit">Continue to Step 2: WhatsApp &amp; ping</button></p>
  <p class="mt"><a class="btn" href="/setup">Back to all shop jobs</a></p>
</form>`,
  );
}

// ---- Step 2: Connect WhatsApp & test ping ------------------------------------------------------------------------------------

export interface QuickStep2View {
  preset: QuickPreset;
  draft: Draft;
  problems: string[];
  status: WhatsAppStatus;
  gupshupWebhookUrl: string;
  metaWebhookUrl: string;
  receipts: Partial<Record<string, string>>;
  pingNotice?: string;
}

/** Quick Setup Step 2 — Connect WhatsApp & test ping (Gupshup self-serve, Meta Cloud API, or Web + UPI skip). */
export function quickStep2Page(c: Ctx, v: QuickStep2View): string {
  const d = v.draft;
  const currentMode = d.whatsapp.none ? "none" : d.whatsapp.provider === "gupshup-selfserve" ? "gupshup-selfserve" : "meta";
  const statusClass =
    v.status.code === "connected" ? "live"
    : v.status.code === "needs-check" ? "attention"
    : v.status.code === "credentials-saved" ? "live"
    : "waiting";

  return layout(
    c,
    "Step 2: Connect WhatsApp · Quick Setup",
    html`${quickWizardBar(2)}
<h1>Step 2: Connect WhatsApp &amp; test ping</h1>
<p class="note">${d.form.name || v.preset.title} — connect the shop's WhatsApp now or launch Web + UPI first.</p>
${errorsBlock(v.problems)}
${v.pingNotice ? html`<div class="notice" role="status">${v.pingNotice}</div>` : ""}

<section class="notice status-panel" role="status" aria-label="WhatsApp connection status">
  <p class="big"><span class="state ${statusClass}">${v.status.label}</span></p>
  <p>${v.status.detail}</p>
</section>

<section aria-label="Webhook URLs">
  <h2>Your exact webhook URL</h2>
  <p class="note">Copy the address matching your WhatsApp provider and paste it into your provider's Webhooks screen.</p>
  <p><b>Gupshup (self-serve) callback URL:</b></p>
  <code class="addr">${v.gupshupWebhookUrl}</code>
  <p class="help">Replace <code>&lt;your-secret-word&gt;</code> with the same secret word you type below (Gupshup does not sign webhooks, so the secret path protects the inbox).</p>
  <p class="mt"><b>Meta Cloud API webhook URL:</b></p>
  <code class="addr">${v.metaWebhookUrl}</code>
</section>

<form method="post" action="/setup/quick/${d.id}/2" autocomplete="off" class="mt">${csrf(c)}
  <fieldset class="field"><legend>Choose how customers reach this shop</legend>
    <label class="choice"><input type="radio" name="waMode" value="none" ${currentMode === "none" ? raw("checked") : ""}><span><b>Start without WhatsApp (Web + UPI only)</b><small>Launch right away with your web page and counter QR. Connect WhatsApp later anytime.</small></span></label>
    <label class="choice"><input type="radio" name="waMode" value="gupshup-selfserve" ${currentMode === "gupshup-selfserve" ? raw("checked") : ""}><span><b>Gupshup (shop's own account — self-serve)</b><small>Fastest self-serve WhatsApp path; Meta charges come from the shop's own Gupshup wallet.</small></span></label>
    <label class="choice"><input type="radio" name="waMode" value="meta" ${currentMode === "meta" ? raw("checked") : ""}><span><b>Meta Cloud API (direct)</b><small>Connect a verified Meta WhatsApp Business phone number directly.</small></span></label>
  </fieldset>

  ${d.ownerNumber === "" ? textInput("Owner WhatsApp number (required if connecting WhatsApp)", "ownerNumber", d.ownerNumber, { type: "tel", mode: "tel", max: 30, placeholder: "+91 98765 43210", help: "Where Guard sends approval requests when WhatsApp is connected." }) : ""}
  ${textInput("Shop's WhatsApp business number (if connecting WhatsApp)", "waNumber", d.whatsapp.businessNumber, { type: "tel", mode: "tel", max: 30, placeholder: "+91 90000 11111", help: "Must be different from the owner's personal number." })}

  <details class="what" ${currentMode === "gupshup-selfserve" ? raw("open") : ""}>
    <summary>Gupshup self-serve settings (write-only keys)</summary>
    <ol class="guide">
      <li>Open your Gupshup app and copy the <b>App Name</b> and <b>API Key</b>.</li>
      <li>Choose any secret word (letters/digits/dashes), add it to the callback URL above, and paste it in Gupshup's Webhooks tab.</li>
      <li>Keys are written once to the Guard inbox and never displayed back in the panel.</li>
    </ol>
    ${textInput("Gupshup App Name", "waAppName", d.whatsapp.appName ?? "", { max: 64, placeholder: "myshopwa" })}
    ${secretInput(c, "Gupshup API Key", "waApiKey", v.receipts.gupshup_apikey)}
    ${secretInput(c, "Webhook secret word", "waPathToken", v.receipts.whatsapp_path_token)}
  </details>

  <details class="what" ${currentMode === "meta" ? raw("open") : ""}>
    <summary>Meta Cloud API settings (write-only keys)</summary>
    <ol class="guide">
      <li>In Meta Business Manager, copy the <b>Phone Number ID</b> and generate a permanent access token.</li>
      <li>Paste the Meta webhook URL above into your Meta App's WhatsApp Webhook configuration.</li>
      <li>Tokens and app secrets are written once to the Guard inbox and never displayed back.</li>
    </ol>
    ${textInput("Meta Phone Number ID", "waNumberId", d.whatsapp.provider ? "" : d.whatsapp.numberId, { mode: "numeric", max: 20 })}
    ${secretInput(c, "Meta Access Token", "waToken", v.receipts.whatsapp_token)}
    ${secretInput(c, "Meta App Secret", "waAppSecret", v.receipts.whatsapp_app_secret)}
  </details>

  ${advancedSettingsDrawer({
    draftId: d.id,
    ...(d.shopId ? { shopId: d.shopId } : {}),
    step2Fields: {
      appId: d.whatsapp.appId ?? "",
      wabaId: d.whatsapp.wabaId ?? "",
    },
  })}

  <p class="mt">
    <button class="btn primary wide" type="submit" name="act" value="next">Continue to Step 3: Test &amp; go live</button>
  </p>
  <p class="mt">
    <button class="btn wide" type="submit" name="act" value="ping">Save &amp; run test ping</button>
  </p>
  <p class="mt"><a class="btn" href="/setup/quick/${d.id}/1">Back to Step 1</a></p>
</form>`,
  );
}

// ---- Step 3: Try one test & go live ------------------------------------------------------------------------------------------

export interface QuickStep3View {
  preset: QuickPreset;
  draft: Draft;
  ruleChecks: QuickRuleChecks;
  limitLines: string[];
  paymentSummary: string;
  whatsappStatus: WhatsAppStatus;
  saved: boolean;
  problems: string[];
  checks?: StoredChecks;
  waTemplates?: WaView;
  deployApplied?: { at?: string };
  limits?: { proven: number; of: number };
  guardConfigured: boolean;
  unmet: Unmet[];
  ready: boolean;
  certificate?: string;
  shopId?: string;
  activation?: ActivationView;
  rawSettingsJson?: string;
}

const checkRow = (state: "ok" | "bad" | "wait", body: Raw): Raw =>
  html`<li class="${state === "ok" ? "" : state}"><span class="mark">${state === "ok" ? "✓" : state === "bad" ? "!" : "…"}</span><span>${body}</span></li>`;

function quickConnRow(r: CheckResult): Raw {
  const title = r.service === "whatsapp" ? "WhatsApp connection" : r.service === "calendar" ? "Calendar connection" : `${r.service} payment gateway`;
  const detail = r.ok
    ? (r.confirmed?.appName ? `Confirmed Gupshup app ${r.confirmed.appName}` : r.confirmed?.displayNumber ? `Confirmed number ${r.confirmed.displayNumber}` : "Read-only check passed through Guard")
    : `Needs check (${r.code.replace(/_/gu, " ")})`;
  return checkRow(r.ok ? "ok" : "bad", html`<b>${title}</b><br>${detail}`);
}

/** Quick Setup Step 3 — Try one test & go live (1 happy + 1 blocked/held rule summary, test check, Go Live). */
export function quickStep3Page(c: Ctx, v: QuickStep3View): string {
  const d = v.draft;
  const k = c.w.setup.checks;
  const hand = v.checks?.hand;

  const checkRows: Raw[] = v.saved ? [
    checkRow("ok", html`<b>Shop settings</b><br>${k.settingsOk}`),
    checkRow(
      hand ? (hand.total > 0 && hand.held === hand.total ? "ok" : "bad") : "wait",
      html`<b>Automated hand check</b><br>${hand ? STRINGS[c.lang].cert.held(hand.held, hand.total, hand.failed, hand.notTested) : k.handNotRun}`,
    ),
    checkRow(
      v.deployApplied ? "ok" : "wait",
      html`<b>Server deploy</b><br>${v.deployApplied ? k.deployApplied(when(v.deployApplied.at, c.lang)) : k.deployNot}`,
    ),
    checkRow(
      v.limits && v.limits.proven === v.limits.of && v.limits.of > 0 ? "ok" : "wait",
      html`<b>Live Guard tripwires</b><br>${v.limits ? k.limitsProven(v.limits.proven, v.limits.of) : k.limitsNot}`,
    ),
    ...(v.checks?.connections ? v.checks.connections.map(quickConnRow) : [checkRow("wait", html`${v.guardConfigured ? k.waiting : k.guardNotSet}`)]),
    ...(v.unmet.includes("owner-signin") ? [checkRow("wait", html`${k.ownerSigninWait}`)] : d.whatsapp.none ? [checkRow("ok", html`${k.ownerSigninOk}`)] : []),
    ...((l) => (l ? [checkRow(l.state, html`${l.text}`)] : []))(v.waTemplates ? waChecksLine(c.lang, v.waTemplates) : undefined),
  ] : [];

  return layout(
    c,
    "Step 3: Test & go live · Quick Setup",
    html`${quickWizardBar(3)}
<h1>Step 3: Try one test &amp; go live</h1>
<p class="big">${d.form.name || v.preset.title}</p>
<p class="note">${v.preset.title} · ${v.paymentSummary} · ${v.whatsappStatus.label}</p>
${errorsBlock(v.problems)}
${v.ready && v.activation ? activationBanner(c, v.activation) : ""}

<section aria-label="Rule check summary">
  <h2>What rules will hold (1 happy check + 1 blocked/held check)</h2>
  <div class="rule-pair">
    <div class="rule-card happy">
      <div class="rule-badge">✓ Happy check (allowed)</div>
      <p>${v.ruleChecks.happy}</p>
    </div>
    <div class="rule-card blocked">
      <div class="rule-badge">⊘ Blocked / held check (Guard limit)</div>
      <p>${v.ruleChecks.blocked}</p>
    </div>
  </div>
  ${v.limitLines.length > 0 ? html`<details class="what"><summary>All plain-language rules (${v.limitLines.length})</summary>
    <ul class="plain">${v.limitLines.map((line) => html`<li><span class="mark">✓</span><span>${line}</span></li>`)}</ul>
  </details>` : ""}
</section>

<section aria-label="Test and go live">
  <h2>Run test &amp; go live</h2>
  ${!v.saved
    ? html`<p>Save this shop configuration so Guard can verify every limit before anything goes live.</p>
      <form method="post" action="/setup/quick/${d.id}/save">${csrf(c)}
        <button class="btn primary wide" type="submit">Save shop &amp; prepare test</button>
      </form>`
    : html`<div class="notice" role="status">${k.saved}</div>
      <ul class="checks">${checkRows}</ul>
      <p class="note">${k.readOnly}</p>
      <form method="post" action="/setup/quick/${d.id}/test">${csrf(c)}
        <button class="btn wide" type="submit">Run test check</button>
      </form>
      ${v.ready
        ? html`<div class="notice mt"><p class="big">${k.ready}</p><p class="note">${k.switchOn}</p>${v.certificate ? html`<a class="btn primary" href="${v.certificate}">${k.certificate}</a>` : ""}</div>`
        : v.unmet.length > 0
          ? html`<p class="big mt">${k.notReady(v.unmet.length)}</p>`
          : html`<form method="post" action="/setup/quick/${d.id}/golive" class="mt">${csrf(c)}
              <button class="btn primary wide" type="submit">Go live</button>
            </form>`}`}
</section>

${advancedSettingsDrawer({
  draftId: d.id,
  ...(v.shopId ? { shopId: v.shopId } : {}),
  ...(v.rawSettingsJson ? { rawSettingsJson: v.rawSettingsJson } : {}),
})}

<p class="mt">
  <a class="btn" href="/setup/quick/${d.id}/2">Back to Step 2</a>
  ${v.shopId ? html` <a class="btn" href="/shops/${v.shopId}">Open shop page</a>` : ""}
</p>`,
  );
}
