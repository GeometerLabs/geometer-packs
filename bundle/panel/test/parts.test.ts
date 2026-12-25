// The panel's shop parts (decision 65, panel/parts.ts and views-parts.ts): a live single-template shop takes a second part (it becomes a parts shop, its old template first and
// carried), a parts shop takes a third, the plan's parts limit refuses one too many (and a plan without the rate, such as Business, has none), a part is taken out only when nothing of it is open (and never the carried or the last
// one), and the page is in four languages. The deploy's own rule (lib/server.ts readShop) is the same function (lib/parts-limit.ts), tested here on a price list's rate.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { addPart, addable, exampleBlock, openCasesOf, partBlockFromForm, partsOf, partVariantsOf, removePart } from "../parts.ts";
import { partsLinkWord, partsPage } from "../views-parts.ts";
import { partsLimitFor, partsProblem } from "../../lib/parts-limit.ts";
import { latestPriceList } from "../cost.ts";
import { validateSettings } from "../../../templates/commerce/parts/src/settings.ts";
import { LANGUAGES } from "../../../modules/language/languages.ts";

const read = (path: string) => JSON.parse(readFileSync(new URL(path, import.meta.url), "utf8")) as Record<string, any>;
const credit = read("../../../templates/education/fees/settings/hardware-credit.example.json");
const glow = read("../../../templates/commerce/stock-orders/settings/glow-salon.example.json");
const hold = read("../../../templates/commerce/orders/settings/ganesh-electricals-hold.example.json");
// the credit book's shop as the hold's: the same shop's top (its name, owner, languages, time zone), the hold's own block
// (the credit shop speaks four languages, so every name the hold's customers may write is given in all four)
const four = (names: Record<string, string[]>) => ({ en: names.en, hi: names.en, ml: names.en, kn: names.kn ?? names.en });
const holdBlock = (() => {
  const b = structuredClone(exampleBlock("orders", hold)) as any;
  for (const m of b.menu) m.names = four(m.names);
  for (const sl of b.pickup.slots) sl.names = four(sl.names);
  return b;
})();
const stockBlock = exampleBlock("stock-orders", glow);

test("a live credit-book shop takes the pickup hold: it becomes a parts shop, the credit book first and carried, pinned to the parts template", () => {
  assert.deepEqual(addable(credit, "fees@0.2.0"), ["orders", "stock-orders"]);
  const made = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: holdBlock });
  assert.ok(made.ok, JSON.stringify(made));
  assert.match(made.lock, /^parts@\d+\.\d+\.\d+$/u);
  assert.equal(made.settings.carried, "fees");
  assert.deepEqual(partsOf(made.settings, made.lock), ["fees", "orders"]);
  assert.equal(made.settings.name, credit.name, "the shop's name stays the shop's");
  const checked = validateSettings(made.settings);
  assert.ok(checked.ok && checked.settings.parts[0].settings.creditBook.people.length === 3, "the credit book's people are as they were");
  // and then Stock orders: three parts
  const third = addPart({ settings: made.settings, lock: made.lock, part: "stock-orders", block: stockBlock });
  assert.ok(third.ok, JSON.stringify(third));
  assert.deepEqual(partsOf(third.settings, third.lock), ["fees", "orders", "stock-orders"]);
  assert.deepEqual(addable(third.settings, third.lock), []);
});

test("the list in force: Basic allows one part, Business and Operations have no limit (owner, 25 Dec 2026)", () => {
  const list = latestPriceList();
  assert.equal(partsLimitFor("basic", list), 1);
  assert.equal(partsLimitFor("business", list), undefined);
  assert.equal(partsLimitFor("operations", list), undefined);
});

test("refused: a part the shop has, a template that cannot be a part, a block that is not one, a part whose settings fail its own check", () => {
  assert.ok(!addPart({ settings: credit, lock: "fees@0.2.0", part: "fees", block: {} }).ok);
  assert.ok(!addPart({ settings: credit, lock: "fees@0.2.0", part: "bookings", block: {} }).ok);
  assert.ok(!addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: [] }).ok);
  const bad = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: { ...holdBlock, menu: [] } });
  assert.ok(!bad.ok && bad.errors.every((e) => e.startsWith("parts.orders: ")), JSON.stringify(bad));
  assert.deepEqual(addable(credit, "bookings@0.2.0"), [], "a Bookings shop takes no parts yet");
});

test("the parts limit: one setting in the price list in force, absent is no limit, and one part too many is refused", () => {
  const list = { rates: { "plan.basic.parts": { count: 1 }, "plan.business.parts": { count: 3 } } }; // a sample list: the rule, not today's numbers
  assert.equal(partsLimitFor("basic", list), 1);
  assert.equal(partsLimitFor("operations", list), undefined, "a plan with no such rate has no limit");
  assert.equal(partsLimitFor(null, list), undefined, "a shop with no plan (a builder's own server) has no limit");
  assert.equal(partsLimitFor("basic", { rates: {} }), undefined);
  assert.equal(partsProblem(3, "business", 3), undefined);
  assert.match(partsProblem(2, "basic", 1)!, /runs 2 parts and its plan \(basic\) allows 1/u);
  const refused = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: holdBlock, plan: "basic", limit: partsLimitFor("basic", list) });
  assert.ok(!refused.ok && /allows 1/u.test(refused.errors[0]));
  assert.ok(addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: holdBlock, plan: "business", limit: partsLimitFor("business", list) }).ok);
});

