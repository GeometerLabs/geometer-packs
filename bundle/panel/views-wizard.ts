// Classic 5-step onboarding wizard (Welcome -> Terms -> Choose -> Connect -> Finish),
// zero-JS scrollable combined Terms with localized Operator summary + Save/Print + signed acceptance,
// 4 plain live states (Live, Waiting to switch on, Stopped, Needs attention) with manual "Check status"
// (no continuous auto-refresh), and First Real Test Check page.
// 100% zero JavaScript, zero inline styles, strict CSP, HTML-escaped by default.
import type { Language } from "../../modules/language/languages.ts";
import type { LiveView } from "./contract.ts";
import { html, raw } from "./html.ts";
import type { Raw } from "./html.ts";
import { csrf, layout, when } from "./views.ts";
import type { Ctx } from "./views.ts";
import type { TermsAcceptanceRecord, TermsDocument } from "./terms.ts";

export type WizardStep = 1 | 2 | 3 | 4 | 5;

const WIZARD_LABELS: Record<Language, readonly { n: WizardStep; label: string }[]> = {
  en: [
    { n: 1, label: "Welcome" },
    { n: 2, label: "Terms" },
    { n: 3, label: "Choose" },
    { n: 4, label: "Connect" },
    { n: 5, label: "Finish" },
  ],
  hi: [
    { n: 1, label: "स्वागत" },
    { n: 2, label: "शर्तें" },
    { n: 3, label: "चुनें" },
    { n: 4, label: "जोड़ें" },
    { n: 5, label: "पूरा करें" },
  ],
  ml: [
    { n: 1, label: "സ്വാഗതം" },
    { n: 2, label: "നിബന്ധനകൾ" },
    { n: 3, label: "തിരഞ്ഞെടുക്കുക" },
    { n: 4, label: "കണക്റ്റ്" },
    { n: 5, label: "പൂർത്തിയാക്കുക" },
  ],
  kn: [
    { n: 1, label: "ಸ್ವಾಗತ" },
    { n: 2, label: "ನಿಯಮಗಳು" },
    { n: 3, label: "ಆಯ್ಕೆಮಾಡಿ" },
    { n: 4, label: "ಸಂಪರ್ಕಿಸಿ" },
    { n: 5, label: "ಮುಗಿಸಿ" },
  ],
};

const WIZARD_ARIA: Record<Language, (current: WizardStep) => string> = {
  en: (current) => `Setup step ${current} of 5`,
  hi: (current) => `सेटअप चरण ${current} / 5`,
  ml: (current) => `സെറ്റപ്പ് ഘട്ടം ${current} / 5`,
  kn: (current) => `ಸೆಟಪ್ ಹಂತ ${current} / 5`,
};

/** Classic 5-step progress bar rendered across onboarding views (zero-JS). */
export function wizardBar(current: WizardStep, lang: Language = "en"): Raw {
  const labels = WIZARD_LABELS[lang] ?? WIZARD_LABELS.en;
  const aria = (WIZARD_ARIA[lang] ?? WIZARD_ARIA.en)(current);
  return html`<ol class="wizard-steps" aria-label="${aria}">${labels.map((s) => {
    const cls = s.n < current ? "done" : s.n === current ? "now" : "todo";
    const mark = s.n < current ? "✓ " : `${s.n}. `;
    return html`<li class="${cls}" ${s.n === current ? raw('aria-current="step"') : ""}>${mark}${s.label}</li>`;
  })}</ol>`;
}

