// A panel started on a temporary server folder, and a small browser (cookies, forms, CSRF tokens) to use it with.
import { chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { generateKeyPairSync, randomBytes } from "node:crypto";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createFakeCalendar } from "../../../templates/commerce/bookings/src/adapters/calendar.ts";
import { createFakeMessaging } from "../../../modules/messaging/messaging.ts";
import { createFakePayments } from "../../../modules/payments/payments.ts";
import { fakeClock } from "../../../modules/core/clock.ts";
import { startStandins } from "../../../templates/commerce/bookings/standins/server.ts";
import type { RunningStandins } from "../../../templates/commerce/bookings/standins/server.ts";
import type { PanelConfig } from "../config.ts";
import { KINDS } from "../../lib/kinds.ts";
import { goRuntimeOf } from "../../lib/go-build.ts";
import { goProgram } from "../../../modules/crash-test/programs.ts";
import { makeInviteLink, openStores, startPanel } from "../server.ts";
import { createDocuments } from "../documents.ts";
import type { RunningPanel } from "../server.ts";
import { createAccounts } from "../accounts.ts";
import type { Role } from "../accounts.ts";

export const NOW = Date.parse("2026-11-04T10:00:00+05:30");
/**
 * The panel's flow tests' hand check (24 Nov 2026): the answer a run on the shop's own Go program gives when every situation holds, without the run. The flows are about the
 * panel (the steps, the checks page, "Ready to go live", the papers); the real run on the program is golive-go.test.ts's, and each template's own tests run every situation.
 * It names the program that is here (its file's digest), as a real run does, so the gate's "the check ran on this program" holds; without the program the gate refuses.
 */
export const passingHandCheck: NonNullable<PanelConfig["handCheck"]> = async (kind, settingsFile) => {
  const k = KINDS[kind];
  const checked = k.validateSettings(JSON.parse(readFileSync(settingsFile, "utf8")));
  if (!k.papers || !checked.ok) return { ok: false, reason: "the stand-in hand check was given settings it cannot read" };
  const name = goRuntimeOf(join(new URL("../../../templates/", import.meta.url).pathname, k.id === "stock-orders" || k.id === "bookings" || k.id === "orders" ? `commerce/${k.id}` : `education/${k.id}`))?.program ?? k.id;
  const program = goProgram(name);
  return { ok: true, summary: { held: 12, total: 12, checks: 48, failedTitles: [], ranOn: k.papers.policyDigest(checked.settings), ...(program.ok ? { program: { name, version: "stand-in", sha256: program.sha256 } } : {}) } };
};

export const EXAMPLE = new URL("../../../templates/commerce/bookings/clients/glow-salon.example/", import.meta.url).pathname;
export const CALENDAR_ID = "glowsalon@group.calendar.google.com";
export const SHARE_ADDRESS = "geometer-calendar@geometer-bookings.iam.gserviceaccount.com";
export const PHONE_ID = "100000000000001";
export const PASS = "a long enough passphrase";

export interface Boot {
  panel: RunningPanel;
  config: PanelConfig;
  dir: string;
  logs: string[];
  browser(): Browser;
  invite(role: Role): string;
  /** Make an account through a real invitation and return a signed-in browser. Accepts terms unless `o.skipTerms` is true. */
  account(handle: string, role: Role, language?: string, o?: { skipTerms?: boolean }): Promise<Browser>;
  addShop(id: string, o?: { ownerId?: string; ownerName?: string; ownerRole?: "builder" | "partner"; name?: string }): void;
  status(shop: string, status: unknown): void;
  /** B69: the shop's fingerprint key, as secrets/panel/person-keys/<shop> holds it. Made on first use. */
  personKey(shop: string): Buffer;
  standins?: RunningStandins;
  close(): Promise<void>;
}

