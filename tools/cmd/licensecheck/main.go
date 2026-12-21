// Command licensecheck is an offline third-party dependency licence scanner
// shared across Geometer repositories and industry domain packs.
//
// Usage:
//
//	licensecheck [--root <dir>] [--module-prefix <prefix>] [--rules <rules.json>] [-v]
//
// Purpose: enforce Geometer's permissive-only dependency licence policy without
// network access or third-party scanner dependencies. It inspects compiled Go
// dependencies across every module in go.work (or a single root go.mod when no
// go.work is present), reads LICENSE*/COPYING* files from each third-party
// module directory (or GOMODCACHE), and inspects sdk/python/pyproject.toml when
// present.
//
// Policy:
//   - Forbidden (exit 1): AGPL, GPL, LGPL, MPL, or any unknown/missing licence.
//   - Allowed (exit 0):   MIT, Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC,
//     Unlicense, CC0-1.0, Public-Domain, and the Go standard library.
//
// Exit status:
//   - 0: clean (all inspected third-party dependencies use allowed licences)
//   - 1: one or more forbidden, missing, or unverified licences found
//   - 2: usage or runtime error
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// rulesConfig is the optional JSON configuration loaded via --rules.
// Unknown fields are intentionally ignored so repositories may pass the same
// rules.json used by layercheck to share module_prefix.
type rulesConfig struct {
	ModulePrefix string `json:"module_prefix"`
	PythonSDKDir string `json:"python_sdk_dir"`
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("licensecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootFlag := fs.String("root", "", "repository root (default: git rev-parse --show-toplevel)")
	rulesFlag := fs.String("rules", "", "optional rules JSON file providing module_prefix and python_sdk_dir")
	prefixFlag := fs.String("module-prefix", "", "internal Go module prefix treated as first-party (overrides rules file)")
	verbose := fs.Bool("v", false, "also print allowed dependencies and detected licences")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "licensecheck: %v\n", err)
		return 2
	}

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		return fail(err)
	}

	cfg := rulesConfig{PythonSDKDir: filepath.Join("sdk", "python")}
	if *rulesFlag != "" {
		loaded, err := loadRulesConfig(*rulesFlag)
		if err != nil {
			return fail(err)
		}
		if loaded.ModulePrefix != "" {
			cfg.ModulePrefix = loaded.ModulePrefix
		}
		if loaded.PythonSDKDir != "" {
			cfg.PythonSDKDir = loaded.PythonSDKDir
		}
	}
	if *prefixFlag != "" {
		cfg.ModulePrefix = *prefixFlag
	}
	cfg.ModulePrefix = strings.TrimRight(cfg.ModulePrefix, "/")

	report, err := checkRepo(root, cfg)
	if err != nil {
		return fail(err)
	}

	report.write(stdout, *verbose)
	if len(report.Failures) > 0 {
		return 1
	}
	return 0
}

func loadRulesConfig(path string) (rulesConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return rulesConfig{}, err
	}
	var cfg rulesConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return rulesConfig{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	return cfg, nil
}

// finding records the classification result for one dependency or package.
type finding struct {
	Target   string // e.g. "github.com/google/uuid@v1.6.0" or "sdk/python"
	Licenses []string
	Reason   string // non-empty on failure
	File     string // licence file inspected, if any
}

type scanReport struct {
	Allowed  []finding
	Failures []finding
}

func (r scanReport) write(w io.Writer, verbose bool) {
	for _, f := range r.Failures {
		loc := ""
		if f.File != "" {
			loc = " (" + f.File + ")"
		}
		fmt.Fprintf(w, "FAIL %s: %s%s\n", f.Target, f.Reason, loc)
	}
	if verbose {
		for _, a := range r.Allowed {
			fmt.Fprintf(w, "OK   %s: %s\n", a.Target, strings.Join(a.Licenses, ", "))
		}
	}
	fmt.Fprintf(w, "licensecheck: %d third-party dependencies checked; %d allowed, %d failed\n",
		len(r.Allowed)+len(r.Failures), len(r.Allowed), len(r.Failures))
}