/** Approved Operator terms key-points summary (matching public-web/src/account/partner.ts OPERATOR_TERMS). */
export const OPERATOR_TERMS_SUMMARY: Record<Language, { heading: string; points: readonly string[] }> = {
  en: {
    heading: "Operator terms",
    points: [
      "You must be 18 or older. The shops you set up are your clients — you bill the shop and Geometer bills you. We never take a shop you set up as our direct customer.",
      "Set up each shop only with the owner’s permission, and agree on its prices, deposit, refund limit and hours before it goes live.",
      "Geometer never receives or holds money of shops or their customers. Payments go straight to the shop’s own account.",
      "Guard holds each shop’s keys and checks every action outside the AI. Do not bypass or remove Guard. You can stop a shop or close your account at any time.",
    ],
  },
  hi: {
    heading: "ऑपरेटर शर्तें",
    points: [
      "आपकी उम्र 18 वर्ष या उससे अधिक होनी चाहिए। आप जो दुकानें सेट अप करते हैं वे आपकी क्लाइंट हैं — आप दुकान को बिल करते हैं और Geometer आपको बिल करता है। हम आपकी सेट अप की गई किसी भी दुकान को सीधे अपने ग्राहक के रूप में नहीं लेते।",
      "हर दुकान मालिक की अनुमति से सेट अप करें और लाइव करने से पहले कीमतें, डिपॉज़िट, रिफंड सीमा और समय तय करें।",
      "Geometer कभी भी दुकानों या ग्राहकों का पैसा नहीं लेता या रखता। भुगतान सीधे दुकान के अपने खाते में जाता है।",
      "Guard हर दुकान की कुंजियाँ सुरक्षित रखता है और AI के बाहर हर कार्रवाई की जाँच करता है। Guard को हटाएँ या बायपास न करें। आप कभी भी दुकान बंद कर सकते हैं या अपना खाता बंद कर सकते हैं।",
    ],
  },
  ml: {
    heading: "ഓപ്പറേറ്റർ നിബന്ധനകൾ",
    points: [
      "നിങ്ങൾക്ക് 18 വയസ്സോ അതിൽ കൂടുതലോ പ്രായമുണ്ടായിരിക്കണം. നിങ്ങൾ സജ്ജമാക്കുന്ന കടകൾ നിങ്ങളുടെ ക്ലയന്റുകളാണ് — നിങ്ങൾ കടയ്ക്ക് ബിൽ നൽകും, Geometer നിങ്ങൾക്ക് ബിൽ നൽകും. നിങ്ങൾ സജ്ജമാക്കിയ ഒരു കടയെയും ഞങ്ങൾ നേരിട്ടുള്ള ഉപഭോക്താവായി ഏറ്റെടുക്കില്ല.",
      "ഓരോ കടയും ഉടമയുടെ അനുമതിയോടെ മാത്രം സജ്ജമാക്കുക; ലൈവാക്കുന്നതിന് മുമ്പ് വില, ഡിപ്പോസിറ്റ്, റീഫണ്ട് പരിധി, സമയം എന്നിവ സമ്മതിക്കുക.",
      "Geometer ഒരിക്കലും കടകളുടെയോ ഉപഭോക്താക്കളുടെയോ പണം സ്വീകരിക്കുകയോ കൈവശം വയ്ക്കുകയോ ചെയ്യുന്നില്ല. പണം നേരിട്ട് കടയുടെ സ്വന്തം അക്കൗണ്ടിലേക്ക് പോകും.",
      "Guard ഓരോ കടയുടെയും കീകൾ സൂക്ഷിക്കുകയും AI-ക്ക് പുറത്ത് ഓരോ നടപടിയും പരിശോധിക്കുകയും ചെയ്യുന്നു. Guard നീക്കുകയോ മറികടക്കുകയോ ചെയ്യരുത്. നിങ്ങൾക്ക് എപ്പോൾ വേണമെങ്കിലും കട നിർത്താനോ അക്കൗണ്ട് അവസാനിപ്പിക്കാനോ കഴിയും.",
    ],
  },
  kn: {
    heading: "ಆಪರೇಟರ್ ನಿಯಮಗಳು",
    points: [
      "ನಿಮಗೆ 18 ವರ್ಷ ಅಥವಾ ಅದಕ್ಕಿಂತ ಹೆಚ್ಚು ವಯಸ್ಸಾಗಿರಬೇಕು. ನೀವು ಸೆಟ್ ಅಪ್ ಮಾಡುವ ಅಂಗಡಿಗಳು ನಿಮ್ಮ ಕ್ಲೈಂಟ್‌ಗಳು — ನೀವು ಅಂಗಡಿಗೆ ಬಿಲ್ ಮಾಡುತ್ತೀರಿ ಮತ್ತು Geometer ನಿಮಗೆ ಬಿಲ್ ಮಾಡುತ್ತದೆ. ನೀವು ಸೆಟ್ ಅಪ್ ಮಾಡಿದ ಯಾವುದೇ ಅಂಗಡಿಯನ್ನು ನಾವು ನಮ್ಮ ನೇರ ಗ್ರಾಹಕರನ್ನಾಗಿ ತೆಗೆದುಕೊಳ್ಳುವುದಿಲ್ಲ.",
      "ಪ್ರತಿ ಅಂಗಡಿಯನ್ನು ಮಾಲೀಕರ ಅನುಮತಿಯೊಂದಿಗೆ ಮಾತ್ರ ಸೆಟ್ ಅಪ್ ಮಾಡಿ; ಲೈವ್ ಮಾಡುವ ಮೊದಲು ಬೆಲೆಗಳು, ಠೇವಣಿ, ರೀಫಂಡ್ ಮಿತಿ ಮತ್ತು ಸಮಯವನ್ನು ಒಪ್ಪಿಕೊಳ್ಳಿ.",
      "Geometer ಎಂದಿಗೂ ಅಂಗಡಿಗಳ ಅಥವಾ ಗ್ರಾಹಕರ ಹಣವನ್ನು ಪಡೆಯುವುದಿಲ್ಲ ಅಥವಾ ಇಟ್ಟುಕೊಳ್ಳುವುದಿಲ್ಲ. ಪಾವತಿಗಳು ನೇರವಾಗಿ ಅಂಗಡಿಯ ಸ್ವಂತ ಖಾತೆಗೆ ಹೋಗುತ್ತವೆ.",
      "Guard ಪ್ರತಿ ಅಂಗಡಿಯ ಕೀಗಳನ್ನು ಇಟ್ಟುಕೊಳ್ಳುತ್ತದೆ ಮತ್ತು AI ಯ ಹೊರಗೆ ಪ್ರತಿ ಕ್ರಿಯೆಯನ್ನು ಪರಿಶೀಲಿಸುತ್ತದೆ. Guard ಅನ್ನು ತೆಗೆಯಬೇಡಿ ಅಥವಾ ಬೈಪಾಸ್ ಮಾಡಬೇಡಿ. ನೀವು ಯಾವಾಗ ಬೇಕಾದರೂ ಅಂಗಡಿಯನ್ನು ನಿಲ್ಲಿಸಬಹುದು ಅಥವಾ ಖಾತೆಯನ್ನು ಮುಚ್ಚಬಹುದು.",
    ],
  },
};

export interface TermsStepCopy {
  title: string;
  heading: string;
  versionLabel: string;
  shaLabel: string;
  updatedNotice: string;
  problemsHeading: string;
  acceptedPrefix: (name: string, date: string, version: string) => string;
  continueToChoose: string;
  summaryNote: string;
  fullTextHeading: string;
  fullTextNote?: string;
  downloadButton: string;
  yourName: string;
  agreementLegend: string;
  agreeLabel: string;
  agreeHelp: string;
  agreeButton: string;
  backToWelcome: string;
  problems: { nameRequired: string; agreeRequired: string };
}

