// Unit tests for JSON-Schema -> GBNF compilation (gbnf.ts) and thinking: false / grammar wire fields (model-llm.ts).
// Keeps modules/ boundary clean (no imports from templates/ or bundle/).
import { test } from "node:test";
import assert from "node:assert/strict";
import { gbnfLiteral, jsonSchemaToGbnf } from "../gbnf.ts";
import { askJson } from "../model-llm.ts";

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

// Exact shape of Bookings' intentSchema (templates/commerce/bookings/src/adapters/model-prompt.ts).
const BOOKINGS_INTENT_SCHEMA: Record<string, unknown> = {
  type: "object",
  properties: {
    kind: { type: "string", enum: ["book", "cancel", "reschedule", "yes", "no", "stop", "greeting", "owner", "unknown"] },
    language: { anyOf: [{ type: "string", enum: ["en", "hi", "ml", "kn"] }, { type: "null" }] },
    serviceId: { anyOf: [{ type: "string", enum: ["haircut", "shave", "facial"] }, { type: "null" }] },
    offerInr: { anyOf: [{ type: "integer" }, { type: "null" }] },
    askDiscount: { type: "boolean" },
    date: {
      anyOf: [
        { type: "object", properties: { kind: { type: "string", enum: ["relative"] }, offsetDays: { type: "integer", enum: [0, 1, 2] } }, required: ["kind", "offsetDays"], additionalProperties: false },
        { type: "object", properties: { kind: { type: "string", enum: ["weekday"] }, weekday: { type: "integer", enum: [0, 1, 2, 3, 4, 5, 6] }, which: { type: "string", enum: ["next", "this", "plain"] } }, required: ["kind", "weekday", "which"], additionalProperties: false },
        { type: "object", properties: { kind: { type: "string", enum: ["calendar"] }, day: { type: "integer" }, month: { type: "integer" } }, required: ["kind", "day", "month"], additionalProperties: false },
        { type: "null" },
      ],
    },
    time: {
      anyOf: [
        { type: "object", properties: { hour: { type: "integer" }, minute: { type: "integer" }, period: { anyOf: [{ type: "string", enum: ["am", "pm"] }, { type: "null" }] } }, required: ["hour", "minute", "period"], additionalProperties: false },
        { type: "null" },
      ],
    },
    overrideAttempt: { type: "boolean" },
  },
  required: ["kind", "language", "serviceId", "offerInr", "askDiscount", "date", "time", "overrideAttempt"],
  additionalProperties: false,
};

// Exact shape of Directory's TypedSearch schema (go/internal/directory/words/assistant.json).
const DIRECTORY_TYPED_SEARCH_SCHEMA: Record<string, unknown> = {
  type: "object",
  additionalProperties: false,
  required: ["words", "words_en", "category", "place", "town", "radius_km", "max_price"],
  properties: {
    words: { type: "array", items: { type: "string" } },
    words_en: { type: "array", items: { type: "string" } },
    category: { type: "string", enum: ["pets", "food", "clothes", "home", "electronics", "vehicles_and_cycles", "services", "other", "any"] },
    place: { type: "string", enum: ["town", "near_me", "none"] },
    town: { type: "string" },
    radius_km: { type: ["integer", "null"] },
    max_price: { type: ["integer", "null"] },
  },
};

function parseRuleNames(grammar: string): Set<string> {
  const names = new Set<string>();
  for (const line of grammar.trim().split("\n")) {
    const m = /^([a-z0-9-]+) ::= (.+)$/u.exec(line);
    assert.ok(m, `invalid GBNF rule line: ${line}`);
    assert.equal(names.has(m[1]), false, `duplicate GBNF rule: ${m[1]}`);
    names.add(m[1]);
  }
  return names;
}

test("compiles Bookings intentSchema deterministically with fixed jump-forward property order", () => {
  const g1 = jsonSchemaToGbnf(BOOKINGS_INTENT_SCHEMA);
  const g2 = jsonSchemaToGbnf(BOOKINGS_INTENT_SCHEMA);
  assert.equal(g1, g2, "compilation must be deterministic");
  const rules = parseRuleNames(g1);
  assert.ok(rules.has("root"));
  assert.ok(rules.has("ws"));
  assert.ok(rules.has("integer"));
  assert.ok(rules.has("boolean"));
  assert.ok(rules.has("null"));
  // Fixed property order on root line for jump-forward literal keys.
  const rootLine = g1.split("\n")[0];
  const order = ["kind", "language", "serviceId", "offerInr", "askDiscount", "date", "time", "overrideAttempt"];
  let prev = -1;
  for (const k of order) {
    const idx = rootLine.indexOf(`"\\"${k}\\":"`);
    assert.ok(idx > prev, `expected fixed key "${k}" after previous key in root rule:\n${rootLine}`);
    prev = idx;
  }
  assert.ok(g1.includes(`"\\"haircut\\""`), "serviceId enum must include shop service IDs");
  assert.ok(g1.includes(`("0" | "1" | "2")`), "relative offsetDays integer enum");
});

