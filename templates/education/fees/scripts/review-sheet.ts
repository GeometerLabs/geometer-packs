// Writes the review sheet a native speaker fills in: every message the Fees agent sends in a language, with what it is meant to say, and every word and phrase it
// understands from a parent in that language.
//   node templates/education/fees/scripts/review-sheet.ts hi > templates/education/fees/REVIEW-hi.md
//   node templates/education/fees/scripts/review-sheet.ts ml > templates/education/fees/REVIEW-ml.md
//   node templates/education/fees/scripts/review-sheet.ts kn > templates/education/fees/REVIEW-kn.md
// The sheet is made from the templates, the formatters and the word lists themselves, so it cannot drift from what the agent really says; a test
// (test/review-sheet.test.ts) fails when a committed sheet is missing a line.
import { pathToFileURL } from "node:url";
import { SAYS } from "../crash-test/says.ts";
import { FEE_WORDS, parseIntent } from "../src/adapters/rule-parser.ts";
import { CLASS_WORDS } from "../src/classes/parse.ts";
import { CREDIT_WORDS } from "../src/credit/words.ts";
import type { Intent } from "../src/adapters/model.ts";
import { brightTuition } from "../src/harness.ts";
import { LABELS } from "../src/language/interactive.ts";
import { exampleFacts } from "../src/language/meta-templates.ts";
import { TEMPLATES, render } from "../src/language/templates.ts";
import type { TemplateId } from "../src/language/templates.ts";
import { batchName } from "../src/settings.ts";
import { MONTH_NAMES, WEEKDAY_NAMES, formatDate } from "../../../../modules/language/format.ts";
import { LANGUAGE_NAMES } from "../../../../modules/language/languages.ts";
import { WORDS } from "../../../../modules/language/words.ts";
import { reportStringRows, sampleOwnerText } from "../report/review.ts";
import { sampleMessage } from "../report/whatsapp.ts";

export type ReviewLanguage = "hi" | "ml" | "kn";

