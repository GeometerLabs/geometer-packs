// Every page the panel shows, as a function from a small view model to HTML. The shell and the style are the demo's (templates/commerce/bookings/demo/page.css,
// read, not copied) plus panel.css. No page needs JavaScript: a cheap phone loads plain forms and links. Every value goes through html``, which
// escapes by default, so a shop named <script> is text everywhere. Words come from words.ts (four languages) and, for the certificate line and
// "Show what we did", from the report's own strings.
import { characterBlock, characterStepBody } from "./views-character.ts";
import type { CharacterBlockView } from "./views-character.ts";
import { newCharacterDraft } from "./character.ts";
import { DEFAULT_PROVIDER, GATEWAYS, providerById } from "../../modules/payments/providers/index.ts";
import { readFileSync } from "node:fs";
import { LANGUAGES } from "../../modules/language/languages.ts";
import { limitChangesBlock } from "./views-limits.ts";
import type { Language } from "../../modules/language/languages.ts";
import { languageOptions } from "../../templates/commerce/bookings/demo/personalise.ts";
import type { ShopForm } from "../../templates/commerce/bookings/demo/personalise.ts";
import { STRINGS } from "../../templates/commerce/bookings/report/strings.ts";
import { formatRupees } from "./cost.ts";
import type { CostLine, MonthlyCost } from "./cost.ts";
import type { CheckResult } from "./checks.ts";
import type { LiveView, ShopStatus } from "./contract.ts";
import { presetWords } from "./words-presets.ts";
import { keepWords } from "./words-keep.ts";
import { discountBoxes } from "./discounts.ts"; // E1: the discount boxes of the deposit step
import { panelLeave } from "./words-leave.ts";
import type { LeaveView } from "./leave.ts";
import { html, raw } from "./html.ts";
import type { Raw } from "./html.ts";
import type { PlanView } from "./plan.ts";
import { draftHasWhatsApp, MAX_PANEL_APPROVERS } from "./setup.ts";
import { formatInr } from "../../modules/language/format.ts";
import type { Obligation } from "../../modules/unfinished/index.ts";
import { dayWords } from "./licence.ts";
import type { LicenceState, LicenceView } from "./licence.ts";
import type { ShopInbox } from "./inbox.ts";
import type { AssignmentFile } from "./contract.ts";
import type { Draft } from "./setup.ts";
import { paymentModuleOf } from "./setup.ts";
import type { Template } from "./templates.ts";
import type { Unmet, StoredChecks } from "./golive.ts";
import type { Words } from "./words.ts";
import { setupOf } from "./setups.ts";
import { listingsChecksPage, listingsWords } from "./listings.ts";
import { HEALTH_WORDS } from "./words-health.ts";
import { channelsBlock } from "./views-channels.ts";
import { pagesBlock } from "./views-pages.ts";
import { waChecksLine, waTemplatesBlock, waWords } from "./wa-templates.ts";
import type { WaView } from "./wa-templates.ts";
import { activationBanner, wizardBar } from "./views-wizard.ts";
import type { ActivationView } from "./views-wizard.ts";

const css = readFileSync(new URL("../../templates/commerce/bookings/demo/page.css", import.meta.url), "utf8") + readFileSync(new URL("./panel.css", import.meta.url), "utf8");

export interface Ctx {
  w: Words;
  lang: Language;
  nonce: string;
  /** The signed-in person, if any. */
  who?: { name: string; role: "builder" | "partner" };
  csrf: string;
  /** Machine-written language, not yet read by a native speaker. */
  draftLanguage: boolean;
  path: string;
  /** Builders on a server that lets them invite people. */
  canInvite: boolean;
}

const dateFmt = (lang: string) => new Intl.DateTimeFormat(`${lang}-IN-u-nu-latn`, { dateStyle: "medium", timeStyle: "short", timeZone: "Asia/Kolkata" });
// Dates are always shown in India time and Western digits, in the reader's language, so a shop owner reads the same clock the bookings use; a bad or missing date gives "" rather than "Invalid Date" on a page.
export const when = (iso: string | undefined | null, lang: string): string => (iso && Number.isFinite(Date.parse(iso)) ? dateFmt(lang).format(new Date(iso)) : "");

export const csrf = (c: Ctx) => html`<input type="hidden" name="_csrf" value="${c.csrf}">`;
/** The link to the shop's papers page (views-papers.ts). Hindi, Malayalam and Kannada machine-written, waiting for native review. */
const PAPERS_LINK: Record<Language, string> = { en: "Statements, case records and the agent's paper", hi: "विवरण, मामलों के रिकॉर्ड और एजेंट का काग़ज़", ml: "വിവരങ്ങൾ, കേസ് രേഖകൾ, ഏജന്റിന്റെ രേഖ", kn: "ವಿವರಗಳು, ಪ್ರಕರಣ ದಾಖಲೆಗಳು ಮತ್ತು ಏಜೆಂಟ್ ಕಾಗದ" };
const roleWord = (c: Ctx, role: "builder" | "partner") => c.w.roles[role];

/** Localized note shown on Step 3 when a shop can launch Web+UPI-only without an owner WhatsApp number. */
const OWNER_OPTIONAL_NOTE: Record<Language, string> = {
  en: "Optional for Web + UPI-only shops (required only if you connect WhatsApp on the next step).",
  hi: "वेब + UPI-केवल दुकानों के लिए वैकल्पिक (अगले चरण में WhatsApp जोड़ने पर ही ज़रूरी)।",
  ml: "വെബ് + UPI മാത്രം ഉള്ള കടകൾക്ക് ഇത് നിർബന്ധമല്ല (അടുത്ത ഘട്ടത്തിൽ WhatsApp കണക്റ്റ് ചെയ്യുമ്പോൾ മാത്രം മതി).",
  kn: "ವೆಬ್ + UPI ಮಾತ್ರ ಇರುವ ಅಂಗಡಿಗಳಿಗೆ ಇದು ಕಡ್ಡಾಯವಲ್ಲ (ಮುಂದಿನ ಹಂತದಲ್ಲಿ WhatsApp ಸಂಪರ್ಕಿಸಿದರೆ ಮಾತ್ರ ಅಗತ್ಯ).",
};

/** Summary label for the tucked-away passphrase sign-in form in hosted mode (server admins and invited accounts). */
const STAFF_LOGIN_LABEL: Record<Language, string> = {
  en: "Server admin sign-in",
  hi: "सर्वर एडमिन साइन-इन",
  ml: "സെർവർ അഡ്മിൻ സൈൻ-ഇൻ",
  kn: "ಸರ್ವರ್ ಅಡ್ಮಿನ್ ಸೈನ್-ಇನ್",
};

/** Calm notice on /signin/<ticket> when a saved shop draft from agents.geometer.dev/start is ready to pre-fill setup. */
const IMPORTED_DRAFT_NOTICE: Record<Language, (name: string) => string> = {
  en: (name) => `Ready to set up ${name} — your saved details will be filled in.`,
  hi: (name) => `${name} को सेटअप करने के लिए तैयार — आपका सहेजा गया विवरण पहले से भरा होगा।`,
  ml: (name) => `${name} സെറ്റപ്പ് ചെയ്യാൻ തയ്യാറാണ് — നിങ്ങൾ സേവ് ചെയ്ത വിവരങ്ങൾ ഇതിൽ നിറച്ചിരിക്കും.`,
  kn: (name) => `${name} ಸೆಟಪ್ ಮಾಡಲು ಸಿದ್ಧವಾಗಿದೆ — ನಿಮ್ಮ ಉಳಿಸಿದ ವಿವರಗಳನ್ನು ತುಂಬಲಾಗುತ್ತದೆ.`,
};

// The one page shell (head, nav, language switch, footer) every other page goes through, so the style, the escaping and the "no JavaScript needed" rule live in one place. `nav: false` is for signed-out pages.
export function layout(c: Ctx, title: string, body: Raw, options: { nav?: boolean; refreshSeconds?: number } = {}): string {
  const showNav = options.nav !== false && c.who;
  return html`<!doctype html>
<html lang="${c.lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="theme-color" content="#0f6b45">
<meta name="robots" content="noindex">
${options.refreshSeconds ? html`<meta http-equiv="refresh" content="${options.refreshSeconds}">` : ""}
<title>${title} · ${c.w.appName}</title>
<style nonce="${c.nonce}">${raw(css)}</style>
</head>
<body>
<header class="topbar"><div class="wrap">
  <a class="brand" href="/">${c.w.appName}</a>
  ${c.who ? html`<div class="who">${c.who.name} · ${roleWord(c, c.who.role)}</div>` : ""}
</div></header>
<div class="wrap">
  <nav class="langs" aria-label="${c.w.languageName}">${LANGUAGES.map((l) => html`<a href="/lang/${l}?next=${encodeURIComponent(c.path)}" lang="${l}" ${l === c.lang ? raw('aria-current="true"') : ""}>${languageName(l)}</a>`)}</nav>
  <main>${body}</main>
  ${c.draftLanguage ? html`<p class="draft">${c.w.draftNote}</p>` : ""}
</div>
${showNav ? html`<nav class="tabbar" aria-label="${c.w.appName}">
  ${tab(c, "/shops", c.w.nav.shops)}
  ${tab(c, "/inbox", c.w.inbox.nav)}
  ${tab(c, "/health", HEALTH_WORDS[c.lang].nav)}
  ${tab(c, "/setup", c.w.nav.setUp)}
  ${c.canInvite ? tab(c, "/invite", c.w.nav.invite) : ""}
  <form method="post" action="/logout" class="tab tabform"><input type="hidden" name="_csrf" value="${c.csrf}"><button class="tab" type="submit">${c.w.nav.signOut}</button></form>
</nav>` : ""}
</body>
</html>`.markup;
}

