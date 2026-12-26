// `geometer connect <claude|cursor|vscode|print>`: writes or merges least-privilege MCP config for
// Claude Desktop, Cursor, VS Code, or prints JSON. Supports laptop remote mode (`--url https://<domain>/s/<shop>/mcp`)
// with zero `--server` folder needed, `--dry-run`, `.bak` backups, and fail-closed refusal of non-HTTPS remote URLs,
// admin credentials, provider API keys, and silent writes on a server/SSH session.
import { copyFileSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { listShops, loadServer, publicUrl } from "./lib/server.ts";
import { shopNameProblem } from "./lib/util.ts";

export type ConnectTarget = "claude" | "cursor" | "vscode" | "print";

export const CONNECT_TARGETS: readonly ConnectTarget[] = ["claude", "cursor", "vscode", "print"];

export interface ConnectOptions {
  target: string | undefined;
  appDir: string;
  serverDir?: string;
  url?: string;
  shop?: string;
  entryName?: string;
  configPath?: string;
  dryRun?: boolean;
  allowServerWrite?: boolean;
  nodePath?: string;
  platform?: NodeJS.Platform;
  homeDir?: string;
  cwd?: string;
  env?: Record<string, string | undefined>;
  log?: (line: string) => void;
}

export interface ConnectResult {
  target: ConnectTarget;
  entryName: string;
  configPath?: string;
  backupPath?: string;
  dryRun: boolean;
  written: boolean;
  refusedServerWrite?: boolean;
  laptopCommand?: string;
  entry: Record<string, unknown>;
  merged: Record<string, unknown>;
}

/** Patterns that must NEVER appear inside a generated MCP client configuration. */
const FORBIDDEN_SECRET_PATTERNS: readonly { label: string; re: RegExp }[] = [
  { label: "Razorpay key", re: /\brzp_(?:live|test)_[A-Za-z0-9]{8,}\b/u },
  { label: "Meta/WhatsApp token", re: /\bEAA[A-Za-z0-9]{20,}\b/u },
  { label: "OpenAI/Anthropic API key", re: /\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b/u },
  { label: "PEM private key", re: /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/u },
  { label: "Guard admin token", re: /\badmin_(?:token|razorpay|whatsapp|calendar)\b/u },
  { label: "Guard credential token", re: /\bgg_[A-Za-z0-9_-]{8,}\b/u },
  { label: "Bearer token", re: /\bBearer\s+[A-Za-z0-9._-]{8,}/iu },
  { label: "Provider secret filename", re: /\b(?:razorpay_key|whatsapp_token|whatsapp_app_secret|gupshup_apikey|google_service_account\.json)\b/u },
];

const FORBIDDEN_QUERY_KEY = /^(?:token|access_token|auth|authorization|key|api_key|apikey|secret|admin|admin_token|password|passwd|pwd|bearer|credential|cred|session)$/iu;
const LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "::1", "[::1]"]);

/** Fail-closed assertion that generated MCP config never exposes admin credentials or provider secrets. */
export function assertNoSecretsInMcpConfig(config: unknown): void {
  const serialized = JSON.stringify(config);
  for (const { label, re } of FORBIDDEN_SECRET_PATTERNS) {
    if (re.test(serialized)) {
      throw new Error(`Refused to write MCP config: detected forbidden secret material (${label}). MCP configs carry least-privilege endpoints only.`);
    }
  }
}

/**
 * Validate a remote MCP endpoint URL for laptop mode:
 * - Refuses non-HTTPS remote URLs (http:// is allowed only for 127.0.0.1 / localhost / [::1]).
 * - Refuses embedded credentials, secret/admin query parameters, owner/admin paths, and forbidden secret tokens.
 */
