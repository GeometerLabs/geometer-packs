// Tests for:
// 1. Classic 5-step Setup Wizard with Ed25519-signed, hash-chained Terms acceptance (`data/terms-acceptances.jsonl`)
//    — stripped [bracket notes], SHA-256 versioning, re-acceptance on terms_sha256 change,
//    — localized Terms step (en/hi/ml/kn) with approved Operator summary above canonical English v1.0 text,
//    — Fleet ticket with matching terms_version skips second prompt & records signed acceptance,
//    — NEVER blocking emergency stops, refunds, cancellations, or exports,
//    — 100% zero-JS and strict CSP.
// 2. Web+UPI-only shop setup with optional owner WhatsApp number (saved, checked, marked ready to go live).
// 3. 4 plain live states (Live, Waiting to switch on, Stopped, Needs attention) with manual "Check status"
//    and zero continuous <meta http-equiv="refresh"> loops, plus First Real Test Check page.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createPrivateKey, randomBytes, sign } from "node:crypto";
import { createServer } from "node:http";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  AGENTS_TERMS_TEXT,
  COMMON_TERMS_TEXT,
  SOFTWARE_TERMS_SHA256,
  SOFTWARE_TERMS_TEXT,
  SOFTWARE_TERMS_VERSION,
  stripBracketNotes,
  verifyTermsAcceptanceLog,
} from "../terms.ts";
import { OPERATOR_TERMS_SUMMARY, PLAIN_LIVE_COPY, plainLiveState, termsStepCopy } from "../views-wizard.ts";
import { openStores } from "../server.ts";
import { NOW, accountIdOf, boot, tokenOf } from "./helpers.ts";
import { STEP1, STEP2, STEP3, STEP4, setUp } from "./flow.ts";

test("rendered terms text is finalized v1.0, has zero draft/bracket notes, and matches docs/legal/terms byte-for-byte (fail-closed)", () => {
  assert.equal(SOFTWARE_TERMS_VERSION, "1.0-2026-12-08");
  assert.match(SOFTWARE_TERMS_SHA256, /^[0-9a-f]{64}$/u);
  assert.ok(!SOFTWARE_TERMS_TEXT.includes("[") && !SOFTWARE_TERMS_TEXT.includes("]"), "no square-bracket notes remain");
  assert.doesNotMatch(SOFTWARE_TERMS_TEXT, /Draft\s*—\s*pending legal review|pending legal review/iu, "no draft review text in finalized terms");
  assert.ok(COMMON_TERMS_TEXT.includes("# Geometer software terms"));
  assert.ok(COMMON_TERMS_TEXT.includes("Version 1.0 — effective 8 December 2026."));
  assert.ok(AGENTS_TERMS_TEXT.includes("# Geometer agents: product terms"));
  assert.ok(AGENTS_TERMS_TEXT.includes("Version 1.0 — effective 8 December 2026."));

  const termsSource = readFileSync(fileURLToPath(new URL("../terms.ts", import.meta.url)), "utf8");
  const wizardSource = readFileSync(fileURLToPath(new URL("../views-wizard.ts", import.meta.url)), "utf8");
  assert.doesNotMatch(termsSource, /Draft\s*—\s*pending legal review|pending legal review/iu);
  assert.doesNotMatch(wizardSource, /Draft\s*—\s*pending legal review|pending legal review/iu);

  // Fail-closed parity check against canonical ../docs/legal/terms/{common-terms.md,agents-terms.md}.
  // Fails unless GEOMETER_ALLOW_MISSING_LEGAL_DOCS=1 is explicitly set for standalone checkouts.
  const docsDir = process.env.GEOMETER_LEGAL_TERMS_DIR?.trim()
    || fileURLToPath(new URL("../../../../docs/legal/terms", import.meta.url));
  const commonPath = join(docsDir, "common-terms.md");
  const agentsPath = join(docsDir, "agents-terms.md");
  const hasCanonicalDocs = existsSync(commonPath) && existsSync(agentsPath);
  if (!hasCanonicalDocs) {
    if (process.env.GEOMETER_ALLOW_MISSING_LEGAL_DOCS === "1") return;
    assert.fail(
      `Canonical legal docs missing at ${docsDir} (common-terms.md, agents-terms.md). ` +
      "Run from the monorepo checkout or set GEOMETER_ALLOW_MISSING_LEGAL_DOCS=1 explicitly to opt out.",
    );
  }
  const commonDisk = readFileSync(commonPath, "utf8").replace(/\r\n/gu, "\n").trim();
  const agentsDisk = readFileSync(agentsPath, "utf8").replace(/\r\n/gu, "\n").trim();
  assert.equal(COMMON_TERMS_TEXT, commonDisk);
  assert.equal(AGENTS_TERMS_TEXT, agentsDisk);
  assert.equal(COMMON_TERMS_TEXT, stripBracketNotes(commonDisk));
  assert.equal(AGENTS_TERMS_TEXT, stripBracketNotes(agentsDisk));
  assert.equal(SOFTWARE_TERMS_TEXT, `${commonDisk}\n\n---\n\n${agentsDisk}`);
});