func checkRepo(root string, cfg rulesConfig) (scanReport, error) {
	var rep scanReport

	goFindings, err := checkGoModules(root, cfg.ModulePrefix)
	if err != nil {
		return rep, err
	}
	for _, f := range goFindings {
		if f.Reason != "" {
			rep.Failures = append(rep.Failures, f)
		} else {
			rep.Allowed = append(rep.Allowed, f)
		}
	}

	pyFindings, err := checkPythonSDK(root, cfg.PythonSDKDir)
	if err != nil {
		return rep, err
	}
	for _, f := range pyFindings {
		if f.Reason != "" {
			rep.Failures = append(rep.Failures, f)
		} else {
			rep.Allowed = append(rep.Allowed, f)
		}
	}

	sort.Slice(rep.Allowed, func(i, j int) bool { return rep.Allowed[i].Target < rep.Allowed[j].Target })
	sort.Slice(rep.Failures, func(i, j int) bool { return rep.Failures[i].Target < rep.Failures[j].Target })
	return rep, nil
}

// goModule matches the subset of fields emitted by `go list -deps -json ./...`.
type goModule struct {
	Path    string
	Version string
	Main    bool
	Dir     string
	Replace *goModule
	Error   *struct{ Err string }
}

func discoverModuleDirs(root string) ([]string, error) {
	workPath := filepath.Join(root, "go.work")
	if _, err := os.Stat(workPath); err == nil {
		workOut, err := execCmd(root, "go", "work", "edit", "-json", "go.work")
		if err != nil {
			return nil, err
		}
		var work struct {
			Use []struct{ DiskPath string }
		}
		if err := json.Unmarshal(workOut, &work); err != nil {
			return nil, fmt.Errorf("decoding go.work: %w", err)
		}
		dirs := make([]string, 0, len(work.Use))
		for _, u := range work.Use {
			modDir := u.DiskPath
			if !filepath.IsAbs(modDir) {
				modDir = filepath.Join(root, modDir)
			}
			dirs = append(dirs, modDir)
		}
		return dirs, nil
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		return []string{root}, nil
	}
	return nil, nil
}

func checkGoModules(root, modulePrefix string) ([]finding, error) {
	modDirs, err := discoverModuleDirs(root)
	if err != nil {
		return nil, err
	}
	if len(modDirs) == 0 {
		return nil, nil
	}

	modCacheOut, err := execCmd(root, "go", "env", "GOMODCACHE")
	if err != nil {
		return nil, err
	}
	modCache := strings.TrimSpace(string(modCacheOut))

	type goPkg struct {
		Standard bool
		Module   *goModule
	}
	seen := map[string]goModule{}
	for _, modDir := range modDirs {
		out, err := execCmd(modDir, "go", "list", "-deps", "-json", "./...")
		if err != nil {
			if strings.Contains(err.Error(), "matched no packages") || strings.Contains(err.Error(), "no Go files") {
				continue
			}
			return nil, fmt.Errorf("module %s: %w", modDir, err)
		}
		dec := json.NewDecoder(bytes.NewReader(out))
		for {
			var pkg goPkg
			err := dec.Decode(&pkg)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("decoding packages for %s: %w", modDir, err)
			}
			if pkg.Standard || pkg.Module == nil {
				continue
			}
			m := *pkg.Module
			if isInternalModule(root, modDir, modulePrefix, m) {
				continue
			}
			eff := effectiveModule(modDir, m)
			key := eff.Path + "@" + eff.Version
			if existing, ok := seen[key]; !ok || (existing.Dir == "" && eff.Dir != "") {
				seen[key] = eff
			}
		}
	}

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []finding
	for _, k := range keys {
		out = append(out, inspectGoModule(seen[k], modCache))
	}
	return out, nil
}