const TERMS_STEP_COPY: Record<Language, TermsStepCopy> = {
  en: {
    title: "Terms · Setup",
    heading: "Geometer software & product terms",
    versionLabel: "Version",
    shaLabel: "SHA-256",
    updatedNotice: "The terms text has changed since your last acceptance. Please review and accept this version before creating or saving a shop.",
    problemsHeading: "Please check before continuing",
    acceptedPrefix: (name, date, version) => `Accepted by ${name} on ${date} (version ${version}).`,
    continueToChoose: "Continue to Step 3: Choose",
    summaryNote: "Key points at a glance:",
    fullTextHeading: "Full Version 1.0 legal terms",
    downloadButton: "Save / Print terms",
    yourName: "Your Name",
    agreementLegend: "Agreement",
    agreeLabel: "I have read and agree to these terms",
    agreeHelp: "Your acceptance is recorded with the version, SHA-256 digest, date, and an Ed25519 signature in the panel's ledger.",
    agreeButton: "Agree and continue",
    backToWelcome: "Back to Welcome",
    problems: {
      nameRequired: "Enter your name (up to 120 characters).",
      agreeRequired: 'Tick "I have read and agree to these terms" before continuing.',
    },
  },
  hi: {
    title: "शर्तें · सेटअप",
    heading: "Geometer सॉफ़्टवेयर और उत्पाद शर्तें",
    versionLabel: "संस्करण",
    shaLabel: "SHA-256",
    updatedNotice: "आपकी पिछली सहमति के बाद शर्तों का पाठ बदल गया है। दुकान बनाने या सहेजने से पहले कृपया इस संस्करण को पढ़ें और स्वीकार करें।",
    problemsHeading: "आगे बढ़ने से पहले कृपया जाँचें",
    acceptedPrefix: (name, date, version) => `${name} द्वारा ${date} को स्वीकृत (संस्करण ${version})।`,
    continueToChoose: "चरण 3 पर आगे बढ़ें: चुनें",
    summaryNote: "मुख्य बातें एक नज़र में:",
    fullTextHeading: "पूर्ण संस्करण 1.0 कानूनी शर्तें (अंग्रेज़ी)",
    fullTextNote: "ऊपर मुख्य बिंदुओं का हिंदी सारांश है। नीचे दिया गया अंग्रेज़ी पाठ ही आधिकारिक कानूनी संस्करण 1.0 है।",
    downloadButton: "शर्तें सहेजें / प्रिंट करें",
    yourName: "आपका नाम",
    agreementLegend: "सहमति",
    agreeLabel: "मैंने ये शर्तें पढ़ ली हैं और इनसे सहमत हूँ",
    agreeHelp: "आपकी सहमति संस्करण, SHA-256 डाइजेस्ट, तारीख और Ed25519 हस्ताक्षर के साथ पैनल के रिकॉर्ड में दर्ज की जाती है।",
    agreeButton: "सहमत हूँ और आगे बढ़ें",
    backToWelcome: "स्वागत पर वापस जाएँ",
    problems: {
      nameRequired: "अपना नाम लिखें (अधिकतम 120 अक्षर)।",
      agreeRequired: 'आगे बढ़ने से पहले "मैंने ये शर्तें पढ़ ली हैं और इनसे सहमत हूँ" पर टिक करें।',
    },
  },
  ml: {
    title: "നിബന്ധനകൾ · സെറ്റപ്പ്",
    heading: "Geometer സോഫ്റ്റ്‌വെയർ & ഉൽപ്പന്ന നിബന്ധനകൾ",
    versionLabel: "പതിപ്പ്",
    shaLabel: "SHA-256",
    updatedNotice: "നിങ്ങൾ അവസാനമായി സമ്മതിച്ചതിന് ശേഷം നിബന്ധനകൾ മാറിയിട്ടുണ്ട്. കട നിർമ്മിക്കുന്നതിനോ സേവ് ചെയ്യുന്നതിനോ മുമ്പ് ഈ പതിപ്പ് പരിശോധിച്ച് അംഗീകരിക്കുക.",
    problemsHeading: "തുടരുന്നതിന് മുമ്പ് ദയവായി പരിശോധിക്കുക",
    acceptedPrefix: (name, date, version) => `${name} ${date}-ന് അംഗീകരിച്ചു (പതിപ്പ് ${version}).`,
    continueToChoose: "ഘട്ടം 3-ലേക്ക് തുടരുക: തിരഞ്ഞെടുക്കുക",
    summaryNote: "പ്രധാന കാര്യങ്ങൾ ഒറ്റനോട്ടത്തിൽ:",
    fullTextHeading: "പൂർണ്ണ പതിപ്പ് 1.0 നിയമപരമായ നിബന്ധനകൾ (ഇംഗ്ലീഷ്)",
    fullTextNote: "മുകളിൽ പ്രധാന കാര്യങ്ങളുടെ മലയാളം സംഗ്രഹം നൽകിയിട്ടുണ്ട്. താഴെ കാണുന്ന ഇംഗ്ലീഷ് പാഠമാണ് ഔദ്യോഗിക നിയമപരമായ പതിപ്പ് 1.0.",
    downloadButton: "നിബന്ധനകൾ സേവ് / പ്രിന്റ് ചെയ്യുക",
    yourName: "നിങ്ങളുടെ പേര്",
    agreementLegend: "സമ്മതം",
    agreeLabel: "ഞാൻ ഈ നിബന്ധനകൾ വായിക്കുകയും അവയോട് യോജിക്കുകയും ചെയ്യുന്നു",
    agreeHelp: "നിങ്ങളുടെ സമ്മതം പതിപ്പ്, SHA-256 ഡൈജസ്റ്റ്, തീയതി, Ed25519 ഒപ്പ് എന്നിവയോടൊപ്പം പാനലിന്റെ രേഖയിൽ സൂക്ഷിക്കുന്നു.",
    agreeButton: "സമ്മതിച്ച് തുടരുക",
    backToWelcome: "സ്വാഗതത്തിലേക്ക് മടങ്ങുക",
    problems: {
      nameRequired: "നിങ്ങളുടെ പേര് നൽകുക (പരമാവധി 120 അക്ഷരങ്ങൾ).",
      agreeRequired: 'തുടരുന്നതിന് മുമ്പ് "ഞാൻ ഈ നിബന്ധനകൾ വായിക്കുകയും അവയോട് യോജിക്കുകയും ചെയ്യുന്നു" എന്നത് ടിക്ക് ചെയ്യുക.',
    },
  },
  kn: {
    title: "ನಿಯಮಗಳು · ಸೆಟಪ್",
    heading: "Geometer ಸಾಫ್ಟ್‌ವೇರ್ ಮತ್ತು ಉತ್ಪನ್ನ ನಿಯಮಗಳು",
    versionLabel: "ಆವೃತ್ತಿ",
    shaLabel: "SHA-256",
    updatedNotice: "ನಿಮ್ಮ ಕೊನೆಯ ಒಪ್ಪಿಗೆಯ ನಂತರ ನಿಯಮಗಳ ಪಠ್ಯ ಬದಲಾಗಿದೆ. ಅಂಗಡಿಯನ್ನು ರಚಿಸುವ ಅಥವಾ ಉಳಿಸುವ ಮೊದಲು ದಯವಿಟ್ಟು ಈ ಆವೃತ್ತಿಯನ್ನು ಪರಿಶೀಲಿಸಿ ಒಪ್ಪಿಕೊಳ್ಳಿ.",
    problemsHeading: "ಮುಂದುವರಿಯುವ ಮೊದಲು ದಯವಿಟ್ಟು ಪರಿಶೀಲಿಸಿ",
    acceptedPrefix: (name, date, version) => `${name} ಅವರು ${date} ರಂದು ಒಪ್ಪಿಕೊಂಡಿದ್ದಾರೆ (ಆವೃತ್ತಿ ${version}).`,
    continueToChoose: "ಹಂತ 3ಕ್ಕೆ ಮುಂದುವರಿಯಿರಿ: ಆಯ್ಕೆಮಾಡಿ",
    summaryNote: "ಮುಖ್ಯ ಅಂಶಗಳು ಒಂದೇ ನೋಟದಲ್ಲಿ:",
    fullTextHeading: "ಪೂರ್ಣ ಆವೃತ್ತಿ 1.0 ಕಾನೂನು ನಿಯಮಗಳು (ಇಂಗ್ಲಿಷ್)",
    fullTextNote: "ಮೇಲೆ ಮುಖ್ಯ ಅಂಶಗಳ ಕನ್ನಡ ಸಾರಾಂಶವಿದೆ. ಕೆಳಗಿರುವ ಇಂಗ್ಲಿಷ್ ಪಠ್ಯವೇ ಅಧಿಕೃತ ಕಾನೂನು ಆವೃತ್ತಿ 1.0 ಆಗಿದೆ.",
    downloadButton: "ನಿಯಮಗಳನ್ನು ಉಳಿಸಿ / ಮುದ್ರಿಸಿ",
    yourName: "ನಿങ്ങളുടെ ಹೆಸರು",
    agreementLegend: "ಒಪ್ಪಿಗೆ",
    agreeLabel: "ನಾನು ಈ ನಿಯಮಗಳನ್ನು ಓದಿದ್ದೇನೆ ಮತ್ತು ಒಪ್ಪುತ್ತೇನೆ",
    agreeHelp: "ನಿಮ್ಮ ಒಪ್ಪಿಗೆಯನ್ನು ಆವೃತ್ತಿ, SHA-256 ಡೈಜೆಸ್ಟ್, ದಿನಾಂಕ ಮತ್ತು Ed25519 ಸಹಿಯೊಂದಿಗೆ ಪ್ಯಾನೆಲ್‌ನ ದಾಖಲೆಯಲ್ಲಿ ಉಳಿಸಲಾಗುತ್ತದೆ.",
    agreeButton: "ಒಪ್ಪಿ ಮುಂದುವರಿಸಿ",
    backToWelcome: "ಸ್ವಾಗತಕ್ಕೆ ಹಿಂತಿರುಗಿ",
    problems: {
      nameRequired: "ನಿങ്ങളുടെ ಹೆಸರನ್ನು ನಮೂದಿಸಿ (ಗರಿಷ್ಠ 120 ಅಕ್ಷರಗಳು).",
      agreeRequired: 'ಮುಂದುವರಿಯುವ ಮೊದಲು "ನಾನು ಈ ನಿಯಮಗಳನ್ನು ಓದಿದ್ದೇನೆ ಮತ್ತು ಒಪ್ಪುತ್ತೇನೆ" ಎಂಬುದನ್ನು ಟಿಕ್ ಮಾಡಿ.',
    },
  },
};