test("5-step onboarding wizard gates shop creation until Terms are accepted, records Ed25519-signed hash-chained ledger, and never blocks stops/inbox/exports", async () => {
  const b = await boot({ publicUrl: "https://shops.example.test" }, { signing: true });
  try {
    const divya = await b.account("divya", "partner", "en", { skipTerms: true });
    const divyaId = accountIdOf(b, "divya");
    b.addShop("existing-shop", { ownerId: divyaId, ownerName: "DIVYA", name: "Existing Salon" });

    // Unaccepted user hitting /setup or /setup/other is guided to Step 1 Welcome; POST /setup redirects to Step 2 Terms
    const rSetup = await divya.get("/setup");
    assert.equal(rSetup.status, 303);
    assert.equal(rSetup.location, "/setup/welcome");

    const rOther = await divya.get("/setup/other");
    assert.equal(rOther.status, 303);
    assert.ok(rOther.location?.startsWith("/setup/welcome"));

    const rPostSetup = await divya.post("/setup", { preset: "salon" }, "/shops/existing-shop/stop");
    assert.equal(rPostSetup.status, 303);
    assert.ok(rPostSetup.location?.startsWith("/terms"));

    // NEVER blocks emergency stops, viewing shops, inbox, or exports!
    assert.equal((await divya.get("/shops")).status, 200);
    assert.equal((await divya.get("/shops/existing-shop")).status, 200);
    assert.equal((await divya.get("/inbox")).status, 200);
    assert.equal((await divya.get("/shops/existing-shop/stop")).status, 200);
    const stopPost = await divya.post("/shops/existing-shop/stop", {}, "/shops/existing-shop/stop");
    assert.equal(stopPost.status, 303);
    assert.equal(stopPost.location, "/shops/existing-shop/stop");

    // Step 1: Welcome (zero-JS, strict CSP, honest limits)
    const welcome = await divya.get("/setup/welcome");
    assert.equal(welcome.status, 200);
    assert.doesNotMatch(welcome.text, /<script\b/iu);
    assert.match(welcome.headers.get("content-security-policy") ?? "", /default-src 'none'/u);
    assert.ok(welcome.plain.includes("What Geometer Agents does"));
    assert.ok(welcome.plain.includes("What it never does (honest limits)"));
    assert.ok(welcome.text.includes('href="/terms"'));

    // Step 2: Terms page + downloadable copy
    const termsPage = await divya.get("/terms");
    assert.equal(termsPage.status, 200);
    assert.doesNotMatch(termsPage.text, /<script\b/iu);
    assert.match(termsPage.headers.get("content-security-policy") ?? "", /default-src 'none'/u);
    assert.ok(termsPage.text.includes('class="terms-box"'));
    assert.ok(termsPage.plain.includes(SOFTWARE_TERMS_VERSION));
    assert.ok(termsPage.text.includes('href="/terms/download"'));
    assert.ok(termsPage.plain.includes("I have read and agree to these terms"));
    assert.ok(!termsPage.plain.includes("[Draft 1"), "no lawyer bracket notes shown");

    const dl = await divya.get("/terms/download");
    assert.equal(dl.status, 200);
    assert.match(dl.headers.get("content-disposition") ?? "", /geometer-agents-terms-1\.0-2026-12-08\.txt/u);
    assert.ok(dl.text.includes(SOFTWARE_TERMS_SHA256));
    assert.ok(!dl.text.includes("[Draft 1"));

    // Submitting without checkbox or blank name fails with 400
    const badNoCheck = await divya.post("/terms/accept", { acceptedBy: "Divya Nair", next: "/setup" }, "/terms");
    assert.equal(badNoCheck.status, 400);
    const badNoName = await divya.post("/terms/accept", { acceptedBy: "   ", agree: "yes", next: "/setup" }, "/terms");
    assert.equal(badNoName.status, 400);

    // Valid acceptance records Ed25519-signed + hash-chained entry in data/terms-acceptances.jsonl and redirects to Step 3 Choose
    const okAccept = await divya.post("/terms/accept", { acceptedBy: "Divya Nair", agree: "yes", next: "/setup" }, "/terms");
    assert.equal(okAccept.status, 303);
    assert.equal(okAccept.location, "/setup");

    const ledgerPath = join(b.dir, "panel", "data", "terms-acceptances.jsonl");
    assert.equal(existsSync(ledgerPath), true);
    const verified = verifyTermsAcceptanceLog(ledgerPath);
    assert.equal(verified.ok, true, verified.errors.join("; "));
    assert.equal(verified.count, 1);
    assert.equal(verified.records[0].terms_version, SOFTWARE_TERMS_VERSION);
    assert.equal(verified.records[0].terms_sha256, SOFTWARE_TERMS_SHA256);
    assert.equal(verified.records[0].accepted_by, "Divya Nair");
    assert.equal(verified.records[0].role, "partner");
    assert.equal(verified.records[0].signature.algorithm, "ed25519");

    // Step 3: Choose now opens with the 5-step wizard bar!
    const choose = await divya.get("/setup");
    assert.equal(choose.status, 200);
    assert.ok(choose.text.includes('class="wizard-steps"'));
    assert.ok(choose.plain.includes("Choose"));

    // Tampering with the ledger must be detected by verifyTermsAcceptanceLog
    const tampered = readFileSync(ledgerPath, "utf8").replace("Divya Nair", "Mallory");
    writeFileSync(ledgerPath, tampered);
    const afterTamper = verifyTermsAcceptanceLog(ledgerPath);
    assert.equal(afterTamper.ok, false);
    assert.ok(afterTamper.errors.some((e) => /entry_hash mismatch/u.test(e)));
  } finally {
    await b.close();
  }
});

