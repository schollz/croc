import { execFileSync, spawn } from "node:child_process";
import { mkdirSync, rmSync } from "node:fs";
import { createConnection } from "node:net";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const webDirectory = dirname(dirname(fileURLToPath(import.meta.url)));
const artifactDirectory = join(webDirectory, ".e2e");
const binaryName = process.env.CROC_E2E_BINARY_NAME;
const crocBinaryPath = join(artifactDirectory, binaryName ?? "croc");
const webBinaryPath = `${crocBinaryPath}-web`;
const frozenWebBinaryPath = `${crocBinaryPath}-frozen-web`;
const faultProxyPath = `${crocBinaryPath}-fault-proxy`;
const storeDirectory = join(artifactDirectory, `${binaryName ?? "croc"}-store`);
const relayPorts = process.env.CROC_E2E_RELAY_PORTS;
const vitePort = process.env.CROC_E2E_VITE_PORT;

if (!relayPorts || !vitePort || !binaryName) {
  throw new Error("The Playwright configuration did not provide E2E ports");
}

mkdirSync(artifactDirectory, { recursive: true });
rmSync(storeDirectory, { recursive: true, force: true });
mkdirSync(storeDirectory, { recursive: true });
execFileSync("go", ["build", "-o", crocBinaryPath, ".."], {
  cwd: webDirectory,
  stdio: "inherit",
});
execFileSync("go", ["build", "-o", webBinaryPath, "../cmd/croc-web"], {
  cwd: webDirectory,
  stdio: "inherit",
});

const children = [];
let stopping = false;

function shutdown(exitCode) {
  if (stopping) return;
  stopping = true;
  for (const child of children) {
    if (child.exitCode === null && child.signalCode === null) {
      child.kill("SIGTERM");
    }
  }
  const forceTimer = setTimeout(() => {
    for (const child of children) {
      if (child.exitCode === null && child.signalCode === null) {
        child.kill("SIGKILL");
      }
    }
    process.exit(exitCode);
  }, 2_000);
  forceTimer.unref();
  setTimeout(() => process.exit(exitCode), 2_100);
}

function start(name, command, args, options = {}) {
  const child = spawn(command, args, {
    cwd: webDirectory,
    env: process.env,
    stdio: "inherit",
    ...options,
  });
  children.push(child);
  child.once("error", (error) => {
    console.error(`[e2e:${name}] ${error.message}`);
    shutdown(1);
  });
  child.once("exit", (code, signal) => {
    if (!stopping) {
      console.error(
        `[e2e:${name}] exited unexpectedly (${signal ?? code ?? "unknown"})`,
      );
      shutdown(code || 1);
    }
  });
  return child;
}

function waitForTCP(port, timeoutMs = 20_000) {
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve, reject) => {
    const attempt = () => {
      const socket = createConnection({
        host: "127.0.0.1",
        port: Number(port),
      });
      socket.once("connect", () => {
        socket.destroy();
        resolve();
      });
      socket.once("error", () => {
        socket.destroy();
        if (Date.now() >= deadline) {
          reject(new Error(`Timed out waiting for 127.0.0.1:${port}`));
        } else {
          setTimeout(attempt, 50);
        }
      });
    };
    attempt();
  });
}

async function waitForHTTP(url, timeoutMs = 20_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(url);
      if (response.ok) return;
    } catch {
      // The embedded server is still starting.
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

process.once("SIGINT", () => shutdown(130));
process.once("SIGTERM", () => shutdown(0));
process.once("SIGHUP", () => shutdown(0));
process.once("exit", () => {
  rmSync(crocBinaryPath, { force: true });
  rmSync(webBinaryPath, { force: true });
  rmSync(frozenWebBinaryPath, { force: true });
  rmSync(faultProxyPath, { force: true });
  rmSync(storeDirectory, { recursive: true, force: true });
  rmSync(`${storeDirectory}-frozen`, { recursive: true, force: true });
});

const [controlPort] = relayPorts.split(",");
const realControlPort = process.env.CROC_E2E_REAL_CONTROL_PORT ?? controlPort;
const realRelayPorts = [realControlPort, ...relayPorts.split(",").slice(1)].join(",");
start("relay", crocBinaryPath, [
  "--pass",
  "pass123",
  "relay",
  // The full browser matrix repeatedly joins the same fixtures from localhost.
  "--source-join-limit",
  "10000",
  "--room-join-limit",
  "10000",
  "--host",
  "127.0.0.1",
  "--ports",
  realRelayPorts,
]);
await waitForTCP(realControlPort);
if (process.env.CROC_E2E_FAULT_URL) {
  execFileSync("go", ["build", "-o", faultProxyPath, "./testdata/adversarial-relay"], { cwd: webDirectory, stdio: "inherit" });
  start("fault-proxy", faultProxyPath, [
    "--listen", `127.0.0.1:${controlPort}`,
    "--upstream", `127.0.0.1:${realControlPort}`,
    "--api", new URL(process.env.CROC_E2E_FAULT_URL).host,
  ]);
  await waitForHTTP(`${process.env.CROC_E2E_FAULT_URL}/events`);
}
await waitForTCP(controlPort);

start(
  "server",
  webBinaryPath,
  [
    "--pass",
    "pass123",
    "--relays",
    "127.0.0.1",
    "--ports",
    relayPorts,
    "--store-dir",
    storeDirectory,
    "--store-min-free",
    "1B",
    "--store-create-rate",
    "1000",
    "--store-downloads",
    "3",
    `127.0.0.1:${vitePort}`,
  ],
  process.env.CROC_E2E_PRIVACY === "1"
    ? {
        env: {
          ...process.env,
          UMAMI_URL: "https://analytics.example.invalid",
          UMAMI_WEBSITE_ID: "test-site",
          GOOGLE_ADSENSE: "ca-pub-test",
        },
      }
    : {},
);
await waitForHTTP(`http://127.0.0.1:${vitePort}/healthz`);

if (process.env.CROC_E2E_FROZEN_SOURCE) {
  const source = process.env.CROC_E2E_FROZEN_SOURCE;
  execFileSync(
    "go",
    ["build", "-buildvcs=false", "-o", frozenWebBinaryPath, "./cmd/croc-web"],
    { cwd: source, stdio: "inherit" },
  );
  const port = process.env.CROC_E2E_FROZEN_WEB_PORT;
  start("frozen-server", frozenWebBinaryPath, [
    "--pass",
    "pass123",
    "--relays",
    "127.0.0.1",
    "--ports",
    relayPorts,
    "--store-dir",
    `${storeDirectory}-frozen`,
    "--store-min-free",
    "1B",
    `127.0.0.1:${port}`,
  ]);
  await waitForHTTP(`http://127.0.0.1:${port}/healthz`);
}

await new Promise(() => {});