export const termsStepCopy = (lang: Language): TermsStepCopy => TERMS_STEP_COPY[lang] ?? TERMS_STEP_COPY.en;

/** Render plain markdown terms text cleanly into escaped HTML blocks (headings, lists, horizontal rules, paragraphs). */
export function renderTermsHtml(markdown: string): Raw {
  const blocks = markdown.trim().split(/\n{2,}/u);
  const parts: Raw[] = [];
  for (const block of blocks) {
    const trimmed = block.trim();
    if (!trimmed) continue;
    if (trimmed === "---") {
      parts.push(html`<hr>`);
      continue;
    }
    if (trimmed.startsWith("# ")) {
      parts.push(html`<h2>${trimmed.slice(2).trim()}</h2>`);
      continue;
    }
    if (trimmed.startsWith("## ")) {
      parts.push(html`<h3>${trimmed.slice(3).trim()}</h3>`);
      continue;
    }
    const lines = trimmed.split("\n");
    if (lines[0].startsWith("- ")) {
      const items: string[] = [];
      for (const line of lines) {
        if (line.startsWith("- ")) items.push(line.slice(2).trim());
        else if (items.length > 0) items[items.length - 1] += ` ${line.trim()}`;
      }
      parts.push(html`<ul>${items.map((item) => html`<li>${item}</li>`)}</ul>`);
      continue;
    }
    const paragraph = lines.map((l) => l.trim()).join(" ");
    parts.push(html`<p>${paragraph}</p>`);
  }
  return html`${parts}`;
}

