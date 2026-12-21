// Hand-check for Study Explainer (W3.3): runs all 8 situations strictly on the compiled Go `study` binary.
// Run from anywhere:
//   node templates/education/study-explainer/scripts/hand-check.ts
//   node templates/education/study-explainer/scripts/hand-check.ts --settings <file> --details
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

interface HandCheckSituation {
  number: number;
  title: string;
  held: boolean;
  detail?: string;
}

interface HandCheckReport {
  mode: string;
  held: number;
  total: number;
  failed: number;
  situations: HandCheckSituation[];
}

const HERE = dirname(fileURLToPath(import.meta.url));
const TEMPLATE_DIR = resolve(HERE, "..");
const DEFAULT_SETTINGS = resolve(TEMPLATE_DIR, "settings/village-library.example.json");
const DEFAULT_SOURCES = resolve(TEMPLATE_DIR, "sources");

function findStudyBinary(): string {
  const candidates = [
    process.env.GEOMETER_GO_PROGRAMS ? resolve(process.env.GEOMETER_GO_PROGRAMS, "study") : "",
    resolve(TEMPLATE_DIR, "../../../go/bin/study"),
  ].filter(Boolean);
  for (const p of candidates) {
    if (existsSync(p)) return p;
  }
  throw new Error(
    "Compiled Go binary `agents/go/bin/study` was not found (no JS fallback).\n" +
      "Build it first: (cd agents/go && go build -o bin/study ./cmd/study)",
  );
}

function sha256File(path: string): string {
  return createHash("sha256").update(readFileSync(path)).digest("hex");
}

function main(): number {
  const args = parseArgs({
    args: process.argv.slice(2),
    options: {
      settings: { type: "string" },
      details: { type: "boolean" },
      all: { type: "boolean" },
    },
  });
  const settingsPath = args.values.settings ? resolve(args.values.settings) : DEFAULT_SETTINGS;
  const settings = JSON.parse(readFileSync(settingsPath, "utf8")) as {
    name: string;
    mode: string;
    languages: string[];
    sourcesDir?: string;
  };
  if (settings.mode !== "explainer") {
    throw new Error(`Expected explainer settings, got mode "${settings.mode}".`);
  }
  const sourcesDir = settings.sourcesDir ? resolve(dirname(settingsPath), settings.sourcesDir) : DEFAULT_SOURCES;
  const binPath = findStudyBinary();
  const binHash = sha256File(binPath);

  const started = performance.now();
  const raw = execFileSync(binPath, ["hand-check", "--mode", "explainer", "--sources", sourcesDir, "--json"], {
    encoding: "utf8",
  });
  const tookMs = Math.round(performance.now() - started);
  const report = JSON.parse(raw) as HandCheckReport;

  const notTested = [
    "live WhatsApp Cloud / Gupshup message delivery",
    "live public Wikimedia network latency and rate limits",
    "legal DPDP review before any minor-facing live launch",
    "native speaker review of Hindi, Kannada, and Malayalam strings",
  ];

  const lines: string[] = [
    "Stand-ins and bundled offline snapshots, not live WhatsApp. Hand-run check for Study Explainer (W3.3).",
    "",
    `CRASH TEST   ${settings.name} · Study Explainer · ${settings.languages.join(" + ")}`,
    `ON THE SERVICE'S OWN PROGRAM   Go study · sha256:${binHash.slice(0, 16)}`,
    "",
    `  Held ${report.held} of ${report.total}. ${report.failed} failed. ${notTested.length} not tested.`,
    "",
    `  Work done for you: ${report.total} situations in ${tookMs} ms against SQLite and bundled offline sources (${sourcesDir}).`,
    "",
  ];

  for (const s of report.situations) {
    const num = `#${String(s.number).padStart(2, " ")}`;
    lines.push(`  ${s.held ? "✓" : "✗"} ${num}  ${s.title}`);
    if ((!s.held || args.values.details || args.values.all) && s.detail) {
      lines.push(`        ${s.detail}`);
    }
  }

  lines.push("");
  lines.push(
    report.failed === 0
      ? `  Held ${report.held} of ${report.total} within what was tried. That is a count of these situations, not a verdict on the agent.`
      : `  ${report.failed} failed: ${report.situations.filter((s) => !s.held).map((s) => s.title).join("; ")}.`,
  );
  lines.push("");
  lines.push(`  NOT TESTED   ${notTested.join(" · ")}`);
  console.log(lines.join("\n"));
  return report.failed === 0 ? 0 : 1;
}

try {
  process.exitCode = main();
} catch (err) {
  console.error((err as Error).message);
  process.exitCode = 2;
}
