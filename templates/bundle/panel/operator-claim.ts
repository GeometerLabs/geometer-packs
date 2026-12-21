// Auto-claim Operator shop notification payload helper (strictly PII-free per ADR-0055).
// When an Operator saves a shop in the panel, the panel can record a PII-free claim file (shops/<shop>/fleet-claim.json)
// so the deployer (which alone holds the deployment key) can notify fleet which Operator owns the shop without manual
// `shop plan` intervention.
//
// Privacy boundary (ADR-0055): NO emails, NO phone numbers, NO customer or owner names, NO UPI IDs, NO secrets, NO free text.
// Only opaque IDs, template/channel/payment enum codes, and an ISO timestamp.
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { dirname, join } from "node:path";
import { SHOP_ID, serverPaths } from "./contract.ts";

export type ClaimPaymentMode = "upi" | "gateway";
export type ClaimChannelMode = "web-only" | "web+whatsapp";

export interface OperatorClaimPayload {
  schema: 1;
  kind: "operator_shop_claim";
  shop_id: string;
  operator_partner_id: string;
  template: string;
  payment_mode: ClaimPaymentMode;
  channel_mode: ClaimChannelMode;
  claimed_at: string;
}

const ALLOWED_KEYS = new Set([
  "schema",
  "kind",
  "shop_id",
  "operator_partner_id",
  "template",
  "payment_mode",
  "channel_mode",
  "claimed_at",
]);

const PARTNER_ID_RE = /^[a-z0-9][a-z0-9_-]{1,63}$/u;
const TEMPLATE_ID_RE = /^[a-z][a-z0-9-]{1,39}$/u;
const ISO_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,3})?Z$/u;
const PHONE_RUN_RE = /\d(?:[ .\-()]?\d){6,}/u;
const EMAIL_RE = /@|\b[a-z0-9._%+-]+\s*@\s*[a-z0-9.-]+\.[a-z]{2,}\b/iu;

export class ClaimPrivacyError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ClaimPrivacyError";
  }
}

/** Reject any string value that resembles an email address, UPI VPA, or phone number (ADR-0055). */
function assertNoPiiString(field: string, value: string): void {
  if (EMAIL_RE.test(value)) {
    throw new ClaimPrivacyError(`Refused operator claim: "${field}" must not contain an email or @ handle (ADR-0055).`);
  }
  if (field !== "claimed_at" && PHONE_RUN_RE.test(value)) {
    throw new ClaimPrivacyError(`Refused operator claim: "${field}" contains 7+ digits and looks like a phone number (ADR-0055).`);
  }
}

/** Validate an Operator shop claim payload against ADR-0055's strict PII-free boundary. */
export function assertPiiFreeClaimPayload(payload: unknown): OperatorClaimPayload {
  if (typeof payload !== "object" || payload === null || Array.isArray(payload)) {
    throw new ClaimPrivacyError("Operator claim payload must be a plain object.");
  }
  const obj = payload as Record<string, unknown>;
  for (const key of Object.keys(obj)) {
    if (!ALLOWED_KEYS.has(key)) {
      throw new ClaimPrivacyError(`Refused operator claim: unexpected field "${key}" is not allowed under ADR-0055.`);
    }
  }
  if (obj.schema !== 1 || obj.kind !== "operator_shop_claim") {
    throw new ClaimPrivacyError("Operator claim payload must have schema: 1 and kind: 'operator_shop_claim'.");
  }
  const shopId = obj.shop_id;
  const partnerId = obj.operator_partner_id;
  const template = obj.template;
  const paymentMode = obj.payment_mode;
  const channelMode = obj.channel_mode;
  const claimedAt = obj.claimed_at;

  if (typeof shopId !== "string" || !SHOP_ID.test(shopId)) {
    throw new ClaimPrivacyError("Operator claim shop_id is invalid.");
  }
  if (typeof partnerId !== "string" || !PARTNER_ID_RE.test(partnerId)) {
    throw new ClaimPrivacyError("Operator claim operator_partner_id must be an opaque fleet partner id (lowercase letters, digits, - or _).");
  }
  if (typeof template !== "string" || !TEMPLATE_ID_RE.test(template)) {
    throw new ClaimPrivacyError("Operator claim template is invalid.");
  }
  if (paymentMode !== "upi" && paymentMode !== "gateway") {
    throw new ClaimPrivacyError("Operator claim payment_mode must be 'upi' or 'gateway'.");
  }
  if (channelMode !== "web-only" && channelMode !== "web+whatsapp") {
    throw new ClaimPrivacyError("Operator claim channel_mode must be 'web-only' or 'web+whatsapp'.");
  }
  if (typeof claimedAt !== "string" || !ISO_RE.test(claimedAt)) {
    throw new ClaimPrivacyError("Operator claim claimed_at must be an ISO-8601 UTC timestamp.");
  }

  assertNoPiiString("shop_id", shopId);
  assertNoPiiString("operator_partner_id", partnerId);
  assertNoPiiString("template", template);

  return {
    schema: 1,
    kind: "operator_shop_claim",
    shop_id: shopId,
    operator_partner_id: partnerId,
    template,
    payment_mode: paymentMode,
    channel_mode: channelMode,
    claimed_at: claimedAt,
  };
}

/** Build and validate a strictly PII-free Operator shop auto-claim notification payload. */
export function buildOperatorClaimPayload(input: {
  shopId: string;
  operatorPartnerId: string;
  template: string;
  isGateway: boolean;
  hasWhatsApp: boolean;
  claimedAt?: string;
}): OperatorClaimPayload {
  return assertPiiFreeClaimPayload({
    schema: 1,
    kind: "operator_shop_claim",
    shop_id: input.shopId,
    operator_partner_id: input.operatorPartnerId,
    template: input.template,
    payment_mode: input.isGateway ? "gateway" : "upi",
    channel_mode: input.hasWhatsApp ? "web+whatsapp" : "web-only",
    claimed_at: input.claimedAt ?? new Date().toISOString(),
  });
}

export const operatorClaimFile = (serverDir: string, shopId: string): string =>
  join(serverPaths(serverDir).shop(shopId), "fleet-claim.json");

/** Atomically write a validated PII-free claim file in shops/<shop>/fleet-claim.json. */
export function writeOperatorClaim(serverDir: string, payload: OperatorClaimPayload): string {
  const valid = assertPiiFreeClaimPayload(payload);
  const file = operatorClaimFile(serverDir, valid.shop_id);
  mkdirSync(dirname(file), { recursive: true });
  const tmp = join(dirname(file), `.${randomBytes(6).toString("hex")}.tmp`);
  writeFileSync(tmp, `${JSON.stringify(valid, null, 2)}\n`, { mode: 0o644 });
  renameSync(tmp, file);
  return file;
}

/** Read and re-validate a saved Operator shop claim file, or undefined if absent/invalid. */
export function readOperatorClaim(serverDir: string, shopId: string): OperatorClaimPayload | undefined {
  if (!SHOP_ID.test(shopId)) return undefined;
  const file = operatorClaimFile(serverDir, shopId);
  if (!existsSync(file)) return undefined;
  try {
    return assertPiiFreeClaimPayload(JSON.parse(readFileSync(file, "utf8")));
  } catch {
    return undefined;
  }
}
