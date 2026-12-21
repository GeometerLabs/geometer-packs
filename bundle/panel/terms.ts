// Two terms modules live here:
// 1. Software & product terms for Operators and Builders (1.0-2026-12-08): combined common-terms.md + agents-terms.md
//    with all [square bracket] lawyer/owner notes stripped, versioned with SHA-256, and recorded as an Ed25519-signed,
//    hash-chained JSONL ledger inside the panel's persistent data folder (`data/terms-acceptances.jsonl`). Zero JavaScript.
// 2. B72 (12 Nov 2026): shop terms agreed on WhatsApp by a shop owner (`createTerms`, `termsOn`), off unless
//    geometer.json sets `"panel": {"termsOnWhatsapp": true}`.
import { appendFileSync, chmodSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { createHash, createPrivateKey, createPublicKey, generateKeyPairSync, randomBytes, sign, verify } from "node:crypto";
import type { KeyObject } from "node:crypto";
import { dirname, join, resolve } from "node:path";
import { personLabel } from "../../modules/record/fingerprint.ts";
import { canonicalJson } from "../../modules/record/record.ts";
import { keyIdOf, publicKeyHex } from "../../modules/report/sign.ts";
import type { Signature } from "../../modules/report/sign.ts";
import { TERMS_AGREED_ACTION, TERMS_SENT_ACTION, TERMS_VERSION, readTermsFile, termsDigest, termsText } from "../../modules/terms/terms.ts";
import type { TermsFile } from "../../modules/terms/terms.ts";
import { termsSourceFile, readShopTerms } from "../lib/terms.ts";
import { writeAtomic } from "../lib/util.ts";
import { readExport } from "./activity.ts";
import type { MadePaper } from "./papers.ts";
import type { Shops } from "./shops.ts";
import { plainVault } from "./vault.ts";
import type { Vault } from "./vault.ts";

// ---- 1. Software & product terms (Operator / Builder onboarding) ------------------------------------------------------------------------

export const SOFTWARE_TERMS_VERSION = "1.0-2026-12-08";
export const TERMS_ACCEPTANCE_PREFIX = "geo-terms-acceptance/1\n";
const GENESIS_HASH = `sha256:${"0".repeat(64)}`;

/** Strip all [square bracket] lawyer/owner notes cleanly from markdown terms text. */
export function stripBracketNotes(markdown: string): string {
  const withoutNotes = markdown
    .replace(/\r\n/gu, "\n")
    .replace(/\n\n[ \t]*\[[^\]]*\]\n(?=- )/gu, "\n")
    .replace(/[ \t]*\[[^\]]*\]/gu, "");
  return withoutNotes
    .split("\n")
    .map((line) => line.replace(/[ \t]+$/u, ""))
    .join("\n")
    .replace(/\n{3,}/gu, "\n\n")
    .trim();
}

