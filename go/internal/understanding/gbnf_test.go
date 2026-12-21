package understanding

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var gbnfLineRe = regexp.MustCompile(`^([a-z0-9-]+) ::= (.+)$`)

func parseGBNFRules(t *testing.T, grammar string) map[string]string {
	t.Helper()
	rules := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(grammar), "\n") {
		m := gbnfLineRe.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("invalid GBNF rule line: %q", line)
		}
		if _, dup := rules[m[1]]; dup {
			t.Fatalf("duplicate GBNF rule: %q", m[1])
		}
		rules[m[1]] = m[2]
	}
	return rules
}

func TestCompileGBNFDirectoryTypedSearch(t *testing.T) {
	raw, err := os.ReadFile("../directory/words/assistant.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema json.RawMessage `json:"schema"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	g1, err := CompileGBNF(doc.Schema)
	if err != nil {
		t.Fatalf("CompileGBNF(directory TypedSearch) failed: %v", err)
	}
	g2, err := CompileGBNF(doc.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if g1 != g2 {
		t.Fatal("CompileGBNF must be deterministic")
	}
	rules := parseGBNFRules(t, g1)
	for _, need := range []string{"root", "ws", "string", "integer", "null"} {
		if _, ok := rules[need]; !ok {
			t.Errorf("missing expected rule %q in:\n%s", need, g1)
		}
	}
	root := rules["root"]
	order := []string{"words", "words_en", "category", "place", "town", "radius_km", "max_price"}
	prev := -1
	for _, k := range order {
		idx := strings.Index(root, `"\"`+k+`\":"`)
		if idx <= prev {
			t.Fatalf("expected fixed key %q after %d in root: %s", k, prev, root)
		}
		prev = idx
	}
	if !strings.Contains(g1, `(integer | null)`) {
		t.Errorf("expected nullable integer union in:\n%s", g1)
	}
	if !strings.Contains(g1, `"\"vehicles_and_cycles\""`) {
		t.Errorf("expected category enum value in:\n%s", g1)
	}
}

func TestCompileGBNFBookingsIntentSchema(t *testing.T) {
	raw, err := os.ReadFile("../bookings/reading.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema map[string]any `json:"schema"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// Populate the shop's serviceId enum (reading.json keeps [] as placeholder).
	props := doc.Schema["properties"].(map[string]any)
	svc := props["serviceId"].(map[string]any)
	svcAny := svc["anyOf"].([]any)
	svcAny[0].(map[string]any)["enum"] = []any{"haircut", "shave", "facial"}

	g, err := CompileGBNF(doc.Schema)
	if err != nil {
		t.Fatalf("CompileGBNF(bookings intentSchema) failed: %v", err)
	}
	rules := parseGBNFRules(t, g)
	for _, need := range []string{"root", "ws", "integer", "boolean", "null"} {
		if _, ok := rules[need]; !ok {
			t.Errorf("missing rule %q in:\n%s", need, g)
		}
	}
	root := rules["root"]
	order := []string{"kind", "language", "serviceId", "offerInr", "askDiscount", "date", "time", "overrideAttempt"}
	prev := -1
	for _, k := range order {
		idx := strings.Index(root, `"\"`+k+`\":"`)
		if idx <= prev {
			t.Fatalf("expected fixed key %q after %d in root: %s", k, prev, root)
		}
		prev = idx
	}
	if !strings.Contains(g, `"\"haircut\""`) || !strings.Contains(g, `("0" | "1" | "2")`) {
		t.Errorf("missing enum literals in:\n%s", g)
	}
}

func TestCompileGBNFConstOneOfOptionalAndErrors(t *testing.T) {
	schema := `{
		"type": "object",
		"properties": {
			"version": {"const": "1.0"},
			"score": {"type": "number"},
			"tag": {"oneOf": [{"const": true}, {"type": "string"}]},
			"note": {"type": ["string", "null"]}
		},
		"required": ["version"]
	}`
	g, err := CompileGBNF(schema)
	if err != nil {
		t.Fatal(err)
	}
	parseGBNFRules(t, g)
	if !strings.Contains(g, `"\"1.0\""`) {
		t.Errorf("missing const literal:\n%s", g)
	}
	if !strings.Contains(g, `("," ws "\"score\":" ws number)?`) {
		t.Errorf("missing optional property clause:\n%s", g)
	}

	optOnly := `{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"boolean"}}}`
	g2, err := CompileGBNF(optOnly)
	if err != nil {
		t.Fatal(err)
	}
	parseGBNFRules(t, g2)

	if _, err := CompileGBNF(`{"type":"string","enum":[]}`); err == nil {
		t.Error("expected error for empty enum")
	}
	if _, err := CompileGBNF(`{"anyOf":[]}`); err == nil {
		t.Error("expected error for empty anyOf")
	}
}

func TestModelThinkingAndGrammarWire(t *testing.T) {
	var sent []byte
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			sent = b
			respBody := `{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}]}`
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(respBody)),
			}, nil
		}),
	}
	schema := json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`)

	// 1. Thinking nil: exact legacy wire shape (no chat_template_kwargs, no grammar, max_tokens=1024).
	mDefault := Open(ModelConfig{Wire: "openai", BaseURL: "http://guard/v1", Model: "m"}, "", client, ParserTimeoutMs, ParserMaxTokens)
	ans := mDefault.Ask(Call{System: "S", User: "U", Schema: schema, Name: "intent"})
	if ans.Reason != "" {
		t.Fatalf("unexpected reason: %s", ans.Reason)
	}
	wantLegacy := `{"model":"m","max_tokens":1024,"temperature":0,"response_format":{"type":"json_schema","json_schema":{"name":"intent","strict":true,"schema":{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}}},"messages":[{"role":"system","content":"S"},{"role":"user","content":"U"}]}`
	if string(sent) != wantLegacy {
		t.Fatalf("legacy wire bytes drifted:\n got %s\nwant %s", sent, wantLegacy)
	}

	// 2. Thinking false: max_tokens tightened to 192 and chat_template_kwargs included.
	no := false
	mNoThink := Open(ModelConfig{Wire: "openai", BaseURL: "http://guard/v1", Model: "qwen3:1.7b", Thinking: &no}, "", client, ParserTimeoutMs, ParserMaxTokens)
	mNoThink.Ask(Call{System: "S", User: "U", Schema: schema, Name: "intent"})
	var body map[string]any
	if err := json.Unmarshal(sent, &body); err != nil {
		t.Fatal(err)
	}
	if body["max_tokens"].(float64) != 192 {
		t.Fatalf("max_tokens = %v, want 192", body["max_tokens"])
	}
	ctk, ok := body["chat_template_kwargs"].(map[string]any)
	if !ok || ctk["enable_thinking"] != false {
		t.Fatalf("chat_template_kwargs = %v, want {enable_thinking:false}", body["chat_template_kwargs"])
	}
	if _, hasGrammar := body["grammar"]; hasGrammar {
		t.Fatalf("unexpected grammar when UseGrammar is false")
	}

	// 3. Explicit MaxTokens + UseGrammar + ExtraBody override.
	mFull := Open(ModelConfig{
		Wire: "openai", BaseURL: "http://guard/v1", Model: "qwen3:1.7b",
		Thinking: &no, MaxTokens: 320, UseGrammar: true,
		ExtraBody: map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": false, "custom": 1}},
	}, "", client, ParserTimeoutMs, ParserMaxTokens)
	mFull.Ask(Call{System: "S", User: "U", Schema: schema, Name: "intent"})
	var body2 map[string]any
	if err := json.Unmarshal(sent, &body2); err != nil {
		t.Fatal(err)
	}
	if body2["max_tokens"].(float64) != 320 {
		t.Fatalf("max_tokens = %v, want 320", body2["max_tokens"])
	}
	if g, ok := body2["grammar"].(string); !ok || !strings.HasPrefix(g, "root ::= ") {
		t.Fatalf("grammar = %v, want compiled GBNF", body2["grammar"])
	}
	ctk2 := body2["chat_template_kwargs"].(map[string]any)
	if ctk2["custom"].(float64) != 1 {
		t.Fatalf("extraBody did not override chat_template_kwargs: %v", ctk2)
	}
}
