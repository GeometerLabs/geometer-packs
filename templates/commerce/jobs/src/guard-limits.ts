// ONE settings value, two places that act on it: settings.refund.limitInr (whole rupees) and Guard's
// call_bound_approval threshold (paise) are always derived from the exact same number.
import type { JobsSettings } from "./settings.ts";
import { approvalTtlFrom, capsFrom, paymentLimitsSpecFrom, rupeesToPaise } from "../../../../modules/payments/guard-limits.ts";
import type { LimitsSpec, LimitsSpecIdentity, PaymentCaps } from "../../../../modules/payments/guard-limits.ts";
import { gatewayGuardOf } from "../../../../modules/payments/providers/index.ts";
import type { GatewayGuard } from "../../../../modules/payments/providers/types.ts";

export const DEFAULT_MAX_LINK_INR = 25_000;

/** The refund amount (paise) above which Guard holds the call for owner approval. */
export const refundThresholdPaise = (settings: JobsSettings): number => rupeesToPaise(settings.refund.limitInr);

/** Maximum payment link amount in paise (defaults to ₹25,000 if not set). */
export const maxLinkPaise = (settings: JobsSettings): number => rupeesToPaise(settings.payment.maxLinkInr ?? DEFAULT_MAX_LINK_INR);

/** Maximum single refund bound in paise (visit advance when set, else max link amount). */
export const maxRefundBoundPaise = (settings: JobsSettings): number => {
  const advanceInr = settings.visit?.enabled && settings.visit.advanceInr > 0 ? settings.visit.advanceInr : 0;
  const boundInr = Math.max(advanceInr, settings.payment.maxLinkInr ?? DEFAULT_MAX_LINK_INR);
  return rupeesToPaise(boundInr);
};

export function gatewayLimitsSpec(
  settings: JobsSettings,
  identity: LimitsSpecIdentity,
  options: { caps?: Partial<PaymentCaps>; approvalTtlSeconds?: number; gateway?: GatewayGuard } = {},
): LimitsSpec {
  if (!Number.isInteger(identity.version) || identity.version < 1) {
    throw new Error("The spec's version must be a whole number, 1 or more.");
  }
  const linkMax = maxLinkPaise(settings);
  const refundMax = maxRefundBoundPaise(settings);
  const defaultCaps: Partial<PaymentCaps> = {
    refundPaisePerDay: Math.max(500_000, refundMax),
    ...options.caps,
  };
  const caps = capsFrom(defaultCaps);
  const approvalTtlSeconds = approvalTtlFrom(options.approvalTtlSeconds);
  return paymentLimitsSpecFrom(
    {
      identity,
      approvalTtlSeconds,
      caps,
      link: { ruleId: "job-payment-link-bound", minPaise: 100, maxPaise: linkMax },
      refundBound: { ruleId: "refund-at-most-paid-bound", maxPaise: refundMax },
      refundThresholdPaise: refundThresholdPaise(settings),
    },
    options.gateway ?? gatewayGuardOf(settings.payment),
  );
}
