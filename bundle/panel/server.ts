// The panel's web server: plain node:http, pages rendered on the server, no JavaScript, no dependencies. One panel, two ways to run it: on a builder's
// own server, and on Geometer's server for the Operators' shops. It never has the Docker socket: it writes files (desired state, a stop request, secrets
// into the inbox) and reads files (the deployer's status) and each runtime's /status.
//
// What every request goes through, in this order: the account is read from a signed cookie; the route says who may use it; a POST must carry the form's
// CSRF token (and, when the browser sends one, an Origin that is this panel); a shop that is not yours is a 404 on every route; and the log line is
// "METHOD path status ms" with no query, no cookie and no body, and an invitation's, reset link's or geometer.dev ticket's token blanked out.
//
// Ways in: an invitation then a passphrase (both modes); a reset link for a forgotten passphrase (both modes, made on the command line); and, on Geometer's
// Operator server only, a local Operator's geometer.dev sign-in (fleet-signin.ts, plan decision 53). A shop OWNER never signs in here: owners use their own view's
// setup QR and passkey.
import { addPart, addable, exampleBlock, openCasesOf, partBlockFromForm, partsOf, partVariantsOf, removePart } from "./parts.ts";
import { applyQuickImportToDraft } from "./quick-import.ts";
import { buildOperatorClaimPayload, writeOperatorClaim } from "./operator-claim.ts";
import { partsLinkWord, partsPage } from "./views-parts.ts";
import { partsLimitFor } from "../lib/parts-limit.ts";
import { isPartName } from "../../templates/commerce/parts/src/settings.ts";
import { panelServer } from "./ondemand.ts";
import { LOGIN_WINDOW_MS } from "./ratelimit.ts";
import type { IncomingMessage, ServerResponse } from "node:http";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { LANGUAGES } from "../../modules/language/languages.ts";
import type { Settings } from "../../templates/commerce/bookings/src/settings.ts";
import type { Language } from "../../modules/language/languages.ts";
import { serviceName } from "../../templates/commerce/bookings/src/settings.ts";
import { formatInr } from "../../modules/language/format.ts";
import { pathwayVersion } from "../../templates/commerce/bookings/server/config.ts";
import { loadPrivateKey } from "../../modules/report/sign.ts";
import { kindFor } from "../lib/kinds.ts";
import { monthRange } from "../../modules/report/months.ts";
import { AccountError, createAccounts } from "./accounts.ts";
import { checkTicket, createTicketLedger, parseImportedDraft, readFleetIdentity } from "./fleet-signin.ts";
import type { Ticket } from "./fleet-signin.ts";
import { MAX_SERVICES } from "../../templates/commerce/bookings/demo/personalise.ts";
import type { Account, Role } from "./accounts.ts";
import { casesOf, monthOf, monthlyFromExport, readExport } from "./activity.ts";
import { ConfigError, DEFAULT_ACCOUNT_URL, isSecure, readPagesDomain, readServerModel, webhookUrlFor } from "./config.ts";
import type { PanelConfig } from "./config.ts";
import { SECRET_NAMES, liveView, preparedByOf, serverPaths, shopIdFromName } from "./contract.ts";
import type { SecretName } from "./contract.ts";
import type { LiveView } from "./contract.ts";
import { chargeOf, formatRupees, latestPriceList, monthlyCost, paiseOf } from "./cost.ts";
import { createAgents } from "./agents.ts";
import { agentPage, agentsSection } from "./views-agents.ts";
import type { PriceList } from "./cost.ts";
import { planView } from "./plan.ts";
import { licenceView } from "./licence.ts";
import { createEntries, entriesFromForm, sumMargins } from "./health.ts";
import { createHealthData } from "./health-data.ts";
import { createVotes } from "./votes.ts";
import { healthPage, shopHealthPage, votePage } from "./views-health.ts";
import { createGoLive, isManualInvoices } from "./golive.ts";
import type { Unmet } from "./golive.ts";
import { inboxAll, inboxFor, optionsFor } from "./inbox.ts";
import { createHandover } from "./handover.ts";
import { createLeave } from "./leave.ts";
import { readFleetMove, readFleetMoveStatus, writeFleetMove } from "../lib/fleet-move.ts";
import { panelLeave } from "./words-leave.ts";
import { createTerms, createTermsAcceptances } from "./terms.ts";
import { termsLinkWord, termsPage } from "./views-terms.ts";
import { firstCheckPage, plainLiveState, softwareTermsPage, termsStepCopy, welcomePage } from "./views-wizard.ts";
import type { ActivationView, FirstCheckView } from "./views-wizard.ts";
import { createChannels } from "./channels.ts";
import { PHONE_SHAPE, isMapLink } from "../../modules/channels/pages-file.ts";
import { SLUG_SHAPE, WHATSAPP_NUMBER, endOwnerSessions, makeOwnerRecovery, makeOwnerSetup, ownerBaseOf, ownerGrantsSummary, readPageSettings, readPagesStatus, removeOwnerPasskeys, requestOwnerPasskeyRemoval, writePageSettings } from "../lib/pages.ts";
import { ownerSetupPage, recoveryCardPage } from "./views-pages.ts";
import { ownerLinkMadePage } from "./views-channels.ts";
import { applyVoice, keepSpeech, voiceFormOf, voiceOf } from "./voice.ts";
import { voiceLinkWord, voicePage } from "./views-voice.ts";
import { exportShop } from "./export.ts";
import { PaperError, createPapers } from "./papers.ts";
import type { MadePaper } from "./papers.ts";
import { papersPage } from "./views-papers.ts";
import { ExportError } from "../export/build.ts";
import { createLimiter } from "./ratelimit.ts";
import { InboxTaken, createInbox } from "./secrets.ts";
import { createSessions } from "./session.ts";
import type { Session } from "./session.ts";
import { applyAccounts, applyBusiness, applyDeposit, applyLanguages, buildSettings, draftFromShop, keepWhatsAppProvider, newDraft, ownerNumberDisplay, paymentModuleOf, runtimeFor } from "./setup.ts";
import { gatewayOf, providerById } from "../../modules/payments/providers/index.ts";
import { SETUPS, reportOf, setupOf } from "./setups.ts";
import { PRESETS_DIR, applyPreset, cleanTrade, loadPresets, tradeLabel } from "./presets.ts";
import { setupOtherPage, setupStartPage } from "./views-presets.ts";
import { applyQuickStep1, applyQuickStep2, defaultQuickPreset, newQuickDraft, paymentSummaryLine, quickPresetById, quickPresetForDraft, quickWebhookUrl, sanitizePreviewJson, whatsappStatusOf } from "./quick-setup.ts";
import { quickStep1Page, quickStep2Page, quickStep3Page } from "./views-quick-setup.ts";
import type { QuickStep3View } from "./views-quick-setup.ts";
import { presetWords } from "./words-presets.ts";
import type { Body, Draft } from "./setup.ts";
import { applyCharacter, characterDraftFromSettings, newCharacterDraft, withCharacter } from "./character.ts";
import { ensureShopCharacter, characterDirOf } from "../lib/character.ts";
import { drawSvg } from "../character/render.ts";
import { CHARACTER_STYLES, FACES, SEED_RE, STYLE_INFO } from "../../modules/assistant/character.ts";
import type { CharacterStyle, Face, PictureFormat } from "../../modules/assistant/character.ts";
import { PICTURE_TYPES, characterReader } from "../../modules/channels/character-files.ts";
import { readAssistantSettings } from "../../modules/assistant/settings.ts";
import { createShops } from "./shops.ts";
import { CONFIRM_TOKEN, createConfirmations, planLimits, rawSettings } from "./confirmations.ts";
import { settingsDigest } from "../lib/limits-draft.ts";
import type { Change } from "../lib/limits-draft.ts";
import { confirmGoLivePage, confirmGonePage, confirmLimitsPage } from "./views-confirm.ts";
import { createStore } from "./store.ts";
import { CONFIRM_CHARS, createServerSetup } from "./server-setup.ts";
import { backupKeyFile, backupKeyPage, serverPage } from "./views-server.ts";
import { discoverTemplates } from "./templates.ts";
import { createWaTemplates, waConfirmLines } from "./wa-templates.ts";
import type { Template } from "./templates.ts";
import { createVault, loadKeyFile, plainVault } from "./vault.ts";
import { errorPage, strandedPage, handoverPage, inboxPage, invitePage, joinPage, languageName, limitList, loginPage, resetPage, setupChecksPage, signinPage, setupStepPage, shopPage, shopsPage, stopPage, when } from "./views.ts";
import type { ChecksView, Ctx, HandoverView, ShopCardView, ShopView } from "./views.ts";
import { WORDS, isDraftLanguage } from "./languages.ts";

export const MAX_BODY_BYTES = 64 * 1024;
const MONTH = /^\d{4}-(0[1-9]|1[0-2])$/u;
const DOC_FILE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,80}\.(html|json|txt)$/u;
const NOTICES = new Set(["report"]);

/** `settled`: every background job of the panel (a shop's WhatsApp template submission, wa-templates.ts) finished; `close` waits for it too. */
export interface RunningPanel { host: string; port: number; url: string; close(): Promise<void>; settled(): Promise<void> }
/** `prices`: the price list in force, which prices both a shop's plan and its running-cost line. Left out: the newest in prices/ (the repo's root) that is not a proposal. */
export interface PanelDeps { log?: (line: string) => void; prices?: PriceList }

interface Req {
  req: IncomingMessage;
  res: ServerResponse;
  path: string;
  params: string[];
  form: Body;
  account?: Account;
  session?: Session;
  ctx(): Ctx;
  lang: Language;
  extraHeaders: Record<string, string | string[]>;
}
type Handler = (r: Req) => void | Promise<void>;
interface Route { method: "GET" | "POST"; pattern: RegExp; access: "public" | "user" | "builder"; handler: Handler }

// Opens the panel's data folder (private, mode 0700) with the vault, store and the session secret, which is created once and then kept; split out so tests can open the same stores.
export function openStores(config: PanelConfig) {
  const paths = serverPaths(config.serverDir);
  mkdirSync(paths.panel, { recursive: true, mode: 0o700 });
  let vault = plainVault;
  if (config.dataKeyFile) vault = createVault(loadKeyFile(config.dataKeyFile, paths.panel));
  else if (config.mode === "hosted") throw new ConfigError("Hosted mode keeps accounts, invitations and drafts for other people, so it needs a data key: set PANEL_DATA_KEY_FILE to a file (outside the panel's folder) that holds 32 random bytes as hex.");
  const store = createStore(join(paths.panel, "data"), vault);
  const secretFile = join(paths.panel, "session-secret");
  // With a data key the cookie secret is derived from it (one secret to look after); without one it is a random file only the panel can read.
  let secret = vault.derive("session");
  if (!secret) {
    if (!existsSync(secretFile)) writeFileSync(secretFile, randomBytes(32).toString("hex"), { mode: 0o600 });
    secret = Buffer.from(readFileSync(secretFile, "utf8").trim(), "hex");
  }
  return { paths, vault, store, secret };
}

/** One request answered: what the panel's server (or the on-demand launcher, ondemand.ts) calls for every request. */
export type PanelHandler = ((req: IncomingMessage, res: ServerResponse) => Promise<void>) & { /** The panel's background jobs, finished (wa-templates.ts). */ settled?: () => Promise<void> };

