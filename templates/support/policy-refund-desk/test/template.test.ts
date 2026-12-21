import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const templateDir = resolve(here, "..");

test("template.json matches Geometer W1.2 metadata contract", () => {
  const tpl = JSON.parse(readFileSync(resolve(templateDir, "template.json"), "utf8"));
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "policy-refund-desk");
  assert.equal(tpl.setup, "builder");
  assert.deepEqual(tpl.accounts, ["payment"]);
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "refund-desk");
  assert.ok(existsSync(resolve(templateDir, tpl.settingsExample)));
});

test("example settings and referenced policy markdown documents exist and have valid windows", () => {
  const settings = JSON.parse(
    readFileSync(resolve(templateDir, "settings/acme-saas.example.json"), "utf8"),
  );
  assert.equal(settings.liveMoneyMovement, false, "default example must start in pilot review-only mode");
  assert.equal(settings.policies.length, 2);

  const [v1, v2] = settings.policies;
  assert.equal(v1.version, "v1-2026-10");
  assert.equal(v2.version, "v2-2026-11");
  assert.equal(v1.effective_to_ms, v2.effective_from_ms, "policy windows should join cleanly with no gap");
  assert.ok(v1.return_window_days > v2.return_window_days);
  assert.ok(v1.auto_cap_minor > v2.auto_cap_minor);

  for (const p of settings.policies) {
    const mdPath = resolve(templateDir, p.source_file);
    assert.ok(existsSync(mdPath), `missing policy file ${p.source_file}`);
    const body = readFileSync(mdPath, "utf8");
    assert.ok(body.includes(p.version), `${p.source_file} should mention ${p.version}`);
  }
});

test("required documentation and guide exist", () => {
  for (const rel of ["README.md", "Explanation.md", "Deferred.md", "sell/guide.en.md"]) {
    const p = resolve(templateDir, rel);
    assert.ok(existsSync(p), `missing ${rel}`);
    assert.ok(readFileSync(p, "utf8").trim().length > 200, `${rel} looks unexpectedly short`);
  }
});
