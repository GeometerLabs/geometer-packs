package understanding

// Deterministic JSON-Schema to GBNF grammar compiler (llama.cpp format), zero external dependencies.
// The Go twin of modules/understanding/gbnf.ts.
//
// Local small language models (1.5B-4B via llama.cpp / Ollama / vLLM) drift on JSON syntax, quote escaping, and closed
// enum IDs when decoded unconstrained. Compiling a template's or directory's JSON Schema into GBNF enforces syntactic
// and enum validity at the token edge and fixes object property ordering for jump-forward literal key splicing.
//
// Supported JSON Schema subset (covering Bookings' intentSchema, Directory's TypedSearch, and shop talk schemas):
//   - objects with fixed property ordering (required keys in order, then optional keys; additionalProperties: false)
//   - enums (string, number, integer, boolean, null) and const literals
//   - primitive types: string, integer, number, boolean, null
//   - arrays (typed items and generic arrays)
//   - nullable / multi-type unions: type: ["string", "null"], type: ["integer", "null"]
//   - anyOf / oneOf unions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

type gbnfPrimitive string

const (
	primWS      gbnfPrimitive = "ws"
	primString  gbnfPrimitive = "string"
	primInteger gbnfPrimitive = "integer"
	primNumber  gbnfPrimitive = "number"
	primBoolean gbnfPrimitive = "boolean"
	primNull    gbnfPrimitive = "null"
	primValue   gbnfPrimitive = "value"
	primObject  gbnfPrimitive = "object"
	primArray   gbnfPrimitive = "array"
)

var gbnfPrimitiveOrder = []gbnfPrimitive{
	primWS, primString, primInteger, primNumber, primBoolean, primNull, primValue, primObject, primArray,
}

var gbnfPrimitiveRules = map[gbnfPrimitive]string{
	primWS:      `ws ::= [ \t\n]*`,
	primString:  `string ::= "\"" ([^"\\\x7F\x00-\x1F] | "\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F]))* "\""`,
	primInteger: `integer ::= ("-"? ([0-9] | [1-9] [0-9]*))`,
	primNumber:  `number ::= ("-"? ([0-9] | [1-9] [0-9]*)) ("." [0-9]+)? ([eE] [-+]? [0-9]+)?`,
	primBoolean: `boolean ::= ("true" | "false")`,
	primNull:    `null ::= "null"`,
	primValue:   `value ::= object | array | string | number | boolean | null`,
	primObject:  `object ::= "{" ws (string ":" ws value ("," ws string ":" ws value)*)? "}"`,
	primArray:   `array ::= "[" ws (value ("," ws value)*)? "]"`,
}

// orderedObj preserves JSON object member order when compiled from json.RawMessage / []byte / string.
type orderedObj struct {
	keys []string
	vals map[string]any
}

func (o *orderedObj) has(k string) bool {
	_, ok := o.vals[k]
	return ok
}

func (o *orderedObj) get(k string) any { return o.vals[k] }

func (o *orderedObj) cloneWith(k string, v any) *orderedObj {
	out := &orderedObj{keys: append([]string(nil), o.keys...), vals: make(map[string]any, len(o.vals)+1)}
	for ek, ev := range o.vals {
		out.vals[ek] = ev
	}
	if _, existed := out.vals[k]; !existed {
		out.keys = append(out.keys, k)
	}
	out.vals[k] = v
	return out
}

// parseOrderedJSON parses JSON preserving object key order and exact numbers (json.Number).
func parseOrderedJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	val, err := decodeOrderedValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data in JSON schema")
	}
	return val, nil
}

func decodeOrderedValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeFromToken(dec, tok)
}

