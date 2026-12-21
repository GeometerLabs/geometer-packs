// Generate a schema-1 Guard limits spec for an Everyday English Practice deployment.
//
//   node templates/education/english-practice/scripts/guard-spec.ts \
//     --settings templates/education/english-practice/settings/town-learners.example.json \
//     --tenant town-learners --reviewed-by builder-ananya
//
// Bounds daily WhatsApp nudges/messages per learner, caps daily rewrite token spend,
// and blocks unapproved operations (ads, profiling exports, payments/payouts).
import { readFileSync } from "node:fs";

export interface EnglishPracticeSettings {
  name: string;
  mode: "english";
  languages: string[];
  timezone: string;
  offlineOnly: boolean;
  packsDir?: string;
  dailyBudget: {
    maxMessagesPerDay: number;
    maxTokensPerDay: number;
    maxRewriteTokensPerDay: number;
  };
  english: {
    dailyNudgeHour: number;
    defaultPackId: string;
    adultFirst: boolean;
    requireParentConsentUnderAge: number;
  };
}

export function buildGuardSpec(
  settings: EnglishPracticeSettings,
  identity: { tenant: string; reviewedBy: string; version?: number },
): Record<string, unknown> {
  if (settings.mode !== "english") {
    throw new Error(`Expected mode "english", got "${settings.mode}".`);
  }
  const version = identity.version ?? 1;
  if (!Number.isInteger(version) || version < 1) {
    throw new Error("Spec version must be a whole number >= 1.");
  }
  if (settings.english.requireParentConsentUnderAge < 18) {
    throw new Error("requireParentConsentUnderAge must be >= 18 for DPDP minor protection.");
  }
  if (!Number.isInteger(settings.dailyBudget.maxMessagesPerDay) || settings.dailyBudget.maxMessagesPerDay < 1) {
    throw new Error("dailyBudget.maxMessagesPerDay must be >= 1.");
  }

  return {
    schema: 1,
    tenant: identity.tenant,
    tool: "whatsapp-english-practice",
    name: `${identity.tenant}-english-practice`,
    version,
    reviewed_by: identity.reviewedBy,
    approval_ttl_seconds: 86_400,
    adult_first: settings.english.adultFirst,
    minor_consent_age: settings.english.requireParentConsentUnderAge,
    routes: [
      { method: "POST", path: "/messages", operation: "whatsapp_send" },
      { method: "POST", path: "/nudge", operation: "daily_lesson_nudge" },
      { method: "POST", path: "/rewrite-feedback", operation: "bounded_rewrite_feedback" },
    ],
    rules: [
      {
        id: "one-daily-nudge-per-pack",
        kind: "rate_limit",
        operation: "daily_lesson_nudge",
        scope: "recipient_pack",
        max_calls: 1,
        window_seconds: 86_400,
      },
      {
        id: "whatsapp-per-user-daily-cap",
        kind: "rate_limit",
        operation: "whatsapp_send",
        scope: "recipient",
        max_calls: settings.dailyBudget.maxMessagesPerDay,
        window_seconds: 86_400,
      },
      {
        id: "rewrite-token-cap",
        kind: "argument_bound",
        operation: "bounded_rewrite_feedback",
        field: "max_tokens",
        min: "0",
        max: String(settings.dailyBudget.maxRewriteTokensPerDay),
      },
      {
        id: "forbid-ads-profiling-and-payouts",
        kind: "forbid_operation",
        operations: ["ad_track", "user_profile_export", "create_payout", "issue_fluency_certificate"],
      },
    ],
  };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const args = process.argv.slice(2);
  const opt = (k: string): string | undefined => {
    const i = args.indexOf(`--${k}`);
    return i === -1 ? undefined : args[i + 1];
  };
  if (args.includes("--help") || args.includes("-h")) {
    console.log("Usage: node scripts/guard-spec.ts --settings <file> --tenant <id> --reviewed-by <id> [--version 1]");
    process.exit(0);
  }
  const file = opt("settings");
  const tenant = opt("tenant");
  const reviewedBy = opt("reviewed-by");
  if (!file || !tenant || !reviewedBy) {
    console.error("Give --settings, --tenant, and --reviewed-by.");
    process.exit(2);
  }
  const settings = JSON.parse(readFileSync(file, "utf8")) as EnglishPracticeSettings;
  const spec = buildGuardSpec(settings, { tenant, reviewedBy, version: Number(opt("version") ?? 1) });
  console.log(JSON.stringify(spec, null, 2));
}
