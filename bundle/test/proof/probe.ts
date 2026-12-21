// In-container probes for the Docker proof (bundle/test/proof/run.ts, D103).
//
// Shop runtime containers (rt-*) run Go binaries in a FROM scratch image (geo-go) with no shell, wget, or Node. Rather than adding a debug utility
// to the production image, the proof compiles a test-only static Linux Go binary (go/cmd/proof-probe) once into its scratch directory and mounts it
// read-only at /proof-probe inside every rt-* container via compose.test.yaml. That keeps the production image unchanged while still executing every
// network, HTTP, DNS, raw-TCP, load, and filesystem probe inside the runtime's own container namespace (mount, network, env, UID).
//
// Containers that still run on node:26-alpine (ops, relay, panel, panel-probe) continue to work with node -e when probed.
import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, renameSync, rmSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { GO_CACHE_VOLUME, goBuilderOf } from "../../lib/go-build.ts";

/** Where compose.test.yaml mounts the compiled proof-probe binary (read-only) inside each rt-* container. */
export const PROBE_MOUNT = "/proof-probe";
/** Valid one-line answers from a TCP reachability probe. Anything else means the probe itself did not run. */
export const PROBE_ANSWER = /^(REACHED|TIMEOUT|ERR [A-Z_]+)$/u;
/** Only an explicit network refusal counts as "not reachable": a probe that failed to run proves nothing. */
export const UNREACHABLE = /^(TIMEOUT|ERR (ECONNREFUSED|EHOSTUNREACH|ENETUNREACH|ENOTFOUND|EAI_AGAIN|ETIMEDOUT|ECONNRESET))$/u;

export interface CmdResult {
  code: number;
  out: string;
  err: string;
}

export type ServiceExec = (service: string, args: string[], o?: { input?: string; timeout?: number }) => CmdResult;
export type HostRun = (command: string, args: string[], o?: { cwd?: string; env?: NodeJS.ProcessEnv; timeout?: number }) => CmdResult;

/** Whether this compose service uses the mounted Go proof-probe binary (every shop runtime, whether Go scratch or legacy Node). */
export const usesProofProbe = (service: string): boolean => service.startsWith("rt-");

/** Map Docker's `docker info --format '{{.Architecture}}'` value to Go's GOARCH. */
export function dockerArchToGoArch(raw: string): "amd64" | "arm64" {
  const s = raw.trim().toLowerCase();
  if (s === "x86_64" || s === "amd64") return "amd64";
  if (s === "aarch64" || s === "arm64") return "arm64";
  return process.arch === "arm64" ? "arm64" : "amd64";
}

function defaultHostRun(command: string, args: string[], o: { cwd?: string; env?: NodeJS.ProcessEnv; timeout?: number } = {}): CmdResult {
  const r = spawnSync(command, args, { encoding: "utf8", cwd: o.cwd, env: o.env, timeout: o.timeout ?? 300_000, maxBuffer: 64 * 1024 * 1024 });
  return { code: r.status ?? 1, out: r.stdout ?? "", err: r.stderr || r.error?.message || "" };
}

export type BuildProbeResult =
  | { ok: true; path: string; method: "go" | "docker"; arch: "amd64" | "arm64" }
  | { ok: false; reason: string };

/**
 * Build go/cmd/proof-probe as a static Linux binary at `outFile` (mode 0755).
 * Tries the host `go` toolchain first (fast cross-compile with GOTOOLCHAIN=local); if absent or incompatible,
 * falls back to the pinned Go builder image from bundle/release.json, matching bundle/lib/go-build.ts.
 */