func isInternalModule(root, callerModDir, modulePrefix string, m goModule) bool {
	if m.Main {
		return true
	}
	if modulePrefix != "" && (m.Path == modulePrefix || strings.HasPrefix(m.Path, modulePrefix+"/")) {
		return true
	}
	if m.Dir != "" && isWithinDir(root, m.Dir) {
		return true
	}
	if m.Replace != nil {
		dir := m.Replace.Dir
		if dir == "" && (strings.HasPrefix(m.Replace.Path, ".") || filepath.IsAbs(m.Replace.Path)) {
			dir = m.Replace.Path
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(callerModDir, dir)
			}
		}
		if dir != "" && isWithinDir(root, dir) {
			return true
		}
	}
	return false
}

func effectiveModule(callerModDir string, m goModule) goModule {
	if m.Replace == nil {
		return m
	}
	r := *m.Replace
	if r.Dir == "" && (strings.HasPrefix(r.Path, ".") || filepath.IsAbs(r.Path)) {
		if filepath.IsAbs(r.Path) {
			r.Dir = r.Path
		} else {
			r.Dir = filepath.Join(callerModDir, r.Path)
		}
	}
	if r.Version == "" {
		r.Version = m.Version
	}
	return r
}

func inspectGoModule(m goModule, modCache string) finding {
	target := m.Path
	if m.Version != "" {
		target += "@" + m.Version
	}
	if m.Error != nil && m.Error.Err != "" {
		return finding{Target: target, Reason: "go list error: " + strings.TrimSpace(m.Error.Err)}
	}

	dir := m.Dir
	if dir == "" && modCache != "" && m.Version != "" {
		candidate := filepath.Join(modCache, filepath.FromSlash(escapeModPath(m.Path))+"@"+escapeModPath(m.Version))
		if fi, err := os.Stat(candidate); err == nil && fi.IsDir() {
			dir = candidate
		}
	}
	if dir == "" {
		return finding{
			Target: target,
			Reason: "module directory not cached locally (cannot inspect licence offline)",
		}
	}

	licFiles, err := findLicenseFiles(dir)
	if err != nil {
		return finding{Target: target, Reason: fmt.Sprintf("reading module directory: %v", err)}
	}
	if len(licFiles) == 0 {
		return finding{Target: target, Reason: fmt.Sprintf("no LICENSE or COPYING file found in %s", dir)}
	}

	var allowed []string
	for _, p := range licFiles {
		data, err := os.ReadFile(p)
		if err != nil {
			return finding{Target: target, File: p, Reason: fmt.Sprintf("reading licence file: %v", err)}
		}
		res := classifyLicenseText(string(data))
		if res.Forbidden != "" {
			return finding{
				Target: target,
				File:   filepath.Base(p),
				Reason: fmt.Sprintf("forbidden licence %s", res.Forbidden),
			}
		}
		for _, lic := range res.Allowed {
			if !slices.Contains(allowed, lic) {
				allowed = append(allowed, lic)
			}
		}
	}
	if len(allowed) == 0 {
		return finding{
			Target: target,
			File:   filepath.Base(licFiles[0]),
			Reason: "unknown or unapproved licence text",
		}
	}
	sort.Strings(allowed)
	return finding{Target: target, Licenses: allowed}
}

func findLicenseFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		upper := strings.ToUpper(e.Name())
		if strings.Contains(upper, "3RD-PARTY") || strings.Contains(upper, "THIRD-PARTY") || strings.Contains(upper, "THIRDPARTY") {
			continue
		}
		if strings.HasPrefix(upper, "LICENSE") ||
			strings.HasPrefix(upper, "LICENCE") ||
			strings.HasPrefix(upper, "COPYING") ||
			strings.HasPrefix(upper, "UNLICENSE") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// licenseResult is the outcome of classifying a licence text or SPDX label.
type licenseResult struct {
	Forbidden string   // non-empty if AGPL, GPL, LGPL, or MPL is detected
	Allowed   []string // approved permissive licence identifiers detected
}

var whitespaceRe = regexp.MustCompile(`\s+`)

