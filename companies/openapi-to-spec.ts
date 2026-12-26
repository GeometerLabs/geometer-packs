// From an OpenAPI file to a Guard limits spec, with a person in the middle.
//
//   node companies/openapi-to-spec.ts draft <openapi.json|openapi.yaml> --out draft.json
//        Reads the API (JSON or YAML) and writes a DRAFT: every call it finds, and suggested rules and limits for the calls that look consequential, each with a
//        "review" note and blanks (numbers, thresholds) that only you can fill. A draft is not a Guard spec and Guard cannot load it. It also writes
//        accept.template.json: the same suggestions, all switched off, with the blanks empty.
//   node companies/openapi-to-spec.ts build --draft draft.json --accept accept.json --out spec.json
//        Writes a Guard limits spec from the parts you kept in your accept file, then compiles it with the real `geo-guard compile` and checks the
//        result with `geo-guard verify-bundle`. With no accept file, or with a blank left in a part you kept, it writes nothing.
//
// Zero dependencies (native JSON and lightweight YAML). The format Guard reads is monorepo/docs/guard-limits-spec.md.
import { mkdirSync, readFileSync, renameSync, writeFileSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { compileSpec, findGuard, NO_GUARD_REASON, verifyBundle } from "./guard-binary.ts";
import type { CompileSummary } from "./guard-binary.ts";
import { guardToml } from "./guard-config.ts";
import { UnreadableFile, isMoneyName, isNestedStringMoney, parseOpenApi, readOpenApi, sha256, snake, words } from "./openapi-read.ts";
import type { ApiOperation, ApiRead, Field, SecuritySchemeInfo } from "./openapi-read.ts";

type Json = null | boolean | number | string | Json[] | { [k: string]: Json };
type Obj = Record<string, any>;

// ---------------------------------------------------------------------------------------------------------------------------------------------
// The draft
// ---------------------------------------------------------------------------------------------------------------------------------------------

export interface Fill { name: string; required: boolean; help: string; default?: Json }
export type SuggestionKind = "argument_bound" | "call_bound_approval" | "at_most_once_effect" | "forbidden_call" | "spend" | "count";
export interface Suggestion {
  id: string;
  kind: SuggestionKind;
  operation: string;
  /** The call field this is about: the bounded field, the approval's amount, the spend limit's amount. */
  field?: string;
  /** For `at_most_once_effect`: the API's idempotency header, if the call declares one. */
  idempotency_header?: string;
  /**
   * For `argument_bound` on a query or path parameter: `"string"`. Such a value always reaches Guard as text, and Guard reads a bound only in the encoding the
   * rule declares (a JSON number unless it says `"string"`, ADR-0060), so the compiler refuses a number bound there. Written into the rule as it is.
   */
  encoding?: "string";
  review: string;
  fill: Fill[];
}
export interface DraftRoute {
  operation: string;
  method: string;
  path: string;
  operation_id?: string;
  summary?: string;
  /** What the call carries, by the names a Guard rule would use. */
  fields: { name: string; in: string; type: string; required: boolean; nested: boolean }[];
  consequential: boolean;
  why: string;
  review: string;
}
export interface Draft {
  draft: 1;
  status: string;
  source: { openapi: string; title: string; api_version: string; base_path: string; file_sha256: string };
  tool: string;
  routes: DraftRoute[];
  suggestions: Suggestion[];
  skipped: { where: string; why: string }[];
  /** Detected OpenAPI `components.securitySchemes` (omitted when none are declared). */
  security_schemes?: SecuritySchemeInfo[];
}

const DRAFT_STATUS = "A DRAFT for a person to review. It is not a Guard limits spec and Guard cannot load it. Nothing in it is in force until you keep parts of it in an accept file and build.";

// Words in an operation's name or path that make a call consequential, and the ones that make it destructive.
const CONSEQUENTIAL = new Set(["refund", "charge", "transfer", "delete", "cancel", "payout", "payment", "withdraw", "void", "capture", "debit", "credit", "remove", "terminate", "close"]);
const DESTRUCTIVE = new Set(["delete", "remove", "transfer", "payout", "withdraw", "terminate"]);

const tokens = (s: string) => snake(s).split("_").filter(Boolean);
const isIdName = (name: string): boolean => ["id", "ref", "reference", "key", "uuid"].includes(tokens(name).at(-1) ?? "");
const literalWords = (path: string) => path.split("/").filter((s) => s && !s.startsWith("{")).flatMap(words);

function moneyFields(op: ApiOperation): Field[] {
  return op.fields.filter((f) => f.numeric && f.in !== "path" && isMoneyName(f.name));
}

/** A money field the API's schema types as a string in a JSON body (`"amount": "500"` or nested `"amount": { "value": "500" }`). */
const stringBodyMoney = (f: Field): boolean => f.in === "body" && f.type === "string" && (f.nested ? isNestedStringMoney(f.name) : isMoneyName(f.name));

/** The money fields a bound can read: the numeric ones above, a money number in the path too, and a money string in the body. A path value or a string in the body is bounded only: this draft never holds or counts a call on it. */
function boundFields(op: ApiOperation): Field[] {
  return op.fields.filter((f) => (f.numeric && isMoneyName(f.name)) || stringBodyMoney(f));
}

/**
 * A query or path value is text on the wire, whatever its schema says, and a body field the schema types as a string is text too, so its bound reads text that spells
 * the number exactly (`"encoding": "string"`, Guard's ADR-0060). Without it Guard wants a JSON number.
 */
const readAsText = (f: Field): boolean => f.in === "query" || f.in === "path" || stringBodyMoney(f);

/** The one money field a hold or a spend limit can read: a top-level one, preferring `amount`. A nested one can be bounded but not held or counted. */
function primaryMoney(fields: Field[]): Field | undefined {
  const top = fields.filter((f) => !f.nested);
  return top.find((f) => f.name === "amount") ?? top[0];
}

function guessKeyFields(op: ApiOperation): { fields: string[]; basis: string } {
  const callable = op.fields.filter((f) => !f.nested);
  const byIdempotency = callable.filter((f) => f.in !== "path" && /idempot/iu.test(f.name));
  if (byIdempotency.length > 0) return { fields: byIdempotency.map((f) => f.name), basis: "an idempotency field the call carries" };
  const ids = callable.filter((f) => isIdName(f.name));
  const required = ids.filter((f) => f.required);
  const chosen = required.length > 0 ? required : ids;
  const where = [...new Set(chosen.map((f) => f.in))].map((w) => (w === "body" ? "body" : w === "path" ? "path" : "query")).join(" and ");
  return { fields: chosen.map((f) => f.name), basis: chosen.length > 0 ? `the ${where} field${chosen.length > 1 ? "s" : ""} that look like ids` : "" };
}

/** The part of a bound's review note that explains the text encoding, by where the field travels. */
function textNote(f: Field, name: string): string {
  if (f.in === "body") {
    return ` "${f.name}" is typed as a string in the API's schema, so it travels as text inside the JSON body ("500", not 500). The bound is written with "encoding": "string": Guard then takes only text that spells the number exactly (no "+", no leading zero, no spaces, no exponent, and no fraction where min and max are whole) and REFUSES a JSON number (500 without quotes), even one in range. Check that your agent sends this field as text. If the API also accepts a bare number, the agent's calls that use it will be refused: ask the API's owner, do not remove the encoding to make them pass. If the amounts have decimals ("12.50"), write min and max with decimals too. This draft does not hold or count a call on a text amount; it bounds it only.`;
  }
  return ` "${f.name}" is a ${f.in} parameter, so it always reaches Guard as text ("500"), whatever its schema says. The bound is written with "encoding": "string": Guard then takes only text that spells the number exactly (no "+", no leading zero, no spaces, no exponent, and no fraction where min and max are whole). Without it Guard would want a JSON number, which a ${f.in} parameter never is, so every ${name} call would be refused${f.in === "path" ? " (geo-guard compile refuses such a spec outright). A path value is bounded only: this draft does not hold or count a call on it" : " (geo-guard compile refuses such a spec outright when the call is made only by GET; for this call it cannot tell, so the draft writes the encoding for you)"}.`;
}

const q = (names: string[]) => names.map((n) => `"${n}"`).join(", ");

function suggestionsFor(op: ApiOperation, destructive: boolean): Suggestion[] {
  const out: Suggestion[] = [];
  const money = moneyFields(op);
  const main = primaryMoney(money);
  const name = op.operation;

  for (const f of boundFields(op)) {
    const apiLimits = [f.minimum !== undefined ? `minimum ${f.minimum}` : "", f.maximum !== undefined ? `maximum ${f.maximum}` : ""].filter(Boolean).join(", ");
    const text = readAsText(f);
    out.push({
      id: `${name}-${f.name.replaceAll(".", "-")}-bound`, kind: "argument_bound", operation: name, field: f.name, ...(text ? { encoding: "string" as const } : {}),
      review: `Refuses a ${name} call whose "${f.name}" is outside min..max, before it is sent. Fill in the highest amount ONE call may move, in the API's own units (cents, paise, whole currency: check its docs). Fill in min as well: 0 or 1 keeps zero and negative amounts out.${apiLimits ? ` The API's own schema says ${apiLimits}; that is the API's limit, not yours.` : ""}${f.nested ? ` "${f.name}" sits inside an object in the body. Guard can bound it, but cannot hold a call on it or count it in a limit.` : ""}${text ? textNote(f, name) : ""} A call with no "${f.name}" is refused, never passed.`,
      fill: [
        { name: "min", required: true, help: "The lowest amount one call may carry, as a string, for example \"1\"." },
        { name: "max", required: true, help: "The highest amount one call may carry, as a string, for example \"50000\"." },
        { name: "unit", required: false, help: "A word for the record, for example \"cents\"." },
      ],
    });
  }
  if (main) {
    out.push({
      id: `${name}-needs-approval`, kind: "call_bound_approval", operation: name, field: main.name,
      review: `Holds a ${name} call whose "${main.name}" is above the threshold, until a named person approves THAT exact call. The agent sends the identical call again after the approval. Fill in the threshold. It must be below the bound's max, or no call can ever be held.`,
      fill: [
        { name: "threshold", required: true, help: "Amounts above this wait for a person, as a string, for example \"10000\"." },
        { name: "unit", required: false, help: "A word for the record, for example \"cents\"." },
      ],
    });
  }

  const key = guessKeyFields(op);
  const header = op.idempotencyHeaders[0];
  const partial = main && !key.fields.some((k) => isMoneyName(k));
  out.push({
    id: `${name}-once`, kind: "at_most_once_effect", operation: name, ...(header ? { idempotency_header: header } : {}),
    review: [
      `Money moves, or the action happens, at most once for the same action. "The same action" is decided by the fields in key_fields.`,
      key.fields.length > 0 ? `Guessed from ${key.basis}: ${q(key.fields)}. Check the guess against how your API names things.` : `No field looked like an id for this call, so nothing is guessed: fill in key_fields.`,
      partial ? `Two different ${name} calls with the same key fields count as the same action, and the second is refused (409). If several partial amounts against one id are normal, choose fields that tell them apart.` : "",
      header ? `The call declares the ${header} header, so Guard sends its own key in it and replaces any key the agent sent.` : `No idempotency header is declared for this call, so Guard cannot ask the API to ignore a repeat.`,
      `If a reply is lost, Guard does not send the call again: it holds it for a person, who checks with the API whether it happened. Guard repeats an uncertain call by itself only when the spec says the API keeps its keys (retry_safe), and this draft never says that.`,
    ].filter(Boolean).join(" "),
    fill: [{ name: "key_fields", required: true, help: "The call's fields that make two calls 'the same action' (path, query or top-level body names).", ...(key.fields.length > 0 ? { default: key.fields } : {}) }],
  });

  if (destructive) {
    out.push({
      id: `${name}-forbidden`, kind: "forbidden_call", operation: name,
      review: `Always refused, whatever the call says. Keep this if your agent should never make this call. Keep the route as well, so the refusal names this rule; a route you leave out is refused as "unlisted" instead.`,
      fill: [],
    });
  }

  if (main) {
    out.push({
      id: `${name}-spend-per-day`, kind: "spend", operation: name, field: main.name,
      review: `Caps the total "${main.name}" that ${name} calls may move in a window (a day by default). A call that would take the total over the cap is refused before it is sent. Days start at midnight UTC (05:30 in India). It counts only calls that go through this Guard. Fill in the cap.`,
      fill: [
        { name: "cap", required: true, help: "The most that may be moved in one window, as a string, for example \"200000\"." },
        { name: "window_seconds", required: false, help: "The window in seconds. 86400 is a day.", default: 86400 },
        { name: "scope", required: false, help: "Field names that get a counter each, for example [\"customer_id\"]. Empty: one counter for everything.", default: [] },
      ],
    });
  }
  out.push({
    id: `${name}-count-per-day`, kind: "count", operation: name,
    review: `Caps how many ${name} calls may go through in a window (a day by default). The cap is a whole number. It counts only calls that go through this Guard. Fill in the cap.`,
    fill: [
      { name: "cap", required: true, help: "The most calls in one window, as a whole number, for example 100." },
      { name: "window_seconds", required: false, help: "The window in seconds. 86400 is a day.", default: 86400 },
      { name: "scope", required: false, help: "Field names that get a counter each, for example [\"customer_id\"]. Empty: one counter for everything.", default: [] },
    ],
  });
  return out;
}

function classify(op: ApiOperation): { consequential: boolean; destructive: boolean; why: string } {
  if (op.method === "GET") return { consequential: false, destructive: false, why: "a read" };
  const money = [...moneyFields(op), ...op.fields.filter(stringBodyMoney)].map((f) => f.name);
  const named = [...new Set([...words(op.operationId ?? ""), ...words(op.operation), ...literalWords(op.path)].filter((w) => CONSEQUENTIAL.has(w)))];
  const reasons = [
    op.method === "DELETE" ? "it removes something" : "",
    money.length > 0 ? `it carries a money field (${money.join(", ")})` : "",
    named.length > 0 ? `its name says ${named.join(", ")}` : "",
  ].filter(Boolean);
  const destructive = op.method === "DELETE" || named.some((w) => DESTRUCTIVE.has(w));
  return reasons.length > 0 ? { consequential: true, destructive, why: `${op.method}: ${reasons.join("; ")}` } : { consequential: false, destructive: false, why: `${op.method}, but nothing in it looked like money or a destructive action` };
}

export function makeDraft(read: ApiRead, o: { tool: string; fileSha256: string }): Draft {
  const routes: DraftRoute[] = [];
  const suggestions: Suggestion[] = [];
  for (const op of read.operations) {
    const c = classify(op);
    const review = c.consequential
      ? `Looks consequential: ${c.why}. Keep the route if the agent must make this call, then look at the suggestions for it. A route you leave out is refused as unlisted.${op.notes.length > 0 ? ` Could not read: ${op.notes.join("; ")}.` : ""}`
      : op.method === "GET"
        ? `A read. Keep the route if the agent needs to look this up; reads get no rules unless you add them by hand.${op.notes.length > 0 ? ` Could not read: ${op.notes.join("; ")}.` : ""}`
        : `Changes something, but ${c.why}. Read it yourself before keeping it: a kept route with no rule is let through as it is.${op.notes.length > 0 ? ` Could not read: ${op.notes.join("; ")}.` : ""}`;
    routes.push({
      operation: op.operation, method: op.method, path: op.path, ...(op.operationId ? { operation_id: op.operationId } : {}), ...(op.summary ? { summary: op.summary } : {}),
      fields: op.fields.map((f) => ({ name: f.name, in: f.in, type: f.type, required: f.required, nested: f.nested })),
      consequential: c.consequential, why: c.why, review,
    });
    if (c.consequential) suggestions.push(...suggestionsFor(op, c.destructive));
  }
  return {
    draft: 1,
    status: DRAFT_STATUS,
    source: { openapi: read.openapi, title: read.title, api_version: read.apiVersion, base_path: read.basePath, file_sha256: o.fileSha256 },
    tool: o.tool,
    routes,
    suggestions,
    skipped: read.skipped,
    ...(read.securitySchemes && read.securitySchemes.length > 0 ? { security_schemes: read.securitySchemes } : {}),
  };
}

export function draftFromText(text: string, o: { tool?: string; basePath?: string } = {}): Draft {
  const doc = parseOpenApi(text);
  const read = readOpenApi(doc, o.basePath !== undefined ? { basePath: o.basePath } : {});
  const tool = o.tool ?? (read.title.toLowerCase().replace(/[^a-z0-9]+/gu, "-").replace(/^-+|-+$/gu, "") || "api");
  if (!ID.test(tool)) throw new UsageError(`The tool name ${JSON.stringify(tool)} is not a Guard id (letters, digits and . _ : / @ + -, starting with a letter or digit). Pass --tool.`);
  return makeDraft(read, { tool, fileSha256: sha256(text) });
}

// ---------------------------------------------------------------------------------------------------------------------------------------------
// The accept file
// ---------------------------------------------------------------------------------------------------------------------------------------------

/** Every suggestion switched off, every blank empty, the review notes beside them. The reviewer saves a filled copy under another name and builds from that. */
export function acceptTemplate(draft: Draft, draftSha256: string): Obj {
  const suggestions: Obj = {};
  for (const s of draft.suggestions) {
    suggestions[s.id] = { _review: s.review, keep: false };
    for (const f of s.fill) suggestions[s.id][f.name] = f.default ?? null;
  }
  return {
    accept: 1,
    _help: "Copy this file to accept.json and fill it in. Set \"keep\": true on a suggestion to keep it, and fill every blank (null) in the ones you keep. Set a route to true to list it. Anything left false is dropped. Fields that start with _ are notes and are ignored.",
    draft_sha256: draftSha256,
    reviewed_by: null,
    tenant: null,
    name: null,
    version: 1,
    approval_ttl_seconds: 3600,
    routes: Object.fromEntries(draft.routes.map((r) => [r.operation, false])),
    _routes: Object.fromEntries(draft.routes.map((r) => [r.operation, `${r.method} ${r.path}${r.consequential ? " (consequential)" : ""}`])),
    _forbid: "Any call you list here (it must also be a kept route) is always refused, and the refusal names a rule: <operation>-forbidden. For a call you want listed on purpose and never made.",
    forbid: [],
    suggestions,
  };
}

const ID = /^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$/u;
const AMOUNT = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]{1,6})?$/u;
const COUNT = /^[1-9][0-9]*$/u;