/** Step 1: Welcome — what Geometer Agents does and what it never does (honest limits). */
export function welcomePage(c: Ctx, o: { next?: string; termsUpdated?: boolean } = {}): string {
  const nextQuery = o.next && o.next !== "/setup" ? `?next=${encodeURIComponent(o.next)}` : "";
  return layout(c, "Welcome · Setup", html`${wizardBar(1, c.lang)}
<h1>Welcome to Geometer Agents</h1>
<p class="big">Set up your shop's booking, order, or fee agent in five clear steps.</p>
${o.termsUpdated ? html`<div class="notice warn" role="status">The software and product terms have been updated. Please review and accept the current terms before creating or saving a shop. Emergency stops, refunds, and cancellations remain open at all times.</div>` : ""}
<h2>What Geometer Agents does</h2>
<ul class="plain">
  <li><span class="mark">✓</span><span>Answers customers on your shop's web page with UPI immediately, with WhatsApp available as an optional second step.</span></li>
  <li><span class="mark">✓</span><span>Checks every money and booking action through Guard against your prices, deposits, refund limits, and opening hours before it happens.</span></li>
  <li><span class="mark">✓</span><span>Holds anything above your limits for the shop owner's approval and keeps signed records, certificates, and monthly reports.</span></li>
</ul>
<h2>What it never does (honest limits)</h2>
<ul class="plain">
  <li class="info"><span class="mark">·</span><span>Never receives or holds money belonging to a shop or its customers — payments go straight to the shop's own UPI ID or payment provider.</span></li>
  <li class="info"><span class="mark">·</span><span>Never promises every AI reply is right — AI can misread a message, which is why Guard enforces hard limits and the owner can press Stop at any time.</span></li>
  <li class="info"><span class="mark">·</span><span>Never blocks emergency stops, refunds, cancellations, or exporting your own records.</span></li>
</ul>
<p class="mt"><a class="btn primary wide" href="/terms${nextQuery}">Continue to Terms</a></p>`);
}

export interface SoftwareTermsView {
  doc: TermsDocument;
  acceptedName: string;
  latest?: TermsAcceptanceRecord;
  updatedNotice?: boolean;
  problems?: string[];
  next?: string;
}

/** Step 2: Terms — localized Operator summary, canonical English full Version 1.0 terms, Save/Print link, Your Name input, and agree checkbox (no forced scroll-to-bottom). */
export function softwareTermsPage(c: Ctx, v: SoftwareTermsView): string {
  const acceptedCurrent = Boolean(v.latest && v.latest.terms_sha256 === v.doc.sha256);
  const next = v.next || "/setup";
  const t = termsStepCopy(c.lang);
  const summary = OPERATOR_TERMS_SUMMARY[c.lang] ?? OPERATOR_TERMS_SUMMARY.en;
  return layout(c, t.title, html`${wizardBar(2, c.lang)}
<h1>${t.heading}</h1>
<p class="note">${t.versionLabel}: <code>${v.doc.version}</code> · ${t.shaLabel}: <code>${v.doc.sha256.slice(0, 16)}…</code></p>
${v.updatedNotice ? html`<div class="notice warn" role="status">${t.updatedNotice}</div>` : ""}
${v.problems && v.problems.length > 0 ? html`<div class="errors" role="alert"><b>${t.problemsHeading}</b><ul>${v.problems.map((p) => html`<li>${p}</li>`)}</ul></div>` : ""}
${acceptedCurrent && v.latest ? html`<div class="notice" role="status">${t.acceptedPrefix(v.latest.accepted_by, when(v.latest.accepted_at, c.lang), v.latest.terms_version)} <a href="${next}">${t.continueToChoose}</a></div>` : ""}
<section class="notice terms-summary" aria-label="${summary.heading}">
  <h2>${summary.heading}</h2>
  <p class="note">${t.summaryNote}</p>
  <ul class="plain">${summary.points.map((point) => html`<li><span class="mark">·</span><span>${point}</span></li>`)}</ul>
</section>
<p><a class="btn" href="/terms/download">${t.downloadButton}</a></p>
<h2>${t.fullTextHeading}</h2>
${t.fullTextNote ? html`<p class="note">${t.fullTextNote}</p>` : ""}
<div class="terms-box" tabindex="0" role="region" lang="en" aria-label="${t.fullTextHeading}">${renderTermsHtml(v.doc.text)}</div>
<form method="post" action="/terms/accept" autocomplete="off" class="mt">${csrf(c)}
  <input type="hidden" name="next" value="${next}">
  <label class="field"><span>${t.yourName}</span><input name="acceptedBy" value="${v.acceptedName}" maxlength="120" required></label>
  <fieldset class="field"><legend>${t.agreementLegend}</legend>
    <label class="choice"><input type="checkbox" name="agree" value="yes" required><span>${t.agreeLabel}<small>${t.agreeHelp}</small></span></label>
  </fieldset>
  <button class="btn primary wide" type="submit">${t.agreeButton}</button>
</form>
<p class="mt"><a class="btn" href="/setup/welcome">${t.backToWelcome}</a></p>`);
}

// ---- 4 plain live states (Live, Waiting to switch on, Stopped, Needs attention) ----------------------------------------------------------

export type PlainLiveState = "live" | "waiting" | "stopped" | "attention";

