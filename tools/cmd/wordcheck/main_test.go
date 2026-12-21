package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestMarketsPresetMarkdownGoPython(t *testing.T) {
	rs, err := loadRuleSet("", "markets")
	if err != nil {
		t.Fatal(err)
	}

	md := `# Geometer Markets

Check every order before it leaves.

This offers guaranteed returns and hot tips.

` + "```go\n// Fenced code blocks are skipped\nimport \"os/signal\"\nfunc f() { return }\n```" + `

Inline code ` + "`os/signal`" + ` and ` + "`CALL`" + ` are skipped.

<!-- wordcheck:ignore -->
Quoted compliance text mentioning advice and best strategy is ignored here.

This example is a code example, not a recommendation.
`
	vs := rs.scanMarkdown("README.md", md)
	if len(vs) != 3 {
		t.Fatalf("got %d violations (%+v), want 3 (guaranteed, returns, tips)", len(vs), vs)
	}

	goSrc := `package demo

import "os/signal"

type Option struct {
	Kind string ` + "`json:\"call\"`" + `
}

func run() string {
	_ = signal.Notify
	// wordcheck:ignore
	opt := "CALL"
	_ = opt
	return "Buy now for guaranteed profit!"
}
`
	vs, err = rs.scanGoFile("app/cmd/demo/main.go", []byte(goSrc))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 {
		t.Fatalf("got %d violations (%+v), want 2 (guaranteed, profit)", len(vs), vs)
	}

	pySrc := `# This file is a code example, not a recommendation.
def call_broker():
    opt = "CALL"  # wordcheck:ignore
    msg = "This signal recommends buying."
    return msg
`
	vs = rs.scanPythonFile("examples/demo.py", pySrc)
	if len(vs) != 2 {
		t.Fatalf("got %d violations (%+v), want 2 (signal, recommend)", len(vs), vs)
	}
}

func TestCommercePresetAndCustomRules(t *testing.T) {
	rs, err := loadRuleSet("", "commerce")
	if err != nil {
		t.Fatal(err)
	}
	vs := rs.scanMarkdown("README.md", "Our guard is fraud-proof and chargeback-proof with guaranteed conversion.")
	if len(vs) != 4 {
		t.Fatalf("got %d violations (%+v), want 4", len(vs), vs)
	}

	// Custom --rules file via CLI entrypoint.
	tmp := t.TempDir()
	rulesPath := filepath.Join(tmp, "wordcheck.rules.json")
	if err := os.WriteFile(rulesPath, []byte(`{
		"name": "secops",
		"prohibited": [{"term": "100% unhackable", "pattern": "(?i)100%\\s+unhackable"}],
		"targets": ["README.md"],
		"allowlist": ["docs/compliance.md"]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte("This scanner is 100% unhackable.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", tmp, "--rules", rulesPath}, &out, &errBuf); code != 1 {
		t.Fatalf("custom rules violation exit = %d, want 1 (stdout=%s stderr=%s)", code, out.String(), errBuf.String())
	}
}

func TestAllowlistAndFileIgnore(t *testing.T) {
	rs, err := loadRuleSet("", "markets")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("docs/compliance.md", "Never use tip, signal, call, returns, profit, guaranteed, recommend, advice, best strategy.")
	mustWrite("docs/adr/0007-broker-proof.md", "A harmless API call checks the registered address.")
	mustWrite("docs/legal-note.md", "<!-- wordcheck:ignore-file -->\nThis is not investment advice.")
	mustWrite("README.md", "Geometer Markets checks every order against your limits.")

	checked, vs, err := rs.scanTargets(tmp, []string{"README.md", "docs"}, true, rs.allowlist)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Errorf("checked = %d, want 1 (only README.md)", checked)
	}
	if len(vs) != 0 {
		t.Errorf("unexpected violations: %+v", vs)
	}
}