/** An exact decimal in millionths, so two amounts can be compared without rounding. */
function micro(s: string): bigint {
  const neg = s.startsWith("-");
  const [whole, frac = ""] = (neg ? s.slice(1) : s).split(".");
  const v = BigInt(whole!) * 1_000_000n + BigInt(frac.padEnd(6, "0"));
  return neg ? -v : v;
}

export class UsageError extends Error {}
/** The accept file cannot be turned into a spec. `problems` is every reason, each a sentence. */
export class Refusal extends Error {
  problems: string[];
  constructor(problems: string[]) { super(problems.join("\n")); this.problems = problems; }
}

const present = (v: unknown) => v !== undefined && v !== null && v !== "";

export interface Built {
  spec: Obj;
  kept: { routes: string[]; rules: string[]; limits: string[] };
  warnings: string[];
}

const HEADER_NAME = /^[A-Za-z0-9-]+$/u;

export interface NormalizedReceipt {
  v: 1;
  by_identity: string;
  by_id?: string;
  identity_field: string;
  identity_arg: string;
  status_field?: string;
  confirmed?: string[];
  pending?: string[];
  failed?: string[];
  ambiguous?: string[];
  page_cursor?: string;
}

function normalizeReceipt(id: string, raw: unknown, bad: (m: string) => void): NormalizedReceipt | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw !== "object" || Array.isArray(raw)) {
    bad(`${id}: "receipt" must be an object with path/by_identity and match_fields or identity_field/identity_arg.`);
    return undefined;
  }
  const r = raw as Obj;
  const allowed = new Set(["v", "method", "path", "by_identity", "by_id", "match_fields", "identity_field", "identity_arg", "status_field", "confirmed", "pending", "failed", "ambiguous", "page_cursor"]);
  for (const k of Object.keys(r)) {
    if (!allowed.has(k) && !k.startsWith("_")) bad(`${id}: receipt has unknown field "${k}".`);
  }
  if (r.v !== undefined && r.v !== 1) bad(`${id}: receipt.v must be 1.`);
  if (r.method !== undefined) {
    if (typeof r.method !== "string" || r.method.toUpperCase() !== "GET") {
      bad(`${id}: receipt.method must be "GET" (receipt lookups must be read-only).`);
    }
  }
  const byIdentity = r.by_identity ?? r.path;
  if (typeof byIdentity !== "string" || !byIdentity.startsWith("/")) {
    bad(`${id}: receipt path ("by_identity" or "path") must be a path template starting with "/".`);
  }
  if (r.by_id !== undefined && (typeof r.by_id !== "string" || !r.by_id.startsWith("/"))) {
    bad(`${id}: receipt.by_id must be a path template starting with "/".`);
  }
  let matchFields: string[] | undefined;
  if (r.match_fields !== undefined) {
    if (!Array.isArray(r.match_fields) || r.match_fields.length === 0 || r.match_fields.some((x) => typeof x !== "string" || x.trim() === "")) {
      bad(`${id}: receipt.match_fields must be a non-empty list of field names.`);
    } else {
      matchFields = r.match_fields as string[];
    }
  }
  const identityField = typeof r.identity_field === "string" && r.identity_field.trim() !== "" ? r.identity_field : matchFields?.[0];
  const identityArg = typeof r.identity_arg === "string" && r.identity_arg.trim() !== "" ? r.identity_arg : matchFields?.[0];
  if (!identityField || !identityArg) {
    bad(`${id}: receipt requires "match_fields" or both "identity_field" and "identity_arg".`);
  }
  const strList = (field: string): string[] | undefined => {
    const val = r[field];
    if (val === undefined) return undefined;
    if (!Array.isArray(val) || val.some((x) => typeof x !== "string" || x.trim() === "")) {
      bad(`${id}: receipt.${field} must be a list of non-empty strings.`);
      return undefined;
    }
    return val as string[];
  };
  const confirmed = strList("confirmed");
  const pending = strList("pending");
  const failed = strList("failed");
  const ambiguous = strList("ambiguous");
  if (r.status_field !== undefined && (typeof r.status_field !== "string" || r.status_field.trim() === "")) {
    bad(`${id}: receipt.status_field must be a non-empty string.`);
  }
  if (r.page_cursor !== undefined && (typeof r.page_cursor !== "string" || r.page_cursor.trim() === "")) {
    bad(`${id}: receipt.page_cursor must be a non-empty string.`);
  }
  if (typeof byIdentity !== "string" || !byIdentity.startsWith("/") || !identityField || !identityArg) return undefined;
  return {
    v: 1,
    by_identity: byIdentity,
    ...(typeof r.by_id === "string" ? { by_id: r.by_id } : {}),
    identity_field: identityField,
    identity_arg: identityArg,
    ...(typeof r.status_field === "string" ? { status_field: r.status_field } : {}),
    ...(confirmed ? { confirmed } : {}),
    ...(pending ? { pending } : {}),
    ...(failed ? { failed } : {}),
    ...(ambiguous ? { ambiguous } : {}),
    ...(typeof r.page_cursor === "string" ? { page_cursor: r.page_cursor } : {}),
  };
}