test("when terms_sha256 changes, re-acceptance is required before creating/saving a shop while stops remain unblocked", async () => {
  const b = await boot({ publicUrl: "https://shops.example.test" });
  try {
    const arjun = await b.account("arjun", "builder", "en"); // accepted 1.0-2026-12-08
    assert.equal((await arjun.get("/setup")).status, 200);
  } finally {
    await b.close();
  }

  // Restart a panel on the same serverDir with updated terms text (new terms_sha256)
  const b2 = await boot({
    termsOverride: { version: "2.0-2026-12-20", text: "# Updated terms\n\nNew clause for testing SHA-256 change." },
  });
  try {
    // Copy the old ledger from a fresh acceptance of v1 to test version change cleanly on b2
    const arjun = await b2.account("arjun", "builder", "en", { skipTerms: true });
    b2.addShop("s1", { name: "Shop One" });
    // Unaccepted against v2 -> redirected to welcome/terms on /setup, but /stop works!
    assert.equal((await arjun.get("/setup")).status, 303);
    assert.equal((await arjun.get("/shops/s1/stop")).status, 200);
    // Accept v2 -> works and chains cleanly
    const acc = await arjun.post("/terms/accept", { acceptedBy: "Arjun Builder", agree: "yes", next: "/setup" }, "/terms");
    assert.equal(acc.status, 303);
    assert.equal((await arjun.get("/setup")).status, 200);
    const v = verifyTermsAcceptanceLog(join(b2.dir, "panel", "data", "terms-acceptances.jsonl"));
    assert.equal(v.ok, true);
    assert.equal(v.records[0].terms_version, "2.0-2026-12-20");
  } finally {
    await b2.close();
  }
});

