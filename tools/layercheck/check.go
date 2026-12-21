// From dedun/tools/layercheck/check.go, 5 Dec 2026; changes: added source header.
//
// Evaluates layer rules (Go imports, denied calls, file extensions, Python
// imports) against plain in-memory inputs and partitions violations against
// any configured baseline.
package layercheck

import (
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
)

// Package is what the Go rules need to know about one non-test package.
type Package struct {
	Dir     string   // repo-relative, slash-separated
	Files   []string // non-test Go file names within Dir
	Imports []string // non-test import paths
	Err     string   // load error reported by go list, if any
}

// Input is everything Check looks at, so the rules can run on plain data.
type Input struct {
	Packages []Package
	Files    []string                         // repo-relative paths of all tracked or unignored files
	Read     func(rel string) ([]byte, error) // reads a repo-relative file
}

// Violation is one broken rule. ID is stable and is what the baseline lists;
// Rules names every rule that reports it.
type Violation struct {
	ID    string
	Rules []string
}

// Report is the outcome of a Check.
type Report struct {
	New      []Violation // not in the baseline: these fail the run
	Known    []Violation // matched a baseline entry
	Stale    []string    // baseline IDs that no longer match anything
	Warnings []string

	Packages int // Go packages matched by at least one Go rule
	Files    int // files under at least one file or Python rule
}

// Failed reports whether the run must exit non-zero.
func (r Report) Failed() bool { return len(r.New) > 0 || len(r.Stale) > 0 }

// Kind classifies an import path.
type Kind int

const (
	Std Kind = iota
	Internal
	ThirdParty
)

// Classify sorts an import path into standard library, same-repo ("internal",
// returned repo-relative) or third-party.
func Classify(modulePrefix, imp string) (Kind, string) {
	if rel, ok := strings.CutPrefix(imp, modulePrefix+"/"); ok {
		return Internal, rel
	}
	first, _, _ := strings.Cut(imp, "/")
	if !strings.Contains(first, ".") {
		return Std, imp
	}
	return ThirdParty, imp
}

// Check evaluates every rule and applies the baseline.
func (c *Config) Check(in Input) (Report, error) {
	var col collector
	rep := Report{}
	for _, p := range in.Packages {
		matched := false
		for i := range c.Go {
			r := &c.Go[i]
			if !MatchAny(r.Packages, p.Dir) {
				continue
			}
			matched = true
			if p.Err != "" {
				return rep, fmt.Errorf("package %s: %s", p.Dir, p.Err)
			}
			c.checkImports(&col, r, p)
			if err := checkCalls(&col, r, p, in.Read); err != nil {
				return rep, err
			}
		}
		if matched {
			rep.Packages++
		} else if p.Err != "" {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("package %s has load errors (no rule applies, ignored): %s", p.Dir, p.Err))
		}
	}
	checked := map[string]bool{}
	for _, f := range in.Files {
		for _, r := range c.Files {
			if !under(r.Under, f) || slices.ContainsFunc(r.Except, func(e string) bool { return strings.HasPrefix(f, e) }) {
				continue
			}
			checked[f] = true
			if slices.Contains(r.DenyExt, strings.ToLower(path.Ext(f))) {
				col.add(f+": file type not allowed here", r.Name)
			}
		}
		var imps []pyImport
		parsed := false
		for _, r := range c.Python {
			if !under(r.Under, f) || path.Ext(f) != ".py" {
				continue
			}
			checked[f] = true
			if !parsed {
				src, err := in.Read(f)
				if err != nil {
					return rep, err
				}
				imps, parsed = pythonImports(string(src)), true
			}
			for _, m := range deniedPythonImports(imps, r.DenyImports) {
				col.add(f+": imports "+m, r.Name)
			}
		}
	}
	rep.Files = len(checked)
	rep.New, rep.Known, rep.Stale = c.applyBaseline(col.sorted())
	return rep, nil
}