const ATTENTION_REASONS = new Set<string>(["deploy-failed", "status-unreadable", "status-old", "refunds-need-builder"]);

/** Map internal LiveView + deploy/certificate facts onto the 4 plain-language live states. */
export function plainLiveState(live: LiveView, o: { hasCert?: boolean; deployState?: string } = {}): PlainLiveState {
  if (live.code === "stopped" || live.code === "stopping") return "stopped";
  if (live.code === "live") return o.hasCert === false ? "waiting" : "live";
  if (o.deployState === "failed" || live.why.some((w) => ATTENTION_REASONS.has(w))) return "attention";
  return "waiting";
}

export interface PlainLiveCopy {
  states: Record<PlainLiveState, string>;
  liveDetail: string;
  waitingDetail: string;
  stoppedDetail: string;
  stoppingDetail: string;
  attentionDetail: string;
  nextCheckLabel: string;
  checkStatus: string;
  checkDetails: string;
  runFirstCheck: string;
  counterQr: string;
  shopUrlLabel: string;
  verifiedLimitsLabel: string;
  verifiedLimitsValue: (proven: number, total: number) => string;
  signedSummaryLabel: string;
  signedSummaryValue: (held: number, total: number) => string;
  verificationCodeLabel: string;
}

export const PLAIN_LIVE_COPY: Record<Language, PlainLiveCopy> = {
  en: {
    states: {
      live: "Live",
      waiting: "Waiting to switch on",
      stopped: "Stopped",
      attention: "Needs attention",
    },
    liveDetail: "Your shop page and QR are active.",
    waitingDetail: "Your go-live certificate is written. The server is switching the shop on and checking Guard limits.",
    stoppedDetail: "This shop is stopped. Nothing more goes out to customers.",
    stoppingDetail: "Stop requested. Waiting for the server to confirm the shop is stopped.",
    attentionDetail: "Something needs a check before this shop can run normally.",
    nextCheckLabel: "Next check",
    checkStatus: "Check status",
    checkDetails: "Check activation details",
    runFirstCheck: "Run first customer check",
    counterQr: "Counter QR code",
    shopUrlLabel: "Shop URL",
    verifiedLimitsLabel: "Verified limits",
    verifiedLimitsValue: (proven, total) => `${proven} of ${total} limits verified on live Guard`,
    signedSummaryLabel: "Signed check summary",
    signedSummaryValue: (held, total) => `${held} of ${total} situations held`,
    verificationCodeLabel: "verification code",
  },
  hi: {
    states: {
      live: "लाइव",
      waiting: "चालू होने की प्रतीक्षा",
      stopped: "रुका हुआ",
      attention: "ध्यान देने की ज़रूरत",
    },
    liveDetail: "आपका दुकान पेज और QR सक्रिय हैं।",
    waitingDetail: "आपका गो-लाइव प्रमाणपत्र तैयार है। सर्वर दुकान चालू कर रहा है और Guard सीमाओं की जाँच कर रहा है।",
    stoppedDetail: "यह दुकान रुकी हुई है। ग्राहकों को अब कुछ नहीं भेजा जाता।",
    stoppingDetail: "रोकने का अनुरोध भेजा गया है। सर्वर की पुष्टि की प्रतीक्षा है।",
    attentionDetail: "दुकान को सामान्य रूप से चलाने से पहले कुछ जाँचने की ज़रूरत है।",
    nextCheckLabel: "अगली जाँच",
    checkStatus: "स्थिति जाँचें",
    checkDetails: "सक्रियण विवरण देखें",
    runFirstCheck: "पहली ग्राहक जाँच चलाएँ",
    counterQr: "काउंटर QR कोड",
    shopUrlLabel: "दुकान का URL",
    verifiedLimitsLabel: "सत्यापित सीमाएँ",
    verifiedLimitsValue: (proven, total) => `लाइव Guard पर ${total} में से ${proven} सीमाएँ सत्यापित`,
    signedSummaryLabel: "हस्ताक्षरित जाँच सारांश",
    signedSummaryValue: (held, total) => `${total} में से ${held} स्थितियाँ सही रहीं`,
    verificationCodeLabel: "सत्यापन कोड",
  },
  ml: {
    states: {
      live: "ലൈവ്",
      waiting: "ഓൺ ആകാൻ കാത്തിരിക്കുന്നു",
      stopped: "നിർത്തി",
      attention: "ശ്രദ്ധ വേണം",
    },
    liveDetail: "നിങ്ങളുടെ കടയുടെ പേജും QR കോഡും സജീവമാണ്.",
    waitingDetail: "ഗോ-ലൈവ് സർട്ടിഫിക്കറ്റ് തയ്യാറാണ്. സെർവർ കട ഓൺ ആക്കുകയും Guard പരിധികൾ പരിശോധിക്കുകയും ചെയ്യുന്നു.",
    stoppedDetail: "ഈ കട നിർത്തിയിരിക്കുകയാണ്. ഉപഭോക്താക്കൾക്ക് ഇനി ഒന്നും പോകില്ല.",
    stoppingDetail: "നിർത്താൻ ആവശ്യപ്പെട്ടിട്ടുണ്ട്. സെർവർ സ്ഥിരീകരിക്കാൻ കാത്തിരിക്കുന്നു.",
    attentionDetail: "ഈ കട സാധാരണ നിലയിൽ പ്രവർത്തിക്കുന്നതിന് മുമ്പ് എന്തോ പരിശോധിക്കേണ്ടതുണ്ട്.",
    nextCheckLabel: "അടുത്ത പരിശോധന",
    checkStatus: "നില പരിശോധിക്കുക",
    checkDetails: "സജീവമാക്കൽ വിവരങ്ങൾ കാണുക",
    runFirstCheck: "ആദ്യ ഉപഭോക്തൃ പരിശോധന നടത്തുക",
    counterQr: "കൗണ്ടർ QR കോഡ്",
    shopUrlLabel: "കടയുടെ URL",
    verifiedLimitsLabel: "സ്ഥിരീകരിച്ച പരിധികൾ",
    verifiedLimitsValue: (proven, total) => `ലൈവ് Guard-ൽ ${total}-ൽ ${proven} പരിധികൾ സ്ഥിരീകരിച്ചു`,
    signedSummaryLabel: "ഒപ്പിട്ട പരിശോധന സംഗ്രഹം",
    signedSummaryValue: (held, total) => `${total}-ൽ ${held} സാഹചര്യങ്ങൾ വിജയിച്ചു`,
    verificationCodeLabel: "സ്ഥിരീകരണ കോഡ്",
  },
  kn: {
    states: {
      live: "ಲೈವ್",
      waiting: "ಆನ್ ಆಗಲು ಕಾಯುತ್ತಿದೆ",
      stopped: "ನಿಲ್ಲಿಸಲಾಗಿದೆ",
      attention: "ಗಮನಿಸಬೇಕು",
    },
    liveDetail: "ನಿಮ್ಮ ಅಂಗಡಿಯ ಪುಟ ಮತ್ತು QR ಸಕ್ರಿಯವಾಗಿವೆ.",
    waitingDetail: "ನಿಮ್ಮ ಗೋ-ಲೈವ್ ಪ್ರಮಾಣಪತ್ರ ಸಿದ್ಧವಾಗಿದೆ. ಸರ್ವರ್ ಅಂಗಡಿಯನ್ನು ಆನ್ ಮಾಡಿ Guard ಮಿತಿಗಳನ್ನು ಪರಿಶೀಲಿಸುತ್ತಿದೆ.",
    stoppedDetail: "ಈ ಅಂಗಡಿಯನ್ನು ನಿಲ್ಲಿಸಲಾಗಿದೆ. ಗ್ರಾಹಕರಿಗೆ ಇನ್ನು ಏನೂ ಹೋಗುವುದಿಲ್ಲ.",
    stoppingDetail: "ನಿಲ್ಲಿಸಲು ಕೇಳಲಾಗಿದೆ. ಸರ್ವರ್ ಖಚಿತಪಡಿಸಲು ಕಾಯುತ್ತಿದೆ.",
    attentionDetail: "ಈ ಅಂಗಡಿ ಸಾಮಾನ್ಯವಾಗಿ ನಡೆಯುವ ಮೊದಲು ಏನನ್ನೋ ಪರಿಶೀಲಿಸಬೇಕಾಗಿದೆ.",
    nextCheckLabel: "ಮುಂದಿನ ಪರಿಶೀಲನೆ",
    checkStatus: "ಸ್ಥಿತಿ ಪರಿಶೀಲಿಸಿ",
    checkDetails: "ಸಕ್ರಿಯಗೊಳಿಸುವ ವಿವರಗಳನ್ನು ನೋಡಿ",
    runFirstCheck: "ಮೊದಲ ಗ್ರಾಹಕ ಪರಿಶೀಲನೆ ನಡೆಸಿ",
    counterQr: "ಕೌಂಟರ್ QR ಕೋಡ್",
    shopUrlLabel: "ಅಂಗಡಿಯ URL",
    verifiedLimitsLabel: "ದೃಢೀಕರಿಸಿದ ಮಿತಿಗಳು",
    verifiedLimitsValue: (proven, total) => `ಲೈವ್ Guard ನಲ್ಲಿ ${total} ರಲ್ಲಿ ${proven} ಮಿತಿಗಳು ದೃಢೀಕರಿಸಲ್ಪಟ್ಟಿವೆ`,
    signedSummaryLabel: "ಸಹಿ ಮಾಡಿದ ಪರಿಶೀಲನಾ ಸಾರಾಂಶ",
    signedSummaryValue: (held, total) => `${total} ರಲ್ಲಿ ${held} ಸನ್ನಿವೇಶಗಳು ಯಶಸ್ವಿಯಾದವು`,
    verificationCodeLabel: "ಪರಿಶೀಲನಾ ಕೋಡ್",
  },
};