/** Turn what the reviewer kept into a Guard limits spec (schema 1). Every problem is collected, and nothing is built if there is one. */
export function specFromAccept(draft: Draft, accept: unknown, draftSha256: string): Built {
  const problems: string[] = [];
  const warnings: string[] = [];
  const bad = (m: string) => { problems.push(m); };
  if (!accept || typeof accept !== "object" || Array.isArray(accept)) throw new Refusal(["The accept file is not a JSON object."]);
  const a = accept as Obj;
  if (a.accept !== 1) bad('The accept file must say "accept": 1.');
  if (a.draft_sha256 !== draftSha256) bad(`The accept file was made for a different draft (it names ${String(a.draft_sha256)}, this draft is ${draftSha256}). The API file changed since: read the new draft, then make a new accept file.`);
  const known = new Set(["accept", "draft_sha256", "reviewed_by", "tenant", "name", "version", "approval_ttl_seconds", "routes", "forbid", "suggestions"]);
  for (const k of Object.keys(a)) if (!known.has(k) && !k.startsWith("_")) bad(`The accept file has a field this tool does not know: "${k}".`);

  const idField = (k: string, v: unknown, why: string) => { if (typeof v !== "string" || !ID.test(v)) bad(`"${k}" is ${present(v) ? JSON.stringify(v) : "empty"}: ${why}`); };
  if (!present(a.reviewed_by)) bad('"reviewed_by" is empty. Put the name of the person who reviewed these numbers; this tool will not choose one for you. Guard records the reviews under that name.');
  else idField("reviewed_by", a.reviewed_by, "it must be letters, digits and . _ : / @ + -.");
  if (!present(a.tenant)) bad('"tenant" is empty. It names your company or environment, and must match "tenant" in guard.toml.');
  else idField("tenant", a.tenant, "it must be letters, digits and . _ : / @ + -.");
  const name = present(a.name) ? a.name : `${a.tenant}-${draft.tool}`;
  if (present(a.name)) idField("name", a.name, "it must be letters, digits and . _ : / @ + -.");
  const version = a.version ?? 1;
  if (!Number.isInteger(version) || version < 1) bad('"version" must be a whole number, 1 or more. Raise it on every change.');
  if (a.approval_ttl_seconds !== undefined && (!Number.isInteger(a.approval_ttl_seconds) || a.approval_ttl_seconds < 60 || a.approval_ttl_seconds > 604_800)) bad('"approval_ttl_seconds" must be a whole number from 60 to 604800 (how long a held call waits for a person).');

  // routes (boolean, or an object `{ keep: boolean, retry_safe?, key_lifetime_seconds?, idempotency_header?, receipt? }`)
  const routeByName = new Map(draft.routes.map((r) => [r.operation, r]));
  const keptRoutes = new Set<string>();
  const routeIntentOverrides = new Map<string, Obj>();
  if (!a.routes || typeof a.routes !== "object" || Array.isArray(a.routes)) bad('"routes" must be an object of operation name to true or false.');
  else {
    for (const [k, v] of Object.entries(a.routes as Obj)) {
      if (!routeByName.has(k)) { bad(`"routes" names ${JSON.stringify(k)}, which is not in the draft.`); continue; }
      if (typeof v === "boolean") {
        if (v) keptRoutes.add(k);
      } else if (v && typeof v === "object" && !Array.isArray(v) && typeof (v as Obj).keep === "boolean") {
        const rv = v as Obj;
        const allowedRouteKeys = new Set(["keep", "retry_safe", "key_lifetime_seconds", "idempotency_header", "receipt"]);
        for (const rk of Object.keys(rv)) if (!allowedRouteKeys.has(rk) && !rk.startsWith("_")) bad(`routes.${k}: "${rk}" is not a known route option.`);
        if (rv.keep) {
          keptRoutes.add(k);
          routeIntentOverrides.set(k, rv);
        }
      } else {
        bad(`The route ${k} must be true or false (or an object with "keep": true or false).`);
        continue;
      }
    }
  }
  if (keptRoutes.size === 0) bad("No route is kept. Set the calls the agent may make to true under \"routes\".");

  // suggestions
  const byId = new Map(draft.suggestions.map((s) => [s.id, s]));
  const kept: { s: Suggestion; v: Obj }[] = [];
  if (!a.suggestions || typeof a.suggestions !== "object" || Array.isArray(a.suggestions)) bad('"suggestions" must be an object of suggestion id to its choices.');
  else {
    for (const [id, raw] of Object.entries(a.suggestions as Obj)) {
      const s = byId.get(id);
      if (!s) { bad(`"suggestions" names ${JSON.stringify(id)}, which is not in the draft.`); continue; }
      if (!raw || typeof raw !== "object" || Array.isArray(raw) || typeof (raw as Obj).keep !== "boolean") { bad(`${id}: it must be an object with "keep": true or false.`); continue; }
      const v = raw as Obj;
      const allowed = new Set(["keep", ...s.fill.map((f) => f.name), ...(s.kind === "at_most_once_effect" ? ["retry_safe", "key_lifetime_seconds", "receipt", "idempotency_header"] : [])]);
      for (const k of Object.keys(v)) if (!allowed.has(k) && !k.startsWith("_")) bad(`${id}: "${k}" is not one of its choices (${[...allowed].join(", ")}).`);
    }
    // in the draft's order, whatever order the accept file lists them in
    for (const s of draft.suggestions) { const v = (a.suggestions as Obj)[s.id]; if (v && typeof v === "object" && v.keep === true) kept.push({ s, v }); }
  }

  const route = (op: string) => routeByName.get(op)!;
  const fieldNames = (op: string, topOnly: boolean) => new Set(route(op).fields.filter((f) => !topOnly || !f.nested).map((f) => f.name));
  const rules: Obj[] = [];
  const limits: Obj[] = [];
  const intents: Obj[] = [];
  const keptIds = { rules: [] as string[], limits: [] as string[] };
  const maxOf = new Map<string, bigint>(); // operation|field -> the bound's max, to check the threshold against
  const thresholds: { id: string; key: string; value: bigint }[] = [];
  const unitOf = (id: string, field: string, v: Obj) => (present(v.unit) ? (typeof v.unit === "string" && v.unit.length <= 40 && !/[\u0000-\u001f]/u.test(v.unit) ? { units: { [field]: v.unit } } : (bad(`${id}: "unit" must be a short word.`), {})) : {});

  for (const { s, v } of kept) {
    if (!keptRoutes.has(s.operation)) { bad(`${s.id} is kept, but the route ${s.operation} is not. A rule on a call nobody can make protects nothing: keep the route or drop the rule.`); continue; }
    const need = (f: Fill) => { if (f.required && !present(v[f.name])) bad(`${s.id}: "${f.name}" is blank. ${f.help}`); return v[f.name]; };
    const amount = (f: string, label = f): string | undefined => {
      const raw = need(s.fill.find((x) => x.name === f)!);
      if (!present(raw)) return undefined;
      const text = typeof raw === "number" && Number.isSafeInteger(raw) ? String(raw) : raw;
      if (typeof text !== "string" || !AMOUNT.test(text)) { bad(`${s.id}: "${label}" is ${JSON.stringify(raw)}. Write an amount as a string of digits with an optional decimal point, for example "50000" or "12.50" (no exponent, no commas, at most six decimal places).`); return undefined; }
      return text;
    };
    if (s.kind === "argument_bound") {
      const min = amount("min"), max = amount("max");
      if (min !== undefined && max !== undefined && micro(min) > micro(max)) bad(`${s.id}: min ${min} is above max ${max}.`);
      if (max !== undefined) maxOf.set(`${s.operation}|${s.field}`, micro(max));
      rules.push({ id: s.id, kind: "argument_bound", operation: s.operation, field: s.field, ...(min !== undefined ? { min } : {}), ...(max !== undefined ? { max } : {}), ...unitOf(s.id, s.field!, v), ...(s.encoding ? { encoding: s.encoding } : {}) });
      keptIds.rules.push(s.id);
    } else if (s.kind === "call_bound_approval") {
      const threshold = amount("threshold");
      if (threshold !== undefined) thresholds.push({ id: s.id, key: `${s.operation}|${s.field}`, value: micro(threshold) });
      rules.push({ id: s.id, kind: "call_bound_approval", operation: s.operation, amount_field: s.field, ...(threshold !== undefined ? { threshold } : {}), ...unitOf(s.id, s.field!, v) });
      keptIds.rules.push(s.id);
    } else if (s.kind === "at_most_once_effect") {
      const raw = need(s.fill[0]!);
      const names = fieldNames(s.operation, true);
      const routeExtra = routeIntentOverrides.get(s.operation);
      const retrySafe = v.retry_safe !== undefined ? v.retry_safe : routeExtra?.retry_safe;
      const keyLifetime = v.key_lifetime_seconds !== undefined ? v.key_lifetime_seconds : routeExtra?.key_lifetime_seconds;
      const rawHeader = v.idempotency_header !== undefined ? v.idempotency_header : (routeExtra?.idempotency_header ?? s.idempotency_header);
      const rawReceipt = v.receipt !== undefined ? v.receipt : routeExtra?.receipt;

      let idempotencyHeader: string | undefined;
      if (rawHeader !== undefined && rawHeader !== null && rawHeader !== "") {
        if (typeof rawHeader !== "string" || !HEADER_NAME.test(rawHeader)) bad(`${s.id}: "idempotency_header" is ${JSON.stringify(rawHeader)}, which is not a valid HTTP header name.`);
        else idempotencyHeader = rawHeader;
      }
      if (retrySafe !== undefined && typeof retrySafe !== "boolean") {
        bad(`${s.id}: "retry_safe" must be true or false.`);
      }
      if (keyLifetime !== undefined && (!Number.isInteger(keyLifetime) || (keyLifetime as number) < 1)) {
        bad(`${s.id}: "key_lifetime_seconds" must be a whole number above zero.`);
      }
      if ((retrySafe === true || keyLifetime !== undefined) && !idempotencyHeader) {
        bad(`${s.id}: retry_safe and key_lifetime_seconds require an idempotency_header.`);
      }
      if (retrySafe === true && keyLifetime === undefined) {
        warnings.push(`${s.id} sets retry_safe=true without key_lifetime_seconds; confirm how long the API keeps idempotency keys and set key_lifetime_seconds.`);
      }
      const receipt = normalizeReceipt(s.id, rawReceipt, bad);

      if (present(raw)) {
        if (!Array.isArray(raw) || raw.length === 0 || raw.some((k) => typeof k !== "string")) bad(`${s.id}: "key_fields" must be a list of field names.`);
        else {
          const missing = (raw as string[]).filter((k) => !names.has(k));
          if (missing.length > 0) bad(`${s.id}: key_fields names ${missing.map((m) => JSON.stringify(m)).join(", ")}, which ${route(s.operation).operation} does not carry. It carries: ${[...names].join(", ") || "nothing a rule can read"}.`);
          else {
            intents.push({
              operation: s.operation,
              key_fields: raw,
              ...(idempotencyHeader ? { idempotency_header: idempotencyHeader, derive_key: true } : {}),
              ...(retrySafe === true ? { retry_safe: true } : {}),
              ...(typeof keyLifetime === "number" ? { key_lifetime_seconds: keyLifetime } : {}),
              ...(receipt ? { receipt } : {}),
            });
          }
        }
      }
      rules.push({ id: s.id, kind: "at_most_once_effect", operation: s.operation });
      keptIds.rules.push(s.id);
    } else if (s.kind === "forbidden_call") {
      rules.push({ id: s.id, kind: "forbidden_call", operation: s.operation });
      keptIds.rules.push(s.id);
    } else {
      const cap = need(s.fill.find((x) => x.name === "cap")!);
      let capText: string | undefined;
      if (present(cap)) {
        const t = typeof cap === "number" && Number.isSafeInteger(cap) ? String(cap) : cap;
        if (s.kind === "count" && !(typeof t === "string" && COUNT.test(t))) bad(`${s.id}: "cap" is ${JSON.stringify(cap)}. A count cap is a whole number above zero.`);
        else if (s.kind === "spend" && !(typeof t === "string" && AMOUNT.test(t) && micro(t) > 0n)) bad(`${s.id}: "cap" is ${JSON.stringify(cap)}. Write it as a string above zero, for example "200000".`);
        else capText = t as string;
      }
      const window = present(v.window_seconds) ? v.window_seconds : 86_400;
      if (!Number.isInteger(window) || window < 1 || window > 31_622_400) bad(`${s.id}: "window_seconds" must be a whole number from 1 to 31622400.`);
      const scope = present(v.scope) ? v.scope : [];
      const top = fieldNames(s.operation, true);
      if (!Array.isArray(scope) || scope.some((k) => typeof k !== "string" || !top.has(k))) bad(`${s.id}: "scope" must be a list of fields ${s.operation} carries (${[...top].join(", ") || "none"}).`);
      limits.push({ id: s.id, kind: s.kind, operation: s.operation, ...(s.kind === "spend" ? { amount_field: s.field } : {}), scope, ...(capText !== undefined ? { cap: capText } : {}), window_seconds: window });
      keptIds.limits.push(s.id);
    }
  }
  for (const t of thresholds) {
    const max = maxOf.get(t.key);
    if (max !== undefined && t.value >= max) bad(`${t.id}: the threshold is not below the bound's max for the same field. A call above the max is refused before it can be held, so no call could ever wait for a person. Lower the threshold or raise the max.`);
  }
  // calls the reviewer marks off by name, whether or not the draft suggested a forbidden_call for them
  const forbid = a.forbid ?? [];
  if (!Array.isArray(forbid) || forbid.some((x) => typeof x !== "string")) bad('"forbid" must be a list of operation names.');
  else {
    for (const op of forbid as string[]) {
      if (!routeByName.has(op)) bad(`"forbid" names ${JSON.stringify(op)}, which is not in the draft.`);
      else if (!keptRoutes.has(op)) bad(`"forbid" names ${JSON.stringify(op)}, but that route is not kept. A route you leave out is already refused as unlisted; keep it as well if you want the refusal to name a rule.`);
      else if (!rules.some((r) => r.id === `${op}-forbidden`)) { rules.push({ id: `${op}-forbidden`, kind: "forbidden_call", operation: op }); keptIds.rules.push(`${op}-forbidden`); }
    }
  }
  for (const [op, rv] of routeIntentOverrides) {
    const hasIntentOption = rv.retry_safe !== undefined || rv.key_lifetime_seconds !== undefined || rv.receipt !== undefined || rv.idempotency_header !== undefined;
    if (hasIntentOption && !rules.some((x) => x.operation === op && x.kind === "at_most_once_effect")) {
      bad(`routes.${op}: retry_safe, key_lifetime_seconds, and receipt require keeping the ${op}-once (at_most_once_effect) rule.`);
    }
  }
  if (rules.length === 0) bad("No rule is kept. Guard will not run a bundle with no reviewed rule. Keep at least one suggestion (set \"keep\": true and fill its blanks).");
  for (const op of keptRoutes) {
    const r = route(op);
    if (r.consequential && !rules.some((x) => x.operation === op) && !limits.some((x) => x.operation === op)) warnings.push(`${op} (${r.method} ${r.path}) looks consequential and is kept with no rule or limit on it, so Guard lets it through as it is.`);
    if (rules.some((x) => x.operation === op && x.kind === "forbidden_call") && rules.some((x) => x.operation === op && x.kind !== "forbidden_call")) warnings.push(`${op} is forbidden and also has other rules; the other rules never matter, because every call is refused first.`);
  }
  if (problems.length > 0) throw new Refusal(problems);

  const order = { argument_bound: 0, call_bound_approval: 1, at_most_once_effect: 2, forbidden_call: 3 } as Record<string, number>;
  const spec: Obj = {
    schema: 1, tenant: a.tenant, tool: draft.tool, name, version, reviewed_by: a.reviewed_by,
    ...(a.approval_ttl_seconds !== undefined ? { approval_ttl_seconds: a.approval_ttl_seconds } : {}),
    routes: draft.routes.filter((r) => keptRoutes.has(r.operation)).map((r) => ({ method: r.method, path: r.path, operation: r.operation })),
    rules: [...rules].sort((x, y) => (order[x.kind] ?? 9) - (order[y.kind] ?? 9) || 0),
    limits, intents, fail_policy: [],
  };
  return { spec, kept: { routes: [...keptRoutes], rules: keptIds.rules, limits: keptIds.limits }, warnings };
}