test("taking a part out: only when none of its cases is open, never the carried part or the last one; what is left is checked", () => {
  const two = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: holdBlock });
  assert.ok(two.ok);
  const three = addPart({ settings: two.settings, lock: two.lock, part: "stock-orders", block: stockBlock });
  assert.ok(three.ok);
  const counts = { "orders:confirmed": 1, "orders:completed": 4, "stock-orders:received": 2, "fees:open": 3 };
  assert.equal(openCasesOf(counts, "orders"), 1);
  assert.equal(openCasesOf(counts, "stock-orders"), 0);
  assert.equal(openCasesOf({ "orders:a_state_not_known": 1 }, "orders"), 1, "a state not known as finished is open");
  assert.match((removePart({ settings: three.settings, lock: three.lock, part: "orders", openCases: 1 }) as { errors: string[] }).errors[0], /still has 1 open case/u);
  assert.ok(!removePart({ settings: three.settings, lock: three.lock, part: "orders", openCases: undefined }).ok, "a runtime that cannot be asked takes nothing out");
  assert.match((removePart({ settings: three.settings, lock: three.lock, part: "fees", openCases: 0 }) as { errors: string[] }).errors[0], /before it had parts/u);
  const out = removePart({ settings: three.settings, lock: three.lock, part: "stock-orders", openCases: 0 });
  assert.ok(out.ok);
  assert.deepEqual(partsOf(out.settings, out.lock), ["fees", "orders"]);
  assert.ok(!removePart({ settings: credit, lock: "fees@0.2.0", part: "fees", openCases: 0 }).ok, "a single-template shop has no part to take out");
  // invoice terminal states count as finished; open and disputed count as open
  assert.equal(openCasesOf({ "fees:paid_verified": 3, "fees:paid_owner_marked": 2, "fees:waived": 1, "fees:cancelled": 1 }, "fees"), 0);
  assert.equal(openCasesOf({ "fees:open": 2, "fees:disputed": 1, "fees:paid_verified": 5 }, "fees"), 3);
});

test("adding a fees part configured as Invoice follow-up via partBlockFromForm builds a valid composable Shop Desk shop", () => {
  const feesEx = exampleBlock("fees", read("../../../templates/education/fees/settings/bright-tuition-upi.example.json"));
  const invForm = partBlockFromForm("fees", {
    fees_mode: "invoices",
    fees_invoices_company: "Ganesh Electricals Wholesale",
    fees_invoices_gstin: "29ABCDE1234F1Z5",
    fees_invoices_seed: "Balaji Hardware, 98450 11111, INV-101, 18500, 2026-12-20",
    fees_invoices_delivery: "manual",
    fees_invoices_max_inr: "500000",
  }, feesEx, ["en", "hi", "ml", "kn"]);
  assert.ok(invForm.ok, invForm.ok ? "" : invForm.errors.join("; "));
  const added = addPart({ settings: hold, lock: "orders@0.2.0", part: "fees", block: invForm.block });
  assert.ok(added.ok, added.ok ? "" : added.errors.join("; "));
  const checked = validateSettings(added.settings);
  assert.ok(checked.ok, checked.ok ? "" : checked.errors.join("; "));
  assert.equal(checked.settings.parts[1].settings.invoices.companyName, "Ganesh Electricals Wholesale");
  assert.equal(checked.settings.parts[1].settings.invoices.deliveryMode, "manual");
  assert.equal(checked.settings.parts[1].settings.invoices.seed.length, 1);
  assert.deepEqual(partVariantsOf(added.settings, added.lock), { orders: "hold", fees: "invoices" });
});

test("the parts page is in four languages, lists the parts, marks the carried one, and offers only what can be added", () => {
  const made = addPart({ settings: credit, lock: "fees@0.2.0", part: "orders", block: holdBlock });
  assert.ok(made.ok);
  for (const lang of LANGUAGES) {
    const c = { lang, csrf: "t", w: { common: { back: "back" } } } as never;
    const page = partsPage(c, { id: "lakshmi", name: "Sri Lakshmi Hardware", parts: partsOf(made.settings, made.lock), variants: partVariantsOf(made.settings, made.lock), carried: "fees", addable: [{ part: "stock-orders", block: "{}" }], limit: 3 });
    assert.match(page, /action="\/shops\/lakshmi\/parts\/add"/u);
    assert.match(page, /name="part" value="stock-orders"/u);
    assert.match(page, /action="\/shops\/lakshmi\/parts\/remove"[^]*name="part" value="orders"/u, "the hold can be taken out");
    assert.doesNotMatch(page, /name="part" value="fees"><button/u, "the carried credit book has no remove button");
    assert.ok(partsLinkWord(lang).length > 0);
  }
  const cEn = { lang: "en" as const, csrf: "t", w: { common: { back: "back" } } } as never;
  const withFeesAddable = partsPage(cEn, { id: "ganesh", name: "Ganesh", parts: ["orders"], variants: { orders: "hold" }, carried: "orders", addable: [{ part: "fees", block: "{}" }] });
  assert.ok(withFeesAddable.includes("What this shop does") && withFeesAddable.includes("Start with what they need most. Add more later."));
  assert.ok(!withFeesAddable.includes("Shop Desk modules") && !withFeesAddable.includes("One-tap WhatsApp"));
  assert.match(withFeesAddable, /value="invoices"[^>]*>Unpaid bills/u, "unpaid bills option offered when adding fees part");
  assert.match(withFeesAddable, /name="fees_invoices_seed"/u);
  assert.match(withFeesAddable, /name="fees_invoices_delivery"/u);
  assert.ok(withFeesAddable.includes("Send from your own WhatsApp") && withFeesAddable.includes("Send automatically on WhatsApp"));
  assert.doesNotMatch(withFeesAddable, /<script\b/iu);
});