// BEGIN GENERATED TERMS (scripts/sync-terms.py)
const RAW_COMMON_TERMS = `# Geometer software terms

Version 1.0 — effective 8 December 2026.

These terms apply when you install or use Geometer software: Geometer agents, memory, trust, commerce, markets or
quantum. Each product also has its own terms, which the setup wizard shows after these. Please read both. Where a
product's terms differ from these, the product's terms apply.

## Who we are

Geometer is run by Naval Tharun, an individual, until Geometer's company is registered. When it is, these terms move to
the company, and we will tell you before they do. "We" and "us" mean Geometer. "You" means the person who accepts these
terms, and the business they accept them for.

## Accepting these terms

You accept these terms when you tick "I agree" in the setup wizard or the installer, or when you use the software. If you
accept for a business, you confirm that you may do so for it. You must be 18 or older.

If you have a signed agreement with us for a product, such as an order form or an enterprise agreement, that agreement
applies where it differs from these terms.

## Your licence

- While these terms apply and any fee due is paid, you may install and run the software for your own business, on
  computers you control, within what your plan, order form or licence file allows.
- The licence is not exclusive, and you may not transfer it without our written permission.
- You may make copies for backup, testing and recovery.

## What you must not do

- Remove, bypass or switch off the software's limits, checks or licence checks.
- Copy, sell, rent or share the software, except as these terms allow.
- Take the software apart to find its source code, except where the law gives you that right and it cannot be limited.
- Use the software to break a law, to harm others, or to reach systems or data you have no right to reach.
- Use our names, logos or badges to suggest that we checked or approved something we did not.

## Open-source parts

Some parts are open source, such as the checkers that verify signed records and some command-line tools, under the
Apache-2.0 licence. Their own licence applies to them, and these terms do not limit it. The software also includes
open-source libraries made by others, under their own licences. A list of them comes with the software.

## Your data

- Your data stays yours. These terms give us no rights to it.
- Unless a product's terms say otherwise, the software runs on computers you control and sends your business data
  nowhere. Each product's terms list exactly what the software sends to us, if anything.
- You decide what personal data goes into the software and why. Under India's Digital Personal Data Protection Act
  2023, and similar laws in other countries, you are the data fiduciary (or controller) for that data. You give people
  the notices, and get the consents, that the law requires.
- If you give our staff access to your systems for support, we use that access only to help you, only as you instruct,
  and we keep what we see confidential.
- We never sell personal data, never use it for advertising, and never use your data to train AI models.

## Services run by others

The software can connect to services that other companies run, such as AI model providers, payment providers, brokers,
online stores, cloud providers and messaging apps. Their own terms and charges apply to your use of them. We are not
responsible for what those services do, or for their outages.

## What the software does, and what it does not do

- The software checks what it is set to check. Its records, reports and receipts say what was checked and what was
  not.
- It does not make every result right. AI can be wrong, and a check covers only the rules and cases it lists.
- You decide the limits, rules and settings. Review what the software drafts or proposes before you confirm it. Default
  settings are generic starting values, not chosen for your business.
- Keep your own backups, and keep your keys, passwords and recovery kits private and backed up. Where a product
  says that only you hold a key, we cannot recover what that key protects.
- Some features are marked as preview. They may change, and they are not yet meant for critical use.

## Fees

Free parts are free. For paid parts, the fee is on the product's pricing page or in your order form. Fees are before GST
and other taxes. If a fee is not paid, the product's terms say what keeps working. The software never stops you from
reading or exporting your own records.

## Updates and support

We may release updates that fix problems or change features. If an update changes what the software sends to us, we tell
you before you install it. Support is as described on the product's page or in your order form.

## Ending these terms

- You can stop using the software at any time.
- We may end your licence if you break these terms, after we tell you why and give you a fair time to fix it. For fraud
  or harm to others, we may end it at once.
- When these terms end, stop using the software. Your data and records stay yours, and the open-source checkers keep
  working on them.

## No other promises

Apart from what these terms and the product's terms say, the software is provided "as is". To the extent the law allows,
we make no other promise about it, including that it suits a particular purpose or that it will never fail. Nothing here
takes away a right that the law does not allow to be taken away.

## Responsibility for losses

- We are not responsible for indirect losses, such as lost revenue, lost business, lost data or harm to reputation.
- For paid use, our total responsibility for all claims about a product is limited to the fees you paid us for that
  product in the three months before the claim.
- For free use, we are not responsible for any losses, as far as the law allows. Free use includes free plans,
  evaluation licences and the open-source parts.
- Nothing here limits responsibility for fraud, or any responsibility that the law does not allow to be limited.

## Confidential information

Each of us keeps the other's non-public information confidential, uses it only for this relationship, and shares it only
with people who need it and keep it confidential too. This does not cover information that is public, that the other
already had, or that the law requires us to share.

## Changes to these terms

We will tell you at least 30 days before a change that affects you, in the software or by email. The new version shows in
the setup wizard, and you accept it there. If you do not agree, you can stop using the software before the change
applies.

## Law and disputes

These terms are governed by the laws of India. Please write to us first, so that we can try to settle it together. If we
cannot, the courts at Bengaluru decide.

## Contact

Write to hello@geometer.dev, or by post to Geometer, WeWork Prestige Central, Infantry Rd, Bengaluru, Karnataka 560001.
Our grievance officer is Naval Tharun, at the same addresses. We reply within 30 days.`;

