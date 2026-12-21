// The Fees template's own pages, apart from views.ts so that file stays Bookings' and the two do not grow into each other: the form for the centre and its batches and
// students, the form for the rules of the month, the centre's settings in plain words on the shop page, the month's counts, and the messages a centre can use. The shell,
// the steps bar and the shared steps (languages, accounts, checks) are views.ts's; it hands over the two small helpers it shares.
import { formatInr } from "../../modules/language/format.ts";
import { STRINGS } from "../../templates/education/fees/report/strings.ts";
import { batchName } from "../../templates/education/fees/src/settings.ts";
import type { Settings } from "../../templates/education/fees/src/settings.ts";
import type { FeesReport } from "../../templates/education/fees/report/data.ts";
import type { FeesForm } from "./fees.ts";
import { INVOICE_SCHEDULE_PRESETS, MAX_BATCHES } from "./fees.ts";
import { html, raw } from "./html.ts";
import type { Raw } from "./html.ts";
import { languageOptions } from "../../templates/commerce/bookings/demo/personalise.ts";
import type { Ctx, TemplateActivity, TemplateMessages, TemplateSummary } from "./views.ts";
import { formatRupees } from "./cost.ts";
import { ownerNumberDisplay } from "./setup.ts";
import type { Draft } from "./setup.ts";
import { classesWords } from "./words-classes.ts";
import { creditWords } from "./words-credit.ts";
import { invoicesWords } from "./words-invoices.ts";

/** The helpers views.ts shares with the Fees pages. */
export interface Helpers {
  csrf: Raw;
  text(label: string, name: string, value: string, o?: { type?: string; help?: string; mode?: string; autocomplete?: string; max?: number }): Raw;
}

const feesOf = (d: Draft): FeesForm => (d as unknown as { fees: FeesForm }).fees;

/** Step 1: the centre, its batches and fees, and its students. */
export function feesBusinessBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, h: Helpers): Raw {
  if (feesOf(d).invoices) return invoicesBusinessBody(c, d, action, back, next, h);
  if (feesOf(d).credit) return creditBusinessBody(c, d, action, back, next, h);
  const b = c.w.setup.fees.business;
  const k = classesWords(c.w);
  const f = feesOf(d);
  const filledBatches = f.batches.reduce((last, r, i) => (r.name !== "" || r.fee !== "" ? i + 1 : last), 0);
  const primaryBatches = Math.min(MAX_BATCHES, Math.max(6, filledBatches + 1));
  const extraBatches = f.batches.slice(primaryBatches, MAX_BATCHES);
  return html`<details class="mt"><summary>Quick Import: paste student &amp; batch CSV (review before saving)</summary>
  <form method="post" action="/setup/${d.id}/import" autocomplete="off">${h.csrf}
    <label class="field"><span>Paste CSV (Name, Parent Phone, Batch, optional Monthly Fee)</span><textarea name="importText" rows="5" spellcheck="false" placeholder="Aarav Sharma, 98111 11111, Class 8, 1200&#10;Meera Nair, 98222 22222, Class 10, 1800"></textarea></label>
    <button class="btn" type="submit">Prefill batches &amp; students for review</button>
  </form></details>
<form method="post" action="${action}">${h.csrf}
  ${h.text(b.name, "name", d.form.name, { max: 80 })}
  ${h.text(b.address, "address", f.address, { max: 120 })}
  <h2>${b.batches}</h2><p class="note">${b.batchesHint}</p>
  ${f.batches.slice(0, primaryBatches).map((r, i) => html`<div class="svc"><div class="row">${h.text(b.batchName, `batch_name_${i}`, r.name, { max: 60 })}${h.text(b.batchFee, `batch_fee_${i}`, r.fee, { mode: "numeric", max: 9 })}</div></div>`)}
  ${extraBatches.length > 0 ? html`<details><summary>More batches (${primaryBatches + 1}–${MAX_BATCHES})</summary>${extraBatches.map((r, j) => html`<div class="svc"><div class="row">${h.text(b.batchName, `batch_name_${primaryBatches + j}`, r.name, { max: 60 })}${h.text(b.batchFee, `batch_fee_${primaryBatches + j}`, r.fee, { mode: "numeric", max: 9 })}</div></div>`)}</details>` : ""}
  <label class="field"><span>${b.students}</span><textarea name="students" rows="8" autocomplete="off" spellcheck="false">${f.students}</textarea><p class="help">${b.studentsHelp}</p></label>
  <h2>${k.heading}</h2><p class="note">${k.linkNote}</p>
  <label class="field"><span>${k.label}</span><textarea name="timetable" rows="5" autocomplete="off" spellcheck="false">${f.timetable ?? ""}</textarea><p class="help">${k.help}</p></label>
  <div class="field"><div class="days"><label><input type="checkbox" name="oldDuesStopLink" ${f.oldDuesStopLink ? raw("checked") : ""}> ${k.oldDues}</label></div><p class="help">${k.oldDuesHelp}</p></div>
  ${back}${next}</form>`;
}