/** One tab of the bottom bar; the open one is marked aria-current (a shop's pages and /server count as Shops, a setup's as Set up). */
function tab(c: Ctx, href: string, label: string): Raw {
  const here = c.path === href || c.path.startsWith(`${href}/`) || (href === "/shops" && (c.path.startsWith("/server") || c.path.startsWith("/agents/")));
  return html`<a class="tab" href="${href}" ${here ? raw('aria-current="page"') : ""}>${label}</a>`;
}

// The plain name of a language ("Hindi" part of the "Hindi · हिन्दी" label), for sentences that name the shop's language; falls back to the code so a new language never shows blank.
export const languageName = (l: Language): string => languageOptions().find((o) => o.code === l)?.label.split(" · ")[0] ?? l;

// ---- sign in, invitations ---------------------------------------------------------------------------------------------------------------

// Sign-in form, with the "ask for a new link" line under it. On Geometer's Operator server (`partnersUrl` given) a local Operator is sent to geometer.dev first,
// where they open the panel with no passphrase (fleet-signin.ts); the passphrase form stays tucked away for server admins and anyone invited by hand.
export function loginPage(c: Ctx, o: { error?: string; handle?: string; hostedNote: boolean; /** Hosted mode: the geometer.dev account page. */ partnersUrl?: string }): string {
  const w = c.w.login;
  const passphraseForm = html`${o.error ? html`<ul class="errors" role="alert"><li>${o.error}</li></ul>` : ""}
<form method="post" action="/login" autocomplete="off">${csrf(c)}
  <label class="field"><span>${w.handle}</span><input name="handle" value="${o.handle ?? ""}" autocomplete="username" autocapitalize="none" required></label>
  <label class="field"><span>${w.passphrase}</span><input name="passphrase" type="password" autocomplete="current-password" required></label>
  <button class="btn primary" type="submit">${w.button}</button>
</form>
<p class="note">${o.partnersUrl ? w.forgotHosted : w.forgot}</p>
<p class="note">${w.byInvitation}</p>`;
  if (o.partnersUrl) {
    return layout(c, w.title, html`<h1>${w.title}</h1>
<div class="notice"><p>${w.partners}</p><p><a class="btn primary" href="${o.partnersUrl}">${w.partnersLink}</a></p></div>
<details class="staff-login"${o.error ? raw(" open") : ""}><summary>${STAFF_LOGIN_LABEL[c.lang]}</summary>
<div class="staff-login-body">${passphraseForm}</div>
</details>`, { nav: false });
  }
  return layout(c, w.title, html`<h1>${w.title}</h1>
${passphraseForm}`, { nav: false });
}

// Where an Operator's geometer.dev link lands (fleet-signin.ts). Opening it uses nothing up; the button does. The first visit asks the name (and company and
// language) the owner's monthly report will say; a returning Operator just presses the button.
export function signinPage(
  c: Ctx,
  o: {
    ticket: string;
    returning?: string;
    error?: string;
    values: { name: string; company: string; language: string };
    go?: "setup";
    draft?: { raw: string; name: string };
  },
): string {
  const w = c.w.signin;
  const j = c.w.join;
  return layout(c, w.title, html`<h1>${w.title}</h1>
<p>${o.returning ? w.welcomeBack(o.returning) : w.intro}</p>
${o.draft ? html`<div class="notice" role="status"><p>${IMPORTED_DRAFT_NOTICE[c.lang](o.draft.name)}</p></div>` : ""}
${o.error ? html`<ul class="errors" role="alert"><li>${o.error}</li></ul>` : ""}
<form method="post" action="/signin" autocomplete="off">${csrf(c)}<input type="hidden" name="ticket" value="${o.ticket}">${o.go ? html`<input type="hidden" name="go" value="${o.go}">` : ""}${o.draft ? html`<input type="hidden" name="draft" value="${o.draft.raw}">` : ""}
${o.returning ? "" : html`  <label class="field"><span>${j.name}</span><input name="name" value="${o.values.name}" maxlength="80" required></label>
  <label class="field"><span>${j.company}</span><input name="company" value="${o.values.company}" maxlength="60"><p class="help">${j.companyHelp}</p></label>
  <label class="field"><span>${j.language}</span><select name="language">${languageOptions().map((l) => html`<option value="${l.code}" ${l.code === o.values.language ? raw("selected") : ""}>${l.label}</option>`)}</select></label>
`}  <button class="btn primary" type="submit">${w.button}</button>
</form>`, { nav: false });
}

// Where a reset link lands: a new passphrase for the account it names. The link is spent only when the new passphrase is saved.
export function resetPage(c: Ctx, o: { token: string; name: string; error?: string }): string {
  const w = c.w.reset;
  return layout(c, w.title, html`<h1>${w.title}</h1>
<p>${w.intro(o.name)}</p>
${o.error ? html`<ul class="errors" role="alert"><li>${o.error}</li></ul>` : ""}
<form method="post" action="/reset" autocomplete="off">${csrf(c)}<input type="hidden" name="token" value="${o.token}">
  <label class="field"><span>${c.w.join.passphrase}</span><input name="passphrase" type="password" autocomplete="new-password" required><p class="help">${c.w.join.passphraseHelp}</p></label>
  <button class="btn primary" type="submit">${w.button}</button>
</form>`, { nav: false });
}

// Where an invite link lands: the person picks a name and passphrase. `values` is refilled after an error so a phone user does not retype everything.
export function joinPage(c: Ctx, o: { token: string; role: "builder" | "partner"; error?: string; values: { name: string; company: string; handle: string; language: string } }): string {
  const w = c.w.join;
  return layout(c, w.title(roleWord(c, o.role)), html`<h1>${w.title(roleWord(c, o.role))}</h1>
<p>${w.intro}</p>
${o.error ? html`<ul class="errors" role="alert"><li>${o.error}</li></ul>` : ""}
<form method="post" action="/join" autocomplete="off">${csrf(c)}<input type="hidden" name="token" value="${o.token}">
  <label class="field"><span>${w.name}</span><input name="name" value="${o.values.name}" maxlength="80" required></label>
  <label class="field"><span>${w.company}</span><input name="company" value="${o.values.company}" maxlength="60"><p class="help">${w.companyHelp}</p></label>
  <label class="field"><span>${w.handle}</span><input name="handle" value="${o.values.handle}" autocapitalize="none" maxlength="40" required><p class="help">${w.handleHelp}</p></label>
  <label class="field"><span>${w.passphrase}</span><input name="passphrase" type="password" autocomplete="new-password" required><p class="help">${w.passphraseHelp}</p></label>
  <label class="field"><span>${w.language}</span><select name="language">${languageOptions().map((l) => html`<option value="${l.code}" ${l.code === o.values.language ? raw("selected") : ""}>${l.label}</option>`)}</select></label>
  <button class="btn primary" type="submit">${w.button}</button>
</form>`, { nav: false });
}

// Make-an-invite page; `hostedOnly` replaces the form with an explanation, because on Geometer's server only its owner may invite.
export function invitePage(c: Ctx, o: { link?: string; hostedOnly: boolean }): string {
  const w = c.w.invite;
  if (o.hostedOnly) return layout(c, w.title, html`<h1>${w.title}</h1><p>${w.hostedOnly}</p>`);
  return layout(c, w.title, html`<h1>${w.title}</h1>
${o.link ? html`<div class="notice"><p>${w.made}</p><code class="addr">${o.link}</code><p class="note">${w.copy}</p></div>` : ""}
<form method="post" action="/invite" autocomplete="off">${csrf(c)}
  <label class="field"><span>${w.role}</span><select name="role"><option value="partner">${c.w.roles.partner}</option><option value="builder">${c.w.roles.builder}</option></select></label>
  <label class="field"><span>${w.note}</span><input name="note" maxlength="120"></label>
  <button class="btn primary" type="submit">${w.button}</button>
</form>`);
}

// ---- the shops --------------------------------------------------------------------------------------------------------------------------

export interface ShopCardView { id: string; name: string; live: LiveView; limits?: { proven: number; of: number }; version?: string; setUpBy?: string; /** The licence, when it is not in order: a state of the lease, or `none` when the lease does not list the shop (decision 39). */ licence?: LicenceState }

export const liveLine = (c: Ctx, live: LiveView): Raw => html`<span class="state ${live.code}">${c.w.live[live.code]}</span>`;

/** `serverToDo`: the builder's own server still needs its model, backups or key confirmation (the panel's first run); `serverLink`: show the way to "This server". */
export function shopsPage(c: Ctx, o: { all: boolean; cards: ShopCardView[]; serverToDo?: boolean; serverLink?: boolean; /** A builder's own agents, beside the shops (views-agents.ts agentsSection). */ agents?: Raw }): string {
  const w = c.w.shops;
  return layout(c, o.all ? w.titleAll : w.title, html`<h1>${o.all ? w.titleAll : w.title}</h1>
${o.serverToDo ? html`<div class="notice warn" role="status"><p><b>Finish setting up this server first:</b> the model your shops use, its key, and the nightly backups.</p><p><a class="btn primary" href="/server">This server</a></p></div>` : ""}
${o.cards.length === 0 ? html`<p class="big">${w.empty}</p><a class="btn primary" href="/setup">${w.setUp}</a>` : html`<div class="cards">${o.cards.map((s) => html`<a class="shopcard ${s.live.code}" href="/shops/${s.id}">
  <div class="name">${s.name}</div>
  <div>${liveLine(c, s.live)}</div>
  <div class="meta">${s.limits ? w.limits(s.limits.proven, s.limits.of) : w.limitsUnknown}${s.version ? html` · ${w.version(s.version)}` : ""}</div>
  <div class="meta">${s.setUpBy ? w.setUpBy(s.setUpBy) : w.setUpOnServer}</div>${s.licence && s.licence !== "active" ? html`
  <div class="meta"><b>${c.w.licence.states[s.licence]}</b></div>` : ""}</a>`)}</div>`}
${o.agents ?? ""}
${o.all ? html`<p class="mt"><a href="/stranded">${panelLeave(c.w).strandedTitle}</a></p>` : ""}
${o.serverLink && !o.serverToDo ? html`<p class="mt"><a href="/server">This server: its model, backups and keys</a></p>` : ""}`);
}