func (c *Config) checkImports(col *collector, r *GoRule, p Package) {
	for _, imp := range p.Imports {
		kind, rel := Classify(c.ModulePrefix, imp)
		bad := false
		switch kind {
		case Std:
			bad = MatchAny(r.DenyStd, imp)
		case Internal:
			bad = MatchAny(r.DenyInternal, rel) ||
				(r.AllowInternal != nil && !MatchAny(*r.AllowInternal, rel)) ||
				(r.IsolateSiblings != "" && crossesSiblings(r.IsolateSiblings, p.Dir, rel))
		case ThirdParty:
			bad = r.AllowThirdParty != nil && !slices.ContainsFunc(*r.AllowThirdParty, func(a string) bool {
				return imp == a || strings.HasPrefix(imp, a+"/")
			})
		}
		if bad {
			col.add(p.Dir+": imports "+imp, r.Name)
		}
	}
}

// crossesSiblings reports whether dir and target are under different
// children of root, e.g. root/a/x importing root/b/y.
func crossesSiblings(root, dir, target string) bool {
	child := func(p string) (string, bool) {
		rest, ok := strings.CutPrefix(p, root+"/")
		name, _, _ := strings.Cut(rest, "/")
		return name, ok
	}
	x, ok1 := child(dir)
	y, ok2 := child(target)
	return ok1 && ok2 && x != y
}

func checkCalls(col *collector, r *GoRule, p Package, read func(string) ([]byte, error)) error {
	if len(r.DenyCalls) == 0 {
		return nil
	}
	for _, f := range p.Files {
		rel := path.Join(p.Dir, f)
		src, err := read(rel)
		if err != nil {
			return err
		}
		calls, err := FindCalls(rel, src, r.DenyCalls)
		if err != nil {
			return err
		}
		for _, call := range calls {
			col.add(rel+": calls "+call, r.Name)
		}
	}
	return nil
}

// under reports whether file is dir or lies below it.
func under(dir, file string) bool {
	return file == dir || strings.HasPrefix(file, dir+"/")
}

// collector gathers violations, merging those with the same ID.
type collector struct {
	byID map[string]*Violation
}

func (c *collector) add(id, rule string) {
	if c.byID == nil {
		c.byID = map[string]*Violation{}
	}
	v := c.byID[id]
	if v == nil {
		v = &Violation{ID: id}
		c.byID[id] = v
	}
	if !slices.Contains(v.Rules, rule) {
		v.Rules = append(v.Rules, rule)
	}
}

func (c *collector) sorted() []Violation {
	out := make([]Violation, 0, len(c.byID))
	for _, v := range c.byID {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// applyBaseline splits violations into new and known and lists baseline
// entries that match nothing, which is an error so the baseline only shrinks.
func (c *Config) applyBaseline(vs []Violation) (newV, known []Violation, stale []string) {
	inBaseline := map[string]bool{}
	for _, b := range c.Baseline {
		inBaseline[b.ID] = true
	}
	live := map[string]bool{}
	for _, v := range vs {
		if inBaseline[v.ID] {
			known = append(known, v)
			live[v.ID] = true
		} else {
			newV = append(newV, v)
		}
	}
	for id := range inBaseline {
		if !live[id] {
			stale = append(stale, id)
		}
	}
	sort.Strings(stale)
	return newV, known, stale
}

// Write prints the report: one line per new violation, stale baseline
// entries, known violations when verbose, then the summary line.
func (r Report) Write(w io.Writer, verbose bool) {
	line := func(prefix string, v Violation) {
		fmt.Fprintf(w, "%s%s  [%s]\n", prefix, v.ID, strings.Join(v.Rules, "; "))
	}
	for _, v := range r.New {
		line("", v)
	}
	for _, id := range r.Stale {
		fmt.Fprintf(w, "stale baseline entry: %s (remove it)\n", id)
	}
	if verbose {
		for _, v := range r.Known {
			line("known: ", v)
		}
	}
	fmt.Fprintf(w, "layercheck: %d Go packages, %d files checked; %d violations, %d known (baseline)\n",
		r.Packages, r.Files, len(r.New), len(r.Known))
}
