import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { assertNoSecretsInMcpConfig, connectCommand, defaultConfigPath, validateRemoteMcpUrl } from "../connect.ts";
import { main as cliMain } from "../geometer.ts";

const APP_DIR = resolve(dirname(new URL(import.meta.url).pathname), "..", "..");
const CLEAN_ENV: Record<string, string | undefined> = {};

function makeServerFolder(shops: string[] = []): string {
  const dir = mkdtempSync(join(tmpdir(), "geo-connect-"));
  writeFileSync(join(dir, "geometer.json"), JSON.stringify({
    schema: 1,
    id: "test-srv",
    domain: "shops.example.test",
    reviewedBy: "tester",
    licenceKey: "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a",
    panel: { enabled: true, mode: "own" },
  }, null, 2));
  for (const s of shops) {
    mkdirSync(join(dir, "shops", s), { recursive: true });
  }
  return dir;
}

test("laptop remote mode (--url) writes Streamable HTTP MCP config for claude, cursor, vscode, and print with zero --server folder", () => {
  const workDir = mkdtempSync(join(tmpdir(), "geo-laptop-"));
  const claudeCfg = join(workDir, "claude_desktop_config.json");
  try {
    const original = JSON.stringify({ theme: "dark", mcpServers: { existing: { command: "echo", args: ["hi"] } } }, null, 2);
    writeFileSync(claudeCfg, original);

    // Dry-run touches nothing and creates no .bak
    const dryLogs: string[] = [];
    const dry = connectCommand({
      target: "claude",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      configPath: claudeCfg,
      dryRun: true,
      env: CLEAN_ENV,
      log: (l) => dryLogs.push(l),
    });
    assert.equal(dry.written, false);
    assert.equal(dry.dryRun, true);
    assert.equal(dry.entryName, "geometer-glow-salon");
    assert.equal(readFileSync(claudeCfg, "utf8"), original);
    assert.equal(existsSync(`${claudeCfg}.bak`), false);
    assert.ok(dryLogs.some((l) => l.includes("[dry-run]")));

    // Real write merges cleanly, preserves unrelated keys, and creates .bak
    const claudeRes = connectCommand({
      target: "claude",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      configPath: claudeCfg,
      env: CLEAN_ENV,
      log: () => {},
    });
    assert.equal(claudeRes.written, true);
    assert.equal(claudeRes.backupPath, `${claudeCfg}.bak`);
    assert.equal(readFileSync(`${claudeCfg}.bak`, "utf8"), original);
    const updated = JSON.parse(readFileSync(claudeCfg, "utf8"));
    assert.equal(updated.theme, "dark");
    assert.deepEqual(updated.mcpServers.existing, { command: "echo", args: ["hi"] });
    assert.deepEqual(updated.mcpServers["geometer-glow-salon"], { url: "https://shops.example.test/s/glow-salon/mcp" });

    // Cursor remote mode
    const cur = connectCommand({
      target: "cursor",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      homeDir: workDir,
      env: CLEAN_ENV,
      log: () => {},
    });
    assert.equal(cur.written, true);
    assert.equal(cur.configPath, defaultConfigPath("cursor", { homeDir: workDir }));
    assert.deepEqual(JSON.parse(readFileSync(cur.configPath!, "utf8")).mcpServers["geometer-glow-salon"], {
      url: "https://shops.example.test/s/glow-salon/mcp",
    });

    // VS Code remote mode uses `servers` + `type: "http"`
    const vs = connectCommand({
      target: "vscode",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      cwd: workDir,
      env: CLEAN_ENV,
      log: () => {},
    });
    assert.equal(vs.written, true);
    assert.equal(vs.configPath, join(workDir, ".vscode", "mcp.json"));
    assert.deepEqual(JSON.parse(readFileSync(vs.configPath!, "utf8")).servers["geometer-glow-salon"], {
      type: "http",
      url: "https://shops.example.test/s/glow-salon/mcp",
    });

    // Print remote mode writes nothing
    const printedLines: string[] = [];
    const pr = connectCommand({
      target: "print",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      env: CLEAN_ENV,
      log: (l) => printedLines.push(l),
    });
    assert.equal(pr.written, false);
    assert.deepEqual(JSON.parse(printedLines.join("\n")).mcpServers["geometer-glow-salon"], {
      url: "https://shops.example.test/s/glow-salon/mcp",
    });
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});

test("validateRemoteMcpUrl enforces HTTPS for remote URLs, allows localhost/127.0.0.1 HTTP, and blocks tokens/secrets/privileged paths", () => {
  assert.deepEqual(validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/mcp"), {
    url: "https://shops.example.test/s/glow-salon/mcp",
    shop: "glow-salon",
  });
  assert.deepEqual(validateRemoteMcpUrl("http://127.0.0.1:8080/s/glow-salon/mcp"), {
    url: "http://127.0.0.1:8080/s/glow-salon/mcp",
    shop: "glow-salon",
  });
  assert.deepEqual(validateRemoteMcpUrl("http://localhost:8080/s/glow-salon/mcp"), {
    url: "http://localhost:8080/s/glow-salon/mcp",
    shop: "glow-salon",
  });

  // Non-HTTPS remote URLs refused
  assert.throws(() => validateRemoteMcpUrl("http://shops.example.test/s/glow-salon/mcp"), /non-HTTPS/u);
  assert.throws(() => validateRemoteMcpUrl("ftp://shops.example.test/s/glow-salon/mcp"), /unsupported protocol/u);

  // Embedded credentials, secret/admin query params, privileged paths, and secret patterns refused
  assert.throws(() => validateRemoteMcpUrl("https://user:pass@shops.example.test/s/glow-salon/mcp"), /embedded credentials/u);
  assert.throws(() => validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/mcp?token=abc123"), /forbidden secret\/admin query parameter/u);
  assert.throws(() => validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/mcp?admin_token=xyz"), /forbidden secret\/admin query parameter/u);
  assert.throws(() => validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/o/secret-owner-token"), /privileged endpoint/u);
  assert.throws(() => validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/admin"), /privileged endpoint/u);
  assert.throws(() => validateRemoteMcpUrl("https://shops.example.test/s/glow-salon/mcp?x=rzp_live_1234567890abcdef"), /Razorpay key/u);
});

test("on a server (--server or SSH_CONNECTION/SSH_TTY without --allow-server-write), connect refuses to edit VPS home and prints laptop command + raw JSON", () => {
  const serverDir = makeServerFolder(["glow-salon"]);
  const homeDir = mkdtempSync(join(tmpdir(), "geo-vps-home-"));
  try {
    // Case 1: --server <folder> on headless VPS without --allow-server-write
    const serverLogs: string[] = [];
    const res1 = connectCommand({
      target: "claude",
      appDir: APP_DIR,
      serverDir,
      shop: "glow-salon",
      homeDir,
      env: CLEAN_ENV,
      log: (l) => serverLogs.push(l),
    });
    assert.equal(res1.written, false);
    assert.equal(res1.refusedServerWrite, true);
    assert.equal(res1.laptopCommand, "geometer connect claude --url https://shops.example.test/s/glow-salon/mcp");
    const out1 = serverLogs.join("\n");
    assert.match(out1, /Refused to edit MCP config on this server/u);
    assert.ok(out1.includes(res1.laptopCommand!));
    assert.ok(out1.includes('"https://shops.example.test/s/glow-salon/mcp"'));
    assert.equal(existsSync(defaultConfigPath("claude", { homeDir })), false, "VPS home directory must remain untouched");

    // Case 2: --server without --shop auto-picks single shop or placeholder
    const singleLogs: string[] = [];
    const resSingle = connectCommand({
      target: "vscode",
      appDir: APP_DIR,
      serverDir,
      cwd: homeDir,
      env: CLEAN_ENV,
      log: (l) => singleLogs.push(l),
    });
    assert.equal(resSingle.written, false);
    assert.equal(resSingle.refusedServerWrite, true);
    assert.equal(resSingle.laptopCommand, "geometer connect vscode --url https://shops.example.test/s/glow-salon/mcp");
    assert.deepEqual(resSingle.merged, { servers: { "geometer-glow-salon": { type: "http", url: "https://shops.example.test/s/glow-salon/mcp" } } });
    assert.equal(existsSync(join(homeDir, ".vscode", "mcp.json")), false);

    // Case 3: SSH_CONNECTION detected even when --url is used
    const sshLogs: string[] = [];
    const resSsh = connectCommand({
      target: "cursor",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      homeDir,
      env: { SSH_CONNECTION: "198.51.100.10 54321 203.0.113.5 22" },
      log: (l) => sshLogs.push(l),
    });
    assert.equal(resSsh.written, false);
    assert.equal(resSsh.refusedServerWrite, true);
    assert.equal(resSsh.laptopCommand, "geometer connect cursor --url https://shops.example.test/s/glow-salon/mcp");
    assert.match(sshLogs.join("\n"), /SSH session detected/u);
    assert.equal(existsSync(join(homeDir, ".cursor", "mcp.json")), false);

    // Case 4: SSH_TTY detected without --allow-server-write
    const ttyRes = connectCommand({
      target: "claude",
      appDir: APP_DIR,
      url: "https://shops.example.test/s/glow-salon/mcp",
      homeDir,
      env: { SSH_TTY: "/dev/pts/0" },
      log: () => {},
    });
    assert.equal(ttyRes.written, false);
    assert.equal(ttyRes.refusedServerWrite, true);
  } finally {
    rmSync(serverDir, { recursive: true, force: true });
    rmSync(homeDir, { recursive: true, force: true });
  }
});

test("connect print works on a server, and --allow-server-write explicitly permits local server stdio/HTTP config writes", () => {
  const serverDir = makeServerFolder();
  const cfgDir = mkdtempSync(join(tmpdir(), "geo-allow-srv-"));
  const cfgPath = join(cfgDir, "claude_desktop_config.json");
  try {
    // print never writes anything, even with --server
    const lines: string[] = [];
    const printedRes = connectCommand({ target: "print", appDir: APP_DIR, serverDir, env: CLEAN_ENV, log: (l) => lines.push(l) });
    assert.equal(printedRes.written, false);
    const printed = JSON.parse(lines.join("\n"));
    assert.equal(printed.mcpServers.geometer.env.GEOMETER_SERVER, resolve(serverDir));
    assert.equal(printed.mcpServers.geometer.env.GEOMETER_MCP_SCOPE, "least-privilege");
    assert.doesNotMatch(lines.join("\n"), /admin_token|razorpay_key|whatsapp_token/u);

    // Explicit allowServerWrite writes config with backup
    writeFileSync(cfgPath, JSON.stringify({ theme: "dark" }, null, 2));
    const res = connectCommand({
      target: "claude",
      appDir: APP_DIR,
      serverDir,
      configPath: cfgPath,
      allowServerWrite: true,
      env: { SSH_CONNECTION: "1.2.3.4 1111 5.6.7.8 22" },
      log: () => {},
    });
    assert.equal(res.written, true);
    assert.equal(res.backupPath, `${cfgPath}.bak`);
    const updated = JSON.parse(readFileSync(cfgPath, "utf8"));
    assert.ok(updated.mcpServers.geometer.args[0].endsWith("plugin/mcp/server.ts"));
  } finally {
    rmSync(serverDir, { recursive: true, force: true });
    rmSync(cfgDir, { recursive: true, force: true });
  }
});

test("assertNoSecretsInMcpConfig blocks provider keys and admin tokens, and CLI wires laptop --url mode without --server", async () => {
  assert.throws(() => assertNoSecretsInMcpConfig({ env: { KEY: "rzp_live_1234567890abcdef" } }), /Razorpay key/u);
  assert.throws(() => assertNoSecretsInMcpConfig({ env: { KEY: "sk-ant-1234567890abcdefghijklmnop" } }), /OpenAI\/Anthropic/u);
  assert.throws(() => assertNoSecretsInMcpConfig({ env: { TOKEN: "admin_razorpay" } }), /Guard admin token/u);
  assert.throws(() => assertNoSecretsInMcpConfig({ env: { TOKEN: "gg_secret_token_12345" } }), /Guard credential token/u);

  const workDir = mkdtempSync(join(tmpdir(), "geo-cli-connect-"));
  const cfgPath = join(workDir, "claude.json");
  const serverDir = makeServerFolder();
  try {
    // CLI laptop remote mode: zero --server needed!
    const laptopOut: string[] = [];
    const code1 = await cliMain([
      "connect", "claude",
      "--url", "https://shops.example.test/s/glow-salon/mcp",
      "--config", cfgPath,
    ], { log: (l) => laptopOut.push(l) });
    assert.equal(code1, 0);
    const written = JSON.parse(readFileSync(cfgPath, "utf8"));
    assert.deepEqual(written.mcpServers["geometer-glow-salon"], { url: "https://shops.example.test/s/glow-salon/mcp" });

    // CLI print with --server and --shop
    const printOut: string[] = [];
    const code2 = await cliMain(["connect", "print", "--server", serverDir, "--shop", "glow-salon"], { log: (l) => printOut.push(l) });
    assert.equal(code2, 0);
    assert.equal(JSON.parse(printOut.join("\n")).mcpServers["geometer-glow-salon"].url, "https://shops.example.test/s/glow-salon/mcp");

    // CLI on server (--server without --allow-server-write) prints laptop command instead of writing
    const vpsOut: string[] = [];
    const vpsCfg = join(workDir, "vps-should-not-exist.json");
    const code3 = await cliMain(["connect", "claude", "--server", serverDir, "--shop", "glow-salon", "--config", vpsCfg], { log: (l) => vpsOut.push(l) });
    assert.equal(code3, 0);
    assert.equal(existsSync(vpsCfg), false);
    assert.ok(vpsOut.join("\n").includes("geometer connect claude --url https://shops.example.test/s/glow-salon/mcp"));
  } finally {
    rmSync(workDir, { recursive: true, force: true });
    rmSync(serverDir, { recursive: true, force: true });
  }
});