// Builds everything the panel needs (stores, accounts, the routes) and returns the function that answers one request. Split from the listening so the
// launcher (ondemand.ts) can load this file only when the first request comes. `deps` lets tests replace the clock, network and runtimes.
export function panelHandler(config: PanelConfig, deps: PanelDeps = {}): PanelHandler {
  const log = deps.log ?? ((line: string) => process.stderr.write(`${line}\n`));
  const now = () => (config.now ?? Date.now)();
  const { paths, vault, store, secret } = openStores(config);
  const prices = deps.prices ?? latestPriceList();
  const accounts = createAccounts(store, now);
  // the geometer.dev tickets already used (fleet-signin.ts); only hosted mode takes tickets at all
  const tickets = createTicketLedger(store, () => Math.floor(now() / 1000));
  const shops = createShops(config, store);
  const inbox = createInbox(shops, now);
  const goLive = createGoLive(config, shops, store);
  // 25 Nov 2026: each shop's WhatsApp message templates, submitted to its own account through its Guard and read back (wa-templates.ts)
  const waTemplates = createWaTemplates(config, shops, store, () => templates(), log); // `templates` is defined below; it is only called once a request runs
  const confirmations = createConfirmations(store, now);
  // item 11d: a shop that moves to another Operator loses the owner's link the old Operator made; the new Operator makes the owner a new one
  const handover = createHandover(shops, accounts, store, now, (shop, move) => {
    channels.revoke(shop);
    // block S: fleet must learn who holds the shop now, or the old Operator stays billed. Written for the deployer, which alone holds the deployment key (lib/fleet-move.ts)
    writeFleetMove(config.serverDir, shop, { codeHash: move.codeHash, partner: accounts.byId(move.to.accountId)?.fleetPartner ?? null, to: move.to.accountName, at: new Date(now()).toISOString() });
  });
  // block S: the owner's own asks (their file, another Operator), read from the record and the deployer's status; the Operator sees them and cannot stop them
  const leave = createLeave(config.serverDir, shops, handover, now);
  const terms = createTerms(shops, config.serverDir); // B72: shop terms agreed on WhatsApp; off unless geometer.json says so
  const channels = createChannels(config.serverDir, config.publicUrl); // item 11d: each shop's page, MCP endpoint and the owner's approvals link (channels.ts)
  /** Item 11h: the templates whose shops have a page and an owner's page: Bookings (item 11d), Orders and Fees. */
  const hasPage = (kind: string | undefined): boolean => kind === "bookings" || kind === "orders" || kind === "fees" || kind === "stock-orders" || kind === "listings";
  const secure = isSecure(config);
  const sessions = createSessions(secret, { secure, now });
  const loginByAddress = createLimiter(20, LOGIN_WINDOW_MS, now);
  const loginByName = createLimiter(5, LOGIN_WINDOW_MS, now);
  const templates = () => discoverTemplates(config.templatesDir);
  // decision 65: the parts template is not one an Operator starts a shop with (the owner never chooses a template): a shop becomes one by taking a second part (/shops/<id>/parts)
  const offerable = () => templates().filter((t) => t.id !== "parts");
  // the trades of the first set-up question (presets.ts): data files next to the panel, read once; a broken one stops the panel here, naming the file
  const presets = loadPresets(PRESETS_DIR, ["bookings", ...Object.keys(SETUPS)]);
  const offeredPresets = () => presets.filter((p) => templates().some((t) => t.id === p.template));
  const signingKey = config.signingKeyFile ? loadPrivateKey(config.signingKeyFile) : undefined;
  const termsAcceptances = createTermsAcceptances({
    dataDir: store.dir,
    panelDir: paths.panel,
    vault,
    signingKey,
    now,
    ...(config.termsOverride ? { override: config.termsOverride } : {}),
  });
  const staleMs = config.staleMinutes * 60_000;
  const canInvite = config.mode === "own";
  // the server's own settings (the panel's first run, plan item 14b): only a builder, only on their own server
  const serverSetup = createServerSetup(config, store, now);

  // ---- small helpers ------------------------------------------------------------------------------------------------------------------------

  const addressOf = (req: IncomingMessage): string => {
    if (config.trustProxy) {
      const forwarded = String(req.headers["x-forwarded-for"] ?? "").split(",")[0].trim();
      if (forwarded) return forwarded;
    }
    return req.socket.remoteAddress ?? "unknown";
  };
  const origin = (req: IncomingMessage): string => config.publicUrl ?? `http://${req.headers.host ?? "localhost"}`;
  const safeNext = (next: string | null): string => (next && /^\/[A-Za-z0-9/_?=&.%-]*$/u.test(next) && !next.startsWith("//") ? next : "/");

  function pickLanguage(req: IncomingMessage, account?: Account): Language {
    const known = (l: string | undefined): l is Language => (LANGUAGES as readonly string[]).includes(l ?? "");
    if (account) return account.language;
    const cookie = sessions.readLang(req.headers.cookie);
    if (known(cookie)) return cookie;
    for (const part of String(req.headers["accept-language"] ?? "").split(",")) {
      const code = part.split(";")[0].trim().slice(0, 2).toLowerCase();
      if (known(code)) return code;
    }
    return "en";
  }

  const redactPath = (path: string) => path.replace(/^\/join\/.+$/u, "/join/[invite]").replace(/^\/confirm\/.+$/u, "/confirm/[link]").replace(/^\/signin\/.+$/u, "/signin/[ticket]").replace(/^\/reset\/.+$/u, "/reset/[link]");

  function body(res: ServerResponse, status: number, type: string, content: string | Buffer, headers: Record<string, string | string[]> = {}) {
    res.writeHead(status, { "content-type": type, "cache-control": "no-store", "x-content-type-options": "nosniff", "referrer-policy": "no-referrer", "x-frame-options": "DENY", ...(secure ? { "strict-transport-security": "max-age=31536000" } : {}), ...headers });
    res.end(content);
  }

  const cspFor = (nonce: string) => `default-src 'none'; style-src 'nonce-${nonce}'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`;

  const readForm = (req: IncomingMessage): Promise<Body | "too-big" | "bad"> => new Promise((resolve) => {
    if (!/^application\/x-www-form-urlencoded/iu.test(String(req.headers["content-type"] ?? ""))) { resolve("bad"); return; }
    if (Number(req.headers["content-length"] ?? 0) > MAX_BODY_BYTES) { resolve("too-big"); return; }
    const chunks: Buffer[] = [];
    let size = 0;
    req.on("data", (c: Buffer) => { size += c.length; if (size > MAX_BODY_BYTES) { resolve("too-big"); req.destroy(); } else chunks.push(c); });
    req.on("end", () => { const out: Body = {}; for (const [k, v] of new URLSearchParams(Buffer.concat(chunks).toString("utf8"))) out[k] = v; resolve(out); });
    req.on("error", () => resolve("bad"));
  });

  // ---- what the pages need to know ----------------------------------------------------------------------------------------------------------

  function liveOf(id: string, probe?: Parameters<typeof liveView>[2]): LiveView {
    return liveView(shops.status(id), shops.stopRequest(id), probe, now(), staleMs);
  }

  function costFor(id: string, settings: Settings): ReturnType<typeof monthlyCost> {
    const meta = shops.meta(id);
    const data = readExport(shops.paths.exports(id));
    const observed = data ? monthlyFromExport(settings, data, monthOf(now(), settings.timezone), "live", now()).bookings.made : undefined;
    return monthlyCost({
      settings, ...(shops.fleet(id)?.plan ? { plan: shops.fleet(id)!.plan! } : {}), builder: config.mode === "own", ...(observed !== undefined && observed > 0 ? { observedBookings: observed } : {}), assumptions: meta.expectedBookings !== undefined ? { bookingsPerMonth: meta.expectedBookings } : {},
      ...(config.whatsappProvider ? { whatsappProvider: config.whatsappProvider } : {}), ...(shops.runtime(id)?.services?.messaging?.provider === "gupshup-selfserve" ? { whatsappFromShopWallet: true } : {}), ...(config.hostingSharePaise !== undefined ? { hostingSharePaise: config.hostingSharePaise } : {}),
    }, prices);
  }

  function summaryOf(c: Ctx, s: Settings): NonNullable<ShopView["summary"]> {
    const w = c.w.shop;
    const dayNames = c.w.setup.business.dayNames;
    const keys = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"] as const;
    return {
      services: s.services.map((x) => `${serviceName(x, c.lang)} · ${formatInr(x.priceInr)}`),
      hours: keys.map((k, i) => `${dayNames[i]}: ${s.openingHours[k] ? w.hoursRange(s.openingHours[k]!.open, s.openingHours[k]!.close) : w.summaryClosed}`),
      deposit: w.summaryDeposit(formatInr(s.deposit.amountInr), s.deposit.holdMinutes),
      cancel: w.summaryCancel(s.cancellation.windowHours, formatInr(s.cancellation.refundLimitInr)),
      languages: s.languages.map(languageName).join(", "),
      owner: ownerNumberDisplay(s.owner.whatsapp),
    };
  }

  // ---- the routes ---------------------------------------------------------------------------------------------------------------------------------

  const routes: Route[] = [];
  const on = (method: Route["method"], pattern: RegExp, access: Route["access"], handler: Handler) => routes.push({ method, pattern, access, handler });
  const page = (r: Req, status: number, html: string) => body(r.res, status, "text/html; charset=utf-8", html, { ...r.extraHeaders, "content-security-policy": cspFor(nonceOf.get(r.req) as string) });
  const redirect = (r: Req, to: string, cookies: string[] = []) => {
    const set = [...cookies, ...(Array.isArray(r.extraHeaders["set-cookie"]) ? r.extraHeaders["set-cookie"] : r.extraHeaders["set-cookie"] ? [r.extraHeaders["set-cookie"]] : [])];
    body(r.res, 303, "text/plain; charset=utf-8", "", { location: to, ...(set.length > 0 ? { "set-cookie": set } : {}) });
  };
  const nonceOf = new WeakMap<IncomingMessage, string>();
  const notFound = (r: Req) => page(r, 404, errorPage(r.ctx(), 404, r.ctx().w.errors.notFound));

  on("GET", /^\/healthz$/u, "public", (r) => body(r.res, 200, "text/plain; charset=utf-8", "ok\n"));
  on("GET", /^\/favicon\.ico$/u, "public", (r) => body(r.res, 204, "text/plain; charset=utf-8", ""));
  on("GET", /^\/$/u, "public", (r) => redirect(r, r.account ? "/shops" : "/login"));

  on("GET", /^\/lang\/([a-z]{2})$/u, "public", (r) => {
    const code = r.params[0];
    if (!(LANGUAGES as readonly string[]).includes(code)) return notFound(r);
    if (r.account) accounts.setLanguage(r.account.id, code as Language);
    redirect(r, safeNext(new URL(r.req.url ?? "/", "http://x").searchParams.get("next")), [sessions.langCookie(code)]);
  });

  // sign in
  // on Geometer's Operator server, the sign-in page sends local Operators to geometer.dev first (fleet-signin.ts)
  const partnersUrl = config.mode === "hosted" ? { partnersUrl: config.accountUrl ?? DEFAULT_ACCOUNT_URL } : {};
  on("GET", /^\/login$/u, "public", (r) => r.account ? redirect(r, "/shops") : page(r, 200, loginPage(r.ctx(), { hostedNote: config.mode === "hosted", ...partnersUrl })));
  on("POST", /^\/login$/u, "public", async (r) => {
    const handle = (r.form.handle ?? "").slice(0, 80);
    const ip = addressOf(r.req);
    const keys = [`ip:${ip}`, `user:${handle.toLowerCase()}|${ip}`];
    const wait = Math.max(loginByAddress.blocked(keys[0]), loginByName.blocked(keys[1]));
    if (wait > 0) { r.extraHeaders["retry-after"] = String(wait); return page(r, 429, loginPage(r.ctx(), { error: r.ctx().w.login.wait(wait), handle, hostedNote: false, ...partnersUrl })); }
    const account = await accounts.authenticate(handle, r.form.passphrase ?? "");
    if (!account) {
      loginByAddress.fail(keys[0]); loginByName.fail(keys[1]);
      return page(r, 401, loginPage(r.ctx(), { error: r.ctx().w.login.wrong, handle, hostedNote: false, ...partnersUrl }));
    }
    loginByName.clear(keys[1]);
    redirect(r, "/shops", [sessions.issue(account.id, account.sessionVersion).setCookie]);
  });
  on("POST", /^\/logout$/u, "public", (r) => redirect(r, "/login", [sessions.clear()]));

  // invitations
  on("GET", /^\/join\/([A-Za-z0-9_-]{16,80})$/u, "public", (r) => {
    const token = r.params[0];
    const status = accounts.inviteStatus(token);
    const role = accounts.inviteRole(token);
    if (status !== "ok" || !role) return page(r, status === "unknown" ? 404 : 410, errorPage(r.ctx(), 410, r.ctx().w.join.problems[`invite-${status === "ok" ? "unknown" : status}`]));
    page(r, 200, joinPage(r.ctx(), { token, role, values: { name: "", company: "", handle: "", language: r.lang } }));
  });
  on("POST", /^\/join$/u, "public", async (r) => {
    const f = r.form;
    const w = r.ctx().w;
    const token = f.token ?? "";
    const result = await accounts.redeem(token, { handle: f.handle ?? "", name: f.name ?? "", company: f.company ?? "", passphrase: f.passphrase ?? "", language: f.language ?? "en" });
    if (!result.ok) {
      const gone = result.reason.startsWith("invite-");
      const role = accounts.inviteRole(token);
      if (gone || !role) return page(r, 410, errorPage(r.ctx(), 410, w.join.problems[result.reason as keyof typeof w.join.problems]));
      return page(r, 400, joinPage(r.ctx(), { token, role, error: w.join.problems[result.reason as keyof typeof w.join.problems], values: { name: (f.name ?? "").slice(0, 80), company: (f.company ?? "").slice(0, 60), handle: (f.handle ?? "").slice(0, 40), language: f.language ?? "en" } }));
    }
    redirect(r, "/shops", [sessions.issue(result.account.id, result.account.sessionVersion).setCookie]);
  });
  // ---- a local Operator's geometer.dev sign-in (hosted mode only; fleet-signin.ts). Opening the link spends nothing; the button's same-origin POST does.
  /** The ticket, checked against this server's pinned keys and id, and not spent yet; or why not, as "gone" (ran out, used) or "bad" (anything else). */
  function ticketOf(ticket: string): { ok: true; ticket: Ticket } | { ok: false; why: "gone" | "bad" } {
    const identity = readFleetIdentity(config.serverDir);
    if (!identity) { log("a geometer.dev sign-in was refused: this server has no fleet licence key or id in geometer.json"); return { ok: false, why: "bad" }; }
    const checked = checkTicket(ticket, { ...identity, nowS: Math.floor(now() / 1000) });
    if (!checked.ok) { log(`a geometer.dev sign-in was refused: ${checked.problem}`); return { ok: false, why: checked.problem === "expired" ? "gone" : "bad" }; }
    if (tickets.spent(checked.ticket.jti)) { log("a geometer.dev sign-in was refused: used"); return { ok: false, why: "gone" }; }
    return checked;
  }
  const ticketRefused = (r: Req, why: "gone" | "bad") => page(r, why === "gone" ? 410 : 400, errorPage(r.ctx(), why === "gone" ? 410 : 400, r.ctx().w.signin.problems[why]));
  on("GET", /^\/signin\/(gp1\.[0-9a-f]{16}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)$/u, "public", (r) => {
    if (config.mode !== "hosted") return notFound(r);
    const t = ticketOf(r.params[0]);
    if (!t.ok) return ticketRefused(r, t.why);
    const known = accounts.byFleetPartner(t.ticket.partner);
    const qs = new URL(r.req.url ?? "/", "http://x").searchParams;
    const prefillName = (qs.get("name") ?? "").replace(/[\r\n\t]+/gu, " ").trim().slice(0, 80);
    const qsLang = qs.get("lang") ?? "";
    const prefillLang = (LANGUAGES as readonly string[]).includes(qsLang) ? qsLang : r.lang;
    const go = qs.get("go") === "setup" ? ("setup" as const) : undefined;
    const rawDraft = qs.get("draft") ?? undefined;
    const imported = parseImportedDraft(rawDraft);
    page(r, 200, signinPage(r.ctx(), {
      ticket: r.params[0],
      ...(known ? { returning: known.name } : {}),
      values: { name: prefillName, company: "", language: prefillLang },
      ...(go ? { go } : {}),
      ...(imported && rawDraft ? { draft: { raw: rawDraft, name: imported.name } } : {}),
    }));
  });
  on("POST", /^\/signin$/u, "public", (r) => {
    if (config.mode !== "hosted") return notFound(r);
    const f = r.form;
    const t = ticketOf((f.ticket ?? "").slice(0, 2048));
    if (!t.ok) return ticketRefused(r, t.why);
    const go = f.go === "setup" ? ("setup" as const) : undefined;
    const rawDraft = typeof f.draft === "string" && f.draft.length <= 4096 ? f.draft : undefined;
    const imported = parseImportedDraft(rawDraft);
    const found = accounts.fromFleet(t.ticket.partner, { name: f.name ?? "", company: f.company ?? "", language: f.language ?? r.lang });
    if (!found.ok) return page(r, 400, signinPage(r.ctx(), {
      ticket: f.ticket ?? "",
      error: r.ctx().w.join.problems[found.reason],
      values: { name: (f.name ?? "").slice(0, 80), company: (f.company ?? "").slice(0, 60), language: f.language ?? r.lang },
      ...(go ? { go } : {}),
      ...(imported && rawDraft ? { draft: { raw: rawDraft, name: imported.name } } : {}),
    }));
    if (!tickets.spend(t.ticket)) return ticketRefused(r, "gone");
    if (t.ticket.termsVersion === termsAcceptances.document.version && !termsAcceptances.hasAccepted(found.account.id)) {
      const rec = termsAcceptances.record({
        accountId: found.account.id,
        handle: found.account.handle,
        role: found.account.role,
        acceptedBy: found.account.name,
        ...(t.ticket.termsAcceptedAt ? { acceptedAt: t.ticket.termsAcceptedAt } : {}),
        source: "fleet",
      });
      log(`terms ${rec.terms_version} (${rec.terms_sha256.slice(0, 12)}) carried from geometer.dev for ${found.account.id}`);
    }
    log(`signed in with geometer.dev: ${found.account.id}${found.made ? ", its first visit" : ""}`);
    const sessionCookie = sessions.issue(found.account.id, found.account.sessionVersion).setCookie;
    if (imported) {
      const template = templates().find((tpl) => tpl.setup === "bookings");
      if (template) {
        const id = randomBytes(12).toString("hex");
        const draft = newDraft(id, found.account.id, template, exampleOf(template), new Date(now()).toISOString());
        draft.form.name = imported.name;
        if (imported.language) {
          draft.form.language = imported.language;
          draft.primaryLanguage = imported.language;
          draft.ownerLanguage = imported.language;
        }
        if (imported.services.length > 0) {
          const rows = imported.services.slice(0, MAX_SERVICES).map((s) => ({
            id: "",
            name: s.name,
            also: s.also,
            price: String(s.price),
            minutes: String(s.minutes),
          }));
          while (rows.length < MAX_SERVICES) rows.push({ id: "", name: "", also: "", price: "", minutes: "30" });
          draft.form.services = rows;
        }
        if (imported.deposit !== undefined) draft.form.deposit = String(imported.deposit);
        if (imported.opens && imported.closes) {
          draft.form.opens = imported.opens;
          draft.form.closes = imported.closes;
        }
        if (imported.days) draft.form.days = imported.days;
        store.write(`drafts/${id}.json`, draft);
        const nextPath = `/setup/${id}/1`;
        const dest = needsTerms(found.account) ? `/setup/welcome?next=${encodeURIComponent(nextPath)}` : nextPath;
        return redirect(r, dest, [sessionCookie]);
      }
    }
    if (go === "setup") {
      const dest = needsTerms(found.account) ? "/setup/welcome?next=%2Fsetup" : "/setup";
      return redirect(r, dest, [sessionCookie]);
    }
    redirect(r, "/shops", [sessionCookie]);
  });

  // ---- a new passphrase from a reset link (both modes; made on the command line by whoever runs the server)
  on("GET", /^\/reset\/([A-Za-z0-9_-]{16,80})$/u, "public", (r) => {
    const token = r.params[0];
    const status = accounts.resetStatus(token);
    const account = accounts.resetAccount(token);
    if (status !== "ok" || !account) return page(r, status === "unknown" ? 404 : 410, errorPage(r.ctx(), status === "unknown" ? 404 : 410, r.ctx().w.reset.problems[`reset-${status === "ok" ? "unknown" : status}`]));
    page(r, 200, resetPage(r.ctx(), { token, name: account.name }));
  });
  on("POST", /^\/reset$/u, "public", async (r) => {
    const token = (r.form.token ?? "").slice(0, 80);
    const result = await accounts.redeemReset(token, r.form.passphrase ?? "");
    if (!result.ok) {
      if (result.reason.startsWith("reset-")) return page(r, 410, errorPage(r.ctx(), 410, r.ctx().w.reset.problems[result.reason as "reset-unknown" | "reset-used" | "reset-expired"]));
      const account = accounts.resetAccount(token);
      return page(r, 400, resetPage(r.ctx(), { token, name: account?.name ?? "", error: r.ctx().w.join.problems[result.reason as "short" | "long" | "same-as-handle"] }));
    }
    log(`a passphrase was reset with a link: ${result.account.id}`);
    redirect(r, "/shops", [sessions.issue(result.account.id, result.account.sessionVersion).setCookie]);
  });

  on("GET", /^\/invite$/u, "user", (r) => r.account!.role !== "builder" ? notFound(r) : page(r, 200, invitePage(r.ctx(), { hostedOnly: !canInvite })));
  on("POST", /^\/invite$/u, "user", (r) => {
    if (r.account!.role !== "builder" || !canInvite) return notFound(r);
    const role: Role = r.form.role === "builder" ? "builder" : "partner";
    const { token } = accounts.createInvite({ role, note: r.form.note ?? "", createdBy: r.account!.id });
    page(r, 200, invitePage(r.ctx(), { link: `${origin(r.req)}/join/${token}`, hostedOnly: false }));
  });

  // ---- this server: its model and key, its backups, Google (the panel's first run, plan item 14b). A builder's own server only: Geometer runs its hosted one by hand.
  const SAVED: Record<string, string> = {
    model: "Saved. The server applies it within a few seconds.",
    backup: "Saved. The server writes a test object to the bucket, reads it back and deletes it; the result shows here.",
    google: "Saved. The server puts the key in place within a few seconds.",
    speech: "Saved. The server puts the key in place within a few seconds.",
    key: "Confirmed. This server deleted its copy of the backup key's secret half. Keep the copy you saved: it is the only key that opens a backup.",
  };
  const serverNotice = (r: Req) => { const k = new URL(r.req.url ?? "/", "http://x").searchParams.get("saved"); return k && Object.hasOwn(SAVED, k) ? { notice: SAVED[k] } : {}; };
  const ownServer = (r: Req): boolean => { if (config.mode === "own") return true; notFound(r); return false; };
  on("GET", /^\/server$/u, "builder", (r) => { if (ownServer(r)) page(r, 200, serverPage(r.ctx(), serverSetup.view(), serverNotice(r))); });
  on("POST", /^\/server\/model$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    const done = serverSetup.requestModel(r.form, r.account!);
    if (!done.ok) return page(r, 400, serverPage(r.ctx(), serverSetup.view(), { problems: done.problems }));
    redirect(r, "/server?saved=model");
  });
  on("POST", /^\/server\/backup$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    const done = serverSetup.requestBackup(r.form, r.account!);
    if (!done.ok) return page(r, 400, serverPage(r.ctx(), serverSetup.view(), { problems: done.problems }));
    // a key pair made just now: its secret half is shown next, before anything else
    redirect(r, done.madeKey ? "/server/backup-key" : "/server?saved=backup");
  });
  on("POST", /^\/server\/backup\/test$/u, "builder", (r) => { if (ownServer(r)) redirect(r, serverSetup.retestBackup(r.account!) ? "/server?saved=backup" : "/server"); });
  on("POST", /^\/server\/google$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    if (!serverSetup.putGoogle(r.form.google ?? "").ok) return page(r, 400, serverPage(r.ctx(), serverSetup.view(), { problems: [{ field: "google", message: "That is not a Google service account's key file: paste the whole JSON file, from { to }." }] }));
    redirect(r, "/server?saved=google");
  });
  on("POST", /^\/server\/speech$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    if (!serverSetup.putSpeechKey(r.form.speech ?? "").ok) return page(r, 400, serverPage(r.ctx(), serverSetup.view(), { problems: [{ field: "speech", message: "That is not a key's shape: one line with no spaces, as the provider shows it." }] }));
    redirect(r, "/server?saved=speech");
  });
  on("GET", /^\/server\/backup-key$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    const v = serverSetup.view();
    page(r, 200, backupKeyPage(r.ctx(), { ...(serverSetup.backupSecret() ? { identity: serverSetup.backupSecret() } : {}), ...(v.backupKey ? { recipient: v.backupKey.recipient } : {}), ...(v.backupKey?.confirmedAt ? { confirmedAt: v.backupKey.confirmedAt } : {}) }));
  });
  on("GET", /^\/server\/backup-key\.txt$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    const identity = serverSetup.backupSecret();
    const v = serverSetup.view();
    if (!identity || !v.backupKey) return notFound(r);
    body(r.res, 200, "text/plain; charset=utf-8", backupKeyFile(identity, v.backupKey.recipient, v.serverId, v.backupKey.madeAt), { "content-disposition": `attachment; filename="geometer-backup-key${v.serverId ? `-${v.serverId}` : ""}.txt"` });
  });
  on("POST", /^\/server\/backup-key\/confirm$/u, "builder", (r) => {
    if (!ownServer(r)) return;
    const v = serverSetup.view();
    const again = (error: string) => page(r, 400, backupKeyPage(r.ctx(), { ...(serverSetup.backupSecret() ? { identity: serverSetup.backupSecret() } : {}), ...(v.backupKey ? { recipient: v.backupKey.recipient } : {}), error }));
    if (r.form.off !== "yes") return again("Tick the box to say it is somewhere that is not this server.");
    if (!serverSetup.confirmBackupKey(r.form.last ?? "")) return again(`Those are not the last ${CONFIRM_CHARS} characters of the key. Look at the copy you saved: if it does not end the same, save it again.`);
    redirect(r, "/server?saved=key");
  });

  // shops
  on("GET", /^\/shops$/u, "user", (r) => {
    handover.sweep();
    const c = r.ctx();
    const cards: ShopCardView[] = shops.visibleTo(r.account!).map(({ id }) => {
      const owner = shops.owner(id); // who set it up: it never changes, even when the shop moves to someone else
      const read = shops.status(id);
      const settings = shops.settings(id);
      return {
        id, name: settings?.name ?? id, live: liveOf(id),
        ...(read.ok && read.status.limits ? { limits: { proven: read.status.limits.proven, of: read.status.limits.of } } : {}),
        ...(read.ok && read.status.versions?.pathway ? { version: read.status.versions.pathway } : {}), ...(owner ? { setUpBy: owner.accountName } : {}),
        // decision 39: a shop the lease does not list has no licence, and its Guards take no new work, so the card says so
        ...(read.ok && read.status.licence ? { licence: read.status.licence.listed ? read.status.licence.state : "none" as const } : {}),
      };
    });
    const firstRun = config.mode === "own" && r.account!.role === "builder" && !serverSetup.view().done;
    // a builder's own agents, beside the shops (none for an Operator: agents.ids answers nothing)
    const own = agents.ids(r.account!).map((id) => agents.view(id, staleMs, unfinished));
    page(r, 200, shopsPage(c, { all: r.account!.role === "builder", cards, ...(firstRun ? { serverToDo: true } : {}), serverLink: config.mode === "own" && r.account!.role === "builder", agents: agentsSection(c, own) }));
  });

  // ---- own agents (B51's rest, 12 Nov 2026): what a builder sees of each agent they wrote, and three requests the deployer carries out. Builders only (a 404 for anyone
  // else, as for a shop that is not theirs); each POST writes a request file with a name and an id (agents.ts), never anything that reaches a command.
  const agents = createAgents(config);
  const agentOf = (r: Req): string | undefined => { const id = agents.find(r.account!, r.params[0]); if (!id) notFound(r); return id; };
  on("GET", /^\/agents\/([a-z0-9-]{1,40})$/u, "builder", (r) => {
    const id = agentOf(r);
    if (!id) return;
    const v = agents.view(id, staleMs, unfinished);
    const licence = licenceView(v.status?.licence, shops.fleet(id)?.licence, now());
    // the builder licence's price, from the price list in force (never written here)
    const charge = prices ? chargeOf(prices, null, true) : null;
    page(r, 200, agentPage(r.ctx(), v, { ...(licence ? { licence } : {}), ...(charge?.fee ? { price: formatRupees(paiseOf(charge.fee.value)) } : {}) }));
  });
  on("POST", /^\/agents\/([a-z0-9-]{1,40})\/stop$/u, "builder", (r) => {
    const id = agentOf(r);
    if (!id) return;
    const request = shops.requestStop(id, r.account!); // the same stop request as a shop's: the deployer pulls the kill switch on the agent's Guards
    log(`stop requested for own agent ${id} by ${r.account!.id} (${request.requestId})`);
    redirect(r, `/agents/${id}`);
  });
  on("POST", /^\/agents\/([a-z0-9-]{1,40})\/crash-test$/u, "builder", (r) => {
    const id = agentOf(r);
    if (!id) return;
    agents.requestCrashTest(id, r.account!);
    log(`crash test requested for own agent ${id} by ${r.account!.id}`);
    redirect(r, `/agents/${id}`);
  });
  on("POST", /^\/agents\/([a-z0-9-]{1,40})\/rotate$/u, "builder", (r) => {
    const id = agentOf(r);
    if (!id) return;
    const guard = (r.form.guard ?? "") === "" ? undefined : r.form.guard;
    if (!agents.requestRotate(id, r.account!, guard)) return notFound(r);
    log(`new credentials requested for own agent ${id}${guard ? ` (${guard})` : ""} by ${r.account!.id}`); // the log never holds a credential: the panel never has one
    redirect(r, `/agents/${id}`);
  });

  // the unfinished-work inbox (B31): every shop this person may see, read from each shop's exported record
  const unfinished = optionsFor(config.approvalWaitHours);
  on("GET", /^\/inbox$/u, "user", (r) => {
    handover.sweep();
    const c = r.ctx();
    const notice = new URL(r.req.url ?? "/", "http://x").searchParams.get("notice");
    page(r, 200, inboxPage(c, { shops: inboxAll(shops, r.account!, now(), unfinished), ...(notice && Object.hasOwn(c.w.inbox.recover, notice) ? { notice: c.w.inbox.recover[notice as keyof typeof c.w.inbox.recover] } : {}) }));
  });

  // client health and margin (B32): what needs a look, the running cost, what the person charges and keeps. The person's own entries stay in the panel's store.
  const healthEntries = createEntries(store);
  const healthData = createHealthData({ config, shops, entries: healthEntries, prices, now, unfinished });
  const votes = createVotes(store, shops, now);
  on("GET", /^\/health$/u, "user", (r) => {
    handover.sweep();
    const list = healthData.all(r.account!);
    page(r, 200, healthPage(r.ctx(), { shops: list, sum: sumMargins(list.map((s) => s.margin)), month: healthData.month(), innovator: votes.isInnovator(r.account!) }));
  });
  on("GET", /^\/health\/([a-z0-9-]{1,40})$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const saved = new URL(r.req.url ?? "/", "http://x").searchParams.get("notice") === "saved";
    const shop = healthData.shop(r.account!, ref.id);
    page(r, 200, shopHealthPage(r.ctx(), { shop, month: healthData.month(shops.settings(ref.id)?.timezone), ...(saved ? { saved } : {}) }));
  });
  on("POST", /^\/health\/([a-z0-9-]{1,40})$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const month = healthData.month(shops.settings(ref.id)?.timezone);
    const made = entriesFromForm(r.form, month);
    if (!made.ok) return page(r, 400, shopHealthPage(r.ctx(), { shop: healthData.shop(r.account!, ref.id), month, problem: made.problem, values: { price: r.form.price ?? "", setup: r.form.setup ?? "", minutes: r.form.minutes ?? "", rate: r.form.rate ?? "" } }));
    healthEntries.write(r.account!.id, ref.id, made.entries);
    log(`health entries of ${ref.id} saved by ${r.account!.id}`); // the log never holds an amount
    redirect(r, `/health/${ref.id}?notice=saved`);
  });

  // the template vote for the first 100 innovators (B56): a 404 for anyone fleet has not flagged as an innovator; results (counts only) only after voting
  on("GET", /^\/vote$/u, "user", (r) => {
    if (!votes.isInnovator(r.account!)) return notFound(r);
    const mine = votes.mine(r.account!);
    const saved = new URL(r.req.url ?? "/", "http://x").searchParams.get("notice") === "saved";
    page(r, 200, votePage(r.ctx(), { round: votes.round, mine, counts: mine ? votes.counts() : undefined, ...(saved ? { saved } : {}) }));
  });
  on("POST", /^\/vote$/u, "user", (r) => {
    if (!votes.isInnovator(r.account!)) return notFound(r);
    if (!votes.cast(r.account!, r.form.option ?? "")) {
      const mine = votes.mine(r.account!);
      return page(r, 400, votePage(r.ctx(), { round: votes.round, mine, counts: mine ? votes.counts() : undefined, refused: true }));
    }
    log(`template vote changed by ${r.account!.id}`);
    redirect(r, "/vote?notice=saved");
  });

  on("GET", /^\/shops\/([a-z0-9-]{1,40})$/u, "user", async (r) => {
    handover.sweep();
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const c = r.ctx();
    const id = ref.id;
    const settings = shops.settings(id);
    const read = shops.status(id);
    const { probe, counts } = await shops.probeRuntime(id);
    const live = liveOf(id, probe);
    const stop = shops.stopRequest(id);
    const data = readExport(shops.paths.exports(id));
    const month = settings ? monthOf(now(), settings.timezone) : "";
    const kindId = shops.kind(id);
    const own = setupOf(kindId);
    // decision 65: a shop of several parts has no one template's summary, cost table, report or limit lines here: its parts page says what it runs (/shops/<id>/parts)
    const isParts = kindId === "parts";
    const report = settings && data && !own && !isParts ? monthlyFromExport(settings, data, month, "live", now()) : undefined;
    const notice = new URL(r.req.url ?? "/", "http://x").searchParams.get("notice");
    const pagesNotice = new URL(r.req.url ?? "/", "http://x").searchParams.get("pages");
    const plan = planView(shops.fleet(id), prices, config.mode === "own", counts?.ai?.budget, shops.budgetOverride(id)); // a panel on a builder's own server: the builder licence; the shop's own model budget comes from its runtime's status (decision 60)
    const licence = licenceView(read.ok ? read.status.licence : undefined, shops.fleet(id)?.licence, now());
    const wa = await waTemplates.fresh(id); // read from the provider only when what is kept is old (never a send)
    const view: ShopView = {
      id, name: settings?.name ?? id, live, ...(wa.state || wa.busy ? { waTemplates: wa } : {}), status: read.ok ? read.status : undefined, ...(stop ? { stopRequestedAt: stop.requestedAt } : {}),
      ...(tradeLabel(shops.meta(id).trade, presets, c.lang) ? { trade: tradeLabel(shops.meta(id).trade, presets, c.lang) } : {}),
      summary: settings && !own && !isParts ? summaryOf(c, settings) : undefined,
      // a Fees or Orders shop: its own pieces, with the plan's allowance from the price list in force; Bookings: the cost table
      ...(isParts ? {} : own ? (settings ? { own: own.pieces(c, settings, data, month, prices.rates["plan.business.allowance"]?.count ?? null, now()) } : {}) : { cost: costFor(id, settings ?? ({ reminders: { hoursBefore: [24, 2] }, deposit: { amountInr: 0 } } as unknown as Settings)) }),
      ...(plan ? { plan } : {}),
      ...(licence ? { licence } : {}),
      ...(report ? { activity: { made: report.bookings.made, cancelled: report.bookings.cancelled, moved: report.bookings.moved, deposits: report.money.deposits.count, refunds: report.money.refunds.count, saidNo: report.stopped.total, owner: report.owner } } : {}),
      inbox: inboxFor(shops, id, now(), unfinished),
      ...(leave.view(id) ? { leave: leave.view(id)! } : {}),
      ...(counts ? { liveCounts: { bookings: counts[kindFor(kindId)!.casesName] ?? {}, waitingForOwner: Number(counts.refunds?.waitingForOwner ?? 0), needBuilder: Number(counts.refunds?.needBuilder?.total ?? 0) } } : {}),
      termsLink: terms.on() ? termsLinkWord(c.lang) : undefined,
      // decision 65: every shop whose template can be a part (and every parts shop) has the parts page
      ...(isParts || isPartName(kindId) ? { partsLink: partsLinkWord(c.lang) } : {}),
      // item 11d: a shop whose template has a page (Bookings; item 11h: Orders and Fees too), and only a panel that knows the server's public address can show its links
      // Stock orders has an owner's page and no public page, so there is no booking-page block to show for it
      ...(hasPage(kindId) && kindId !== "stock-orders" && kindId !== "listings" && channels.view(id) ? { channels: channels.view(id)!, channelsKind: kindId as "bookings" | "orders" | "fees" } : {}),
      // item 11f: the shop's page on the pages domain (its short name, where it stands at fleet) and the owner's sessions; a builder chooses "hub" or "own"
      ...(hasPage(kindId) ? { pages: { settings: readPageSettings(config.serverDir, id, config.mode === "hosted"), ...(readPagesStatus(config.serverDir, id) ? { status: readPagesStatus(config.serverDir, id)! } : {}), canChoose: config.mode === "own", grants: ownerGrantsSummary(config.serverDir, id), ...(ownerAccessOf(counts) ? { access: ownerAccessOf(counts)! } : {}) } } : {}),
      ...(pagesNotice === "ended" || pagesNotice === "bad" || pagesNotice === "removed" || pagesNotice === "locked" || pagesNotice === "requested" ? { pagesNotice } : {}),
      // item 11i: the shop's assistant, for a template with the Character step: its name and the version of its drawn pictures
      ...(templates().find((t) => t.id === kindId)?.steps.includes("character") ? { character: (() => { const raw = rawSettings(shops, id); const a = raw?.assistant ? readAssistantSettings(raw.assistant, []) : undefined; const version = characterReader(characterDirOf(config.serverDir, id))()?.version; return { has: a !== undefined, shop: settings?.name ?? id, ...(a?.character.name ? { name: a.character.name } : {}), ...(version && a ? { version } : {}) }; })() } : {}),
      voiceLink: voiceLinkWord(c.lang),
      papers: { goLive: goLive.documents(id, "go-live"), monthly: goLive.documents(id, "monthly"), canMakeReport: Boolean(data && settings) && kindId !== "listings", month },
      isBuilder: r.account!.role === "builder",
      ...(r.account!.role === "builder" ? { details: { statusJson: read.ok ? JSON.stringify(read.status, null, 2) : "—", pins: JSON.stringify(shops.pins(id) ?? {}, null, 2), runtimeJson: JSON.stringify(counts ?? {}, null, 2) } } : {}),
      limitsText: !settings || isParts ? [] : own ? own.limitLines({} as unknown as Draft, settings, c.lang, settings) : Object.values(limitList(c, { form: { deposit: String(settings.deposit.amountInr) }, windowHours: String(settings.cancellation.windowHours) } as unknown as Draft, settings.deposit.holdMinutes)),
      ...(notice && NOTICES.has(notice) ? { notice: c.w.shop.reportMade } : {}),
    };
    page(r, 200, shopPage(c, view));
  });

  // 25 Nov 2026: "Send the N not sent yet" on the shop page: the shop's templates that its account does not hold go now, in the background (wa-templates.ts)
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/wa-templates$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    waTemplates.submit(ref.id);
    log(`wa-templates ${ref.id}: sent by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}`);
  });

  // item 11d: the owner's approvals link. Making one shows it once and keeps only its hash; a new one replaces the old; revoking removes the file. The deployer hands the
  // hash to the shop's runtime and relay, or takes it away, at its next pass (every 10 s), and they check every request against their own copy.
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-link$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !hasPage(shops.kind(ref.id))) return notFound(r);
    const link = channels.make(ref.id, new Date(now()));
    if (!link) return notFound(r);
    log(`owner's approvals link of ${ref.id} made by ${r.account!.id}`); // the link itself is never logged
    page(r, 200, ownerLinkMadePage(r.ctx(), ref.id, link));
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-link\/revoke$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    channels.revoke(ref.id);
    log(`owner's approvals link of ${ref.id} switched off by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}`);
  });

  // item 11f: the shop's page. The Operator (or builder) picks the short name and the WhatsApp number the page shows; a builder also picks the pages domain or
  // their own. Only the choice is written (shops/<shop>/page.json): the deployer claims the name at fleet within a pass and writes what came of it for this page.
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/page$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !hasPage(shops.kind(ref.id))) return notFound(r); // item 11h: Orders' and Fees' shops have a page too
    const slug = (r.form.slug ?? "").trim().toLowerCase();
    const whatsapp = (r.form.whatsapp ?? "").replace(/[\s-]/gu, "");
    // batch 5 and 3: the shop's own phone and map link (every customer page), and the Operator's name and number (the owner's app and every error page)
    const phone = (r.form.phone ?? "").replace(/[\s().-]/gu, "");
    const map = (r.form.map ?? "").trim();
    const partnerName = (r.form.partnerName ?? "").replace(/\s+/gu, " ").trim();
    const partnerPhone = (r.form.partnerPhone ?? "").replace(/[\s().-]/gu, "");
    if ((slug !== "" && !SLUG_SHAPE.test(slug)) || (whatsapp !== "" && !WHATSAPP_NUMBER.test(whatsapp))
      || (phone !== "" && !PHONE_SHAPE.test(phone)) || (map !== "" && !isMapLink(map))
      || (partnerPhone !== "" && (!PHONE_SHAPE.test(partnerPhone) || partnerName === "" || partnerName.length > 60))) return redirect(r, `/shops/${ref.id}?pages=bad`);
    const pages = config.mode === "hosted" ? "hub" : r.form.pages === "hub" ? "hub" : "own"; // Geometer's Operator server is always on the pages domain
    writePageSettings(config.serverDir, ref.id, { pages, ...(slug ? { slug } : {}), ...(whatsapp ? { whatsapp } : {}), ...(phone ? { phone } : {}), ...(map ? { map } : {}), ...(partnerPhone ? { partner: { name: partnerName, phone: partnerPhone } } : {}) });
    log(`page of ${ref.id} set by ${r.account!.id}: ${pages}${slug ? ` ${slug}` : ""}`);
    redirect(r, `/shops/${ref.id}`);
  });
  // item 11f: "sign out every device". Every owner session made before now ends; the deployer hands the file to the shop's runtime, which refuses those sessions
  // from its next request and says so once in the record.
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-sessions\/end$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !hasPage(shops.kind(ref.id))) return notFound(r);
    endOwnerSessions(config.serverDir, ref.id, new Date(now()));
    log(`every owner session of ${ref.id} signed out by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}?pages=ended`);
  });

  // item 11h: the owner's passkeys. The setup QR and the recovery card are shown once, on the page that makes them; only their hashes are written
  // (shops/<shop>/owner-grants.json), and the deployer hands the file to the shop's runtime at its next pass (10 s). The address in them is the owner's view's
  // own, worked out as the deployer works it out (lib/pages.ts ownerBaseOf), because the runtime checks each passkey against that origin.
  const ownerBase = (id: string): string | undefined => {
    if (!config.publicUrl) return undefined;
    const domain = readPagesDomain(config.serverDir);
    return ownerBaseOf({ publicUrl: config.publicUrl, ...(domain ? { pagesDomain: domain } : {}), shop: id, settings: readPageSettings(config.serverDir, id, config.mode === "hosted"), status: readPagesStatus(config.serverDir, id) });
  };
  // Owner's item 2 ("no Operator holds a shop hostage"): once the owner holds a passkey the RUNTIME closes the setup QR and the card (owner-access.ts: it would not honour
  // one made now), and turns "remove the passkeys" into a request with a wait. This panel only asks the runtime (its /status) so it can say so plainly and not hand the
  // Operator a QR that would not work; it is a courtesy, not the lock. A runtime that does not answer is treated as "not locked": the runtime still decides.
  const ownerLocked = async (id: string) => { const a = (await shops.probeRuntime(id)).counts?.ownerAccess as { locked?: boolean; removal?: unknown } | undefined; return { locked: a?.locked === true, pending: a?.removal !== undefined }; };
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-setup$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const base = ref && hasPage(shops.kind(ref.id)) ? ownerBase(ref.id) : undefined;
    if (!ref || !base) return notFound(r);
    if ((await ownerLocked(ref.id)).locked) return redirect(r, `/shops/${ref.id}?pages=locked`);
    const made = makeOwnerSetup(config.serverDir, ref.id, new Date(now()));
    log(`owner's setup QR of ${ref.id} made by ${r.account!.id}`); // the token itself is never logged
    page(r, 200, ownerSetupPage(r.ctx(), ref.id, `${base}/setup/${made.token}`, made.expiresAt));
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-recovery$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const base = ref && hasPage(shops.kind(ref.id)) ? ownerBase(ref.id) : undefined;
    if (!ref || !base) return notFound(r);
    if ((await ownerLocked(ref.id)).locked) return redirect(r, `/shops/${ref.id}?pages=locked`);
    const codes = makeOwnerRecovery(config.serverDir, ref.id, new Date(now()));
    log(`owner's recovery card of ${ref.id} made by ${r.account!.id}`); // the codes are never logged
    page(r, 200, recoveryCardPage(r.ctx(), ref.id, shops.settings(ref.id)?.name ?? ref.id, codes, `${base}/recover`, shops.settings(ref.id)?.owner?.language ?? r.ctx().lang));
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/owner-passkeys\/remove$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !hasPage(shops.kind(ref.id))) return notFound(r);
    const state = await ownerLocked(ref.id);
    if (state.locked) {
      // the owner holds a passkey: a REQUEST, which the runtime times (48 hours), shows to the owner at once and applies itself unless the owner cancels
      if (!state.pending) requestOwnerPasskeyRemoval(config.serverDir, ref.id, r.account!.name, new Date(now()));
      log(`removal of every owner passkey of ${ref.id} ${state.pending ? "already waiting" : "requested"} by ${r.account!.id}`);
      return redirect(r, `/shops/${ref.id}?pages=requested`);
    }
    removeOwnerPasskeys(config.serverDir, ref.id, new Date(now()));
    log(`every owner passkey of ${ref.id} removed by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}?pages=removed`);
  });

  // a recovery step from the to-do list: only an action the list itself offers for that case right now, and only as a request to the shop's own agent
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/recover$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const offered = inboxFor(shops, ref.id, now(), unfinished).items.some((o) => o.caseId === (r.form.case ?? "") && o.actions.includes(r.form.action ?? ""));
    if (offered) shops.requestRecovery(ref.id, r.form.case, r.form.action, r.account!);
    log(`recovery ${r.form.action ?? "?"} on ${ref.id} by ${r.account!.id}: ${offered ? "asked" : "refused"}`);
    redirect(r, `/inbox?notice=${offered ? "sent" : "refused"}`);
  });

  // taking a shop's files out (B38): the same package as `geometer export`, built from files only, so it works for a stopped shop and a lapsed plan
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/export$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    try {
      const { built, tgz } = exportShop(config, shops, goLive.docs, ref.id, now(), { name: r.account!.name, role: r.account!.role });
      log(`export of ${ref.id} downloaded by ${r.account!.id}`);
      body(r.res, 200, "application/gzip", tgz, { "content-disposition": `attachment; filename="${built.name}.tar.gz"` });
    } catch (e) {
      if (!(e instanceof ExportError)) throw e;
      page(r, 409, errorPage(r.ctx(), 409, e.message));
    }
  });

  // the papers (B28, B35, B36): the record of one case, a person's statement, the agent's identity paper (full and public), the record as an evidence pack. Each goes
  // through shops.find, so an Operator gets a 404 for a shop that is not theirs; a person's number is only ever in a POST body, never in the address or the log
  const papers = createPapers(config, shops, goLive.docs, now);
  const PAPER_CSP = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'";
  const sendPaper = (r: Req, made: MadePaper | undefined) => (made ? body(r.res, 200, made.type, made.text, { "content-security-policy": PAPER_CSP, ...(made.file.endsWith(".json") || made.file.endsWith(".txt") ? { "content-disposition": `attachment; filename=\"${made.file}\"` } : {}) }) : notFound(r));
  const paperRoute = (pattern: RegExp, method: "GET" | "POST", make: (r: Req, id: string) => MadePaper | undefined, what: string) => on(method, pattern, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    try { const made = make(r, ref.id); log(`${what} of ${ref.id} downloaded by ${r.account!.id}`); sendPaper(r, made); }
    catch (e) { if (!(e instanceof PaperError)) throw e; page(r, 409, papersPage(r.ctx(), { id: ref.id, name: shops.settings(ref.id)?.name ?? ref.id, cases: caseIds(ref.id), problem: e.message })); }
  });
  const query = (r: Req) => new URL(r.req.url ?? "/", "http://x").searchParams;
  const caseIds = (id: string): string[] => { const d = readExport(shops.paths.exports(id)); return d ? casesOf(d, shops.kind(id)).map((x) => x.id).reverse() : []; };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/papers$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    page(r, 200, papersPage(r.ctx(), { id: ref.id, name: shops.settings(ref.id)?.name ?? ref.id, cases: caseIds(ref.id), public: papers.publicOf(ref.id), saved: query(r).get("notice") === "public" }));
  });
  // the operator's choice of what the public identity paper shows (B36): any of the choosable fields, never customer data (there is none in it to choose)
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/papers\/public$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const chosen = papers.setPublic(ref.id, Object.keys(r.form).filter((k) => k.startsWith("show_") && r.form[k] === "1").map((k) => k.slice(5)));
    log(`public fields of ${ref.id} set by ${r.account!.id}: ${chosen.join(",") || "none"}`);
    redirect(r, `/shops/${ref.id}/papers?notice=public`);
  });
  paperRoute(/^\/shops\/([a-z0-9-]{1,40})\/papers\/case$/u, "GET", (r, id) => {
    const caseId = query(r).get("case") ?? "";
    if (!/^[a-z]-[0-9]{1,8}$/u.test(caseId)) throw new PaperError("Choose a case from the list.");
    return papers.dispute(id, caseId, query(r).get("lang") ?? undefined).find((m) => m.file.endsWith(query(r).get("as") === "json" ? ".json" : ".html"));
  }, "record of one case");
  paperRoute(/^\/shops\/([a-z0-9-]{1,40})\/papers\/statement$/u, "POST", (r, id) => papers.statement(id, r.form.number ?? "", r.form.lang).find((m) => m.file.endsWith(r.form.as === "json" ? ".json" : ".html")), "a statement");
  paperRoute(/^\/shops\/([a-z0-9-]{1,40})\/papers\/(identity|identity-public)\.(json|html)$/u, "GET", (r, id) => {
    const made = papers.identity(id, query(r).get("lang") ?? undefined);
    return (r.params[1] === "identity" ? made.full : made.public).find((m) => m.file.endsWith(`.${r.params[2]}`));
  }, "identity paper");
  paperRoute(/^\/shops\/([a-z0-9-]{1,40})\/papers\/ledger\/(pack|anchor)\.json$/u, "GET", (r, id) => papers.ledger(id).find((m) => m.file.endsWith(`-${r.params[1]}.json`)), "evidence pack");

  // B72: the shop terms the owner agrees to on WhatsApp. Every route answers "not found" while the server setting is off, so the page does not exist for anyone by default.
  const termsPageFor = (r: Req, id: string, problem = false): void => {
    const c = r.ctx();
    page(r, problem ? 400 : 200, termsPage(c, { id, name: shops.settings(id)?.name ?? id, state: terms.status(id), ...(terms.file(id) ? { file: terms.file(id) } : {}), problem }));
  };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/terms$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !terms.on()) return notFound(r);
    termsPageFor(r, ref.id);
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/terms$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !terms.on()) return notFound(r);
    const saved = terms.save(ref.id, r.form);
    if (saved.ok) log(`shop terms details of ${ref.id} saved by ${r.account!.id}`);
    termsPageFor(r, ref.id, !saved.ok);
  });
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/terms\/copy\.txt$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref || !terms.on()) return notFound(r);
    const made = terms.copy(ref.id);
    if (made) log(`shop terms copy of ${ref.id} downloaded by ${r.account!.id}`);
    sendPaper(r, made);
  });
  // decision 65: the shop's template parts (panel/parts.ts says the rules): which it runs, add one, take one out. Writes settings.json and pathway.lock; the deployer then runs
  // the shop on go/cmd/parts at its next pass. The parts limit is the plan's (lib/parts-limit.ts, from the price list in force); the open cases are the runtime's own count.
  const partsPageFor = async (r: Req, id: string, o: { saved?: boolean; problems?: string[]; block?: { part: string; text: string }; values?: { part: string; form: Record<string, string | undefined> } } = {}): Promise<void> => {
    const raw = rawSettings(shops, id) ?? {};
    const lock = shops.lock(id) ?? "";
    const limit = partsLimitFor(shops.fleet(id)?.plan, prices);
    const examples = addable(raw, lock).map((part) => {
      const t = templates().find((x) => x.id === part);
      let block: Record<string, unknown> = {};
      try { if (t?.settingsExample) block = exampleBlock(part, JSON.parse(readFileSync(join(t.folder, t.settingsExample), "utf8")) as Record<string, unknown>); } catch { block = {}; }
      return { part, block: o.block?.part === part ? o.block.text : JSON.stringify(block, null, 2), ...(o.values?.part === part ? { values: o.values.form } : {}) };
    });
    const carried = typeof raw.carried === "string" ? raw.carried : undefined;
    page(r, o.problems ? 400 : 200, partsPage(r.ctx(), { id, name: shops.settings(id)?.name ?? id, parts: partsOf(raw, lock), variants: partVariantsOf(raw, lock), ...(carried ? { carried } : {}), addable: examples, ...(limit !== undefined ? { limit } : {}), ...(o.saved ? { saved: true } : {}), ...(o.problems ? { problems: o.problems } : {}) }));
  };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/parts$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    await partsPageFor(r, ref.id, { saved: new URL(r.req.url ?? "/", "http://x").searchParams.get("saved") === "1" });
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/parts\/add$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const part = String(r.form.part ?? "");
    const raw = rawSettings(shops, ref.id) ?? {};
    let block: unknown;
    const text = String(r.form.block ?? "");
    if (r.form.mode === "form" && isPartName(part)) {
      const t = templates().find((x) => x.id === part);
      let example: Record<string, unknown> = {};
      try { if (t?.settingsExample) example = exampleBlock(part, JSON.parse(readFileSync(join(t.folder, t.settingsExample), "utf8")) as Record<string, unknown>); } catch { example = {}; }
      const langs = Array.isArray(raw.languages) ? (raw.languages as Language[]) : ["en" as Language];
      const built = partBlockFromForm(part, r.form, example, langs);
      if (!built.ok) return partsPageFor(r, ref.id, { problems: built.errors, values: { part, form: r.form } });
      block = built.block;
    } else {
      try { block = JSON.parse(text); } catch { return partsPageFor(r, ref.id, { problems: ["The part's settings are not valid JSON."], block: { part, text } }); }
    }
    const made = addPart({ settings: raw, lock: shops.lock(ref.id) ?? "", part, block, plan: shops.fleet(ref.id)?.plan ?? null, limit: partsLimitFor(shops.fleet(ref.id)?.plan, prices) });
    if (!made.ok) return partsPageFor(r, ref.id, { problems: made.errors, ...(r.form.mode === "form" ? { values: { part, form: r.form } } : { block: { part, text } }) });
    shops.writeFolder(ref.id, { settings: made.settings, runtime: shops.runtime(ref.id) ?? {}, lock: made.lock }, undefined, r.account!);
    log(`part ${part} added to ${ref.id} by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}/parts?saved=1`);
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/parts\/remove$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const part = String(r.form.part ?? "");
    const { counts } = await shops.probeRuntime(ref.id);
    const cases = counts ? (counts[kindFor("parts")!.casesName] as Record<string, unknown> | undefined) : undefined;
    const made = removePart({ settings: rawSettings(shops, ref.id) ?? {}, lock: shops.lock(ref.id) ?? "", part, openCases: counts ? openCasesOf(cases, part) : undefined });
    if (!made.ok) return partsPageFor(r, ref.id, { problems: made.errors });
    shops.writeFolder(ref.id, { settings: made.settings, runtime: shops.runtime(ref.id) ?? {}, lock: made.lock }, undefined, r.account!);
    log(`part ${part} taken out of ${ref.id} by ${r.account!.id}`);
    redirect(r, `/shops/${ref.id}/parts?saved=1`);
  });
  // B29: the shop's voice-notes switch. A block in the shop's runtime.json; no block means off. The deployer refuses it unless the server holds the speech key and places the Guards.
  const voicePageFor = (r: Req, id: string, problem = false): void => {
    const c = r.ctx();
    let keyInPlace = false;
    try { keyInPlace = Boolean(serverSetup.view().status?.keys.speech); } catch { keyInPlace = false; }
    page(r, problem ? 400 : 200, voicePage(c, { id, name: shops.settings(id)?.name ?? id, state: voiceOf(shops.runtime(id)), keyInPlace, problem }));
  };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/voice$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    voicePageFor(r, ref.id);
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/voice$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const runtime = ref ? shops.runtime(ref.id) : undefined;
    if (!ref || !runtime) return notFound(r);
    const applied = applyVoice(runtime, voiceFormOf(r.form));
    if (!applied.ok) return voicePageFor(r, ref.id, true);
    shops.writeRuntime(ref.id, applied.runtime);
    log(`voice notes of ${ref.id} turned ${applied.runtime.speech ? "on" : "off"} by ${r.account!.id}`);
    voicePageFor(r, ref.id);
  });
  // moving a shop to another Operator or builder (B38), with the owner's agreement from their own number
  // block S: what fleet was told about the finished move (lib/fleet-move.ts), in the Operator's words; nothing while the deployer has not looked yet
  const fleetNoteOf = (c: ReturnType<Req["ctx"]>, id: string): string | undefined => {
    const st = readFleetMoveStatus(config.serverDir, id);
    const mv = readFleetMove(config.serverDir, id);
    const w = panelLeave(c.w);
    return !st || !mv || st.codeHash !== mv.codeHash ? undefined : st.state === "told" ? w.fleetTold(mv.to) : st.state === "waiting" ? w.fleetWaiting : st.state === "refused" ? w.fleetRefused(st.message ?? "") : st.state === "no_id" ? w.fleetNoId(mv.to) : undefined;
  };
  const handoverPageFor = (r: Req, id: string, extra: Partial<HandoverView> = {}): void => {
    const state = handover.check(id);
    const c = r.ctx();
    const base = { id, name: shops.settings(id)?.name ?? id, history: shops.assignment(id)?.history ?? [], values: { to: "", reason: "" } };
    const view: HandoverView =
      state.state === "done" ? { ...base, stage: "done", to: state.assignment.current.accountName, ...(fleetNoteOf(c, id) ? { fleetNote: fleetNoteOf(c, id)! } : {}) }
      : state.state === "waiting" ? { ...base, stage: extra.code ? "asked" : "waiting", to: state.move.to.accountName }
      : state.state === "expired" ? { ...base, stage: "expired" } : { ...base, stage: "form" };
    page(r, extra.problem ? 400 : 200, handoverPage(c, { ...view, ...extra, history: shops.assignment(id)?.history ?? [] }));
  };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/handover$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    handoverPageFor(r, ref.id);
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/handover$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const w = r.ctx().w.handover;
    const values = { to: (r.form.to ?? "").slice(0, 40), reason: r.form.reason ?? "" };
    const result = handover.start(ref.id, r.account!, values);
    if (!result.ok) return handoverPageFor(r, ref.id, { problem: w.problems[result.problem], values });
    log(`move of ${ref.id} to ${result.move.to.accountId} asked by ${r.account!.id} (${result.move.reason})`);
    handoverPageFor(r, ref.id, { code: result.code, to: result.move.to.accountName });
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/handover\/cancel$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    handover.cancel(ref.id);
    redirect(r, `/shops/${ref.id}/handover`);
  });

  // block S, decision 17: the shops whose owner asked for another Operator more than 14 days ago and nothing happened: Geometer's admin (a builder account on this server) sees them
  on("GET", /^\/stranded$/u, "builder", (r) => page(r, 200, strandedPage(r.ctx(), leave.stranded().map((s) => ({ ...s, when: when(s.askedAt, r.ctx().lang) })))));

  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/stop$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const stop = shops.stopRequest(ref.id);
    page(r, 200, stopPage(r.ctx(), { id: ref.id, name: shops.settings(ref.id)?.name ?? ref.id, already: Boolean(stop), at: stop?.requestedAt }));
  });
  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/stop$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const request = shops.requestStop(ref.id, r.account!);
    log(`stop requested for ${ref.id} by ${r.account!.id} (${request.requestId})`);
    redirect(r, `/shops/${ref.id}/stop`);
  });

  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/edit$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const settings = ref && shops.settings(ref.id);
    if (!ref || !settings) return notFound(r);
    const template = templates().find((t) => t.id === shops.kind(ref.id)) ?? templates()[0];
    if (!template) return notFound(r);
    const id = randomBytes(12).toString("hex");
    const stamp = new Date(now()).toISOString();
    store.write(`drafts/${id}.json`, setupOf(template.setup)
      ? setupOf(template.setup)!.draftFromShop(id, r.account!.id, template.id, ref.id, settings, shops.runtime(ref.id), shops.meta(ref.id), stamp)
      : draftFromShop(id, r.account!.id, template.id, ref.id, settings, shops.runtime(ref.id), shops.meta(ref.id), stamp));
    // item 11i: the shop's saved character (or a fresh roll, for a shop that has none), so the Character step shows what the shop has
    const made = store.read<Draft>(`drafts/${id}.json`);
    if (made) store.write(`drafts/${id}.json`, { ...made, character: characterDraftFromSettings(rawSettings(shops, ref.id), ref.id) });
    redirect(r, `/setup/${id}/1`);
  });

  on("POST", /^\/shops\/([a-z0-9-]{1,40})\/report$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const settings = ref && shops.settings(ref.id);
    if (!ref || !settings) return notFound(r);
    const month = r.form.month ?? "";
    const data = readExport(shops.paths.exports(ref.id));
    if (!MONTH.test(month) || !data) return notFound(r);
    monthRange(month, settings.timezone);
    const certificate = goLive.docs.get(ref.id, "go-live/go-live-certificate.json");
    const reports = reportOf(shops.kind(ref.id));
    const reading = certificate !== undefined ? reports.readGoLive(certificate, settings) : undefined;
    const pins = shops.pins(ref.id); // a shop with no gateway has no test mode and no gateway pin: its report reads "live"
    goLive.docs.make(ref.id, `monthly/${month}`, (scratch) => reports.write({
      settings, data, month, language: settings.owner.language, out: scratch,
      source: pins?.gateway?.mode === "live" || !gatewayOf(settings.payment) ? "live" : "test-mode",...(signingKey ? { key: signingKey } : {}), preparedBy: shops.preparedBy(ref.id),
      // the Innovator badge is fleet's answer for the shop (fleet/<shop>.json, written by ops): the same file the owner's monthly message reads, so the builder's copy and the owner's agree
      innovator: shops.fleet(ref.id)?.innovator === true,
      ...(reading ? { goLive: reading.finding } : {}), now: now(),
      tenant: ref.id, // B28: the report is anchored to the head of the shop's record, under the shop's id (the tenant its daily fingerprint uses)
    }));
    redirect(r, `/shops/${ref.id}?notice=report`);
  });

  // generated papers, as they are: the report's own pages, which have their own small style
  const serveDoc = (r: Req, id: string, sub: string, file: string) => {
    const ref = shops.find(r.account!, id);
    if (!ref || !DOC_FILE.test(file) || !/^[A-Za-z0-9-]{1,20}(\/[A-Za-z0-9-]{1,20})?$/u.test(sub)) return notFound(r);
    const content = goLive.docs.get(ref.id, `${sub}/${file}`);
    if (content === undefined) return notFound(r);
    const type = file.endsWith(".html") ? "text/html; charset=utf-8" : file.endsWith(".json") ? "application/json; charset=utf-8" : "text/plain; charset=utf-8";
    body(r.res, 200, type, content, { "content-security-policy": "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'" });
  };
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/docs\/go-live\/([^/]+)$/u, "user", (r) => serveDoc(r, r.params[0], "go-live", r.params[1]));
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/docs\/monthly\/(\d{4}-\d{2})\/([^/]+)$/u, "user", (r) => serveDoc(r, r.params[0], `monthly/${r.params[1]}`, r.params[2]));

  // setup
  const loadDraft = (r: Req, id: string): Draft | undefined => {
    if (!/^[A-Za-z0-9_-]{12,40}$/u.test(id)) return undefined;
    const d = store.read<Draft>(`drafts/${id}.json`);
    return d && d.accountId === r.account!.id ? d : undefined;
  };
  const exampleOf = (t: Template): any => {
    const checked = (kindFor(t.id) ?? kindFor("bookings")!).validateSettings(JSON.parse(readFileSync(join(t.folder, t.settingsExample), "utf8")));
    if (!checked.ok) throw new Error(`The template ${t.id}'s example settings need fixing: ${checked.errors.join("; ")}`);
    return checked.settings;
  };
  /** Ids that are taken: shop folders, and the ids other unfinished drafts have reserved. */
  const reservedIds = (except?: string): Set<string> => {
    const taken = new Set(shops.ids());
    for (const f of store.list("drafts")) { const d = store.read<Draft>(`drafts/${f}`); if (d?.shopId && d.id !== except) taken.add(d.shopId); }
    return taken;
  };
  /** Keep the draft's id if nothing is there; if a shop folder or a file waiting in the inbox has since taken it, choose another BEFORE anything is written. */
  const unusedId = (d: Draft, names: SecretName[]): string => {
    const avoid = reservedIds(d.id);
    let id = d.shopId as string;
    for (let i = 0; i < 20 && (shops.exists(id) || inbox.taken(id, names)); i++) { avoid.add(id); id = shopIdFromName(d.form.name, avoid); }
    return id;
  };
  /** Steps cannot be skipped: a later step, or the save, goes back to the first one not filled in. */
  const firstOpen = (d: Draft, template: Template, n: number): string | undefined => (n > d.done + 1 ? `/setup/${d.id}/${Math.min(d.done + 1, template.steps.length)}` : undefined);

  // ---- item 11i: the character's pictures ----
  // The Character step's previews: one look in one mood ("face": the rolled face), drawn here as DiceBear draws it. Only the approved styles, palettes and moods, and a
  // plain seed: nothing else can be asked of the renderer. The same address always gives the same picture, so the browser keeps it for a week.
  on("GET", /^\/character\/preview\/([a-z]{3,10})\/(auto|[0-9a-f]{6})\/([a-z0-9-]{1,80})\/([a-z]{4,6})\.svg$/u, "user", (r) => {
    const [style, colour, seed, mood] = r.params;
    if (!(CHARACTER_STYLES as readonly string[]).includes(style) || (colour !== "auto" && !STYLE_INFO[style as CharacterStyle].palette.includes(colour)) || !SEED_RE.test(seed) || (mood !== "face" && !(FACES as readonly string[]).includes(mood))) return notFound(r);
    const svg = drawSvg({ style: style as CharacterStyle, seed, ...(colour !== "auto" ? { colour } : {}) }, mood === "face" ? undefined : mood as Face);
    body(r.res, 200, "image/svg+xml", svg, { "cache-control": "private, max-age=604800, immutable", "content-security-policy": "default-src 'none'; style-src 'unsafe-inline'" });
  });
  // A shop's saved pictures (shops/<shop>/character), for the shop page's row of moods and the "All well" PNG the Operator puts on the WhatsApp profile by hand.
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/character\/([a-z]{4,6})\.(svg|png|webp)$/u, "user", (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    const face = r.params[1] as Face;
    if (!ref || !(FACES as readonly string[]).includes(face)) return notFound(r);
    const pic = characterReader(characterDirOf(config.serverDir, ref.id))()?.picture(face, r.params[2] as PictureFormat);
    if (!pic) return notFound(r);
    const download = new URL(r.req.url ?? "/", "http://x").searchParams.get("download") === "1";
    body(r.res, 200, PICTURE_TYPES[r.params[2] as PictureFormat], pic.bytes, { "cache-control": "private, max-age=86400", "content-security-policy": "default-src 'none'; style-src 'unsafe-inline'", ...(download ? { "content-disposition": `attachment; filename="${ref.id}-whatsapp-photo.${r.params[2]}"` } : {}) });
  });

  // Classic 5-step onboarding wizard (Steps 1-2: Welcome & Signed Terms) + live activation & First Real Test Check (Step 5).
  // Terms acceptance is checked before creating or saving a shop, and whenever terms_sha256 changes; it NEVER blocks emergency stops, refunds, cancellations, or exports.
  const needsTerms = (account: Account): boolean => !termsAcceptances.hasAccepted(account.id);

  async function activationFor(shopId: string, refreshUrl: string): Promise<{ activation: ActivationView; firstCheck: FirstCheckView }> {
    const settings = shops.settings(shopId);
    const read = shops.status(shopId);
    const status = read.ok ? read.status : undefined;
    const { probe } = await shops.probeRuntime(shopId);
    const live = liveOf(shopId, probe);
    const meta = shops.meta(shopId);
    const certFiles = goLive.documents(shopId, "go-live");
    const htmlCert = certFiles.find((f) => f.endsWith(".html"));
    const jsonCertRaw = goLive.docs.get(shopId, "go-live/go-live-certificate.json");
    let certificateCode: string | undefined;
    let certificateDigest: string | undefined;
    let certificateSigned = false;
    if (jsonCertRaw) {
      try {
        const parsed = JSON.parse(jsonCertRaw) as { code?: unknown; digest?: unknown; signature?: unknown };
        if (typeof parsed.code === "string") certificateCode = parsed.code;
        if (typeof parsed.digest === "string") certificateDigest = parsed.digest;
        certificateSigned = Boolean(parsed.signature && typeof parsed.signature === "object");
      } catch { /* unreadable cert envelope */ }
    }
    const storedChecks = goLive.stored(shopId);
    const ch = channels.view(shopId);
    const pagesSt = readPagesStatus(config.serverDir, shopId);
    const shopUrl = pagesSt?.pageUrl ?? ch?.bookingUrl ?? (config.publicUrl ? `${config.publicUrl}/s/${shopId}/` : `/shops/${shopId}`);
    const qrUrl = `/shops/${shopId}#channels`;
    const firstCheckUrl = `/shops/${shopId}/first-check`;
    const hasCert = Boolean(meta.readyAt) && (certFiles.length > 0 || !kindFor(shops.kind(shopId))?.papers);
    const state = plainLiveState(live, { hasCert, ...(status?.deploy?.state ? { deployState: status.deploy.state } : {}) });

    let nextCheck = "Waiting for deployer to confirm active status.";
    if (live.code === "stopped") nextCheck = "Shop is stopped. Ask the server to start it again when ready.";
    else if (live.code === "stopping") nextCheck = "Stop requested — waiting for the server to confirm the shop is stopped.";
    else if (!read.ok) nextCheck = read.reason === "unreadable"
      ? "Deployer status file could not be read — check server status."
      : "Waiting for deployer to write status/<shop>.json after applying container and Guard limits.";
    else if (status?.deploy?.state === "in-progress" || status?.deploy?.state === "never") nextCheck = "Deployer is applying container configuration and Guard limits.";
    else if (status?.deploy?.state === "failed") nextCheck = "Last deploy reported a failure — inspect server status or run checks again.";
    else if (!status?.limits || status.limits.of === 0 || status.limits.proven < status.limits.of) nextCheck = `Deployer is verifying Guard limits (${status?.limits?.proven ?? 0} of ${status?.limits?.of ?? 0} verified).`;
    else if (live.why.includes("status-old")) nextCheck = `Waiting for a fresh deployer status pass (last status is older than ${config.staleMinutes} minutes).`;
    else if (live.why.includes("refunds-need-builder")) nextCheck = "A refund needs a builder's attention — open the shop inbox.";
    else if (probe && !probe.reachable) nextCheck = "Waiting for the shop container to finish starting (/readyz not reachable yet).";
    else if (probe && probe.ready === false) nextCheck = "Shop container started — waiting for /readyz readiness check to pass.";
    else if (!hasCert) nextCheck = "Click \"Ready to go live\" after all checks pass to issue the go-live certificate.";

    const activation: ActivationView = {
      state,
      ...(live.code === "stopping" ? { stopping: true } : {}),
      shopId,
      shopName: settings?.name ?? shopId,
      shopUrl,
      qrUrl,
      firstCheckUrl,
      refreshUrl,
      limitsProven: status?.limits?.proven ?? 0,
      limitsTotal: status?.limits?.of ?? 0,
      ...(storedChecks?.hand ? { handHeld: storedChecks.hand.held, handTotal: storedChecks.hand.total } : {}),
      ...(htmlCert ? { certificateUrl: `/shops/${shopId}/docs/go-live/${htmlCert}` } : {}),
      ...(certificateCode ? { certificateCode } : {}),
      nextCheck,
      ...(status?.updatedAt ? { checkedAt: status.updatedAt } : {}),
    };
    const runtimeStatus: FirstCheckView["runtimeStatus"] =
      !probe ? "not-configured" : !probe.reachable ? "unreachable" : probe.ready === true ? "ready" : "not-ready";
    const firstCheck: FirstCheckView = {
      activation,
      ...(ch?.qrSvg ? { qrSvg: ch.qrSvg } : {}),
      runtimeStatus,
      deployState: status?.deploy?.state ?? (read.ok ? "unknown" : "pending"),
      ...(status?.deploy?.at ? { deployAt: status.deploy.at } : {}),
      ...(certificateDigest ? { certificateDigest } : {}),
      certificateSigned,
    };
    return { activation, firstCheck };
  }

  on("GET", /^\/setup\/welcome$/u, "user", (r) => {
    const latest = termsAcceptances.latestFor(r.account!.id);
    const termsUpdated = Boolean(latest && !termsAcceptances.hasAccepted(r.account!.id));
    const next = safeNext(query(r).get("next") ?? "/setup");
    page(r, 200, welcomePage(r.ctx(), { next, termsUpdated }));
  });
  on("GET", /^\/terms$/u, "user", (r) => {
    const latest = termsAcceptances.latestFor(r.account!.id);
    const updatedNotice = Boolean(latest && !termsAcceptances.hasAccepted(r.account!.id));
    const next = safeNext(query(r).get("next") ?? "/setup");
    page(r, 200, softwareTermsPage(r.ctx(), { doc: termsAcceptances.document, acceptedName: r.account!.name, ...(latest ? { latest } : {}), updatedNotice, next }));
  });
  on("GET", /^\/terms\/download$/u, "user", (r) => {
    body(r.res, 200, "text/plain; charset=utf-8", termsAcceptances.downloadText(), {
      "content-disposition": `attachment; filename="${termsAcceptances.document.filename}"`,
    });
  });
  on("POST", /^\/terms\/accept$/u, "user", (r) => {
    const acceptedBy = (r.form.acceptedBy ?? "").replace(/\s+/gu, " ").trim();
    const agreed = r.form.agree === "yes";
    const next = safeNext(r.form.next ?? "/setup");
    const tc = termsStepCopy(r.lang);
    const problems: string[] = [];
    if (acceptedBy === "" || acceptedBy.length > 120) problems.push(tc.problems.nameRequired);
    if (!agreed) problems.push(tc.problems.agreeRequired);
    if (problems.length > 0) {
      const latest = termsAcceptances.latestFor(r.account!.id);
      return page(r, 400, softwareTermsPage(r.ctx(), { doc: termsAcceptances.document, acceptedName: acceptedBy || r.account!.name, ...(latest ? { latest } : {}), problems, next }));
    }
    const rec = termsAcceptances.record({ accountId: r.account!.id, handle: r.account!.handle, role: r.account!.role, acceptedBy });
    log(`terms ${rec.terms_version} (${rec.terms_sha256.slice(0, 12)}) accepted by ${r.account!.id}`);
    redirect(r, next);
  });
  on("GET", /^\/shops\/([a-z0-9-]{1,40})\/first-check$/u, "user", async (r) => {
    const ref = shops.find(r.account!, r.params[0]);
    if (!ref) return notFound(r);
    const { firstCheck } = await activationFor(ref.id, `/shops/${ref.id}/first-check`);
    page(r, 200, firstCheckPage(r.ctx(), firstCheck));
  });

  on("GET", /^\/setup$/u, "user", (r) => {
    if (needsTerms(r.account!)) return redirect(r, "/setup/welcome");
    page(r, 200, setupStartPage(r.ctx(), offeredPresets()));
  });
  on("GET", /^\/setup\/other$/u, "user", (r) => {
    if (needsTerms(r.account!)) return redirect(r, "/setup/welcome?next=%2Fsetup%2Fother");
    page(r, 200, setupOtherPage(r.ctx(), offerable(), { trade: "", problems: [] }));
  });
  // A new shop starts from a trade button (`preset`: the form is prefilled with that trade's examples), or from "Something else" (`trade`: the Operator's own words, and `template`: the kind
  // of work; the form starts empty). A bare `template` (a builder's own start, the old form) starts as it always did, with no trade.
  on("POST", /^\/setup$/u, "user", async (r) => {
    if (needsTerms(r.account!)) return redirect(r, "/terms?next=%2Fsetup");
    const c = r.ctx();
    const preset = r.form.preset !== undefined ? offeredPresets().find((p) => p.id === r.form.preset) : undefined;
    if (r.form.preset !== undefined && !preset) return notFound(r);
    const typedGiven = r.form.trade !== undefined;
    const typed = typedGiven ? cleanTrade(r.form.trade) : undefined;
    const template = templates().find((t) => t.id === (preset ? preset.template : r.form.template) && (t.setup === "bookings" || setupOf(t.setup)));
    if (typedGiven && (typed === undefined || (!template && (r.form.template ?? "") === ""))) {
      // the box is empty, or Enter was pressed before a kind of work was picked: ask again, keeping what was written
      return page(r, 400, setupOtherPage(c, offerable(), { trade: typed ?? "", problems: [typed === undefined ? presetWords(c.w).typedEmpty : presetWords(c.w).kindQuestion] }));
    }
    if (!template) return notFound(r);
    const id = randomBytes(12).toString("hex");
    const draft = (setupOf(template.setup)?.newDraft ?? newDraft)(id, r.account!.id, template, exampleOf(template), new Date(now()).toISOString());
    if (preset) applyPreset(draft, preset, c.lang);
    else if (typed !== undefined) draft.trade = { typed };
    store.write(`drafts/${id}.json`, draft);
    redirect(r, `/setup/${id}/1`);
  });

  const stepView = (r: Req, d: Draft, template: Template, n: number, problems: string[]) => {
    const c = r.ctx();
    const meta = d.shopId ? shops.meta(d.shopId) : undefined;
    const own = setupOf(template.setup);
    return { draft: d, template, steps: template.steps, now: n - 1, problems, limits: limitList(c, d), ...(own ? { ownLines: own.limitLines(d, exampleOf(template), c.lang) } : {}), receipts: (meta?.receipts ?? {}) as Partial<Record<string, string>>,
      shareAddress: config.calendarShareAddress ?? meta?.calendar?.shareAddress, whatsappWebhookUrl: d.shopId ? webhookUrlFor(config, d.shopId, "whatsapp") : undefined, webhookUrl: d.shopId && providerById(paymentModuleOf(d))?.gateway ? webhookUrlFor(config, d.shopId, paymentModuleOf(d)) : undefined };
  };

  async function checksView(r: Req, d: Draft, template: Template, problems: string[]): Promise<ChecksView> {
    const settings = d.shopId && shops.exists(d.shopId) ? shops.settings(d.shopId) : undefined;
    const read = d.shopId ? shops.status(d.shopId) : ({ ok: false, reason: "missing" } as const);
    const status = read.ok ? read.status : undefined;
    const unmet = d.shopId && settings ? goLive.unmet(d.shopId, settings) : (["hand-check"] as ChecksView["unmet"]);
    const own = setupOf(template.setup);
    const c = r.ctx();
    const ownDraftSettings = own ? (settings ?? (() => { const b = own.build(d, exampleOf(template)); return b.ok ? b.settings : undefined; })()) : undefined;
    const meta = d.shopId ? shops.meta(d.shopId) : undefined;
    const files = d.shopId ? goLive.documents(d.shopId, "go-live").filter((f) => f.endsWith(".html")) : [];
    const ready = Boolean(meta?.readyAt) && unmet.length === 0;
    const checksStep = template.steps.indexOf("checks") + 1;
    const activation = ready && d.shopId && shops.exists(d.shopId)
      ? (await activationFor(d.shopId, `/setup/${d.id}/${checksStep}`)).activation
      : undefined;
    return {
      draft: d, steps: template.steps, now: template.steps.indexOf("checks"), saved: d.saved && Boolean(settings), problems, checks: d.shopId ? goLive.stored(d.shopId) : undefined,
      ...(d.shopId && settings ? { waTemplates: waTemplates.view(d.shopId) } : {}),
      settingsOk: Boolean(settings), deployApplied: status?.deploy?.state === "applied" ? { at: status.deploy.at } : undefined, limits: status?.limits,
      guardConfigured: Boolean(config.guardUrl), unmet, ready,
      ...(activation ? { activation } : {}),
      ...(own
        ? { own: { lines: own.limitLines(d, exampleOf(template), c.lang, settings), messages: own.messages(c, ownDraftSettings ?? exampleOf(template), prices.rates["plan.business.allowance"]?.count ?? null) } }
        : { cost: costFor(d.shopId ?? "", settings ?? exampleOf(template)) }), certificate: d.shopId && files[0] ? `/shops/${d.shopId}/docs/go-live/${files[0]}` : undefined, shopId: d.shopId && shops.exists(d.shopId) ? d.shopId : undefined,
    };
  }

  on("GET", /^\/setup\/([A-Za-z0-9_-]{12,40})\/(\d)$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    const n = Number(r.params[1]);
    if (!d || !template || n < 1 || n > template.steps.length) return notFound(r);
    const back = firstOpen(d, template, n);
    if (back) return redirect(r, back);
    const step = template.steps[n - 1];
    // item 11i: the Character step's first look rolls this shop's first row of faces, kept in the draft so a reload shows the same row
    if (step === "character" && !d.character) { d.character = newCharacterDraft(d.shopId ?? "shop", d.suggestCharacter); store.write(`drafts/${d.id}.json`, d); }
    page(r, 200, step === "checks" ? setupChecksPage(r.ctx(), await checksView(r, d, template, [])) : setupStepPage(r.ctx(), stepView(r, d, template, n, []), step));
  });

  on("POST", /^\/setup\/([A-Za-z0-9_-]{12,40})\/import$/u, "user", (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    const kind = template.setup === "orders" ? "orders" : template.setup === "fees" ? "fees" : template.setup === "bookings" ? "bookings" : undefined;
    if (!kind) return notFound(r);
    const outcome = applyQuickImportToDraft(d, r.form.importText ?? "", kind);
    d.quickImportNotice = { imported: outcome.imported, skipped: outcome.skipped, warnings: outcome.warnings };
    store.write(`drafts/${d.id}.json`, d);
    redirect(r, `/setup/${d.id}/1`);
  });

  on("POST", /^\/setup\/([A-Za-z0-9_-]{12,40})\/(\d)$/u, "user", (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    const n = Number(r.params[1]);
    if (!d || !template || n < 1 || n >= template.steps.length) return notFound(r);
    const back = firstOpen(d, template, n);
    if (back) return redirect(r, back);
    const step = template.steps[n - 1];
    const w = r.ctx().w;
    let problems: string[];
    const own = setupOf(template.setup);
    if (step === "business") {
      problems = (own?.applyBusiness ?? applyBusiness)(d, r.form, w).problems;
      if (problems.length === 0 && !d.shopId) d.shopId = shopIdFromName(d.form.name, reservedIds(d.id));
    } else if (step === "deposit") problems = (own?.applyRules ?? applyDeposit)(d, r.form, w).problems;
    else if (step === "languages") problems = applyLanguages(d, r.form, w).problems;
    else if (step === "character") {
      // item 11i: a style, a face, a colour or Roll comes back to this step with the choice made (and the name typed kept); only Next moves on
      const pressed = applyCharacter(d, r.form, w);
      if (pressed.stay) {
        store.write(`drafts/${d.id}.json`, d);
        if (pressed.problems.length > 0) return page(r, 400, setupStepPage(r.ctx(), stepView(r, d, template, n, pressed.problems), "character"));
        return redirect(r, `/setup/${d.id}/${n}#${r.form.act === "roll" || r.form.pickFace ? "faces" : "main"}`);
      }
      problems = pressed.problems;
    } else {
      if (!d.editing) d.shopId = unusedId(d, SECRET_NAMES as unknown as SecretName[]);
      const meta = shops.meta(d.shopId as string);
      const result = applyAccounts(d, r.form, template, meta, Boolean(config.calendarShareAddress), w, r.ctx().lang);
      problems = result.problems;
      if (problems.length === 0) {
        // Everything checked first, then written: a form with one bad box writes nothing to the inbox.
        try { for (const s of result.secrets) inbox.put(d.shopId as string, s.name, s.text); } catch (e) {
          if (!(e instanceof InboxTaken)) throw e;
          problems = [w.setup.fallback("A file for this shop is already waiting in the server's inbox, so nothing was written. Start the setup again.")];
        }
        const after = shops.meta(d.shopId as string);
        // A shop with no gateway has no gateway key to remember (and one it had before is dropped from its notes: the secrets inbox is write-only and is not touched).
        const { gateway: _kept, ...withoutGateway } = after;
        const chosen = providerById(paymentModuleOf(d));
        if (problems.length === 0) shops.saveMeta(d.shopId as string, { ...(!chosen?.gateway || !template.accounts.includes("payment") ? withoutGateway : { ...after, gateway: { provider: chosen.id, mode: d.gateway.mode as "live" | "test", keyId: d.gateway.keyId } }), whatsapp: { businessNumber: d.whatsapp.businessNumber },
          calendar: { shareAddress: result.clientEmail ?? after.calendar?.shareAddress }, ...(d.expectedBookings ? { expectedBookings: Number(d.expectedBookings) } : {}) });
      }
    }
    if (problems.length === 0) { d.saved = false; d.done = Math.max(d.done, n); }
    store.write(`drafts/${d.id}.json`, d);
    if (problems.length > 0) return page(r, 400, setupStepPage(r.ctx(), stepView(r, d, template, n, problems), step as "business"));
    redirect(r, `/setup/${d.id}/${n + 1}`);
  });

  /** Shared shop-save pipeline used by both the classic 6-step setup and the 3-screen Quick Setup. */
  async function saveDraftShop(r: Req, d: Draft, template: Template): Promise<{ ok: true } | { ok: false; status: 400 | 409; problems: string[] }> {
    const example = exampleOf(template);
    const own = setupOf(template.setup);
    // item 7 (17 Nov): a shop being changed starts from the settings it has saved, so what the form does not show is kept (keep.ts)
    const before = d.editing ? rawSettings(shops, d.shopId as string) : undefined;
    const built = own ? own.build(d, example, before) : buildSettings(d, example, before);
    // What is written is what a builder would write: Fees' settings are checked into another shape (a student's "batch" becomes "batchId"), so its form keeps the shape it was checked from.
    // item 11i: the assistant block the shop had is kept as it was, with this step's character when the step was finished (character.ts withCharacter)
    const written = (b: typeof built): unknown => (b.ok ? withCharacter((b as { raw?: unknown }).raw ?? b.settings, d.character, before, d.shopId as string) : undefined);
    const w = r.ctx().w;
    const gateway = providerById(paymentModuleOf(d))?.gateway !== undefined; // B71: a payments service is named only for a shop that chose a gateway
    // item 11b: an edit keeps any hand-written WhatsApp provider (Gupshup and its app id) in runtime.json
    const serverModel = readServerModel(config.serverDir) ?? config.serverModel;
    const runtime = keepSpeech(keepWhatsAppProvider(own ? own.runtime(d.whatsapp.numberId, serverModel, gateway) : runtimeFor(d.calendar.use === "google" ? d.calendar.id : "", d.whatsapp.numberId, serverModel, gateway), d.editing ? shops.runtime(d.shopId as string) : undefined, d.whatsapp), d.editing ? shops.runtime(d.shopId as string) : undefined); // B29: an edit keeps the voice switch as it was
    // editing a shop that exists keeps the pin it has: only `geometer update` moves a shop to another version, after the hand check on its own settings
    const kept = d.editing ? shops.lock(d.shopId as string) : undefined;
    const lock = kept ?? `${template.id}@${own ? template.version : pathwayVersion()}`;
    const problems = built.ok ? shops.checkFolder(written(built), runtime, lock, kept !== undefined, { pathway: template.id, version: template.version }).map(w.setup.fallback) : built.errors.map(w.setup.fallback);
    if (!built.ok || problems.length > 0) return { ok: false, status: 400, problems };
    try { shops.writeFolder(d.shopId as string, { settings: written(built), runtime, lock }, d.editing ? undefined : { account: r.account!, template: template.id }, r.account!); } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "EEXIST") throw e;
      // Another shop took this name after step 1. Nothing of it was touched.
      return { ok: false, status: 409, problems: [w.setup.fallback("A shop with this name already exists on the server, so this one was not saved. Start the setup again with another name.")] };
    }
    // what the shop does (a trade button's id, or the Operator's own words) is kept in the meta, once, when the shop is first saved; an edit keeps what is there
    shops.saveMeta(d.shopId as string, { ...shops.meta(d.shopId as string), ...(d.expectedBookings ? { expectedBookings: Number(d.expectedBookings) } : {}), ...(d.trade ? { trade: d.trade } : {}) });
    // Auto-claim Operator shop notification (strictly PII-free per ADR-0055) when a Fleet-linked Operator creates a new shop
    if (!d.editing && r.account!.fleetPartner) {
      try {
        const claim = buildOperatorClaimPayload({
          shopId: d.shopId as string,
          operatorPartnerId: r.account!.fleetPartner,
          template: template.id,
          isGateway: gateway,
          hasWhatsApp: !d.whatsapp.none && d.whatsapp.numberId !== "",
          claimedAt: new Date(now()).toISOString(),
        });
        writeOperatorClaim(config.serverDir, claim);
      } catch (e) {
        log(`shop ${d.shopId}: operator claim skipped (${(e as Error).message})`);
      }
    }
    // item 11i: every mood drawn once into the shop's own data (shops/<shop>/character), only when the look changed; the deployer draws it on its next pass if this fails
    try { const drawn = await ensureShopCharacter(config.serverDir, d.shopId as string, written(built)); if (drawn?.drawn) log(`shop ${d.shopId}: its character's pictures drawn (${drawn.version})`); }
    catch (e) { log(`shop ${d.shopId}: its character's pictures could not be drawn now (${(e as Error).message}); the deployer draws them`); }
    // 25 Nov 2026: the shop's WhatsApp templates go to its own account, in the background (a new shop's Guard is not running yet: the checks run tries again)
    waTemplates.submit(d.shopId as string);
    d.saved = true; d.editing = true;
    d.lostDetails = (built as { lost?: string[] }).lost ?? []; // students whose old details could not be carried over: the checks page says so
    store.write(`drafts/${d.id}.json`, d);
    log(`shop ${d.shopId} saved by ${r.account!.id}`);
    return { ok: true };
  }

  // ---- 3-Screen Quick Setup Mode (Step 1: Job & basics, Step 2: WhatsApp & ping, Step 3: Test & go live) ----
  const quickPreviewJson = (d: Draft, template: Template): string | undefined => {
    const own = setupOf(template.setup);
    const saved = d.shopId && shops.exists(d.shopId) ? rawSettings(shops, d.shopId) : undefined;
    if (saved) return sanitizePreviewJson(saved);
    const built = own ? own.build(d, exampleOf(template)) : buildSettings(d, exampleOf(template));
    return built.ok ? sanitizePreviewJson((built as { raw?: unknown }).raw ?? built.settings) : undefined;
  };

  async function quickStep3ViewOf(r: Req, d: Draft, template: Template, problems: string[]): Promise<QuickStep3View> {
    const c = r.ctx();
    const qp = quickPresetForDraft(d);
    const settings = d.shopId && shops.exists(d.shopId) ? shops.settings(d.shopId) : undefined;
    const read = d.shopId ? shops.status(d.shopId) : ({ ok: false, reason: "missing" } as const);
    const status = read.ok ? read.status : undefined;
    const unmet = d.shopId && settings ? goLive.unmet(d.shopId, settings) : (["hand-check"] as Unmet[]);
    const meta = d.shopId ? shops.meta(d.shopId) : undefined;
    const files = d.shopId ? goLive.documents(d.shopId, "go-live").filter((f) => f.endsWith(".html")) : [];
    const ready = Boolean(meta?.readyAt) && unmet.length === 0;
    const activation = ready && d.shopId && shops.exists(d.shopId)
      ? (await activationFor(d.shopId, `/setup/quick/${d.id}/3`)).activation
      : undefined;
    const storedChecks = d.shopId ? goLive.stored(d.shopId) : undefined;
    const own = setupOf(template.setup);
    const lines = own ? own.limitLines(d, exampleOf(template), c.lang, settings) : Object.values(limitList(c, d));
    const rawJson = quickPreviewJson(d, template);
    return {
      preset: qp,
      draft: d,
      ruleChecks: qp.ruleChecks(d),
      limitLines: lines,
      paymentSummary: paymentSummaryLine(d),
      whatsappStatus: whatsappStatusOf(d, (meta?.receipts ?? {}) as Partial<Record<string, string>>, storedChecks),
      saved: d.saved && Boolean(settings),
      problems,
      ...(storedChecks ? { checks: storedChecks } : {}),
      ...(d.shopId && settings ? { waTemplates: waTemplates.view(d.shopId) } : {}),
      ...(status?.deploy?.state === "applied" ? { deployApplied: { at: status.deploy.at } } : {}),
      ...(status?.limits ? { limits: status.limits } : {}),
      guardConfigured: Boolean(config.guardUrl),
      unmet,
      ready,
      ...(d.shopId && files[0] ? { certificate: `/shops/${d.shopId}/docs/go-live/${files[0]}` } : {}),
      ...(d.shopId && shops.exists(d.shopId) ? { shopId: d.shopId } : {}),
      ...(activation ? { activation } : {}),
      ...(rawJson ? { rawSettingsJson: rawJson } : {}),
    };
  }

  const handleQuickStep1Post = (r: Req, existing?: Draft) => {
    if (needsTerms(r.account!)) return redirect(r, "/terms?next=%2Fsetup%2Fquick");
    const c = r.ctx();
    const qp = existing ? quickPresetForDraft(existing) : (quickPresetById(r.form.quickPreset) ?? defaultQuickPreset());
    const template = templates().find((t) => t.id === qp.template && (t.setup === "bookings" || setupOf(t.setup)));
    if (!template) return notFound(r);
    const id = existing ? existing.id : randomBytes(12).toString("hex");
    const d = existing ?? newQuickDraft({ id, accountId: r.account!.id, quickPreset: qp, template, example: exampleOf(template), panelPresets: offeredPresets(), lang: c.lang, now: new Date(now()).toISOString() });
    const provisionalId = d.shopId ?? (r.form.name?.trim() ? shopIdFromName(r.form.name.trim(), reservedIds(d.id)) : undefined);
    const meta = provisionalId ? shops.meta(provisionalId) : { schema: 1 as const, receipts: {} };
    const result = applyQuickStep1(d, qp, r.form, meta, c.w, c.lang);
    let problems = result.problems;
    if (problems.length === 0) {
      if (!d.shopId) d.shopId = shopIdFromName(d.form.name, reservedIds(d.id));
      if (!d.editing) d.shopId = unusedId(d, SECRET_NAMES as unknown as SecretName[]);
      try { for (const s of result.secrets) inbox.put(d.shopId, s.name, s.text); } catch (e) {
        if (!(e instanceof InboxTaken)) throw e;
        problems = [c.w.setup.fallback("A file for this shop is already waiting in the server's inbox, so nothing was written. Start the setup again.")];
      }
      if (problems.length === 0) {
        const after = shops.meta(d.shopId);
        const { gateway: _drop, ...withoutGateway } = after;
        const chosen = providerById(paymentModuleOf(d));
        shops.saveMeta(d.shopId, {
          ...(!chosen?.gateway ? withoutGateway : { ...after, gateway: { provider: chosen.id, mode: d.gateway.mode as "live" | "test", keyId: d.gateway.keyId } }),
          ...(d.expectedBookings ? { expectedBookings: Number(d.expectedBookings) } : {}),
        });
      }
    }
    if (problems.length > 0) {
      const receipts = (d.shopId ? shops.meta(d.shopId).receipts : meta.receipts) as Partial<Record<string, string>>;
      const rawJson = quickPreviewJson(d, template);
      return page(r, 400, quickStep1Page(c, { preset: qp, draft: d, ...(existing ? { draftId: d.id } : {}), problems, receipts, ...(rawJson ? { rawSettingsJson: rawJson } : {}) }));
    }
    d.saved = false;
    d.done = Math.max(d.done, template.steps.length - 1);
    store.write(`drafts/${d.id}.json`, d);
    redirect(r, `/setup/quick/${d.id}/2`);
  };

  on("GET", /^\/setup\/quick$/u, "user", (r) => {
    if (needsTerms(r.account!)) return redirect(r, "/setup/welcome?next=%2Fsetup%2Fquick");
    const c = r.ctx();
    const qp = quickPresetById(query(r).get("preset") ?? undefined) ?? defaultQuickPreset();
    const template = templates().find((t) => t.id === qp.template && (t.setup === "bookings" || setupOf(t.setup)));
    if (!template) return notFound(r);
    const preview = newQuickDraft({ id: "preview", accountId: r.account!.id, quickPreset: qp, template, example: exampleOf(template), panelPresets: offeredPresets(), lang: c.lang, now: new Date(now()).toISOString() });
    page(r, 200, quickStep1Page(c, { preset: qp, draft: preview, problems: [], receipts: {} }));
  });
  on("POST", /^\/setup\/quick$/u, "user", (r) => handleQuickStep1Post(r));
  on("GET", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/1$/u, "user", (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    const qp = quickPresetForDraft(d);
    const receipts = (d.shopId ? shops.meta(d.shopId).receipts : {}) as Partial<Record<string, string>>;
    const rawJson = quickPreviewJson(d, template);
    page(r, 200, quickStep1Page(r.ctx(), { preset: qp, draft: d, draftId: d.id, problems: [], receipts, ...(rawJson ? { rawSettingsJson: rawJson } : {}) }));
  });
  on("POST", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/1$/u, "user", (r) => {
    const d = loadDraft(r, r.params[0]);
    if (!d) return notFound(r);
    handleQuickStep1Post(r, d);
  });

  on("GET", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/2$/u, "user", (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    const qp = quickPresetForDraft(d);
    const receipts = (d.shopId ? shops.meta(d.shopId).receipts : {}) as Partial<Record<string, string>>;
    const storedChecks = d.shopId ? goLive.stored(d.shopId) : undefined;
    const pingDone = query(r).get("ping") === "1";
    page(r, 200, quickStep2Page(r.ctx(), {
      preset: qp,
      draft: d,
      problems: [],
      status: whatsappStatusOf(d, receipts, storedChecks),
      gupshupWebhookUrl: quickWebhookUrl(config, d.shopId, "gupshup-selfserve"),
      metaWebhookUrl: quickWebhookUrl(config, d.shopId, "meta"),
      receipts,
      ...(pingDone ? { pingNotice: "Test ping completed. Check the status badge below." } : {}),
    }));
  });
  on("POST", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/2$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    const c = r.ctx();
    const qp = quickPresetForDraft(d);
    if (!d.shopId) d.shopId = shopIdFromName(d.form.name || qp.id, reservedIds(d.id));
    if (!d.editing) d.shopId = unusedId(d, SECRET_NAMES as unknown as SecretName[]);
    const meta = shops.meta(d.shopId);
    const result = applyQuickStep2(d, r.form, meta, c.w, c.lang);
    let problems = result.problems;
    if (problems.length === 0) {
      try { for (const s of result.secrets) inbox.put(d.shopId, s.name, s.text); } catch (e) {
        if (!(e instanceof InboxTaken)) throw e;
        problems = [c.w.setup.fallback("A file for this shop is already waiting in the server's inbox, so nothing was written. Start the setup again.")];
      }
      if (problems.length === 0) {
        const after = shops.meta(d.shopId);
        shops.saveMeta(d.shopId, { ...after, whatsapp: { businessNumber: d.whatsapp.businessNumber } });
      }
    }
    if (problems.length > 0) {
      const receipts = shops.meta(d.shopId).receipts as Partial<Record<string, string>>;
      return page(r, 400, quickStep2Page(c, {
        preset: qp,
        draft: d,
        problems,
        status: whatsappStatusOf(d, receipts, goLive.stored(d.shopId)),
        gupshupWebhookUrl: quickWebhookUrl(config, d.shopId, "gupshup-selfserve"),
        metaWebhookUrl: quickWebhookUrl(config, d.shopId, "meta"),
        receipts,
      }));
    }
    d.saved = false;
    d.done = Math.max(d.done, template.steps.length - 1);
    store.write(`drafts/${d.id}.json`, d);
    if (r.form.act === "ping") {
      if (!needsTerms(r.account!)) {
        const saved = await saveDraftShop(r, d, template);
        if (saved.ok && d.shopId && shops.exists(d.shopId)) {
          await goLive.run(d.shopId);
          waTemplates.submit(d.shopId);
        }
      }
      return redirect(r, `/setup/quick/${d.id}/2?ping=1`);
    }
    redirect(r, `/setup/quick/${d.id}/3`);
  });

  on("GET", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/3$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    page(r, 200, quickStep3Page(r.ctx(), await quickStep3ViewOf(r, d, template, [])));
  });
  on("POST", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/save$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template || !d.shopId) return notFound(r);
    if (needsTerms(r.account!)) return redirect(r, `/terms?next=${encodeURIComponent(`/setup/quick/${d.id}/3`)}`);
    const saved = await saveDraftShop(r, d, template);
    if (!saved.ok) return page(r, saved.status, quickStep3Page(r.ctx(), { ...(await quickStep3ViewOf(r, d, template, saved.problems)), saved: false }));
    redirect(r, `/setup/quick/${d.id}/3`);
  });
  on("POST", /^\/setup\/quick\/([A-Za-z0-9_-]{12,40})\/(test|golive)$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template || !d.shopId) return notFound(r);
    if (!shops.exists(d.shopId)) return redirect(r, `/setup/quick/${d.id}/3`);
    if (r.params[1] === "test") {
      await goLive.run(d.shopId);
      waTemplates.submit(d.shopId);
      return redirect(r, `/setup/quick/${d.id}/3`);
    }
    const owner = shops.servedBy(d.shopId);
    const result = goLive.ready(d.shopId, owner ? preparedByOf(owner) : r.account!.name);
    if (!result.ok) return page(r, 409, quickStep3Page(r.ctx(), await quickStep3ViewOf(r, d, template, [])));
    redirect(r, `/setup/quick/${d.id}/3`);
  });

  on("POST", /^\/setup\/([A-Za-z0-9_-]{12,40})\/save$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    if (needsTerms(r.account!)) return redirect(r, `/terms?next=${encodeURIComponent(`/setup/${d.id}/${template.steps.indexOf("checks") + 1}`)}`);
    const back = firstOpen(d, template, template.steps.length);
    if (back) return redirect(r, back);
    if (!d.shopId) return notFound(r);
    const saved = await saveDraftShop(r, d, template);
    if (!saved.ok) return page(r, saved.status, setupChecksPage(r.ctx(), { ...(await checksView(r, d, template, saved.problems)), saved: false }));
    redirect(r, `/setup/${d.id}/${template.steps.indexOf("checks") + 1}`);
  });

  on("POST", /^\/setup\/([A-Za-z0-9_-]{12,40})\/(check|ready|expected)$/u, "user", async (r) => {
    const d = loadDraft(r, r.params[0]);
    const template = d && templates().find((t) => t.id === d.template);
    if (!d || !template) return notFound(r);
    const back = firstOpen(d, template, template.steps.length);
    if (back) return redirect(r, back);
    if (!d.shopId) return notFound(r);
    if (!shops.exists(d.shopId)) return redirect(r, `/setup/${d.id}/${template.steps.indexOf("checks") + 1}`);
    const here = `/setup/${d.id}/${template.steps.indexOf("checks") + 1}`;
    if (r.params[1] === "check") { await goLive.run(d.shopId); waTemplates.submit(d.shopId); } // the shop is applied by now: the templates go if they have not
    else if (r.params[1] === "expected") {
      const v = (r.form.expectedBookings ?? "").trim();
      if (/^\d{1,6}$/u.test(v) || v === "") {
        d.expectedBookings = v; store.write(`drafts/${d.id}.json`, d);
        const meta = shops.meta(d.shopId); const { expectedBookings: _drop, ...rest } = meta;
        shops.saveMeta(d.shopId, v === "" ? { ...rest, schema: 1 } : { ...meta, expectedBookings: Number(v) });
      } else return page(r, 400, setupChecksPage(r.ctx(), await checksView(r, d, template, [r.ctx().w.setup.problems.expectedBad])));
    } else {
      const owner = shops.servedBy(d.shopId);
      const result = goLive.ready(d.shopId, owner ? preparedByOf(owner) : r.account!.name);
      if (!result.ok) return page(r, 409, setupChecksPage(r.ctx(), await checksView(r, d, template, [])));
    }
    redirect(r, here);
  });

  // ---- one-time confirmations asked for from outside the panel (the Claude Code plugin; confirmations.ts) ------------------------------------
  // A link is made on the command line and does nothing by itself. Opening it shows what is asked; only a POST from a signed-in person who may see the shop does it.
  const confirmFor = (r: Req) => {
    const token = r.params[0];
    if (!CONFIRM_TOKEN.test(token)) return { gone: "unknown" as const };
    const status = confirmations.status(token);
    if (status !== "ok") return { gone: status };
    const c = confirmations.find(token)!;
    const ref = shops.find(r.account!, c.shop);
    return ref && shops.exists(c.shop) ? { token, c } : { gone: "unknown" as const };
  };
  const goLivePieces = (shop: string) => {
    const checks = goLive.stored(shop);
    return { ...(checks ? { hand: { held: checks.hand.held, total: checks.hand.total, failedTitles: checks.hand.failedTitles, notTested: checks.hand.notTested } } : {}), connections: checks?.connections ?? null, templates: waConfirmLines(waTemplates.view(shop), { manualInvoices: isManualInvoices(shops.settings(shop)) }) };
  };
  on("GET", /^\/confirm\/([A-Za-z0-9_-]{16,80})$/u, "user", async (r) => {
    const f = confirmFor(r);
    if ("gone" in f) return page(r, f.gone === "unknown" ? 404 : 410, confirmGonePage(r.ctx(), f.gone));
    const name = shops.settings(f.c.shop)?.name ?? f.c.shop;
    if (f.c.kind === "limits") {
      const plan = planLimits(shops, f.c.shop, f.c.changes ?? [], f.c.digest);
      return page(r, 200, confirmLimitsPage(r.ctx(), { token: f.token, shopName: name, shopId: f.c.shop, rows: plan.ok ? plan.rows : [], note: f.c.note, problems: plan.ok ? [] : plan.problems, done: false }));
    }
    const settings = shops.settings(f.c.shop);
    await waTemplates.fresh(f.c.shop); // the templates' state as the shop's account says it now, when what is kept is old (never a send)
    page(r, 200, confirmGoLivePage(r.ctx(), { token: f.token, shopName: name, shopId: f.c.shop, unmet: settings ? goLive.unmet(f.c.shop, settings) : ["settings-changed"], ...goLivePieces(f.c.shop), problems: [], done: false }));
  });
  on("POST", /^\/confirm\/([A-Za-z0-9_-]{16,80})$/u, "user", async (r) => {
    const f = confirmFor(r);
    if ("gone" in f) return page(r, f.gone === "unknown" ? 404 : 410, confirmGonePage(r.ctx(), f.gone));
    const { c } = f;
    const name = shops.settings(c.shop)?.name ?? c.shop;
    if (c.kind === "limits") {
      // checked again now, against the settings as they are now: a link cannot be used to write anything the check refuses, and a widening is refused whatever was stored
      const plan = planLimits(shops, c.shop, c.changes ?? [], c.digest);
      if (!plan.ok) return page(r, 409, confirmLimitsPage(r.ctx(), { token: f.token, shopName: name, shopId: c.shop, rows: [], note: c.note, problems: plan.problems, done: false }));
      if (!confirmations.spend(f.token, r.account!.id)) return page(r, 410, confirmGonePage(r.ctx(), "used"));
      shops.writeFolder(c.shop, { settings: plan.proposed, runtime: shops.runtime(c.shop) as Record<string, unknown>, lock: shops.lock(c.shop) as string }, undefined, r.account!);
      log(`limits for ${c.shop} tightened by ${r.account!.id} through ${c.id}: ${plan.rows.map((x) => x.path).join(", ")}`);
      return page(r, 200, confirmLimitsPage(r.ctx(), { token: f.token, shopName: name, shopId: c.shop, rows: plan.rows, note: c.note, problems: [], done: true }));
    }
    const settings = shops.settings(c.shop);
    const again = (problems: string[], unmet: Unmet[] = []) => page(r, 409, confirmGoLivePage(r.ctx(), { token: f.token, shopName: name, shopId: c.shop, unmet, ...goLivePieces(c.shop), problems, done: false }));
    if (!settings) return again(["The settings cannot be read."]);
    if (r.form.templates_seen !== "yes" || r.form.keys_in_guard !== "yes") return again(["Tick both boxes to say what you have seen and done. Nobody else can say it for you."]);
    await goLive.run(c.shop, { reuseHand: true }); // the hand check that was just run stands while the settings and the program are the same; the connections are read again
    const owner = shops.servedBy(c.shop);
    const result = goLive.ready(c.shop, owner ? preparedByOf(owner) : r.account!.name);
    if (!result.ok) return again([], result.unmet);
    if (!confirmations.spend(f.token, r.account!.id)) return page(r, 410, confirmGonePage(r.ctx(), "used"));
    const wa = waTemplates.view(c.shop).state; // what the provider said, kept beside the person's statement that they read it
    shops.saveMeta(c.shop, { ...shops.meta(c.shop), goLiveStatement: { at: new Date(now()).toISOString(), by: r.account!.id, whatsappTemplatesRead: true, ...(wa?.counts ? { whatsappTemplates: { approved: wa.counts.approved, of: wa.total, at: wa.at } } : {}), keysHandedInThroughGuard: true } });
    log(`go-live confirmed for ${c.shop} by ${r.account!.id} through ${c.id}`);
    page(r, 200, confirmGoLivePage(r.ctx(), { token: f.token, shopName: name, shopId: c.shop, unmet: [], connections: goLive.stored(c.shop)?.connections ?? null, templates: { said: "", notApproved: [] }, problems: [], done: true, certificate: `/shops/${c.shop}/docs/go-live/go-live-certificate.html` }));
  });

  // ---- the server ---------------------------------------------------------------------------------------------------------------------------

  async function handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const started = Date.now();
    const url = new URL(req.url ?? "/", "http://panel");
    const nonce = randomBytes(16).toString("base64url");
    nonceOf.set(req, nonce);
    let account: Account | undefined;
    const session = sessions.read(req.headers.cookie);
    if (session) { const a = accounts.byId(session.accountId); if (a && a.sessionVersion === session.version) account = a; }
    const lang = pickLanguage(req, account);
    const extraHeaders: Record<string, string | string[]> = {};
    let preMemo: ReturnType<typeof sessions.pre> | undefined;
    const r: Req = {
      req, res, path: url.pathname, params: [], form: {}, ...(account ? { account } : {}), ...(session && account ? { session } : {}), lang, extraHeaders,
      ctx() {
        let token = "";
        if (account && session) token = sessions.csrf(session);
        else { preMemo ??= sessions.pre(req.headers.cookie); token = preMemo.token; if (preMemo.setCookie) extraHeaders["set-cookie"] = [preMemo.setCookie]; }
        return { w: WORDS[lang], lang, nonce, csrf: token, draftLanguage: isDraftLanguage(lang), path: url.pathname, canInvite, ...(account ? { who: { name: account.name, role: account.role } } : {}) };
      },
    };
    res.once("finish", () => log(`${req.method} ${redactPath(url.pathname)} ${res.statusCode} ${Date.now() - started}ms${account ? ` ${account.id}` : ""}`));
    try {
      if (req.method !== "GET" && req.method !== "POST") return body(res, 405, "text/plain; charset=utf-8", `${WORDS[lang].errors.wrongMethod}\n`);
      let route: Route | undefined;
      let pathMatched = false;
      for (const candidate of routes) {
        const m = candidate.pattern.exec(url.pathname);
        if (!m) continue;
        pathMatched = true;
        if (candidate.method !== req.method) continue;
        route = candidate; r.params = m.slice(1); break;
      }
      if (!route) {
        const status = pathMatched ? 405 : 404;
        const msg = pathMatched ? WORDS[lang].errors.wrongMethod : WORDS[lang].errors.notFound;
        return body(res, status, "text/html; charset=utf-8", errorPage({ w: WORDS[lang], lang, nonce, csrf: "", draftLanguage: isDraftLanguage(lang), path: url.pathname, canInvite, ...(account ? { who: { name: account.name, role: account.role } } : {}) }, status, msg), { "content-security-policy": cspFor(nonce) });
      }
      if (route.access !== "public" && !account) return redirect(r, "/login");
      if (route.access === "builder" && account?.role !== "builder") return notFound(r);
      if (req.method === "POST") {
        const given = req.headers.origin;
        if (given !== undefined && given !== origin(req) && given !== `http://${req.headers.host}` && given !== `https://${req.headers.host}`) return page(r, 403, errorPage(r.ctx(), 403, r.ctx().w.errors.csrf));
        const form = await readForm(req);
        if (form === "too-big") return page(r, 413, errorPage(r.ctx(), 413, r.ctx().w.errors.tooBig));
        if (form === "bad") return page(r, 400, errorPage(r.ctx(), 400, r.ctx().w.errors.tryAgain));
        const ok = account && session ? sessions.csrfOk(session, form._csrf) : sessions.preOk(req.headers.cookie, form._csrf);
        if (!ok) return page(r, 403, errorPage(r.ctx(), 403, r.ctx().w.errors.csrf));
        r.form = form;
      }
      await route.handler(r);
    } catch (e) {
      // The name and the first words only: never the request, which may hold a key.
      log(`failed ${req.method} ${redactPath(url.pathname)}: ${(e as Error).name}: ${String((e as Error).message).slice(0, 80).replace(/\s+/gu, " ")}`);
      if (!res.headersSent) page(r, 500, errorPage(r.ctx(), 500, r.ctx().w.errors.tryAgain));
    }
  }

  const h: PanelHandler = handle;
  h.settled = () => waTemplates.settled();
  return h;
}

