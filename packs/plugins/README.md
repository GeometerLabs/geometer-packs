# Geometer Legible Agency Plugins & Combined Modules (`packs/plugins`)

Pure-Go, zero-dependency deterministic policy kernels for **10 composable Legible Agency plugins** and **4 pre-built combined modules ("plugin combos")**, governed by [`geometer.charter.json`](geometer.charter.json) (`geometer.charter/1`).

---

## Three-Place Monotone Composition Lattice

Every plugin maps an explicit `SignalEnvelope` (with caller-supplied `Now time.Time` — zero wall-clock, filesystem, network, or RNG calls) onto one of three places on the line:

| Outcome | Line Place | Meaning |
| --- | --- | --- |
| `allow` | `goes_ahead` | Inside the declared line; zero unresolved unknowns |
| `require_human` | `waits_for_person` | On the line; holds for a named, action-bound human decision |
| `deny` | `stopped` | Outside the line or malformed input; fails closed |

When two or more plugins are combined via `ComposeModules(...)`, outcomes join monotonically (`stopped` > `waits_for_person` > `goes_ahead`), deduplicating `AnchoredFacts`, `Assumptions`, and `Unknowns` while summing raw integer `Counts` (*count, never grade*; *unknown never promotes to allow*).

---

## Included Standalone Plugins (`AllPlugins()`)

1. `pr-assumption-lens` — **Assumption & Blast-Radius PR Lens**
2. `legible-handoff` — **Legible Handoff MCP Relay** (with anti-rubber-stamp `ConsequenceConfirmed` gating)
3. `calm-oncall` — **Calm On-Call Supervisor** (with hourly interrupt-budget throttling)
4. `operator-flight-check` — **Operator Flight-Check** (unaided fault-drill readiness counts)
5. `bracket-research` — **Bracket (Lived-Friction Extractor)** (outlier preservation & provenance check)
6. `reality-anchor` — **Reality Anchor** (epistemic provenance & prompt-echo challenge)
7. `intent-collision-radar` — **Intent Drift & Collision Radar** (multi-agent overlapping invariant detection)
8. `voice-tempo-guard` — **Tempo & Relational Voice Guard** (hesitation slowdown & relational boundary rules)
9. `proxemic-affordance-sim` — **Proxemic & Affordance Sim** (peripersonal comfort & stale-sensor stop)
10. `sovereign-second-brain` — **Sovereign Second-Brain Guard** (`Vault` ciphertext & `Masked AI` PII boundary)

---

## Pre-Built Combined Modules (`PrebuiltCombos()`)

- `combo.active-oversight` — **Active Human Oversight** (`legible-handoff` + `calm-oncall` + `operator-flight-check`)
- `combo.software-factory` — **Bounded Software Factory** (`pr-assumption-lens` + `intent-collision-radar` + `legible-handoff`)
- `combo.traceable-truth` — **Traceable Product & Clinical Truth** (`bracket-research` + `reality-anchor` + `sovereign-second-brain`)
- `combo.embodied-service` — **Embodied & Voice Service Envelope** (`voice-tempo-guard` + `proxemic-affordance-sim` + `legible-handoff`)

---

## Offline Verification

```sh
(cd packs/plugins && GOWORK=off go test -count=1 ./...)
(cd tools && GOWORK=off go run ./cmd/layercheck --root .. --rules layercheck/rules/packs.rules.json)
```

---

## Explicit Coverage Exclusions

- Direct tool calls, git pushes, voice streams, or actuator commands bypassing the guarded boundary.
- Physical sensor hardware calibration defects or host application crashes outside the supplied `SignalEnvelope`.