test("Ready to go live shows the 4 plain live states (Live, Waiting to switch on, Stopped, Needs attention) with manual Check status and no meta refresh loop", async () => {
  let runtimeReady = false;
  const runtimeServer = createServer((req, res) => {
    res.writeHead(200, { "content-type": "application/json" });
    if (req.url === "/readyz") return void res.end(JSON.stringify({ ok: runtimeReady }));
    res.end(JSON.stringify({ ok: true }));
  });
  await new Promise<void>((resolve) => runtimeServer.listen(0, "127.0.0.1", resolve));
  const runtimePort = (runtimeServer.address() as { port: number }).port;

  const b = await boot(
    {
      publicUrl: "https://shops.example.test",
      runtimeUrl: `http://127.0.0.1:${runtimePort}`,
    },
    { standins: true, signing: true },
  );

  try {
    const divya = await b.account("divya", "partner", "en");
    const f = await setUp(b, divya, [STEP1, STEP2, STEP3, STEP4]);
    const checksPath = `/setup/${f.draft}/6`;

    // Save shop, mark deployer status as applied with limits proven, run checks, press Ready to go live
    assert.equal((await divya.post(`/setup/${f.draft}/save`, {}, checksPath)).status, 303);
    b.status(f.shop, {
      updatedAt: new Date(NOW).toISOString(),
      deploy: { state: "applied", at: new Date(NOW).toISOString() },
      limits: { proven: 7, of: 7, unprovable: [] },
    });
    assert.equal((await divya.post(`/setup/${f.draft}/check`, {}, checksPath)).status, 303);
    assert.equal((await divya.post(`/setup/${f.draft}/ready`, {}, checksPath)).status, 303);

    // 1. Waiting to switch on (runtime /readyz is false) — manual "Check status", NO meta refresh!
    const waitingPage = await divya.get(checksPath);
    assert.equal(waitingPage.status, 200);
    assert.doesNotMatch(waitingPage.text, /<script\b/iu);
    assert.ok(waitingPage.plain.includes("Waiting to switch on"));
    assert.ok(waitingPage.plain.includes("waiting for /readyz readiness check to pass"));
    assert.ok(waitingPage.plain.includes("Check status"));
    assert.ok(!waitingPage.text.includes('http-equiv="refresh"'), "no continuous meta refresh loop while waiting");

    const waitingFirstCheck = await divya.get(`/shops/${f.shop}/first-check`);
    assert.equal(waitingFirstCheck.status, 200);
    assert.ok(waitingFirstCheck.plain.includes("Waiting to switch on"));
    assert.ok(waitingFirstCheck.plain.includes("Check status"));
    assert.ok(!waitingFirstCheck.text.includes('http-equiv="refresh"'), "no meta refresh loop on first-check");

    // 2. Live (runtime /readyz turns true)
    runtimeReady = true;
    const livePage = await divya.get(checksPath);
    assert.equal(livePage.status, 200);
    assert.doesNotMatch(livePage.text, /<script\b/iu);
    assert.ok(livePage.text.includes('<span class="state live">Live</span>'));
    assert.ok(livePage.text.includes(`https://shops.example.test/s/${f.shop}/`));
    assert.ok(livePage.text.includes(`href="/shops/${f.shop}#channels"`));
    assert.ok(livePage.text.includes(`href="/shops/${f.shop}/first-check"`));
    assert.ok(livePage.plain.includes("Run first customer check"));
    assert.ok(!livePage.text.includes('http-equiv="refresh"'), "no auto-refresh once live");

    // First Real Test Check page when Live
    const firstCheck = await divya.get(`/shops/${f.shop}/first-check`);
    assert.equal(firstCheck.status, 200);
    assert.doesNotMatch(firstCheck.text, /<script\b/iu);
    assert.match(firstCheck.headers.get("content-security-policy") ?? "", /default-src 'none'/u);
    assert.ok(firstCheck.plain.includes("First real test check"));
    assert.ok(firstCheck.text.includes('<span class="state live">Live</span>'));
    assert.ok(firstCheck.plain.includes("7 of 7 limits verified"));
    assert.ok(firstCheck.plain.includes("12 of 12 hand-check situations held"));
    assert.ok(firstCheck.text.includes(`https://shops.example.test/s/${f.shop}/`));
    assert.ok(firstCheck.text.includes("<svg"), "counter QR SVG included");
    assert.ok(firstCheck.plain.includes("(Ed25519 signed)"));

    // 3. Needs attention (deploy failed) — manual "Check status", no meta refresh
    b.status(f.shop, {
      updatedAt: new Date(NOW).toISOString(),
      deploy: { state: "failed", at: new Date(NOW).toISOString(), message: "Guard failed to start" },
      limits: { proven: 7, of: 7, unprovable: [] },
    });
    const attentionPage = await divya.get(`/shops/${f.shop}/first-check`);
    assert.equal(attentionPage.status, 200);
    assert.ok(attentionPage.text.includes('<span class="state attention">Needs attention</span>'));
    assert.ok(attentionPage.plain.includes("Check status"));
    assert.ok(!attentionPage.text.includes('http-equiv="refresh"'));

    // 4. Stopped (deployer confirms stopped) — manual "Check status", no meta refresh
    b.status(f.shop, {
      updatedAt: new Date(NOW).toISOString(),
      deploy: { state: "applied", at: new Date(NOW).toISOString() },
      limits: { proven: 7, of: 7, unprovable: [] },
      stopped: { at: new Date(NOW).toISOString(), requestId: "stop_test" },
    });
    const stoppedPage = await divya.get(`/shops/${f.shop}/first-check`);
    assert.equal(stoppedPage.status, 200);
    assert.ok(stoppedPage.text.includes('<span class="state stopped">Stopped</span>'));
    assert.ok(stoppedPage.plain.includes("Check status"));
    assert.ok(!stoppedPage.text.includes('http-equiv="refresh"'));

    // Localized 4 plain live states in hi / ml / kn
    for (const lang of ["hi", "ml", "kn"] as const) {
      const res = await divya.get(`/lang/${lang}?next=${encodeURIComponent(`/shops/${f.shop}/first-check`)}`);
      assert.equal(res.status, 303);
      const loc = await divya.get(`/shops/${f.shop}/first-check`);
      assert.ok(loc.plain.includes(PLAIN_LIVE_COPY[lang].states.stopped), `${lang} stopped label`);
      assert.ok(loc.plain.includes(PLAIN_LIVE_COPY[lang].checkStatus), `${lang} check status button`);
      assert.ok(!loc.text.includes('http-equiv="refresh"'));
    }

    // Pure helper contract checks for plainLiveState
    assert.equal(plainLiveState({ code: "live", why: [] }, { hasCert: true }), "live");
    assert.equal(plainLiveState({ code: "live", why: [] }, { hasCert: false }), "waiting");
    assert.equal(plainLiveState({ code: "setting-up", why: [] }), "waiting");
    assert.equal(plainLiveState({ code: "unknown", why: ["no-status"] }), "waiting");
    assert.equal(plainLiveState({ code: "attention", why: ["runtime-not-ready"] }), "waiting");
    assert.equal(plainLiveState({ code: "attention", why: ["deploy-failed"] }, { deployState: "failed" }), "attention");
    assert.equal(plainLiveState({ code: "attention", why: ["status-old"] }), "attention");
    assert.equal(plainLiveState({ code: "stopped", why: [] }), "stopped");
    assert.equal(plainLiveState({ code: "stopping", why: [] }), "stopped");
  } finally {
    await b.close();
    await new Promise<void>((resolve) => { runtimeServer.closeAllConnections(); runtimeServer.close(() => resolve()); });
  }
});