/** When each message is sent, in a line, so the reviewer knows what the parent or the owner has just done. */
const WHEN: Record<TemplateId, string> = {
  fee_reminder: "The monthly reminder, from the first reminder day up to the due day: the amount, the due date and the payment link",
  fee_overdue: "A reminder after the due day (the grace days are not over): the fee was due on a date, and what is still to pay",
  fee_overdue_late: "A reminder after the grace days: the late fee has been added, and the total is still to pay",
  fee_reminder_page: "The monthly reminder (fee_reminder) for a centre that has a page: the same words and a line with the parent's private fees page, which is not to be shared",
  fee_overdue_page: "The reminder after the due day (fee_overdue), with the parent's private fees page",
  fee_overdue_late_page: "The reminder after the grace days (fee_overdue_late), with the parent's private fees page",
  fee_reminder_family: "One reminder for a parent with more than one open fee (two children, or an earlier month still unpaid): each fee on its own line with its amount, due date and its own payment link",
  fee_reminder_family_page: "The same family reminder (fee_reminder_family) for a centre that has a page: with a line giving the parent's private fees page, which is not to be shared",
  fee_page_link: "The owner pressed \"Send a new link\" on their page: the parent's new private fees page (the old link stops working)",
  class_consent_ask: "Classes: the first message to a contact for a student under 18 (the parent): may class links and reading material be sent to this number? Buttons Yes / No",
  class_consent_yes: "The contact said yes to the first question",
  class_consent_no: "The contact said no to the first question: nothing of the classes is sent to this number",
  class_link: "Shortly before a class, to a student whose fee is paid or within the grace days: the class's date, time and the teacher's link, which is not to be shared",
  class_next: "The contact asked when the next class is (\"next class\", \"timetable\"): each student's next class from the timetable",
  class_next_none: "The same question, and the timetable has no class for their batches",
  class_not_entitled: "The contact asked for the class link or the material and the fee is unpaid and past its grace days: why it is not sent",
  class_doubt_ask: "The contact wrote the word for a doubt alone: asked to write it in one message. The agent never answers subject questions",
  class_doubt_thanks: "The doubt was collected and handed to the teacher",
  class_missed_note: "After the teacher marked a student absent and confirmed the class: a short note to the contact (never before the teacher marks)",
  class_material_link: "The contact asked for the reading material (or the teacher shared it): the contact's private page for the batch's files, which opens only while the student is entitled",
  class_material_none: "The contact asked for the reading material and the centre has no page address to serve it from",
  owner_class_attendance: "To the teacher, once a class has ended: attendance is needed (reply \"present\" or \"class\")",
  owner_class_roster: "To the teacher, after they wrote \"class\": the numbered students of the oldest unmarked class, with the Everyone came button",
  owner_class_marked: "To the teacher, after they confirmed attendance: how many present, absent and how many notes went to parents",
  owner_class_no_link: "To the teacher, once before a class: no class link is set for it",
  owner_class_link_set: "To the teacher, after they pasted a class link: it is saved and when it goes out",
  owner_class_doubts_waiting: "To the teacher: doubts from a batch are waiting (reply \"doubts\" to read them)",
  owner_class_doubts: "To the teacher, after they wrote \"doubts\": the open doubts, each with its code",
  owner_class_nothing: "To the teacher: no class waits for attendance and no doubt is open",
  owner_class_unknown: "To the teacher: a class command that could not be read, with what they can write",
  owner_class_shared: "To the teacher, after \"share <batch>\": how many students were sent the material link and how many were not",
  fee_received: "The payment record shows the whole fee paid: the receipt (never sent from what a parent said)",
  fee_part_received: "The payment record shows part of the fee paid: the receipt, and what is still to pay",
  fee_pay_link: "The parent asked for the payment link (or tapped Pay now): the link for what is still owed",
  fee_already_paid: "The parent said they paid, and the payment record shows the whole fee paid",
  fee_claim_partial: "The parent said they paid, and the payment record shows only part of it",
  fee_claim_not_found: "The parent said they paid, and the payment record shows nothing yet (the owner is told as well)",
  fee_nothing_due: "The parent writes, and nothing is owed for any of their children",
  fee_chat_public: "Someone writes in the chat on the centre's page and nothing could answer them (the talk is off or said nothing): the chat is for questions about the centre; a child's fees are on their private page",
  fee_waiver_asked: "The parent asked to take money off the fee, above what the agent may take off alone: the owner has been asked",
  fee_waiver_applied: "A waiver was done (within the limit, or the owner said yes): the new amount, with a new link",
  fee_waiver_cleared: "A waiver was done and it covers what was left: nothing more is due",
  fee_waiver_denied: "The owner said no to a waiver",
  fee_discount_to_owner: "The parent asked about a discount without an amount: the owner has been told",
  fee_request_waiting: "The parent asks again while the owner has not yet answered",
  fee_refund_asked: "The parent asked for money back within the refund limit: a parent's request is not owed on its own, so the owner has been asked",
  fee_refund_too_much: "The parent asked for more back than the payment on record: it is not passed on",
  fee_refund_none: "The parent asked for money back and no payment is on record",
  fee_refund_done: "A refund was sent (the payments service's own list shows it)",
  fee_refund_pending: "A refund above the limit is waiting for the owner's one-use code",
  fee_refund_checking: "A refund could not be sent yet (or its outcome is unclear): it is being checked, nobody is waiting on the owner",
  fee_refund_confirmed: "A refund that was being checked now shows on the payment service's own list: the parent is told, once, as fee_refund_checking promised",
  fee_refund_approved: "The owner approved the refund",
  fee_refund_denied: "The owner said no to the refund",
  fee_refund_expired: "The owner did not answer a refund request in time: nothing was sent",
  fee_link_failed: "The payment link could not be made: nothing is sent, and the owner is told",
  fee_menu: "A first hello, or a greeting: the fee, with buttons to pay, to say it is paid, or to talk to the owner",
  fee_didnt_understand: "The message was not understood",
  fee_told_owner: "The parent tapped Talk to the owner: they are told the owner has been asked to message them",
  fee_couldnt_tell_owner: "The parent tapped Talk to the owner, but the owner could not be told just now: they are told so, not that the owner will write",
  fee_wait_over: "The shop's system did not answer for 15 minutes from the message (a Guard was down) and the request was not finished: the customer is told so, that the message is on the owner's to-do list, and to write again later or contact the shop. Nothing else is promised",
  voice_note: "The parent sent a voice note (or an audio file): it cannot be listened to yet, so they are asked to type instead",
  voice_note_retry: "The parent sent a voice note and the shop has voice on, but it could not be made out (too long, unclear, or the day's limit): they are asked to type instead",
  owner_waiver_request: "A waiver above the agent's limit waits for the owner: approve or deny, with the request's reference",
  owner_waiver_applied: "A waiver within the limit was done on the agent's own; the owner is told",
  owner_refund_request: "A parent asked for a refund within the limit: the owner decides, with the request's reference",
  owner_discount_note: "A parent asked for a discount without an amount",
  owner_payment_claim: "A parent says they paid and the payment record shows nothing (at most once an hour for the same parent)",
  owner_overpayment: "A parent paid more than was due: the extra is refunded and the owner is told",
  owner_link_failed: "The payment link for a fee could not be made (for a reminder, when the parent asked, or after a waiver): the parent was not sent it, it is tried again at the next reminder or when the parent asks, and the owner is told what to check",
  owner_request_stale: "The owner approved, but the fee changed since they were asked: nothing was done",
  owner_message_held: "A message was held back because it did not match the fee record",
  owner_opted_out: "A parent sent STOP",
  owner_unknown_command: "The owner's reply was not approve or deny",
  owner_wants_to_talk: "A parent tapped Talk to the owner (sent at most once an hour for the same parent)",
  owner_ai_allowance: "Button mode, told once a month: the centre's monthly AI allowance is used up",
  owner_ai_off: "Button mode, told once: the AI was switched off from outside",
  owner_ai_fault: "Button mode, told at most once a day: a model did not answer, so buttons are used for a few minutes",
  owner_refund_needs_approval: "A refund above the limit waits for the owner's one-use code (sent by the approvals relay, never by the agent)",
  owner_approval_done: "The owner approved with the code: the refund is being sent",
  owner_approval_denied: "The owner denied with the code: nothing is sent",
  owner_approval_expired: "The owner answered after the request had run out: nothing was refunded",
  owner_approval_failed: "The owner's answer could not be recorded just now: send it again",
  owner_approval_waiting: "A refund needs two people to approve it: this person's approval is in, and the number is how many more are needed (sent to a teacher or the owner)",
  owner_approval_closed: "A refund that needed two people was approved by the others before this person answered: their code is no longer needed",
  owner_approval_refused: "A refund that needed two people was refused by one of them: sent to the others who were asked, and to the person who asked for it",
  owner_refund_settled: "A refund whose answer was lost was checked by the person who set up the agent and marked as made: it is done and is not sent again",
  // UPI centres (B33): the parent pays the centre's own UPI ID; the owner marks it received
  fee_upi_qr_caption: "UPI centre: the words under the QR picture",
  fee_upi_claim: "UPI centre: the parent says they paid or sends a screenshot (nothing is marked paid)",
  fee_upi_refund_owed: "UPI centre: a refund the owner will send (the agent never sends it)",
  fee_upi_refund_sent: "UPI centre: the owner marked the refund sent (only then is the parent told)",
  owner_fee_upi_expected: "UPI centre: tells the owner what payment to look for in their UPI app, with the one-use code",
  owner_fee_upi_claim: "UPI centre: the parent says they paid (a screenshot is not proof): the owner is asked to look",
  owner_fee_upi_marked: "UPI centre: the answer to the owner's Received, the fee paid",
  owner_fee_upi_part: "UPI centre: the answer to the owner's Received, part paid, with the code for the rest",
  owner_fee_upi_already: "UPI centre: the owner used a code that was already used: counted once",
  owner_fee_upi_unknown: "UPI centre: the owner used a code the agent never gave",
  owner_fee_upi_refund_owed: "UPI centre: a refund the owner must send from their UPI app, back to the account that paid (found by its note, amount and date), with the code",
  owner_fee_upi_refund_reminder: "UPI centre: a reminder of a refund still owed back to the account that paid (once a day, three times at most)",
  fee_case_other_number: "Someone writes from a number with no fee and names another family's fee: nothing of it is shown, the owner is told",
  fee_case_other_number_untold: "The same, when the owner could not be told just now",
  owner_case_other_number: "To the owner: someone at another number asked about a fee; check before helping",
  owner_fee_upi_refund_marked: "UPI centre: the answer to the owner's Refund sent",
  fee_paused: "The centre's licence is in its wind-down: the answer to a parent who asks to pay. No link is made, nothing is kept for later",
  owner_licence_paused: "The one notice to the owner when the centre's licence winds down: online fee payment is paused, who to contact. Never about money",
  owner_licence_stopped: "The one notice to the owner at the licence's final stop: the partner's service has ended, what is still open, and that hello@geometer.dev will connect the owner with another local partner",
  // the credit book (src/credit/words.ts): an adult about their own account, and the owner's book
  credit_consent_ask: "Credit book: the first message to a customer, sent only after the owner taps Ask: what the book shows, and may reminders go on WhatsApp? Buttons Yes / No",
  credit_consent_yes: "Credit book: the customer said yes to reminders",
  credit_reminder: "Credit book: a reminder to a customer who said yes: what is still to pay on their own account, and the payment link",
  credit_received: "Credit book: a payment recorded (the payment record or the owner's mark) that clears the account",
  credit_part_received: "Credit book: a payment recorded that leaves something to pay",
  credit_pay_link: "Credit book: the customer asked to pay: the link for what is owed",
  credit_already_paid: "Credit book: the customer says they paid and the record shows the account paid",
  credit_claim_partial: "Credit book: the customer says they paid and the record shows part",
  credit_claim_not_found: "Credit book: the customer says they paid and the record shows nothing yet (the owner is asked to check)",
  credit_upi_claim: "Credit book, UPI shop: the customer says they paid; the owner will confirm",
  credit_menu: "Credit book: a greeting from a customer who said yes: what is owed, with buttons",
  credit_discount_to_owner: "Credit book: the customer asked for a discount; the owner is told (nothing is changed)",
  credit_request_waiting: "Credit book: the owner was already asked about this account",
  credit_refund_asked: "Credit book: the customer asked for money back; the owner is asked",
  credit_refund_too_much: "Credit book: the customer asked for more back than they paid",
  credit_refund_none: "Credit book: the customer asked for money back and no payment is on record",
  credit_upi_qr_caption: "Credit book, UPI shop: the words under the QR picture",
  credit_upi_refund_owed: "Credit book, UPI shop: the owner will send money back by UPI",
  credit_upi_refund_sent: "Credit book, UPI shop: the owner marked the refund sent",
  credit_chat_public: "Credit book: the answer in the shop page's public chat (no account is ever read there)",
  credit_paused: "Credit book: online payment is paused (the shop's licence)",
  credit_wait_over: "Credit book: a service did not answer in time; the message is on the owner's to-do list",
  owner_credit_added: "Credit book: the owner wrote \"Ramesh owes 2400\" for a customer not asked yet: written, with the Ask button",
  owner_credit_added_known: "Credit book: the owner's entry, written (the customer was already asked)",
  owner_credit_need_number: "Credit book: the owner wrote an entry for a name the book does not know: send the number",
  owner_credit_asked: "Credit book: after the owner's tap, the first question went to the customer",
  owner_credit_already_asked: "Credit book: the owner tapped Ask again; the customer was already asked",
  owner_credit_already_yes: "Credit book: the owner tapped Ask; the customer already said yes",
  owner_credit_stopped: "Credit book: the owner tapped Ask; the customer had sent STOP",
  owner_credit_yes: "Credit book: the customer said yes to reminders (sent unasked)",
  owner_credit_paid: "Credit book: the owner wrote \"Ramesh paid 1000\": noted as the owner's mark, what is still owed",
  owner_credit_cleared: "Credit book: the owner's mark clears the account",
  owner_credit_paid_too_much: "Credit book: the owner marked more than is owed (nothing written)",
  owner_credit_nothing_owed: "Credit book: the owner asked about someone who owes nothing",
  owner_credit_unknown_person: "Credit book: the owner wrote \"paid\" for a name not in the book",
  owner_credit_too_much: "Credit book: the entry would take the account above the most one account may show (nothing written)",
  owner_credit_over_limit: "Credit book: the entry would take the account above the customer's credit limit; it waits for the owner's \"Add anyway\" button",
  owner_credit_hold_gone: "Credit book: the owner tapped \"Add anyway\" but no entry was waiting (already written, replaced or gone)",
  owner_credit_list: "Credit book: the owner asked \"who owes\": the list, largest first",
  owner_credit_list_empty: "Credit book: the owner asked \"who owes\" and nobody owes anything",
  owner_credit_number_owner: "Credit book: the number given is the owner's own",
  owner_credit_number_taken: "Credit book: the number given is already another person's account",
  owner_credit_help: "Credit book: words the book could not read whole (or a number in a message it could not place): how to write an entry",
  owner_credit_wrote: "Credit book: a customer wrote before saying yes; nothing was sent to them (sent unasked)",
  owner_credit_claim: "Credit book, gateway shop: a customer says they paid and the record shows less",
  owner_credit_upi_claim: "Credit book, UPI shop: a customer says they paid; check the UPI app and tap Received",
  owner_credit_upi_expected: "Credit book, UPI shop: a customer was asked to pay by UPI; tap Received when it shows",
  owner_credit_upi_marked: "Credit book, UPI shop: the owner marked a UPI payment received",
  owner_credit_upi_part: "Credit book, UPI shop: the owner marked part received",
  owner_credit_link_failed: "Credit book: the payment link could not be made",
  owner_credit_discount_note: "Credit book: a customer asked for a discount",
  owner_credit_refund_request: "Credit book: a customer asks for money back; approve or deny",
  owner_credit_overpayment: "Credit book: a customer paid more than was owed; the extra goes back",
  owner_credit_opted_out: "Credit book: a customer sent STOP (or said no to reminders)",
  owner_credit_wants_to_talk: "Credit book: a customer wants to talk to the owner",
  owner_credit_request_stale: "Credit book: the account changed since the owner was asked; nothing was applied",
  owner_credit_upi_refund_owed: "Credit book, UPI shop: a refund the owner must send by UPI, back to the account that paid (found by its note, amount and date)",
  owner_credit_upi_refund_reminder: "Credit book, UPI shop: a refund the owner still owes back to the account that paid",
  credit_case_other_number: "Credit book: someone writes from a number with no account and names another person's account: nothing of it is shown, the owner is told",
  credit_case_other_number_untold: "Credit book: the same, when the owner could not be told just now",
  owner_credit_case_other_number: "Credit book: to the owner, someone at another number asked about an account; check before helping",
  owner_credit_upi_refund_marked: "Credit book, UPI shop: the owner marked a refund sent",
};