export const plainLiveCopy = (lang: Language): PlainLiveCopy => PLAIN_LIVE_COPY[lang] ?? PLAIN_LIVE_COPY.en;

export interface ActivationView {
  state: PlainLiveState;
  /** True when stop was requested and waiting for deployer confirmation. */
  stopping?: boolean;
  shopId: string;
  shopName: string;
  shopUrl: string;
  qrUrl: string;
  firstCheckUrl: string;
  refreshUrl: string;
  limitsProven: number;
  limitsTotal: number;
  handHeld?: number;
  handTotal?: number;
  certificateUrl?: string;
  certificateCode?: string;
  nextCheck: string;
  checkedAt?: string;
}

/** Explicit live status banner showing one of the 4 plain live states with manual "Check status" (no continuous auto-refresh). */
export function activationBanner(c: Ctx, v: ActivationView): Raw {
  const l = plainLiveCopy(c.lang);
  const label = l.states[v.state];
  if (v.state === "live") {
    return html`<div class="notice activation-banner live" role="status">
  <p class="big"><span class="state live">${label}</span></p>
  <p>${l.liveDetail}</p>
  <ul class="plain">
    <li><span class="mark">✓</span><span><b>${l.shopUrlLabel}:</b> <a href="${v.shopUrl}">${v.shopUrl}</a></span></li>
    <li><span class="mark">✓</span><span><b>${l.verifiedLimitsLabel}:</b> ${l.verifiedLimitsValue(v.limitsProven, v.limitsTotal)}</span></li>
    ${v.handTotal ? html`<li><span class="mark">✓</span><span><b>${l.signedSummaryLabel}:</b> ${l.signedSummaryValue(v.handHeld ?? 0, v.handTotal)}${v.certificateCode ? html` · ${l.verificationCodeLabel} <code>${v.certificateCode}</code>` : ""}</span></li>` : ""}
  </ul>
  <p class="mt"><a class="btn primary" href="${v.firstCheckUrl}">${l.runFirstCheck}</a> <a class="btn" href="${v.qrUrl}">${l.counterQr}</a> ${v.certificateUrl ? html`<a class="btn" href="${v.certificateUrl}">${c.w.setup.checks.certificate}</a>` : ""}</p>
</div>`;
  }
  if (v.state === "stopped") {
    return html`<div class="notice activation-banner stopped" role="status">
  <p class="big"><span class="state stopped">${label}</span></p>
  <p>${v.stopping ? l.stoppingDetail : l.stoppedDetail}</p>
  <p class="mt"><a class="btn" href="${v.refreshUrl}">${l.checkStatus}</a> <a class="btn" href="${v.firstCheckUrl}">${l.checkDetails}</a></p>
</div>`;
  }
  if (v.state === "attention") {
    return html`<div class="notice warn activation-banner attention" role="status">
  <p class="big"><span class="state attention">${label}</span></p>
  <p>${l.attentionDetail}</p>
  <p><b>${l.nextCheckLabel}:</b> ${v.nextCheck}</p>
  <p class="mt"><a class="btn primary" href="${v.refreshUrl}">${l.checkStatus}</a> <a class="btn" href="${v.firstCheckUrl}">${l.checkDetails}</a> ${v.certificateUrl ? html`<a class="btn" href="${v.certificateUrl}">${c.w.setup.checks.certificate}</a>` : ""}</p>
</div>`;
  }
  return html`<div class="notice warn activation-banner waiting" role="status">
  <p class="big"><span class="state waiting">${label}</span></p>
  <p>${l.waitingDetail}</p>
  <p><b>${l.nextCheckLabel}:</b> ${v.nextCheck}</p>
  <p class="mt"><a class="btn primary" href="${v.refreshUrl}">${l.checkStatus}</a> <a class="btn" href="${v.firstCheckUrl}">${l.checkDetails}</a> ${v.certificateUrl ? html`<a class="btn" href="${v.certificateUrl}">${c.w.setup.checks.certificate}</a>` : ""}</p>
</div>`;
}

