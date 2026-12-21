// Deterministic JSON-Schema to GBNF grammar compiler (llama.cpp format), zero dependencies.
//
// Local small language models (1.5B-4B via llama.cpp / Ollama / vLLM) drift on JSON syntax, quote escaping, and closed
// enum IDs when decoded unconstrained. Compiling the template's existing JSON Schema into a GBNF grammar enforces
// syntactic and enum validity at the token edge and fixes object property ordering so jump-forward literal splicing
// emits deterministic keys ("{\"kind\":", ",\"serviceId\":", ...) without wasting model forward passes.
//
// Supported JSON Schema subset (covering Bookings' intentSchema, Directory's TypedSearch, and shop talk schemas):
//   - objects with fixed property ordering (required + optional properties, additionalProperties: false)
//   - enums (string, number, integer, boolean, null) and const literals
//   - primitive types: string, integer, number, boolean, null
//   - arrays (typed items and generic arrays)
//   - nullable / multi-type unions: type: ["string", "null"], type: ["integer", "null"]
//   - anyOf / oneOf unions

type Schema = Record<string, unknown>;

type Primitive = "ws" | "string" | "integer" | "number" | "boolean" | "null" | "value" | "object" | "array";

const PRIMITIVE_ORDER: readonly Primitive[] = ["ws", "string", "integer", "number", "boolean", "null", "value", "object", "array"];

const PRIMITIVE_RULES: Record<Primitive, string> = {
  ws: `ws ::= [ \\t\\n]*`,
  string: `string ::= "\\"" ([^"\\\\\\x7F\\x00-\\x1F] | "\\\\" (["\\\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F]))* "\\""`,
  integer: `integer ::= ("-"? ([0-9] | [1-9] [0-9]*))`,
  number: `number ::= ("-"? ([0-9] | [1-9] [0-9]*)) ("." [0-9]+)? ([eE] [-+]? [0-9]+)?`,
  boolean: `boolean ::= ("true" | "false")`,
  null: `null ::= "null"`,
  value: `value ::= object | array | string | number | boolean | null`,
  object: `object ::= "{" ws (string ":" ws value ("," ws string ":" ws value)*)? "}"`,
  array: `array ::= "[" ws (value ("," ws value)*)? "]"`,
};

const isObj = (v: unknown): v is Schema => typeof v === "object" && v !== null && !Array.isArray(v);

/** Escape a literal string as a GBNF double-quoted terminal. */
export function gbnfLiteral(s: string): string {
  let out = '"';
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    const code = s.charCodeAt(i);
    if (ch === "\\") out += "\\\\";
    else if (ch === '"') out += '\\"';
    else if (ch === "\n") out += "\\n";
    else if (ch === "\r") out += "\\r";
    else if (ch === "\t") out += "\\t";
    else if (code < 0x20 || code === 0x7f) out += `\\x${code.toString(16).toUpperCase().padStart(2, "0")}`;
    else out += ch;
  }
  return out + '"';
}

/** Encode a JSON primitive value (string, number, boolean, null) as a GBNF literal terminal. */
function jsonValueToGbnf(v: unknown): string {
  if (v === null || typeof v === "boolean" || typeof v === "number" || typeof v === "string") {
    return gbnfLiteral(JSON.stringify(v));
  }
  throw new Error(`GBNF enum/const only supports JSON primitive values, got ${typeof v}`);
}

/** Sanitize a schema path segment into a valid GBNF identifier ([a-z0-9-]+). */
function sanitizeName(name: string): string {
  const cleaned = name.toLowerCase().replace(/[^a-z0-9]+/gu, "-").replace(/^-+|-+$/gu, "");
  return cleaned || "rule";
}

class Compiler {
  private readonly rules: [string, string][] = [];
  private readonly ruleNames = new Set<string>(PRIMITIVE_ORDER);
  private readonly primitives = new Set<Primitive>();

  private use(p: Primitive): Primitive {
    this.primitives.add(p);
    if (p === "value") {
      this.use("object");
      this.use("array");
      this.use("string");
      this.use("number");
      this.use("boolean");
      this.use("null");
    } else if (p === "object" || p === "array") {
      this.use("ws");
      this.use("value");
      if (p === "object") this.use("string");
    }
    return p;
  }

  private reserveName(base: string): string {
    if (base === "root") return "root";
    const stem = sanitizeName(base);
    if (!this.ruleNames.has(stem)) {
      this.ruleNames.add(stem);
      return stem;
    }
    let n = 2;
    while (this.ruleNames.has(`${stem}-${n}`)) n++;
    const name = `${stem}-${n}`;
    this.ruleNames.add(name);
    return name;
  }

  private define(name: string, expr: string): string {
    this.rules.push([name, expr]);
    return name;
  }

  compile(schema: Schema): string {
    if (!isObj(schema)) throw new Error("JSON schema must be an object");
    const rootExpr = this.expr(schema, "root", true);
    const out: string[] = [`root ::= ${rootExpr}`];
    for (const [name, expr] of this.rules) out.push(`${name} ::= ${expr}`);
    for (const p of PRIMITIVE_ORDER) {
      if (this.primitives.has(p)) out.push(PRIMITIVE_RULES[p]);
    }
    return out.join("\n") + "\n";
  }