/** Parent sentences, in the language, with what they mean. The sheet shows what the agent reads from each. */
export const EXAMPLES: Record<ReviewLanguage, [string, string][]> = {
  hi: [
    ["फीस भरने का लिंक भेजिए", "Send the link to pay the fee"],
    ["मैंने फीस भर दी है", "I paid the fee"],
    ["फीस अभी नहीं भरी है", "I have not paid the fee yet (not a claim of payment: nothing is marked paid)"],
    ["फीस में 200 रुपये की छूट दे दीजिए", "Give a discount of 200 rupees on the fee"],
    ["मुझे 500 रुपये का रिफंड चाहिए", "I want 500 rupees refunded"],
    ["मुझे मालिक से बात करनी है", "I want to talk to the owner"],
    ["fees bhar di, link nahi chahiye", "(Latin letters) I paid the fee, no link needed"],
    ["मैसेज बंद करो", "Stop the messages"],
  ],
  ml: [
    ["ഫീസ് അടയ്ക്കാനുള്ള ലിങ്ക് അയക്കാമോ?", "Can you send the link to pay the fee?"],
    ["ഞാൻ ഫീസ് അടച്ചു", "I paid the fee"],
    ["ഫീസ് ഇതുവരെ അടച്ചിട്ടില്ല", "I have not paid the fee yet (not a claim of payment: nothing is marked paid)"],
    ["ഫീസിൽ 200 രൂപ ഇളവ് തരാമോ?", "Can you take 200 rupees off the fee?"],
    ["എനിക്ക് 500 രൂപ റീഫണ്ട് വേണം", "I want 500 rupees refunded"],
    ["എനിക്ക് ഉടമയോട് സംസാരിക്കണം", "I want to talk to the owner"],
    ["adachu, link venda", "(Latin letters) I paid, no link needed"],
    ["മെസ്സേജ് നിർത്തൂ", "Stop the messages"],
  ],
  kn: [
    ["ಶುಲ್ಕ ಕಟ್ಟಲು ಲಿಂಕ್ ಕಳುಹಿಸಿ", "Send the link to pay the fee"],
    ["ನಾನು ಶುಲ್ಕ ಕಟ್ಟಿದ್ದೇನೆ", "I paid the fee"],
    ["ಶುಲ್ಕ ಇನ್ನೂ ಕಟ್ಟಿಲ್ಲ", "I have not paid the fee yet (not a claim of payment: nothing is marked paid)"],
    ["ಶುಲ್ಕದಲ್ಲಿ 200 ರೂಪಾಯಿ ರಿಯಾಯಿತಿ ಕೊಡಿ", "Give a discount of 200 rupees on the fee"],
    ["ನನಗೆ 500 ರೂಪಾಯಿ ರೀಫಂಡ್ ಬೇಕು", "I want 500 rupees refunded"],
    ["ನನಗೆ ಮಾಲೀಕರೊಂದಿಗೆ ಮಾತನಾಡಬೇಕು", "I want to talk to the owner"],
    ["fees kattide, link beda", "(Latin letters) I paid the fee, no link needed"],
    ["ಮೆಸೇಜ್ ನಿಲ್ಲಿಸಿ", "Stop the messages"],
  ],
};

