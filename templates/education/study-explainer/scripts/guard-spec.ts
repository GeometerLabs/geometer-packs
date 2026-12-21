// Generate a schema-1 Guard limits spec for a Study Explainer deployment from its settings file.
//
//   node templates/education/study-explainer/scripts/guard-spec.ts \
//     --settings templates/education/study-explainer/settings/village-library.example.json \
//     --tenant village-library --reviewed-by builder-ananya
//
// Study Explainer never moves money; Guard bounds outbound WhatsApp message rate and blocks
// unapproved external endpoints so daily hosting cost and minor-safety boundaries stay enforced outside the model.
import { readFileSync } from "node:fs";

export interface StudyExplainerSettings {
  name: string;
  mode: "explainer";
  languages: string[];
  timezone: string;
  offlineOnly: boolean;
  sourcesDir?: string;
  wikimediaBaseUrl?: string;
  dailyBudget: {
    maxMessagesPerDay: number;
    maxTokensPerDay: number;
    maxRewriteTokensPerDay?: number;
  };
  explainer: {
    minGrade: number;
    maxGrade: number;
    requireParentConsentUnderAge: number;
    allowOnlineWikipedia: boolean;
  };
}

export function buildGuardSpec(
  settings: StudyExplainerSettings,
  identity: { tenant: string; reviewedBy: string; version?: number },
): Record<string, unknown> {
  if (settings.mode !== "explainer") {
    throw new Error(`Expected mode "explainer", got "${settings.mode}".`);
  }
  const version = identity.version ?? 1;
  if (!Number.isInteger(version) || version < 1) {
    throw new Error("Spec version must be a whole number >= 1.");
  }
  if (settings.explainer.requireParentConsentUnderAge < 18) {
    throw new Error("requireParentConsentUnderAge must be >= 18 for DPDP minor protection.");
  }

  const maxMsgsPerUserDay = settings.dailyBudget.maxMessagesPerDay;
  if (!Number.isInteger(maxMsgsPerUserDay) || maxMsgsPerUserDay < 1) {
    throw new Error("dailyBudget.maxMessagesPerDay must be a whole number >= 1.");
  }

  const routes = [
    { method: "POST", path: "/messages", operation: "whatsapp_send" },
    { method: "POST", path: "/consent", operation: "parent_consent_request" },
  ];

  const rules: Record<string, unknown>[] = [
    {
      id: "whatsapp-per-user-daily-cap",
      kind: "rate_limit",
      operation: "whatsapp_send",
      scope: "recipient",
      max_calls: maxMsgsPerUserDay,
      window_seconds: 86_400,
    },
    {
      id: "parent-consent-rate-limit",
      kind: "rate_limit",
      operation: "parent_consent_request",
      scope: "recipient",
      max_calls: 3,
      window_seconds: 86_400,
    },
    {
      id: "forbid-payments-or-ads",
      kind: "forbid_operation",
      operations: ["create_payment_link", "create_refund", "create_payout", "ad_track", "user_profile_export"],
    },
  ];

  return {
    schema: 1,
    tenant: identity.tenant,
    tool: "whatsapp-study-explainer",
    name: `${identity.tenant}-study-explainer`,
    version,
    reviewed_by: identity.reviewedBy,
    approval_ttl_seconds: 86_400,
    offline_only: settings.offlineOnly,
    minor_consent_age: settings.explainer.requireParentConsentUnderAge,
    routes,
    rules,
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
  const settings = JSON.parse(readFileSync(file, "utf8")) as StudyExplainerSettings;
  const spec = buildGuardSpec(settings, { tenant, reviewedBy, version: Number(opt("version") ?? 1) });
  console.log(JSON.stringify(spec, null, 2));
}