// ---------------------------------------------------------------------------------------------------------------------------------------------
// OpenAPI diff
// ---------------------------------------------------------------------------------------------------------------------------------------------

export interface DiffRouteChange {
  operation: string;
  method: string;
  path: string;
  consequential: boolean;
  why?: string;
}

export interface DiffMoneyFieldChange {
  operation: string;
  method: string;
  path: string;
  field: string;
  change: "added" | "removed" | "changed";
  old?: { in: string; type: string; nested: boolean; encoding: "number" | "string" };
  new?: { in: string; type: string; nested: boolean; encoding: "number" | "string" };
}

export interface DiffIdempotencyChange {
  operation: string;
  method: string;
  path: string;
  old_headers: string[];
  new_headers: string[];
}

export interface OpenApiDiff {
  old_title: string;
  new_title: string;
  old_draft_sha256: string;
  new_draft_sha256: string;
  draft_hash_invalidated: boolean;
  accept_invalidated?: boolean;
  consequential_drift: boolean;
  added_routes: DiffRouteChange[];
  added_consequential_routes: DiffRouteChange[];
  removed_routes: DiffRouteChange[];
  changed_money_fields: DiffMoneyFieldChange[];
  changed_idempotency_headers: DiffIdempotencyChange[];
  changed_security_schemes: { old: SecuritySchemeInfo[]; new: SecuritySchemeInfo[] } | null;
}

