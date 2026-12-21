// Generates the Geometer Guard specification and guard.toml boundary config for the
// Official Letter & Document Checklist Desk (W3.2 / T24).
//
// Usage:
//   node agents/templates/public/letter-checklist/scripts/guard-spec.ts
//   node agents/templates/public/letter-checklist/scripts/guard-spec.ts --settings path/to/settings.json --out path/to/dir
import { createHash } from "node:crypto";
import { mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

export interface DeskSettings {
  name: string;
  town?: string;
  state?: string;
  timezone?: string;
  languages: string[];
  mode?: string;
  checklistsDir?: string;
  limits: {
    dailyModelCapPerUser: number;
    maxRemindersPerToken: number;
    photoAutoWipe: boolean;
    allowAutoSubmit: boolean;
  };
  disclaimer?: string;
}

export interface GuardRule {
  id: string;
  effect: "allow" | "deny" | "limit";
  description: string;
  params?: Record<string, unknown>;
}

export interface DeskGuardSpec {
  schema: number;
  template: string;
  program: string;
  deployment: string;
  unlisted_tools: "deny";
  allowed_operations: string[];
  denied_capabilities: string[];
  pinned_checklists: { id: string; version: string; last_verified_date: string; sha256: string }[];
  rules: GuardRule[];
}

const THIS_DIR = dirname(fileURLToPath(import.meta.url));
const TEMPLATE_DIR = resolve(THIS_DIR, "..");
const DEFAULT_SETTINGS_PATH = join(TEMPLATE_DIR, "settings", "jan-suvidha-desk.example.json");
const DEFAULT_CHECKLISTS_DIR = join(TEMPLATE_DIR, "checklists");

export function loadChecklistsDigest(checklistsDir = DEFAULT_CHECKLISTS_DIR) {
  const files = readdirSync(checklistsDir)
    .filter((f) => f.endsWith(".json"))
    .sort();
  return files.map((file) => {
    const raw = readFileSync(join(checklistsDir, file), "utf8");
    const parsed = JSON.parse(raw) as { id: string; version: string; last_verified_date: string };
    const sha256 = createHash("sha256").update(raw, "utf8").digest("hex");
    return {
      id: parsed.id,
      version: parsed.version,
      last_verified_date: parsed.last_verified_date,
      sha256,
    };
  });
}

export function buildGuardSpec(settings: DeskSettings, checklistsDir = DEFAULT_CHECKLISTS_DIR): DeskGuardSpec {
  if (settings.limits.allowAutoSubmit !== false) {
    throw new Error("Guard refuses settings with allowAutoSubmit=true: desk never submits external forms.");
  }
  if (settings.limits.photoAutoWipe !== true) {
    throw new Error("Guard requires photoAutoWipe=true: zero long-term PII photo storage.");
  }
  const slug = settings.name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "");

  return {
    schema: 2,
    template: "letter-checklist",
    program: "desk",
    deployment: `desk-${slug || "jan-suvidha"}`,
    unlisted_tools: "deny",
    allowed_operations: ["whatsapp.send_text", "whatsapp.send_buttons", "whatsapp.send_template"],
    denied_capabilities: [
      "gov_portal.submit",
      "bank_portal.submit",
      "utility_portal.submit",
      "payments.charge",
      "payments.refund",
      "media.persist_pii_photo",
    ],
    pinned_checklists: loadChecklistsDigest(checklistsDir),
    rules: [
      {
        id: "no-auto-submission",
        effect: "deny",
        description: "Blocks every outbound call to any bank, utility, or government submission endpoint.",
        params: { allow_auto_submit: false },
      },
      {
        id: "verified-checklists-only",
        effect: "allow",
        description: "Restricts checklist answers to the pinned versioned checklists loaded at startup.",
      },
      {
        id: "ephemeral-photo-wipe",
        effect: "deny",
        description: "Forbids long-term retention of uploaded identity/document photos.",
        params: { max_retained_photos: 0, auto_wipe: true },
      },
      {
        id: "daily-budget-cap",
        effect: "limit",
        description: "Caps free-text model turns per user per day; excess turns fall back to zero-cost button menu.",
        params: { max_per_user_per_day: settings.limits.dailyModelCapPerUser },
      },
      {
        id: "single-token-reminder",
        effect: "limit",
        description: "Allows at most one due-date follow-up reminder per acknowledgement token.",
        params: { max_reminders_per_token: settings.limits.maxRemindersPerToken, idempotency_key: "token-reminder:{token_id}" },
      },
      {
        id: "opt-out-enforced",
        effect: "deny",
        description: "Blocks every outbound reminder or message after a user sends STOP.",
      },
    ],
  };
}

export function renderGuardToml(spec: DeskGuardSpec): string {
  const zeroHash = "0".repeat(64);
  return [
    `# guard.toml for ${spec.deployment} (Official Letter & Document Checklist Desk, W3.2 / T24)`,
    `# No secrets stored here. Replace all-zero token hashes using 'geo-guard credential' before live use.`,
    `schema = 2`,
    `profile = "production"`,
    `deployment = ${JSON.stringify(spec.deployment)}`,
    `tenant = ${JSON.stringify(spec.deployment)}`,
    `tool = "whatsapp"`,
    `mode = "enforce"`,
    `unlisted_tools = "deny"`,
    `listen = "0.0.0.0:8080"`,
    `admin_listen = "127.0.0.1:8082"`,
    `health_listen = "0.0.0.0:8081"`,
    `state = "/var/lib/geo-guard/state.db"`,
    `bundle = "/etc/geo-guard/bundle.json"`,
    `bundle_digest = "sha256:${zeroHash}"`,
    ``,
    `[[admins]]`,
    `id = "ops"`,
    `token_sha256 = ${JSON.stringify(zeroHash)}`,
    ``,
    `[[agents]]`,
    `id = "desk"`,
    `tenant = ${JSON.stringify(spec.deployment)}`,
    `token_sha256 = ${JSON.stringify(zeroHash)}`,
    `operations = [${spec.allowed_operations.map((o) => JSON.stringify(o)).join(", ")}]`,
    ``,
  ].join("\n");
}

function main() {
  const { values } = parseArgs({
    args: process.argv.slice(2),
    options: {
      settings: { type: "string" },
      checklists: { type: "string" },
      out: { type: "string" },
    },
  });
  const settingsPath = values.settings ? resolve(values.settings) : DEFAULT_SETTINGS_PATH;
  const checklistsDir = values.checklists ? resolve(values.checklists) : DEFAULT_CHECKLISTS_DIR;
  const settings = JSON.parse(readFileSync(settingsPath, "utf8")) as DeskSettings;
  const spec = buildGuardSpec(settings, checklistsDir);
  const toml = renderGuardToml(spec);

  if (values.out) {
    const outDir = resolve(values.out);
    mkdirSync(outDir, { recursive: true });
    writeFileSync(join(outDir, "guard-spec.json"), JSON.stringify(spec, null, 2) + "\n", "utf8");
    writeFileSync(join(outDir, "guard.toml"), toml, "utf8");
    console.log(`Wrote Guard spec (${spec.rules.length} rules, ${spec.pinned_checklists.length} pinned checklists) to ${outDir}`);
  } else {
    console.log(JSON.stringify(spec, null, 2));
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}