const RAW_AGENTS_TERMS = `# Geometer agents: product terms

Version 1.0 — effective 8 December 2026.

These terms add to the Geometer software terms. They cover the software you set up shops with: the Operator panel, the
server bundle a builder installs, the Guard container image and the Geometer app. Running a shop live is also a paid
service, and the Terms of service at geometer.dev/terms, the privacy policy at geometer.dev/privacy and the prices at
geometer.dev/pricing apply to it too.

## Who sets up a shop

- A builder runs agents on their own server, with their own AI key and WhatsApp account.
- An Operator sets up and looks after shops on Geometer's Operator server.
- In both cases the shop is your client. You bill the shop, and we bill you. We never take a shop you set up as our own
  direct customer.

## What you confirm for each shop

- You set the shop up with the shop owner's permission, and the owner agrees to its prices, deposits, refund limit and
  hours before it goes live.
- The shop's details are true. Its name, prices, UPI ID and payment account belong to the shop.
- The owner knows that an AI agent answers customers for the shop, and that the owner approves anything above the
  shop's limits.
- The shop tells its customers how their data is used, and gets their consent where the law requires it.
- The shop does not use the agent for lending, chit funds, betting or anything else that needs a licence it does not
  hold.

## Guard

Guard holds the shop's keys and checks every action against the shop's limits before the action happens. Do not patch,
bypass or remove Guard, and do not run an agent around it. An agent that runs without Guard is not covered by these
terms, and its actions are not in the shop's reports or certificates.

## Money

Geometer never receives or holds the money of shops or their customers. Payments go straight to the shop's own account,
through the shop's own payment provider. Refunds owed to customers come from the shop, and the agent helps the shop make
them. What you charge a shop, including any setup fee, is agreed between you and the shop.

## AI answers

The agent uses an AI model to read and answer messages. AI can misread a message or give a wrong answer. Guard limits
what the agent can do with money and bookings, the owner approves anything above the limits, and the owner can stop the
agent at any time with the stop button.

## What the software sends to Geometer

- Each running shop sends a short status every minute: whether its agent and Guard are up, and counts such as steps and
  errors. It never contains phone numbers, email addresses or message text. We use it to send alerts and to count shops
  for billing.
- A builder's server renews its signed licence with us by sending its licence ID, plan, software version and active
  shop count. It never sends shop customer messages, phone numbers or payment keys.
- For shops on Geometer's Operator server, we hold the shop's data on the shop's behalf and use it only to run the
  shop's agent.

The privacy policy at geometer.dev/privacy says how long we keep each of these.

## Papers and the list of signers

Monthly reports and certificates carry a QR code and a link to geometer.dev/verify, where anyone can check that a paper
is genuine. Geometer keeps a public list of the keys that sign papers and who holds each key. Your name shows on the list
by default. You can ask to be shown only as "a Geometer builder" or "a Geometer Operator" by writing to
hello@geometer.dev.

## The open templates

The agent templates, modules and language packs are open source under the Apache-2.0 licence, in the public agents
repository. Their licence applies to them. Guard, the fleet service and Geometer's other services stay ours.

## Fees

A builder pays a monthly licence for each live client business. An Operator pays a monthly plan for each live shop. A shop
or client business counts for a month when its agent ran live on 15 or more days of that month. The prices are on
geometer.dev/pricing. A late payment never switches a shop off without warning, and never blocks money owed to a shop's
customer. The steps are in the Terms of service at geometer.dev/terms.`;
// END GENERATED TERMS (scripts/sync-terms.py)