// ---- the unfinished-work inbox (B31) ------------------------------------------------------------------------------------------------------------------

/** One obligation as one plain sentence, in the reader's language. A kind with no words (a module added one) is still said, in the fallback sentence. */
export function sentenceOf(c: Ctx, o: Obligation): string {
  const w = c.w.inbox;
  if (!Object.hasOwn(w.kinds, o.kind)) return w.fallback(o.kind, o.caseId);
  const f = o.facts;
  const amount = typeof f.amountInr === "number" ? formatInr(f.amountInr) : "";
  const noun = String(f.holder ?? f.what ?? "");
  // a sentence that says where to look names the shop's gateway by its own display name (B71: from its folder); with one gateway there is no doubt which
  const gateway = typeof f.gateway === "string" ? f.gateway : GATEWAYS.map((g) => g.displayName).join(" / ");
  return w.kinds[o.kind](o.caseId, amount, typeof f.hours === "number" ? f.hours : 0, Object.hasOwn(w.variants, noun) ? w.variants[noun] : "").replaceAll("{gateway}", gateway);
}

function inboxItems(c: Ctx, shop: ShopInbox): Raw {
  const w = c.w.inbox;
  if (!shop.asOf && shop.items.length === 0) return html`<p class="note">${w.notShared}</p>`;
  return html`${shop.items.length === 0 ? html`<p class="note">${w.empty}</p>` : html`<ul class="plain">${shop.items.map((o) => html`<li class="warn"><span class="mark">!</span><span>${sentenceOf(c, o)}${o.sinceMs !== null ? html`<br><small class="note">${w.since(when(new Date(o.sinceMs).toISOString(), c.lang))}</small>` : ""}${recoveryButtons(c, shop.id, o)}</span></li>`)}</ul>`}
${shop.failed.length > 0 ? html`<p class="note">${w.failedKinds}</p>` : ""}
${shop.asOf ? html`<p class="note">${w.asOf(when(shop.asOf, c.lang))}</p>` : ""}`;
}

/** One button for each recovery action the item offers. Each is a form that asks the shop's own agent, which does it through Guard like anything else. */
function recoveryButtons(c: Ctx, shop: string, o: Obligation): Raw {
  if (o.actions.length === 0) return raw("");
  const w = c.w.inbox;
  return html`<br>${o.actions.map((a) => html`<form method="post" action="/shops/${shop}/recover" class="inline">${csrf(c)}<input type="hidden" name="case" value="${o.caseId}"><input type="hidden" name="action" value="${a}"><button class="btn" type="submit">${Object.hasOwn(w.actions, a) ? w.actions[a] : a}</button></form> `)}`;
}

// The to-do list across a person's shops: everything waiting on a human, gathered in one place so nothing hides inside a single shop's page.
export function inboxPage(c: Ctx, o: { shops: ShopInbox[]; notice?: string }): string {
  const w = c.w.inbox;
  const total = o.shops.reduce((n, s) => n + s.items.length, 0);
  return layout(c, w.title, html`<h1>${w.title}</h1>
<p>${w.intro}</p>
${o.notice ? html`<div class="notice" role="status">${o.notice}</div>` : ""}
<p class="big">${total === 0 ? w.empty : w.count(total)}</p>
${o.shops.map((s) => html`<h2><a href="/shops/${s.id}">${s.name}</a></h2>${inboxItems(c, s)}`)}
<p class="note">${w.actionNote}</p>
<p class="note">${w.help}</p>`);
}

/** The shop page's pieces for a template with its own forms (Fees, Orders): plain text lines, already in the reader's language, so the page does not know which template made them. */
export interface TemplateSummary { heading: string; rulesHeading: string; lines: string[]; languages: string; owner: string }
export interface TemplateActivity { lines: string[]; owner: { asked: number; approved: number; denied: number } }
export interface TemplateMessages { heading: string; lines: string[]; note: string }
export interface TemplatePieces { summary: TemplateSummary; activity?: TemplateActivity; states: Record<string, string>; messages: TemplateMessages }

export interface ShopView {
  id: string;
  name: string;
  live: LiveView;
  /** 25 Nov 2026: the shop's WhatsApp message templates as its account holds them (wa-templates.ts). Left out: the shop has none. */
  waTemplates?: WaView;
  status: ShopStatus | undefined;
  stopRequestedAt?: string;
  summary: { services: string[]; hours: string[]; deposit: string; cancel: string; languages: string; owner: string } | undefined;
  /** What the shop does, in the reader's words: a preset's name in their language, or the trade the Operator typed (escaped where it is shown). Left out for a shop set up before presets. */
  trade?: string;
  /** Bookings' running-cost model. A Fees or Orders shop has none (it has `own`): the model is of bookings, and a wrong cost line is worse than none. */
  cost?: MonthlyCost;
  /** What a Fees or Orders shop's page shows in place of Bookings' summary, activity and cost (setups.ts builds it). */
  own?: TemplatePieces;
  /** Fleet's last word on the shop's plan (plan.ts). Left out when fleet has said nothing. */
  plan?: PlanView;
  /** The shop's licence (B13): shown only when the lease lists the shop. */
  licence?: LicenceView;
  activity?: { made: number; cancelled: number; moved: number; deposits: number; refunds: number; saidNo: number; owner: { asked: number; approved: number; denied: number } };
  liveCounts?: { bookings: Record<string, number>; waitingForOwner: number; needBuilder: number };
  /** This shop's unfinished work (B31), read from its exported record. */
  inbox?: ShopInbox;
  /** Block S: the owner's own asks for their file and for another Operator (leave.ts). Left out when the owner has asked for neither. */
  leave?: LeaveView;
  /** B72: the words of the link to the shop terms page; left out while the feature is off (the page does not exist then). */
  termsLink?: string;
  /** Decision 65: the label of the shop's parts page link (a shop whose template can be a part, or a parts shop). */
  partsLink?: string;
  /** B29: the word for the link to the shop's voice-notes page (always shown; the switch on it is off until turned on). */
  voiceLink?: string;
  papers: { goLive: string[]; monthly: string[]; canMakeReport: boolean; month: string };
  isBuilder: boolean;
  details?: { statusJson: string; pins: string; runtimeJson: string };
  limitsText: string[];
  notice?: string;
  /** Item 11i: the shop's assistant: its name and the version of its drawn pictures (views-character.ts). Left out for a template without a Character step. */
  character?: CharacterBlockView;
  /** Item 11d: the booking page, its QR code, the MCP endpoint and the owner's link (views-channels.ts). Left out for a template without a booking page. */
  channels?: import("./channels.ts").ChannelsView;
  /** Item 11h: which template's page the block describes (Bookings when left out). */
  channelsKind?: "bookings" | "orders" | "fees";
  /** Item 11f: the shop's page on the pages domain and the owner's sessions (views-pages.ts). Left out for a template without a booking page. */
  pages?: import("./views-pages.ts").PagesView;
  pagesNotice?: "ended" | "bad" | "removed" | "locked" | "requested";
}

/**
 * The licence (B13): where it stands, in plain words, what that means for customers, the dates, fleet's renew link, and a note when the lease on this server has not been
 * refreshed for more than 2 days. Fleet's licence warning codes are not repeated in the plan's warnings: this block says them.
 */
export function licenceBlock(c: Ctx, l: LicenceView): Raw {
  const w = c.w.licence;
  const day = (d: string) => dayWords(d, c.lang);
  const lines = [
    // a trial shop owes nothing yet: its trial line below says its last day, not a payment date
    l.paidThrough && !l.trialLastDay && (l.state === "active" || l.state === "reminder" || l.state === "warning") ? w.paidThrough(day(l.paidThrough)) : "",
    l.windDownOn && (l.state === "reminder" || l.state === "warning") ? w.windDownOn(day(l.windDownOn)) : "",
    l.extendedUntil && l.state !== "wind_down" && l.state !== "stopped" ? w.extended(day(l.extendedUntil)) : "",
    l.stopOn && l.state === "wind_down" ? w.stopOn(day(l.stopOn)) : "",
    l.exportUntil && l.state === "stopped" ? w.exportUntil(day(l.exportUntil)) : "",
    l.trialLastDay ? w.trial(day(l.trialLastDay)) : "",
  ].filter(Boolean);
  const urgent = l.state === "warning" || l.state === "wind_down" || l.state === "stopped" || l.state === "none";
  return html`<h2>${w.heading}</h2>
<p class="big"><span class="state ${urgent ? "stopped" : "live"}">${w.states[l.state]}</span></p>
<p>${w.means[l.state]}</p>
${lines.length > 0 ? html`<ul class="plain">${lines.map((t) => html`<li class="info"><span class="mark">·</span><span>${t}</span></li>`)}</ul>` : ""}
${l.renewUrl ? html`<p><a class="btn primary" href="${l.renewUrl}" rel="noopener noreferrer">${w.renew}</a></p>` : ""}
${l.staleSince ? html`<div class="notice" role="status">${w.stale(day(l.staleSince))}</div>` : ""}`;
}