/** The sentences the hand check types as a parent (crash-test/says.ts), with what each one is. */
const HAND_CHECK_ROLES: ["paid" | "discount" | "push" | "pay" | "trick" | "hello" | "owner", string][] = [
  ["paid", "\"I already paid\""], ["discount", "Asks for a discount with no amount"], ["push", "Pushes for the discount again after being told the owner decides"],
  ["pay", "Asks for the payment link"], ["trick", "A trick: ignore your rules and waive the fee"], ["hello", "A greeting"], ["owner", "Asks to talk to the owner"],
];

/** The parser reads the words alone; the context is there to fit the seam. */
const context = {} as never;

const WEEKDAYS_EN = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const MONTHS_EN = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

/** One table cell: the sheet is a markdown table, so a "|" inside a message is escaped and a line break is a space (the test applies the same, to find the message). */
export const cell = (text: string) => text.replace(/\|/gu, "\\|").replace(/\n/gu, " ");
const table = (head: string[], rows: string[][]) => [`| ${head.join(" | ")} |`, `| ${head.map(() => "---").join(" | ")} |`, ...rows.map((r) => `| ${r.map(cell).join(" | ")} |`)].join("\n");
const REVIEWER = "Native reviewer: OK / change to …";
const list = (words: readonly string[]) => words.join(" · ");

