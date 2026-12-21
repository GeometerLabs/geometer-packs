// UPI VPA sanity validator for the panel's payment step: checks NPCI format (reusing modules/payments/providers/upi/link.ts),
// recognizes common Indian PSP / bank handles, flags email domains and likely typos with plain-language warnings before saving.
// Pure and offline: never calls any UPI network or makes a payment.
import { normaliseVpa, vpaProblem } from "../../modules/payments/providers/index.ts";

export interface UpiValidationResult {
  valid: boolean;
  normalized: string;
  handle: string;
  knownHandle: boolean;
  provider?: string;
  error?: string;
  warnings: string[];
  suggestion?: string;
}

/** Common NPCI PSP & bank UPI handles mapped to their human-readable app/bank name. */
export const KNOWN_UPI_HANDLES: Readonly<Record<string, string>> = {
  // Google Pay
  okaxis: "Google Pay (Axis Bank)",
  okhdfcbank: "Google Pay (HDFC Bank)",
  okicici: "Google Pay (ICICI Bank)",
  oksbi: "Google Pay (SBI)",
  // PhonePe
  ybl: "PhonePe (YES Bank)",
  ibl: "PhonePe (ICICI Bank)",
  axl: "PhonePe (Axis Bank)",
  // Paytm
  paytm: "Paytm",
  ptyes: "Paytm (YES Bank)",
  ptaxis: "Paytm (Axis Bank)",
  pthdfc: "Paytm (HDFC Bank)",
  ptsbi: "Paytm (SBI)",
  // BHIM & Amazon Pay & WhatsApp Pay
  upi: "BHIM UPI",
  apl: "Amazon Pay (Axis Bank)",
  yapl: "Amazon Pay (YES Bank)",
  rapl: "Amazon Pay (RBL Bank)",
  waaxis: "WhatsApp Pay (Axis Bank)",
  wahdfcbank: "WhatsApp Pay (HDFC Bank)",
  waicici: "WhatsApp Pay (ICICI Bank)",
  wasbi: "WhatsApp Pay (SBI)",
  // Major Indian banks & PSPs
  sbi: "State Bank of India",
  icici: "ICICI Bank",
  hdfcbank: "HDFC Bank",
  axisbank: "Axis Bank",
  kotak: "Kotak Mahindra Bank",
  indus: "IndusInd Bank",
  federal: "Federal Bank",
  fbl: "Federal Bank",
  barodampay: "Bank of Baroda",
  cnrb: "Canara Bank",
  mahb: "Bank of Maharashtra",
  uboi: "Union Bank of India",
  idbi: "IDBI Bank",
  dbs: "DBS Bank",
  hsbc: "HSBC",
  rbl: "RBL Bank",
  yesbank: "YES Bank",
  yesbankltd: "YES Bank",
  airtel: "Airtel Payments Bank",
  airtelpaymentsbank: "Airtel Payments Bank",
  jio: "Jio Payments Bank",
  freecharge: "Freecharge",
  ikwik: "MobiKwik",
  naviaxis: "Navi (Axis Bank)",
  superyes: "super.money (YES Bank)",
  jupiteraxis: "Jupiter (Axis Bank)",
  sliceaxis: "Slice (Axis Bank)",
  cred: "CRED",
  axisb: "CRED (Axis Bank)",
  fam: "FamPay",
  bajaj: "Bajaj Finserv",
  pingpay: "Axis PingPay",
  timecosmos: "Cosmos Bank",
  postbank: "India Post Payments Bank",
  pnb: "Punjab National Bank",
  indianbank: "Indian Bank",
  iob: "Indian Overseas Bank",
  kbl: "Karnataka Bank",
  kvb: "Karur Vysya Bank",
  sib: "South Indian Bank",
  cub: "City Union Bank",
  bandhan: "Bandhan Bank",
  au: "AU Small Finance Bank",
  equitas: "Equitas Small Finance Bank",
  ujjivan: "Ujjivan Small Finance Bank",
  idfcbank: "IDFC FIRST Bank",
  sc: "Standard Chartered",
  citi: "Citibank",
  citigold: "Citibank",
};

/** Common typos or app-name mistakes people type after @. */
const HANDLE_TYPOS: Readonly<Record<string, string>> = {
  okicic: "okicici",
  okicicibank: "okicici",
  okhdfc: "okhdfcbank",
  okaxix: "okaxis",
  okaxiz: "okaxis",
  oksb: "oksbi",
  paytem: "paytm",
  paytn: "paytm",
  patym: "paytm",
  ybi: "ybl",
  yb1: "ybl",
  ib1: "ibl",
  ax1: "axl",
  axis: "axisbank",
  hdfc: "hdfcbank",
  icic: "icici",
  kotakbank: "kotak",
  idfc: "idfcbank",
};

