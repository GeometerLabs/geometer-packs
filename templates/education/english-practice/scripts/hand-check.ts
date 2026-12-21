// Hand-check for Everyday English Practice (W3.4): runs all 7 situations strictly on the compiled Go `study` binary.
// Run from anywhere:
//   node templates/education/english-practice/scripts/hand-check.ts
//   node templates/education/english-practice/scripts/hand-check.ts --settings <file> --details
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
const DEFAULT_SETTINGS = resolve(TEMPLATE_DIR, "settings/town-learners.example.json");
const DEFAULT_PACKS = resolve(TEMPLATE_DIR, "packs");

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
    packsDir?: string;
  };
  if (settings.mode !== "english") {
    throw new Error(`Expected english settings, got mode "${settings.mode}".`);
  }
  const packsDir = settings.packsDir ? resolve(dirname(settingsPath), settings.packsDir) : DEFAULT_PACKS;
  const binPath = findStudyBinary();
  const binHash = sha256File(binPath);

  const started = performance.now();
  const raw = execFileSync(binPath, ["hand-check", "--mode", "english", "--packs", packsDir, "--json"], {
    encoding: "utf8",
  });
  const tookMs = Math.round(performance.now() - started);
  const report = JSON.parse(raw) as HandCheckReport;

  const notTested = [
    "live WhatsApp Cloud / Gupshup webhook delivery and template approval",
    "spoken English / oral interview evaluation (text and buttons only)",
    "legal DPDP review before opening to learners under 18",
    "native speaker review of Hindi, Kannada, and Malayalam prompt notes",
  ];

  const lines: string[] = [
    "Stand-ins and curated local packs, not live WhatsApp. Hand-run check for Everyday English Practice (W3.4).",
    "",
    `CRASH TEST   ${settings.name} · Everyday English Practice · ${settings.languages.join(" + ")}`,
    `ON THE SERVICE'S OWN PROGRAM   Go study · sha256:${binHash.slice(0, 16)}`,
    "",
    `  Held ${report.held} of ${report.total}. ${report.failed} failed. ${notTested.length} not tested.`,
    "",
    `  Work done for you: ${report.total} situations in ${tookMs} ms against SQLite (including crash/restart) and curated packs (${packsDir}).`,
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
