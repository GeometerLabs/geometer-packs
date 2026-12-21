// One shop, planned: from its settings and runtime.json to the specs for its Guards and the runtime config its container will read. Item 11h (decision 45): every
// shop also gets a push Guard (its owner's alerts, and its customers' who allowed them), and a shop whose runtime.json names no messaging service has no WhatsApp.
// This file is pure (no files, no Docker, no clock), so every rule that can refuse a deploy is tested without a machine.
import type { LimitsSpec } from "../../modules/payments/guard-limits.ts";
import type { BudgetConfig } from "../../modules/budget/budget.ts";
import { OWNER_APPROVER } from "../../modules/approvals/people.ts";
import type { ApproversSettings } from "../../modules/approvals/people.ts";
import { KINDS, kindFor, guardsOf, hasCalendar as shopHasCalendar, runtimeHasWhatsApp } from "../lib/kinds.ts";
import type { Kind } from "../lib/kinds.ts";
import { DEFAULT_PREPARED_BY, publicUrl, selfHostedTarget } from "../lib/server.ts";
import { RUNTIME_SIGNING_KEY_FILE } from "../lib/secrets.ts";
import type { ModelConfig, PanelRuntime, Pins, ServerConfig, ShopFolder, Upstream } from "../lib/server.ts";
import { stableJson } from "../lib/util.ts";
import type { Problem } from "../lib/util.ts";
import { GUARD_UPSTREAM_TIMEOUT_MS, PUSH_LIMITS, calendarSpec, guardDef, modelPath, modelProvider, modelSpec, gatewaySpec, pushGuardDef, pushSpec, whatsappGuardDef, whatsappSpec } from "./guards.ts";
import type { WhatsAppRoute } from "./guards.ts";
import { SPEECH_GUARDS_PLACED, speechProblem } from "./speech.ts";
import { messagingConfigProblem } from "../../modules/messaging/providers.ts";
import type { GuardDef, GuardKind } from "./guards.ts";

/** What the runtime waits for a call when runtime.json says nothing: longer than Guard's own wait for the provider. */
export const DEFAULT_RUNTIME_TIMEOUT_MS = 20_000;

/** In the runtime's container: its home (the data volume is mounted here), the folder it keeps its data in, and where its monthly report pages go. */
export const HOME_DIR = "/home/node";
export const DATA_DIR = `${HOME_DIR}/data`;
export const REPORTS_DIR = `${DATA_DIR}/reports`;
/** The reports folder as a path inside the data volume (which is mounted at HOME_DIR): what Caddy mounts, read-only, and nothing else of the volume. */
export const REPORTS_SUBPATH = REPORTS_DIR.slice(HOME_DIR.length + 1);
/** The public address of a shop's report pages: https://<domain>/r/<shop>/<32 hex digits>/<file>. Caddy serves exactly that shape (generate/compose.ts, reportsMatcher). */
export const REPORTS_ROUTE = "/r";
// Where a shop's report pages are reached from outside; built from the same route Caddy matches, so a link in a message always lands on a served path.
export const reportBaseUrl = (server: Pick<ServerConfig, "domain" | "ports">, shop: string): string => `${publicUrl(server)}${REPORTS_ROUTE}/${shop}`;

/** Names of everything a shop owns, in one place. */
export const names = {
  net: (shop: string) => `net-${shop}`,
  runtime: (shop: string) => `rt-${shop}`,
  guard: (shop: string, kind: GuardKind) => `g-${shop}-${kind}`,
  forwarder: (shop: string, kind: GuardKind) => `fwd-${shop}-${kind}`,
  door: (shop: string) => `door-${shop}`,
  dataVolume: (shop: string) => `rt-data-${shop}`,
  /** The one-shot that makes the shop's reports folder in its data volume, so Caddy can mount it before the runtime has ever written a report. */
  reportsDir: (shop: string) => `rd-${shop}`,
  stateVolume: (shop: string, kind: GuardKind) => `gs-${shop}-${kind}`,
  /** The model Guard is one per server. */
  modelGuard: "g-model",
  modelStateVolume: "gs-model",
  agentId: (shop: string) => `runtime-${shop}`,
  relayAgentId: (shop: string) => `relay-${shop}`,
  panelAgentId: (shop: string) => `panel-${shop}`,
  /** The one token file the panel presents to every Guard it checks (secrets/panel/<this>); the panel reads a single file (golive.ts). */
  panelGuardToken: "guard_agent_token",
  approverId: (shop: string) => `owner-${shop}`,
  /**
   * B37: the owner's id in the Razorpay Guard's directory. A shop of the owner alone keeps `owner-<shop>`; one with other approvers names the owner `owner`, the
   * id the runtime puts in Geo-Requested-By when the owner asks for a refund (modules/approvals/people.ts), beside each person's own id.
   */
  ownerApproverId: (shop: string, group: boolean) => (group ? OWNER_APPROVER : `owner-${shop}`),
  /** B37: the file, in the Razorpay Guard's and the relay's secret folders, that holds one person's signing secret. */
  approverSecretFile: (person: string) => `approver_${person}_notify_secret`,
};

/**
 * The shared process for listings-only shops (18 Nov 2026; the Go program go/cmd/listings-shared since wave 1b): ONE container for every such shop on a server, with one door on the admin network, one
 * network that holds only it and the model Guard, and ONE data volume with a folder per shop (`/home/node/<shop>/data/agent.db`, the same layout inside as any shop's volume,
 * one level down). `index` is the shared process's place in the address plan: the shops' own are 1 to 199 (lib/state.ts), so 200 is never a shop's.
 */