export function validateRemoteMcpUrl(raw: string): { url: string; shop?: string } {
  const trimmed = raw.trim();
  if (!trimmed) {
    throw new Error("Provide a remote MCP URL: --url https://<domain>/s/<shop>/mcp");
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error(`Invalid MCP URL "${trimmed}". Expected https://<domain>/s/<shop>/mcp.`);
  }
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {
    throw new Error(`Refused MCP URL with unsupported protocol "${parsed.protocol}". Use https:// (or http:// only for 127.0.0.1 / localhost).`);
  }
  const host = parsed.hostname.toLowerCase();
  if (parsed.protocol === "http:" && !LOOPBACK_HOSTS.has(host)) {
    throw new Error(`Refused non-HTTPS remote MCP URL "${trimmed}". Remote MCP endpoints must use https:// (http:// is allowed only for 127.0.0.1 or localhost).`);
  }
  if (parsed.username !== "" || parsed.password !== "") {
    throw new Error("Refused MCP URL containing embedded credentials (username/password). MCP endpoints must carry no secrets.");
  }
  for (const [k, v] of parsed.searchParams.entries()) {
    if (FORBIDDEN_QUERY_KEY.test(k)) {
      throw new Error(`Refused MCP URL containing forbidden secret/admin query parameter "${k}".`);
    }
    assertNoSecretsInMcpConfig({ [k]: v });
  }
  if (parsed.hash !== "") {
    assertNoSecretsInMcpConfig({ hash: parsed.hash });
  }
  if (/\/(?:o|owner|admin)\//iu.test(parsed.pathname) || /\/(?:admin|owner)$/iu.test(parsed.pathname)) {
    throw new Error(`Refused privileged endpoint "${parsed.pathname}". Connect only to a shop's public least-privilege /s/<shop>/mcp endpoint.`);
  }
  assertNoSecretsInMcpConfig({ url: trimmed });

  const shopMatch = /^\/s\/([a-z0-9][a-z0-9-]{0,39})\/mcp\/?$/u.exec(parsed.pathname);
  const normalized = parsed.toString().replace(/\/+$/u, "");
  return { url: normalized, ...(shopMatch ? { shop: shopMatch[1] } : {}) };
}

/** Detect whether `connect` is being invoked inside an SSH session on a remote server. */
export function isSshSession(env: Record<string, string | undefined> = process.env): boolean {
  return Boolean((env.SSH_CONNECTION && env.SSH_CONNECTION.trim() !== "") || (env.SSH_TTY && env.SSH_TTY.trim() !== ""));
}

/** Resolve the default MCP config file path for Claude Desktop, Cursor, or VS Code. */
export function defaultConfigPath(
  target: Exclude<ConnectTarget, "print">,
  o: { platform?: NodeJS.Platform; homeDir?: string; cwd?: string; env?: Record<string, string | undefined> } = {},
): string {
  const platform = o.platform ?? process.platform;
  const home = o.homeDir ?? homedir();
  const cwd = o.cwd ?? process.cwd();
  const env = o.env ?? process.env;
  if (target === "claude") {
    if (platform === "darwin") return join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json");
    if (platform === "win32") return join(env.APPDATA ?? join(home, "AppData", "Roaming"), "Claude", "claude_desktop_config.json");
    return join(env.XDG_CONFIG_HOME ?? join(home, ".config"), "Claude", "claude_desktop_config.json");
  }
  if (target === "cursor") {
    return join(home, ".cursor", "mcp.json");
  }
  // vscode workspace MCP config
  return join(cwd, ".vscode", "mcp.json");
}

function remoteHttpEntry(target: ConnectTarget, url: string): Record<string, unknown> {
  return target === "vscode" ? { type: "http", url } : { url };
}