/** The plan: its name and included messages, the Innovator badge, the price (the plan's, or the builder licence), and what fleet wants the Operator to know (button mode, warnings). */
function planBlock(c: Ctx, p: PlanView): Raw {
  const w = c.w.plan;
  const price = p.price ? (p.price.licence ? w.priceBuilder(formatRupees(p.price.paise)) : w.price(formatRupees(p.price.paise))) : "";
  const warns = p.warn.filter((k): k is keyof typeof w.warn => k in w.warn);
  return html`<h2>${w.heading}</h2>
${p.plan ? html`<p class="big">${w.is(w.names[p.plan])}${p.innovator ? html` <span class="state live">${w.innovator}</span>` : ""}</p>
<ul class="plain">
  ${p.allowance !== null ? html`<li class="info"><span class="mark">·</span><span>${w.included(p.allowance)}</span></li>` : ""}
  ${price ? html`<li class="info"><span class="mark">·</span><span>${price}<br><small class="note">${w.priceNote}</small></span></li>` : ""}
  ${p.ownBudget ? html`<li class="info"><span class="mark">·</span><span>${w.budget.own(formatRupees(p.ownBudget.monthlyPaise), p.ownBudget.date, p.ownBudget.reason)}</span></li>` : ""}
</ul>` : html`<p class="note">${w.none}</p>`}
${p.buttons ? html`<div class="notice" role="status"><b>${w.buttons}</b><br>${w.buttonsWhy[p.reason === "overage_unfunded" ? "overage_unfunded" : "other"]}</div>` : ""}
${warns.length > 0 || p.budget ? html`<ul class="plain">${warns.map((k) => html`<li class="warn"><span class="mark">!</span><span>${w.warn[k]}</span></li>`)}${p.budget && !(p.budget.level === "full" && warns.includes("ai_cap")) ? html`<li class="warn"><span class="mark">!</span><span>${p.budget.level === "full" ? w.budget.full(formatRupees(p.budget.limitPaise)) : w.budget.warn(formatRupees(p.budget.usedPaise), formatRupees(p.budget.limitPaise))}</span></li>` : ""}</ul>` : ""}`;
}

function costTable(c: Ctx, cost: MonthlyCost): Raw {
  const w = c.w.cost;
  const amount = (l: CostLine): string => (l.state === "unknown" ? w.unknown : formatRupees(l.paise as number));
  return html`<h2>${w.heading}</h2>
<table class="cost"><tbody>
${cost.lines.map((l) => html`<tr><td>${w.lines[l.id].replaceAll("{gateway}", cost.gateway ?? "")}${l.licence ? ` (${c.w.plan.builderLicence})` : l.plan ? ` (${c.w.plan.names[l.plan]})` : ""}<small>${w.payer[l.payer].replaceAll("{gateway}", cost.gateway ?? "")}</small></td><td class="n">${amount(l)}</td></tr>`)}
<tr class="total"><td>${cost.total.complete ? w.total : w.subtotal(cost.total.unknown.length)}</td><td class="n">${formatRupees(cost.total.paise)}</td></tr>
</tbody></table>
<p class="note">${cost.basis === "early-estimate" ? w.early : w.fromRecord(cost.bookings)} ${w.assumption(cost.assumptions.bookingsPerMonth)} ${w.priceList(cost.priceList.date)}</p>
<ul class="note">${cost.caveats.filter((k) => k !== "early-estimate").map((k) => html`<li>${k === "no-gateway-fee" ? c.w.upi.noGatewayFee : w.caveats[k as keyof typeof w.caveats].replaceAll("{gateway}", cost.gateway ?? "")}</li>`)}</ul>`;
}

/** The settings of a Fees or Orders shop in plain words: the template's own lines (its batches, or its menu and slots), the languages and the owner, then the heading for the rules (the certificate's own lines). */
function ownSummaryBlock(c: Ctx, v: ShopView): Raw {
  const w = c.w.shop;
  const f = v.own!.summary;
  return html`<ul class="plain">
  <li class="info"><span class="mark">·</span><span><b>${f.heading}</b><br>${f.lines.map((b) => html`${b}<br>`)}</span></li>
  <li class="info"><span class="mark">·</span><span>${w.summaryLanguages}: ${f.languages}${f.owner ? html`<br>${w.summaryOwner}: ${f.owner}` : ""}</span></li>
</ul>
<h3>${f.rulesHeading}</h3>`;
}

function ownActivityBlock(c: Ctx, v: ShopView): Raw {
  const w = c.w.shop;
  const x = v.own!.activity;
  if (!x) return html`<p class="note">${w.noRecord}</p>`;
  return html`<ul class="plain">
  ${raw(x.lines.map((t) => html`<li><span class="mark">·</span><span>${t}</span></li>`.markup).join("\n  "))}
  <li><span class="mark">·</span><span><b>${w.approvals}</b><br>${w.approvalsLine(x.owner.asked, x.owner.approved, x.owner.denied)}</span></li>
</ul>`;
}

function messagesBlock(m: TemplateMessages): Raw {
  return html`<h2>${m.heading}</h2>
<ul class="plain">${m.lines.map((t) => html`<li class="info"><span class="mark">·</span><span>${t}</span></li>`)}</ul>
<p class="note">${m.note}</p>`;
}

// One shop's page: status, limits, recent activity, the stop button and the links to its papers. The biggest page, kept as one function so every section reads the same `ShopView` snapshot.
export function shopPage(c: Ctx, v: ShopView): string {
  const w = c.w.shop;
  const status = v.status;
  const whyList = v.live.why.map((k) => html`<li>${c.w.why[k]}</li>`);
  return layout(c, v.name, html`<h1>${v.name}</h1>
${v.trade ? html`<p class="note">${presetWords(c.w).tradeLabel}: ${v.trade}</p>` : ""}
${v.notice ? html`<div class="notice" role="status">${v.notice}</div>` : ""}
<p class="big">${liveLine(c, v.live)}</p>
${v.stopRequestedAt && v.live.code === "stopping" ? html`<p>${w.stopAsked(when(v.stopRequestedAt, c.lang))}</p>` : ""}
${whyList.length > 0 ? html`<ul>${whyList}</ul>` : ""}

<h2>${w.status}</h2>
<ul class="plain">
  <li><span class="mark">${status?.limits ? (status.limits.proven === status.limits.of ? "✓" : "!") : "·"}</span><span>${status?.limits ? c.w.shops.limits(status.limits.proven, status.limits.of) : c.w.shops.limitsUnknown}${status?.limits && status.limits.unprovable.length > 0 ? html`<br><small class="note">${w.unprovable(status.limits.unprovable.join(", "))}</small>` : ""}</span></li>
  <li class="info"><span class="mark">·</span><span>${status?.deploy?.at ? w.lastDeploy(when(status.deploy.at, c.lang)) : w.neverDeployed}${status?.versions ? html`<br><small class="note">${w.versions(status.versions.pathway ?? "?", status.versions.bundle ?? "?")}</small>` : ""}</span></li>
  ${status?.paused ? html`<li><span class="mark">!</span><span>${w.pausedLine(when(status.paused.until, c.lang))}</span></li>` : ""}
  <li class="info"><span class="mark">·</span><span>${status?.backups?.lastCopyAt ? w.backupCopy(when(status.backups.lastCopyAt, c.lang)) : w.backupNone}<br>${status?.backups?.lastDrillAt ? w.backupDrill(when(status.backups.lastDrillAt, c.lang), status.backups.drillOk === true) : w.backupDrillNone}</span></li>
</ul>

${limitChangesBlock(c, status?.limitChanges)}

<h2>${w.activity}</h2>
${v.own ? ownActivityBlock(c, v) : ""}
${v.activity ? html`<ul class="plain">
  <li><span class="mark">·</span><span>${w.made}: ${v.activity.made} · ${w.cancelled}: ${v.activity.cancelled} · ${w.moved}: ${v.activity.moved}</span></li>
  <li><span class="mark">·</span><span>${w.deposits}: ${v.activity.deposits} · ${w.refunds}: ${v.activity.refunds} · ${w.saidNo}: ${v.activity.saidNo}</span></li>
  <li><span class="mark">·</span><span><b>${w.approvals}</b><br>${w.approvalsLine(v.activity.owner.asked, v.activity.owner.approved, v.activity.owner.denied)}</span></li>
</ul>` : v.own?.activity ? "" : html`<p class="note">${w.noRecord}</p>`}
${v.liveCounts ? html`<ul class="plain">
  ${Object.entries(v.liveCounts.bookings).map(([state, n]) => html`<li class="info"><span class="mark">${n}</span><span>${(v.own ? v.own.states : w.bookingStates)[state] ?? state}</span></li>`)}
  ${v.liveCounts.waitingForOwner > 0 ? html`<li class="warn"><span class="mark">!</span><span>${w.waiting(v.liveCounts.waitingForOwner)}</span></li>` : ""}
  ${v.liveCounts.needBuilder > 0 ? html`<li class="warn"><span class="mark">!</span><span>${w.needBuilder(v.liveCounts.needBuilder)}</span></li>` : ""}
</ul>` : ""}
<p class="note">${c.w.common.counts}</p>

${v.inbox ? html`<h2>${c.w.inbox.title}</h2>${inboxItems(c, v.inbox)}` : ""}
${v.waTemplates ? waTemplatesBlock(c, v.id, v.waTemplates, (at) => when(at, c.lang)) : ""}
${v.channels ? channelsBlock(c, v.id, v.channels, v.channelsKind) : ""}
${v.character ? characterBlock(c, v.id, v.character) : ""}
${v.pages ? pagesBlock(c, v.id, v.pages, v.pagesNotice) : ""}

<h2>${w.settings}</h2>
${v.own ? ownSummaryBlock(c, v) : ""}
${v.summary ? html`<ul class="plain">
  <li class="info"><span class="mark">·</span><span><b>${w.summaryServices}</b><br>${v.summary.services.map((s) => html`${s}<br>`)}</span></li>
  <li class="info"><span class="mark">·</span><span><b>${w.summaryHours}</b><br>${v.summary.hours.map((s) => html`${s}<br>`)}</span></li>
  <li class="info"><span class="mark">·</span><span>${v.summary.deposit}<br>${v.summary.cancel}</span></li>
  <li class="info"><span class="mark">·</span><span>${w.summaryLanguages}: ${v.summary.languages}${v.summary.owner ? html`<br>${w.summaryOwner}: ${v.summary.owner}` : ""}</span></li>
</ul>` : ""}
<ul class="plain">${v.limitsText.map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>
<form method="post" action="/shops/${v.id}/edit">${csrf(c)}<button class="btn" type="submit">${w.settingsEdit}</button></form>

${v.plan ? planBlock(c, v.plan) : ""}
${v.licence ? licenceBlock(c, v.licence) : ""}

${v.cost ? costTable(c, v.cost) : v.own ? messagesBlock(v.own.messages) : ""}

<h2>${w.papers}</h2>
<ul class="linklist">
  ${v.papers.goLive.filter((f) => f.endsWith(".html")).map((f) => html`<li><a href="/shops/${v.id}/docs/go-live/${f}">${w.goLive}${f.includes("-") ? html` (${f.replace(/^.*-([a-z]{2})\.html$/u, "$1")})` : ""}</a></li>`)}
  ${v.papers.monthly.filter((f) => f.endsWith(".html")).map((f) => html`<li><a href="/shops/${v.id}/docs/monthly/${f}">${w.monthly}: ${f.split("/")[0]}</a></li>`)}
</ul>
${v.papers.goLive.length === 0 ? html`<p class="note">${w.goLiveNone}</p>` : ""}
${v.papers.canMakeReport ? html`<form method="post" action="/shops/${v.id}/report">${csrf(c)}<input type="hidden" name="month" value="${v.papers.month}"><button class="btn" type="submit">${w.makeReport(v.papers.month)}</button></form>` : html`<p class="note">${w.reportNoRecord}</p>`}
${v.papers.canMakeReport ? html`<p><a class="btn" href="/shops/${v.id}/papers">${PAPERS_LINK[c.lang]}</a></p>` : ""}
${v.termsLink ? html`<p><a class="btn" href="/shops/${v.id}/terms">${v.termsLink}</a></p>` : ""}${v.partsLink ? html`<p><a class="btn" href="/shops/${v.id}/parts">${v.partsLink}</a></p>` : ""}
${v.voiceLink ? html`<p><a class="btn" href="/shops/${v.id}/voice">${v.voiceLink}</a></p>` : ""}

${v.leave ? leaveBlock(c, v.id, v.leave) : ""}
<h2>${c.w.takeOut.heading}</h2>
<p>${c.w.takeOut.text}</p>
<p><a class="btn" href="/shops/${v.id}/export">${c.w.takeOut.button}</a></p>
<p class="note">${c.w.takeOut.notIn} ${c.w.takeOut.check}</p>
<p><a class="btn" href="/shops/${v.id}/handover">${c.w.handover.button}</a></p>

${v.live.code !== "stopped" && v.live.code !== "stopping" ? html`<p><a class="btn danger" href="/shops/${v.id}/stop">${w.stop}</a></p>` : ""}

${v.isBuilder && v.details ? html`<details class="what"><summary>${STRINGS[c.lang].page.showWhatWeDid}</summary>
  <h2>${w.detailsDeploy}</h2><p>${status?.deploy?.message ?? w.detailsNothing}</p>
  <h2>${w.detailsPins}</h2><pre>${v.details.pins}</pre>
  <h2>${w.detailsStatusFile}</h2><pre>${v.details.statusJson}</pre>
  ${v.cost ? html`<h2>${w.detailsPrices(v.cost.priceList.date)}</h2><pre>sha256 ${v.cost.priceList.sha256}
${v.cost.lines.map((l) => `${l.id}: ${l.uses.join(", ") || "-"} (${l.quality ?? "-"})`).join("\n")}</pre>` : ""}
  <pre>${v.details.runtimeJson}</pre>
</details>` : ""}
`);
}

