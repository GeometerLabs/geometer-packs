package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestClassifyLicenseText(t *testing.T) {
	tests := []struct {
		name          string
		text          string
		wantForbidden string
		wantAllowed   []string
	}{
		{
			name:        "MIT full text",
			text:        "MIT License\nPermission is hereby granted, free of charge, to any person obtaining a copy of this software...",
			wantAllowed: []string{"MIT"},
		},
		{
			name:        "Apache 2.0",
			text:        "Apache License\nVersion 2.0, January 2004\nhttp://www.apache.org/licenses/",
			wantAllowed: []string{"Apache-2.0"},
		},
		{
			name:        "BSD-3-Clause",
			text:        "Redistribution and use in source and binary forms, with or without modification... Neither the name of Google Inc. nor the names...",
			wantAllowed: []string{"BSD-3-Clause"},
		},
		{
			name:        "BSD-2-Clause",
			text:        "Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met...",
			wantAllowed: []string{"BSD-2-Clause"},
		},
		{
			name:        "ISC",
			text:        "Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted...",
			wantAllowed: []string{"ISC"},
		},
		{
			name:        "Unlicense",
			text:        "This is free and unencumbered software released into the public domain.",
			wantAllowed: []string{"Unlicense"},
		},
		{
			name:        "CC0",
			text:        "CC0 1.0 Universal Creative Commons",
			wantAllowed: []string{"CC0-1.0"},
		},
		{
			name:          "AGPLv3 forbidden",
			text:          "GNU AFFERO GENERAL PUBLIC LICENSE Version 3, 19 November 2007",
			wantForbidden: "AGPL",
		},
		{
			name:          "GPLv3 forbidden",
			text:          "GNU GENERAL PUBLIC LICENSE Version 3, 29 June 2007",
			wantForbidden: "GPL",
		},
		{
			name:          "LGPLv2.1 forbidden",
			text:          "GNU LESSER GENERAL PUBLIC LICENSE Version 2.1, February 1999",
			wantForbidden: "LGPL",
		},
		{
			name:          "MPL 2.0 forbidden",
			text:          "Mozilla Public License Version 2.0",
			wantForbidden: "MPL",
		},
		{
			name:          "copyleft overrides permissive in mixed file",
			text:          "MIT License ... also includes GNU General Public License code",
			wantForbidden: "GPL",
		},
		{
			name: "unknown proprietary text",
			text: "All rights reserved. Proprietary and confidential.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLicenseText(tc.text)
			if got.Forbidden != tc.wantForbidden {
				t.Errorf("Forbidden = %q, want %q", got.Forbidden, tc.wantForbidden)
			}
			if !slices.Equal(got.Allowed, tc.wantAllowed) {
				t.Errorf("Allowed = %v, want %v", got.Allowed, tc.wantAllowed)
			}
		})
	}
}

func TestEscapeModPath(t *testing.T) {
	if got := escapeModPath("github.com/Azure/go-Autorest"); got != "github.com/!azure/go-!autorest" {
		t.Errorf("escapeModPath = %q", got)
	}
}

func TestParsePyproject(t *testing.T) {
	src := `
[build-system]
requires = ["setuptools"]

[project]
name = "geometer-markets"
version = "0.1.0"
license = "Apache-2.0" # PEP 639
dependencies = [
    "httpx>=0.27",
    "pydantic>=2.0", # runtime
]
`
	meta := parsePyproject(src)
	if meta.LicenseText != "Apache-2.0" {
		t.Errorf("LicenseText = %q, want Apache-2.0", meta.LicenseText)
	}
	if !slices.Equal(meta.Dependencies, []string{"httpx>=0.27", "pydantic>=2.0"}) {
		t.Errorf("Dependencies = %q", meta.Dependencies)
	}
}

func TestCheckPythonSDKAndRulesOverride(t *testing.T) {
	tmp := t.TempDir()
	pyDir := filepath.Join(tmp, "sdk", "python")
	if err := os.MkdirAll(pyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pyDir, "pyproject.toml"), []byte("[project]\nname = \"geometer-markets\"\nlicense = {text = \"Apache-2.0\"}\ndependencies = []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	findings, err := checkPythonSDK(tmp, "sdk/python")
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Reason != "" || !slices.Equal(findings[0].Licenses, []string{"Apache-2.0"}) {
		t.Fatalf("unexpected findings: %+v", findings)
	}

	// Verify CLI --rules loads module_prefix cleanly (ignoring extra layercheck keys).
	rulesPath := filepath.Join(tmp, "rules.json")
	if err := os.WriteFile(rulesPath, []byte(`{"module_prefix":"github.com/GeometerLabs/commerce","go":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", tmp, "--rules", rulesPath}, &out, &errBuf); code != 0 {
		t.Fatalf("run exit = %d, want 0 (stdout=%s stderr=%s)", code, out.String(), errBuf.String())
	}

	// Forbidden MPL licence must fail.
	if err := os.WriteFile(filepath.Join(pyDir, "pyproject.toml"), []byte("[project]\nname = \"geometer-markets\"\nlicense = \"MPL-2.0\"\ndependencies = []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	findings, err = checkPythonSDK(tmp, "sdk/python")
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Reason == "" {
		t.Fatalf("expected failure for MPL-2.0, got %+v", findings)
	}
}