export const SHARED = { runtime: "rt-listings", door: "door-listings", dataVolume: "rt-data-listings", net: "net-listings", index: 200 } as const;
/**
 * The memory wall of the shared process (on Go since wave 1b; the Node process's worker pool, 4 x 256 + 512 MB, went with it): Measured 19 Nov (go/TRIAL.md): 100 shops held in one Go process are about
 * 104 MB (the Node pool: 391 MB), and a quarantined shop runs as a child of the same binary at about 20 to 30 MB. 1024 MB is ten times the 100-shop figure: room for many hundreds of
 * shops and a few children, and still a wall that stops a leak from taking the server.
 */
export const SHARED_GO_MEM_LIMIT_MB = 1024;
/** The compose volume that holds a shop's data: its own, or the shared one. */
export const dataVolumeOf = (shop: string, shared: boolean): string => (shared ? SHARED.dataVolume : names.dataVolume(shop));
/** A shop's database inside a mount of its data volume (the backup jobs mount the volume at `mount`): `<mount>/data/agent.db`, or one folder down for a shared shop. */
export const dbPathOf = (mount: string, shop: string, shared: boolean): string => (shared ? `${mount}/${shop}/data/agent.db` : `${mount}/data/agent.db`);
/** In the shared process's container: the shop's data folder, its client folder and its secrets folder. */
export const sharedPaths = (shop: string) => ({ data: `${HOME_DIR}/${shop}/data`, client: `/shops/${shop}/client`, secrets: `/run/secrets/${shop}` });
/** The secrets folder (under secrets/) that holds a shop's runtime credentials: `rt-<shop>`, or `rt-listings/<shop>` for a shop on the shared process (mounted whole at /run/secrets). */
export const secretsHolderOf = (shop: string, shared: boolean): string => (shared ? `${SHARED.runtime}/${shop}` : names.runtime(shop));

export interface GuardPlan {
  kind: GuardKind;
  /** The compose service (and container) name. */
  service: string;
  tenant: string;
  deployment: string;
  def: GuardDef;
  upstream: Upstream;
  spec: LimitsSpec;
  /** The spec as written to disk. The same value is the same bytes, so an unchanged shop is not recompiled. */
  specText: string;
  /** B37, the Razorpay Guard only: the shop's other approvers and its two-person amount, from its settings. Left out: the owner alone. */
  approvers?: ApproversSettings;
}

export interface ShopPlan {
  shop: string;
  guards: GuardPlan[];
  /** The runtime.json the container reads (host, port, folders, Guard addresses and credential files are the bundle's; who things are comes from the panel's file). */
  runtime: Record<string, unknown>;
  /** Things in the panel's runtime.json the bundle set itself, said so nobody wonders. */
  notes: string[];
  problems: Problem[];
}

export const RUNTIME_PORT = 8780;
export const GUARD_PORT = 8080;
// Address of a Guard on the shop's own network; one definition so the runtime config and the compose file cannot drift apart.
export const guardUrl = (service: string) => `http://${service}:${GUARD_PORT}`;
/** In the runtime container, the folder that holds the agent's credentials for its Guards, one file per Guard. */
const SECRETS = "/run/secrets";

/**
 * A Guard's upstream. TLS always, except a self-hosted model the builder put on a private address over plain http (B73; parseServer allows nothing else) and a
 * Guard whose definition says its upstream is plain (`plain`, item 7: the owner-marked desk on the server's own network).
 */
export const upstreamOf = (server: ServerConfig, kind: GuardKind, def: GuardDef): Upstream =>
  server.upstreams?.[kind] ?? { host: def.upstream, tls: kind === "model" ? (selfHostedTarget(server.model)?.tls ?? true) : def.plain !== true };