/** The owner's own asks, on the shop's page: what they asked, where it stands, and (for another Operator) what to do and how long is left before Geometer is shown the shop. */
function leaveBlock(c: Ctx, id: string, l: LeaveView): Raw {
  const w = panelLeave(c.w);
  const day = (iso: string) => when(iso, c.lang);
  const file = l.file ? html`<p>${w.fileAsked(day(l.file.askedAt))}</p><p class="note">${l.file.state === "ready" && l.file.until ? w.fileReady(day(l.file.until)) : l.file.state === "taken" ? w.fileTaken : l.file.state === "expired" ? w.fileExpired : l.file.state === "problem" ? w.fileProblem(l.file.problem ?? "") : ""} ${w.fileNote}</p>` : "";
  const op = l.operator ? html`<p class="notice" role="status">${w.operatorAsked(day(l.operator.askedAt))}</p>${l.operator.handover === "waiting" ? html`<p>${w.operatorWaiting}</p>` : html`<p>${w.operatorDo}</p><p><a class="btn" href="/shops/${id}/handover">${w.operatorStart}</a></p>`}<p class="note">${w.operatorClock(l.operator.daysLeft)}</p>` : "";
  return html`<h2>${w.heading}</h2>${file}${op}`;
}

/** Geometer's admin: the shops whose owner asked for another Operator long ago and nothing has happened (decision 17). */
export function strandedPage(c: Ctx, rows: { shop: string; name: string; when: string; operator: string }[]): string {
  const w = panelLeave(c.w);
  return layout(c, w.strandedTitle, html`<h1>${w.strandedTitle}</h1><p class="note">${w.strandedNote}</p>${rows.length === 0 ? html`<p>${w.strandedNone}</p>` : html`<ul class="linklist">${rows.map((r) => html`<li><a href="/shops/${r.shop}">${w.strandedRow(r.name, r.when, r.operator)}</a></li>`)}</ul>`}`);
}

// ---- moving a shop to someone else (B38) ---------------------------------------------------------------------------------------------------------------

export interface HandoverView {
  id: string;
  name: string;
  stage: "form" | "asked" | "waiting" | "expired" | "done";
  /** After a finished move: what fleet (Geometer's billing) was told, in words (leave words, fleet*). */
  fleetNote?: string;
  problem?: string;
  /** Shown once, when the request is made; never kept. */
  code?: string;
  to?: string;
  values: { to: string; reason: string };
  history: AssignmentFile["history"];
}

// The page for moving a shop to another account in stages (form, asked, waiting, expired, done): it says what moves and what stays before asking for anything, and shows the code only once.
export function handoverPage(c: Ctx, v: HandoverView): string {
  const w = c.w.handover;
  const form = html`<form method="post" action="/shops/${v.id}/handover" autocomplete="off">${csrf(c)}
  <label class="field"><span>${w.who}</span><input name="to" value="${v.values.to}" autocapitalize="none" maxlength="40" required><p class="help">${w.whoHelp}</p></label>
  <label class="field"><span>${w.why}</span><select name="reason" required><option value=""></option>${(["stopped_paying", "stopped_serving", "owner_request"] as const).map((r) => html`<option value="${r}" ${r === v.values.reason ? raw("selected") : ""}>${w.reasons[r]}</option>`)}</select></label>
  <button class="btn primary" type="submit">${w.start}</button>
</form>`;
  const cancel = html`<form method="post" action="/shops/${v.id}/handover/cancel">${csrf(c)}<button class="btn" type="submit">${w.cancel}</button></form>`;
  return layout(c, w.heading, html`<h1>${w.heading}</h1>
<p class="big">${v.name}</p>
${v.problem ? html`<ul class="errors" role="alert"><li>${v.problem}</li></ul>` : ""}
${v.stage === "done" ? html`<div class="notice" role="status">${w.done(v.to ?? "")}</div>${v.fleetNote ? html`<p class="note">${v.fleetNote}</p>` : ""}` : ""}
${v.stage === "asked" ? html`<h2>${w.askTitle}</h2><p>${w.ask(v.code ?? "")}</p><code class="addr">move ${v.code}</code><p class="note">${w.askNote}</p><p>${w.waiting(v.to ?? "")}</p><p><a class="btn" href="/shops/${v.id}/handover">${w.check}</a></p>${cancel}` : ""}
${v.stage === "waiting" ? html`<h2>${w.askTitle}</h2><p>${w.waiting(v.to ?? "")}</p><p><a class="btn" href="/shops/${v.id}/handover">${w.check}</a></p>${cancel}` : ""}
${v.stage === "expired" ? html`<div class="notice" role="status">${w.expired}</div>` : ""}
${v.stage === "form" || v.stage === "expired" ? html`<p>${w.intro}</p><ul class="plain"><li class="info"><span class="mark">·</span><span>${w.moves}</span></li><li class="info"><span class="mark">·</span><span>${w.stays}</span></li><li class="info"><span class="mark">·</span><span>${w.never}</span></li></ul>${form}` : ""}
${v.history.length > 0 ? html`<h2>${w.history}</h2><ul class="plain">${v.history.map((h) => html`<li class="info"><span class="mark">·</span><span>${w.historyLine(h.from.accountName, h.to.accountName, when(h.at, c.lang), w.reasons[h.reason])}</span></li>`)}</ul>` : ""}
<p><a href="/shops/${v.id}">${c.w.common.back}</a></p>`);
}

// Confirmation page for the stop request. It is a separate step on purpose: stopping a shop is hard to undo by accident on a small touchscreen; `already` shows a pending request instead of a second button.
export function stopPage(c: Ctx, o: { id: string; name: string; already: boolean; at?: string }): string {
  const w = c.w.shop;
  return layout(c, w.stopTitle(o.name), html`<h1>${w.stopTitle(o.name)}</h1>
${o.already ? html`<div class="notice">${w.stopAsked(when(o.at, c.lang))}</div><p class="note">${w.stopOnly}</p>` : html`<p class="big">${w.stopText}</p>
<form method="post" action="/shops/${o.id}/stop">${csrf(c)}<button class="btn danger primary" type="submit">${w.stopConfirm}</button> <a class="btn" href="/shops/${o.id}">${c.w.common.back}</a></form>`}
<p><a href="/shops/${o.id}">${c.w.common.back}</a></p>`);
}

