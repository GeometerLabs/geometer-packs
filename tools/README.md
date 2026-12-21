# Geometer Go Build-Governance Tools (`github.com/GeometerLabs/geometer-packs/tools`)

One unified, stdlib-only Go module providing three CI governance checkers shared across Geometer Commerce, Geometer Markets, and any new industry domain pack:

| Command | Purpose | Rules Parameterization |
| --- | --- | --- |
| `cmd/layercheck` | Enforces Go package import boundaries, forbidden non-deterministic calls (`time.Now`, `math/rand`, `os`, `net`), file-extension rules, and optional Python import rules with a shrink-only baseline. | `--rules <rules.json>` (presets in `layercheck/rules/{commerce,markets,packs}.rules.json`) |
| `cmd/licensecheck` | Offline third-party dependency licence scanner across Go workspaces (`go.work` or `go.mod`) and optional Python SDKs. Rejects AGPL/GPL/LGPL/MPL and unknown licences. | `--module-prefix <prefix>` or `--rules <rules.json>` |
| `cmd/wordcheck` | Enforces domain claim and wording discipline across Markdown, Go string literals (AST-aware), Python comments/strings, and HTML/text templates. | `--rules <rules.json>` or `--preset commerce\|markets` |

## Quick Usage

Run all unit tests for the unified tools module:

```sh
GOWORK=off go test -count=1 ./...
```

Run `layercheck` against any repository with its own rules file:

```sh
go run ./cmd/layercheck --root /path/to/repo --rules ./layercheck/rules/commerce.rules.json
go run ./cmd/layercheck --root /path/to/repo --rules ./layercheck/rules/markets.rules.json
```

Run `licensecheck` offline against a Go workspace or module:

```sh
go run ./cmd/licensecheck --root /path/to/repo --rules /path/to/repo/tools/layercheck/rules.json -v
```

Run `wordcheck` using a built-in domain preset or a custom pack rules file:

```sh
go run ./cmd/wordcheck --root /path/to/repo --preset commerce
go run ./cmd/wordcheck --root /path/to/repo --preset markets
go run ./cmd/wordcheck --root /path/to/repo --rules /path/to/pack/wordcheck.rules.json
```

## Exit Codes

All three checkers follow the same CI convention:

- `0`: clean (all checks passed).
- `1`: policy violation detected (layer violation / stale baseline, forbidden or unverified licence, or prohibited claim).
- `2`: invocation, configuration, or runtime error.