// classifyLicenseText inspects raw licence file text or an SPDX identifier.
// Forbidden copyleft licences are checked first so a copyleft notice can never
// be masked by a permissive notice elsewhere in the same file.
func classifyLicenseText(raw string) licenseResult {
	norm := strings.ToLower(strings.TrimSpace(whitespaceRe.ReplaceAllString(raw, " ")))
	if norm == "" {
		return licenseResult{}
	}

	forbiddenChecks := []struct {
		name     string
		patterns []string
	}{
		{"AGPL", []string{
			"gnu affero general public license",
			"agpl-3.0", "agpl-1.0", "agplv3", "agplv1",
			"spdx-license-identifier: agpl",
		}},
		{"LGPL", []string{
			"gnu lesser general public license",
			"gnu library general public license",
			"lgpl-3.0", "lgpl-2.1", "lgpl-2.0", "lgplv3", "lgplv2",
			"spdx-license-identifier: lgpl",
		}},
		{"GPL", []string{
			"gnu general public license",
			"gpl-3.0", "gpl-2.0", "gpl-1.0", "gplv3", "gplv2",
			"spdx-license-identifier: gpl",
		}},
		{"MPL", []string{
			"mozilla public license",
			"mpl-2.0", "mpl-1.1", "mpl-1.0", "mplv2", "mplv1",
			"spdx-license-identifier: mpl",
		}},
	}
	for _, fc := range forbiddenChecks {
		for _, pat := range fc.patterns {
			if strings.Contains(norm, pat) {
				return licenseResult{Forbidden: fc.name}
			}
		}
	}

	var allowed []string
	add := func(name string) {
		if !slices.Contains(allowed, name) {
			allowed = append(allowed, name)
		}
	}

	if norm == "apache-2.0" || norm == "apache 2.0" ||
		strings.Contains(norm, "spdx-license-identifier: apache-2.0") ||
		strings.Contains(norm, "apache.org/licenses/license-2.0") ||
		(strings.Contains(norm, "apache license") && strings.Contains(norm, "version 2.0")) {
		add("Apache-2.0")
	}

	if norm == "mit" || norm == "mit license" ||
		strings.Contains(norm, "spdx-license-identifier: mit") ||
		strings.Contains(norm, "permission is hereby granted, free of charge, to any person obtaining a copy") ||
		strings.Contains(norm, "the mit license") ||
		strings.Contains(norm, "mit license") {
		add("MIT")
	}

	if norm == "bsd-3-clause" || norm == "bsd 3-clause" ||
		strings.Contains(norm, "spdx-license-identifier: bsd-3-clause") ||
		(strings.Contains(norm, "redistribution and use in source and binary forms") &&
			(strings.Contains(norm, "neither the name of") || strings.Contains(norm, "may not be used to endorse or promote"))) {
		add("BSD-3-Clause")
	} else if norm == "bsd-2-clause" || norm == "bsd 2-clause" ||
		strings.Contains(norm, "spdx-license-identifier: bsd-2-clause") ||
		strings.Contains(norm, "redistribution and use in source and binary forms") {
		add("BSD-2-Clause")
	}

	if norm == "isc" || norm == "0bsd" ||
		strings.Contains(norm, "spdx-license-identifier: isc") ||
		strings.Contains(norm, "spdx-license-identifier: 0bsd") ||
		strings.Contains(norm, "permission to use, copy, modify, and/or distribute this software for any purpose with or without fee") ||
		strings.Contains(norm, "permission to use, copy, modify, and distribute this software for any purpose with or without fee") ||
		strings.Contains(norm, "isc license") {
		add("ISC")
	}

	if norm == "unlicense" ||
		strings.Contains(norm, "spdx-license-identifier: unlicense") ||
		strings.Contains(norm, "this is free and unencumbered software released into the public domain") ||
		strings.Contains(norm, "unlicense.org") {
		add("Unlicense")
	}

	if norm == "cc0-1.0" || norm == "cc0" ||
		strings.Contains(norm, "spdx-license-identifier: cc0-1.0") ||
		strings.Contains(norm, "cc0 1.0 universal") ||
		(strings.Contains(norm, "creative commons") && strings.Contains(norm, "cc0")) {
		add("CC0-1.0")
	}

	if strings.Contains(norm, "author disclaims copyright to this source code") ||
		strings.Contains(norm, "dedicated to the public domain") ||
		strings.Contains(norm, "placed in the public domain") {
		add("Public-Domain")
	}

	return licenseResult{Allowed: allowed}
}