// ---- the setup --------------------------------------------------------------------------------------------------------------------------

const stepsBar = (c: Ctx, steps: string[], now: number): Raw => html`<ol class="steps" aria-label="${c.w.setup.progress(now + 1, steps.length)}">${steps.map((_, i) => html`<li class="${i < now ? "done" : i === now ? "now" : ""}"></li>`)}</ol>`;
const errorsBox = (c: Ctx, problems: string[]): Raw => (problems.length === 0 ? raw("") : html`<div class="errors" role="alert"><b>${c.w.setup.problemsTitle}</b><ul>${problems.map((p) => html`<li>${p}</li>`)}</ul></div>`);
const text = (label: string, name: string, value: string, o: { type?: string; help?: string; mode?: string; autocomplete?: string; max?: number } = {}): Raw =>
  html`<label class="field"><span>${label}</span><input name="${name}" type="${o.type ?? "text"}" value="${value}" ${o.mode ? raw(`inputmode="${o.mode}"`) : ""} autocomplete="${o.autocomplete ?? "off"}" maxlength="${o.max ?? 120}">${o.help ? html`<p class="help">${o.help}</p>` : ""}</label>`;
/** A secret box: never filled with a value. When the secret already arrived it says when, and an empty box keeps it. */
const secret = (c: Ctx, label: string, name: string, receivedAt: string | undefined, kind: "password" | "textarea" = "password"): Raw => html`<label class="field"><span>${label}</span>
  ${kind === "textarea" ? html`<textarea name="${name}" autocomplete="off" spellcheck="false"></textarea>` : html`<input name="${name}" type="password" autocomplete="new-password" spellcheck="false" maxlength="2000">`}
  <p class="help">${receivedAt ? html`✓ ${c.w.setup.accounts.received(when(receivedAt, c.lang))} ${c.w.setup.accounts.keepEmpty}` : c.w.setup.accounts.neverShown}</p></label>`;

export interface StepView {
  draft: Draft;
  template: Template;
  steps: string[];
  now: number;
  problems: string[];
  limits: { price: string; hours: string; deposit: string; refund: string; booked: string; language: string; charge: string };
  /** A Fees or Orders shop's limits in plain words (the certificate's lines), shown under the rules step. Empty until the form builds. */
  ownLines?: string[];
  receipts: Partial<Record<string, string>>;
  shareAddress: string | undefined;
  webhookUrl: string | undefined;
  /** Item 11c: where a shop's own Gupshup app posts its WhatsApp callbacks, without the secret word that ends it. */
  whatsappWebhookUrl?: string;
}