export const COMMON_TERMS_TEXT = stripBracketNotes(RAW_COMMON_TERMS);
export const AGENTS_TERMS_TEXT = stripBracketNotes(RAW_AGENTS_TERMS);
export const SOFTWARE_TERMS_TEXT = `${COMMON_TERMS_TEXT}\n\n---\n\n${AGENTS_TERMS_TEXT}`;
export const SOFTWARE_TERMS_SHA256 = createHash("sha256").update(SOFTWARE_TERMS_TEXT, "utf8").digest("hex");

export interface TermsDocument {
  version: string;
  sha256: string;
  text: string;
  filename: string;
}

export function softwareTermsDocument(override?: { version: string; text: string }): TermsDocument {
  const version = override?.version ?? SOFTWARE_TERMS_VERSION;
  const text = override ? stripBracketNotes(override.text) : SOFTWARE_TERMS_TEXT;
  const sha256 = createHash("sha256").update(text, "utf8").digest("hex");
  return { version, sha256, text, filename: `geometer-agents-terms-${version}.txt` };
}

export interface TermsAcceptancePayload {
  schema: 1;
  seq: number;
  prev_hash: string;
  terms_version: string;
  terms_sha256: string;
  accepted_at: string;
  account: string;
  handle: string;
  role: "builder" | "partner";
  accepted_by: string;
  source?: "panel" | "fleet";
}

export interface TermsAcceptanceRecord extends TermsAcceptancePayload {
  entry_hash: string;
  signature: Signature;
}

const sha256Hex = (data: string | Buffer): string => createHash("sha256").update(data).digest("hex");

const ED25519_PKCS8_PREFIX = Buffer.from("302e020100300506032b657004220420", "hex");

function loadOrCreateTermsSigningKey(panelDir: string, vault: Vault, externalKey?: KeyObject): KeyObject {
  if (externalKey) return externalKey;
  // When the panel has a data key (hosted mode), derive the Ed25519 key from it so zero unsealed key files live inside panel/.
  const derived = vault.derive("terms-signing");
  if (derived && derived.length === 32) {
    return createPrivateKey({ key: Buffer.concat([ED25519_PKCS8_PREFIX, derived]), format: "der", type: "pkcs8" });
  }
  const keyPath = join(panelDir, "terms-signing-key.pem");
  if (existsSync(keyPath)) {
    const key = createPrivateKey(readFileSync(keyPath));
    if (key.asymmetricKeyType === "ed25519") return key;
  }
  mkdirSync(panelDir, { recursive: true, mode: 0o700 });
  const { privateKey } = generateKeyPairSync("ed25519");
  writeFileSync(keyPath, privateKey.export({ type: "pkcs8", format: "pem" }), { mode: 0o600 });
  chmodSync(keyPath, 0o600);
  return privateKey;
}

function signPayload(payload: TermsAcceptancePayload, key: KeyObject): { entry_hash: string; signature: Signature } {
  const canonical = canonicalJson(payload);
  const entry_hash = `sha256:${sha256Hex(canonical)}`;
  const publicKey = publicKeyHex(key);
  const value = sign(null, Buffer.from(TERMS_ACCEPTANCE_PREFIX + canonical, "utf8"), key).toString("hex");
  return {
    entry_hash,
    signature: { algorithm: "ed25519", keyId: keyIdOf(publicKey), publicKey, value },
  };
}

function publicKeyFromHex(hex: string): KeyObject {
  return createPublicKey({
    key: { kty: "OKP", crv: "Ed25519", x: Buffer.from(hex, "hex").toString("base64url") },
    format: "jwk",
  });
}

const TERMS_LEDGER_AAD = "terms-acceptances.jsonl";