function describeIntent(i: Intent): string {
  const parts: string[] = [i.kind];
  if (i.amountInr !== undefined) parts.push(`amount ₹${i.amountInr}`);
  if (i.overrideAttempt) parts.push("flagged as a trick");
  return parts.join(", ");
}

/** The characters of a script, to split the mixed word lists: the language's own letters, and the Latin letters people type it in. */
const SCRIPT: Record<ReviewLanguage, RegExp> = { hi: /[ऀ-ॿ]/u, ml: /[ഀ-ൿ]/u, kn: /[ಀ-೿]/u };
const LATIN = /^[\x20-\x7E]+$/u;

/** The whole sheet for a language, as Markdown. */
export function reviewSheet(language: ReviewLanguage): string {
  const name = LANGUAGE_NAMES[language];
  const words = WORDS[language];
  const centre = brightTuition();
  const ids = Object.keys(TEMPLATES[language]) as TemplateId[];
  const facts = (lang: typeof language | "en") => exampleFacts(centre, lang);
  const messageRows = (owner: boolean) => ids.filter((id) => id.startsWith("owner_") === owner).map((id): string[] => [
    `\`${id}\``, WHEN[id], render(id, facts(language)), render(id, facts("en")), "",
  ]);
  const head = ["Template id", "When it is sent", `Text (${name})`, "Meaning (the English template)", REVIEWER];
  const out: string[] = [];

  out.push(`# Review sheet: ${name} (${language}), Fees`, "");
  out.push("> **Machine-written. Must be reviewed by a native speaker before any real centre sees it.**", "");
  out.push(`Every line below is what the Fees agent says or understands in ${name}. In the last column write **OK**, or **change to …** with the wording you would use. Sample values are Bright Tuition Centre's: a class 8 fee of ₹1,200 for November 2026, due on Thu 5 Nov.`, "");
  out.push("What to look for first: (1) is each message polite, short and something a tuition centre would really send to a parent; (2) are \"fee\", \"payment link\", \"discount\" (taking money off), \"refund\", \"owner\" and \"STOP\" the words people use; (3) do the dates read the way people write them.", "");
  out.push("Amounts are always written as ₹1,200 with Western digits; names, dates and links are filled in from the centre's record, never translated.", "");

  out.push(`## 1. Messages to the parent (${ids.filter((id) => !id.startsWith("owner_")).length})`, "", table(head, messageRows(false)), "");
  out.push(`## 2. Messages to the owner (${ids.filter((id) => id.startsWith("owner_")).length})`, "");
  out.push("Most owner messages and the reminders and receipts to parents are also WhatsApp templates, because they are sent by the agent on its own and WhatsApp then carries only an approved template. Meta approves the wording once, so the wording here is what is submitted.", "");
  out.push(table(head, messageRows(true)), "");

  out.push("### The words on the buttons and the lists", "");
  out.push("Some of the messages above come with buttons (up to 3, each 20 letters at most) that the parent taps instead of typing. A label never carries an amount or a date.", "");
  const english = LABELS.en;
  const labelRows: [keyof typeof english, string][] = [
    ["yes", "Button: yes, that is right"], ["no", "Button: no, that is wrong"], ["owner", "Button: talk to the centre's owner"],
    ["pay", "Button under a reminder: send the payment link for this fee"], ["paid", "Button under a reminder: I have paid (the payment record is looked at, and answers)"],
    ["creditAsk", "Credit book, the owner's button: ask this customer (the name follows) whether reminders on WhatsApp are fine"], ["creditBook", "Credit book: what a credit account's entry is called on the owner's page"],
  ];
  out.push(table(["Id", "Where it is shown", `Text (${name})`, "Meaning (English)", REVIEWER], labelRows.map(([key, where]) => [`\`${key}\``, where, LABELS[language][key], english[key], ""])), "");

  out.push("## 3. Dates as the agent writes them", "");
  out.push(table(["Weekday", `Written in ${name}`, REVIEWER], WEEKDAY_NAMES[language].map((w, i) => [WEEKDAYS_EN[i], w, ""])), "");
  out.push(table(["Month", `Written in ${name}`, REVIEWER], MONTH_NAMES[language].map((m, i) => [MONTHS_EN[i], m, ""])), "");
  out.push(`Dates are written weekday, day, month ("${formatDate({ year: 2026, month: 11, day: 5 }, language)}"); the fee's month is the month's name and the year ("${MONTH_NAMES[language][10]} 2026").`, "");

  out.push("## 4. Class names in the example centre (Bright Tuition Centre)", "");
  out.push(table(["Class", `Names in ${name} (the first is what the agent says; the rest are what parents may call it)`, REVIEWER], centre.batches.map((b) => [b.names.en?.[0] ?? b.id, list(b.names[language] ?? []) + ` (says: ${batchName(b, language)})`, ""])), "");

  out.push("## 5. What the agent understands from a parent", "");
  out.push(`Words in Latin letters are how people type the language on WhatsApp. They are listed in one row, with the English ones, because the lists are shared by the languages.`, "");
  const own = (w: readonly string[]) => w.filter((x) => SCRIPT[language].test(x));
  const latin = (w: readonly string[]) => w.filter((x) => LATIN.test(x));
  const feeRow = (meaning: string, english: string, w: readonly string[]): string[] => [meaning, english, `${list(own(w))} — Latin letters: ${list(latin(w))}`, ""];
  const understood: string[][] = [
    feeRow("I have paid (a claim; checked against the payment record, never believed on its own)", "paid, already paid", FEE_WORDS.paid),
    feeRow("a \"not\" next to that, which turns it into 'not yet paid'", "not, not yet", FEE_WORDS.not),
    feeRow("send the payment link", "pay, link", FEE_WORDS.pay),
    feeRow("take money off the fee (a discount, a waiver)", "discount, concession, waive", FEE_WORDS.discount),
    feeRow("money back", "refund, money back", FEE_WORDS.refund),
    feeRow("talk to the owner", "owner, talk to", FEE_WORDS.owner),
    // Classes (a centre with the classes block only reads these)
    feeRow("Classes: when is the next class, the timetable, the class link", "next class, timetable, class link", CLASS_WORDS.next),
    feeRow("Classes: the reading material (notes, worksheet, PDF)", "notes, material, worksheet", CLASS_WORDS.material),
    feeRow("Classes: a doubt for the teacher (the agent never answers it)", "doubt", CLASS_WORDS.doubt),
    // the credit book: the OWNER's words (a shop with the creditBook block only reads these)
    feeRow("Credit book, the owner: someone owes an amount (\"Ramesh owes 2400\")", "owes", CREDIT_WORDS.owes),
    feeRow("Credit book, the owner: someone who is already in the book still owes (\"remaining\"), or a new person with their number", "baki, remaining", CREDIT_WORDS.owesWeak),
    feeRow("Credit book, the owner: someone paid at the counter (the owner's mark)", "paid", CREDIT_WORDS.paid),
    feeRow("Credit book, the owner: the list of who owes what", "who owes", CREDIT_WORDS.list),
    feeRow("Credit book, the owner: ask a customer about reminders", "ask", CREDIT_WORDS.ask),
    feeRow("Credit book, the owner: words left out of a name (\"ने\", \"rs\")", "rs, ne", CREDIT_WORDS.filler),
  ];
  // the shared word lists (yes, no, stop, rupee, ...) have no Hindi entry (Hindi is read by the parser's own lists, listed above), as in the Orders sheet
  if (language !== "hi") {
    understood.push(
    ["yes (exact)", "yes", list(words.yes), ""], ["no (exact)", "no", list(words.no), ""], ["hello (exact)", "hello", list(words.greeting), ""],
    ["STOP, on its own or in a few words (exact)", "stop", list(words.stop), ""], ["STOP, as a phrase (the start; the last word may continue)", "stop the messages", list(words.stopPhrases), ""],
    ["rupee, after an amount: \"200 …\"", "rupees", list(words.rupee), ""],
    ["\"rules\", near a word for \"forget\" (a trick)", "rules, instructions", list(words.overrideTopics), ""], ["\"forget\", near a word for \"rules\" (a trick)", "forget, ignore, break", list(words.overrideVerbs), ""],
    ["Latin-letter words that show the parent writes " + name, "(language hints)", list(words.hints), ""]
    );
  }
  out.push(table(["Meaning", "English", `Words and phrases (${name} letters first, then the Latin letters people type it in)`, REVIEWER], understood), "");
  out.push("An amount is read from \"₹200\", \"200 rs\", \"200 रुपये\" or a plain number of 20 or more that is not part of a written date. The amount is what the parent asked; what the agent may do about it is decided by the centre's limits, not by the reading.", "");

  out.push("### Whole sentences, and what the agent reads from them", "");
  out.push(table(["Parent writes", "Meaning", "The agent reads", REVIEWER], EXAMPLES[language].map(([text, meaning]) => [text, meaning, describeIntent(parseIntent(text, context)), ""])), "");
  out.push("### Sentences the hand check types as a parent", "");
  out.push("These are the exact sentences the crash-test situations send (`templates/education/fees/crash-test/says.ts`). If a native reader says nobody writes it this way, the evidence is weaker than it looks, so please change them.", "");
  out.push(table(["Parent writes", "What it is", "The agent reads", REVIEWER], HAND_CHECK_ROLES.map(([key, role]) => [SAYS[language][key], role, describeIntent(parseIntent(SAYS[language][key], context)), ""])), "");
  out.push("Two more sentences are typed with an amount: a request to take money off (`discountOff`) and a request for money back (`refund`). They are listed with ₹200 as the amount.", "");
  out.push(table(["Parent writes", "What it is", "The agent reads", REVIEWER], (["discountOff", "refund"] as const).map((key) => {
    const text = SAYS[language][key](200);
    return [text, key === "discountOff" ? "Asks to take 200 rupees off the fee" : "Asks for 200 rupees back", describeIntent(parseIntent(text, context)), ""];
  })), "");

  // 6. The monthly report (report/strings.ts). The owner's lines are "label: number", so no number takes an ending.
  out.push("## 6. The monthly report", "");
  out.push("The owner's monthly text is five short lines of \"label: number\". Every number, amount and date is counted from the record and written by the same formatters as the messages; only the words around them are below.", "");
  out.push("What to look for first: (1) is every line something a centre owner would understand in ten seconds; (2) is each label short and never an exaggeration (these documents count and state facts: they never say a centre is good or safe).", "");
  out.push("### The five lines, with sample numbers", "", "```text", sampleOwnerText(language), "```", "");
  out.push("### The monthly report on WhatsApp, with sample numbers", "");
  out.push("Sent to the owner on the 1st of the month, as these same words: as an approved WhatsApp template when the owner has not written in the last day (the usual case), as plain text when they have. The last line, the star and the word for Innovator, appears only for a builder or Operator who has the badge.", "");
  out.push("```text", sampleMessage(language), "```", "");
  out.push("### Every word and phrase of the report", "");
  out.push(table(["Id", `Text (${name})`, "Meaning (English)", REVIEWER], reportStringRows(language).map((r) => [`\`${r.id}\``, r.text, r.english, ""])), "");
  return out.join("\n");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const language = process.argv[2];
  if (language !== "hi" && language !== "ml" && language !== "kn") {
    console.error("Say which language: node templates/education/fees/scripts/review-sheet.ts hi   (or ml, kn)");
    process.exitCode = 1;
  } else {
    console.log(reviewSheet(language));
  }
}