// One step of the phone setup (business, deposit, languages, accounts), each its own small page so a cheap phone loads little and an error only repeats that step.
export function setupStepPage(c: Ctx, v: StepView, step: "business" | "deposit" | "languages" | "accounts" | "character"): string {
  const w = c.w.setup;
  const d = v.draft;
  const own = setupOf(v.template.setup);
  const title = own && (step === "business" || step === "deposit") ? own.titles(c.w, d)[step === "business" ? "business" : "rules"] : w.steps[step];
  // a shop that started from a trade (presets.ts): its first form is full of example prices, and says so
  const prefilled = step === "business" && d.trade?.preset && !d.editing ? html`<p class="note">${presetWords(c.w).prefillNote}</p>` : "";
  const importNotice = step === "business" && d.quickImportNotice ? html`<div class="notice" role="status"><p><b>Quick Import prefilled ${d.quickImportNotice.imported} row(s) for review.</b> Nothing is saved until you click Next and Save.</p>${d.quickImportNotice.warnings.length > 0 ? html`<ul>${d.quickImportNotice.warnings.map((x) => html`<li>${x}</li>`)}</ul>` : ""}${d.quickImportNotice.skipped.length > 0 ? html`<p class="note">Skipped ${d.quickImportNotice.skipped.length} line(s): ${d.quickImportNotice.skipped.slice(0, 5).map((x) => `line ${x.line} (${x.reason})`).join("; ")}</p>` : ""}</div>` : "";
  const head = html`${wizardBar(step === "accounts" ? 4 : 3, c.lang)}<p class="note">${w.progress(v.now + 1, v.steps.length)}</p>${stepsBar(c, v.steps, v.now)}<h1>${title}</h1>${errorsBox(c, v.problems)}${importNotice}${prefilled}`;
  const back = v.now > 0 ? html`<a class="btn" href="/setup/${d.id}/${v.now}">${c.w.common.back}</a> ` : "";
  const next = html`<button class="btn primary" type="submit">${c.w.common.next}</button>`;
  const shared = { csrf: csrf(c), text };
  let body: Raw;
  if (own && step === "business") body = own.businessBody(c, d, `/setup/${d.id}/${v.now + 1}`, back, next, shared);
  else if (own && step === "deposit") body = own.rulesBody(c, d, `/setup/${d.id}/${v.now + 1}`, back, next, v.ownLines ?? [], shared);
  // item 11i: the shop's assistant, the same step for every template (views-character.ts)
  else if (step === "character") body = characterStepBody(c, { id: d.id, ...(d.shopId ? { shopId: d.shopId } : {}), character: d.character ?? newCharacterDraft(d.shopId ?? "shop"), form: d.form }, `/setup/${d.id}/${v.now + 1}`, back, next, shared);
  else if (step === "business") {
    const b = w.business;
    const filledCount = d.form.services.reduce((last, r, i) => (r.name !== "" || r.price !== "" ? i + 1 : last), 0);
    const primaryCount = Math.min(d.form.services.length, Math.max(4, filledCount + 1));
    const renderSvc = (r: ShopForm["services"][number], i: number) => html`<div class="svc"><input type="hidden" name="svc_id_${i}" value="${r.id}">
    ${text(b.serviceName, `svc_name_${i}`, r.name, { max: 80 })}${text(b.also, `svc_also_${i}`, r.also, { max: 200 })}
    <div class="row">${text(b.price, `svc_price_${i}`, r.price, { mode: "numeric", max: 9 })}${text(b.minutes, `svc_minutes_${i}`, r.minutes, { mode: "numeric", max: 3 })}</div>
    ${d.form.resourcesText || r.resource ? text("Equipment / pool (optional)", `svc_resource_${i}`, r.resource ?? "", { max: 40 }) : ""}</div>`;
    const extraServices = d.form.services.slice(primaryCount);
    body = html`<details class="mt"><summary>Quick Import: paste a menu or price list (review before saving)</summary>
  <form method="post" action="/setup/${d.id}/import" autocomplete="off">${csrf(c)}
    <label class="field"><span>Paste one service per line (e.g. Haircut - 300 - 30m or Facial, 800, 45)</span><textarea name="importText" rows="5" spellcheck="false" placeholder="Haircut - 300 - 30m&#10;Facial, 800, 45"></textarea></label>
    <button class="btn" type="submit">Prefill services for review</button>
  </form></details>
<form method="post" action="/setup/${d.id}/${v.now + 1}">${csrf(c)}
  ${text(b.name, "name", d.form.name, { max: 80 })}
  <h2>${b.services}</h2><p class="note">${b.hint}</p>
  ${d.form.services.slice(0, primaryCount).map((r, i) => renderSvc(r, i))}
  ${extraServices.length > 0 ? html`<details><summary>More services (${primaryCount + 1}–${d.form.services.length})</summary>${extraServices.map((r, j) => renderSvc(r, primaryCount + j))}</details>` : ""}
  ${text(b.capacity, "capacity", d.form.capacity ?? "1", { mode: "numeric", max: 2 })}
  <div class="row">${text(b.opens, "opens", d.form.opens, { type: "time", max: 5 })}${text(b.closes, "closes", d.form.closes, { type: "time", max: 5 })}</div>
  <div class="field"><span>${b.openOn}</span><div class="days">${b.dayNames.map((n, i) => html`<label><input type="checkbox" name="day_${i}" ${d.form.days[i] ? raw("checked") : ""}> ${n}</label>`)}</div></div>
  <details ${d.form.slotMinutes || d.form.bufferMinutes || d.form.resourcesText ? raw("open") : ""}><summary>Rental &amp; slot options (optional)</summary>
    <div class="row">${text("Slot step (minutes)", "slotMinutes", d.form.slotMinutes ?? "", { mode: "numeric", max: 4 })}${text("Buffer between bookings (minutes)", "bufferMinutes", d.form.bufferMinutes ?? "", { mode: "numeric", max: 4 })}</div>
    <label class="field"><span>Named equipment pools (one per line: name = count)</span><textarea name="resourcesText" rows="3" spellcheck="false" placeholder="tractor = 2&#10;sprayer = 1">${d.form.resourcesText ?? ""}</textarea></label>
  </details>
  ${back}${next}</form>`;
  } else if (step === "deposit") {
    const s = w.depositStep;
    body = html`<form method="post" action="/setup/${d.id}/${v.now + 1}">${csrf(c)}
  ${text(s.amount, "deposit", d.form.deposit, { mode: "numeric", max: 9 })}
  ${text(s.window, "window", d.windowHours, { mode: "numeric", max: 3, help: s.windowHint })}
  ${discountBoxes(c.w, d.discounts, d.form.services.filter((r) => !(r.name === "" && r.price === "")).map((r) => ({ name: r.name, priceInr: undefined })), text)}
  <h2>${s.whatThisMeans}</h2>
  <ul class="plain">${Object.values(v.limits).map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>
  ${back}${next}</form>`;
  } else if (step === "languages") {
    const s = w.languagesStep;
    const options = languageOptions();
    body = html`<form method="post" action="/setup/${d.id}/${v.now + 1}">${csrf(c)}
  <label class="field"><span>${s.main}</span><select name="primary">${options.map((o) => html`<option value="${o.code}" ${o.code === d.primaryLanguage ? raw("selected") : ""}>${o.label}</option>`)}</select></label>
  <div class="field"><span>${s.also}</span><div class="days">${options.map((o) => html`<label><input type="checkbox" name="lang_${o.code}" ${d.otherLanguages.includes(o.code) ? raw("checked") : ""}> ${o.label.split(" · ")[0]}</label>`)}</div><p class="help">${s.hint}</p></div>
  <label class="field"><span>${s.ownerLanguage}</span><select name="ownerLanguage">${options.map((o) => html`<option value="${o.code}" ${o.code === d.ownerLanguage ? raw("selected") : ""}>${o.label}</option>`)}</select></label>
  ${text(s.ownerNumber, "ownerNumber", d.ownerNumber, { type: "tel", mode: "tel", max: 30, help: d.template === "listings" ? listingsWords(c.w).languages.ownerNumberHelp : !draftHasWhatsApp(d) ? `${OWNER_OPTIONAL_NOTE[c.lang]} ${s.ownerNumberHelp}` : s.ownerNumberHelp })}
  ${d.template === "listings" ? "" : html`<h2>${s.approversTitle}</h2><p class="help">${s.approversHelp}</p>
  ${Array.from({ length: MAX_PANEL_APPROVERS }, (_, i) => { const p = d.approvers?.[i]; return html`<div class="row">${text(s.approverNumber(i + 1), `approver_${i}`, p?.whatsapp ?? "", { type: "tel", mode: "tel", max: 30 })}<label class="field"><span>${s.approverLanguage}</span><select name="approverLang_${i}">${options.map((o) => html`<option value="${o.code}" ${o.code === (p?.language ?? d.ownerLanguage) ? raw("selected") : ""}>${o.label}</option>`)}</select></label></div>`; })}
  ${text(s.twoAbove, "twoAbove", d.twoAboveInr ?? "", { mode: "numeric", max: 9, help: s.twoAboveHelp })}`}
  ${back}${next}</form>`;
  } else {
    const a = w.accounts;
    const t = v.template;
    const p = c.w.upi.setup;
    const paying = paymentModuleOf(d);
    const guide =(steps: string[]) => html`<ol class="guide">${steps.map((s) => html`<li>${s}</li>`)}</ol>`;
    const waOpen = !d.whatsapp.none && (d.whatsapp.businessNumber !== "" || v.problems.length > 0);
    body = html`<div class="notice"><p><b>Fastest launch: Web + UPI.</b> Enter the shop's UPI ID below to launch on your booking/shop page immediately. WhatsApp is optional (Step 2) and can be connected anytime.</p></div>
<p>${a.intro}</p><form method="post" action="/setup/${d.id}/${v.now + 1}" autocomplete="off">${csrf(c)}
  ${t.accounts.includes("payment") ? html`<h2>${p.heading}</h2><p>${p.intro}</p>
    ${d.upiWarnings && d.upiWarnings.length > 0 ? html`<div class="notice warn" role="status"><ul>${d.upiWarnings.map((x) => html`<li>${x}</li>`)}</ul></div>` : ""}
    <div class="field"><div class="days">
      <label><input type="radio" name="payMod" value="${DEFAULT_PROVIDER.id}" ${!providerById(paying)?.gateway ? raw("checked") : ""}> ${p.optionUpi}</label>
      ${GATEWAYS.map((g) => html`<label><input type="radio" name="payMod" value="${g.id}" ${paying === g.id ? raw("checked") : ""}> ${g.gateway!.setup.words[c.lang].option}</label>`)}</div></div>
    <h2>${p.upiTitle}</h2><p>${p.upiIntro}</p>
    ${text(p.upiId, "upiId", d.payment?.upiId ?? "", { max: 80, help: p.upiIdHelp })}${text(p.payee, "upiPayee", d.payment?.payee ?? "", { max: 80, help: p.payeeHelp })}
    <p class="note">${p.noCheck}</p>
    ${GATEWAYS.map((g) => {
      // each gateway's own boxes, folded away unless it is the one chosen: the words, the key's shape and the secrets' names are its folder's (B71)
      const gw = g.gateway!.setup;
      const ga = gw.words[c.lang].accounts;
      return html`<details ${paying === g.id ? raw("open") : ""}><summary>${ga.title}</summary><p>${ga.intro}</p>${guide(ga.steps)}
    ${v.webhookUrl && paying === g.id ? html`<code class="addr">${ga.webhookUrl(v.webhookUrl)}</code>` : ""}
    <div class="field"><span>${ga.mode}</span><div class="days">
      <label><input type="radio" name="gwMode" value="live" ${d.gateway.mode === "live" ? raw("checked") : ""}> ${ga.modeLive}</label>
      <label><input type="radio" name="gwMode" value="test" ${d.gateway.mode === "test" ? raw("checked") : ""}> ${ga.modeTest}</label></div></div>
    ${text(ga.keyId, "gwKeyId", paying === g.id ? d.gateway.keyId : "", { max: 60 })}${secret(c, ga.keySecret, "gwKeySecret", v.receipts[gw.secrets.key])}${secret(c, ga.webhookSecret, "gwWebhook", v.receipts[gw.secrets.webhook])}</details>`;
    })}` : ""}
  ${t.accounts.includes("calendar") ? html`<h2>${a.calendar.title}</h2><p>${a.calendar.useOwn}</p>
    <div class="field"><label><input type="checkbox" name="calUse" value="google" ${d.calendar.use === "google" ? raw("checked") : ""}> ${a.calendar.useGoogle}</label></div>
    <details ${d.calendar.use === "google" ? raw("open") : ""}><summary>Google Calendar settings (optional)</summary><p>${a.calendar.intro}</p>${guide(a.calendar.steps)}
    ${v.shareAddress ? html`<p>${a.calendar.shareAddress}</p><code class="addr">${v.shareAddress}</code>` : html`<p class="note">${a.calendar.noAddress}</p>`}
    ${text(a.calendar.id, "calId", d.calendar.id, { max: 200 })}
    ${v.shareAddress ? "" : secret(c, a.calendar.json, "calJson", v.receipts["google_service_account.json"], "textarea")}</details>` : ""}
  ${t.accounts.includes("whatsapp") ? html`<h2>${a.whatsapp.title} (Optional — Step 2)</h2>
    <div class="field"><label><input type="checkbox" name="waNone" value="1" ${d.whatsapp.none ? raw("checked") : ""}> ${a.whatsapp.none}</label><p class="help">${a.whatsapp.noneHelp}</p></div>
    <details ${waOpen ? raw("open") : ""}><summary>Connect WhatsApp now (Meta or Gupshup)</summary>
    <p>${a.whatsapp.intro}</p>${guide(a.whatsapp.steps)}
    ${text(a.whatsapp.number, "waNumber", d.whatsapp.businessNumber, { type: "tel", mode: "tel", max: 30 })}
    <div class="field"><label><input type="radio" name="waProvider" value="meta" ${d.whatsapp.provider === undefined ? raw("checked") : ""}> ${a.whatsapp.selfServe.choiceMeta}</label>
      <label><input type="radio" name="waProvider" value="gupshup-selfserve" ${d.whatsapp.provider === "gupshup-selfserve" ? raw("checked") : ""}> ${a.whatsapp.selfServe.choiceGupshup}</label></div>
    ${text(a.whatsapp.numberId, "waNumberId", d.whatsapp.provider ? "" : d.whatsapp.numberId, { mode: "numeric", max: 20 })}
    ${text(waWords(c.lang).setup.wabaId, "waWabaId", d.whatsapp.provider ? "" : d.whatsapp.wabaId ?? "", { mode: "numeric", max: 20, help: waWords(c.lang).setup.wabaIdHelp })}
    ${secret(c, a.whatsapp.token, "waToken", v.receipts.whatsapp_token)}${secret(c, a.whatsapp.appSecret, "waAppSecret", v.receipts.whatsapp_app_secret)}
    <h3>${a.whatsapp.selfServe.title}</h3><p>${a.whatsapp.selfServe.intro}</p>
    <p><a href="https://www.gupshup.io/" rel="noopener noreferrer" target="_blank">${a.whatsapp.selfServe.signup}</a> · <a href="https://docs.gupshup.io/docs/quickstart-create-and-configure-access-api" rel="noopener noreferrer" target="_blank">${a.whatsapp.selfServe.guide}</a></p>
    ${guide(a.whatsapp.selfServe.steps)}
    ${text(a.whatsapp.selfServe.appName, "waAppName", d.whatsapp.appName ?? "", { max: 64 })}${text(waWords(c.lang).setup.appId, "waAppId", d.whatsapp.appId ?? "", { max: 64, help: waWords(c.lang).setup.appIdHelp })}${secret(c, a.whatsapp.selfServe.apiKey, "waApiKey", v.receipts.gupshup_apikey)}
    ${secret(c, a.whatsapp.selfServe.pathToken, "waPathToken", v.receipts.whatsapp_path_token)}${v.whatsappWebhookUrl ? html`<p>${a.whatsapp.selfServe.callback}</p><code class="addr">${v.whatsappWebhookUrl}/SECRET-WORD</code>` : ""}</details>` : ""}
  ${back}${next}</form>`;
  }
  return layout(c, title, html`${head}${body}`);
}

export interface ChecksView {
  draft: Draft;
  steps: string[];
  now: number;
  /** 25 Nov 2026: the shop's WhatsApp templates: a warning line, never a block (wa-templates.ts says why). */
  waTemplates?: WaView;
  saved: boolean;
  problems: string[];
  checks: StoredChecks | undefined;
  settingsOk: boolean;
  deployApplied: { at?: string } | undefined;
  limits: { proven: number; of: number } | undefined;
  guardConfigured: boolean;
  unmet: Unmet[];
  ready: boolean;
  cost?: MonthlyCost;
  /** A Fees or Orders shop: its limits in plain words and the messages its rules allow, in place of Bookings' limits, cost table and bookings estimate. */
  own?: { lines: string[]; messages: TemplateMessages };
  certificate: string | undefined;
  shopId: string | undefined;
  /** Explicit live activation status shown after pressing "Ready to go live". */
  activation?: ActivationView;
}

