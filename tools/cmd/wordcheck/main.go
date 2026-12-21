// Command wordcheck enforces claim and wording discipline across Geometer
// repositories and industry domain packs.
//
// Usage:
//
//	wordcheck [--root <dir>] [--rules <rules.json>] [--preset commerce|markets] [--no-default-allow] [paths...]
//
// Design:
//   - Rules are supplied via `--rules <rules.json>` or selected from built-in
//     domain presets (`--preset commerce` or `--preset markets`).
//   - Markdown files are scanned line-by-line with fenced code blocks and
//     inline code spans stripped so code identifiers never trigger false
//     positives.
//   - Go source files are parsed with go/ast so only user-facing string
//     literals (excluding import paths and struct tags) are inspected.
//   - Python source files are scanned for comments and string literals only.
//   - Specific lines may be exempted with `// wordcheck:ignore`,
//     `# wordcheck:ignore`, or `<!-- wordcheck:ignore -->`; whole files may
//     opt out with `wordcheck:ignore-file` in the first 5 lines.
//
// Exit status:
//   - 0: clean (zero prohibited claims found)
//   - 1: one or more prohibited claims found
//   - 2: usage, rules parsing, or runtime error
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed presets/*.json
var presetFS embed.FS

// RuleSpec defines one prohibited term and its regular expression in JSON.
type RuleSpec struct {
	Term    string `json:"term"`
	Pattern string `json:"pattern"`
}

// RulesFile is the JSON configuration schema accepted by --rules.
type RulesFile struct {
	Name           string     `json:"name"`
	Prohibited     []RuleSpec `json:"prohibited"`
	ExemptPatterns []string   `json:"exempt_patterns"`
	Targets        []string   `json:"targets"`
	Allowlist      []string   `json:"allowlist"`
}

type compiledRule struct {
	term string
	re   *regexp.Regexp
}

type ruleSet struct {
	name      string
	rules     []compiledRule
	exempt    []*regexp.Regexp
	targets   []string
	allowlist []string
}

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"testdata":     true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"__pycache__":  true,
}

type violation struct {
	Path  string
	Line  int
	Term  string
	Match string
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fsFlags := flag.NewFlagSet("wordcheck", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)
	rootFlag := fsFlags.String("root", "", "repository root (default: git rev-parse --show-toplevel)")
	rulesFlag := fsFlags.String("rules", "", "wordcheck rules JSON file (overrides --preset)")
	presetFlag := fsFlags.String("preset", "commerce", "built-in rule preset: commerce | markets")
	noDefaultAllow := fsFlags.Bool("no-default-allow", false, "disable rules allowlist")
	if err := fsFlags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "wordcheck: %v\n", err)
		return 2
	}

	rs, err := loadRuleSet(*rulesFlag, *presetFlag)
	if err != nil {
		return fail(err)
	}

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		return fail(err)
	}

	explicit := fsFlags.Args()
	targets := explicit
	requireExists := true
	if len(targets) == 0 {
		targets = rs.targets
		requireExists = false
	}

	var allow []string
	if !*noDefaultAllow {
		allow = rs.allowlist
	}

	checked, violations, err := rs.scanTargets(root, targets, requireExists, allow)
	if err != nil {
		return fail(err)
	}

	for _, v := range violations {
		fmt.Fprintf(stdout, "%s:%d: prohibited claim %q (matched %q)\n", v.Path, v.Line, v.Term, v.Match)
	}
	fmt.Fprintf(stdout, "wordcheck: %d files checked; %d violations\n", checked, len(violations))
	if len(violations) > 0 {
		return 1
	}
	return 0
}

func loadRuleSet(rulesPath, preset string) (*ruleSet, error) {
	var data []byte
	var err error
	if rulesPath != "" {
		data, err = os.ReadFile(rulesPath)
		if err != nil {
			return nil, fmt.Errorf("reading rules %s: %w", rulesPath, err)
		}
	} else {
		data, err = presetFS.ReadFile("presets/" + preset + ".json")
		if err != nil {
			return nil, fmt.Errorf("unknown preset %q (expected commerce or markets, or pass --rules)", preset)
		}
	}
	return compileRuleSet(data)
}

func compileRuleSet(data []byte) (*ruleSet, error) {
	var rf RulesFile
	if err := json.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("decoding wordcheck rules: %w", err)
	}
	if len(rf.Prohibited) == 0 {
		return nil, errors.New("wordcheck rules must define at least one prohibited entry")
	}
	rs := &ruleSet{
		name:      rf.Name,
		targets:   rf.Targets,
		allowlist: rf.Allowlist,
	}
	for _, spec := range rf.Prohibited {
		if spec.Term == "" || spec.Pattern == "" {
			return nil, fmt.Errorf("invalid prohibited rule %+v: term and pattern required", spec)
		}
		re, err := regexp.Compile(spec.Pattern)
		if err != nil {
			return nil, fmt.Errorf("compiling pattern for %q: %w", spec.Term, err)
		}
		rs.rules = append(rs.rules, compiledRule{term: spec.Term, re: re})
	}
	for _, pat := range rf.ExemptPatterns {
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("compiling exempt pattern %q: %w", pat, err)
		}
		rs.exempt = append(rs.exempt, re)
	}
	return rs, nil
}

func (rs *ruleSet) scanTargets(root string, targets []string, requireExists bool, allow []string) (int, []violation, error) {
	seen := map[string]bool{}
	var files []string

	for _, t := range targets {
		abs := t
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, filepath.FromSlash(t))
		}
		fi, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && !requireExists {
				continue
			}
			return 0, nil, err
		}
		if !fi.IsDir() {
			if !seen[abs] {
				seen[abs] = true
				files = append(files, abs)
			}
			continue
		}
		err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if skipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !isScannableFile(p) {
				return nil
			}
			if !seen[p] {
				seen[p] = true
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return 0, nil, err
		}
	}

	sort.Strings(files)

	var violations []violation
	checked := 0
	for _, abs := range files {
		rel := relPath(root, abs)
		if isAllowlisted(rel, allow) {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return checked, nil, err
		}
		if hasFileIgnore(string(data)) {
			continue
		}
		checked++
		vs, err := rs.scanFile(rel, data)
		if err != nil {
			return checked, nil, err
		}
		violations = append(violations, vs...)
	}

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].Path != violations[j].Path {
			return violations[i].Path < violations[j].Path
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].Term < violations[j].Term
	})
	return checked, violations, nil
}

func isScannableFile(path string) bool {
	if strings.HasSuffix(path, "_test.go") {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".mdx", ".txt", ".html", ".htm", ".tmpl", ".go", ".py", ".ts", ".js":
		return true
	default:
		return false
	}
}

func isAllowlisted(rel string, allow []string) bool {
	rel = filepath.ToSlash(rel)
	for _, a := range allow {
		if strings.HasSuffix(a, "/") {
			if strings.HasPrefix(rel, a) {
				return true
			}
		} else if rel == a {
			return true
		}
	}
	return false
}

func hasFileIgnore(src string) bool {
	lines := strings.SplitN(src, "\n", 6)
	for i := 0; i < len(lines) && i < 5; i++ {
		if strings.Contains(lines[i], "wordcheck:ignore-file") {
			return true
		}
	}
	return false
}

func hasLineIgnore(line string) bool {
	return strings.Contains(line, "wordcheck:ignore") && !strings.Contains(line, "wordcheck:ignore-file")
}

func (rs *ruleSet) scanFile(rel string, data []byte) ([]violation, error) {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".go":
		return rs.scanGoFile(rel, data)
	case ".py":
		return rs.scanPythonFile(rel, string(data)), nil
	case ".md", ".mdx":
		return rs.scanMarkdown(rel, string(data)), nil
	default:
		return rs.scanPlainText(rel, string(data)), nil
	}
}

var (
	inlineCodeRe        = regexp.MustCompile("`[^`]*`")
	htmlCodeRe          = regexp.MustCompile(`(?is)<(?:code|pre)\b[^>]*>.*?</(?:code|pre)>`)
	pyStringOrCommentRe = regexp.MustCompile(`"""[\s\S]*?"""|'''[\s\S]*?'''|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|#[^\n]*`)
)

func (rs *ruleSet) scanMarkdown(rel, src string) []violation {
	lines := strings.Split(src, "\n")
	var out []violation
	inFence := false
	fenceChar := byte(0)
	prevIgnore := false

	for idx, raw := range lines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(raw)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") {
				inFence, fenceChar = true, '`'
				prevIgnore = false
				continue
			}
			if strings.HasPrefix(trimmed, "~~~") {
				inFence, fenceChar = true, '~'
				prevIgnore = false
				continue
			}
		} else {
			if (fenceChar == '`' && strings.HasPrefix(trimmed, "```")) ||
				(fenceChar == '~' && strings.HasPrefix(trimmed, "~~~")) {
				inFence = false
			}
			prevIgnore = false
			continue
		}
		if hasLineIgnore(raw) {
			prevIgnore = isCommentOnlyLine(trimmed)
			continue
		}
		if prevIgnore {
			prevIgnore = false
			continue
		}
		cleaned := inlineCodeRe.ReplaceAllString(raw, " ")
		out = append(out, rs.checkLineText(rel, lineNo, cleaned)...)
	}
	return out
}

func (rs *ruleSet) scanPlainText(rel, src string) []violation {
	cleanedSrc := htmlCodeRe.ReplaceAllStringFunc(src, func(m string) string {
		return strings.Repeat("\n", strings.Count(m, "\n"))
	})
	lines := strings.Split(cleanedSrc, "\n")
	var out []violation
	prevIgnore := false
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if hasLineIgnore(raw) {
			prevIgnore = isCommentOnlyLine(trimmed)
			continue
		}
		if prevIgnore {
			prevIgnore = false
			continue
		}
		out = append(out, rs.checkLineText(rel, idx+1, raw)...)
	}
	return out
}

func (rs *ruleSet) scanGoFile(rel string, data []byte) ([]violation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, data, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", rel, err)
	}
	lines := strings.Split(string(data), "\n")
	skipLits := map[*ast.BasicLit]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			if n.Path != nil {
				skipLits[n.Path] = true
			}
		case *ast.Field:
			if n.Tag != nil {
				skipLits[n.Tag] = true
			}
		}
		return true
	})

	var out []violation
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || skipLits[lit] {
			return true
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		startLine := fset.Position(lit.Pos()).Line
		if startLine >= 2 && startLine-2 < len(lines) && hasLineIgnore(lines[startLine-2]) {
			return true
		}
		for offset, part := range strings.Split(val, "\n") {
			lineNo := startLine + offset
			if lineNo >= 1 && lineNo-1 < len(lines) && hasLineIgnore(lines[lineNo-1]) {
				continue
			}
			out = append(out, rs.checkLineText(rel, lineNo, part)...)
		}
		return true
	})
	return out, nil
}

func (rs *ruleSet) scanPythonFile(rel, src string) []violation {
	lines := strings.Split(src, "\n")
	ignoredLines := map[int]bool{}
	for idx, raw := range lines {
		lineNo := idx + 1
		if hasLineIgnore(raw) {
			ignoredLines[lineNo] = true
			if isCommentOnlyLine(strings.TrimSpace(raw)) {
				ignoredLines[lineNo+1] = true
			}
		}
	}

	var out []violation
	for _, loc := range pyStringOrCommentRe.FindAllStringIndex(src, -1) {
		startLine := 1 + strings.Count(src[:loc[0]], "\n")
		tokenText := src[loc[0]:loc[1]]
		for offset, part := range strings.Split(tokenText, "\n") {
			lineNo := startLine + offset
			if ignoredLines[lineNo] {
				continue
			}
			out = append(out, rs.checkLineText(rel, lineNo, part)...)
		}
	}
	return out
}

func isCommentOnlyLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, "#") ||
		(strings.HasPrefix(trimmed, "<!--") && strings.HasSuffix(trimmed, "-->"))
}

func (rs *ruleSet) checkLineText(rel string, lineNo int, text string) []violation {
	for _, pat := range rs.exempt {
		text = pat.ReplaceAllString(text, " ")
	}
	var out []violation
	for _, r := range rs.rules {
		if m := r.re.FindString(text); m != "" {
			out = append(out, violation{
				Path:  rel,
				Line:  lineNo,
				Term:  r.term,
				Match: m,
			})
		}
	}
	return out
}

func relPath(root, abs string) string {
	if r, err := filepath.Rel(root, abs); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(abs)
}

func resolveRoot(root string) (string, error) {
	if root == "" {
		var stderr bytes.Buffer
		cmd := exec.Command("git", "rev-parse", "--show-toplevel")
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git rev-parse --show-toplevel: %w\n%s", err, strings.TrimSpace(stderr.String()))
		}
		root = strings.TrimSpace(string(out))
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
