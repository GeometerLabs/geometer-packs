// From dedun/tools/layercheck/source.go, 5 Dec 2026; changes: added source header.
//
// Parses Go ASTs to detect forbidden function/symbol references (such as
// non-deterministic wall-clock calls in core/) and extracts Python import
// statements for optional Python layer rules.
package layercheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// FindCalls parses one Go source file and returns, sorted, the deny entries
// ("time.Now" = import path + "." + identifier) that it calls or references.
//
// Qualified uses are matched through the file's import names (aliases
// included; "_" imports are ignored). Dot-imported identifiers are matched as
// bare identifiers. Shadowing is detected with the parser's per-file object
// resolution (ident.Obj != nil means a local declaration), so a package-level
// declaration in another file of the same package is not seen; that cannot
// clash with an import in compilable code.
func FindCalls(name string, src []byte, deny []string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		return nil, err
	}
	byPath := map[string]map[string]string{} // import path -> identifier -> deny entry
	for _, d := range deny {
		i := strings.LastIndex(d, ".")
		if i <= 0 {
			continue
		}
		if byPath[d[:i]] == nil {
			byPath[d[:i]] = map[string]string{}
		}
		byPath[d[:i]][d[i+1:]] = d
	}
	qualified := map[string]string{} // local package name -> import path
	dotted := map[string]string{}    // dot-imported identifier -> deny entry
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		idents := byPath[p]
		switch {
		case idents == nil:
		case imp.Name == nil:
			qualified[packageName(p)] = p
		case imp.Name.Name == ".":
			for id, entry := range idents {
				dotted[id] = entry
			}
		case imp.Name.Name != "_":
			qualified[imp.Name.Name] = p
		}
	}

	found := map[string]bool{}
	skip := map[*ast.Ident]bool{} // identifiers that are not references to a dot-imported name
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			if n.Name != nil {
				skip[n.Name] = true
			}
		case *ast.FuncDecl:
			skip[n.Name] = true // method names are never resolved
		case *ast.KeyValueExpr:
			if k, ok := n.Key.(*ast.Ident); ok {
				skip[k] = true
			}
		case *ast.SelectorExpr:
			skip[n.Sel] = true
			if x, ok := n.X.(*ast.Ident); ok && x.Obj == nil {
				if entry, ok := byPath[qualified[x.Name]][n.Sel.Name]; ok {
					found[entry] = true
				}
			}
		case *ast.Ident:
			if entry, ok := dotted[n.Name]; ok && n.Obj == nil && !skip[n] {
				found[entry] = true
			}
		}
		return true
	})
	out := make([]string, 0, len(found))
	for e := range found {
		out = append(out, e)
	}
	sort.Strings(out)
	return out, nil
}

var majorVersionRe = regexp.MustCompile(`^v[0-9]+$`)

// packageName guesses the package name from an import path: the last element,
// or the one before it for a major-version suffix such as math/rand/v2.
func packageName(p string) string {
	parts := strings.Split(p, "/")
	last := parts[len(parts)-1]
	if len(parts) > 1 && majorVersionRe.MatchString(last) {
		return parts[len(parts)-2]
	}
	return last
}

// pyImport is one Python import statement. Names is set only for
// "from Module import Names": each Module.Name may itself be a module.
type pyImport struct {
	Module string
	Names  []string
}

var (
	pyImportRe = regexp.MustCompile(`^\s*import\s+(.+)`)
	pyFromRe   = regexp.MustCompile(`^\s*from\s+([\w.]+)\s+import\b(.*)`)
	pyNameStrp = strings.NewReplacer("(", " ", ")", " ", `\`, " ")
)

// pythonImports extracts import statements line by line. Relative imports
// are skipped. Lines inside triple-quoted strings are ignored on a
// best-effort basis (an odd number of delimiters on a line toggles the state).
func pythonImports(src string) []pyImport {
	var out []pyImport
	var quote string // triple-quote delimiter we are inside, if any
	open := -1       // index in out of a from-import whose "(" list continues
	for _, line := range strings.Split(src, "\n") {
		if quote != "" {
			if strings.Contains(line, quote) {
				quote = ""
			}
			continue
		}
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if open >= 0 {
			out[open].Names = append(out[open].Names, pyNames(line)...)
			if strings.Contains(line, ")") {
				open = -1
			}
			continue
		}
		if m := pyFromRe.FindStringSubmatch(line); m != nil {
			if !strings.HasPrefix(m[1], ".") {
				out = append(out, pyImport{Module: m[1], Names: pyNames(m[2])})
				if strings.Contains(m[2], "(") && !strings.Contains(m[2], ")") {
					open = len(out) - 1
				}
			}
			continue
		}
		if m := pyImportRe.FindStringSubmatch(line); m != nil {
			for _, part := range strings.Split(m[1], ",") {
				if f := strings.Fields(part); len(f) > 0 {
					out = append(out, pyImport{Module: f[0]})
				}
			}
			continue
		}
		for _, q := range []string{`"""`, `'''`} {
			if strings.Count(line, q)%2 == 1 {
				quote = q
				break
			}
		}
	}
	return out
}

// pyNames lists the imported names in the tail of a from-import line.
func pyNames(s string) []string {
	var names []string
	for _, part := range strings.Split(pyNameStrp.Replace(s), ",") {
		if f := strings.Fields(part); len(f) > 0 && f[0] != "*" {
			names = append(names, f[0])
		}
	}
	return names
}

// deniedPythonImports returns the modules in imps that equal or sit below a
// denied module. "from google import genai" counts as google.genai, but a
// statement reports at most its own module when that already matches, so
// "from anthropic import A, B" yields just "anthropic".
func deniedPythonImports(imps []pyImport, deny []string) []string {
	hit := func(mod string) bool {
		return slices.ContainsFunc(deny, func(d string) bool { return mod == d || strings.HasPrefix(mod, d+".") })
	}
	var out []string
	for _, im := range imps {
		if hit(im.Module) {
			out = append(out, im.Module)
			continue
		}
		for _, n := range im.Names {
			if sub := im.Module + "." + n; hit(sub) {
				out = append(out, sub)
			}
		}
	}
	return out
}
