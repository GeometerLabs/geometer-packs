// Command layercheck enforces repository architecture layer rules defined in
// a JSON configuration file supplied via --rules <rules.json>.
//
// Usage:
//
//	layercheck [--root <dir>] [--rules <rules.json>] [-v]
//
// If --rules is omitted, layercheck defaults to <root>/tools/layercheck/rules.json.
// Exit status:
//   - 0: clean (no new violations and no stale baseline entries)
//   - 1: one or more layer violations or stale baseline entries
//   - 2: usage or runtime error (invalid flags, unreadable config, git/go error)
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/GeometerLabs/geometer-packs/tools/layercheck"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("layercheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootFlag := fs.String("root", "", "repository root (default: git rev-parse --show-toplevel)")
	rulesFlag := fs.String("rules", "", "rules JSON file (default: <root>/tools/layercheck/rules.json)")
	verbose := fs.Bool("v", false, "also list violations accepted by the baseline")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "layercheck: %v\n", err)
		return 2
	}

	root, err := layercheck.ResolveRoot(*rootFlag)
	if err != nil {
		return fail(err)
	}
	rules := *rulesFlag
	if rules == "" {
		rules = filepath.Join(root, "tools", "layercheck", "rules.json")
	}
	cfg, err := layercheck.LoadConfig(rules)
	if err != nil {
		return fail(err)
	}
	in, err := layercheck.Load(root)
	if err != nil {
		return fail(err)
	}
	rep, err := cfg.Check(in)
	if err != nil {
		return fail(err)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(stderr, "layercheck: warning: %s\n", w)
	}
	rep.Write(stdout, *verbose)
	if rep.Failed() {
		return 1
	}
	return 0
}