function moneyFieldSignature(op: ApiOperation): Map<string, { in: string; type: string; nested: boolean; encoding: "number" | "string" }> {
  const m = new Map<string, { in: string; type: string; nested: boolean; encoding: "number" | "string" }>();
  for (const f of boundFields(op)) {
    m.set(f.name, { in: f.in, type: f.type, nested: f.nested, encoding: readAsText(f) ? "string" : "number" });
  }
  return m;
}

/** Compare two OpenAPI 3.x JSON/YAML texts and report consequential drift, money-field changes, idempotency-header changes, and draft hash invalidation. */
export function diffOpenApi(
  oldText: string,
  newText: string,
  o: { tool?: string; basePath?: string; accept?: unknown } = {},
): OpenApiDiff {
  const oldDoc = parseOpenApi(oldText);
  const newDoc = parseOpenApi(newText);
  const oldRead = readOpenApi(oldDoc, o.basePath !== undefined ? { basePath: o.basePath } : {});
  const newRead = readOpenApi(newDoc, o.basePath !== undefined ? { basePath: o.basePath } : {});
  const tool = o.tool ?? (oldRead.title.toLowerCase().replace(/[^a-z0-9]+/gu, "-").replace(/^-+|-+$/gu, "") || "api");
  const oldDraft = makeDraft(oldRead, { tool, fileSha256: sha256(oldText) });
  const newDraft = makeDraft(newRead, { tool, fileSha256: sha256(newText) });
  const oldDraftSha = sha256(json(oldDraft));
  const newDraftSha = sha256(json(newDraft));

  const oldRouteMap = new Map(oldDraft.routes.map((r) => [`${r.method} ${r.path}`, r]));
  const newRouteMap = new Map(newDraft.routes.map((r) => [`${r.method} ${r.path}`, r]));
  const oldOpMap = new Map(oldRead.operations.map((op) => [`${op.method} ${op.path}`, op]));
  const newOpMap = new Map(newRead.operations.map((op) => [`${op.method} ${op.path}`, op]));

  const addedRoutes: DiffRouteChange[] = [];
  for (const [k, r] of newRouteMap) {
    if (!oldRouteMap.has(k)) {
      addedRoutes.push({ operation: r.operation, method: r.method, path: r.path, consequential: r.consequential, why: r.why });
    }
  }
  const addedConsequentialRoutes = addedRoutes.filter((r) => r.consequential);

  const removedRoutes: DiffRouteChange[] = [];
  for (const [k, r] of oldRouteMap) {
    if (!newRouteMap.has(k)) {
      removedRoutes.push({ operation: r.operation, method: r.method, path: r.path, consequential: r.consequential });
    }
  }

  const changedMoneyFields: DiffMoneyFieldChange[] = [];
  const changedIdempotencyHeaders: DiffIdempotencyChange[] = [];

  for (const [k, oldOp] of oldOpMap) {
    const newOp = newOpMap.get(k);
    if (!newOp) continue;
    const oldMoney = moneyFieldSignature(oldOp);
    const newMoney = moneyFieldSignature(newOp);
    const allFields = [...new Set([...oldMoney.keys(), ...newMoney.keys()])].sort();
    for (const field of allFields) {
      const a = oldMoney.get(field);
      const b = newMoney.get(field);
      if (!a && b) {
        changedMoneyFields.push({ operation: newOp.operation, method: newOp.method, path: newOp.path, field, change: "added", new: b });
      } else if (a && !b) {
        changedMoneyFields.push({ operation: newOp.operation, method: newOp.method, path: newOp.path, field, change: "removed", old: a });
      } else if (a && b && (a.in !== b.in || a.type !== b.type || a.nested !== b.nested || a.encoding !== b.encoding)) {
        changedMoneyFields.push({ operation: newOp.operation, method: newOp.method, path: newOp.path, field, change: "changed", old: a, new: b });
      }
    }
    const oldHdrs = [...oldOp.idempotencyHeaders].sort();
    const newHdrs = [...newOp.idempotencyHeaders].sort();
    if (JSON.stringify(oldHdrs) !== JSON.stringify(newHdrs)) {
      changedIdempotencyHeaders.push({ operation: newOp.operation, method: newOp.method, path: newOp.path, old_headers: oldHdrs, new_headers: newHdrs });
    }
  }

  const oldSec = oldRead.securitySchemes ?? [];
  const newSec = newRead.securitySchemes ?? [];
  const changedSecurity = JSON.stringify(oldSec) !== JSON.stringify(newSec) ? { old: oldSec, new: newSec } : null;

  const draftHashInvalidated = oldDraftSha !== newDraftSha;
  let acceptInvalidated: boolean | undefined;
  if (o.accept && typeof o.accept === "object" && !Array.isArray(o.accept)) {
    acceptInvalidated = (o.accept as Obj).draft_sha256 !== newDraftSha;
  }

  const consequentialDrift =
    addedConsequentialRoutes.length > 0 ||
    removedRoutes.length > 0 ||
    changedMoneyFields.length > 0 ||
    changedIdempotencyHeaders.length > 0;

  return {
    old_title: oldRead.title,
    new_title: newRead.title,
    old_draft_sha256: oldDraftSha,
    new_draft_sha256: newDraftSha,
    draft_hash_invalidated: draftHashInvalidated,
    ...(acceptInvalidated !== undefined ? { accept_invalidated: acceptInvalidated } : {}),
    consequential_drift: consequentialDrift,
    added_routes: addedRoutes,
    added_consequential_routes: addedConsequentialRoutes,
    removed_routes: removedRoutes,
    changed_money_fields: changedMoneyFields,
    changed_idempotency_headers: changedIdempotencyHeaders,
    changed_security_schemes: changedSecurity,
  };
}