// checkPythonSDK inspects <pythonSDKDir>/pyproject.toml (when present) for its
// declared package licence and runtime dependencies.
func checkPythonSDK(root, pythonSDKDir string) ([]finding, error) {
	if pythonSDKDir == "" {
		pythonSDKDir = filepath.Join("sdk", "python")
	}
	pyDir := pythonSDKDir
	if !filepath.IsAbs(pyDir) {
		pyDir = filepath.Join(root, filepath.FromSlash(pythonSDKDir))
	}
	relTarget := filepath.ToSlash(pythonSDKDir)
	pyprojectPath := filepath.Join(pyDir, "pyproject.toml")
	data, err := os.ReadFile(pyprojectPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	meta := parsePyproject(string(data))
	var findings []finding

	licText := meta.LicenseText
	licSource := relTarget + "/pyproject.toml"
	if licText == "" && meta.LicenseFile != "" {
		p := filepath.Join(pyDir, filepath.FromSlash(meta.LicenseFile))
		b, err := os.ReadFile(p)
		if err != nil {
			findings = append(findings, finding{
				Target: relTarget,
				File:   meta.LicenseFile,
				Reason: fmt.Sprintf("declared license file unreadable: %v", err),
			})
			return findings, nil
		}
		licText = string(b)
		licSource = filepath.Join(relTarget, meta.LicenseFile)
	}
	if licText == "" {
		if files, err := findLicenseFiles(pyDir); err == nil && len(files) > 0 {
			if b, err := os.ReadFile(files[0]); err == nil {
				licText = string(b)
				licSource = filepath.Join(relTarget, filepath.Base(files[0]))
			}
		}
	}
	if licText == "" {
		findings = append(findings, finding{
			Target: relTarget,
			File:   relTarget + "/pyproject.toml",
			Reason: "missing license field in pyproject.toml and no LICENSE file in " + relTarget,
		})
	} else {
		res := classifyLicenseText(licText)
		if res.Forbidden != "" {
			findings = append(findings, finding{
				Target: relTarget,
				File:   licSource,
				Reason: fmt.Sprintf("forbidden licence %s", res.Forbidden),
			})
		} else if len(res.Allowed) == 0 {
			findings = append(findings, finding{
				Target: relTarget,
				File:   licSource,
				Reason: fmt.Sprintf("unknown or unapproved licence %q", strings.TrimSpace(licText)),
			})
		} else {
			findings = append(findings, finding{
				Target:   relTarget,
				Licenses: res.Allowed,
			})
		}
	}

	for _, dep := range meta.Dependencies {
		pkgName := pythonDepName(dep)
		if pkgName == "" {
			continue
		}
		findings = append(findings, inspectPythonDep(pyDir, relTarget, pkgName))
	}
	return findings, nil
}

type pyprojectMeta struct {
	LicenseText  string
	LicenseFile  string
	Dependencies []string
}

var (
	tomlStringValRe = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=\s*"([^"]*)"`)
	tomlInlineRe    = regexp.MustCompile(`^license\s*=\s*\{([^}]*)\}`)
	tomlQuotedRe    = regexp.MustCompile(`"([^"]+)"|'([^']+)'`)
)

