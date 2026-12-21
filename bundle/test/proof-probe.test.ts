// Unit and integration tests for the D103 Go proof-probe binary and its TypeScript wrapper (bundle/test/proof/probe.ts).
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { GO_CACHE_VOLUME } from "../lib/go-build.ts";
import {
  PROBE_MOUNT,
  UNREACHABLE,
  buildProofProbe,
  dockerArchToGoArch,
  formatRawHttpResponse,
  formatStatus,
  formatStatusBody,
  loadSpec,
  parseJsonBody,
  probeDns,
  probeHttp,
  probeHttpBatch,
  probeInspect,
  probeRawTcp,
  probeTcp,
  usesProofProbe,
} from "./proof/probe.ts";
import type { CmdResult, HostRun, ServiceExec } from "./proof/probe.ts";

const APP = new URL("../../", import.meta.url).pathname.replace(/\/$/u, "");

test("usesProofProbe routes rt-* containers to /proof-probe and leaves Node services on node -e", () => {
  for (const s of ["rt-glow-salon", "rt-shop-02", "rt-shop-80", "rt-listings"]) assert.equal(usesProofProbe(s), true, s);
  for (const s of ["ops", "relay", "panel", "panel-probe", "g-glow-salon-razorpay"]) assert.equal(usesProofProbe(s), false, s);
});

test("dockerArchToGoArch normalizes Linux Docker architectures to GOARCH", () => {
  assert.equal(dockerArchToGoArch("x86_64\n"), "amd64");
  assert.equal(dockerArchToGoArch("amd64"), "amd64");
  assert.equal(dockerArchToGoArch("aarch64\n"), "arm64");
  assert.equal(dockerArchToGoArch("arm64"), "arm64");
});

