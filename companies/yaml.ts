// Zero-dependency lightweight YAML 1.2 subset parser for OpenAPI 3.x documents.
// Supports indentation-based mappings and sequences, flow objects/arrays, single/double quoted strings,
// block scalars (|, |-, |+, >, >-, >+), comments, booleans/numbers/null, and basic anchors/aliases (&a / *a).
// Refuses custom executable tags (!!js/...) and arbitrary non-YAML input cleanly.

export class YamlParseError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "YamlParseError";
  }
}

interface Line {
  num: number;
  indent: number;
  text: string;
}

/** Strip inline comments (# ...) outside single or double quotes. */
function stripComment(s: string): string {
  let inSingle = false;
  let inDouble = false;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (inSingle) {
      if (ch === "'") {
        if (s[i + 1] === "'") i++;
        else inSingle = false;
      }
    } else if (inDouble) {
      if (ch === "\\") i++;
      else if (ch === '"') inDouble = false;
    } else if (ch === "'") {
      inSingle = true;
    } else if (ch === '"') {
      inDouble = true;
    } else if (ch === "#" && (i === 0 || /\s/u.test(s[i - 1]))) {
      return s.slice(0, i).trimEnd();
    }
  }
  return s.trimEnd();
}

/** Find the colon separating a YAML mapping key from its value, outside quotes and flow brackets. */
function findKeyColon(s: string): number {
  let inSingle = false;
  let inDouble = false;
  let depth = 0;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (inSingle) {
      if (ch === "'") {
        if (s[i + 1] === "'") i++;
        else inSingle = false;
      }
    } else if (inDouble) {
      if (ch === "\\") i++;
      else if (ch === '"') inDouble = false;
    } else if (ch === "'") {
      inSingle = true;
    } else if (ch === '"') {
      inDouble = true;
    } else if (ch === "[" || ch === "{") {
      depth++;
    } else if (ch === "]" || ch === "}") {
      depth = Math.max(0, depth - 1);
    } else if (ch === ":" && depth === 0) {
      const next = s[i + 1];
      if (next === undefined || next === " " || next === "\t") return i;
    }
  }
  return -1;
}

function unquoteDouble(raw: string, lineNum: number): string {
  let out = "";
  for (let i = 1; i < raw.length - 1; i++) {
    const ch = raw[i];
    if (ch !== "\\") { out += ch; continue; }
    i++;
    const esc = raw[i];
    if (esc === undefined) throw new YamlParseError(`Unterminated escape on line ${lineNum}.`);
    switch (esc) {
      case "n": out += "\n"; break;
      case "r": out += "\r"; break;
      case "t": out += "\t"; break;
      case '"': out += '"'; break;
      case "\\": out += "\\"; break;
      case "/": out += "/"; break;
      case "0": out += "\0"; break;
      case "u": {
        const hex = raw.slice(i + 1, i + 5);
        if (!/^[0-9a-fA-F]{4}$/u.test(hex)) throw new YamlParseError(`Bad unicode escape on line ${lineNum}.`);
        out += String.fromCharCode(parseInt(hex, 16));
        i += 4;
        break;
      }
      default: out += esc;
    }
  }
  return out;
}

function unquoteSingle(raw: string): string {
  return raw.slice(1, -1).replaceAll("''", "'");
}

function parseKey(raw: string, lineNum: number): string {
  const t = raw.trim();
  if (t.startsWith('"') && t.endsWith('"') && t.length >= 2) return unquoteDouble(t, lineNum);
  if (t.startsWith("'") && t.endsWith("'") && t.length >= 2) return unquoteSingle(t);
  return t;
}