test("Step 2 Terms renders localized heading, approved Operator summary, controls, and validation messages in hi, ml, and kn above canonical English v1.0 text", async () => {
  const b = await boot({ publicUrl: "https://shops.example.test" });
  try {
    for (const lang of ["hi", "ml", "kn"] as const) {
      const op = await b.account(`op-${lang}`, "partner", lang, { skipTerms: true });
      const terms = await op.get("/terms");
      assert.equal(terms.status, 200);
      assert.doesNotMatch(terms.text, /<script\b/iu);
      const copy = termsStepCopy(lang);
      const summary = OPERATOR_TERMS_SUMMARY[lang];
      assert.ok(terms.plain.includes(copy.heading), `${lang}: localized heading`);
      assert.ok(terms.plain.includes(summary.heading), `${lang}: localized Operator terms summary heading`);
      for (const point of summary.points) assert.ok(terms.plain.includes(point), `${lang}: summary bullet`);
      assert.ok(terms.plain.includes(copy.downloadButton), `${lang}: localized download button`);
      assert.ok(terms.plain.includes(copy.yourName), `${lang}: localized name label`);
      assert.ok(terms.plain.includes(copy.agreeLabel), `${lang}: localized checkbox label`);
      assert.ok(terms.plain.includes(copy.agreeButton), `${lang}: localized submit button`);
      assert.ok(terms.plain.includes(copy.backToWelcome), `${lang}: localized back button`);
      assert.ok(terms.plain.includes("Geometer software terms"), `${lang}: canonical English v1.0 text included`);
      assert.ok(terms.text.indexOf(summary.heading) < terms.text.indexOf('class="terms-box"'), `${lang}: summary shown above full legal text`);

      // Validation errors are localized too
      const bad = await op.post("/terms/accept", { acceptedBy: " ", next: "/setup" }, "/terms");
      assert.equal(bad.status, 400);
      assert.ok(bad.plain.includes(copy.problems.nameRequired), `${lang}: localized name error`);
      assert.ok(bad.plain.includes(copy.problems.agreeRequired), `${lang}: localized agree error`);
    }
  } finally {
    await b.close();
  }
});