/** Step 2: the rules of the month, and what they mean in plain words. */
export function feesRulesBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, lines: string[], h: Helpers): Raw {
  if (feesOf(d).invoices) return invoicesRulesBody(c, d, action, back, next, lines, h);
  if (feesOf(d).credit) return creditRulesBody(c, d, action, back, next, lines, h);
  const r = c.w.setup.fees.rules;
  const f = feesOf(d);
  return html`<form method="post" action="${action}">${h.csrf}
  ${h.text(r.dueDay, "dueDay", f.dueDay, { mode: "numeric", max: 3 })}
  ${h.text(r.graceDays, "graceDays", f.graceDays, { mode: "numeric", max: 3 })}
  ${h.text(r.lateFee, "lateFee", f.lateFee, { mode: "numeric", max: 9 })}
  ${h.text(r.reminderDays, "reminderDays", f.reminderDays, { max: 60, help: r.reminderDaysHelp })}
  <div class="row">${h.text(r.reminderHour, "reminderHour", f.reminderHour, { mode: "numeric", max: 3 })}${h.text(r.reminderMost, "reminderMost", f.reminderMost, { mode: "numeric", max: 3 })}</div>
  <div class="field"><div class="days"><label><input type="checkbox" name="partAllowed" ${f.partAllowed ? raw("checked") : ""}> ${r.partAllowed}</label></div></div>
  ${h.text(r.partMin, "partMin", f.partMin, { mode: "numeric", max: 9 })}
  ${h.text(r.waiver, "waiver", f.waiver, { mode: "numeric", max: 9, help: r.waiverHelp })}
  ${h.text(r.refund, "refund", f.refund, { mode: "numeric", max: 9, help: r.refundHelp })}
  ${lines.length > 0 ? html`<h2>${c.w.setup.depositStep.whatThisMeans}</h2><ul class="plain">${lines.map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>` : ""}
  ${back}${next}</form>`;
}

/** The credit book's step 1 (the variant "creditBook"): the shop and who owes what today, one person a line. Nothing is sent to anyone by this form. */
function creditBusinessBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, h: Helpers): Raw {
  const b = creditWords(c.w).business;
  const f = feesOf(d);
  return html`<form method="post" action="${action}">${h.csrf}
  ${h.text(b.name, "name", d.form.name, { max: 80 })}
  ${h.text(b.address, "address", f.address, { max: 120 })}
  <label class="field"><span>${b.people}</span><textarea name="people" rows="8" autocomplete="off" spellcheck="false">${f.credit!.people}</textarea><p class="help">${b.peopleHelp}</p></label>
  <p class="note">${b.numbersNote}</p>
  ${back}${next}</form>`;
}