/** Build the least-privilege MCP server entry for either a remote `--url`, a shop's public MCP endpoint, or the local Geometer MCP stdio server. */
export function buildMcpEntry(o: {
  target: ConnectTarget;
  appDir: string;
  serverDir?: string;
  url?: string;
  shop?: string;
  nodePath?: string;
}): { entryName: string; entry: Record<string, unknown>; remoteUrl?: string } {
  if (o.url !== undefined) {
    const validated = validateRemoteMcpUrl(o.url);
    const shop = o.shop ?? validated.shop;
    if (o.shop) {
      const problem = shopNameProblem(o.shop);
      if (problem) throw new Error(problem);
    }
    const entryName = shop ? `geometer-${shop}` : "geometer";
    return { entryName, entry: remoteHttpEntry(o.target, validated.url), remoteUrl: validated.url };
  }

  if (!o.serverDir) {
    throw new Error("Pass --url https://<domain>/s/<shop>/mcp (on your laptop), or --server <folder> on a server.");
  }
  const cleanDir = resolve(o.serverDir);
  if (o.shop) {
    const problem = shopNameProblem(o.shop);
    if (problem) throw new Error(problem);
    const server = loadServer(cleanDir);
    const url = `${publicUrl(server)}/s/${o.shop}/mcp`;
    const validated = validateRemoteMcpUrl(url);
    const entryName = `geometer-${o.shop}`;
    return { entryName, entry: remoteHttpEntry(o.target, validated.url), remoteUrl: validated.url };
  }

  // Local Geometer MCP server (plugin/mcp/server.ts): stdio, zero provider keys, confirmation-gated via one-time panel links.
  if (!existsSync(join(cleanDir, "geometer.json"))) {
    throw new Error(`${cleanDir} has no geometer.json. Pass --url https://<domain>/s/<shop>/mcp on your laptop, or --server <folder> pointing at your Geometer server folder.`);
  }
  const mcpCandidates = [
    resolve(o.appDir, "ide-plugin", "mcp", "server.ts"),
    resolve(o.appDir, "..", "geometer-sdk", "ide-plugin", "mcp", "server.ts"),
    resolve(o.appDir, "plugin", "mcp", "server.ts"),
  ];
  const mcpServerPath = mcpCandidates.find((p) => existsSync(p)) ?? mcpCandidates[0];
  if (!existsSync(mcpServerPath)) {
    throw new Error(`Cannot find Geometer MCP server at ${mcpServerPath}.`);
  }
  const nodeBin = o.nodePath ?? process.execPath;
  const baseEntry: Record<string, unknown> = {
    command: nodeBin,
    args: [mcpServerPath],
    env: {
      GEOMETER_AGENTS_DIR: resolve(o.appDir),
      GEOMETER_SERVER: cleanDir,
      GEOMETER_MCP_SCOPE: "least-privilege",
    },
  };
  const entry = o.target === "vscode" ? { type: "stdio", ...baseEntry } : baseEntry;
  return { entryName: "geometer", entry };
}

/** Merge an MCP server entry into an existing client config object without touching unrelated keys or servers. */
export function mergeMcpConfig(
  existing: unknown,
  target: ConnectTarget,
  entryName: string,
  entry: Record<string, unknown>,
): Record<string, unknown> {
  const rootKey = target === "vscode" ? "servers" : "mcpServers";
  const base = existing !== null && typeof existing === "object" && !Array.isArray(existing)
    ? structuredClone(existing as Record<string, unknown>)
    : {};
  const currentServers = base[rootKey];
  if (currentServers !== undefined && (typeof currentServers !== "object" || currentServers === null || Array.isArray(currentServers))) {
    throw new Error(`Existing MCP config has a non-object "${rootKey}" field; refusing to overwrite.`);
  }
  const nextServers: Record<string, unknown> = {
    ...((currentServers as Record<string, unknown> | undefined) ?? {}),
    [entryName]: entry,
  };
  const merged = { ...base, [rootKey]: nextServers };
  assertNoSecretsInMcpConfig(merged);
  return merged;
}

/** Resolve the best remote URL to display when printing laptop copy-paste instructions from a server. */
function resolveLaptopRemoteInfo(o: ConnectOptions): { remoteUrl: string; entryName: string } {
  if (o.url !== undefined) {
    const v = validateRemoteMcpUrl(o.url);
    const shop = o.shop ?? v.shop;
    const entryName = o.entryName?.trim() || (shop ? `geometer-${shop}` : "geometer");
    return { remoteUrl: v.url, entryName };
  }
  const cleanDir = resolve(o.serverDir!);
  const server = loadServer(cleanDir);
  let shop = o.shop;
  if (shop) {
    const problem = shopNameProblem(shop);
    if (problem) throw new Error(problem);
  } else {
    const shops = listShops(cleanDir);
    if (shops.length === 1) shop = shops[0];
  }
  const shopSegment = shop ?? "<shop>";
  const remoteUrl = `${publicUrl(server)}/s/${shopSegment}/mcp`;
  const entryName = o.entryName?.trim() || (shop ? `geometer-${shop}` : "geometer-shop");
  return { remoteUrl, entryName };
}