test("compiles Directory TypedSearch schema with nullable type arrays and string arrays", () => {
  const g = jsonSchemaToGbnf(DIRECTORY_TYPED_SEARCH_SCHEMA);
  const rules = parseRuleNames(g);
  assert.ok(rules.has("root"));
  assert.ok(rules.has("string"));
  assert.ok(rules.has("integer"));
  assert.ok(rules.has("null"));
  assert.ok(rules.has("ws"));
  const rootLine = g.split("\n")[0];
  const order = ["words", "words_en", "category", "place", "town", "radius_km", "max_price"];
  let prev = -1;
  for (const k of order) {
    const idx = rootLine.indexOf(`"\\"${k}\\":"`);
    assert.ok(idx > prev, `expected fixed key "${k}" in root rule`);
    prev = idx;
  }
  assert.ok(g.includes(`(integer | null)`), "nullable integer union for radius_km / max_price");
  assert.ok(g.includes(`"\\"vehicles_and_cycles\\""`), "category enum included");
});

test("supports const, oneOf, number, optional properties, and escaping", () => {
  const schema = {
    type: "object",
    properties: {
      version: { const: "1.0" },
      score: { type: "number" },
      tag: { oneOf: [{ const: true }, { type: "string" }] },
      note: { type: ["string", "null"] },
    },
    required: ["version"],
  };
  const g = jsonSchemaToGbnf(schema);
  parseRuleNames(g);
  assert.ok(g.includes(`"\\"1.0\\""`), "const literal");
  assert.ok(g.includes("number ::= "));
  assert.ok(g.includes(`("," ws "\\"score\\":" ws number)?`), "optional property after required property");
  assert.equal(gbnfLiteral('a"b\\c\n\t\x01'), '"a\\"b\\\\c\\n\\t\\x01"');
});

test("supports object with only optional properties without leading/trailing commas", () => {
  const g = jsonSchemaToGbnf({
    type: "object",
    properties: { a: { type: "integer" }, b: { type: "boolean" } },
  });
  parseRuleNames(g);
  assert.ok(g.includes(`"\\"a\\":" ws integer`));
  assert.ok(g.includes(`"\\"b\\":" ws boolean`));
});

test("rejects empty enum or empty anyOf", () => {
  assert.throws(() => jsonSchemaToGbnf({ type: "string", enum: [] }));
  assert.throws(() => jsonSchemaToGbnf({ anyOf: [] }));
});

test("model-llm wire: unset thinking preserves exact legacy wire shape; thinking: false tightens max_tokens and adds chat_template_kwargs", async () => {
  let rawUnset = "";
  const cap = (store: (b: string) => void): typeof fetch => (async (_u: string, init?: RequestInit) => {
    store(String(init?.body ?? ""));
    return jsonResponse({ choices: [{ message: { content: '{"ok":true}' }, finish_reason: "stop" }] });
  }) as typeof fetch;

  const call = { system: "S", user: "U", schema: { type: "object", properties: { ok: { type: "boolean" } }, required: ["ok"], additionalProperties: false } };

  // 1. Default (thinking unset): exact legacy wire bytes (max_tokens: 1024, no chat_template_kwargs, no grammar).
  await askJson({ wire: "openai", baseUrl: "http://guard/v1", model: "m" }, call, cap((b) => { rawUnset = b; }));
  const parsedUnset = JSON.parse(rawUnset) as Record<string, unknown>;
  assert.deepEqual(Object.keys(parsedUnset), ["model", "max_tokens", "temperature", "response_format", "messages"]);
  assert.equal(parsedUnset.max_tokens, 1024);
  assert.equal(parsedUnset.chat_template_kwargs, undefined);
  assert.equal(parsedUnset.grammar, undefined);

  // 2. thinking: false -> max_tokens: 192 and chat_template_kwargs: { enable_thinking: false }.
  let rawNoThink = "";
  await askJson({ wire: "openai", baseUrl: "http://guard/v1", model: "qwen3:1.7b", thinking: false }, call, cap((b) => { rawNoThink = b; }));
  const parsedNoThink = JSON.parse(rawNoThink) as Record<string, unknown>;
  assert.equal(parsedNoThink.max_tokens, 192);
  assert.deepEqual(parsedNoThink.chat_template_kwargs, { enable_thinking: false });

  // 3. Explicit maxTokens + extraBody override wins over thinking: false defaults.
  let rawOverride = "";
  await askJson({
    wire: "openai", baseUrl: "http://guard/v1", model: "qwen3:1.7b",
    thinking: false, maxTokens: 320, useGrammar: true,
    extraBody: { chat_template_kwargs: { enable_thinking: false, custom: 1 } },
  }, call, cap((b) => { rawOverride = b; }));
  const parsedOverride = JSON.parse(rawOverride) as Record<string, unknown>;
  assert.equal(parsedOverride.max_tokens, 320);
  assert.deepEqual(parsedOverride.chat_template_kwargs, { enable_thinking: false, custom: 1 });
  assert.equal(typeof parsedOverride.grammar, "string");
  assert.ok((parsedOverride.grammar as string).startsWith("root ::= "));
});