func parsePyproject(src string) pyprojectMeta {
	var meta pyprojectMeta
	section := ""
	inDeps := false

	for _, rawLine := range strings.Split(src, "\n") {
		line := stripTOMLComment(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			inDeps = false
			continue
		}
		if section != "project" {
			continue
		}
		if inDeps {
			meta.Dependencies = append(meta.Dependencies, extractQuotedStrings(line)...)
			if strings.Contains(line, "]") {
				inDeps = false
			}
			continue
		}
		if m := tomlInlineRe.FindStringSubmatch(line); m != nil {
			for _, field := range strings.Split(m[1], ",") {
				kv := tomlStringValRe.FindStringSubmatch(strings.TrimSpace(field))
				if kv == nil {
					continue
				}
				switch kv[1] {
				case "text":
					meta.LicenseText = kv[2]
				case "file":
					meta.LicenseFile = kv[2]
				}
			}
			continue
		}
		if m := tomlStringValRe.FindStringSubmatch(line); m != nil && m[1] == "license" {
			meta.LicenseText = m[2]
			continue
		}
		if strings.HasPrefix(line, "dependencies") && strings.Contains(line, "=") {
			_, rhs, _ := strings.Cut(line, "=")
			meta.Dependencies = append(meta.Dependencies, extractQuotedStrings(rhs)...)
			if strings.Contains(rhs, "[") && !strings.Contains(rhs, "]") {
				inDeps = true
			}
		}
	}
	return meta
}

func stripTOMLComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func extractQuotedStrings(s string) []string {
	var out []string
	for _, m := range tomlQuotedRe.FindAllStringSubmatch(s, -1) {
		if m[1] != "" {
			out = append(out, m[1])
		} else if m[2] != "" {
			out = append(out, m[2])
		}
	}
	return out
}

var pyDepNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

func pythonDepName(spec string) string {
	return pyDepNameRe.FindString(strings.TrimSpace(spec))
}

func inspectPythonDep(pyDir, relTarget, pkgName string) finding {
	target := relTarget + ":" + pkgName
	normPkg := strings.ToLower(strings.ReplaceAll(pkgName, "-", "_"))

	matches, _ := filepath.Glob(filepath.Join(pyDir, ".venv", "lib", "python*", "site-packages", "*.dist-info"))
	for _, distDir := range matches {
		base := strings.ToLower(filepath.Base(distDir))
		base = strings.ReplaceAll(base, "-", "_")
		if !strings.HasPrefix(base, normPkg+"_") {
			continue
		}
		licFiles, _ := findLicenseFiles(distDir)
		for _, p := range licFiles {
			if b, err := os.ReadFile(p); err == nil {
				res := classifyLicenseText(string(b))
				if res.Forbidden != "" {
					return finding{Target: target, File: filepath.Base(p), Reason: fmt.Sprintf("forbidden licence %s", res.Forbidden)}
				}
				if len(res.Allowed) > 0 {
					return finding{Target: target, Licenses: res.Allowed}
				}
			}
		}
		if b, err := os.ReadFile(filepath.Join(distDir, "METADATA")); err == nil {
			if f, ok := classifyPyMetadata(target, string(b)); ok {
				return f
			}
		}
	}

	return finding{
		Target: target,
		Reason: "Python runtime dependency licence cannot be verified offline (install into " + relTarget + "/.venv or remove dependency)",
	}
}

func classifyPyMetadata(target, metadata string) (finding, bool) {
	for _, line := range strings.Split(metadata, "\n") {
		if line == "" {
			break
		}
		for _, prefix := range []string{"License-Expression:", "License:"} {
			if val, ok := strings.CutPrefix(line, prefix); ok {
				val = strings.TrimSpace(val)
				if val == "" || strings.EqualFold(val, "UNKNOWN") {
					continue
				}
				res := classifyLicenseText(val)
				if res.Forbidden != "" {
					return finding{Target: target, File: "METADATA", Reason: fmt.Sprintf("forbidden licence %s", res.Forbidden)}, true
				}
				if len(res.Allowed) > 0 {
					return finding{Target: target, Licenses: res.Allowed}, true
				}
			}
		}
	}
	return finding{}, false
}

// escapeModPath encodes uppercase ASCII letters as '!' + lowercase per Go's
// module cache path escaping rules.
func escapeModPath(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func resolveRoot(root string) (string, error) {
	if root == "" {
		out, err := execCmd(".", "git", "rev-parse", "--show-toplevel")
		if err != nil {
			return "", err
		}
		root = strings.TrimSpace(string(out))
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func isWithinDir(root, dir string) bool {
	absRoot, err1 := filepath.Abs(root)
	absDir, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = r
	}
	if d, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = d
	}
	rel, err := filepath.Rel(absRoot, absDir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func execCmd(dir, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