const APP_NAME_MISTAKES: Readonly<Record<string, string>> = {
  gpay: "Google Pay UPI IDs end in @okaxis, @okhdfcbank, @okicici, or @oksbi (not @gpay).",
  googlepay: "Google Pay UPI IDs end in @okaxis, @okhdfcbank, @okicici, or @oksbi (not @googlepay).",
  phonepe: "PhonePe UPI IDs end in @ybl, @ibl, or @axl (not @phonepe).",
  bhim: "BHIM UPI IDs end in @upi (not @bhim).",
  whatsapp: "WhatsApp Pay UPI IDs end in @waaxis, @wahdfcbank, @waicici, or @wasbi (not @whatsapp).",
};

const EMAIL_TLDS = /\.(?:com|in|org|net|co|io|edu|gov|me|dev|app)$/u;

/** Levenshtein edit distance (bounded for short strings) to catch 1-character typos in PSP handles. */
function editDistance(a: string, b: string): number {
  if (Math.abs(a.length - b.length) > 2) return 3;
  const prev = Array.from({ length: b.length + 1 }, (_, j) => j);
  for (let i = 1; i <= a.length; i++) {
    const curr = [i];
    for (let j = 1; j <= b.length; j++) {
      const cost = a[i - 1] === b[j - 1] ? 0 : 1;
      curr[j] = Math.min(prev[j] + 1, curr[j - 1] + 1, prev[j - 1] + cost);
    }
    for (let j = 0; j <= b.length; j++) prev[j] = curr[j];
  }
  return prev[b.length];
}

/**
 * Validate a UPI VPA (e.g. "glowsalon@okicici").
 * - Rejects malformed syntax and obvious email domains (e.g. "@gmail.com").
 * - Recognizes common NPCI bank/PSP handles and warns (without falsely blocking new bank handles) when a handle
 *   is unfamiliar or looks like a typo, suggesting the likely handle when one is close.
 */
export function validateUpiId(raw: string): UpiValidationResult {
  const trimmed = (raw ?? "").trim();
  const normalized = normaliseVpa(trimmed);
  const at = normalized.indexOf("@");
  const user = at >= 0 ? normalized.slice(0, at) : normalized;
  const handle = at >= 0 ? normalized.slice(at + 1) : "";

  if (at > 0 && EMAIL_TLDS.test(handle)) {
    return {
      valid: false,
      normalized,
      handle,
      knownHandle: false,
      error: `"${trimmed}" looks like an email address, not a UPI ID. Check the shop's UPI app (for example, name@okicici or name@ybl).`,
      warnings: [],
    };
  }

  const shapeErr = vpaProblem(trimmed);
  if (shapeErr) {
    return { valid: false, normalized, handle, knownHandle: false, error: shapeErr, warnings: [] };
  }

  const warnings: string[] = [];
  if (user.startsWith(".") || user.endsWith(".") || user.includes("..")) {
    warnings.push(`"${normalized}" has a leading, trailing, or double dot before @; double-check it in the shop's UPI app.`);
  }
  if (/^\d{10}$/u.test(user) && !/^[6-9]\d{9}$/u.test(user)) {
    warnings.push(`"${user}" is 10 digits but does not start with 6–9; double-check that the mobile number in the UPI ID is right.`);
  }

  const provider = KNOWN_UPI_HANDLES[handle];
  if (provider) {
    return { valid: true, normalized, handle, knownHandle: true, provider, warnings };
  }

  if (handle in APP_NAME_MISTAKES) {
    warnings.push(APP_NAME_MISTAKES[handle]);
    const suggestion = handle === "bhim" ? `${user}@upi` : undefined;
    return { valid: true, normalized, handle, knownHandle: false, warnings, ...(suggestion ? { suggestion } : {}) };
  }

  if (handle in HANDLE_TYPOS) {
    const fixed = HANDLE_TYPOS[handle];
    const suggestion = `${user}@${fixed}`;
    warnings.push(`"@${handle}" is not a common UPI handle. Did you mean "${suggestion}" (${KNOWN_UPI_HANDLES[fixed]})?`);
    return { valid: true, normalized, handle, knownHandle: false, warnings, suggestion };
  }

  // Check distance-1 match against known handles of length >= 4
  let closest: string | undefined;
  for (const known of Object.keys(KNOWN_UPI_HANDLES)) {
    if (known.length >= 4 && editDistance(handle, known) === 1) {
      closest = known;
      break;
    }
  }
  if (closest) {
    const suggestion = `${user}@${closest}`;
    warnings.push(`"@${handle}" is uncommon and looks close to "@${closest}" (${KNOWN_UPI_HANDLES[closest]}). Check if you meant "${suggestion}".`);
    return { valid: true, normalized, handle, knownHandle: false, warnings, suggestion };
  }

  warnings.push(`"@${handle}" is not in the list of common UPI handles. Read "${normalized}" back to the shop owner to confirm it matches their UPI app.`);
  return { valid: true, normalized, handle, knownHandle: false, warnings };
}