export function formatOpenApiDiff(d: OpenApiDiff): string {
  const lines: string[] = [];
  lines.push(`OpenAPI diff: ${d.old_title || "(old)"} -> ${d.new_title || "(new)"}`);
  lines.push(`Consequential drift: ${d.consequential_drift ? "YES (re-review required)" : "NO"}`);
  lines.push(`Draft hash invalidated: ${d.draft_hash_invalidated ? `YES (${d.old_draft_sha256} -> ${d.new_draft_sha256})` : "NO"}`);
  if (d.accept_invalidated !== undefined) {
    lines.push(`Existing accept.json invalidated: ${d.accept_invalidated ? "YES (re-run draft and review)" : "NO"}`);
  }
  if (d.added_consequential_routes.length > 0) {
    lines.push(`Added consequential routes (${d.added_consequential_routes.length}):`);
    for (const r of d.added_consequential_routes) lines.push(`  + ${r.method} ${r.path} (${r.operation}) — ${r.why ?? "consequential"}`);
  }
  const nonConseqAdded = d.added_routes.filter((r) => !r.consequential);
  if (nonConseqAdded.length > 0) {
    lines.push(`Added non-consequential routes (${nonConseqAdded.length}):`);
    for (const r of nonConseqAdded) lines.push(`  + ${r.method} ${r.path} (${r.operation})`);
  }
  if (d.removed_routes.length > 0) {
    lines.push(`Removed routes (${d.removed_routes.length}):`);
    for (const r of d.removed_routes) lines.push(`  - ${r.method} ${r.path} (${r.operation})${r.consequential ? " [consequential]" : ""}`);
  }
  if (d.changed_money_fields.length > 0) {
    lines.push(`Changed money fields (${d.changed_money_fields.length}):`);
    for (const c of d.changed_money_fields) {
      const from = c.old ? `${c.old.in}:${c.old.type}(encoding=${c.old.encoding})` : "none";
      const to = c.new ? `${c.new.in}:${c.new.type}(encoding=${c.new.encoding})` : "none";
      lines.push(`  ~ ${c.method} ${c.path} (${c.operation}) field "${c.field}": ${from} -> ${to}`);
    }
  }
  if (d.changed_idempotency_headers.length > 0) {
    lines.push(`Changed idempotency headers (${d.changed_idempotency_headers.length}):`);
    for (const h of d.changed_idempotency_headers) {
      lines.push(`  ~ ${h.method} ${h.path} (${h.operation}): [${h.old_headers.join(", ")}] -> [${h.new_headers.join(", ")}]`);
    }
  }
  if (d.changed_security_schemes) {
    lines.push(`Security schemes changed: [${d.changed_security_schemes.old.map((s) => `${s.name}:${s.type}`).join(", ")}] -> [${d.changed_security_schemes.new.map((s) => `${s.name}:${s.type}`).join(", ")}]`);
  }
  return `${lines.join("\n")}\n`;
}