export interface FirstCheckView {
  activation: ActivationView;
  qrSvg?: string;
  runtimeStatus: "ready" | "not-ready" | "unreachable" | "not-configured";
  deployState: string;
  deployAt?: string;
  certificateDigest?: string;
  certificateSigned?: boolean;
}

/** Step 5 Finish — First Real Test Check page showing live shop URL, counter QR, verified limits count, and signed check summary (manual Check status, no auto-refresh). */
export function firstCheckPage(c: Ctx, v: FirstCheckView): string {
  const a = v.activation;
  const l = plainLiveCopy(c.lang);
  const runtimeLabel =
    v.runtimeStatus === "ready" ? "Shop runtime /readyz answered ready"
    : v.runtimeStatus === "not-ready" ? "Shop runtime is starting (/readyz not ready yet)"
    : v.runtimeStatus === "unreachable" ? "Shop runtime did not answer yet (deployer starting container)"
    : "Runtime probe not configured on this panel (checked via deployer status file)";
  return layout(
    c,
    `First customer check · ${a.shopName}`,
    html`${wizardBar(5, c.lang)}
<h1>First real test check</h1>
<p class="big">${a.shopName}</p>
${activationBanner(c, a)}
<h2>Live verification summary</h2>
<ul class="checks">
  <li class="${a.state === "live" ? "" : a.state === "attention" || a.state === "stopped" ? "bad" : "wait"}"><span class="mark">${a.state === "live" ? "✓" : a.state === "attention" || a.state === "stopped" ? "!" : "…"}</span><span><b>Deployer state</b><br>${v.deployState}${v.deployAt ? ` (${when(v.deployAt, c.lang)})` : ""}</span></li>
  <li class="${a.limitsTotal > 0 && a.limitsProven >= a.limitsTotal ? "" : "wait"}"><span class="mark">${a.limitsTotal > 0 && a.limitsProven >= a.limitsTotal ? "✓" : "…"}</span><span><b>Verified Guard limits</b><br>${a.limitsProven} of ${a.limitsTotal} limits verified on the running Guard</span></li>
  <li class="${v.runtimeStatus === "ready" || v.runtimeStatus === "not-configured" ? "" : "wait"}"><span class="mark">${v.runtimeStatus === "ready" || v.runtimeStatus === "not-configured" ? "✓" : "…"}</span><span><b>Shop runtime check</b><br>${runtimeLabel}</span></li>
  <li class="${a.handTotal && a.handHeld === a.handTotal ? "" : "wait"}"><span class="mark">${a.handTotal && a.handHeld === a.handTotal ? "✓" : "…"}</span><span><b>Signed check summary</b><br>${a.handTotal ? `${a.handHeld ?? 0} of ${a.handTotal} hand-check situations held` : "Hand check not recorded yet"}${v.certificateDigest ? html`<br><small class="note">Certificate digest: <code>${v.certificateDigest}</code>${v.certificateSigned ? " (Ed25519 signed)" : ""}</small>` : ""}</span></li>
</ul>
<h2>Shop page &amp; counter QR</h2>
<p><a class="btn primary" href="${a.shopUrl}">${a.shopUrl}</a></p>
${v.qrSvg ? html`<figure class="qr">${raw(v.qrSvg)}<figcaption class="note">Counter QR code for ${a.shopName}</figcaption></figure>` : ""}
<p class="mt"><a class="btn" href="${a.firstCheckUrl}">${l.checkStatus}</a> <a class="btn" href="/shops/${a.shopId}">Back to shop</a></p>`,
  );
}