export async function boot(change: Partial<PanelConfig> = {}, o: { standins?: boolean; mode?: "own" | "hosted"; key?: boolean; signing?: boolean } = {}): Promise<Boot> {
  const dir = mkdtempSync(join(tmpdir(), "geo-panel-"));
  const outside = mkdtempSync(join(tmpdir(), "geo-panel-keys-"));
  mkdirSync(join(dir, "shops"), { recursive: true });
  let standins: RunningStandins | undefined;
  if (o.standins) {
    const clock = fakeClock(NOW);
    standins = await startStandins({
      clock, fakes: { payments: createFakePayments(clock), calendar: createFakeCalendar(), messaging: createFakeMessaging(clock) }, razorpayWebhookSecret: "standin-rzp", whatsappAppSecret: "standin-wa",
      phoneNumberId: PHONE_ID, displayPhoneNumber: "+91 90000 11111", verifiedName: "Hosahalli Beauty", calendarId: CALENDAR_ID,
    }, { port: 0 });
  }
  const dataKeyFile = o.key || o.mode === "hosted" ? join(outside, "data.key") : undefined;
  if (dataKeyFile) { writeFileSync(dataKeyFile, randomBytes(32).toString("hex"), { mode: 0o600 }); chmodSync(dataKeyFile, 0o600); }
  let signingKeyFile: string | undefined;
  if (o.signing) {
    signingKeyFile = join(outside, "report-key.pem");
    writeFileSync(signingKeyFile, generateKeyPairSync("ed25519").privateKey.export({ type: "pkcs8", format: "pem" }), { mode: 0o600 });
    chmodSync(signingKeyFile, 0o600);
  }
  const config: PanelConfig = {
    serverDir: dir, mode: o.mode ?? "own", host: "127.0.0.1", port: 0, trustProxy: false, templatesDir: new URL("../../../templates/", import.meta.url).pathname, staleMinutes: 30, now: () => NOW,
    calendarShareAddress: SHARE_ADDRESS, ...(dataKeyFile ? { dataKeyFile } : {}), ...(signingKeyFile ? { signingKeyFile } : {}), personKeysDir: join(outside, "person-keys"),
    ...(standins ? { guardUrl: standins.url } : {}), handCheck: passingHandCheck, ...change,
  };
  const logs: string[] = [];
  const panel = await startPanel(config, { log: (l) => logs.push(l) });
  const boot: Boot = {
    panel, config, dir, logs, standins,
    browser: () => new Browser(panel.url),
    invite(role) { return makeInviteLink({ ...config, port: panel.port }, role, "test"); },
    async account(handle, role, language = "en", o = {}) {
      const b = new Browser(panel.url);
      const link = boot.invite(role);
      const path = new URL(link).pathname;
      const page = await b.get(path);
      const token = tokenOf(page.text);
      const done = await b.req("POST", "/join", { _csrf: token, token: path.slice("/join/".length), name: handle.toUpperCase(), handle, passphrase: PASS, language });
      if (done.status !== 303) throw new Error(`could not make ${handle}: ${done.status} ${done.text.slice(0, 200)}`);
      if (!o.skipTerms) {
        const accept = await b.post("/terms/accept", { acceptedBy: handle.toUpperCase(), agree: "yes", next: "/setup" }, "/terms");
        if (accept.status !== 303) throw new Error(`could not accept terms for ${handle}: ${accept.status} ${accept.text.slice(0, 200)}`);
      }
      return b;
    },
    addShop(id, s = {}) {
      const shop = join(dir, "shops", id);
      mkdirSync(shop, { recursive: true });
      cpSync(join(EXAMPLE, "settings.json"), join(shop, "settings.json"));
      cpSync(join(EXAMPLE, "pathway.lock"), join(shop, "pathway.lock"));
      writeFileSync(join(shop, "runtime.json"), JSON.stringify({ mode: "live", tickSeconds: 30, services: { payments: {}, calendar: { calendarId: CALENDAR_ID }, messaging: { phoneNumberId: PHONE_ID }, timeoutMs: 20000 } }));
      if (s.name) {
        const settings = JSON.parse(readFileSync(join(shop, "settings.json"), "utf8"));
        settings.name = s.name;
        writeFileSync(join(shop, "settings.json"), JSON.stringify(settings));
      }
      if (s.ownerId) writeFileSync(join(shop, "owner.json"), JSON.stringify({ schema: 1, accountId: s.ownerId, accountName: s.ownerName ?? "Divya", role: s.ownerRole ?? "partner", createdAt: "2026-11-01T10:00:00Z", template: "bookings" }));
    },
    personKey(shop) {
      const file = join(outside, "person-keys", shop);
      if (!existsSync(file)) { mkdirSync(join(outside, "person-keys"), { recursive: true }); writeFileSync(file, randomBytes(32).toString("hex"), { mode: 0o600 }); }
      return Buffer.from(readFileSync(file, "utf8").trim(), "hex");
    },
    status(shop, status) {
      mkdirSync(join(dir, "status"), { recursive: true });
      writeFileSync(join(dir, "status", `${shop}.json`), typeof status === "string" ? status : JSON.stringify(status));
    },
    async close() { await panel.close(); await standins?.close(); },
  };
  return boot;
}

