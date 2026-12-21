// The owner's private approvals page: what waits for the owner's answer, each with its buttons, and the coming bookings. Rendered by the public front (front.ts) from
// the runtime's owner read (the agent's own asks and the UPI marks, templates' channel.ts ownerView) and, for a shop whose Guard holds refunds, the approvals relay's
// asks (modules/approvals/relay.ts ownerAsks). For a shop on WhatsApp it is one more way to answer, never a replacement: the same answer on WhatsApp still works, and
// whichever comes first counts.
//
// Each button posts the digest of exactly what the page showed. The authority (the runtime for its asks and marks, the relay for a refund Guard holds) compares it with
// what waits now and does nothing when they differ: a changed amount needs a new yes, and an answer already given (here or on WhatsApp) cannot be given twice.
//
// Item 11h: the same page for an Orders shop (an advance to mark, a big order to accept, a late cancellation's refund, the coming orders) and a Fees centre (a
// payment a parent says they made, a waiver or a refund a parent asked for, and the parents with their private links: send a new one, or switch it off). Each
// press carries its digest the same way, and the runtime does exactly what the owner's own reply on WhatsApp does.
//
// With the shop's assistant (item 11e, wired here after items 11d and 11f): the same page is the owner's app. The character's line and mood at the top, the
// assistant's cards among what waits (by card id and digest), the talk box at the bottom (modules/assistant/app/talk.ts), and the app's manifest and service worker
// (served by front.ts next to this page). Its one script carries the response's nonce; front.ts puts the same nonce in that response's content policy.
//
// The shop's Money section (modules/accounting/owner-money-render.ts) sits below what waits for the owner's answer, for every template: what came in and went back
// today and this month, what is owed back, what is not matched yet, and (for a signed-in owner) the accountant's files.
//
// Item 11i's design pass (14 Nov 2026): the shared look (look.ts OWNER_CSS). The head carries the character in the shop's real mood with the mood as a chip in its
// colour; each thing waiting is a card with a tag saying what it is, the amount large, and its two answers side by side (yes in green, no as an outline); the coming
// list is a list of rows; the talk is bubbles. The app's one script sits in the head (look.ts themeScript): it sets a remembered dark pick before the first paint,
// then runs the talk box's and the alerts' parts, so the page still runs exactly one script, by its nonce. Without a nonce (no assistant and no alerts) the page
// runs none and stays light.
import { html, raw } from "../core/html.ts";
import type { Raw } from "../core/html.ts";
import { formatInr, formatSlot } from "../language/format.ts";
import type { Language } from "../language/languages.ts";
import type { OwnerItemView, OwnerView, RelayAsk } from "./backend.ts";
import { classesSection } from "./owner-classes.ts";
import { creditSection } from "./owner-credit.ts";
import { invoicesSection, oneTapSection, unpaidBalanceLabel } from "./owner-invoices.ts";
import { OWNER, PAGE } from "./words.ts";
import { OWNER_MORE } from "./words-orders-fees.ts";
import { OWNER_MONEY } from "./words-money.ts";
import { STOCK_WORDS } from "./words-stock.ts";
import { CARD_LABELS } from "../assistant/words.ts";
import { characterLine, talkBox, talkScript } from "../assistant/app/talk.ts";
import { ASSISTANT_OF, themeColour } from "../assistant/character.ts";
import { ALERTS_SCRIPT } from "../push/pages.ts";
import { partnerBar } from "./contact-bar.ts";
import { ownerMoneySection } from "../accounting/owner-money-render.ts";
import type { ExportLinks } from "../accounting/owner-money-render.ts";
import { FIRST_WORDS } from "./words-owner-first.ts";
import { LEAVE_PAGE } from "./words-leave.ts";
import type { OwnerFileState } from "./owner-file.ts";
import type { PagesFile } from "./pages-file.ts";
import { ICON, OWNER_CSS, themeScript, themeSwitch } from "./look.ts";
import { POSTER_WORDS } from "./poster.ts";
import { OWNER_LOOK } from "./words-look.ts";
import type { TagKey, Tone } from "./words-look.ts";