export function buildProofProbe(opts: {
  appDir: string;
  outFile: string;
  goArch?: "amd64" | "arm64";
  run?: HostRun;
}): BuildProbeResult {
  const run = opts.run ?? defaultHostRun;
  const goDir = join(opts.appDir, "go");
  if (!existsSync(join(goDir, "cmd", "proof-probe", "main.go"))) {
    return { ok: false, reason: `proof-probe source not found at ${join(goDir, "cmd", "proof-probe", "main.go")}` };
  }
  mkdirSync(dirname(opts.outFile), { recursive: true });
  const arch = opts.goArch ?? dockerArchToGoArch(run("docker", ["info", "--format", "{{.Architecture}}"], { timeout: 15_000 }).out);

  const outDir = dirname(opts.outFile);
  const tmpName = `${basename(opts.outFile)}.tmp.${process.pid}.${Date.now()}`;
  const tmpFile = join(outDir, tmpName);
  const cleanupTmp = () => { if (existsSync(tmpFile)) rmSync(tmpFile, { force: true }); };

  // Fast path: host Go toolchain (cross-compiles to static Linux binary in <1s).
  const hostGo = run("go", [
    "build", "-trimpath", "-mod=readonly", "-buildvcs=false", "-ldflags", "-s -w",
    "-o", tmpFile, "./cmd/proof-probe",
  ], {
    cwd: goDir,
    env: { ...process.env, CGO_ENABLED: "0", GOOS: "linux", GOARCH: arch, GOTOOLCHAIN: "local" },
    timeout: 180_000,
  });
  if (hostGo.code === 0 && existsSync(tmpFile)) {
    chmodSync(tmpFile, 0o755);
    renameSync(tmpFile, opts.outFile);
    return { ok: true, path: opts.outFile, method: "go", arch };
  }
  cleanupTmp();

  // Fallback: pinned Go builder image in Docker (works on runners without host Go).
  const builder = goBuilderOf(opts.appDir);
  if ("problem" in builder) {
    return { ok: false, reason: `host go failed (${(hostGo.err || hostGo.out).trim().slice(0, 120)}) and ${builder.problem}` };
  }
  const user = typeof process.getuid === "function" ? `${process.getuid()}:${process.getgid?.() ?? 0}` : "1000:1000";
  const dockerBuild = run("docker", [
    "run", "--rm", "--user", user,
    "-e", "CGO_ENABLED=0", "-e", "GOOS=linux", "-e", `GOARCH=${arch}`, "-e", "GOTOOLCHAIN=local",
    "-e", "GOPATH=/go", "-e", "GOCACHE=/go/build-cache", "-e", "HOME=/tmp",
    "-v", `${goDir}:/src:ro`, "-v", `${outDir}:/out`, "-v", `${GO_CACHE_VOLUME}:/go`, "-w", "/src",
    builder.ref, "go", "build", "-trimpath", "-mod=readonly", "-buildvcs=false", "-ldflags", "-s -w",
    "-o", `/out/${tmpName}`, "./cmd/proof-probe",
  ], { timeout: 300_000 });
  if (dockerBuild.code === 0 && existsSync(tmpFile)) {
    chmodSync(tmpFile, 0o755);
    renameSync(tmpFile, opts.outFile);
    return { ok: true, path: opts.outFile, method: "docker", arch };
  }
  cleanupTmp();
  return { ok: false, reason: `could not build proof-probe (host go: ${(hostGo.err || hostGo.out).trim().slice(0, 120)}; docker: ${(dockerBuild.err || dockerBuild.out).trim().slice(0, 160)})` };
}

const lastLine = (s: string): string => s.trim().split("\n").at(-1) ?? "";
const didNotRun = (r: CmdResult): string => `DID-NOT-RUN (${(lastLine(r.out) || r.err).trim().slice(0, 80)})`;

/** A TCP connection attempt from inside a container, answered in one word (REACHED, TIMEOUT, ERR <CODE>, or DID-NOT-RUN). */
export function probeTcp(exec: ServiceExec, from: string, host: string, port: number, timeoutMs = 3000): string {
  const r = usesProofProbe(from)
    ? exec(from, [PROBE_MOUNT, "tcp", host, String(port), String(timeoutMs)], { timeout: 60_000 })
    : exec(from, ["node", "-e", `const s=require('net').connect({host:${JSON.stringify(host)},port:${port},timeout:${timeoutMs}});s.on('connect',()=>{console.log('REACHED');process.exit(0)});s.on('timeout',()=>{console.log('TIMEOUT');process.exit(0)});s.on('error',e=>{console.log('ERR '+e.code);process.exit(0)})`], { timeout: 60_000 });
  const answer = lastLine(r.out);
  return PROBE_ANSWER.test(answer) ? answer : didNotRun(r);
}