/** Parse a YAML flow value ({...}, [...]) or scalar. */
function parseFlowOrScalar(raw: string, lineNum: number, anchors: Map<string, unknown>): unknown {
  const t = raw.trim();
  if (t === "" || t === "null" || t === "Null" || t === "NULL" || t === "~") return null;
  if (t.startsWith("!!")) throw new YamlParseError(`Unsupported YAML tag on line ${lineNum}.`);
  if (t.startsWith("*")) {
    const name = t.slice(1).trim();
    if (!anchors.has(name)) throw new YamlParseError(`Unknown YAML alias "*${name}" on line ${lineNum}.`);
    return structuredClone(anchors.get(name));
  }
  if (t.startsWith("&")) {
    const m = /^&([^\s]+)\s+([\s\S]+)$/u.exec(t);
    if (m) {
      const val = parseFlowOrScalar(m[2], lineNum, anchors);
      anchors.set(m[1], val);
      return val;
    }
  }
  if (t.startsWith('"')) {
    if (!t.endsWith('"') || t.length < 2) throw new YamlParseError(`Unterminated double-quoted string on line ${lineNum}.`);
    return unquoteDouble(t, lineNum);
  }
  if (t.startsWith("'")) {
    if (!t.endsWith("'") || t.length < 2) throw new YamlParseError(`Unterminated single-quoted string on line ${lineNum}.`);
    return unquoteSingle(t);
  }
  if (t.startsWith("[") || t.startsWith("{")) {
    return parseFlowCollection(t, lineNum, anchors);
  }
  if (t === "true" || t === "True" || t === "TRUE") return true;
  if (t === "false" || t === "False" || t === "FALSE") return false;
  if (/^[+-]?(?:0|[1-9]\d*)$/u.test(t)) return Number(t);
  if (/^[+-]?(?:0|[1-9]\d*)\.\d+(?:[eE][+-]?\d+)?$/u.test(t)) return Number(t);
  return t;
}

function splitFlowItems(inner: string, lineNum: number): string[] {
  const items: string[] = [];
  let cur = "";
  let inSingle = false;
  let inDouble = false;
  let depth = 0;
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i];
    if (inSingle) {
      cur += ch;
      if (ch === "'") {
        if (inner[i + 1] === "'") { cur += inner[++i]; }
        else inSingle = false;
      }
    } else if (inDouble) {
      cur += ch;
      if (ch === "\\" && i + 1 < inner.length) cur += inner[++i];
      else if (ch === '"') inDouble = false;
    } else if (ch === "'") {
      inSingle = true; cur += ch;
    } else if (ch === '"') {
      inDouble = true; cur += ch;
    } else if (ch === "[" || ch === "{") {
      depth++; cur += ch;
    } else if (ch === "]" || ch === "}") {
      depth--;
      if (depth < 0) throw new YamlParseError(`Unmatched closing bracket on line ${lineNum}.`);
      cur += ch;
    } else if (ch === "," && depth === 0) {
      items.push(cur.trim());
      cur = "";
    } else {
      cur += ch;
    }
  }
  if (inSingle || inDouble || depth !== 0) throw new YamlParseError(`Unterminated flow collection on line ${lineNum}.`);
  if (cur.trim() !== "") items.push(cur.trim());
  return items;
}

function parseFlowCollection(t: string, lineNum: number, anchors: Map<string, unknown>): unknown {
  if (t.startsWith("[")) {
    if (!t.endsWith("]")) throw new YamlParseError(`Unterminated flow sequence on line ${lineNum}.`);
    const inner = t.slice(1, -1).trim();
    if (inner === "") return [];
    return splitFlowItems(inner, lineNum).map((item) => parseFlowOrScalar(item, lineNum, anchors));
  }
  if (!t.endsWith("}")) throw new YamlParseError(`Unterminated flow mapping on line ${lineNum}.`);
  const inner = t.slice(1, -1).trim();
  const obj: Record<string, unknown> = {};
  if (inner === "") return obj;
  for (const item of splitFlowItems(inner, lineNum)) {
    const colon = findKeyColon(item);
    if (colon < 0) {
      // Also accept JSON-style `{"a":1}` where colon has no trailing space
      const tight = item.indexOf(":");
      if (tight < 0) throw new YamlParseError(`Expected key: value inside flow mapping on line ${lineNum}.`);
      const k = parseKey(item.slice(0, tight), lineNum);
      obj[k] = parseFlowOrScalar(item.slice(tight + 1), lineNum, anchors);
    } else {
      const k = parseKey(item.slice(0, colon), lineNum);
      obj[k] = parseFlowOrScalar(item.slice(colon + 1), lineNum, anchors);
    }
  }
  return obj;
}