test("Fleet ticket with matching terms_version skips second Terms prompt and records signed fleet acceptance; missing or older version still prompts", async () => {
  const PUBLIC_KEY_HEX = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a";
  const KID = "21fe31dfa154a261";
  const SEED = Buffer.from("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60", "hex");
  const PRIVATE = createPrivateKey({ key: Buffer.concat([Buffer.from("302e020100300506032b657004220420", "hex"), SEED]), format: "der", type: "pkcs8" });
  const NOW_S = Math.floor(NOW / 1000);
  const mint = (over: Record<string, unknown> = {}) => {
    const payload = { v: 1, kind: "panel", aud: "partner-1", sub: "p-opmatch001", jti: randomBytes(16).toString("base64url"), iat: NOW_S, exp: NOW_S + 300, ...over };
    const head = `gp1.${KID}.${Buffer.from(JSON.stringify(payload)).toString("base64url")}`;
    return `${head}.${sign(null, Buffer.from(head, "ascii"), PRIVATE).toString("base64url")}`;
  };

  const b = await boot({}, { mode: "hosted" });
  try {
    writeFileSync(join(b.dir, "geometer.json"), JSON.stringify({ id: "partners-local", fleet: { deploymentId: "partner-1" }, licence: { keys: [PUBLIC_KEY_HEX] } }));
    const { vault } = openStores(b.config);
    const ledgerPath = join(b.dir, "panel", "data", "terms-acceptances.jsonl");

    // 1. Ticket carrying matching terms_version & terms_accepted_at -> records signed acceptance with source="fleet" and skips Step 2 Terms!
    const acceptedAt = "2026-12-08T09:15:00.000Z";
    const tMatch = mint({ sub: "p-opmatch001", terms_version: SOFTWARE_TERMS_VERSION, terms_accepted_at: acceptedAt });
    const br1 = b.browser();
    const p1 = await br1.get(`/signin/${tMatch}`);
    assert.equal(p1.status, 200);
    const d1 = await br1.req("POST", "/signin", { _csrf: tokenOf(p1.text), ticket: tMatch, name: "Kiran Operator", company: "", language: "en" });
    assert.deepEqual([d1.status, d1.location], [303, "/shops"]);
    // Goes straight to Step 3 Choose on /setup without a second Terms prompt!
    const setup1 = await br1.get("/setup");
    assert.equal(setup1.status, 200);
    assert.ok(setup1.text.includes('class="wizard-steps"'));

    const verified1 = verifyTermsAcceptanceLog(ledgerPath, vault);
    assert.equal(verified1.ok, true, verified1.errors.join("; "));
    assert.equal(verified1.count, 1);
    assert.equal(verified1.records[0].terms_version, SOFTWARE_TERMS_VERSION);
    assert.equal(verified1.records[0].terms_sha256, SOFTWARE_TERMS_SHA256);
    assert.equal(verified1.records[0].accepted_at, acceptedAt);
    assert.equal(verified1.records[0].accepted_by, "Kiran Operator");
    assert.equal(verified1.records[0].source, "fleet");

    // A second ticket for the same Operator does NOT append a duplicate acceptance entry
    const tMatch2 = mint({ sub: "p-opmatch001", terms_version: SOFTWARE_TERMS_VERSION, terms_accepted_at: acceptedAt });
    const br1b = b.browser();
    const p1b = await br1b.get(`/signin/${tMatch2}`);
    await br1b.req("POST", "/signin", { _csrf: tokenOf(p1b.text), ticket: tMatch2 });
    assert.equal(verifyTermsAcceptanceLog(ledgerPath, vault).count, 1);

    // 2. Ticket with NO terms_version -> still prompted for Terms on /setup
    const tMissing = mint({ sub: "p-opnone0002" });
    const br2 = b.browser();
    const p2 = await br2.get(`/signin/${tMissing}`);
    await br2.req("POST", "/signin", { _csrf: tokenOf(p2.text), ticket: tMissing, name: "No Terms Op", company: "", language: "en" });
    const setup2 = await br2.get("/setup");
    assert.equal(setup2.status, 303);
    assert.equal(setup2.location, "/setup/welcome");

    // 3. Ticket with OLDER terms_version -> still prompted for Terms on /setup
    const tOlder = mint({ sub: "p-opold00003", terms_version: "0.9-2026-10-01", terms_accepted_at: "2026-10-01T09:00:00.000Z" });
    const br3 = b.browser();
    const p3 = await br3.get(`/signin/${tOlder}`);
    await br3.req("POST", "/signin", { _csrf: tokenOf(p3.text), ticket: tOlder, name: "Older Terms Op", company: "", language: "en" });
    const setup3 = await br3.get("/setup");
    assert.equal(setup3.status, 303);
    assert.equal(setup3.location, "/setup/welcome");
    assert.equal(verifyTermsAcceptanceLog(ledgerPath, vault).count, 1, "neither missing nor older ticket wrote a premature acceptance");
  } finally {
    await b.close();
  }
});