export interface OwnerPageInput {
  base: string; // https://<server>/s/<shop>/o/<token>, or (item 11f) <the shop's address>/owner: the page posts its answers to <base>/answer
  language: Language;
  view: OwnerView;
  relayAsks: RelayAsk[];
  notice?: string;
  /** Item 11f, a signed-in owner: the session's form token, put in every form (the shops share one origin, so a form from another page must not pass). */
  csrf?: string;
  /** Item 11f: where "Sign out" posts (with the form token), for a signed-in owner. */
  signOut?: { action: string; label: string };
  /** "Limits, tightened by a tap": where the owner's limits page is (<base>/limits) and its label. Left out: no link (a shop whose runtime has no limits to change). */
  limitsLink?: { href: string; label: string };
  /** Owner's item 2: the link to "Phones that can open your shop" (a signed-in session only, and only when the runtime has the phones route). */
  phonesLink?: { href: string; label: string };
  /** Block S: the owner's listings page (<base>/listings) and its label. Left out: the shop has no assistant, so no listings. */
  listingsLink?: { href: string; label: string };
  /** Block S phase A3: the owner's Stock page (<base>/stock) and its label. Left out: the shop has no assistant, so no stock count. */
  stockLink?: { href: string; label: string };
  /** Item 11e: the script nonce of this response, when the view has the assistant's app (front.ts puts it in the content policy). */
  nonce?: string;
  /** Item 11h: the owner's "Alerts on this phone" box (modules/push/pages.ts), already drawn without its script (`bare`), when the shop has web push. */
  alerts?: string;
  /** Batch 3: the Operator (name and number) for the "who to call" bar at the top, from the shop's pages.json. */
  partner?: PagesFile["partner"];
  /** Batch 3: how many phones have alerts on (the runtime's count), for the top line "Alerts: on, on 1 phone". Left out: the shop has no push. */
  alertPhones?: number;
  /** Batch 3: the owner has just signed in for the first time on this phone (the setup's next step): with no alerts yet, the alerts box leads as "Step 2 of 2". */
  firstSignIn?: boolean;
  /**
   * Where the accountant's files are (`<owner app>/accounting`), for a signed-in owner's SESSION only: the runtime serves them to nothing else, so the panel's link
   * page leaves this out and its Money section has no download card.
   */
  exportLinks?: ExportLinks;
  /**
   * "Leave with your shop" (block S): for a signed-in owner's SESSION only (the panel's link shows none of it, and the runtime would refuse it). The state of the file, and
   * the session's form token for the two buttons.
   */
  leave?: { file: OwnerFileState; csrf?: string };
  /** Item 11i: the character's picture in the shop's mood now, as a data: address (front.ts reads it from the shop's own pictures). Left out: none drawn yet. */
  picture?: string;
  /** The shop's public URL (without trailing slash), for the Counter QR poster link and WhatsApp share card. */
  publicShopUrl?: string;
  /** The stable public link shared in WhatsApp messages (e.g. pages.pageUrl); defaults to `${publicShopUrl}/`. */
  shareShopUrl?: string;
}

/** One answer button: posts what it stands for and the digest of what the page shows. */
/** Fees: mark only part of a fee received by hand: a box for the rupees and a button, bound to the fee's digest like the whole-balance buttons. */
function partForm(base: string, f: { action: string; case: string; digest: string; maxInr: number }, label: string, button: string, csrf?: string): Raw {
  return html`<form method="post" action="${base}/answer" class="part">${csrf ? html`<input type="hidden" name="csrf" value="${csrf}">` : ""}<input type="hidden" name="source" value="runtime"><input type="hidden" name="action" value="${f.action}"><input type="hidden" name="case" value="${f.case}"><input type="hidden" name="digest" value="${f.digest}"><label>${label} <input name="amount" type="number" inputmode="numeric" min="1" max="${f.maxInr}" step="1" required></label> <button class="no" type="submit">${button}</button></form>`;
}