/** Parse a YAML text document into plain JS objects/arrays/primitives. */
export function parseYaml(source: string): unknown {
  const rawLines = source.replace(/^\uFEFF/u, "").split(/\r?\n/u);
  const lines: Line[] = [];
  for (let i = 0; i < rawLines.length; i++) {
    const raw = rawLines[i];
    if (raw.trim() === "" || raw.trim().startsWith("#")) continue;
    if (/^---\s*(?:#.*)?$/u.test(raw) || /^\.\.\.\s*(?:#.*)?$/u.test(raw)) continue;
    const indentMatch = /^( *)/u.exec(raw)!;
    if (raw.startsWith("\t")) throw new YamlParseError(`Tabs cannot be used for indentation on line ${i + 1}.`);
    const indent = indentMatch[1].length;
    const cleaned = stripComment(raw.slice(indent));
    if (cleaned === "") continue;
    lines.push({ num: i + 1, indent, text: cleaned });
  }
  if (lines.length === 0) return null;

  const anchors = new Map<string, unknown>();
  let pos = 0;

  const readBlockScalar = (header: string, parentIndent: number, startLineNum: number): string => {
    const style = header[0]; // '|' or '>'
    const chomp = header[1] === "-" ? "strip" : header[1] === "+" ? "keep" : "clip";
    const blockLines: string[] = [];
    // Read directly from rawLines after startLineNum so blank lines and exact indentation inside block scalars are preserved.
    let blockIndent = -1;
    let rawIdx = startLineNum; // 1-based line number of header -> 0-based index of next line
    while (rawIdx < rawLines.length) {
      const r = rawLines[rawIdx];
      if (r.trim() === "") {
        blockLines.push("");
        rawIdx++;
        continue;
      }
      const ind = /^( *)/u.exec(r)![1].length;
      if (ind <= parentIndent) break;
      if (blockIndent < 0) blockIndent = ind;
      blockLines.push(r.slice(Math.min(blockIndent, ind)));
      rawIdx++;
    }
    // Advance `pos` past all parsed lines that belonged to this block scalar
    while (pos < lines.length && lines[pos].num <= rawIdx) pos++;

    let trailingBlanks = 0;
    while (blockLines.length > 0 && blockLines[blockLines.length - 1] === "") {
      blockLines.pop();
      trailingBlanks++;
    }
    let body: string;
    if (style === "|") {
      body = blockLines.join("\n");
    } else {
      // Folded scalar '>': single newlines become spaces, blank lines become newlines
      body = "";
      for (let i = 0; i < blockLines.length; i++) {
        const cur = blockLines[i];
        if (i === 0) { body = cur; continue; }
        if (cur === "" || blockLines[i - 1] === "") body += `\n${cur}`;
        else body += ` ${cur}`;
      }
    }
    if (chomp === "strip") return body;
    if (chomp === "keep") return `${body}${"\n".repeat(trailingBlanks + 1)}`;
    return body === "" ? "" : `${body}\n`;
  };

  const parseNode = (minIndent: number): unknown => {
    if (pos >= lines.length) return null;
    const cur = lines[pos];
    if (cur.indent < minIndent) return null;
    if (cur.text === "-" || cur.text.startsWith("- ")) return parseSequence(cur.indent);
    if (findKeyColon(cur.text) >= 0) return parseMapping(cur.indent);
    pos++;
    return parseFlowOrScalar(cur.text, cur.num, anchors);
  };

  const parseSequence = (seqIndent: number): unknown[] => {
    const arr: unknown[] = [];
    while (pos < lines.length) {
      const cur = lines[pos];
      if (cur.indent < seqIndent) break;
      if (cur.indent > seqIndent) throw new YamlParseError(`Unexpected indentation on line ${cur.num}.`);
      if (cur.text !== "-" && !cur.text.startsWith("- ")) break;

      const rest = cur.text === "-" ? "" : cur.text.slice(2).trimStart();
      pos++;
      if (rest === "") {
        if (pos < lines.length && lines[pos].indent > seqIndent) {
          arr.push(parseNode(lines[pos].indent));
        } else {
          arr.push(null);
        }
        continue;
      }

      // Check for inline mapping inside sequence item: `- name: id`
      const colon = findKeyColon(rest);
      if (colon >= 0 && !rest.startsWith("{") && !rest.startsWith("[")) {
        const itemIndent = cur.indent + (cur.text.length - rest.length);
        const obj: Record<string, unknown> = {};
        const key = parseKey(rest.slice(0, colon), cur.num);
        const valText = rest.slice(colon + 1).trim();
        if (valText === "" || /^[|>][+-]?$/u.test(valText)) {
          if (/^[|>][+-]?$/u.test(valText)) {
            obj[key] = readBlockScalar(valText, itemIndent, cur.num);
          } else if (pos < lines.length && lines[pos].indent > itemIndent) {
            obj[key] = parseNode(lines[pos].indent);
          } else {
            obj[key] = null;
          }
        } else {
          obj[key] = parseFlowOrScalar(valText, cur.num, anchors);
        }
        if (pos < lines.length && lines[pos].indent === itemIndent && !(lines[pos].text === "-" || lines[pos].text.startsWith("- "))) {
          const extra = parseMapping(itemIndent);
          Object.assign(obj, extra);
        }
        arr.push(obj);
      } else if (/^[|>][+-]?$/u.test(rest)) {
        arr.push(readBlockScalar(rest, seqIndent, cur.num));
      } else {
        arr.push(parseFlowOrScalar(rest, cur.num, anchors));
      }
    }
    return arr;
  };

  const parseMapping = (mapIndent: number): Record<string, unknown> => {
    const obj: Record<string, unknown> = {};
    while (pos < lines.length) {
      const cur = lines[pos];
      if (cur.indent < mapIndent) break;
      if (cur.indent > mapIndent) throw new YamlParseError(`Unexpected indentation on line ${cur.num}.`);
      if (cur.text === "-" || cur.text.startsWith("- ")) break;

      const colon = findKeyColon(cur.text);
      if (colon < 0) throw new YamlParseError(`Expected "key: value" on line ${cur.num}.`);
      const key = parseKey(cur.text.slice(0, colon), cur.num);
      const valText = cur.text.slice(colon + 1).trim();
      pos++;

      // Handle anchor on empty/nested value: `foo: &myAnchor`
      let anchorName: string | undefined;
      let effectiveVal = valText;
      const anchorOnly = /^&([^\s]+)$/u.exec(valText);
      if (anchorOnly) {
        anchorName = anchorOnly[1];
        effectiveVal = "";
      }

      let val: unknown;
      if (/^[|>][+-]?$/u.test(effectiveVal)) {
        val = readBlockScalar(effectiveVal, mapIndent, cur.num);
      } else if (effectiveVal === "") {
        if (pos < lines.length && (lines[pos].indent > mapIndent || (lines[pos].indent === mapIndent && (lines[pos].text === "-" || lines[pos].text.startsWith("- "))))) {
          val = parseNode(lines[pos].indent);
        } else {
          val = null;
        }
      } else {
        val = parseFlowOrScalar(effectiveVal, cur.num, anchors);
      }

      if (anchorName) anchors.set(anchorName, val);
      if (key === "<<" && typeof val === "object" && val !== null && !Array.isArray(val)) {
        for (const [mk, mv] of Object.entries(val as Record<string, unknown>)) {
          if (!(mk in obj)) obj[mk] = mv;
        }
      } else {
        obj[key] = val;
      }
    }
    return obj;
  };

  const result = parseNode(lines[0].indent);
  if (pos < lines.length) {
    throw new YamlParseError(`Unexpected trailing content on line ${lines[pos].num}.`);
  }
  return result;
}