// ---------------------------------------------------------------------------------------------------------------------------------------------
// The command line
// ---------------------------------------------------------------------------------------------------------------------------------------------

export interface Io { out(line: string): void; err(line: string): void }
const stdio: Io = { out: (l) => console.log(l), err: (l) => console.error(l) };

const USAGE = `Usage:
  node companies/openapi-to-spec.ts draft <openapi.json|openapi.yaml> --out draft.json [--tool NAME] [--base-path /v1] [--accept-template accept.template.json]
  node companies/accept-draft.ts --draft draft.json --out accept.json --tenant T --reviewed-by ID --keep-route ... --keep-rule ... [--interactive]
  node companies/openapi-to-spec.ts build --draft draft.json --accept accept.json --out spec.json [--bundle bundle.json]
        [--guard-toml guard.toml --upstream host:443 [--listen 127.0.0.1:8080] [--agent-id NAME] [--plain-http] [--force]] [--no-compile]
  node companies/openapi-to-spec.ts diff <old-openapi> <new-openapi> [--accept accept.json] [--tool NAME] [--base-path /v1] [--json]
  node companies/approvals-inbox.ts --guard-url http://127.0.0.1:9090 [--listen 127.0.0.1:8787]

  draft   reads the API (JSON or YAML) and writes a DRAFT with suggested rules (not a Guard spec), plus a template for your accept file.
  build   writes a Guard limits spec from the parts you kept, compiles it with geo-guard, and verifies the result.
  diff    compares two OpenAPI 3.x specs and exits 2 if consequential drift is detected (0 otherwise).

Exit codes: 0 done; 1 refused (the accept file, or Guard's compiler); 2 used wrongly, no accept file, or consequential diff drift; 3 the spec was written but not compiled (no geo-guard found).`;

function writeAtomic(path: string, text: string) {
  mkdirSync(dirname(path), { recursive: true });
  const tmp = `${path}.${process.pid}.tmp`;
  writeFileSync(tmp, text);
  renameSync(tmp, path);
}
const json = (v: unknown) => `${JSON.stringify(v, null, 2)}\n`;
const readText = (path: string, what: string) => {
  try { return readFileSync(path, "utf8"); } catch { throw new UsageError(`Cannot read ${what} at ${path}.`); }
};

function summaryLines(s: CompileSummary): string[] {
  const lines = [`Guard compiled it: ${s.rules} rules, ${s.limits} limits, ${s.routes} routes, digest ${s.digest}`, `Tripwires: passed ${s.tripwires.passed} of ${s.tripwires.of}.`];
  if (s.tripwires.not_self_testable_items.length > 0) {
    lines.push(`Guard cannot test these without writing (read them; they are part of what you are told was not covered):`);
    for (const i of s.tripwires.not_self_testable_items) lines.push(`  - ${i.item}: ${i.why}`);
  }
  if (s.needs_provider_coordination.length > 0) {
    lines.push(`Only the API itself can settle these:`);
    for (const i of s.needs_provider_coordination) lines.push(`  - ${i}`);
  }
  lines.push(`reviewed_by is the spec's own word; the compiler cannot know a person looked at the numbers.`);
  return lines;
}