function button(base: string, f: { source: "runtime" | "relay"; action: string; case: string; digest: string }, label: string, quiet = false, csrf?: string): Raw {
  return html`<form method="post" action="${base}/answer">${csrf ? html`<input type="hidden" name="csrf" value="${csrf}">` : ""}<input type="hidden" name="source" value="${f.source}"><input type="hidden" name="action" value="${f.action}"><input type="hidden" name="case" value="${f.case}"><input type="hidden" name="digest" value="${f.digest}"><button class="${quiet ? "no" : "yes"}" type="submit">${label}</button></form>`;
}

/** One thing waiting, as a card: a tag saying what it is (in its meaning's colour), the amount large, the sentence, and its answers side by side. */
function waitingCard(language: Language, o: { tag: TagKey; /** Money clarity: a tag of its own words (words-money.ts), in place of the shared one. */ label?: string; tone?: Tone; amountPaise: number; text: string | Raw; buttons: Raw[] }): Raw {
  return html`<div class="item s-${o.tone ?? "wait"}"><div class="top"><span class="stamp">${o.label ?? OWNER_LOOK[language].tag[o.tag]}</span>${o.amountPaise > 0 ? html`<span class="amt">${formatInr(o.amountPaise / 100)}</span>` : ""}</div><p>${o.text}</p><div class="acts">${o.buttons}</div></div>`;
}

/** "Your shop is yours": the two buttons, and the file when there is one. The file's button is a plain link to a page that serves it once; nothing here reads the file. */
function leaveSection(o: OwnerPageInput, l: NonNullable<OwnerPageInput["leave"]>): Raw {
  const w = LEAVE_PAGE[o.language];
  const post = (what: "file" | "operator", label: string) => html`<form method="post" action="${o.base}/leave">${l.csrf ? html`<input type="hidden" name="csrf" value="${l.csrf}">` : ""}<input type="hidden" name="what" value="${what}"><button class="no" type="submit">${label}</button></form>`;
  const tz = o.view.shop.timezone;
  const file = l.file.state === "ready"
    ? html`<p class="notice" role="status">${w.fileReady(formatSlot(Date.parse(l.file.expiresAt), tz, o.language))}</p><p><a class="btn yes" href="${o.base}/file/${l.file.id}" download>${w.take}</a></p>`
    : html`<p class="note">${l.file.state === "taken" ? w.fileTaken : l.file.state === "expired" ? w.fileExpired : w.fileNone}</p>`;
  return html`<section class="leave" aria-labelledby="leave-h"><h2 id="leave-h">${w.title}</h2><p class="note">${w.intro}</p>${file}<div class="acts">${post("file", w.fileButton)}</div><p class="note">${w.operatorNote}</p><div class="acts">${post("operator", w.operatorButton)}</div></section>`;
}