/** The model's address for a runtime: the Guard's base, plus whatever the provider puts before /chat/completions. */
export function modelBaseUrl(model: ModelConfig): string {
  const path = modelPath(model);
  return `${guardUrl(names.modelGuard)}${model.wire === "openai" ? path.replace(/\/chat\/completions$/u, "") : ""}`;
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

/** The pieces of runtime.json the generator needs, checked. */
function runtimeFacts(server: ServerConfig, panel: PanelRuntime, pins: Pins, problems: Problem[], notes: string[], kind: Kind, settings: unknown, speechKeyHandedIn = false) {
  const hasCalendar = shopHasCalendar(kind, settings); // B72: a shop on its own booking list has none
  const services = isObj(panel.services) ? panel.services : {};
  // The ids the providers CONFIRMED (pins.json, written after the panel's connection checks) win over what runtime.json says, for the Guards AND for the
  // runtime, so the two always agree. A runtime.json that differs is said so.
  const written = { calendar: isObj(services.calendar) ? services.calendar.calendarId : undefined, whatsapp: isObj(services.messaging) ? services.messaging.phoneNumberId : undefined };
  const calendarId = pins.calendar?.calendarId ?? written.calendar;
  // Item 11c: Gupshup self-serve shows a shop no Meta phone number id; its number stands in (digits only), as the id the inbox and the runtime keep for the number
  const m0 = isObj(services.messaging) ? services.messaging : {};
  const ownNumber = m0.provider === "gupshup-selfserve" && typeof m0.sourceNumber === "string" ? m0.sourceNumber.replace(/\D/gu, "") : undefined;
  // item 11h (decision 45): a shop with no messaging service in runtime.json has no WhatsApp at all, and nothing about a number is asked
  const hasWhatsApp = runtimeHasWhatsApp(panel);
  const phoneNumberId = hasWhatsApp ? pins.whatsapp?.phoneNumberId ?? written.whatsapp ?? ownNumber : undefined;
  if (pins.calendar && written.calendar !== undefined && written.calendar !== pins.calendar.calendarId) notes.push("runtime.json names another calendar than the one the connection check confirmed (pins.json); the confirmed one is used.");
  if (pins.whatsapp && written.whatsapp !== undefined && written.whatsapp !== pins.whatsapp.phoneNumberId) notes.push("runtime.json names another WhatsApp number id than the one the connection check confirmed (pins.json); the confirmed one is used.");
  if (hasCalendar && (typeof calendarId !== "string" || calendarId.trim() === "")) problems.push({ rule: "calendar-id", message: 'runtime.json needs services.calendar.calendarId: the shop\'s own Google calendar. The calendar Guard allows exactly that one and refuses every other.' });
  if (hasWhatsApp && (typeof phoneNumberId !== "string" || !/^\d{6,20}$/u.test(phoneNumberId))) problems.push({ rule: "whatsapp-number-id", message: 'runtime.json needs services.messaging.phoneNumberId: the shop\'s own WhatsApp phone number id (digits only). The WhatsApp Guard allows exactly that one and refuses every other.' });
  // Item 11b: a shop whose WhatsApp goes through Gupshup says so in runtime.json, with its Gupshup app id; its Guard then fronts Gupshup and allows only that app
  const messaging = isObj(services.messaging) ? services.messaging : {};
  const providerProblem = hasWhatsApp ? messagingConfigProblem(messaging) : null;
  if (providerProblem) problems.push({ rule: "whatsapp-provider", message: `runtime.json: ${providerProblem}` });
  const whatsappRoute: WhatsAppRoute | undefined = providerProblem ? undefined
    : messaging.provider === "gupshup" ? { provider: "gupshup", appId: messaging.appId as string }
    : messaging.provider === "gupshup-selfserve" ? { provider: "gupshup-selfserve", appName: messaging.appName as string, sourceNumber: messaging.sourceNumber as string, ...(typeof messaging.appId === "string" ? { appId: messaging.appId } : {}) }
    : undefined;
  // 25 Nov 2026: Meta direct only, the shop's WhatsApp Business Account (checked by messagingConfigProblem above): the WhatsApp Guard's template routes are pinned to it.
  // It is for the Guard alone: the runtime's own messaging block below is built from these facts and never carries it.
  const wabaId = !providerProblem && whatsappRoute === undefined && typeof messaging.wabaId === "string" ? messaging.wabaId : undefined;

  // B29: voice notes are OFF unless runtime.json has a `speech` block, and the block is refused unless the server holds the provider's key and places the speech Guards.
  if (panel.speech !== undefined) {
    const why = speechProblem({ provider: (panel.speech as { provider?: unknown } | null)?.provider === "sarvam" ? "sarvam" : "geometer", keyHandedIn: speechKeyHandedIn, placed: SPEECH_GUARDS_PLACED });
    if (why) problems.push({ rule: "voice-notes", message: `runtime.json "speech": ${why}` });
  }

  // The runtime waits longer than Guard, or it gives up on a call Guard is still making and sends the same thing again.
  const timeoutMs = services.timeoutMs === undefined ? DEFAULT_RUNTIME_TIMEOUT_MS : services.timeoutMs;
  if (typeof timeoutMs !== "number" || !Number.isInteger(timeoutMs)) problems.push({ rule: "runtime-timeout-exceeds-guard", message: "services.timeoutMs in runtime.json must be a whole number of milliseconds." });
  else if (timeoutMs <= GUARD_UPSTREAM_TIMEOUT_MS) problems.push({ rule: "runtime-timeout-exceeds-guard", message: `services.timeoutMs is ${timeoutMs} ms, but Guard waits ${GUARD_UPSTREAM_TIMEOUT_MS} ms for the payment provider. The runtime must wait LONGER (use ${DEFAULT_RUNTIME_TIMEOUT_MS}), or it would give up on a payment Guard is still making and could send it again.` });

  if (panel.mode !== undefined && panel.mode !== "live") problems.push({ rule: "runtime-mode-live", message: `runtime.json says mode "${String(panel.mode)}". A deployed shop runs in "live" mode: every call goes through its Guards. ("fakes" runs the stand-ins inside the runtime, with no Guard in the way.)` });

  for (const [what, v] of [["payments", services.payments], ["calendar", services.calendar], ["messaging", services.messaging]] as const) {
    if (what === "calendar" && !hasCalendar) {
      // a template with no calendar has no calendar Guard and no calendar in its runtime: whatever runtime.json says about one (an old file, the panel's) is left out, and said
      if (v !== undefined) notes.push(`services.calendar: ${kind.guards.includes("calendar") ? `this ${kind.id} shop runs on its own booking list (settings "calendar": {"module": "own"}), so there is no calendar` : `the ${kind.id} template has no calendar`}, so what runtime.json says there is left out of the generated config.`);
      continue;
    }
    if (isObj(v) && (v.baseUrl !== undefined || v.agentTokenFile !== undefined)) notes.push(`services.${what}: the bundle sets baseUrl and agentTokenFile itself (the shop's own Guard), so what runtime.json says there is not used.`);
  }

  let parser: { wire: string; model: string; timeoutMs?: number; thinking?: boolean; useGrammar?: boolean } | undefined;
  if (panel.parser !== undefined) {
    const p = isObj(panel.parser) ? panel.parser : {};
    if (p.wire !== server.model.wire) problems.push({ rule: "model-matches-guard", message: `runtime.json asks for the "${String(p.wire)}" wire, but this server's model Guard speaks "${server.model.wire}". Use "${server.model.wire}".` });
    else if (p.model !== server.model.model) problems.push({ rule: "model-matches-guard", message: `runtime.json asks for the model "${String(p.model)}", but this server's model Guard allows only "${server.model.model}" and would refuse every call. Use "${server.model.model}".` });
    else parser = { wire: p.wire as string, model: p.model as string, ...(typeof p.timeoutMs === "number" ? { timeoutMs: p.timeoutMs } : {}), ...(typeof p.thinking === "boolean" ? { thinking: p.thinking } : {}), ...(typeof p.useGrammar === "boolean" ? { useGrammar: p.useGrammar } : {}) };
    if (p.baseUrl !== undefined || p.agentTokenFile !== undefined) notes.push("parser: the bundle sets baseUrl and agentTokenFile itself (the server's model Guard).");
  }
  // Block M: the talk's own model block, the same shape as the parser's. The server's model Guard allows ONE model (`model-pin`), so a talk model of another name would be
  // refused on every call: refused here, in words, like the parser's. Left out of runtime.json, the talk uses the parser's model and nothing is written.
  let talk: { wire: string; model: string; timeoutMs?: number } | undefined;
  if (panel.talk !== undefined) {
    const p = isObj(panel.talk) ? panel.talk : {};
    if (p.wire !== server.model.wire) problems.push({ rule: "model-matches-guard", message: `runtime.json's "talk" asks for the "${String(p.wire)}" wire, but this server's model Guard speaks "${server.model.wire}". Use "${server.model.wire}".` });
    else if (p.model !== server.model.model) problems.push({ rule: "model-matches-guard", message: `runtime.json's "talk" asks for the model "${String(p.model)}", but this server's model Guard allows only "${server.model.model}" and would refuse every call. Use "${server.model.model}", or leave "talk" out and the talk uses the parser's model.` });
    else talk = { wire: p.wire as string, model: p.model as string, ...(typeof p.timeoutMs === "number" ? { timeoutMs: p.timeoutMs } : {}) };
    if (p.baseUrl !== undefined || p.agentTokenFile !== undefined) notes.push("talk: the bundle sets baseUrl and agentTokenFile itself (the server's model Guard).");
  }
  return { calendarId: calendarId as string, phoneNumberId: phoneNumberId as string, hasWhatsApp, whatsappRoute, ...(wabaId ? { wabaId } : {}), timeoutMs: timeoutMs as number, parser, talk, tickSeconds: typeof panel.tickSeconds === "number" ? panel.tickSeconds : undefined };
}

/** The pathway's own check of a runtime config (server/config.ts). A parameter so a test can stand in for a pathway version that knows more. */
export type RuntimeValidator = (config: unknown, folder: string) => { ok: boolean; errors?: string[] };

/**
 * Fleet's button mode (B48): when fleet said `ai: "buttons"` for this shop, the GENERATED runtime config gets `"ai": "buttons"` (the template's runtime reads that
 * override and answers from menus with no AI; every limit still holds). It goes into the generated config only, never into the panel's runtime.json, which the
 * panel rewrites and whose checker refuses a key it does not know. And it goes in ONLY if the pathway's own validator accepts the key: a runtime that does not
 * know `ai` refuses to start, and a shop that cannot start is worse off than a shop that keeps its AI. Then the override is skipped and a note says so.
 */
export function withFleetAi(runtime: Record<string, unknown>, fleetAi: "buttons" | undefined, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (fleetAi !== "buttons" || Object.keys(runtime).length === 0) return runtime;
  const withIt = { ...runtime, ai: "buttons" };
  if (validate(withIt, "/").ok) return withIt;
  if (validate(runtime, "/").ok) notes.push("fleet asked for button mode, but this template version does not know the ai setting yet, so the shop keeps its AI. Update the template, and the setting is written on the next deploy.");
  return runtime;
}

/**
 * The month's AI cap: when fleet said `model: "off"` for this shop, the GENERATED runtime config gets `"model": "off"` (the runtime leaves the language model out; the rules
 * and the decision model keep answering; every limit still holds). Like `ai` above: the generated config only, and only if the pathway's own validator accepts the key,
 * because a runtime that does not know it refuses to start. Then the shop keeps its model and a note says so.
 */
export function withFleetModel(runtime: Record<string, unknown>, fleetModel: "off" | undefined, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (fleetModel !== "off" || Object.keys(runtime).length === 0) return runtime;
  const withIt = { ...runtime, model: "off" };
  if (validate(withIt, "/").ok) return withIt;
  if (validate(runtime, "/").ok) notes.push("fleet says this shop has used its AI allowance for the month, but this template version does not know the model setting yet, so the shop keeps its language model. Update the template, and the setting is written on the next deploy.");
  return runtime;
}

/**
 * The shop's model budget (decision 60; bundle/lib/budget.ts reads it from the price list in force for the shop's plan): the GENERATED runtime config gets `"budget"`, the
 * month's rupees for every model call and a daily cap for each feature (modules/budget/README.md). Like `ai` and `model` above: the generated config only, and only if the
 * pathway's own validator accepts the key, because a runtime that does not know it refuses to start; then the shop has fleet's cap alone and a note says so.
 */
export function withBudget(runtime: Record<string, unknown>, budget: BudgetConfig | undefined, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (!budget || Object.keys(runtime).length === 0) return runtime;
  const withIt = { ...runtime, budget };
  if (validate(withIt, "/").ok) return withIt;
  if (validate(runtime, "/").ok) notes.push("this shop has a model budget in the price list, but this template version does not know the budget setting yet, so only fleet's cap limits its model spend. Update the template, and the budget is written on the next deploy.");
  return runtime;
}

/**
 * Who answers the shop's language model, named in the GENERATED parser (`provider`), so the runtime prices each call from the rate table's line for that provider and
 * model, the record's cost counts, and fleet's month AI cap (`ai.cap`, from the heartbeat's `model_micro_inr`) can trip. Before 11 Nov the parser named none, so the
 * runtime took the host of its own address, `g-model`, which no line prices: every deployed shop's model calls were unpriced. The name is `modelProvider`'s: the
 * upstream's provider (openai, anthropic, google, deepinfra), geometer.json's `model.provider`, or "self-hosted" for a model the builder hosts (B73), which also
 * carries the builder's own rate when they gave one. Like `ai` above: the generated config only, and each key only if the pathway's own validator accepts it; a
 * runtime that does not know `provider` or `rate` keeps its calls unpriced, and a note says so. A provider the bundle cannot name is said in a note too.
 */
export function withModelProvider(runtime: Record<string, unknown>, model: ModelConfig, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (!isObj(runtime.parser)) return runtime;
  const provider = modelProvider(model);
  if (!provider) {
    notes.push(`this server's model calls are counted with no price: the bundle cannot tell the provider from the model Guard's address (${guardDef("model", model).upstream}). Name it in geometer.json as "model.provider", the name the rate table uses (for example "deepinfra").`);
    return runtime;
  }
  const named = { ...runtime, parser: { ...runtime.parser, provider } };
  if (!validate(named, "/").ok) {
    if (validate(runtime, "/").ok) notes.push("this template version does not know parser.provider yet, so its model calls are counted with no price. Update the template, and the provider is written on the next deploy.");
    return runtime;
  }
  const rate = model.selfHosted?.rate;
  if (!rate) return named;
  const priced = { ...named, parser: { ...named.parser, rate } };
  if (validate(priced, "/").ok) return priced;
  notes.push("the model you host has a rate in geometer.json, but this template version does not know parser.rate yet, so its calls are counted with no price. Update the template, and the rate is written on the next deploy.");
  return named;
}

/**
 * Block M: the GENERATED runtime config gets a `talk` block when the panel's runtime.json names one: the same wire, the server's model Guard, this agent's credential for it, the
 * provider the rate table prices (`modelProvider`) and a self-hosted model's own rate, exactly as the parser's. Like `ai` and `report` above it goes in ONLY if the pathway's own
 * validator accepts it: a runtime from before the talk refuses an unknown key and would not start, and a shop that cannot start is worse off than one with no talk. Then
 * the block is left out and a note says so (the talk then has no model of its own; it uses the parser's, if that version has the talk at all).
 */
export function withTalk(runtime: Record<string, unknown>, talk: { wire: string; model: string; timeoutMs?: number } | undefined, model: ModelConfig, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (!talk || Object.keys(runtime).length === 0) return runtime;
  const provider = modelProvider(model);
  const rate = model.selfHosted?.rate;
  const block = { wire: talk.wire, baseUrl: modelBaseUrl(model), model: talk.model, agentTokenFile: `${SECRETS}/agent_model`, ...(talk.timeoutMs !== undefined ? { timeoutMs: talk.timeoutMs } : {}), ...(provider ? { provider } : {}), ...(provider && rate ? { rate } : {}) };
  const withIt = { ...runtime, talk: block };
  if (validate(withIt, "/").ok) return withIt;
  notes.push("this template version does not know runtime.json's talk block yet, so the shop's assistant has no talk of its own. Update the template, and the block is written on the next deploy.");
  return runtime;
}

/** What the monthly report block is made from. */
export interface ReportFacts {
  /** "Divya, local Operator": who the owner is told set the agent up (the shop's report.json, else the panel's attribution). */
  preparedBy: string;
  /** Fleet's answer: the Innovator badge on the message, the page and the certificate. */
  innovator: boolean;
  /** Where Caddy serves this shop's pages (reportBaseUrl). */
  pageBaseUrl: string;
  /** What the numbers were counted from: "live" for a shop with no gateway (the owner's real marks) or when the checks confirmed a live gateway key; otherwise test money. */
  source: "live" | "test-mode";
  /** The shop's id: the tenant of its record's ledger (B28), so the report is anchored under the same id the daily fingerprint uses. */
  tenant?: string;
  /**
   * Item 17b: where the runtime finds the server's paper signing key (the panel's, copied for it by the deployer), so the owner's WhatsApp report is signed and its
   * summary link checks on /verify against fleet's list. Left out: the report goes unsigned, with its digest and code link, as before.
   */
  signingKeyFile?: string;
}

/**
 * The monthly report to the owner on WhatsApp (B54): the GENERATED runtime config gets a `report` block, and the job (report/monthly-job.ts) is on for every shop the bundle
 * deploys, now that the link in the message opens (Caddy serves the shop's reports folder, generate/compose.ts). Like `ai` above it goes into the generated config only, and ONLY if
 * the pathway's own validator accepts it: a runtime from before the report refuses a `report` key as an unknown setting and would not start, and a shop that cannot start is worse
 * off than one that sends no report. Then the block is skipped and a note says so. The runtime reads `preparedBy` and `innovator` again whenever runtime.json changes.
 */
export function withReport(runtime: Record<string, unknown>, facts: ReportFacts, validate: RuntimeValidator, notes: string[]): Record<string, unknown> {
  if (Object.keys(runtime).length === 0) return runtime;
  const plain = { ...runtime, report: { preparedBy: facts.preparedBy, innovator: facts.innovator, pageBaseUrl: facts.pageBaseUrl, pagesDir: REPORTS_DIR, source: facts.source } };
  // the ledger tenant (B28) anchors the report to the record's head; a template version from before it would refuse the key, and then gets its report unanchored
  const withIt = facts.tenant ? { ...plain, report: { ...plain.report, tenant: facts.tenant } } : plain;
  // 17b: signed with the server's key when the runtime is handed one; a template version that does not take the key gets its report unsigned, and the deploy says so
  if (facts.signingKeyFile) {
    const signed = { ...withIt, report: { ...withIt.report, signingKeyFile: facts.signingKeyFile } };
    if (validate(signed, "/").ok) return signed;
    notes.push("the owner's monthly report is not signed: this template version does not take report.signingKeyFile. Update the pathway, and it is signed from the next deploy.");
  }
  const checked = validate(withIt, "/");
  if (checked.ok) return withIt;
  if (withIt !== plain && validate(plain, "/").ok) { notes.push("the monthly report is not anchored to the record's ledger: this template version does not know report.tenant. Update the pathway, and it is written on the next deploy."); return plain; }
  if (validate(runtime, "/").ok) notes.push(`the monthly report to the owner is not switched on for this shop: this template version did not accept the report setting${checked.errors?.[0] ? ` (${checked.errors[0]})` : ""}, so the shop starts without it. Update the pathway, and it is written on the next deploy.`);
  return runtime;
}

/**
 * Plan one shop. `o.gupshupRenewed` (follow-up 2): a Gupshup shop's WhatsApp Guard reads the app token the refresher renews instead of a static file.
 * `versions` are the bundle versions Guard will be given (raise them on every change; see state.ts). `o.reportKeyReadable` (item 17b): whether the
 * server's paper key was put where this shop's runtime reads it, as its own user's (lib/report-key.ts, which a deploy runs first), and if not `o.reportKeyWhy`.
 * Left out (the generator's own tests and goldens, and `check`, which places nothing): no key, and nothing said.
 */
export function planShop(server: ServerConfig, shop: ShopFolder, versions: Partial<Record<GuardKind, number>> = {}, validate?: RuntimeValidator, o: { reportKeyReadable?: boolean; reportKeyWhy?: string; gupshupRenewed?: boolean; /** B29: the speech provider's key has been handed in on this server (deploy.ts asks lib/secrets.ts speechKeyHandedIn). */ speechKeyHandedIn?: boolean } = {}): ShopPlan {
  // The template is the one the shop's pathway.lock names (a lock that is missing is a problem readShop already said; Bookings is assumed until it is fixed).
  const template: Kind = kindFor(shop.lock?.pathway) ?? KINDS.bookings;
  const check: RuntimeValidator = validate ?? template.validateRuntimeConfig;
  const problems: Problem[] = shop.problems.map((message) => ({ rule: "shop-folder", message }));
  const notes: string[] = [];
  const facts = runtimeFacts(server, shop.runtime, shop.pins, problems, notes, template, shop.settings, o.speechKeyHandedIn === true);
  const guards: GuardPlan[] = [];
  let runtime: Record<string, unknown> = {};

  if (shop.settings && problems.length === 0 && template.shared) {
    // A listings-only shop has NO Guard of its own and no container: it runs on the shared process. Its generated runtime.json says where its data and secrets are inside that process,
    // that it listens on the loopback address on a port of its own choosing (the process routes to it), that it calls no service, and the model it may use for drafts: through the
    // server's one model Guard with this shop's own credential, so the model Guard knows each shop by its own agent id (its record, its own switch); what limits a shop's use is its runtime budget (the caps module), since the Guard's daily cap is one number for the whole server.
    const paths = sharedPaths(shop.name);
    runtime = { mode: "live", host: "127.0.0.1", port: 0, dataDir: paths.data, ...(facts.tickSeconds !== undefined ? { tickSeconds: facts.tickSeconds } : {}), services: {} };
    if (facts.parser) runtime.parser = { wire: facts.parser.wire, baseUrl: modelBaseUrl(server.model), model: facts.parser.model, agentTokenFile: `${paths.secrets}/agent_model`, ...(facts.parser.timeoutMs !== undefined ? { timeoutMs: facts.parser.timeoutMs } : {}) };
    runtime = withModelProvider(runtime, server.model, check, notes);
    runtime = withTalk(runtime, facts.talk, server.model, check, notes);
    runtime = withFleetAi(runtime, shop.fleetAi, check, notes);
    runtime = withFleetModel(runtime, shop.fleetModel, check, notes);
    // the shop's model budget comes from the caps module like any shop's, under the plan "listings-only" (lib/server.ts): inert until the owner approves the price list that has it
    runtime = withBudget(runtime, shop.budget, check, notes);
    if (!check(runtime, "/").ok) problems.push({ rule: "runtime-config", message: `${shop.name}: the generated runtime.json is not one this template accepts.` });
    return { shop: shop.name, guards: [], runtime, notes, problems };
  }
  if (shop.settings && problems.length === 0) {
    const identity = (kind: GuardKind) => ({ tenant: shop.name, name: `${shop.name}-${kind}`, version: versions[kind] ?? 1, reviewedBy: server.reviewedBy });
    const specs: Record<Exclude<GuardKind, "model">, LimitsSpec | undefined> = { razorpay: undefined, whatsapp: undefined, calendar: undefined, push: undefined };
    // a UPI shop (B33) has no Razorpay Guard; item 11h: a shop with no WhatsApp has no WhatsApp Guard, and every shop has a push Guard (its owner's alerts)
    const kinds = [...guardsOf(template, shop.settings).filter((k) => k !== "whatsapp" || facts.hasWhatsApp), "push"];
    const razorpay = kinds.includes("razorpay");
    // Item 11h: a refund a gateway's Guard holds is asked of the owner by the approvals relay, on WhatsApp, and is listed on the owner's page only once that question
    // went out. So a gateway shop needs WhatsApp for now; a shop with no WhatsApp takes UPI (the owner marks payments and refunds on their page). Refused by name.
    if (razorpay && !facts.hasWhatsApp) problems.push({ rule: "whatsapp-none-gateway", message: `${shop.name} has no WhatsApp number but takes payments through a gateway. A refund the gateway's Guard holds is asked of the owner on WhatsApp, so a gateway shop needs its WhatsApp number for now. Give it its number, or take UPI (the owner marks payments and refunds on their page).` });
    if (razorpay) { try { specs.razorpay = gatewaySpec(shop.settings, identity("razorpay"), server.approvalHours, server.limits.razorpayLinksPerHour, undefined, template.gatewaySpec); } catch (e) { problems.push({ rule: "razorpay-limits", message: (e as Error).message }); } }
    if (facts.hasWhatsApp) specs.whatsapp = whatsappSpec(identity("whatsapp"), { phoneNumberId: facts.phoneNumberId, messagesPerHour: server.limits.whatsappMessagesPerHour, ...(facts.whatsappRoute ? { route: facts.whatsappRoute } : {}), ...(template.guardRecipients && !facts.whatsappRoute ? { recipients: template.guardRecipients(shop.settings) } : {}), ...(facts.wabaId ? { wabaId: facts.wabaId } : {}) });
    specs.push = pushSpec(identity("push"), PUSH_LIMITS);
    if (kinds.includes("calendar")) specs.calendar = calendarSpec(identity("calendar"), { calendarId: facts.calendarId, createdPerHour: server.limits.calendarEventsCreatedPerHour, deletedPerDay: server.limits.calendarEventsDeletedPerDay });
    for (const kind of kinds) {
      const spec = specs[kind];
      if (!spec) continue;
      // `gupshupRenewed` (deploy.ts decides it from the secrets: no static token, a server universal token): the Guard reads the refresher's renewed app token
      const def = kind === "whatsapp" ? whatsappGuardDef(facts.whatsappRoute, o.gupshupRenewed === true) : kind === "push" ? pushGuardDef() : guardDef(kind);
      const approvers = kind === "razorpay" ? (shop.settings as { approvers?: ApproversSettings }).approvers : undefined;
      guards.push({ kind, service: names.guard(shop.name, kind), tenant: shop.name, deployment: `${shop.name}-${kind}`, def, upstream: upstreamOf(server, kind, def), spec, specText: stableJson(spec), ...(approvers ? { approvers } : {}) });
    }
    runtime = {
      mode: "live", host: "0.0.0.0", port: RUNTIME_PORT, dataDir: DATA_DIR,
      ...(facts.tickSeconds !== undefined ? { tickSeconds: facts.tickSeconds } : {}),
      services: {
        ...(razorpay ? { payments: { baseUrl: guardUrl(names.guard(shop.name, "razorpay")), agentTokenFile: `${SECRETS}/agent_razorpay` } } : {}),
        ...(kinds.includes("calendar") ? { calendar: { baseUrl: guardUrl(names.guard(shop.name, "calendar")), calendarId: facts.calendarId, agentTokenFile: `${SECRETS}/agent_calendar` } } : {}),
        ...(facts.hasWhatsApp ? { messaging: { baseUrl: guardUrl(names.guard(shop.name, "whatsapp")), phoneNumberId: facts.phoneNumberId, ...(facts.whatsappRoute ?? {}), agentTokenFile: `${SECRETS}/agent_whatsapp` } } : {}),
        // item 11h: every push goes through the shop's own push Guard
        push: { baseUrl: guardUrl(names.guard(shop.name, "push")), agentTokenFile: `${SECRETS}/agent_push`, ...(server.pages && server.pushRelay ? { relayKey: server.pushRelay.publicKey, relayShop: shop.name } : {}) },
        timeoutMs: facts.timeoutMs,
      },
      ...(facts.parser ? { parser: { wire: facts.parser.wire, baseUrl: modelBaseUrl(server.model), model: facts.parser.model, agentTokenFile: `${SECRETS}/agent_model`, ...(facts.parser.timeoutMs !== undefined ? { timeoutMs: facts.parser.timeoutMs } : {}), ...(facts.parser.thinking !== undefined ? { thinking: facts.parser.thinking } : {}), ...(facts.parser.useGrammar !== undefined ? { useGrammar: facts.parser.useGrammar } : {}) } } : {}),
    };
    // Item 11h: a runtime pinned to a version from before 14 Nov 2026 knows no push service and needs WhatsApp. Push is then left out (with its Guard), and a shop with no
    // WhatsApp is refused, since such a runtime would not start.
    // W3: a runtime from before 17 Nov 2026 does not know the relay's two fields and would refuse them: they go first, so it keeps its push (its own key; no Streetlist app phones)
    if (!check(runtime, "/").ok && server.pushRelay) {
      const { relayKey: _k, relayShop: _s, ...ownPush } = (runtime.services as { push: Record<string, unknown> }).push;
      const lean = { ...runtime, services: { ...(runtime.services as object), push: ownPush } };
      if (check(lean, "/").ok) { runtime = lean; notes.push(`${shop.name} is pinned to a template version from before the Streetlist app, so it sends alerts with its own key only (no alerts to the Streetlist app's phones). Update the template, and they are on from the next deploy.`); }
    }
    if (!check(runtime, "/").ok) {
      const { push: _push, ...noPush } = runtime.services as Record<string, unknown>;
      const without = { ...runtime, services: noPush };
      if (check(without, "/").ok) {
        runtime = without;
        const i = guards.findIndex((g) => g.kind === "push");
        if (i >= 0) guards.splice(i, 1);
        notes.push(`${shop.name} is pinned to a template version from before web push, so it sends no alerts by push (WhatsApp only). Update the template, and push is on from the next deploy.`);
      }
    }
    if (!facts.hasWhatsApp && !check(runtime, "/").ok) problems.push({ rule: "whatsapp-none-pinned", message: `${shop.name} has no WhatsApp number, but it is pinned to ${shop.lock ? `${shop.lock.pathway}@${shop.lock.version}` : "a template version"}, whose runtime still needs one. Move the shop to a version from 14 Nov 2026 or later (geometer update), or give it its WhatsApp number.` });
    // Item 11b: the provider must be read by the runtime of the version the shop is pinned to. One from before 11 Nov 2026 refuses `provider` as an unknown key and would not
    // start; unlike `ai` or `report` there is nothing to fall back to (Meta's paths with Gupshup's token behind them), so the deploy is refused instead.
    if (facts.whatsappRoute && !check(runtime, "/").ok) {
      const { provider: _p, appId: _a, appName: _n, sourceNumber: _s, ...meta } = (runtime.services as { messaging: Record<string, unknown> }).messaging;
      if (check({ ...runtime, services: { ...(runtime.services as object), messaging: meta } }, "/").ok) problems.push({ rule: "whatsapp-provider-pinned", message: `${shop.name} is pinned to ${shop.lock ? `${shop.lock.pathway}@${shop.lock.version}` : "a template version"}, whose runtime does not know services.messaging.provider, so it cannot send through Gupshup. Move the shop to a version from 11 Nov 2026 or later (geometer update).` });
    }
    // B72: a shop on its own booking list has no calendar service. A runtime pinned to a version from before 12 Nov 2026 insists on one (and would refuse the settings' "calendar"
    // key too), and there is nothing to fall back to, so the deploy is refused instead of starting a shop that would not run.
    if (template.guards.includes("calendar") && !kinds.includes("calendar") && !check(runtime, "/").ok) {
      problems.push({ rule: "calendar-own-pinned", message: `${shop.name} runs on its own booking list (settings "calendar": {"module": "own"}), but it is pinned to ${shop.lock ? `${shop.lock.pathway}@${shop.lock.version}` : "a template version"}, whose runtime still needs a Google Calendar. Move the shop to a version from 12 Nov 2026 or later (geometer update), or give it a Google Calendar.` });
    }
    runtime = withModelProvider(runtime, server.model, check, notes);
    runtime = withTalk(runtime, facts.talk, server.model, check, notes);
    runtime = withFleetAi(runtime, shop.fleetAi, check, notes);
    runtime = withFleetModel(runtime, shop.fleetModel, check, notes);
    runtime = withBudget(runtime, shop.budget, check, notes);
    // 17b: the server's paper key exists where the panel is on, and a deploy has just copied it for the runtime, as the runtime's own (lib/report-key.ts, any deployer uid).
    // Named only when that copy is there: a runtime told about a key it cannot read would not start, which is worse than an unsigned report.
    const signingKeyFile = server.panel.enabled && o.reportKeyReadable === true ? `${SECRETS}/${RUNTIME_SIGNING_KEY_FILE}` : undefined;
    if (server.panel.enabled && o.reportKeyReadable === false) notes.push(`the owner's monthly WhatsApp report is not signed on this server: the server's paper key could not be copied for ${shop.name}'s runtime (${o.reportKeyWhy ?? "no reason was given"}). The report still carries its digest and code link; the next deploy tries again.`);
    runtime = withReport(runtime, { preparedBy: shop.preparedBy, innovator: shop.innovator, pageBaseUrl: reportBaseUrl(server, shop.name), source: !razorpay || shop.pins.gateway?.mode === "live" ? "live" : "test-mode", tenant: shop.name, ...(signingKeyFile ? { signingKeyFile } : {}) }, check, notes); // a UPI shop's money is the owner's real marks
    if (shop.preparedBySource === "default") notes.push(`nobody is named as having set ${shop.name} up (no shops/${shop.name}/report.json, no owner.json), so the owner's monthly message says "${DEFAULT_PREPARED_BY}". Name them with \`geometer shop add --prepared-by\`, or write {"schema": 1, "preparedBy": "Divya, local Operator"} in shops/${shop.name}/report.json.`);
  }
  return { shop: shop.name, guards, runtime, notes, problems };
}

/** The server's one model Guard. Its tenant is the server; every shop's runtime is an agent of it. */
export function planModelGuard(server: ServerConfig, version = 1): GuardPlan {
  const def = guardDef("model", server.model);
  const spec = modelSpec({ tenant: server.id, name: `${server.id}-model`, version, reviewedBy: server.reviewedBy }, server.model);
  return { kind: "model", service: names.modelGuard, tenant: server.id, deployment: `${server.id}-model`, def, upstream: upstreamOf(server, "model", def), spec, specText: stableJson(spec) };
}