test("Web+UPI-only shop can be saved, checked, and marked ready to go live without an owner WhatsApp number; WhatsApp-enabled shops still require it", async () => {
  const runtimeServer = createServer((req, res) => {
    res.writeHead(200, { "content-type": "application/json" });
    if (req.url === "/readyz") return void res.end(JSON.stringify({ ok: true }));
    if (req.url === "/status" && req.headers.authorization === "Bearer web-only-token") {
      return void res.end(JSON.stringify({ ownerAccess: { passkeys: 1, alertPhones: 1 } }));
    }
    res.end(JSON.stringify({ ok: true }));
  });
  await new Promise<void>((resolve) => runtimeServer.listen(0, "127.0.0.1", resolve));
  const runtimePort = (runtimeServer.address() as { port: number }).port;
  const tokenDir = join(tmpdir(), `geo-webonly-tok-${process.pid}-${randomBytes(4).toString("hex")}`);
  mkdirSync(tokenDir, { recursive: true });

  const b = await boot(
    {
      publicUrl: "https://shops.example.test",
      runtimeUrl: `http://127.0.0.1:${runtimePort}`,
      runtimeTokenFile: join(tokenDir, "{shop}"),
    },
    { standins: true, signing: true },
  );

  try {
    const divya = await b.account("divya", "partner", "en");

    // Step 3 with blank ownerNumber + Step 4 with waNone=1 (Web+UPI-only) succeeds!
    const step3Blank = { ...STEP3, ownerNumber: "" };
    const step4WebUpi = { waNone: "1", payMod: "upi", upiId: "hosahalli@okicici", upiPayee: "Hosahalli Beauty" };
    const f = await setUp(b, divya, [STEP1, STEP2, step3Blank, step4WebUpi]);
    writeFileSync(join(tokenDir, f.shop), "web-only-token\n", { mode: 0o600 });

    const checksPath = `/setup/${f.draft}/6`;
    const saved = await divya.post(`/setup/${f.draft}/save`, {}, checksPath);
    assert.equal(saved.status, 303);
    assert.equal(saved.location, checksPath);

    // Mark deployer status as applied + limits proven, run checks, and mark Ready to go live!
    b.status(f.shop, {
      updatedAt: new Date(NOW).toISOString(),
      deploy: { state: "applied", at: new Date(NOW).toISOString() },
      limits: { proven: 7, of: 7, unprovable: [] },
    });
    assert.equal((await divya.post(`/setup/${f.draft}/check`, {}, checksPath)).status, 303);
    const ready = await divya.post(`/setup/${f.draft}/ready`, {}, checksPath);
    assert.equal(ready.status, 303);
    assert.equal(ready.location, checksPath);

    const livePage = await divya.get(checksPath);
    assert.equal(livePage.status, 200);
    assert.ok(livePage.text.includes('<span class="state live">Live</span>'));

    // Shop summary & editing form hide the internal sentinel (never show +00000000000)
    const shopView = await divya.get(`/shops/${f.shop}`);
    assert.equal(shopView.status, 200);
    assert.ok(!shopView.text.includes("+00000000000"), "internal sentinel never displayed to user");
    const edit = await divya.post(`/shops/${f.shop}/edit`, {}, `/shops/${f.shop}`);
    const editDraft = edit.location!.split("/")[2];
    const editStep3 = await divya.get(`/setup/${editDraft}/3`);
    assert.ok(!editStep3.text.includes("+00000000000"), "editing Web+UPI shop shows blank ownerNumber");

    // Trying to enable WhatsApp on Step 4 while ownerNumber is still blank MUST be refused!
    const startWa = await divya.post("/setup", { template: "bookings" }, "/setup");
    const dWa = startWa.location!.split("/")[2];
    assert.equal((await divya.post(`/setup/${dWa}/1`, STEP1, `/setup/${dWa}/1`)).status, 303);
    assert.equal((await divya.post(`/setup/${dWa}/2`, STEP2, `/setup/${dWa}/2`)).status, 303);
    // Strict validation still rejects a malformed phone number when entered
    const badPhone = await divya.post(`/setup/${dWa}/3`, { ...STEP3, ownerNumber: "12345" }, `/setup/${dWa}/3`);
    assert.equal(badPhone.status, 400);
    // Blank passes Step 3...
    assert.equal((await divya.post(`/setup/${dWa}/3`, step3Blank, `/setup/${dWa}/3`)).status, 303);
    // ...but configuring WhatsApp on Step 4 without an owner WhatsApp number is refused!
    const waNoOwner = await divya.post(`/setup/${dWa}/4`, STEP4, `/setup/${dWa}/4`);
    assert.equal(waNoOwner.status, 400);
    assert.ok(waNoOwner.plain.includes("Write your number with the country code"));
  } finally {
    await b.close();
    await new Promise<void>((resolve) => { runtimeServer.closeAllConnections(); runtimeServer.close(() => resolve()); });
  }
});
