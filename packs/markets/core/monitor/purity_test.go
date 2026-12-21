package monitor_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package is pure: it reads no clock, no file, no network and no global
// random source. Every time it uses arrives as an argument and its randomness
// comes from the seeded generator of core/validation/resample. This test reads
// the package's own source and fails on an import or a call that would break
// that, so the property does not depend on a reviewer noticing.
func TestPackageIsPure(t *testing.T) {
	banned := map[string]bool{
		"os": true, "os/exec": true, "os/signal": true, "io/fs": true, "io/ioutil": true,
		"net": true, "net/http": true, "log": true, "log/slog": true,
		"math/rand": true, "math/rand/v2": true, "crypto/rand": true,
		"syscall": true, "unsafe": true, "plugin": true, "runtime/debug": true,
	}
	clock := map[string]bool{
		"Now": true, "Since": true, "Until": true, "LoadLocation": true, "LoadLocationFromTZData": true,
		"Sleep": true, "After": true, "AfterFunc": true, "Tick": true, "NewTicker": true, "NewTimer": true, "Local": true,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if banned[path] {
				t.Errorf("%s imports %q", name, path)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && clock[sel.Sel.Name] {
				t.Errorf("%s: %s uses time.%s", name, fset.Position(sel.Pos()), sel.Sel.Name)
			}
			return true
		})
		// No package-level mutable state: only constants, functions, types and the errors and
		// lookup values the file declares once.
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				for _, id := range spec.(*ast.ValueSpec).Names {
					if id.Name == "_" || strings.HasPrefix(id.Name, "Err") || id.Name == "costRounding" || id.Name == "bpsFactor" || id.Name == "oneBPS" {
						continue
					}
					t.Errorf("%s: package-level variable %s; only errors and decimal constants are allowed", name, id.Name)
				}
			}
		}
	}
	if checked < 8 {
		t.Fatalf("checked only %d source files; the scan is looking in the wrong place", checked)
	}
}