/** The credit book's step 2: how often reminders may go, the most one account may show, part payments and the refund limit, and what they mean in plain words. */
function creditRulesBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, lines: string[], h: Helpers): Raw {
  const r = creditWords(c.w).rules;
  const f = feesOf(d);
  return html`<form method="post" action="${action}">${h.csrf}
  ${h.text(r.every, "every", f.credit!.every, { mode: "numeric", max: 3, help: r.everyHelp })}
  <div class="row">${h.text(r.hour, "reminderHour", f.reminderHour, { mode: "numeric", max: 3 })}${h.text(r.most, "reminderMost", f.reminderMost, { mode: "numeric", max: 3 })}</div>
  ${h.text(r.maxPerPerson, "most", f.credit!.most, { mode: "numeric", max: 9, help: r.maxPerPersonHelp })}
  ${h.text(r.limit, "limit", f.credit!.limit ?? "", { mode: "numeric", max: 9, help: r.limitHelp })}
  <div class="field"><div class="days"><label><input type="checkbox" name="partAllowed" ${f.partAllowed ? raw("checked") : ""}> ${r.partAllowed}</label></div></div>
  ${h.text(r.partMin, "partMin", f.partMin, { mode: "numeric", max: 9 })}
  ${h.text(r.refund, "refund", f.refund, { mode: "numeric", max: 9, help: r.refundHelp })}
  <p class="note">${r.firstNote}</p>
  ${lines.length > 0 ? html`<h2>${c.w.setup.depositStep.whatThisMeans}</h2><ul class="plain">${lines.map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>` : ""}
  ${back}${next}</form>`;
}

/** Invoice follow-up step 1 (variant "invoices"): company name, optional GSTIN, address, and optional seed open bills. */
function invoicesBusinessBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, h: Helpers): Raw {
  const b = invoicesWords(c.w).business;
  const f = feesOf(d);
  const inv = f.invoices!;
  return html`<form method="post" action="${action}">${h.csrf}
  ${h.text(b.name, "name", d.form.name, { max: 80 })}
  ${h.text(b.companyName, "companyName", inv.companyName, { max: 80, help: b.companyNameHelp })}
  ${h.text(b.gstin, "gstin", inv.gstin, { max: 30, help: b.gstinHelp })}
  ${h.text(b.address, "address", f.address, { max: 120 })}
  <label class="field"><span>${b.seed}</span><textarea name="seed" rows="8" autocomplete="off" spellcheck="false" placeholder="Rajesh Hardware, 9845011111, INV-101, 18500, 2026-12-15">${inv.seed}</textarea><p class="help">${b.seedHelp}</p></label>
  <p class="note">${b.numbersNote}</p>
  ${back}${next}</form>`;
}

/** Invoice follow-up step 2: due days, schedule, hour, max reminders, max invoice amount, delivery mode, batch approval, part payments and refund limit. */
function invoicesRulesBody(c: Ctx, d: Draft, action: string, back: Raw | string, next: Raw, lines: string[], h: Helpers): Raw {
  const r = invoicesWords(c.w).rules;
  const f = feesOf(d);
  const inv = f.invoices!;
  const parsedDays = inv.scheduleDays.split(",").map((x) => x.trim()).filter((x) => /^-?\d{1,3}$/u.test(x)).map(Number);
  const selectedDays = new Set(parsedDays);
  const presetSet = new Set<number>(INVOICE_SCHEDULE_PRESETS);
  const extraDays = parsedDays.filter((day) => !presetSet.has(day));
  const scheduleBoxes: ReadonlyArray<readonly [number, string]> = [
    [-3, r.scheduleOptions.before3],
    [0, r.scheduleOptions.onDue],
    [5, r.scheduleOptions.after5],
    [10, r.scheduleOptions.after10],
  ];
  return html`<form method="post" action="${action}">${h.csrf}
  ${h.text(r.dueDays, "dueDays", inv.dueDays, { mode: "numeric", max: 4 })}
  <div class="field"><span>${r.scheduleDays}</span><input type="hidden" name="inv_sched_ui" value="1">${extraDays.length > 0 ? html`<input type="hidden" name="inv_sched_extra" value="${extraDays.join(", ")}">` : ""}<div class="days">${scheduleBoxes.map(([day, label]) => html`<label><input type="checkbox" name="inv_sched_${day}" ${selectedDays.has(day) ? raw("checked") : ""}> ${label}</label>`)}</div><p class="help">${r.scheduleDaysHelp}</p></div>
  <div class="row">${h.text(r.hour, "reminderHour", f.reminderHour, { mode: "numeric", max: 3 })}${h.text(r.maxReminders, "maxReminders", inv.maxReminders, { mode: "numeric", max: 3 })}</div>
  ${h.text(r.maxInvoice, "maxInvoice", inv.maxInvoice, { mode: "numeric", max: 12, help: r.maxInvoiceHelp })}
  <label class="field"><span>${r.deliveryMode}</span><select name="deliveryMode">
    <option value="manual" ${inv.deliveryMode === "manual" ? raw("selected") : ""}>${r.deliveryManual}</option>
    <option value="whatsapp" ${inv.deliveryMode === "whatsapp" ? raw("selected") : ""}>${r.deliveryWhatsapp}</option>
    <option value="" ${inv.deliveryMode === "" ? raw("selected") : ""}>${r.deliveryAuto}</option>
  </select><p class="help">${r.deliveryHelp}</p></label>
  <div class="field"><div class="days"><label><input type="checkbox" name="requireBatchApproval" ${inv.requireBatchApproval ? raw("checked") : ""}> ${r.requireBatchApproval}</label></div><p class="help">${r.requireBatchApprovalHelp}</p></div>
  <div class="field"><div class="days"><label><input type="checkbox" name="allowBillAttachment" ${inv.allowBillAttachment ? raw("checked") : ""}> ${r.allowBillAttachment}</label></div></div>
  <div class="field"><div class="days"><label><input type="checkbox" name="partAllowed" ${f.partAllowed ? raw("checked") : ""}> ${r.partAllowed}</label></div></div>
  ${h.text(r.partMin, "partMin", f.partMin, { mode: "numeric", max: 9 })}
  ${h.text(r.refund, "refund", f.refund, { mode: "numeric", max: 9, help: r.refundHelp })}
  <p class="note">${r.firstNote}</p>
  ${lines.length > 0 ? html`<h2>${c.w.setup.depositStep.whatThisMeans}</h2><ul class="plain">${lines.map((t) => html`<li><span class="mark">✓</span><span>${t}</span></li>`)}</ul>` : ""}
  ${back}${next}</form>`;
}

