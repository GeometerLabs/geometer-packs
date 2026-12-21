// From dedun/tools/layercheck/load.go, 5 Dec 2026; changes: added source header.
//
// Loads repository Go package metadata (via go work + go list) and tracked file
// paths (via git ls-files) so layercheck's core evaluation stays pure.
package layercheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Load gathers the Input for root (an absolute, symlink-free repo root; see
// ResolveRoot) by asking go and git. Everything else is plain data.
func Load(root string) (Input, error) {
	pkgs, err := ListPackages(root)
	if err != nil {
		return Input{}, err
	}
	files, err := ListFiles(root)
	if err != nil {
		return Input{}, err
	}
	read := func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) }
	return Input{Packages: pkgs, Files: files, Read: read}, nil
}

// ResolveRoot returns the absolute, symlink-free repo root; an empty root
// means the git toplevel of the working directory.
func ResolveRoot(root string) (string, error) {
	if root == "" {
		out, err := run(".", nil, "git", "rev-parse", "--show-toplevel")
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

// ListPackages lists the non-test packages of every module in root/go.work,
// or — when root has no go.work — every Go module (go.mod) tracked under root.
// Packages that go list reports with a load error are returned with Err set.
func ListPackages(root string) ([]Package, error) {
	var dirs []string
	var goEnv []string
	if _, err := os.Stat(filepath.Join(root, "go.work")); err == nil {
		out, err := run(root, nil, "go", "work", "edit", "-json", "go.work")
		if err != nil {
			return nil, err
		}
		dirs, err = parseWorkDirs(out)
		if err != nil {
			return nil, err
		}
	} else {
		files, err := ListFiles(root)
		if err != nil {
			return nil, err
		}
		dirs = findModDirs(files)
		goEnv = []string{"GOWORK=off"}
	}
	var pkgs []Package
	for _, d := range dirs {
		if !filepath.IsAbs(d) {
			d = filepath.Join(root, d)
		}
		out, err := run(d, goEnv, "go", "list", "-e", "-json", "./...")
		if err != nil {
			return nil, err
		}
		listed, err := decodeGoList(bytes.NewReader(out))
		if err != nil {
			return nil, fmt.Errorf("decoding go list output for %s: %w", d, err)
		}
		for _, p := range listed {
			if pkg, ok := p.toPackage(root); ok {
				pkgs = append(pkgs, pkg)
			}
		}
	}
	return pkgs, nil
}

// findModDirs returns sorted, unique repo-relative directories containing go.mod.
func findModDirs(files []string) []string {
	var dirs []string
	for _, f := range files {
		if f == "go.mod" {
			dirs = append(dirs, ".")
		} else if strings.HasSuffix(f, "/go.mod") {
			dirs = append(dirs, strings.TrimSuffix(f, "/go.mod"))
		}
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}

// ListFiles lists tracked and unignored untracked files, repo-relative. Files
// that git still lists but that are gone from disk are dropped.
func ListFiles(root string) ([]string, error) {
	out, err := run(root, nil, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range parseLsFiles(out) {
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f))); err == nil && !fi.IsDir() {
			files = append(files, f)
		}
	}
	return files, nil
}

func run(dir string, extraEnv []string, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// goListPackage holds the fields of go list -json that layercheck uses.
type goListPackage struct {
	Dir     string
	GoFiles []string
	Imports []string
	Error   *struct{ Err string }
}

// decodeGoList decodes the stream of concatenated JSON objects go list prints.
func decodeGoList(r io.Reader) ([]goListPackage, error) {
	dec := json.NewDecoder(r)
	var out []goListPackage
	for {
		var p goListPackage
		switch err := dec.Decode(&p); err {
		case nil:
			out = append(out, p)
		case io.EOF:
			return out, nil
		default:
			return nil, err
		}
	}
}

// toPackage makes the package repo-relative; ok is false for packages outside root.
func (p goListPackage) toPackage(root string) (Package, bool) {
	rel, ok := relDir(root, p.Dir)
	if !ok {
		return Package{}, false
	}
	pkg := Package{Dir: rel, Files: p.GoFiles, Imports: p.Imports}
	if p.Error != nil {
		pkg.Err = strings.TrimSpace(p.Error.Err)
	}
	return pkg, true
}

func relDir(root, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// parseWorkDirs returns the module directories (as written in go.work) from
// the output of go work edit -json.
func parseWorkDirs(data []byte) ([]string, error) {
	var w struct{ Use []struct{ DiskPath string } }
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("decoding go work edit output: %w", err)
	}
	var dirs []string
	for _, u := range w.Use {
		dirs = append(dirs, u.DiskPath)
	}
	return dirs, nil
}

// parseLsFiles splits git ls-files -z output into sorted, distinct paths.
func parseLsFiles(data []byte) []string {
	var files []string
	for _, f := range strings.Split(string(data), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}