/** Execute `geometer connect <claude|cursor|vscode|print>`. */
export function connectCommand(o: ConnectOptions): ConnectResult {
  const log = o.log ?? ((line: string) => console.log(line));
  if (!o.target || !(CONNECT_TARGETS as readonly string[]).includes(o.target)) {
    throw new Error("Choose a client to connect: geometer connect <claude|cursor|vscode|print> --url https://<domain>/s/<shop>/mcp [--dry-run]");
  }
  const target = o.target as ConnectTarget;
  const env = o.env ?? process.env;
  const ssh = isSshSession(env);
  const serverMode = Boolean(o.serverDir) || ssh;

  // Refuse to silently edit a headless VPS's home directory when invoked with --server or inside SSH without --allow-server-write.
  if (target !== "print" && serverMode && !o.allowServerWrite) {
    const { remoteUrl, entryName } = resolveLaptopRemoteInfo(o);
    const remoteEntry = remoteHttpEntry(target, remoteUrl);
    const snippet = mergeMcpConfig({}, target, entryName, remoteEntry);
    const nameFlag = o.entryName?.trim() ? ` --name ${o.entryName.trim()}` : "";
    const laptopCommand = `geometer connect ${target} --url ${remoteUrl}${nameFlag}`;
    const reason = ssh && o.serverDir
      ? "SSH session and --server detected"
      : ssh
      ? "SSH session detected (SSH_CONNECTION/SSH_TTY)"
      : "--server <folder> detected (server mode)";

    log(`Refused to edit MCP config on this server (${reason}).`);
    log("MCP client configs belong on your laptop, not on a headless VPS.");
    log("");
    log("Run this command on your laptop instead:");
    log(`  ${laptopCommand}`);
    log("");
    log(`Or paste this JSON into your ${target} MCP config:`);
    log(JSON.stringify(snippet, null, 2));
    log("");
    log("No files were modified. Pass --allow-server-write only if you intentionally want to write MCP config on this machine.");
    return {
      target,
      entryName,
      dryRun: true,
      written: false,
      refusedServerWrite: true,
      laptopCommand,
      entry: remoteEntry,
      merged: snippet,
    };
  }

  const built = buildMcpEntry({
    target,
    appDir: o.appDir,
    ...(o.serverDir ? { serverDir: o.serverDir } : {}),
    ...(o.url !== undefined ? { url: o.url } : {}),
    ...(o.shop ? { shop: o.shop } : {}),
    ...(o.nodePath ? { nodePath: o.nodePath } : {}),
  });
  const entryName = o.entryName?.trim() || built.entryName;

  if (target === "print") {
    const snippet = mergeMcpConfig({}, "claude", entryName, built.entry);
    log(JSON.stringify(snippet, null, 2));
    return { target, entryName, dryRun: true, written: false, entry: built.entry, merged: snippet };
  }

  const configPath = o.configPath
    ? resolve(o.configPath)
    : defaultConfigPath(target, { platform: o.platform, homeDir: o.homeDir, cwd: o.cwd, env });

  let existing: unknown = {};
  const existed = existsSync(configPath);
  if (existed) {
    const raw = readFileSync(configPath, "utf8").trim();
    if (raw !== "") {
      try {
        existing = JSON.parse(raw);
      } catch {
        throw new Error(`Existing config at ${configPath} is not valid JSON. Fix it first; nothing was changed.`);
      }
    }
  }

  const merged = mergeMcpConfig(existing, target, entryName, built.entry);
  const formatted = `${JSON.stringify(merged, null, 2)}\n`;
  const backupPath = existed ? `${configPath}.bak` : undefined;

  if (o.dryRun) {
    log(`[dry-run] Would write MCP config for ${target} (${entryName}) to ${configPath}`);
    if (backupPath) log(`[dry-run] Would back up existing file to ${backupPath}`);
    log(formatted.trimEnd());
    return { target, entryName, configPath, ...(backupPath ? { backupPath } : {}), dryRun: true, written: false, entry: built.entry, merged };
  }

  mkdirSync(dirname(configPath), { recursive: true });
  if (existed && backupPath) {
    copyFileSync(configPath, backupPath);
  }
  const tmp = `${configPath}.${process.pid}.tmp`;
  writeFileSync(tmp, formatted, { mode: 0o600 });
  renameSync(tmp, configPath);

  log(`Connected ${target} (${entryName}) in ${configPath}.`);
  if (backupPath) log(`Previous config backed up to ${backupPath}.`);
  log("Least-privilege scope only: no admin tokens or provider secrets were written.");
  return { target, entryName, configPath, ...(backupPath ? { backupPath } : {}), dryRun: false, written: true, entry: built.entry, merged };
}
