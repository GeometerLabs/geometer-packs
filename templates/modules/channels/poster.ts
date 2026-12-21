// Printable Counter QR Poster (GET /s/<shop>/poster) and Owner Quick-Share Bar words.
// Plain HTML rendered via `html` (zero scripts, zero inline styles, CSP-safe under PAGE_POLICY) with inline QR SVG and @media print CSS in look.ts (POSTER_CSS).
// Hindi, Malayalam and Kannada are machine-written and wait for a native reader.
import { html, raw } from "../core/html.ts";
import { LANGUAGES } from "../language/languages.ts";
import type { Language } from "../language/languages.ts";
import { textQrSvg } from "../qr/svg.ts";
import { POSTER_CSS } from "./look.ts";

export interface PosterWords {
  title: (shop: string) => string;
  headline: string;
  upiAccepted: (payee: string) => string;
  printTip: string;
  shareTitle: string;
  printPoster: string;
  shareOnWa: string;
  shareMessage: (shop: string, url: string) => string;
}

const NATIVE_LANG: Record<Language, string> = {
  en: "English",
  hi: "हिन्दी",
  ml: "മലയാളം",
  kn: "ಕನ್ನಡ",
};

export const POSTER_WORDS: Record<Language, PosterWords> = {
  en: {
    title: (shop) => `${shop} — Counter QR poster`,
    headline: "Scan to check prices, book, or pay — no app needed",
    upiAccepted: (payee) => `UPI accepted · ${payee}`,
    printTip: "Print or save as PDF from your browser menu to place at your counter.",
    shareTitle: "Counter QR & WhatsApp share",
    printPoster: "Print counter QR poster",
    shareOnWa: "Share shop link on WhatsApp",
    shareMessage: (shop, url) => `Check prices, book, or pay at ${shop} — no app needed: ${url}`,
  },
  hi: {
    title: (shop) => `${shop} — काउंटर QR पोस्टर`,
    headline: "दाम देखने, बुक करने या पेमेंट करने के लिए स्कैन करें — किसी ऐप की ज़रूरत नहीं",
    upiAccepted: (payee) => `UPI स्वीकार · ${payee}`,
    printTip: "काउंटर पर लगाने के लिए अपने ब्राउज़र मेनू से प्रिंट करें या PDF में सेव करें।",
    shareTitle: "काउंटर QR और WhatsApp शेयर",
    printPoster: "काउंटर QR पोस्टर प्रिंट करें",
    shareOnWa: "दुकान का लिंक WhatsApp पर शेयर करें",
    shareMessage: (shop, url) => `${shop} पर दाम देखें, बुक करें या पेमेंट करें — किसी ऐप की ज़रूरत नहीं: ${url}`,
  },
  ml: {
    title: (shop) => `${shop} — കൗണ്ടർ QR പോസ്റ്റർ`,
    headline: "വില നോക്കാനും ബുക്ക് ചെയ്യാനും പണമടയ്ക്കാനും സ്കാൻ ചെയ്യൂ — ആപ്പ് ആവശ്യമില്ല",
    upiAccepted: (payee) => `UPI സ്വീകരിക്കുന്നു · ${payee}`,
    printTip: "കൗണ്ടറിൽ വയ്ക്കാൻ ബ്രൗസർ മെനുവിൽ നിന്ന് പ്രിന്റ് ചെയ്യുകയോ PDF ആയി സേവ് ചെയ്യുകയോ ചെയ്യൂ.",
    shareTitle: "കൗണ്ടർ QR & WhatsApp ഷെയർ",
    printPoster: "കൗണ്ടർ QR പോസ്റ്റർ പ്രിന്റ് ചെയ്യുക",
    shareOnWa: "കടയുടെ ലിങ്ക് WhatsApp-ൽ ഷെയർ ചെയ്യുക",
    shareMessage: (shop, url) => `${shop}-ൽ വില നോക്കാനും ബുക്ക് ചെയ്യാനും പണമടയ്ക്കാനും — ആപ്പ് ആവശ്യമില്ല: ${url}`,
  },
  kn: {
    title: (shop) => `${shop} — ಕೌಂಟರ್ QR ಪೋಸ್ಟರ್`,
    headline: "ಬೆಲೆ ನೋಡಲು, ಬುಕ್ ಮಾಡಲು ಅಥವಾ ಪಾವತಿಸಲು ಸ್ಕ್ಯಾನ್ ಮಾಡಿ — ಯಾವುದೇ ಆ್ಯಪ್ ಅಗತ್ಯವಿಲ್ಲ",
    upiAccepted: (payee) => `UPI ಸ್ವೀಕರಿಸಲಾಗುತ್ತದೆ · ${payee}`,
    printTip: "ಕೌಂಟರ್‌ನಲ್ಲಿ ಇಡಲು ನಿಮ್ಮ ಬ್ರೌಸರ್ ಮೆನುವಿನಿಂದ ಪ್ರಿಂಟ್ ಮಾಡಿ ಅಥವಾ PDF ಆಗಿ ಸೇವ್ ಮಾಡಿ.",
    shareTitle: "ಕೌಂಟರ್ QR ಮತ್ತು WhatsApp ಹಂಚಿಕೆ",
    printPoster: "ಕೌಂಟರ್ QR ಪೋಸ್ಟರ್ ಪ್ರಿಂಟ್ ಮಾಡಿ",
    shareOnWa: "ಅಂಗಡಿಯ ಲಿಂಕ್ WhatsApp ನಲ್ಲಿ ಹಂಚಿಕೊಳ್ಳಿ",
    shareMessage: (shop, url) => `${shop} ನಲ್ಲಿ ಬೆಲೆ ನೋಡಿ, ಬುಕ್ ಮಾಡಿ ಅಥವಾ ಪಾವತಿಸಿ — ಯಾವುದೇ ಆ್ಯಪ್ ಅಗತ್ಯವಿಲ್ಲ: ${url}`,
  },
};

export interface CounterPosterInput {
  shopName: string;
  qrTarget: string;
  posterUrl: string;
  language: Language;
  address?: string;
  upiPayee?: string;
}

/** Zero-JS, CSP-safe printable Counter QR Poster page for any shop kind. */
export function counterPosterPage(o: CounterPosterInput): string {
  const w = POSTER_WORDS[o.language];
  const svg = textQrSvg(o.qrTarget, { label: o.qrTarget });
  const langLinks = LANGUAGES.map((l) =>
    l === o.language
      ? html`<b>${NATIVE_LANG[l]}</b>`
      : html`<a href="${o.posterUrl}?lang=${l}">${NATIVE_LANG[l]}</a>`,
  );
  return `<!doctype html>${html`<html lang="${o.language}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${w.title(o.shopName)}</title><style>${raw(POSTER_CSS)}</style></head><body class="poster"><main class="poster-card"><h1>${o.shopName}</h1>${o.address ? html`<p class="where">${o.address}</p>` : ""}<p class="poster-headline">${w.headline}</p><div class="poster-qr">${raw(svg)}</div><p class="poster-url">${o.qrTarget}</p>${o.upiPayee ? html`<p class="poster-upi">${w.upiAccepted(o.upiPayee)}</p>` : ""}</main><div class="poster-tools no-print"><nav class="langs" aria-label="Language">${langLinks}</nav><p class="note">${w.printTip}</p></div></body></html>`.markup}`;
}