/** The centre on the shop page: each batch with its fee and its students, the languages and the owner. The rules are the certificate's own lines (fees.ts, feesLimitLines). */
export function summaryFees(c: Ctx, s: Settings): TemplateSummary {
  const w = c.w.feesShop;
  const language = s.languages.includes(c.lang) ? c.lang : s.languages[0];
  return {
    heading: c.w.shop.summaryFees, rulesHeading: c.w.shop.summaryRules,
    // a credit book or invoices desk: its one line (how many people/bills at setup, what they owed)
    lines: s.invoices
      ? [invoicesWords(c.w).summary(s.invoices.seed.length, formatInr(s.invoices.seed.reduce((n, x) => n + x.amountInr, 0)))]
      : s.creditBook
        ? [creditWords(c.w).summary(s.creditBook.people.length, formatInr(s.creditBook.people.reduce((n, p) => n + p.amountInr, 0)))]
        : s.batches.map((b) => `${batchName(b, language)} · ${formatInr(b.monthlyFeeInr)} · ${w.studentsIn(s.students.filter((x) => x.batchId === b.id).length)}`),
    languages: s.languages.map((l) => languageOptions().find((o) => o.code === l)?.label.split(" · ")[0] ?? l).join(", "),
    owner: ownerNumberDisplay(s.owner.whatsapp),
  };
}

/** This month in counts, as the shop page shows them. */
export function activityFees(c: Ctx, r: FeesReport): TemplateActivity {
  const a = c.w.feesShop.activity;
  return {
    lines: [
      `${a.opened}: ${r.fees.opened} · ${a.paidInFull}: ${r.fees.paidInFull} · ${a.partlyPaid}: ${r.fees.partlyPaid} · ${a.stillOpen}: ${r.fees.stillOpen}`,
      `${a.collected}: ${formatRupees(r.money.collected.paise)} · ${a.stillToCollect}: ${formatRupees(r.fees.stillToCollect.paise)}`,
      // present only when old dues were paid this month (the report keeps them apart from this month's own fees); the label is the report's own word
      ...(r.money.oldDues ? [`${STRINGS[c.lang].label.oldDuesCollected}: ${formatRupees(r.money.oldDues.paise)}`] : []),
      `${a.reminders}: ${r.reminders.sent} · ${c.w.shop.saidNo}: ${r.stopped.total}`,
    ],
    owner: r.owner,
  };
}

/**
 * The most messages a centre's own rules allow in a month, from its settings: each student's fee can be reminded up to the most reminders, and a receipt follows a payment.
 * It is a ceiling from the rules, not a forecast, and replies to parents' own messages come on top. `included` is the plan's allowance from the proposed price list, if it has one.
 */
export function messageCeiling(c: Ctx, s: Settings, included: number | null): TemplateMessages {
  const w = c.w.feesShop.messages;
  const students = s.invoices ? s.invoices.seed.length : s.creditBook ? s.creditBook.people.length : s.students.length;
  const mostReminders = s.invoices ? s.invoices.maxRemindersPerInvoice : s.reminders.maxPerMonth;
  return { heading: w.heading, lines: [w.ceiling(students, mostReminders, students * (mostReminders + 1)), ...(included !== null ? [w.included(included)] : [])], note: w.note };
}
