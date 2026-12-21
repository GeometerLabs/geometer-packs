import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const TEMPLATE_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CHECKLISTS_DIR = join(TEMPLATE_DIR, "checklists");
const EXPECTED_LANGS = ["en", "hi", "kn", "ml"];
const EXPECTED_IDS = [
  "bank-kyc-unblock",
  "electricity-meter-name-transfer",
  "ration-card-address-update",
  "scholarship-income-certificate",
];

test("checklists directory contains all 4 verified-format sample checklists", () => {
  const files = readdirSync(CHECKLISTS_DIR)
    .filter((f) => f.endsWith(".json"))
    .sort();
  assert.equal(files.length, 4, `expected 4 checklist files, found ${files.length}`);

  const ids: string[] = [];
  for (const file of files) {
    const raw = readFileSync(join(CHECKLISTS_DIR, file), "utf8");
    const cl = JSON.parse(raw);

    assert.equal(typeof cl.id, "string");
    assert.ok(cl.id.length > 0, `${file}: id must be non-empty`);
    ids.push(cl.id);

    assert.match(cl.version, /^\d+\.\d+\.\d+$/, `${file}: version must be semver`);
    assert.ok(typeof cl.state === "string" && cl.state.length > 0, `${file}: state required`);
    assert.ok(typeof cl.office === "string" && cl.office.length > 0, `${file}: office required`);
    assert.match(cl.source_url, /^https:\/\//, `${file}: source_url must be https://`);
    assert.match(cl.last_verified_date, /^\d{4}-\d{2}-\d{2}$/, `${file}: last_verified_date must be YYYY-MM-DD`);
    assert.ok(!Number.isNaN(Date.parse(cl.last_verified_date)), `${file}: last_verified_date must parse as a date`);

    assert.ok(Array.isArray(cl.required_docs) && cl.required_docs.length >= 3, `${file}: must list at least 3 required_docs`);
    const docIds = new Set<string>();
    for (const doc of cl.required_docs) {
      assert.ok(typeof doc.id === "string" && doc.id.length > 0, `${file}: doc id required`);
      assert.ok(!docIds.has(doc.id), `${file}: duplicate doc id ${doc.id}`);
      docIds.add(doc.id);
      assert.equal(typeof doc.mandatory, "boolean", `${file}: doc.mandatory must be boolean`);
      for (const lang of EXPECTED_LANGS) {
        assert.ok(typeof doc.names?.[lang] === "string" && doc.names[lang].length > 0, `${file}: doc ${doc.id} missing name for ${lang}`);
      }
    }

    assert.ok(cl.letter_template, `${file}: letter_template required`);
    for (const lang of EXPECTED_LANGS) {
      assert.ok(typeof cl.titles?.[lang] === "string" && cl.titles[lang].length > 0, `${file}: missing title for ${lang}`);
      assert.ok(typeof cl.letter_template.subject?.[lang] === "string" && cl.letter_template.subject[lang].length > 0, `${file}: missing subject for ${lang}`);
      assert.ok(typeof cl.letter_template.body?.[lang] === "string" && cl.letter_template.body[lang].includes("{{applicant_name}}"), `${file}: body.${lang} must preserve {{applicant_name}}`);
      assert.ok(cl.letter_template.body[lang].includes("{{enclosed_docs}}"), `${file}: body.${lang} must include {{enclosed_docs}}`);
    }
  }

  assert.deepEqual(ids.sort(), EXPECTED_IDS);
});