/** Starts the panel's HTTP server at once, fully loaded (what the tests use; `main.ts serve` starts it on demand instead, ondemand.ts). Returns a handle to stop it. */
export async function startPanel(config: PanelConfig, deps: PanelDeps = {}): Promise<RunningPanel> {
  const handler = panelHandler(config, deps);
  const server = panelServer(handler);
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(config.port, config.host, () => {
      const port = (server.address() as { port: number }).port;
      resolve({ host: config.host, port, url: `http://${config.host.includes(":") ? `[${config.host}]` : config.host}:${port}`, settled: () => handler.settled?.() ?? Promise.resolve(),
        close: async () => { await handler.settled?.(); await new Promise<void>((done) => { server.closeAllConnections(); server.close(() => done()); }); } });
    });
  });
}

/** A reset link made on the command line by whoever runs the server, for an account that signs in with a passphrase. Returns the link; only its sha256 is kept. */
export function makeResetLink(config: PanelConfig, handle: string, hours = 72): { link: string; name: string; expiresAt: string } {
  const { store } = openStores(config);
  try {
    const { token, reset, account } = createAccounts(store, config.now).createReset(handle, hours);
    return { link: `${config.publicUrl ?? `http://${config.host}:${config.port}`}/reset/${token}`, name: account.name, expiresAt: reset.expiresAt };
  } catch (e) { if (e instanceof AccountError) throw new ConfigError(e.message); throw e; }
}

/** Tie an existing Operator account to a fleet Operator id (hosted mode): from then on it signs in with geometer.dev only, and every session of it ends. */
export function linkFleetPartner(config: PanelConfig, handle: string, partner: string): Account {
  if (config.mode !== "hosted") throw new ConfigError("Only Geometer's Operator server (PANEL_MODE=hosted) signs Operators in with geometer.dev. A builder's own server keeps its invitations and passphrases.");
  const { store } = openStores(config);
  try { return createAccounts(store, config.now).linkFleet(handle, partner); } catch (e) { if (e instanceof AccountError) throw new ConfigError(e.message); throw e; }
}

/** End every session of one account now (a paused Operator's open panel, a lost phone). The person signs in again the way their account allows. */
export function signOutAccount(config: PanelConfig, handle: string): Account {
  const { store } = openStores(config);
  const accounts = createAccounts(store, config.now);
  const account = accounts.byHandle(handle);
  if (!account) throw new ConfigError(`There is no account "${handle}" on this panel. The sign-in names are listed by: geometer panel accounts`);
  accounts.bumpSessions(account.id);
  return account;
}

/** Every account, for whoever runs the server: sign-in name, role, how they sign in, and since when. Never a hash or a token. */
export function listAccounts(config: PanelConfig): { handle: string; name: string; role: Role; signsIn: "passphrase" | "geometer.dev"; fleetPartner?: string; createdAt: string }[] {
  const { store } = openStores(config);
  return createAccounts(store, config.now).list().map((a) => ({ handle: a.handle, name: a.name, role: a.role, signsIn: a.fleetPartner !== undefined ? "geometer.dev" as const : "passphrase" as const, ...(a.fleetPartner ? { fleetPartner: a.fleetPartner } : {}), createdAt: a.createdAt }));
}

/** An invitation made on the command line by whoever runs the server. Returns the link; the token is not kept anywhere else. */
export function makeInviteLink(config: PanelConfig, role: Role, note: string, hours = 72): string {
  const { store } = openStores(config);
  const { token } = createAccounts(store, config.now).createInvite({ role, note, createdBy: "server", ttlHours: hours });
  return `${config.publicUrl ?? `http://${config.host}:${config.port}`}/join/${token}`;
}

/**
 * A one-time link for a person to confirm something Claude Code asked for (plugin/, plan B11), made on the command line like an invitation. It only ASKS: the link does
 * nothing until a signed-in person who may see the shop opens it and presses the button. For `limits` the change is checked here first (tighter only), and again when pressed.
 */
export function makeConfirmLink(config: PanelConfig, o: { kind: "limits" | "go-live"; shop: string; changes?: Change[]; note?: string }): { link: string; expiresAt: string } {
  const { store } = openStores(config);
  const shops = createShops(config, store);
  if (!shops.exists(o.shop)) throw new ConfigError(`There is no shop ${o.shop} on this server.`);
  let digest: string;
  if (o.kind === "limits") {
    const plan = planLimits(shops, o.shop, o.changes ?? []);
    if (!plan.ok) throw new ConfigError(plan.problems.join(" "));
    digest = plan.digest;
  } else {
    const raw = rawSettings(shops, o.shop);
    if (!raw) throw new ConfigError(`There are no readable settings for ${o.shop}.`);
    digest = settingsDigest(raw);
  }
  const { token, confirmation } = createConfirmations(store, config.now).create({ kind: o.kind, shop: o.shop, digest, ...(o.changes ? { changes: o.changes } : {}), ...(o.note ? { note: o.note } : {}) });
  return { link: `${config.publicUrl ?? `http://${config.host}:${config.port}`}/confirm/${token}`, expiresAt: confirmation.expiresAt };
}

/** What the runtime's /status says about the owner's sign-in lock (owner's item 2), for the shop page to SHOW. Undefined when the runtime did not say (down, or an older one). */
function ownerAccessOf(counts: Record<string, any> | undefined): { locked: boolean; removal?: { askedBy: string; effectiveAt: string } } | undefined {
  const a = counts?.ownerAccess;
  if (!a || typeof a.locked !== "boolean") return undefined;
  const r = a.removal;
  return { locked: a.locked, ...(r && typeof r.askedBy === "string" && typeof r.effectiveAt === "string" ? { removal: { askedBy: r.askedBy, effectiveAt: r.effectiveAt } } : {}) };
}
