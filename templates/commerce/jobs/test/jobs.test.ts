import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { guardHoldsRefund, guardRefusesRefund, refundRulesOf } from "../../../../modules/payments/guard-limits.ts";
import { gatewayLimitsSpec } from "../src/guard-limits.ts";
import { parseSettings, validateSettings } from "../src/settings.ts";

const HERE = dirname(fileURLToPath(import.meta.url));
const TEMPLATE_DIR = resolve(HERE, "..");

const readJSON = (rel: string) => JSON.parse(readFileSync(join(TEMPLATE_DIR, rel), "utf8"));

describe("jobs template metadata & presets", () => {
  it("template.json matches Geometer schema 1 for Go jobs runtime", () => {
    const tpl = readJSON("template.json");
    assert.equal(tpl.schema, 1);
    assert.equal(tpl.id, "jobs");
    assert.equal(tpl.setup, "builder");
    assert.deepEqual(tpl.accounts, ["whatsapp", "payment"]);
    assert.equal(tpl.runtime, "go");
    assert.equal(tpl.program, "jobs");
  });

  it("validates coolcare-ac-repair.example.json (repair mode)", () => {
    const raw = readJSON("settings/coolcare-ac-repair.example.json");
    const settings = parseSettings(raw);
    assert.equal(settings.mode, "repair");
    assert.equal(settings.facts.visitChargeInr, 300);
    assert.equal(settings.visit?.enabled, true);
    assert.equal(settings.visit?.technicians.length, 2);
    assert.equal(settings.refund.limitInr, 200);
    assert.deepEqual(settings.languages, ["en", "hi", "ml", "kn"]);
  });

  it("validates meera-boutique-alterations.example.json (alteration mode)", () => {
    const raw = readJSON("settings/meera-boutique-alterations.example.json");
    const settings = parseSettings(raw);
    assert.equal(settings.mode, "alteration");
    assert.equal(settings.visit, undefined);
    assert.ok((settings.facts.garments?.length ?? 0) >= 4);
    assert.equal(settings.refund.limitInr, 250);
  });

  it("rejects visit slots enabled in alteration mode and invalid fields", () => {
    const raw = readJSON("settings/meera-boutique-alterations.example.json");
    raw.visit = {
      enabled: true,
      slotMinutes: 60,
      openHour: "10:00",
      closeHour: "18:00",
      advanceInr: 100,
      technicians: [{ id: "t1", name: "T1" }],
    };
    raw.estimate.requireCustomerApproval = false;
    const res = validateSettings(raw);
    assert.equal(res.ok, false);
    if (!res.ok) {
      assert.ok(res.errors.some((e) => e.includes("repair")));
      assert.ok(res.errors.some((e) => e.includes("requireCustomerApproval")));
    }
  });
});

describe("Guard limits spec generation (single source of truth)", () => {
  it("binds Guard call_bound_approval threshold directly to settings.refund.limitInr", () => {
    const settings = parseSettings(readJSON("settings/coolcare-ac-repair.example.json"));
    const spec = gatewayLimitsSpec(settings, {
      tenant: "coolcare-ac",
      reviewedBy: "builder-arjun",
      version: 1,
    });
    assert.equal(spec.schema, 1);
    assert.equal(spec.tenant, "coolcare-ac");

    const rules = refundRulesOf(spec);
    assert.equal(rules.thresholdPaise, 20_000n); // ₹200 in paise

    // ₹200 passes; ₹201 (and ₹300) held for owner approval
    assert.equal(guardHoldsRefund(spec, 20_000), false);
    assert.equal(guardHoldsRefund(spec, 20_100), true);
    assert.equal(guardHoldsRefund(spec, 30_000), true);

    // ₹0 refused outright
    assert.ok(guardRefusesRefund(spec, 0));
  });
});

describe("WhatsApp templates & sell guide hygiene", () => {
  it("whatsapp-templates.json covers all 4 languages for every template name", () => {
    const list: Array<{ name: string; language: string; category: string }> = readJSON("whatsapp-templates.json");
    const byName = new Map<string, Set<string>>();
    for (const t of list) {
      assert.equal(t.category, "UTILITY");
      if (!byName.has(t.name)) byName.set(t.name, new Set());
      byName.get(t.name)!.add(t.language);
    }
    assert.ok(byName.size >= 4);
    for (const [name, langs] of byName) {
      for (const req of ["en", "hi", "ml", "kn"]) {
        assert.ok(langs.has(req), `template ${name} missing language ${req}`);
      }
    }
  });

  it("sell/guide.en.md has sections 1..11, covers repair & boutique, and avoids banned claims outside the Never say table", () => {
    const md = readFileSync(join(TEMPLATE_DIR, "sell/guide.en.md"), "utf8");
    for (let i = 1; i <= 11; i++) {
      assert.ok(md.includes(`## ${i}. `), `missing section ## ${i}.`);
    }
    assert.ok(md.includes("repair"));
    assert.ok(md.includes("boutique"));
    // Check outside Section 7 ("Never say" table) that banned claim words do not appear
    const beforeNeverSay = md.split("## 7. Never say")[0];
    const afterNeverSay = md.split("## 8. The setup visit")[1] ?? "";
    const prose = (beforeNeverSay + "\n" + afterNeverSay).toLowerCase();
    for (const banned of ["guaranteed", "certified", "we take the risk", "100% safe"]) {
      assert.equal(prose.includes(banned), false, `banned claim word "${banned}" found in guide prose`);
    }
  });
});