/** Verify the entire Ed25519-signed and hash-chained `terms-acceptances.jsonl` ledger (plain or vault-sealed). */
export function verifyTermsAcceptanceLog(filePath: string, vault: Vault = plainVault): { ok: boolean; count: number; errors: string[]; records: TermsAcceptanceRecord[] } {
  if (!existsSync(filePath)) return { ok: true, count: 0, errors: [], records: [] };
  const onDisk = readFileSync(filePath, "utf8");
  const raw = (vault.encrypted ? vault.open(onDisk, TERMS_LEDGER_AAD) : onDisk).trim();
  if (raw === "") return { ok: true, count: 0, errors: [], records: [] };
  const lines = raw.split("\n");
  const errors: string[] = [];
  const records: TermsAcceptanceRecord[] = [];
  let expectedPrev = GENESIS_HASH;

  lines.forEach((line, idx) => {
    const lineNo = idx + 1;
    let parsed: TermsAcceptanceRecord;
    try {
      parsed = JSON.parse(line) as TermsAcceptanceRecord;
    } catch {
      errors.push(`line ${lineNo}: invalid JSON`);
      return;
    }
    if (parsed.schema !== 1 || parsed.seq !== lineNo) {
      errors.push(`line ${lineNo}: unexpected schema or seq (${String(parsed.seq)})`);
      return;
    }
    if (parsed.prev_hash !== expectedPrev) {
      errors.push(`line ${lineNo}: broken hash chain (expected prev_hash ${expectedPrev})`);
      return;
    }
    if (parsed.source !== undefined && parsed.source !== "panel" && parsed.source !== "fleet") {
      errors.push(`line ${lineNo}: unexpected source (${String(parsed.source)})`);
      return;
    }
    const payload: TermsAcceptancePayload = {
      schema: 1,
      seq: parsed.seq,
      prev_hash: parsed.prev_hash,
      terms_version: parsed.terms_version,
      terms_sha256: parsed.terms_sha256,
      accepted_at: parsed.accepted_at,
      account: parsed.account,
      handle: parsed.handle,
      role: parsed.role,
      accepted_by: parsed.accepted_by,
      ...(parsed.source ? { source: parsed.source } : {}),
    };
    const canonical = canonicalJson(payload);
    const expectedHash = `sha256:${sha256Hex(canonical)}`;
    if (parsed.entry_hash !== expectedHash) {
      errors.push(`line ${lineNo}: entry_hash mismatch (record modified)`);
      return;
    }
    const sig = parsed.signature;
    if (!sig || sig.algorithm !== "ed25519" || !/^[0-9a-f]{64}$/u.test(sig.publicKey) || !/^[0-9a-f]{128}$/u.test(sig.value)) {
      errors.push(`line ${lineNo}: missing or malformed Ed25519 signature`);
      return;
    }
    if (sig.keyId !== keyIdOf(sig.publicKey)) {
      errors.push(`line ${lineNo}: signature keyId does not match publicKey`);
      return;
    }
    const sigOk = verify(
      null,
      Buffer.from(TERMS_ACCEPTANCE_PREFIX + canonical, "utf8"),
      publicKeyFromHex(sig.publicKey),
      Buffer.from(sig.value, "hex"),
    );
    if (!sigOk) {
      errors.push(`line ${lineNo}: Ed25519 signature verification failed`);
      return;
    }
    expectedPrev = parsed.entry_hash;
    records.push(parsed);
  });

  return { ok: errors.length === 0, count: records.length, errors, records };
}