export const tokenOf = (text: string): string => {
  const m = /name="_csrf" value="([^"]+)"/u.exec(text);
  if (!m) throw new Error(`no form token on the page: ${text.slice(0, 300)}`);
  return m[1];
};

export interface Reply { status: number; text: string; /** The page's text with HTML escapes undone, to look for a sentence that has an apostrophe in it. */ plain: string; headers: Headers; location?: string; cookies: string[] }

export class Browser {
  jar = new Map<string, string>();
  base: string;
  headers: Record<string, string> = {};
  constructor(base: string) { this.base = base; }
  async req(method: "GET" | "POST", path: string, form?: Record<string, string>, extra: Record<string, string> = {}): Promise<Reply> {
    const cookie = [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
    const res = await fetch(this.base + path, {
      method, redirect: "manual",
      headers: { ...(cookie ? { cookie } : {}), ...(form ? { "content-type": "application/x-www-form-urlencoded" } : {}), ...this.headers, ...extra },
      ...(form ? { body: new URLSearchParams(form).toString() } : {}),
    });
    const cookies = res.headers.getSetCookie();
    for (const c of cookies) {
      const [pair, ...attrs] = c.split(";");
      const eq = pair.indexOf("=");
      const name = pair.slice(0, eq).trim();
      if (attrs.some((a) => /^\s*Max-Age=0\s*$/iu.test(a))) this.jar.delete(name); else this.jar.set(name, pair.slice(eq + 1).trim());
    }
    const text = await res.text();
    return { status: res.status, text, plain: text.replace(/&#39;/gu, "'").replace(/&quot;/gu, '"').replace(/&lt;/gu, "<").replace(/&gt;/gu, ">").replace(/&amp;/gu, "&"), headers: res.headers, location: res.headers.get("location") ?? undefined, cookies };
  }
  get(path: string, extra: Record<string, string> = {}) { return this.req("GET", path, undefined, extra); }
  /** GET a file (a download): the bytes, not text. */
  async bytes(path: string): Promise<{ status: number; body: Buffer; headers: Headers }> {
    const cookie = [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
    const res = await fetch(this.base + path, { redirect: "manual", headers: { ...(cookie ? { cookie } : {}), ...this.headers } });
    return { status: res.status, body: Buffer.from(await res.arrayBuffer()), headers: res.headers };
  }
  /** POST a form carrying the token found on `from` (a page of this panel that has a form). */
  async post(path: string, form: Record<string, string>, from: string = path): Promise<Reply> {
    const token = tokenOf((await this.get(from)).text);
    return this.req("POST", path, { _csrf: token, ...form });
  }
}

/** The papers the panel made for a shop, read through its own store (they are sealed there when the panel has a data key). */
export function papers(b: Boot, shop: string) {
  return createDocuments(openStores(b.config).store);
}

/** The id of an account made through `account()`, from the panel's own store. */
export function accountIdOf(b: Boot, handle: string): string {
  const found = createAccounts(openStores(b.config).store).byHandle(handle);
  if (!found) throw new Error(`no account ${handle}`);
  return found.id;
}