test("buildProofProbe uses host go fast path with static Linux flags and 0755 permissions", () => {
  const dir = mkdtempSync(join(tmpdir(), "geo-probe-build-"));
  try {
    const outFile = join(dir, "proof-probe");
    const calls: { cmd: string; args: string[]; env?: NodeJS.ProcessEnv; cwd?: string }[] = [];
    const run: HostRun = (cmd, args, o) => {
      calls.push({ cmd, args, env: o?.env, cwd: o?.cwd });
      if (cmd === "docker" && args[0] === "info") return { code: 0, out: "aarch64\n", err: "" };
      if (cmd === "go" && args[0] === "build") {
        const target = args[args.indexOf("-o") + 1];
        assert.notEqual(target, outFile, "builds to temp file before atomic rename");
        writeFileSync(target, "#!/bin/sh\n", { mode: 0o644 });
        return { code: 0, out: "", err: "" };
      }
      return { code: 1, out: "", err: "unexpected" };
    };
    const r = buildProofProbe({ appDir: APP, outFile, run });
    assert.deepEqual(r, { ok: true, path: outFile, method: "go", arch: "arm64" });
    assert.equal(statSync(outFile).mode & 0o777, 0o755);
    const goCall = calls.find((c) => c.cmd === "go")!;
    assert.equal(goCall.cwd, join(APP, "go"));
    assert.equal(goCall.env?.CGO_ENABLED, "0");
    assert.equal(goCall.env?.GOOS, "linux");
    assert.equal(goCall.env?.GOARCH, "arm64");
    assert.equal(goCall.env?.GOTOOLCHAIN, "local");
    assert.ok(goCall.args.includes("./cmd/proof-probe"));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("buildProofProbe falls back to the pinned Docker Go builder when host go is unavailable", () => {
  const dir = mkdtempSync(join(tmpdir(), "geo-probe-fallback-"));
  try {
    const outFile = join(dir, "proof-probe");
    const release = JSON.parse(readFileSync(join(APP, "bundle", "release.json"), "utf8")) as Record<string, string>;
    const calls: { cmd: string; args: string[] }[] = [];
    const run: HostRun = (cmd, args) => {
      calls.push({ cmd, args });
      if (cmd === "docker" && args[0] === "info") return { code: 0, out: "x86_64\n", err: "" };
      if (cmd === "go") return { code: 127, out: "", err: "go: command not found" };
      if (cmd === "docker" && args[0] === "run") {
        const containerOut = args[args.indexOf("-o") + 1];
        assert.ok(containerOut.startsWith("/out/"), "writes inside /out mount");
        const hostTarget = join(dir, containerOut.slice("/out/".length));
        assert.notEqual(hostTarget, outFile, "builds to temp file before atomic rename");
        writeFileSync(hostTarget, "elf-binary");
        return { code: 0, out: "", err: "" };
      }
      return { code: 1, out: "", err: "unexpected" };
    };
    const r = buildProofProbe({ appDir: APP, outFile, run });
    assert.deepEqual(r, { ok: true, path: outFile, method: "docker", arch: "amd64" });
    const dockerRun = calls.find((c) => c.cmd === "docker" && c.args[0] === "run")!.args;
    assert.ok(dockerRun.includes(`golang@${release.go_image_digest}`), "uses pinned builder digest");
    assert.ok(dockerRun.includes(`${join(APP, "go")}:/src:ro`), "mounts go/ read-only");
    assert.ok(dockerRun.includes(`${GO_CACHE_VOLUME}:/go`), "reuses Go cache volume");
    assert.ok(dockerRun.includes("GOARCH=amd64"));
    assert.equal(statSync(outFile).mode & 0o777, 0o755);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("probeTcp and probeDns dispatch rt-* to /proof-probe and Node services to node -e, and flag missing binaries as DID-NOT-RUN", () => {
  const seen: { service: string; args: string[] }[] = [];
  const exec: ServiceExec = (service, args) => {
    seen.push({ service, args });
    if (service === "rt-broken") return { code: 126, out: "", err: 'exec: "/proof-probe": stat /proof-probe: no such file or directory' };
    if (args[1] === "tcp") return { code: 0, out: "ERR ENETUNREACH\n", err: "" };
    if (args[1] === "dns") return { code: 0, out: "ERR EAI_AGAIN\n", err: "" };
    return { code: 0, out: "REACHED\n", err: "" };
  };

  const rtOut = probeTcp(exec, "rt-glow-salon", "1.1.1.1", 443);
  assert.equal(rtOut, "ERR ENETUNREACH");
  assert.match(rtOut, UNREACHABLE);
  assert.deepEqual(seen[0], { service: "rt-glow-salon", args: [PROBE_MOUNT, "tcp", "1.1.1.1", "443", "3000"] });

  const opsOut = probeTcp(exec, "ops", "10.0.0.5", 8190);
  assert.equal(opsOut, "REACHED");
  assert.equal(seen[1].args[0], "node");
  assert.equal(seen[1].args[1], "-e");

  const dnsOut = probeDns(exec, "rt-glow-salon", "api.razorpay.com");
  assert.equal(dnsOut, "ERR EAI_AGAIN");
  assert.deepEqual(seen[2], { service: "rt-glow-salon", args: [PROBE_MOUNT, "dns", "api.razorpay.com", "5000"] });

  const broken = probeTcp(exec, "rt-broken", "1.1.1.1", 443);
  assert.match(broken, /^DID-NOT-RUN \(/u);
  assert.equal(UNREACHABLE.test(broken), false, "DID-NOT-RUN must never satisfy UNREACHABLE");
});

test("HTTP, raw TCP, inspect, and load helpers format outputs and surface probe failures cleanly", () => {
  assert.equal(formatStatus({ status: 200, body: "ok" }), "200");
  assert.equal(formatStatus({ status: 0, body: "", error: "DID-NOT-RUN (oops)" }), "DID-NOT-RUN (oops)");
  assert.equal(formatStatusBody({ status: 403, body: '{"guard":"deny"}' }, 10), '403 {"guard":"');
  assert.deepEqual(parseJsonBody({ status: 202, body: '{"guard":{"decision":"hold"}}' }), { status: 202, body: { guard: { decision: "hold" } } });
  assert.deepEqual(parseJsonBody({ status: 500, body: "not-json" }), { status: 500, body: null });
  assert.deepEqual(parseJsonBody({ status: 0, body: "", error: "boom" }), { status: 0, body: "boom" });
  assert.equal(
    formatRawHttpResponse("HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain\r\n\r\nnot   allowed\nhere"),
    "HTTP/1.1 403 Forbidden | not allowed here",
  );
  assert.equal(formatRawHttpResponse(""), "NO-ANSWER | ");

  const spec = loadSpec({
    url: "http://g-glow-salon-razorpay:8080/v1/payment_links",
    headers: { authorization: "Bearer tok" },
    bodyTemplate: { amount: 20000 },
    uniqueField: "reference_id",
    uniquePrefix: "load-",
    durationMs: 24_000,
    intervalMs: 80,
    requestTimeoutMs: 2500,
  });
  assert.deepEqual(spec, {
    method: "POST",
    url: "http://g-glow-salon-razorpay:8080/v1/payment_links",
    headers: { authorization: "Bearer tok" },
    body_template: { amount: 20000 },
    unique_field: "reference_id",
    unique_prefix: "load-",
    duration_ms: 24_000,
    interval_ms: 80,
    request_timeout_ms: 2500,
  });

  const failingExec: ServiceExec = () => ({ code: 127, out: "", err: "not found" });
  const h = probeHttp(failingExec, "rt-glow-salon", { url: "http://g-model:8080/v1/chat/completions" });
  assert.match(h.error ?? "", /^DID-NOT-RUN/u);
  const batchErr = probeHttpBatch(failingExec, "rt-glow-salon", { count: 2, url: "http://x" });
  assert.equal(batchErr.length, 1);
  assert.equal(batchErr[0].status, 0);
  assert.match(batchErr[0].error ?? "", /^DID-NOT-RUN/u);
  assert.match(probeRawTcp(failingExec, "rt-glow-salon", { host: "x", port: 80, request: "GET / HTTP/1.1\r\n\r\n" }), /^DID-NOT-RUN/u);
  assert.match(probeInspect(failingExec, "rt-glow-salon", { exists: ["/var/run/docker.sock"] }).error ?? "", /^DID-NOT-RUN/u);
});

test("real compiled Go proof-probe binary executes every probe type end-to-end", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "geo-probe-e2e-"));
  const bin = join(dir, "proof-probe");
  const built = spawnSync("go", ["build", "-o", bin, "./cmd/proof-probe"], {
    cwd: join(APP, "go"),
    encoding: "utf8",
    env: { ...process.env, GOTOOLCHAIN: "local" },
  });
  if (built.status !== 0 || !existsSync(bin)) {
    rmSync(dir, { recursive: true, force: true });
    t.skip(`local go toolchain unavailable: ${(built.stderr || built.stdout).trim().slice(0, 120)}`);
    return;
  }
  chmodSync(bin, 0o755);

  const keyFile = join(dir, "record_key");
  const secretHex = "0123456789abcdef".repeat(4);
  writeFileSync(keyFile, `${secretHex}\n`, { mode: 0o600 });

  // Run the test HTTP and raw TCP servers in a child process so spawnSync inside localExec does not block their event loop.
  const serverCode = `
    const http = require("node:http");
    const net = require("node:net");
    let pushHits = 0;
    const hs = http.createServer((req, res) => {
      let body = "";
      req.on("data", (c) => { body += c.toString(); });
      req.on("end", () => {
        if (req.url === "/v1/push/customer") {
          pushHits++;
          if (pushHits > 2) {
            res.writeHead(403, { "content-type": "application/json" });
            res.end(JSON.stringify({ guard: { reason_code: "limit_exceeded" } }));
            return;
          }
          res.writeHead(201, { "content-type": "application/json" });
          res.end(JSON.stringify({ ok: true }));
          return;
        }
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify({ ok: true, method: req.method, auth: req.headers.authorization || "", body }));
      });
    });
    const rs = net.createServer((sock) => {
      sock.once("data", () => {
        sock.end("HTTP/1.1 403 Forbidden\\r\\nContent-Type: application/json\\r\\n\\r\\n{\\"guard\\":{\\"decision\\":\\"deny\\"}}");
      });
    });
    hs.listen(0, "127.0.0.1", () => {
      rs.listen(0, "127.0.0.1", () => {
        console.log(JSON.stringify({ httpPort: hs.address().port, rawPort: rs.address().port }));
      });
    });
  `;
  const srv = spawn(process.execPath, ["-e", serverCode], { stdio: ["ignore", "pipe", "pipe"] });

  try {
    const { httpPort, rawPort } = await new Promise<{ httpPort: number; rawPort: number }>((resolve, reject) => {
      let buf = "";
      srv.stdout.on("data", (c: Buffer) => {
        buf += c.toString();
        const line = buf.split("\n")[0]?.trim();
        if (buf.includes("\n") && line) {
          try { resolve(JSON.parse(line)); } catch (e) { reject(e); }
        }
      });
      srv.once("exit", (code) => reject(new Error(`test server exited ${code}`)));
    });

    // Exec adapter: swaps /proof-probe for our locally compiled binary so every wrapper function runs against the real Go binary.
    const localExec: ServiceExec = (_service, args, o): CmdResult => {
      assert.equal(args[0], PROBE_MOUNT);
      const r = spawnSync(bin, args.slice(1), {
        encoding: "utf8",
        input: o?.input,
        timeout: o?.timeout ?? 30_000,
        env: { ...process.env, RECORD_KEY_FILE: keyFile },
      });
      return { code: r.status ?? 1, out: r.stdout ?? "", err: r.stderr ?? "" };
    };

    // If running inside a network-restricted sandbox where loopback connect returns EACCES, skip only the loopback checks.
    const tcp = probeTcp(localExec, "rt-glow-salon", "127.0.0.1", httpPort);
    if (tcp === "ERR EACCES") {
      t.skip("loopback TCP connect blocked by sandbox");
      return;
    }

    assert.equal(tcp, "REACHED");
    assert.match(probeDns(localExec, "rt-glow-salon", "localhost"), /^RESOLVED /u);

    const h = probeHttp(localExec, "rt-glow-salon", {
      method: "POST",
      url: `http://127.0.0.1:${httpPort}/v1/chat/completions`,
      headers: { authorization: "Bearer test-token", "content-type": "application/json" },
      body: { model: "gpt-4o-mini" },
    });
    assert.equal(h.status, 200);
    assert.equal(JSON.parse(h.body).auth, "Bearer test-token");

    const batch = probeHttpBatch(localExec, "rt-glow-salon", {
      count: 3,
      method: "POST",
      url: `http://127.0.0.1:${httpPort}/v1/push/customer`,
      headers: { authorization: "Bearer push-token", "content-type": "application/json" },
      body: { host: "fcm.googleapis.com" },
    });
    assert.equal(batch.length, 3);
    assert.deepEqual(batch.map((x) => x.status), [201, 201, 403]);
    assert.match(batch[2].body, /limit_exceeded/u);

    const raw = probeRawTcp(localExec, "rt-glow-salon", {
      host: "127.0.0.1",
      port: rawPort,
      request: "GET http://minio:9000/geo-snaps/ HTTP/1.1\r\nHost: minio:9000\r\nConnection: close\r\n\r\n",
    });
    assert.match(raw, /^HTTP\/1\.1 403 Forbidden \| .*"decision":"deny"/u);

    const ins = probeInspect(localExec, "rt-glow-salon", {
      exists: [keyFile, join(dir, "no-such-file")],
      hex64EnvFile: "RECORD_KEY_FILE",
    });
    assert.equal(ins.error, undefined);
    assert.equal(ins.uid, process.getuid?.());
    assert.equal(ins.exists[keyFile], true);
    assert.equal(ins.exists[join(dir, "no-such-file")], false);
    assert.equal(ins.readable, true);

    const loadRes = localExec("rt-glow-salon", [PROBE_MOUNT, "load"], {
      input: JSON.stringify(loadSpec({
        url: `http://127.0.0.1:${httpPort}/v1/payment_links`,
        method: "POST",
        headers: { "content-type": "application/json" },
        bodyTemplate: { amount: 20000 },
        uniqueField: "reference_id",
        uniquePrefix: "load-",
        durationMs: 200,
        intervalMs: 20,
        requestTimeoutMs: 1000,
      })),
    });
    const counts = JSON.parse(loadRes.out.trim()) as { ok: number; refused: number; unreachable: number; other: number };
    assert.ok(counts.ok > 0 && counts.unreachable === 0 && counts.other === 0, JSON.stringify(counts));
  } finally {
    srv.kill();
    rmSync(dir, { recursive: true, force: true });
  }
});