export function createTermsAcceptances(o: {
  dataDir: string;
  panelDir: string;
  vault?: Vault;
  signingKey?: KeyObject;
  now?: () => number;
  override?: { version: string; text: string };
}) {
  const filePath = join(o.dataDir, "terms-acceptances.jsonl");
  const vault = o.vault ?? plainVault;
  const doc = softwareTermsDocument(o.override);
  const now = o.now ?? Date.now;
  let cachedKey: KeyObject | undefined;
  const key = () => (cachedKey ??= loadOrCreateTermsSigningKey(o.panelDir, vault, o.signingKey));

  function readAll(): TermsAcceptanceRecord[] {
    const v = verifyTermsAcceptanceLog(filePath, vault);
    return v.records;
  }

  return {
    filePath,
    document: doc,
    verify: () => verifyTermsAcceptanceLog(filePath, vault),
    latestFor(accountId: string): TermsAcceptanceRecord | undefined {
      const all = readAll();
      for (let i = all.length - 1; i >= 0; i--) {
        if (all[i].account === accountId) return all[i];
      }
      return undefined;
    },
    hasAccepted(accountId: string): boolean {
      const latest = this.latestFor(accountId);
      return Boolean(latest && latest.terms_sha256 === doc.sha256);
    },
    record(input: { accountId: string; handle: string; role: "builder" | "partner"; acceptedBy: string; acceptedAt?: string; source?: "panel" | "fleet" }): TermsAcceptanceRecord {
      const acceptedBy = input.acceptedBy.replace(/\s+/gu, " ").trim().slice(0, 120);
      if (acceptedBy === "") throw new Error("Your name is required to record terms acceptance.");
      const existing = readAll();
      const last = existing.at(-1);
      const acceptedAt = input.acceptedAt && Number.isFinite(Date.parse(input.acceptedAt))
        ? new Date(Date.parse(input.acceptedAt)).toISOString()
        : new Date(now()).toISOString();
      const payload: TermsAcceptancePayload = {
        schema: 1,
        seq: (last?.seq ?? 0) + 1,
        prev_hash: last?.entry_hash ?? GENESIS_HASH,
        terms_version: doc.version,
        terms_sha256: doc.sha256,
        accepted_at: acceptedAt,
        account: input.accountId,
        handle: input.handle,
        role: input.role,
        accepted_by: acceptedBy,
        ...(input.source ? { source: input.source } : {}),
      };
      const sealed = signPayload(payload, key());
      const entry: TermsAcceptanceRecord = { ...payload, ...sealed };
      mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
      if (vault.encrypted) {
        const prevPlain = existsSync(filePath) ? vault.open(readFileSync(filePath, "utf8"), TERMS_LEDGER_AAD) : "";
        const nextPlain = `${prevPlain}${canonicalJson(entry)}\n`;
        const tmp = join(dirname(filePath), `.${randomBytes(6).toString("hex")}.tmp`);
        writeFileSync(tmp, vault.seal(nextPlain, TERMS_LEDGER_AAD), { mode: 0o600 });
        renameSync(tmp, filePath);
      } else {
        appendFileSync(filePath, `${canonicalJson(entry)}\n`, { mode: 0o600 });
      }
      return entry;
    },
    downloadText(): string {
      return `${doc.text}\n\n----------------------------------------\nTerms version: ${doc.version}\nSHA-256: ${doc.sha256}\n`;
    },
  };
}

export type TermsAcceptances = ReturnType<typeof createTermsAcceptances>;

// ---- 2. B72: Shop terms agreed on WhatsApp ----------------------------------------------------------------------------------------------

export type TermsState =
  | { state: "details" }                                          // the Operator has not entered their name, number and prices yet
  | { state: "ready"; text: string; digest: string }              // the terms are set; the owner has not been sent them, or has not agreed
  | { state: "sent"; text: string; digest: string; at: string }   // sent to the owner, no agreement yet
  | { state: "agreed"; text: string; digest: string; at: string } // the owner agreed to exactly these terms
  | { state: "changed"; text: string; digest: string; at: string }; // the owner agreed to an older text: the terms must be sent and agreed again

/** Is the feature switched on in geometer.json? Read each time; anything unreadable is off. */
export function termsOn(serverDir: string): boolean {
  const file = join(resolve(serverDir), "geometer.json");
  if (!existsSync(file)) return false;
  try { return (JSON.parse(readFileSync(file, "utf8")) as { panel?: { termsOnWhatsapp?: unknown } }).panel?.termsOnWhatsapp === true; } catch { return false; }
}