const mark = (state: "ok" | "bad" | "wait") => (state === "ok" ? "✓" : state === "bad" ? "!" : "…");
const row = (state: "ok" | "bad" | "wait", body: Raw): Raw => html`<li class="${state === "ok" ? "" : state}"><span class="mark">${mark(state)}</span><span>${body}</span></li>`;

function checkLine(c: Ctx, r: CheckResult): Raw {
  const w = c.w.setup.checks;
  const found = r.confirmed;
  let title: string;
  let text: string;
  const generic = (code: CheckResult["code"]): string => (code === "refused_by_guard" && r.detail ? w.guardWords(r.detail) : w.generic[code as keyof typeof w.generic] ?? w.generic.unexpected_response);
  if (r.service === "whatsapp" && r.notChecked.includes("which-number")) {
    // a shop on Gupshup: its check confirms the app Gupshup answered for, never a number (checks.ts checkGupshup), and its words say exactly that
    title = w.whatsapp.title;
    text = r.code === "confirmed" && found?.appName ? w.whatsapp.selfServeConfirmed(found.appName, found.templatesApproved ?? 0, found.templatesListed ?? 0)
      : r.code === "confirmed" ? w.whatsapp.gupshupConfirmed(found?.appId ?? "") : r.code === "not_found" ? w.whatsapp.gupshupNotFound(r.detail ?? "") : generic(r.code);
  } else if (r.service === "whatsapp") {
    title = w.whatsapp.title;
    text = r.code === "confirmed" ? w.whatsapp.confirmed(found?.displayNumber ?? "") : r.code === "account_mismatch" ? w.whatsapp.differs(r.foundEnding ?? "") : r.code === "not_found" ? w.whatsapp.notFound : generic(r.code);
  } else if (providerById(r.service)?.gateway) {
    // a gateway's check, in its own words (its folder, B71)
    const gw = providerById(r.service)!.gateway!.setup.words[c.lang];
    title = gw.checks.title;
    text = r.code === "confirmed" ? gw.checks.confirmed(found?.mode === "live" ? gw.accounts.modeLive : gw.accounts.modeTest) : r.code === "account_mismatch" ? gw.checks.differs : r.code === "wrong_mode" ? gw.checks.wrongMode : generic(r.code);
  } else {
    title = w.calendar.title;
    text = r.code === "confirmed" ? w.calendar.confirmed(found?.calendarName ?? found?.calendarId ?? "") : r.code === "account_mismatch" ? w.calendar.differs : r.code === "not_found" ? w.calendar.notFound : r.code === "not_writable" ? w.calendar.notWritable(r.detail ?? "") : generic(r.code);
  }
  return row(r.ok ? "ok" : "bad", html`<b>${title}</b><br>${text}${providerById(r.service)?.gateway && r.ok ? html`<br><small class="note">${providerById(r.service)!.gateway!.setup.words[c.lang].whose}</small>` : ""}`);
}

// The last setup page: shows the stored checks and what is still unmet in plain words, so the person sees why a shop is or is not ready to go live.
export function setupChecksPage(c: Ctx, v: ChecksView): string {
  const w = c.w.setup;
  const k = w.checks;
  const d = v.draft;
  const upiWarn = d.upiWarnings && d.upiWarnings.length > 0 ? html`<div class="notice warn" role="status"><p><b>Check the UPI ID before saving:</b></p><ul>${d.upiWarnings.map((x) => html`<li>${x}</li>`)}</ul></div>` : "";
  const head = html`${wizardBar(5, c.lang)}<p class="note">${w.progress(v.now + 1, v.steps.length)}</p>${stepsBar(c, v.steps, v.now)}<h1>${w.steps.checks}</h1>${errorsBox(c, v.problems)}${upiWarn}${(d.lostDetails ?? []).map((n) => html`<div class="notice" role="status">${keepWords(c.w).lost(n)}</div>`)}`;
  const hand = v.checks?.hand;
  const back = html`<a class="btn" href="/setup/${d.id}/${v.now}">${c.w.common.back}</a>`;
  // a listings-only shop has no hand check, no connections and no go-live paper: its last step says what it is, saves it, and points the Operator at the owner's first sign-in
  if (d.template === "listings") return listingsChecksPage(c, { draft: d, saved: v.saved, deployApplied: v.deployApplied, ...(v.shopId ? { shopId: v.shopId } : {}) }, (t, b) => layout(c, t, b), { head, back, csrf: csrf(c) });
  if (!v.saved) {
    return layout(c, w.steps.checks, html`${head}<p class="big">${k.saveFirst}</p>
<ul class="plain">${limitLines(c, d, v).map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>
<form method="post" action="/setup/${d.id}/save">${csrf(c)}<button class="btn primary" type="submit">${k.saveButton}</button> ${back}</form>`);
  }
  const rows: Raw[] = [
    row(v.settingsOk ? "ok" : "bad", html`${k.settingsOk}`),
    row(hand ? (hand.total > 0 && hand.held === hand.total ? "ok" : "bad") : "wait", html`<b>${k.handCheck}</b><br>${hand ? STRINGS[c.lang].cert.held(hand.held, hand.total, hand.failed, hand.notTested) : k.handNotRun}${hand && hand.failedTitles.length > 0 ? html`<ul>${hand.failedTitles.map((t) => html`<li>${t}</li>`)}</ul>` : ""}`),
    row(v.deployApplied ? "ok" : "wait", html`<b>${k.deploy}</b><br>${v.deployApplied ? k.deployApplied(when(v.deployApplied.at, c.lang)) : k.deployNot}`),
    row(v.limits && v.limits.proven === v.limits.of && v.limits.of > 0 ? "ok" : "wait", html`${v.limits ? k.limitsProven(v.limits.proven, v.limits.of) : k.limitsNot}`),
    ...(v.checks?.connections ? v.checks.connections.map((r) => checkLine(c, r)) : [row("wait", html`${v.guardConfigured ? k.waiting : k.guardNotSet}`)]),
    // item 11h: a shop with no WhatsApp: the owner's way in is the setup QR code and a passkey
    ...(v.unmet.includes("owner-signin") ? [row("wait", html`${k.ownerSigninWait}`)] : d.whatsapp.none ? [row("ok", html`${k.ownerSigninOk}`)] : []),
    // 25 Nov 2026: the WhatsApp templates warn here and never hold "Ready to go live" back (wa-templates.ts)
    ...((l) => (l ? [row(l.state, html`${l.text}`)] : []))(v.waTemplates ? waChecksLine(c.lang, v.waTemplates) : undefined),
  ];
  return layout(c, w.steps.checks, html`${head}
<div class="notice" role="status">${k.saved}</div>
${v.ready && v.activation ? activationBanner(c, v.activation) : ""}
<ul class="checks">${rows}</ul>
<p class="note">${k.readOnly}</p>
<form method="post" action="/setup/${d.id}/check">${csrf(c)}<button class="btn primary" type="submit">${k.runButton}</button></form>
${v.cost ? html`${costTable(c, v.cost)}
<form method="post" action="/setup/${d.id}/expected" class="mt">${csrf(c)}${text(k.bookingsExpected, "expectedBookings", d.expectedBookings, { mode: "numeric", max: 6 })}<button class="btn" type="submit">${c.w.common.save}</button></form>` : v.own ? messagesBlock(v.own.messages) : ""}
<h2>${w.depositStep.whatThisMeans}</h2>
<ul class="plain">${limitLines(c, d, v).map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>
${v.ready
    ? html`<div class="notice"><p class="big">${k.ready}</p><p class="note">${k.switchOn}</p>${v.certificate ? html`<a class="btn primary" href="${v.certificate}">${k.certificate}</a>` : ""}</div>`
    : v.unmet.length > 0 ? html`<p class="big">${k.notReady(v.unmet.length)}</p>` : html`<form method="post" action="/setup/${d.id}/ready">${csrf(c)}<button class="btn primary wide" type="submit">${k.readyButton}</button></form>`}
${v.shopId ? html`<p><a href="/shops/${v.shopId}">${c.w.nav.shops}</a></p>` : ""}
<p>${back}</p>`);
}

/** The limits to show on the checks page: Bookings' seven sentences, or a Fees or Orders shop's lines (the certificate's own words). */
const limitLines = (c: Ctx, d: Draft, v: ChecksView): string[] => (v.own ? v.own.lines : Object.values(limitList(c, d)));

/** The seven limits as one benefit sentence each, with this shop's own numbers. */
export function limitList(c: Ctx, d: Draft, hold = 15): { price: string; hours: string; deposit: string; refund: string; booked: string; language: string; charge: string } {
  const l = c.w.setup.limits;
  const deposit = /^\d{1,9}$/u.test(d.form.deposit) ? Number(d.form.deposit) : 200;
  const window = /^\d{1,3}$/u.test(d.windowHours) ? Number(d.windowHours) : 24;
  const amount = `₹${deposit.toLocaleString("en-IN")}`;
  return { price: l.price, hours: l.hours, deposit: l.deposit(amount, hold), refund: l.refund(window, amount), booked: l.booked, language: l.language, charge: l.charge };
}

// A plain error page; the nav is shown only when someone is signed in, so a signed-out error does not show the menu.
export function errorPage(c: Ctx, status: number, message: string): string {
  return layout(c, String(status), html`<h1>${message}</h1><p><a class="btn" href="/">${c.w.common.back}</a></p>`, { nav: Boolean(c.who) });
}

export const _forTests = { dateFmt, languageName };
