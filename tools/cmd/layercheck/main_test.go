package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestLayercheckHelpAndMissingRules(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("--help exit = %d, want 0 (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "-rules") {
		t.Errorf("help output missing -rules flag: %s", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"--root", t.TempDir(), "--rules", "/nonexistent/rules.json"}, &out, &errBuf); code != 2 {
		t.Fatalf("missing rules exit = %d, want 2", code)
	}
}