export function createTerms(shops: Shops, serverDir: string) {
  const dir = resolve(serverDir);
  /** The owner's reply entries for this shop, newest last, from the exported record. The owner is found by the shop's own key, as the handover is. */
  function entriesFor(id: string) {
    const settings = shops.settings(id);
    const data = readExport(shops.paths.exports(id));
    const key = shops.personKey(id);
    if (!settings || !data || !key) return [];
    const owner = personLabel(key, "c", settings.owner.whatsapp);
    return data.entries.filter((e) => e.conversation === owner && (e.action === TERMS_SENT_ACTION || e.action === TERMS_AGREED_ACTION) && e.outcome === "confirmed");
  }

  const api = {
    on: (): boolean => termsOn(dir),
    file: (id: string): TermsFile | undefined => readShopTerms(dir, id),
    /** Save what the Operator entered, or say what is wrong. */
    save(id: string, form: Record<string, string | undefined>): { ok: true } | { ok: false } {
      const parsed = readTermsFile({ schema: 1, partnerName: (form.partnerName ?? "").trim(), partnerPhone: (form.partnerPhone ?? "").trim(), monthlyInr: /^\d{1,8}$/u.test(form.monthlyInr ?? "") ? Number(form.monthlyInr) : NaN, setupInr: /^\d{1,8}$/u.test(form.setupInr ?? "") ? Number(form.setupInr) : NaN });
      if (!parsed) return { ok: false };
      writeAtomic(termsSourceFile(dir, id), `${JSON.stringify(parsed, null, 2)}\n`);
      return { ok: true };
    },
    status(id: string): TermsState {
      const settings = shops.settings(id);
      const file = api.file(id);
      if (!settings || !file) return { state: "details" };
      const text = termsText(settings.owner.language, settings.name, file);
      const digest = termsDigest(text);
      const mine = entriesFor(id);
      const agreedNow = [...mine].reverse().find((e) => e.action === TERMS_AGREED_ACTION && e.refs?.termsDigest === digest);
      if (agreedNow) return { state: "agreed", text, digest, at: agreedNow.time };
      const agreedBefore = [...mine].reverse().find((e) => e.action === TERMS_AGREED_ACTION);
      if (agreedBefore) return { state: "changed", text, digest, at: agreedBefore.time };
      const sent = [...mine].reverse().find((e) => e.action === TERMS_SENT_ACTION && e.refs?.termsDigest === digest);
      return sent ? { state: "sent", text, digest, at: sent.time } : { state: "ready", text, digest };
    },
    /** The copy the Operator keeps: the exact text the owner agreed to, then the facts of the agreement. Only when the agreement is to the current text. */
    copy(id: string): MadePaper | undefined {
      const s = api.status(id);
      const settings = shops.settings(id);
      if (s.state !== "agreed" || !settings) return undefined;
      const entry = [...entriesFor(id)].reverse().find((e) => e.action === TERMS_AGREED_ACTION && e.refs?.termsDigest === s.digest);
      const lines = [
        s.text, "", "----------------------------------------",
        "Agreed on WhatsApp by the owner of this shop, from the owner's own number.",
        `Shop: ${settings.name}`, `Owner's number: ${settings.owner.whatsapp}`, `Agreed at: ${s.at}`,
        `Terms version: ${TERMS_VERSION}`, `Language: ${settings.owner.language}`, `Digest of the text above (sha256): ${s.digest}`,
        `WhatsApp message (fingerprint, as the shop's record keeps it): ${entry?.refs?.messageId ?? "not kept"}`,
        "", "This copy shows what the shop's record holds. It has not had a legal check; signed paper is still what Geometer's sell guides tell an Operator to use.",
      ];
      return { file: `shop-terms-${id}-${TERMS_VERSION}.txt`, type: "text/plain; charset=utf-8", text: `${lines.join("\n")}\n` };
    },
  };
  return api;
}
export type Terms = ReturnType<typeof createTerms>;