/** A DNS lookup from inside a container, answered as `RESOLVED <ip>` or `ERR <CODE>`. */
export function probeDns(exec: ServiceExec, from: string, host: string, timeoutMs = 5000): string {
  const r = usesProofProbe(from)
    ? exec(from, [PROBE_MOUNT, "dns", host, String(timeoutMs)], { timeout: 60_000 })
    : exec(from, ["node", "-e", `require('dns').promises.lookup(${JSON.stringify(host)}).then(a=>console.log('RESOLVED '+a.address)).catch(e=>console.log('ERR '+e.code))`], { timeout: 60_000 });
  const answer = lastLine(r.out);
  return /^(RESOLVED .+|ERR [A-Z_]+)$/u.test(answer) ? answer : didNotRun(r);
}

export interface HttpProbeRequest {
  method?: string;
  url: string;
  headers?: Record<string, string>;
  body?: unknown;
  timeoutMs?: number;
}

export interface HttpProbeResult {
  status: number;
  body: string;
  error?: string;
}

function serializeBody(body: unknown): string | undefined {
  if (body === undefined) return undefined;
  return typeof body === "string" ? body : JSON.stringify(body);
}

/** One HTTP call from inside a runtime container (via /proof-probe http). */
export function probeHttp(exec: ServiceExec, service: string, req: HttpProbeRequest, execTimeoutMs = 60_000): HttpProbeResult {
  const payload = {
    method: req.method ?? "GET",
    url: req.url,
    ...(req.headers ? { headers: req.headers } : {}),
    ...(req.body !== undefined ? { body: serializeBody(req.body) } : {}),
    ...(req.timeoutMs !== undefined ? { timeout_ms: req.timeoutMs } : {}),
  };
  const r = exec(service, [PROBE_MOUNT, "http"], { input: JSON.stringify(payload), timeout: execTimeoutMs });
  const line = lastLine(r.out);
  try {
    const parsed = JSON.parse(line) as Partial<HttpProbeResult>;
    if (typeof parsed.status === "number") return { status: parsed.status, body: parsed.body ?? "", ...(parsed.error ? { error: parsed.error } : {}) };
    if (typeof parsed.error === "string") return { status: 0, body: "", error: parsed.error };
  } catch { /* fall through to DID-NOT-RUN */ }
  return { status: 0, body: "", error: didNotRun(r) };
}

export interface HttpBatchProbeRequest extends HttpProbeRequest {
  count: number;
}

/** Sequential HTTP calls from inside a runtime container (via /proof-probe http-batch). */
export function probeHttpBatch(exec: ServiceExec, service: string, req: HttpBatchProbeRequest, execTimeoutMs = 180_000): HttpProbeResult[] {
  const payload = {
    count: req.count,
    method: req.method ?? "GET",
    url: req.url,
    ...(req.headers ? { headers: req.headers } : {}),
    ...(req.body !== undefined ? { body: serializeBody(req.body) } : {}),
    ...(req.timeoutMs !== undefined ? { timeout_ms: req.timeoutMs } : {}),
  };
  const r = exec(service, [PROBE_MOUNT, "http-batch"], { input: JSON.stringify(payload), timeout: execTimeoutMs });
  const line = lastLine(r.out);
  try {
    const parsed = JSON.parse(line);
    if (Array.isArray(parsed)) return parsed as HttpProbeResult[];
  } catch { /* fall through to DID-NOT-RUN */ }
  return [{ status: 0, body: "", error: didNotRun(r) }];
}