export function ownerPage(o: OwnerPageInput): string {
  const w = OWNER[o.language];
  const more = OWNER_MORE[o.language];
  const money = OWNER_MONEY[o.language];
  const v = o.view;
  const tz = v.shop.timezone;
  const service = (id?: string) => v.services.find((s) => s.id === id)?.names[o.language] ?? "";
  // item 11h: an order or a fee says what it is about itself (`what`, in the owner's language); a booking names its service
  const what = (i: { serviceId?: string; startMs?: number; what?: string }) => [i.what ?? service(i.serviceId), i.startMs !== undefined ? formatSlot(i.startMs, tz, o.language) : ""].filter(Boolean).join(", ");
  const from = (ch: OwnerItemView["channel"]) => (v.kind && ch === "web" ? more.webPage : w.from[ch]);
  // a fee is a parent's: the student's name and the parent's number, with no channel to name
  // a chat guest is "Chat guest 3" with no phone (chat-guest.ts): the words and where they wrote from, never an empty number
  const who = (c: OwnerItemView["customer"], ch: OwnerItemView["channel"]) => (ch === "chat" ? `${c.name ?? ""} (${from(ch)})` : v.kind === "fees" ? `${c.name ? `${c.name}, ` : ""}${c.phone}` : w.who(c.name, c.phone, from(ch)));
  const item = (i: OwnerItemView): Raw => {
    const amount = formatInr(i.amountPaise / 100);
    const b = (action: string, label: string, quiet = false) => button(o.base, { source: "runtime", action, case: i.case, digest: i.digest }, label, quiet, o.csrf);
    const bal = v.customerBalances?.[i.customer.phone];
    const balBadge = bal && bal.balancePaise > 0 ? html`<br><span class="s-wait bal-badge"><span class="stamp">${unpaidBalanceLabel(o.language, formatInr(bal.balancePaise / 100))}</span></span>` : "";
    const withBal = (text: string | Raw): string | Raw => (balBadge ? html`${text}${balBadge}` : text);
    const card = (tag: TagKey, text: string | Raw, buttons: Raw[], tone?: Tone, label?: string) => waitingCard(o.language, { tag, ...(label ? { label } : {}), ...(tone ? { tone } : {}), amountPaise: i.amountPaise, text: withBal(text), buttons });
    // money clarity: a deposit says which booking it is (the UPI note), when the customer said they paid and the UPI reference they typed, so the owner ticks the right one
    const payLines = (): Raw => html`<br><small class="note">${v.kind === "fees" ? "" : `${money.reference(i.case)} `}${i.claimedAtMs !== undefined ? `${money.claimedAt(formatSlot(i.claimedAtMs, tz, o.language))} ` : ""}${i.upiRef ? money.upiRef(i.upiRef) : ""}</small>`;
    // Stock orders: the supplier is `customer.name`, `what` is the order already written in the owner's language; an approval is the agent's own approval card (card id and digest)
    if (i.kind === "po_approval" || i.kind === "po_silent" || i.kind === "po_receive" || i.kind === "po_unsure" || i.kind === "po_refused") {
      const sw = STOCK_WORDS[o.language];
      const supplier = i.customer.name ?? i.customer.phone;
      if (i.kind === "po_approval") return card("assistant", sw.approve(supplier, i.what ?? "", amount), [b("card_yes", sw.yes), b("card_no", sw.no, true)], "wait", sw.tagApprove);
      if (i.kind === "po_refused") return card("assistant", sw.refused(supplier, i.what?.split(":")[0] ?? "", i.startMs !== undefined ? formatSlot(i.startMs, tz, o.language) : ""), [b("try_now", sw.tryNow), b("cancel_order", sw.cancelOrder, true)], "bad", sw.tagRefused);
      if (i.kind === "po_unsure") return card("assistant", sw.unsure(supplier, i.what?.split(":")[0] ?? ""), [b("got_it", sw.gotIt), b("send_again", sw.sendAgain, true)], "bad", sw.tagUnsure);
      if (i.kind === "po_silent") return card("assistant", sw.silent(supplier, i.what ?? ""), [b("retry", sw.askAgain)], "bad", sw.tagSilent);
      return card("assistant", sw.receive(supplier, i.what ?? ""), [b("received", sw.received)], "info", sw.tagReceive);
    }
    if (i.kind === "deposit") return card("payment", html`${w.deposit(who(i.customer, i.channel), amount, what(i))}${payLines()}`, [b("received", w.received(amount))], i.claimedAtMs !== undefined ? "info" : "wait", i.claimedAtMs !== undefined ? money.tagSaysPaid : undefined);
    if (i.kind === "late_deposit") return card("payment", html`${money.lateDeposit(who(i.customer, i.channel), amount, what(i))}${payLines()}<br><small class="note">${money.lateAfter}</small>`, [b("received", w.received(amount))], "bad", money.tagLate);
    if (i.kind === "refund_owed") return card("refundToSend", w.refundOwed(who(i.customer, i.channel), amount, i.why ?? ""), [b("refunded", w.refundSent), ...(i.actions.includes("kept") ? [b("kept", v.kind === "orders" ? more.keptOrder : w.kept, true)] : [])]);
    if (i.kind === "late_refund" && v.kind === "orders") return card("lateCancel", more.lateOrder(who(i.customer, i.channel), what(i), amount), [b("approve", more.giveBack), b("deny", more.keepAdvance, true)]);
    if (i.kind === "late_refund") return card("lateCancel", w.lateRefund(who(i.customer, i.channel), what(i), amount), [b("approve", w.refundIt), b("deny", w.keepIt, true)]);
    if (i.kind === "big_order") return card("bigOrder", more.bigOrder(who(i.customer, i.channel), what(i), amount), [b("approve", more.accept), b("deny", more.refuse, true)]);
    // E1: a price card (Bookings or Orders): the item, how many, the price asked against the list, and the total; the answer is the owner's "approve"/"deny" with the card's code
    if (i.kind === "discount" && i.deal) return card("discount", more.discount(who(i.customer, i.channel), i.deal.name, i.deal.qty, formatInr(i.deal.offeredInr), formatInr(i.deal.listInr), formatInr(i.deal.totalInr)), [b("approve", more.agreePrice), b("deny", more.keepPrice, true)]);
    // the pickup hold (24 Nov 2026): a hold to accept, a photo's item to pick (ONE card for the case: a button per listed item, each with its own digest), an item kept until collected
    if (i.kind === "hold_ask") return card("holdAsk", more.holdAsk(who(i.customer, i.channel), what(i), amount), [b("approve", more.keepForThem), b("deny", more.cantKeep, true)]);
    if (i.kind === "hold") return card("held", more.held(who(i.customer, i.channel), what(i)), [b("collected", more.collected)], "info");
    if (i.kind === "hold_pick") {
      const picks = v.items.filter((x) => x.kind === "hold_pick" && x.case === i.case);
      const press = (x: OwnerItemView, label: string, quiet = false) => button(o.base, { source: "runtime", action: x.pick ? "approve" : "deny", case: x.case, digest: x.digest }, label, quiet, o.csrf);
      const buttons = picks.map((x) => (x.pick ? press(x, `${x.what ?? x.pick} ${formatInr(x.amountPaise / 100)}`) : press(x, more.notHave, true)));
      return waitingCard(o.language, { tag: "holdPick", amountPaise: 0, text: withBal(more.holdPick(who(i.customer, i.channel))), buttons });
    }
    const student = i.customer.name ?? i.customer.phone;
    if (i.kind === "waiver") return card("waiver", more.waiver(student, what(i), amount), [b("approve", more.waiveIt), b("deny", more.dontWaive, true)]);
    if (i.kind === "refund_request") return card("refundAsked", more.refundRequest(student, what(i), amount), [b("approve", more.refundIt), b("deny", more.dontRefund, true)]);
    return card("calendar", w.calendar(who(i.customer, i.channel), what(i), amount), [b("retry", w.retry), b("approve", w.cancelRefund, true)], "bad");
  };
  // item 11h (Fees): each parent and their private link; a press carries the digest of the link's state as shown, so it is done once
  const parents = v.parents ? html`<h2>${more.parents}</h2><p class="note">${more.parentsNote}</p>${v.parents.map((p) => {
    const b = (action: string, label: string, quiet = false) => button(o.base, { source: "runtime", action, case: p.ref, digest: p.digest }, label, quiet, o.csrf);
    return html`<div class="item s-${p.link === "active" ? "ok" : "plain"}"><p>${more.parentRow(p.students.join(", "), p.phone)}<br><small class="note">${p.link === "active" && p.sinceMs !== undefined ? more.linkActive(formatSlot(p.sinceMs, tz, o.language)) : more.linkNone}</small></p><div class="acts">${b("send_link", more.sendLink)}${p.link === "active" ? b("revoke_link", more.revokeLink, true) : ""}</div></div>`;
  })}` : "";
  // money clarity (Fees): the open fees the owner may mark paid by hand (cash, or a bank transfer the agent cannot see), folded: a centre has a fee for every student
  const cash = v.cash && v.cash.length > 0 ? html`<h2>${money.cashTitle}</h2><details class="fold"><summary>${money.cashNote}</summary>${v.cash.map((c) => html`<div class="item s-plain"><p>${money.cashRow(c.student, c.what)}</p><div class="acts">${button(o.base, { source: "runtime", action: "cash", case: c.case, digest: c.digest }, money.cashButton(formatInr(c.amountPaise / 100)), false, o.csrf)}${button(o.base, { source: "runtime", action: "bank", case: c.case, digest: c.digest }, money.bankButton(formatInr(c.amountPaise / 100)), false, o.csrf)}${c.amountPaise > 100 ? partForm(o.base, { action: "cash", case: c.case, digest: c.digest, maxInr: c.amountPaise / 100 - 1 }, money.cashPartLabel, money.cashPartButton, o.csrf) : ""}</div></div>`)}</details>` : "";
  const coming = v.kind === "fees" || v.kind === "listings" ? "" : v.kind === "stock" ? html`<h2>${STOCK_WORDS[o.language].coming}</h2>
${v.upcoming.length > 0 ? html`<ul class="rows">${v.upcoming.map((u) => html`<li><b>${formatSlot(u.startMs, tz, o.language)}</b><span>${u.what ?? ""}</span></li>`)}</ul>` : html`<p class="card">${STOCK_WORDS[o.language].noneComing}</p>`}` : html`<h2>${v.kind === "orders" ? more.upcomingOrders : w.upcoming}</h2>
${v.upcoming.length > 0 ? html`<ul class="rows">${v.upcoming.map((u) => html`<li><b>${formatSlot(u.startMs, tz, o.language)}</b><span>${u.what ?? service(u.serviceId)} · ${who(u.customer, u.channel)}</span></li>`)}</ul>` : html`<p class="card">${v.kind === "orders" ? more.noneComingOrders : w.noneComing}</p>`}`;
  const ask = (a: RelayAsk): Raw => {
    const b = (action: "approve" | "deny", label: string, quiet = false) => button(o.base, { source: "relay", action, case: a.approval, digest: a.digest }, label, quiet, o.csrf);
    const detail = [a.serviceName, a.slotMs !== undefined ? formatSlot(a.slotMs, tz, o.language) : ""].filter(Boolean).join(", ");
    return waitingCard(o.language, { tag: "refundToApprove", amountPaise: a.amountPaise, text: w.guardRefund(a.customerPhone ?? "", formatInr(a.amountPaise / 100), detail || (a.booking ?? ""), formatSlot(a.untilMs, tz, o.language)), buttons: [b("approve", w.approve), b("deny", w.deny, true)] });
  };
  // item 11e: the assistant's open cards, with the same question and buttons as on WhatsApp, answered by the card's id and digest (never its code)
  const labels = CARD_LABELS[o.language];
  const card = (c: NonNullable<OwnerView["app"]>["cards"][number]): Raw => {
    const b = (action: "card_yes" | "card_no", label: string, quiet = false) => button(o.base, { source: "runtime", action, case: c.id, digest: c.digest }, label, quiet, o.csrf);
    const message = c.kind === "message";
    return waitingCard(o.language, { tag: message ? "message" : "assistant", tone: message ? "info" : "wait", amountPaise: c.amountPaise, text: c.question ?? `${c.case}: ${c.who}${c.amountPaise > 0 ? `, ${formatInr(c.amountPaise / 100)}` : ""}`, buttons: [b("card_yes", message ? labels.send : labels.approve), ...(c.hasNo ? [b("card_no", message ? labels.dontSend : labels.refuse, true)] : [])] });
  };
  // a card that answers something already waiting (kind "answer") is the same thing as that item, whose own buttons are right here: only the assistant's own acts
  // (cancel, refund, a message) are shown as cards, so the page never lists one thing twice
  // money clarity: what customers say they paid comes first; a deposit nobody has said they paid, and a hold that ended where money may have come, are listed apart (what
  // the owner is only waiting on is not mixed with what asks for an answer now)
  const claimedPay = (i: OwnerItemView) => (i.kind === "deposit" || i.kind === "late_deposit") && i.claimedAtMs !== undefined;
  const saysPaid = v.items.filter(claimedPay);
  const waitingPay = v.items.filter((i) => i.kind === "deposit" && i.claimedAtMs === undefined);
  const lateOnly = v.items.filter((i) => i.kind === "late_deposit" && i.claimedAtMs === undefined);
  // a pickup hold's photo card is one card for its case, however many items it offers: only its first entry is drawn (item() draws them all)
  const firstPick = (i: OwnerItemView, n: number) => i.kind !== "hold_pick" || v.items.findIndex((x) => x.kind === "hold_pick" && x.case === i.case) === n;
  const rest = v.items.filter((i, n) => !claimedPay(i) && i.kind !== "deposit" && i.kind !== "late_deposit" && firstPick(i, n));
  const waiting = [...o.relayAsks.map(ask), ...rest.map(item), ...(v.app?.cards ?? []).filter((c) => c.kind !== "answer").map(card)];
  const anything = saysPaid.length + waiting.length + waitingPay.length + lateOnly.length > 0;
  const machine = PAGE[o.language].machine;
  const app = v.app;
  const colour = app ? themeColour(app.character) : undefined;
  // the manifest is behind the owner's cookie on the signed-in view, so it is fetched with the browser's credentials (a manifest fetch leaves them out otherwise)
  // item 11h: with alerts, the manifest too (an iPhone shows web push only to an app added to the home screen)
  const appHead = app || o.alerts ? html`<link rel="manifest" href="${o.base}/manifest.webmanifest" crossorigin="use-credentials"><meta name="theme-color" content="${colour ?? themeColour(undefined)}">` : "";
  // the app's one script (look.ts themeScript): the dark pick first, then the talk box's and the alerts' parts; only with this response's nonce
  const script = o.nonce ? themeScript([...(app ? [talkScript(o.base)] : []), ...(o.alerts ? [ALERTS_SCRIPT] : [])]) : "";
  const head = app
    ? raw(characterLine({ language: o.language, shop: v.shop.name, ...(app.character.name ? { name: app.character.name } : {}), colour: colour!, face: app.face, ...(o.picture ? { picture: o.picture } : {}), title: v.shop.name }))
    : html`<h1>${v.shop.name}</h1>`;
  // the referrer: the origin only, never this page's address (it holds the owner's link); not "no-referrer", which makes a browser post forms with Origin: null
  // (front.ts PAGE_REFERRER)
  // batch 3: the alerts' state is the first thing under the head ("Alerts: on, on 1 phone", or off with a way to turn them on); on the first sign-in with none on, the
  // box itself leads, as step 2 of 2, so an owner cannot miss it
  const extraOneTap = (v.oneTap ?? []).filter((x) => x.kind !== "invoice_reminder");
  const first = FIRST_WORDS[o.language];
  const leadAlerts = o.alerts !== undefined && o.firstSignIn === true && (o.alertPhones ?? 0) === 0;
  const alertsLine = o.alertPhones === undefined || leadAlerts ? "" : o.alertPhones > 0
    ? html`<p class="note alerts-line" role="status">${first.alertsOn(o.alertPhones)}</p>`
    : html`<p class="notice alerts-line" role="status">${first.alertsOff} <a href="#alerts-h">${first.alertsTurnOn}</a></p>`;
  const shareBar = o.publicShopUrl ? (() => {
    const pw = POSTER_WORDS[o.language];
    const shopLink = o.shareShopUrl ?? `${o.publicShopUrl}/`;
    const waShare = `https://wa.me/?text=${encodeURIComponent(pw.shareMessage(v.shop.name, shopLink))}`;
    return html`<section class="card share-bar" aria-labelledby="share-h"><h2 id="share-h">${pw.shareTitle}</h2><div class="acts"><a class="btn quiet" href="${o.publicShopUrl}/poster?lang=${o.language}" target="_blank" rel="noopener noreferrer">${pw.printPoster}</a><a class="btn wa" href="${waShare}" target="_blank" rel="noopener noreferrer">${pw.shareOnWa}</a></div></section>`;
  })() : "";
  return `<!doctype html>${html`<html lang="${o.language}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><meta name="referrer" content="strict-origin">
<title>${w.title(v.shop.name)}</title><style>${raw(OWNER_CSS)}</style>${appHead}${script ? html`<script nonce="${o.nonce!}">${raw(script)}</script>` : ""}</head><body class="app">
<header class="head"><div class="wrap"><div class="head-in">${head}</div>${o.nonce ? raw(themeSwitch(OWNER_LOOK[o.language].theme)) : ""}</div></header>
<main class="wrap">${machine ? html`<p class="machine">${machine}</p>` : ""}
${partnerBar(o.language, o.partner ? { partner: o.partner } : undefined)}${o.notice ? html`<p class="notice" role="status">${o.notice}</p>` : ""}
${leadAlerts ? html`<h2>${first.step2}</h2><p>${first.step2Intro}</p>${raw(o.alerts!)}` : alertsLine}
<p class="note private">${raw(ICON.lock)}<span>${w.privateNote}</span></p>
${saysPaid.length > 0 ? html`<h2>${money.saysPaid}</h2>${saysPaid.map(item)}` : ""}
${waiting.length > 0 || !anything ? html`<h2>${w.waiting}</h2>${waiting.length > 0 ? waiting : html`<p class="calm">${w.none}</p>`}` : ""}
${waitingPay.length > 0 ? html`<h2>${money.waitingPay}</h2><p class="note">${money.waitingPayNote}</p>${waitingPay.map(item)}` : ""}
${lateOnly.length > 0 ? html`<h2>${money.lateHeading}</h2><p class="note">${money.lateNote}</p>${lateOnly.map(item)}` : ""}
${v.invoices ? invoicesSection(v.invoices, o.language, o.base, o.csrf) : ""}
${extraOneTap.length > 0 ? oneTapSection(extraOneTap, o.language, o.base, o.csrf) : ""}
${v.money ? ownerMoneySection(v.money, o.language, o.exportLinks, tz) : ""}
${v.classes ? classesSection(v.classes, o.language, tz, (action, c, digest, label, quiet) => button(o.base, { source: "runtime", action, case: c, digest }, label, quiet, o.csrf)) : ""}
${coming}${parents}${v.credit ? creditSection(v.credit, o.language, o.base, o.csrf, (action, c, digest, label, quiet) => button(o.base, { source: "runtime", action, case: c, digest }, label, quiet, o.csrf)) : ""}${cash}
${app ? raw(talkBox({ base: o.base, language: o.language, lines: app.talk, assistantName: app.character.name ?? ASSISTANT_OF[o.language](v.shop.name), ...(o.csrf ? { csrf: o.csrf } : {}), listen: app.listen === true, bare: true })) : ""}
${o.alerts && !leadAlerts ? raw(o.alerts) : ""}
${o.listingsLink ? html`<p><a href="${o.listingsLink.href}">${o.listingsLink.label}</a></p>` : ""}
${o.stockLink ? html`<p><a href="${o.stockLink.href}">${o.stockLink.label}</a></p>` : ""}
${shareBar}
${o.leave ? leaveSection(o, o.leave) : ""}
${o.limitsLink ? html`<p><a href="${o.limitsLink.href}">${o.limitsLink.label}</a></p>` : ""}
${o.phonesLink ? html`<p><a href="${o.phonesLink.href}">${o.phonesLink.label}</a></p>` : ""}
${o.signOut ? html`<form method="post" action="${o.signOut.action}">${o.csrf ? html`<input type="hidden" name="csrf" value="${o.csrf}">` : ""}<button class="no full" type="submit">${o.signOut.label}</button></form>` : ""}
</main></body></html>`.markup}`;
}

/** The page shown when the link is not (or no longer) valid: no shop name, nothing to learn. */
export function ownerLinkGone(language: Language, partner?: PagesFile["partner"]): string {
  return `<!doctype html>${html`<html lang="${language}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><title>-</title><style>${raw(OWNER_CSS)}</style></head><body><main class="wrap"><p class="state s-bad">${OWNER[language].result.denied_link}</p>${partnerBar(language, partner ? { partner } : undefined)}</main></body></html>`.markup}`;
}