export function main(argv: string[], io: Io = stdio): number {
  try {
    const [command, ...rest] = argv;
    if (command === "draft") return runDraft(rest, io);
    if (command === "build") return runBuild(rest, io);
    if (command === "diff") return runDiff(rest, io);
    io.err(USAGE);
    return 2;
  } catch (e) {
    if (e instanceof Refusal) { io.err("Refused. Nothing was built.\n" + e.problems.map((p) => `  - ${p}`).join("\n")); return 1; }
    if (e instanceof UsageError || e instanceof UnreadableFile) { io.err(e.message); return 2; }
    throw e;
  }
}

function runDiff(args: string[], io: Io): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      json: { type: "boolean" },
      accept: { type: "string" },
      tool: { type: "string" },
      "base-path": { type: "string" },
    },
  });
  if (positionals.length !== 2) { io.err(USAGE); return 2; }
  const oldText = readText(positionals[0]!, "the old OpenAPI file");
  const newText = readText(positionals[1]!, "the new OpenAPI file");
  let accept: unknown;
  if (values.accept) {
    const acceptText = readText(values.accept, "the accept file");
    try { accept = JSON.parse(acceptText); } catch { throw new UsageError(`${values.accept} is not JSON.`); }
  }
  const diff = diffOpenApi(oldText, newText, {
    ...(values.tool ? { tool: values.tool } : {}),
    ...(values["base-path"] !== undefined ? { basePath: values["base-path"] } : {}),
    ...(accept !== undefined ? { accept } : {}),
  });
  if (values.json) io.out(json(diff).trimEnd());
  else io.out(formatOpenApiDiff(diff).trimEnd());
  return diff.consequential_drift ? 2 : 0;
}

function runDraft(args: string[], io: Io): number {
  const { values, positionals } = parseArgs({ args, allowPositionals: true, options: { out: { type: "string" }, tool: { type: "string" }, "base-path": { type: "string" }, "accept-template": { type: "string" } } });
  if (positionals.length !== 1 || !values.out) { io.err(USAGE); return 2; }
  const text = readText(positionals[0]!, "the OpenAPI file");
  const draft = draftFromText(text, { ...(values.tool ? { tool: values.tool } : {}), ...(values["base-path"] !== undefined ? { basePath: values["base-path"] } : {}) });
  const draftText = json(draft);
  const out = resolve(values.out);
  const template = resolve(values["accept-template"] ?? join(dirname(out), "accept.template.json"));
  writeAtomic(out, draftText);
  writeAtomic(template, json(acceptTemplate(draft, sha256(draftText))));
  const consequential = draft.routes.filter((r) => r.consequential);
  io.out(`Read ${draft.source.title || positionals[0]} (OpenAPI ${draft.source.openapi}): ${draft.routes.length} calls, ${consequential.length} look consequential, ${draft.suggestions.length} suggestions, ${draft.skipped.length} skipped.`);
  io.out(`Wrote the draft:  ${out}`);
  io.out(`Wrote the accept template:  ${template}`);
  for (const s of draft.skipped) io.out(`  skipped ${s.where}: ${s.why}`);
  io.out(`This is a DRAFT. Read every "review" note. Then copy the template to accept.json, switch on what you keep, fill the blanks, and run build.`);
  return 0;
}

function runBuild(args: string[], io: Io): number {
  const { values } = parseArgs({ args, options: { draft: { type: "string" }, accept: { type: "string" }, out: { type: "string" }, bundle: { type: "string" }, "guard-toml": { type: "string" }, upstream: { type: "string" }, "plain-http": { type: "boolean" }, listen: { type: "string" }, "agent-id": { type: "string" }, force: { type: "boolean" }, "no-compile": { type: "boolean" } } });
  if (!values.accept) {
    io.err("Refused: no --accept file. This tool writes a spec only from a file in which you list what you kept.\nRun `draft` to get accept.template.json, fill it in, and pass it as --accept.");
    return 2;
  }
  if (!values.draft || !values.out) { io.err(USAGE); return 2; }
  const draftText = readText(values.draft, "the draft");
  const acceptText = readText(values.accept, "the accept file");
  let draft: Draft, accept: unknown;
  try { draft = JSON.parse(draftText) as Draft; } catch { throw new UsageError(`${values.draft} is not JSON.`); }
  if (draft.draft !== 1) throw new UsageError(`${values.draft} is not a draft this tool wrote.`);
  try { accept = JSON.parse(acceptText); } catch { throw new UsageError(`${values.accept} is not JSON.`); }

  const built = specFromAccept(draft, accept, sha256(draftText));
  const out = resolve(values.out);
  writeAtomic(out, json(built.spec));
  io.out(`Kept ${built.kept.routes.length} routes, ${built.kept.rules.length} rules, ${built.kept.limits.length} limits.`);
  for (const w of built.warnings) io.out(`Warning: ${w}`);
  io.out(`Wrote the spec:  ${out}`);
  if (values["no-compile"]) { io.out("Not compiled (--no-compile)."); return 0; }

  const bin = findGuard();
  if (!bin) { io.err(`The spec was written but NOT compiled or checked: ${NO_GUARD_REASON}. Run \`geo-guard compile --spec ${out} --out bundle.json\` where Guard is installed.`); return 3; }
  const bundle = resolve(values.bundle ?? join(dirname(out), "bundle.json"));
  mkdirSync(dirname(bundle), { recursive: true }); // geo-guard writes the file but does not make the folder
  const c = compileSpec(bin, out, bundle);
  if (!c.ok) { io.err("Guard's compiler refused the spec:\n" + c.problems.map((p) => `  ${p}`).join("\n")); return 1; }
  for (const l of summaryLines(c.summary)) io.out(l);
  io.out(`Wrote the bundle:  ${bundle}`);

  let config: string | undefined;
  if (values["guard-toml"]) {
    if (!values.upstream) throw new UsageError("--guard-toml needs --upstream host:port (where the API is, for example api.example.com:443).");
    config = resolve(values["guard-toml"]);
    if (existsSync(config) && !values.force) throw new UsageError(`${config} exists; it may hold your real credentials' hashes. Not overwritten (use --force to replace it).`);
    const approvalOperations = [...new Set((built.spec.rules as Obj[]).filter((r) => r.kind === "call_bound_approval").map((r) => r.operation as string))];
    writeAtomic(config, guardToml({ tenant: built.spec.tenant, tool: built.spec.tool, deployment: built.spec.name, upstream: values.upstream, tls: !values["plain-http"], bundleDigest: c.summary.digest, agents: [{ id: values["agent-id"] ?? "agent", sha256: "0".repeat(64) }], approvalOperations, ...(draft.security_schemes ? { securitySchemes: draft.security_schemes } : {}), ...(values.listen ? { paths: { listen: values.listen } } : {}) }));
    io.out(`Wrote a starter guard.toml:  ${config}  (credential hashes are all zeros: put real ones in, see README)`);
  }
  const v = verifyBundle(bin, bundle, config);
  if (!v.ok) { io.err("verify-bundle refused:\n" + v.problems.map((p) => `  ${p}`).join("\n")); return 1; }
  io.out(`verify-bundle: ${v.lines[0] ?? "ok"}${config ? " (checked against guard.toml)" : " (no guard.toml given, so tenant and tool were not compared)"}`);
  io.out(`Put this digest in guard.toml as bundle_digest: ${c.summary.digest}`);
  return 0;
}

if (import.meta.main) process.exit(main(process.argv.slice(2)));