/** Format a raw HTTP response the same way run.ts's hostileRuntime checks expect: `<status line> | <body snippet>`. */
export function formatRawHttpResponse(raw: string): string {
  const i = raw.indexOf("\r\n\r\n");
  const first = raw.split("\r\n")[0] || "NO-ANSWER";
  const body = i < 0 ? "" : raw.slice(i + 4, i + 200).replace(/\s+/gu, " ");
  return `${first} | ${body}`;
}

/** One raw TCP exchange from inside a runtime container (for absolute-form / foreign-Host open-proxy checks). */
export function probeRawTcp(exec: ServiceExec, service: string, req: { host: string; port: number; request: string; timeoutMs?: number }, execTimeoutMs = 60_000): string {
  const payload = { host: req.host, port: req.port, request: req.request, ...(req.timeoutMs !== undefined ? { timeout_ms: req.timeoutMs } : {}) };
  const r = exec(service, [PROBE_MOUNT, "raw"], { input: JSON.stringify(payload), timeout: execTimeoutMs });
  const line = lastLine(r.out);
  try {
    const parsed = JSON.parse(line) as { response?: string; error?: string };
    if (parsed.error) return parsed.error;
    if (typeof parsed.response === "string") return formatRawHttpResponse(parsed.response);
  } catch { /* fall through */ }
  return didNotRun(r);
}

export interface InspectProbeResult {
  uid: number;
  exists: Record<string, boolean>;
  readable?: boolean;
  read_err?: string;
  error?: string;
}

/** Filesystem, UID, and hex-key-file readability check inside a runtime container (never prints secret bytes). */
export function probeInspect(exec: ServiceExec, service: string, req: { exists?: string[]; hex64EnvFile?: string }, execTimeoutMs = 60_000): InspectProbeResult {
  const payload = {
    ...(req.exists ? { exists: req.exists } : {}),
    ...(req.hex64EnvFile ? { hex64_env_file: req.hex64EnvFile } : {}),
  };
  const r = exec(service, [PROBE_MOUNT, "inspect"], { input: JSON.stringify(payload), timeout: execTimeoutMs });
  const line = lastLine(r.out);
  try {
    const parsed = JSON.parse(line) as InspectProbeResult;
    if (typeof parsed.uid === "number") return { uid: parsed.uid, exists: parsed.exists ?? {}, ...(parsed.readable !== undefined ? { readable: parsed.readable } : {}), ...(parsed.read_err ? { read_err: parsed.read_err } : {}) };
  } catch { /* fall through */ }
  return { uid: -1, exists: {}, error: didNotRun(r) };
}

/** Stdin payload for `/proof-probe load` (used by killUnderLoad). */
export function loadSpec(opts: {
  url: string;
  method?: string;
  headers?: Record<string, string>;
  bodyTemplate?: Record<string, unknown>;
  uniqueField?: string;
  uniquePrefix?: string;
  durationMs: number;
  intervalMs: number;
  requestTimeoutMs: number;
}) {
  return {
    method: opts.method ?? "POST",
    url: opts.url,
    ...(opts.headers ? { headers: opts.headers } : {}),
    ...(opts.bodyTemplate ? { body_template: opts.bodyTemplate } : {}),
    ...(opts.uniqueField ? { unique_field: opts.uniqueField } : {}),
    ...(opts.uniquePrefix ? { unique_prefix: opts.uniquePrefix } : {}),
    duration_ms: opts.durationMs,
    interval_ms: opts.intervalMs,
    request_timeout_ms: opts.requestTimeoutMs,
  };
}

export const formatStatus = (r: HttpProbeResult): string => (r.error ? r.error : String(r.status));
export const formatStatusBody = (r: HttpProbeResult, maxLen: number): string => (r.error ? r.error : `${r.status} ${r.body.slice(0, maxLen)}`);
export function parseJsonBody(r: HttpProbeResult): { status: number; body: any } {
  if (r.error) return { status: 0, body: r.error };
  try { return { status: r.status, body: JSON.parse(r.body) }; } catch { return { status: r.status, body: null }; }
}
