# Software Factory Domain Pack (`packs/devfactory`)

Apache-2.0 vendor-neutral Software Factory release guard illustrating Geometer's **bounded coding, CI, and deployment authority** pattern for AI coding and release workflows.

## What Is Included

- [`geometer.charter.json`](geometer.charter.json) — Machine-checkable `geometer.charter/1` specification (`devfactory.release-guard`, target level `G3`) declaring bounded PR/test/staging authority, mandatory call-bound human approvals for production deploys, schema migrations, protected paths, and large diffs, unconditional red-line blocks, and secret-egress redaction.
- [`release_guard.go`](release_guard.go) — Pure, deterministic, stdlib-only Go guard (zero network, filesystem, clock, or randomness calls; callers supply `Now time.Time` explicitly) enforcing:
  - **Hard forbidden invariants (always `deny`, even with an approval):** `read_prod_secrets`, `force_push_protected`, and `bypass_ci`.
  - **CI and artifact-digest enforcement (fail closed `deny`):** `deploy_staging`, `deploy_prod`, `merge_low_risk`, and `schema_migration` require `CIPassed == true` and a valid `sha256:<64-lowercase-hex>` `ArtifactDigest`.
  - **Bounded coding, CI, and staging work (`allow`):** `run_tests` in dev/CI and `open_pr`, `merge_low_risk`, and `deploy_staging` when CI passed, an artifact digest is recorded, changed files stay within `MaxFilesChanged`, and no protected paths are touched.
  - **Call-bound human approval (`require_human` -> `allow` when matched):** `deploy_prod`, `schema_migration`, `modify_auth_or_billing`, changes exceeding `MaxFilesChanged`, and changes touching protected paths (`auth/`, `billing/`, `migrations/`, `.github/workflows/`) require a valid, unexpired `BoundApproval` bound to `ChangeID`, `Action`, `TargetEnv`, and `ArtifactDigest` with strict `Now < ExpiresAt`.
  - **Fail-closed defaults:** invalid policies, missing identifiers or timestamps, unknown actions or environments, action/environment mismatches, and path-traversal entries (`../`) fail closed.
- [`release_guard_test.go`](release_guard_test.go) — Deterministic offline unit test suite covering bounded allow paths, unconditional forbidden blocks (with and without approval), protected-path and blast-radius escalation, valid bound approvals, expired/mismatched/unauthorized approvals, missing CI/digest checks, and charter JSON structure.

## Explicit Exclusions

This guard governs only actions routed through its release-guard boundary. Explicit exclusions declared in [`geometer.charter.json`](geometer.charter.json):

- Direct manual git pushes, SSH console commands, or cloud deployment console actions executed outside the guarded CI/CD release gateway.
- Upstream build-runner compromise, compiler supply-chain tampering, or test-suite coverage gaps outside the guard boundary.
- Runtime application defects or latency regressions occurring after a guarded deployment completes.

## Standalone Verification

```sh
(cd packs/devfactory && GOWORK=off go test -v -count=1 ./...)
(cd tools && GOWORK=off go run ./cmd/layercheck --root .. --rules layercheck/rules/packs.rules.json)
```
