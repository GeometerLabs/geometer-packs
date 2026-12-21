// From dedun/tools/layercheck/layercheck_test.go, 5 Dec 2026; changes: updated
// TestShippedRules to validate Geometer Markets' rules.json (module prefix,
// verify isolation, no Python/interface rules, sdk/python file rule).
package layercheck

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const mod = "example.com/m"

// cfgOf parses a config whose module prefix is example.com/m and whose other
// top-level keys are given as a JSON fragment.
func cfgOf(t *testing.T, fragment string) *Config {
	t.Helper()
	c, err := ParseConfig([]byte(`{"module_prefix": "` + mod + `", ` + fragment + `}`))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	return c
}

func ids(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}

func readMap(files map[string]string) func(string) ([]byte, error) {
	return func(rel string) ([]byte, error) {
		if s, ok := files[rel]; ok {
			return []byte(s), nil
		}
		return nil, fs.ErrNotExist
	}
}

func equal(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"core/...", "core", true},
		{"core/...", "core/a/b", true},
		{"core/...", "corex", false},
		{"core/...", "adapters/core", false},
		{"core", "core", true},
		{"core", "core/a", false},
		{"net/...", "net", true},
		{"net/...", "net/http/httptest", true},
		{"net", "net/http", false},
		{"math/rand/...", "math/rand/v2", true},
		{"platform/go/internal/*/...", "platform/go/internal", false},
		{"platform/go/internal/*/...", "platform/go/internal/a", true},
		{"platform/go/internal/*/...", "platform/go/internal/a/b/c", true},
		{"platform/go/internal/*/...", "platform/go/other/a", false},
		{"a/*/c", "a/b/c", true},
		{"a/*/c", "a/b/x/c", false},
		{"a/*/c", "a/c", false},
		{"*", "a", true},
		{"*", "a/b", false},
		{"...", "anything/at/all", true},
	} {
		if got := Match(tc.pattern, tc.path); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

func TestClassify(t *testing.T) {
	for _, tc := range []struct {
		imp  string
		kind Kind
		rel  string
	}{
		{"fmt", Std, "fmt"},
		{"net/http", Std, "net/http"},
		{"unsafe", Std, "unsafe"},
		{"example.com/m/core/a", Internal, "core/a"},
		{"example.com/m", ThirdParty, "example.com/m"}, // the prefix alone is not a package
		{"example.com/mother/x", ThirdParty, "example.com/mother/x"},
		{"go.uber.org/zap", ThirdParty, "go.uber.org/zap"},
		{"gopkg.in/yaml.v3", ThirdParty, "gopkg.in/yaml.v3"},
	} {
		kind, rel := Classify(mod, tc.imp)
		if kind != tc.kind || rel != tc.rel {
			t.Errorf("Classify(%q) = %v, %q; want %v, %q", tc.imp, kind, rel, tc.kind, tc.rel)
		}
	}
}

func TestParseConfig(t *testing.T) {
	t.Run("absent versus empty", func(t *testing.T) {
		c := cfgOf(t, `"go": [
			{"name": "absent", "packages": ["a"]},
			{"name": "empty", "packages": ["a"], "allow_internal": [], "allow_third_party": []},
			{"name": "set", "packages": ["a"], "allow_internal": ["a/..."], "allow_third_party": ["x.org/y"]}
		]`)
		absent, empty, set := c.Go[0], c.Go[1], c.Go[2]
		if absent.AllowInternal != nil || absent.AllowThirdParty != nil {
			t.Error("absent keys must stay nil")
		}
		if empty.AllowInternal == nil || empty.AllowThirdParty == nil || len(*empty.AllowThirdParty) != 0 {
			t.Error("empty lists must be non-nil and empty")
		}
		if got := *set.AllowThirdParty; !slices.Equal(got, []string{"x.org/y"}) {
			t.Errorf("populated list = %q", got)
		}
	})
	for name, body := range map[string]string{
		"unknown field":      `{"module_prefix": "m", "go": [{"name": "r", "packages": ["a"], "deny_stdd": []}]}`,
		"missing prefix":     `{"go": []}`,
		"trailing slash":     `{"module_prefix": "m/"}`,
		"missing packages":   `{"module_prefix": "m", "go": [{"name": "r"}]}`,
		"dots mid-pattern":   `{"module_prefix": "m", "go": [{"name": "r", "packages": ["a/.../b"]}]}`,
		"bad deny_calls":     `{"module_prefix": "m", "go": [{"name": "r", "packages": ["a"], "deny_calls": ["Now"]}]}`,
		"file rule no ext":   `{"module_prefix": "m", "files": [{"name": "r", "under": "a"}]}`,
		"python rule no dir": `{"module_prefix": "m", "python": [{"name": "r", "deny_imports": ["x"]}]}`,
		"baseline no reason": `{"module_prefix": "m", "baseline": [{"id": "a: imports b"}]}`,
		"trailing data":      `{"module_prefix": "m"} {}`,
	} {
		if _, err := ParseConfig([]byte(body)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestShippedRules(t *testing.T) {
	t.Run("commerce", func(t *testing.T) {
		c, err := LoadConfig("rules/commerce.rules.json")
		if err != nil {
			t.Fatal(err)
		}
		if c.ModulePrefix != "github.com/GeometerLabs/commerce" {
			t.Fatalf("module_prefix = %q, want github.com/GeometerLabs/commerce", c.ModulePrefix)
		}
		if len(c.Go) == 0 || len(c.Files) == 0 {
			t.Fatalf("go and files rule sections should be populated: %d go, %d files", len(c.Go), len(c.Files))
		}
		if len(c.Python) != 0 {
			t.Fatalf("commerce rules should have no python rules, got %d", len(c.Python))
		}
		if len(c.Baseline) != 0 {
			t.Fatalf("commerce baseline must start empty, got %d", len(c.Baseline))
		}
		if c.Go[0].AllowThirdParty == nil || len(*c.Go[0].AllowThirdParty) != 0 {
			t.Error("core must allow no third-party imports (present but empty)")
		}

		// The shipped rules against synthetic packages and files.
		c.Baseline = nil
		const m = "github.com/GeometerLabs/commerce/"
		in := Input{
			Packages: []Package{
				{Dir: "core/ok", Imports: []string{"fmt", "sort", m + "core/other"}},
				{Dir: "core/bad", Imports: []string{"os", "math/rand/v2", "go.uber.org/zap", m + "adapters/x", m + "tools/y"}},
				{Dir: "adapters/a", Imports: []string{"net/http", "go.uber.org/zap", m + "core/risk", m + "app/internal/guard", m + "verify/cmd", m + "tools/z"}},
				{Dir: "verify/v", Imports: []string{"os", "crypto/ed25519", m + "verify/sub", m + "core/attest", m + "core/attest/opentimestamps", m + "core/risk", "go.uber.org/zap", m + "tools/z"}},
				{Dir: "app/internal/guard", Imports: []string{"os", m + "core/risk", m + "adapters/ports", m + "verify", m + "tools/z"}},
				{Dir: "tools/cmd/t", Imports: []string{"os", m + "core/risk", m + "tools/layercheck"}},
			},
			Files: []string{
				"core/guard/gate.go",
				"core/bad.py",
				"refdata/gateways/fees.json",
				"refdata/bad.go",
			},
		}
		rep, err := c.Check(in)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, ids(rep.New), []string{
			"adapters/a: imports " + m + "app/internal/guard",
			"adapters/a: imports " + m + "tools/z",
			"adapters/a: imports " + m + "verify/cmd",
			"app/internal/guard: imports " + m + "tools/z",
			"core/bad.py: file type not allowed here",
			"core/bad: imports " + m + "adapters/x",
			"core/bad: imports " + m + "tools/y",
			"core/bad: imports go.uber.org/zap",
			"core/bad: imports math/rand/v2",
			"core/bad: imports os",
			"refdata/bad.go: file type not allowed here",
			"verify/v: imports " + m + "core/risk",
			"verify/v: imports " + m + "tools/z",
			"verify/v: imports go.uber.org/zap",
		})
		if rep.Packages != 5 {
			t.Errorf("Packages = %d, want 5 (tools is outside every Go rule)", rep.Packages)
		}
		if rep.Files != 4 {
			t.Errorf("Files = %d, want 4", rep.Files)
		}
	})

	t.Run("markets", func(t *testing.T) {
		c, err := LoadConfig("rules/markets.rules.json")
		if err != nil {
			t.Fatal(err)
		}
		if c.ModulePrefix != "github.com/GeometerLabs/markets" {
			t.Fatalf("module_prefix = %q, want github.com/GeometerLabs/markets", c.ModulePrefix)
		}
		if len(c.Baseline) != 0 {
			t.Fatalf("markets baseline must start empty, got %d", len(c.Baseline))
		}
		const m = "github.com/GeometerLabs/markets/"
		in := Input{
			Packages: []Package{
				{Dir: "core/ok", Imports: []string{"fmt", "sort", m + "core/other"}},
				{Dir: "core/bad", Imports: []string{"os", "math/rand/v2", "go.uber.org/zap", m + "adapters/x", m + "tools/y"}},
				{Dir: "adapters/a", Imports: []string{"net/http", "go.uber.org/zap", m + "core/risk", m + "app/internal/guard", m + "verify/cmd", m + "tools/z"}},
				{Dir: "verify/v", Imports: []string{"os", "crypto/ed25519", m + "verify/sub", m + "core/attest", m + "core/attest/opentimestamps", m + "core/risk", "go.uber.org/zap", m + "tools/z"}},
				{Dir: "app/internal/guard", Imports: []string{"os", m + "core/risk", m + "adapters/ports", m + "verify", m + "tools/z"}},
				{Dir: "tools/cmd/t", Imports: []string{"os", m + "core/risk", m + "tools/layercheck"}},
			},
			Files: []string{
				"core/risk/gate.go",
				"core/bad.py",
				"refdata/venues/nse/fees.json",
				"refdata/bad.go",
				"sdk/python/strategy.py",
				"sdk/python/bad.go",
			},
		}
		rep, err := c.Check(in)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, ids(rep.New), []string{
			"adapters/a: imports " + m + "app/internal/guard",
			"adapters/a: imports " + m + "tools/z",
			"adapters/a: imports " + m + "verify/cmd",
			"app/internal/guard: imports " + m + "tools/z",
			"core/bad.py: file type not allowed here",
			"core/bad: imports " + m + "adapters/x",
			"core/bad: imports " + m + "tools/y",
			"core/bad: imports go.uber.org/zap",
			"core/bad: imports math/rand/v2",
			"core/bad: imports os",
			"refdata/bad.go: file type not allowed here",
			"sdk/python/bad.go: file type not allowed here",
			"verify/v: imports " + m + "core/risk",
			"verify/v: imports " + m + "tools/z",
			"verify/v: imports go.uber.org/zap",
		})
		if rep.Packages != 5 {
			t.Errorf("Packages = %d, want 5", rep.Packages)
		}
		if rep.Files != 6 {
			t.Errorf("Files = %d, want 6", rep.Files)
		}
	})

	t.Run("packs", func(t *testing.T) {
		c, err := LoadConfig("rules/packs.rules.json")
		if err != nil {
			t.Fatal(err)
		}
		if c.ModulePrefix != "github.com/GeometerLabs/geometer-packs" {
			t.Fatalf("module_prefix = %q", c.ModulePrefix)
		}
	})
}

func TestImportRules(t *testing.T) {
	c := cfgOf(t, `"go": [{
		"name": "r", "packages": ["core/..."],
		"deny_std": ["net/...", "os"],
		"allow_internal": ["core/...", "gen/..."],
		"allow_third_party": ["go.uber.org/zap"],
		"deny_internal": ["core/secret/..."]
	}]`)
	imports := []string{
		"fmt", "os/signal", // allowed std
		"net", "net/http", "os", // denied std
		mod + "/core/b", mod + "/gen/go/v1", // allowed internal
		mod + "/core/secret/k", mod + "/adapters/x", // deny_internal, not in allow_internal
		"go.uber.org/zap", "go.uber.org/zap/zapcore", // allowed third party
		"go.uber.org/zapx", "github.com/a/b", // other third party
	}
	rep, err := c.Check(Input{Packages: []Package{
		{Dir: "core/a", Imports: imports},
		{Dir: "adapters/a", Imports: imports}, // no rule applies
	}})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids(rep.New), []string{
		"core/a: imports example.com/m/adapters/x",
		"core/a: imports example.com/m/core/secret/k",
		"core/a: imports github.com/a/b",
		"core/a: imports go.uber.org/zapx",
		"core/a: imports net",
		"core/a: imports net/http",
		"core/a: imports os",
	})
	if rep.Packages != 1 {
		t.Errorf("Packages = %d, want 1", rep.Packages)
	}
}

func TestPresenceSemantics(t *testing.T) {
	imports := []string{mod + "/core/b", "go.uber.org/zap"}
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"absent: anything goes", `"packages": ["a"]`, nil},
		{"empty allow_third_party denies third party", `"packages": ["a"], "allow_third_party": []`, []string{"a: imports go.uber.org/zap"}},
		{"empty allow_internal denies internal", `"packages": ["a"], "allow_internal": []`, []string{"a: imports example.com/m/core/b"}},
		{"deny_internal alone leaves the rest alone", `"packages": ["a"], "deny_internal": ["core/..."]`, []string{"a: imports example.com/m/core/b"}},
	} {
		c := cfgOf(t, `"go": [{"name": "r", `+tc.rule+`}]`)
		rep, err := c.Check(Input{Packages: []Package{{Dir: "a", Imports: imports}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Run(tc.name, func(t *testing.T) { equal(t, ids(rep.New), tc.want) })
	}
}

func TestIsolateSiblings(t *testing.T) {
	c := cfgOf(t, `"go": [{"name": "iso", "packages": ["platform/go/internal/*/..."], "isolate_siblings": "platform/go/internal"}]`)
	imp := func(p string) string { return mod + "/" + p }
	rep, err := c.Check(Input{Packages: []Package{
		{Dir: "platform/go/internal/auth", Imports: []string{
			imp("platform/go/internal/auth/store"), // same service
			imp("platform/go/internal/billing"),    // sibling
			imp("platform/go/internal/billing/db"), // sibling, deeper
			imp("platform/go/pkg/shared"),          // outside the isolated root
			imp("core/pricing"),
		}},
		{Dir: "platform/go/internal/auth/store", Imports: []string{imp("platform/go/internal/auth"), imp("platform/go/internal/jobs")}},
		{Dir: "platform/go/cmd/server", Imports: []string{imp("platform/go/internal/auth"), imp("platform/go/internal/jobs")}}, // rule does not apply
	}})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids(rep.New), []string{
		"platform/go/internal/auth/store: imports example.com/m/platform/go/internal/jobs",
		"platform/go/internal/auth: imports example.com/m/platform/go/internal/billing",
		"platform/go/internal/auth: imports example.com/m/platform/go/internal/billing/db",
	})
}

func TestFindCalls(t *testing.T) {
	timeDeny := []string{"time.Now", "time.Since", "time.Sleep"}
	for _, tc := range []struct {
		name string
		src  string
		deny []string
		want []string
	}{
		{"plain call", `package p; import "time"; func f() { _ = time.Now() }`, timeDeny, []string{"time.Now"}},
		{"once per entry", `package p; import "time"; func f() { time.Sleep(1); _ = time.Now(); _ = time.Now() }`, timeDeny, []string{"time.Now", "time.Sleep"}},
		{"method value", `package p; import "time"; var f = time.Since`, timeDeny, []string{"time.Since"}},
		{"allowed identifier", `package p; import "time"; var d = time.Second; func f() { _ = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC) }`, timeDeny, nil},
		{"alias", `package p; import t "time"; func f() { _ = t.Now() }`, timeDeny, []string{"time.Now"}},
		{"alias hides the default name", `package p; import t "time"; func f() { _ = time.Now() }`, timeDeny, nil},
		{"alias bound to another package", `package p; import time "example.com/clock"; func f() { _ = time.Now() }`, timeDeny, nil},
		{"blank import", `package p; import _ "time"; func f() {}`, timeDeny, nil},
		{"not imported", `package p; func f(x clock) { _ = x.Now() }`, timeDeny, nil},
		{"shadowed by parameter", `package p; import "time"; func f(time clock) { _ = time.Now() }`, timeDeny, nil},
		{"shadowed by local", `package p; import "time"; func f() { time := clock{}; _ = time.Now() }`, timeDeny, nil},
		{"versioned path", `package p; import "math/rand/v2"; func f() { _ = rand.IntN(3) }`, []string{"math/rand/v2.IntN"}, []string{"math/rand/v2.IntN"}},
		{"dot import call", `package p; import . "time"; func f() { _ = Now() }`, timeDeny, []string{"time.Now"}},
		{"dot import reference", `package p; import . "time"; var f = Since`, timeDeny, []string{"time.Since"}},
		{"dot import shadowed", `package p; import . "time"; func f() { Now := 1; _ = Now }`, timeDeny, nil},
		{"dot import lookalikes", `package p
			import . "time"
			type T struct{ Now int }
			type I interface{ Since() }
			func (T) Sleep() {}
			func f(t T, x I) int { x.Since(); return t.Now + T{Now: 1}.Now }`, timeDeny, nil},
		{"plain import unaffected by dot rules", `package p; import "time"; func Now() {}; func f() { Now() }`, timeDeny, nil},
	} {
		got, err := FindCalls("x.go", []byte(tc.src), tc.deny)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, err := FindCalls("x.go", []byte("package p; func ("), timeDeny); err == nil {
		t.Error("expected a parse error")
	}
}

func TestDenyCallsThroughCheck(t *testing.T) {
	c := cfgOf(t, `"go": [{"name": "pure", "packages": ["core/..."], "deny_calls": ["time.Now", "time.Since"]}]`)
	files := map[string]string{
		"core/a/a.go": `package a; import "time"; func f() { _ = time.Now(); _ = time.Now() }`,
		"core/a/b.go": `package a; import "time"; func g() time.Duration { return time.Since(time.Time{}) + time.Second }`,
		"core/a/c.go": `package a`,
		"x/y/y.go":    `package y; import "time"; func f() { _ = time.Now() }`,
	}
	rep, err := c.Check(Input{
		Packages: []Package{
			{Dir: "core/a", Files: []string{"a.go", "b.go", "c.go"}},
			{Dir: "x/y", Files: []string{"y.go"}}, // outside the rule
		},
		Read: readMap(files),
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids(rep.New), []string{"core/a/a.go: calls time.Now", "core/a/b.go: calls time.Since"})

	files["core/a/c.go"] = "package a; func ("
	if _, err := c.Check(Input{Packages: []Package{{Dir: "core/a", Files: []string{"c.go"}}}, Read: readMap(files)}); err == nil {
		t.Error("an unparsable file must be an error, not a pass")
	}
	if _, err := c.Check(Input{Packages: []Package{{Dir: "core/a", Files: []string{"gone.go"}}}, Read: readMap(files)}); err == nil {
		t.Error("an unreadable file must be an error")
	}
}

func TestPackageLoadErrors(t *testing.T) {
	c := cfgOf(t, `"go": [{"name": "r", "packages": ["core/..."], "deny_std": ["os"]}]`)
	if _, err := c.Check(Input{Packages: []Package{{Dir: "core/a", Err: "syntax error"}}}); err == nil {
		t.Error("a broken package under a rule must be an error")
	}
	rep, err := c.Check(Input{Packages: []Package{{Dir: "tools/namescan", Err: "syntax error"}}})
	if err != nil || len(rep.Warnings) != 1 || rep.Failed() {
		t.Errorf("a broken package outside every rule should only warn: %v %v", rep.Warnings, err)
	}
}

func TestPythonImports(t *testing.T) {
	src := `import os, sys as system
import a.b.c  # trailing comment
from x.y import z
from . import rel
from .pkg import rel2
from google import genai
from anthropic import (
    Anthropic,  # comment
    AsyncAnthropic as AA,
)
from m import *
"""
import in_docstring
from in_docstring import thing
"""
def f():
    import lazy.mod
    return """import inline_string"""
# import commented_out
import importlib
x = '''
import in_single_quoted
'''
import after
`
	want := []pyImport{
		{Module: "os"}, {Module: "sys"},
		{Module: "a.b.c"},
		{Module: "x.y", Names: []string{"z"}},
		{Module: "google", Names: []string{"genai"}},
		{Module: "anthropic", Names: []string{"Anthropic", "AsyncAnthropic"}},
		{Module: "m"},
		{Module: "lazy.mod"},
		{Module: "importlib"},
		{Module: "after"},
	}
	if got := pythonImports(src); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestDeniedPythonImports(t *testing.T) {
	deny := []string{"anthropic", "google.genai", "dedun_platform.execution"}
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{"import anthropic", []string{"anthropic"}},
		{"import anthropic.types", []string{"anthropic.types"}},
		{"import anthropicx", nil},
		{"from anthropic import A, B", []string{"anthropic"}},
		{"from google import genai", []string{"google.genai"}},
		{"from google import auth", nil},
		{"from google.genai import types", []string{"google.genai"}},
		{"import google.generativeai", nil},
		{"from dedun_platform import api, execution", []string{"dedun_platform.execution"}},
		{"from dedun_platform.execution.orders import place", []string{"dedun_platform.execution.orders"}},
		{"from . import anthropic", nil},
	} {
		if got := deniedPythonImports(pythonImports(tc.src), deny); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestPythonRules(t *testing.T) {
	c := cfgOf(t, `"python": [
		{"name": "no llm sdks", "under": "py/research", "deny_imports": ["anthropic"]},
		{"name": "no execution", "under": "py/research", "deny_imports": ["dedun_platform.execution"]},
		{"name": "models isolated", "under": "py/models", "deny_imports": ["py_research"]}
	]`)
	files := map[string]string{
		"py/research/a.py":     "import anthropic\nfrom dedun_platform import execution\nimport json\n",
		"py/research/sub/b.py": "from anthropic import Anthropic\n",
		"py/research/notes.md": "import anthropic",
		"py/researchx/c.py":    "import anthropic",
		"py/models/m.py":       "import py_research.x\nimport anthropic\n",
	}
	var list []string
	for f := range files {
		list = append(list, f)
	}
	rep, err := c.Check(Input{Files: list, Read: readMap(files)})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids(rep.New), []string{
		"py/models/m.py: imports py_research.x",
		"py/research/a.py: imports anthropic",
		"py/research/a.py: imports dedun_platform.execution",
		"py/research/sub/b.py: imports anthropic",
	})
	if rep.Files != 3 {
		t.Errorf("Files = %d, want 3 (only .py files under a rule)", rep.Files)
	}
	if _, err := c.Check(Input{Files: []string{"py/models/gone.py"}, Read: readMap(nil)}); err == nil {
		t.Error("an unreadable Python file must be an error")
	}
}

func TestFileRules(t *testing.T) {
	c := cfgOf(t, `"files": [
		{"name": "contracts", "under": "contracts", "except": ["contracts/gen/"], "deny_ext": [".go", ".py"]},
		{"name": "interface", "under": "interface", "deny_ext": [".go"]}
	]`)
	rep, err := c.Check(Input{Files: []string{
		"contracts/schemas/v1/a.json",
		"contracts/hand.go",
		"contracts/Tool.PY",
		"contracts/gen/go/v1/types.go",
		"contracts/gen-extra/x.go", // "contracts/gen/" is a prefix, so this is not excepted
		"contractsx/y.go",          // not under contracts
		"interface/app/main.go",
		"interface/app/main.js",
		"hand.go",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range rep.New {
		if len(v.Rules) != 1 {
			t.Errorf("%s: rules %q", v.ID, v.Rules)
		}
	}
	equal(t, ids(rep.New), []string{
		"contracts/Tool.PY: file type not allowed here",
		"contracts/gen-extra/x.go: file type not allowed here",
		"contracts/hand.go: file type not allowed here",
		"interface/app/main.go: file type not allowed here",
	})
	if rep.Files != 6 {
		t.Errorf("Files = %d, want 6 (excepted and out-of-scope files do not count)", rep.Files)
	}
}

func TestBaseline(t *testing.T) {
	c := cfgOf(t, `"go": [
		{"name": "no os", "packages": ["core/..."], "deny_std": ["os"]},
		{"name": "no tools", "packages": ["core/...", "adapters/..."], "deny_internal": ["tools/..."]}
	],
	"baseline": [
		{"id": "core/a: imports os", "reason": "legacy"},
		{"id": "core/gone: imports os", "reason": "fixed since"},
		{"id": "adapters/z: imports example.com/m/tools/x", "reason": "legacy"}
	]`)
	in := Input{Packages: []Package{
		{Dir: "core/a", Imports: []string{"os", "example.com/m/tools/x"}},
		{Dir: "core/b", Imports: []string{"os"}},
		{Dir: "adapters/z", Imports: []string{"example.com/m/tools/x"}},
	}}
	rep, err := c.Check(in)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids(rep.New), []string{"core/a: imports example.com/m/tools/x", "core/b: imports os"})
	equal(t, ids(rep.Known), []string{"adapters/z: imports example.com/m/tools/x", "core/a: imports os"})
	equal(t, rep.Stale, []string{"core/gone: imports os"})
	if !rep.Failed() {
		t.Error("new violations and stale entries must fail the run")
	}

	// Fix everything that is new and drop the stale entry: clean.
	c.Baseline = c.Baseline[:1]
	c.Baseline = append(c.Baseline, BaselineEntry{ID: "adapters/z: imports example.com/m/tools/x", Reason: "legacy"})
	in.Packages = []Package{{Dir: "core/a", Imports: []string{"os"}}, in.Packages[2]}
	if rep, err = c.Check(in); err != nil || rep.Failed() || len(rep.Known) != 2 {
		t.Errorf("expected a clean run with 2 known: %+v %v", rep, err)
	}

	// A stale entry alone fails.
	c.Baseline = append(c.Baseline, BaselineEntry{ID: "core/q: imports os", Reason: "x"})
	if rep, _ = c.Check(in); !rep.Failed() || len(rep.New) != 0 || len(rep.Stale) != 1 {
		t.Errorf("a stale entry alone must fail: %+v", rep)
	}
}

func TestMergedRules(t *testing.T) {
	c := cfgOf(t, `"go": [
		{"name": "pure", "packages": ["core/..."], "allow_internal": ["core/..."]},
		{"name": "only tools", "packages": ["core/..."], "deny_internal": ["tools/..."]}
	]`)
	rep, err := c.Check(Input{Packages: []Package{{Dir: "core/a", Imports: []string{mod + "/tools/x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.New) != 1 || !slices.Equal(rep.New[0].Rules, []string{"pure", "only tools"}) {
		t.Errorf("one ID reported by two rules must appear once with both names: %+v", rep.New)
	}
}

func TestWriteReport(t *testing.T) {
	rep := Report{
		New:      []Violation{{ID: "core/a: imports os", Rules: []string{"pure", "other"}}},
		Known:    []Violation{{ID: "core/b: imports log", Rules: []string{"pure"}}},
		Stale:    []string{"core/c: imports net"},
		Packages: 3,
		Files:    9,
	}
	var buf bytes.Buffer
	rep.Write(&buf, false)
	want := "core/a: imports os  [pure; other]\n" +
		"stale baseline entry: core/c: imports net (remove it)\n" +
		"layercheck: 3 Go packages, 9 files checked; 1 violations, 1 known (baseline)\n"
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
	buf.Reset()
	rep.Write(&buf, true)
	if !strings.Contains(buf.String(), "known: core/b: imports log  [pure]\n") {
		t.Errorf("-v must list known violations:\n%s", buf.String())
	}
}

func TestLoadParsers(t *testing.T) {
	pkgs, err := decodeGoList(strings.NewReader(`{"Dir": "/r/core/a", "GoFiles": ["a.go"], "Imports": ["fmt", "os"]}
{"Dir": "/r/core/b", "Error": {"Err": "boom\n"}}`))
	if err != nil || len(pkgs) != 2 || pkgs[0].Imports[1] != "os" || pkgs[1].Error.Err != "boom\n" {
		t.Fatalf("decodeGoList: %+v %v", pkgs, err)
	}
	if pkgs, err = decodeGoList(strings.NewReader("")); err != nil || len(pkgs) != 0 {
		t.Errorf("an empty stream is a module without packages: %v %v", pkgs, err)
	}
	if _, err = decodeGoList(strings.NewReader("{")); err == nil {
		t.Error("truncated JSON must be an error")
	}

	dirs, err := parseWorkDirs([]byte(`{"Go": "1.25.1", "Use": [{"DiskPath": "./adapters"}, {"DiskPath": "./core"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, dirs, []string{"./adapters", "./core"})

	equal(t, parseLsFiles([]byte("b.go\x00a/c.py\x00\x00b.go\x00")), []string{"a/c.py", "b.go"})
	equal(t, parseLsFiles(nil), nil)

	tmp := t.TempDir()
	root, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "core", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Dir is given through the possibly symlinked temp path, root is resolved.
	p, ok := goListPackage{Dir: filepath.Join(tmp, "core", "x"), GoFiles: []string{"x.go"}, Imports: []string{"os"}}.toPackage(root)
	if !ok || p.Dir != "core/x" || p.Err != "" || len(p.Files) != 1 {
		t.Errorf("toPackage = %+v, %v", p, ok)
	}
	p, ok = goListPackage{Dir: tmp, Error: &struct{ Err string }{" bad "}}.toPackage(root)
	if !ok || p.Dir != "." || p.Err != "bad" {
		t.Errorf("root package: %+v, %v", p, ok)
	}
	if _, ok = (goListPackage{Dir: filepath.Dir(tmp)}).toPackage(root); ok {
		t.Error("a package outside the root must be skipped")
	}
	if got, err := ResolveRoot(tmp); err != nil || got != root {
		t.Errorf("ResolveRoot = %q, %v; want %q", got, err, root)
	}
}

func TestEmptyInput(t *testing.T) {
	c := cfgOf(t, `"go": [{"name": "r", "packages": ["a"], "deny_std": ["os"]}]`)
	rep, err := c.Check(Input{})
	if err != nil || rep.Failed() || rep.Packages != 0 || rep.Files != 0 {
		t.Errorf("%+v %v", rep, err)
	}
}