  private expr(schema: Schema, hint: string, isRoot = false): string {
    // 1. const
    if (Object.prototype.hasOwnProperty.call(schema, "const")) {
      return jsonValueToGbnf(schema.const);
    }

    // 2. enum
    if (Array.isArray(schema.enum)) {
      if (schema.enum.length === 0) throw new Error(`GBNF schema "${hint}" has an empty enum`);
      const parts = schema.enum.map(jsonValueToGbnf);
      return parts.length === 1 ? parts[0] : `(${parts.join(" | ")})`;
    }

    // 3. anyOf / oneOf
    const union = Array.isArray(schema.anyOf) ? schema.anyOf : Array.isArray(schema.oneOf) ? schema.oneOf : undefined;
    if (union) {
      if (union.length === 0) throw new Error(`GBNF schema "${hint}" has an empty anyOf/oneOf`);
      const alts = union.map((branch, idx) => {
        if (!isObj(branch)) throw new Error(`GBNF schema "${hint}" union branch ${idx} must be an object`);
        return this.subExpr(branch, `${hint}-alt-${idx}`);
      });
      return alts.length === 1 ? alts[0] : isRoot ? alts.join(" | ") : `(${alts.join(" | ")})`;
    }

    // 4. type array union (e.g. ["string", "null"], ["integer", "null"])
    if (Array.isArray(schema.type)) {
      if (schema.type.length === 0) throw new Error(`GBNF schema "${hint}" has an empty type list`);
      const alts = schema.type.map((t, idx) => {
        if (typeof t !== "string") throw new Error(`GBNF schema "${hint}" type entry ${idx} must be a string`);
        if (t === "null") return this.use("null");
        const narrowed: Schema = { ...schema, type: t };
        return this.subExpr(narrowed, `${hint}-${t}`);
      });
      return alts.length === 1 ? alts[0] : isRoot ? alts.join(" | ") : `(${alts.join(" | ")})`;
    }

    // 5. single type (or inferred object/array)
    const t = typeof schema.type === "string"
      ? schema.type
      : isObj(schema.properties) ? "object"
      : isObj(schema.items) ? "array"
      : undefined;

    switch (t) {
      case "string": return this.use("string");
      case "integer": return this.use("integer");
      case "number": return this.use("number");
      case "boolean": return this.use("boolean");
      case "null": return this.use("null");
      case "array": return this.compileArray(schema, hint);
      case "object": return this.compileObject(schema, hint);
      case undefined: return this.use("value");
      default: throw new Error(`GBNF unsupported JSON schema type "${t}" at "${hint}"`);
    }
  }

  /** Compile a nested schema, naming compound expressions as their own rule so grammars stay flat and readable. */
  private subExpr(schema: Schema, hint: string): string {
    const e = this.expr(schema, hint, false);
    if (/^[a-z0-9-]+$/u.test(e) || (e.startsWith('"') && e.endsWith('"') && !e.includes(" | "))) {
      return e;
    }
    const name = this.reserveName(hint);
    return this.define(name, e);
  }

  private compileArray(schema: Schema, hint: string): string {
    if (!isObj(schema.items)) return this.use("array");
    this.use("ws");
    const itemRef = this.subExpr(schema.items, `${hint}-item`);
    return `"[" ws (${itemRef} ("," ws ${itemRef})*)? "]"`;
  }

  private compileObject(schema: Schema, hint: string): string {
    const props = isObj(schema.properties) ? schema.properties : undefined;
    if (!props) {
      if (schema.additionalProperties === false) {
        this.use("ws");
        return `"{" ws "}"`;
      }
      return this.use("object");
    }

    const propKeys = Object.keys(props);
    const reqList = Array.isArray(schema.required) ? schema.required.filter((k): k is string => typeof k === "string") : [];
    const reqSet = new Set(reqList);

    // Fixed property order: required keys first in required order, then optional keys in declared property order.
    const orderedReq: string[] = [];
    const seenReq = new Set<string>();
    for (const k of reqList) {
      if (!seenReq.has(k)) {
        seenReq.add(k);
        orderedReq.push(k);
      }
    }
    const orderedOpt = propKeys.filter((k) => !reqSet.has(k));

    this.use("ws");
    if (orderedReq.length === 0 && orderedOpt.length === 0) {
      return schema.additionalProperties === false ? `"{" ws "}"` : this.use("object");
    }

    const fieldRef = (key: string): string => {
      const sub = props[key];
      if (!isObj(sub)) return this.use("value");
      return this.subExpr(sub, `${hint}-${key}`);
    };

    const kv = (key: string): string => `${gbnfLiteral(JSON.stringify(key) + ":")} ws ${fieldRef(key)}`;

    if (orderedReq.length > 0) {
      const parts: string[] = [`"{" ws ${kv(orderedReq[0])}`];
      for (let i = 1; i < orderedReq.length; i++) {
        parts.push(`"," ws ${kv(orderedReq[i])}`);
      }
      for (const optKey of orderedOpt) {
        parts.push(`("," ws ${kv(optKey)})?`);
      }
      parts.push(`"}"`);
      return parts.join(" ");
    }

    // Zero required properties, one or more optional properties: chain tail rules so commas stay exact.
    let tailName = "";
    for (let i = orderedOpt.length - 1; i >= 0; i--) {
      const optKey = orderedOpt[i];
      const item = kv(optKey);
      const expr = tailName ? `${item} ("," ws ${tailName})? | ${tailName}` : item;
      tailName = this.define(this.reserveName(`${hint}-opt-${i}`), expr);
    }
    return `"{" ws (${tailName})? "}"`;
  }
}

/**
 * Compile a JSON Schema object into a deterministic llama.cpp GBNF grammar string.
 * Property order is fixed (required keys in order, then optional keys) so jump-forward literal keys stay deterministic.
 */
export function jsonSchemaToGbnf(schema: Record<string, unknown>): string {
  return new Compiler().compile(schema);
}