func decodeFromToken(dec *json.Decoder, tok json.Token) (any, error) {
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch d {
	case '{':
		obj := &orderedObj{vals: map[string]any{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := kt.(string)
			if !ok {
				return nil, fmt.Errorf("expected object key string, got %T", kt)
			}
			val, err := decodeOrderedValue(dec)
			if err != nil {
				return nil, err
			}
			if _, exists := obj.vals[key]; !exists {
				obj.keys = append(obj.keys, key)
			}
			obj.vals[key] = val
		}
		if _, err := dec.Token(); err != nil { // closing '}'
			return nil, err
		}
		return obj, nil
	case '[':
		var arr []any
		for dec.More() {
			val, err := decodeOrderedValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil { // closing ']'
			return nil, err
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", d)
	}
}

// toOrderedObj normalises either an *orderedObj or a map[string]any into an *orderedObj (sorted keys for Go maps).
func toOrderedObj(v any) (*orderedObj, bool) {
	switch x := v.(type) {
	case *orderedObj:
		return x, x != nil
	case map[string]any:
		if x == nil {
			return nil, false
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return &orderedObj{keys: keys, vals: x}, true
	default:
		return nil, false
	}
}

func toSlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	case []int:
		out := make([]any, len(x))
		for i, n := range x {
			out[i] = json.Number(strconv.Itoa(n))
		}
		return out, true
	default:
		return nil, false
	}
}

// GBNFLiteral escapes a literal string as a GBNF double-quoted terminal.
func GBNFLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '"':
			b.WriteString(`\"`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func marshalJSONNoEscape(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func jsonValueToGBNF(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return GBNFLiteral("null"), nil
	case bool:
		if x {
			return GBNFLiteral("true"), nil
		}
		return GBNFLiteral("false"), nil
	case string:
		raw, err := marshalJSONNoEscape(x)
		if err != nil {
			return "", err
		}
		return GBNFLiteral(raw), nil
	case json.Number:
		return GBNFLiteral(string(x)), nil
	case int:
		return GBNFLiteral(strconv.Itoa(x)), nil
	case int64:
		return GBNFLiteral(strconv.FormatInt(x, 10)), nil
	case float64:
		return GBNFLiteral(strconv.FormatFloat(x, 'g', -1, 64)), nil
	default:
		return "", fmt.Errorf("GBNF enum/const only supports JSON primitive values, got %T", v)
	}
}

func sanitizeGBNFName(name string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if s == "" {
		return "rule"
	}
	return s
}

func isSimpleGBNFRef(expr string) bool {
	if expr == "" {
		return false
	}
	if strings.HasPrefix(expr, `"`) && strings.HasSuffix(expr, `"`) && !strings.Contains(expr, " | ") {
		return true
	}
	for _, r := range expr {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

type gbnfRule struct {
	name string
	expr string
}

type gbnfCompiler struct {
	rules      []gbnfRule
	ruleNames  map[string]bool
	primitives map[gbnfPrimitive]bool
}

func newGBNFCompiler() *gbnfCompiler {
	names := make(map[string]bool, len(gbnfPrimitiveOrder))
	for _, p := range gbnfPrimitiveOrder {
		names[string(p)] = true
	}
	return &gbnfCompiler{ruleNames: names, primitives: map[gbnfPrimitive]bool{}}
}

func (c *gbnfCompiler) use(p gbnfPrimitive) string {
	c.primitives[p] = true
	switch p {
	case primValue:
		c.use(primObject)
		c.use(primArray)
		c.use(primString)
		c.use(primNumber)
		c.use(primBoolean)
		c.use(primNull)
	case primObject:
		c.use(primWS)
		c.use(primString)
		c.use(primValue)
	case primArray:
		c.use(primWS)
		c.use(primValue)
	}
	return string(p)
}

func (c *gbnfCompiler) reserveName(base string) string {
	if base == "root" {
		return "root"
	}
	stem := sanitizeGBNFName(base)
	if !c.ruleNames[stem] {
		c.ruleNames[stem] = true
		return stem
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s-%d", stem, n)
		if !c.ruleNames[cand] {
			c.ruleNames[cand] = true
			return cand
		}
	}
}

func (c *gbnfCompiler) define(name, expr string) string {
	c.rules = append(c.rules, gbnfRule{name: name, expr: expr})
	return name
}

func (c *gbnfCompiler) compile(schema *orderedObj) (string, error) {
	rootExpr, err := c.expr(schema, "root", true)
	if err != nil {
		return "", err
	}
	var out []string
	out = append(out, "root ::= "+rootExpr)
	for _, r := range c.rules {
		out = append(out, r.name+" ::= "+r.expr)
	}
	for _, p := range gbnfPrimitiveOrder {
		if c.primitives[p] {
			out = append(out, gbnfPrimitiveRules[p])
		}
	}
	return strings.Join(out, "\n") + "\n", nil
}

func (c *gbnfCompiler) expr(schema *orderedObj, hint string, isRoot bool) (string, error) {
	// 1. const
	if schema.has("const") {
		return jsonValueToGBNF(schema.get("const"))
	}

	// 2. enum
	if enumVal, ok := toSlice(schema.get("enum")); ok {
		if len(enumVal) == 0 {
			return "", fmt.Errorf("GBNF schema %q has an empty enum", hint)
		}
		parts := make([]string, len(enumVal))
		for i, v := range enumVal {
			lit, err := jsonValueToGBNF(v)
			if err != nil {
				return "", err
			}
			parts[i] = lit
		}
		if len(parts) == 1 {
			return parts[0], nil
		}
		return "(" + strings.Join(parts, " | ") + ")", nil
	}

	// 3. anyOf / oneOf
	var union []any
	var hasUnion bool
	if u, ok := toSlice(schema.get("anyOf")); ok {
		union, hasUnion = u, true
	} else if u, ok := toSlice(schema.get("oneOf")); ok {
		union, hasUnion = u, true
	}
	if hasUnion {
		if len(union) == 0 {
			return "", fmt.Errorf("GBNF schema %q has an empty anyOf/oneOf", hint)
		}
		alts := make([]string, len(union))
		for i, b := range union {
			obj, ok := toOrderedObj(b)
			if !ok {
				return "", fmt.Errorf("GBNF schema %q union branch %d must be an object", hint, i)
			}
			sub, err := c.subExpr(obj, fmt.Sprintf("%s-alt-%d", hint, i))
			if err != nil {
				return "", err
			}
			alts[i] = sub
		}
		if len(alts) == 1 {
			return alts[0], nil
		}
		if isRoot {
			return strings.Join(alts, " | "), nil
		}
		return "(" + strings.Join(alts, " | ") + ")", nil
	}

	// 4. type array union (e.g. ["string", "null"], ["integer", "null"])
	if typeList, ok := toSlice(schema.get("type")); ok {
		if len(typeList) == 0 {
			return "", fmt.Errorf("GBNF schema %q has an empty type list", hint)
		}
		alts := make([]string, len(typeList))
		for i, tv := range typeList {
			ts, ok := tv.(string)
			if !ok {
				return "", fmt.Errorf("GBNF schema %q type entry %d must be a string", hint, i)
			}
			if ts == "null" {
				alts[i] = c.use(primNull)
				continue
			}
			narrowed := schema.cloneWith("type", ts)
			sub, err := c.subExpr(narrowed, hint+"-"+ts)
			if err != nil {
				return "", err
			}
			alts[i] = sub
		}
		if len(alts) == 1 {
			return alts[0], nil
		}
		if isRoot {
			return strings.Join(alts, " | "), nil
		}
		return "(" + strings.Join(alts, " | ") + ")", nil
	}

	// 5. single type (or inferred object/array)
	t, _ := schema.get("type").(string)
	if t == "" {
		if _, ok := toOrderedObj(schema.get("properties")); ok {
			t = "object"
		} else if _, ok := toOrderedObj(schema.get("items")); ok {
			t = "array"
		}
	}
	switch t {
	case "string":
		return c.use(primString), nil
	case "integer":
		return c.use(primInteger), nil
	case "number":
		return c.use(primNumber), nil
	case "boolean":
		return c.use(primBoolean), nil
	case "null":
		return c.use(primNull), nil
	case "array":
		return c.compileArray(schema, hint)
	case "object":
		return c.compileObject(schema, hint)
	case "":
		return c.use(primValue), nil
	default:
		return "", fmt.Errorf("GBNF unsupported JSON schema type %q at %q", t, hint)
	}
}

func (c *gbnfCompiler) subExpr(schema *orderedObj, hint string) (string, error) {
	e, err := c.expr(schema, hint, false)
	if err != nil {
		return "", err
	}
	if isSimpleGBNFRef(e) {
		return e, nil
	}
	name := c.reserveName(hint)
	return c.define(name, e), nil
}

func (c *gbnfCompiler) compileArray(schema *orderedObj, hint string) (string, error) {
	items, ok := toOrderedObj(schema.get("items"))
	if !ok {
		return c.use(primArray), nil
	}
	c.use(primWS)
	itemRef, err := c.subExpr(items, hint+"-item")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`"[" ws (%s ("," ws %s)*)? "]"`, itemRef, itemRef), nil
}

func (c *gbnfCompiler) compileObject(schema *orderedObj, hint string) (string, error) {
	props, ok := toOrderedObj(schema.get("properties"))
	if !ok {
		if ap, isBool := schema.get("additionalProperties").(bool); isBool && !ap {
			c.use(primWS)
			return `"{" ws "}"`, nil
		}
		return c.use(primObject), nil
	}

	reqSet := map[string]bool{}
	var orderedReq []string
	if reqSlice, ok := toSlice(schema.get("required")); ok {
		for _, rv := range reqSlice {
			if k, ok := rv.(string); ok && !reqSet[k] {
				reqSet[k] = true
				orderedReq = append(orderedReq, k)
			}
		}
	}
	var orderedOpt []string
	for _, k := range props.keys {
		if !reqSet[k] {
			orderedOpt = append(orderedOpt, k)
		}
	}

	c.use(primWS)
	if len(orderedReq) == 0 && len(orderedOpt) == 0 {
		if ap, isBool := schema.get("additionalProperties").(bool); isBool && !ap {
			return `"{" ws "}"`, nil
		}
		return c.use(primObject), nil
	}

	kv := func(key string) (string, error) {
		var valRef string
		if sub, ok := toOrderedObj(props.get(key)); ok {
			ref, err := c.subExpr(sub, hint+"-"+key)
			if err != nil {
				return "", err
			}
			valRef = ref
		} else {
			valRef = c.use(primValue)
		}
		rawKey, err := marshalJSONNoEscape(key)
		if err != nil {
			return "", err
		}
		return GBNFLiteral(rawKey+":") + " ws " + valRef, nil
	}

	if len(orderedReq) > 0 {
		first, err := kv(orderedReq[0])
		if err != nil {
			return "", err
		}
		parts := []string{`"{" ws ` + first}
		for i := 1; i < len(orderedReq); i++ {
			field, err := kv(orderedReq[i])
			if err != nil {
				return "", err
			}
			parts = append(parts, `"," ws `+field)
		}
		for _, optKey := range orderedOpt {
			field, err := kv(optKey)
			if err != nil {
				return "", err
			}
			parts = append(parts, `("," ws `+field+`)?`)
		}
		parts = append(parts, `"}"`)
		return strings.Join(parts, " "), nil
	}

	// Zero required properties, one or more optional properties.
	tailName := ""
	for i := len(orderedOpt) - 1; i >= 0; i-- {
		item, err := kv(orderedOpt[i])
		if err != nil {
			return "", err
		}
		expr := item
		if tailName != "" {
			expr = fmt.Sprintf(`%s ("," ws %s)? | %s`, item, tailName, tailName)
		}
		tailName = c.define(c.reserveName(fmt.Sprintf("%s-opt-%d", hint, i)), expr)
	}
	return fmt.Sprintf(`"{" ws (%s)? "}"`, tailName), nil
}

// CompileGBNF compiles a JSON Schema (json.RawMessage, []byte, string, or map[string]any)
// into a deterministic llama.cpp GBNF grammar string.
func CompileGBNF(schema any) (string, error) {
	var obj *orderedObj
	switch x := schema.(type) {
	case json.RawMessage:
		parsed, err := parseOrderedJSON(x)
		if err != nil {
			return "", err
		}
		var ok bool
		obj, ok = toOrderedObj(parsed)
		if !ok {
			return "", errors.New("JSON schema must be an object")
		}
	case []byte:
		parsed, err := parseOrderedJSON(x)
		if err != nil {
			return "", err
		}
		var ok bool
		obj, ok = toOrderedObj(parsed)
		if !ok {
			return "", errors.New("JSON schema must be an object")
		}
	case string:
		parsed, err := parseOrderedJSON([]byte(x))
		if err != nil {
			return "", err
		}
		var ok bool
		obj, ok = toOrderedObj(parsed)
		if !ok {
			return "", errors.New("JSON schema must be an object")
		}
	default:
		var ok bool
		obj, ok = toOrderedObj(x)
		if !ok {
			raw, err := json.Marshal(x)
			if err != nil {
				return "", err
			}
			parsed, err := parseOrderedJSON(raw)
			if err != nil {
				return "", err
			}
			obj, ok = toOrderedObj(parsed)
			if !ok {
				return "", errors.New("JSON schema must be an object")
			}
		}
	}
	return newGBNFCompiler().compile(obj)
}
