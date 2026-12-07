// Characterization only: timing measurements cannot prove constant-time JS.
import { createServer } from "node:http";
import { readFile, readdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { resolve, extname } from "node:path";
const require = createRequire(new URL("../../web/package.json", import.meta.url));
const { chromium, firefox, webkit } = require("@playwright/test");
const dist = fileURLToPath(new URL("../../web/dist/", import.meta.url));
const workerPath = "/assets/" + (await readdir(resolve(dist, "assets"))).find(n => /^engine-worker-.*\.js$/.test(n));
const server = createServer(async (req, res) => {
  try {
    if (req.url === "/") { res.setHeader("Content-Type", "text/html"); res.end("<!doctype html><title>PQ timing characterization</title>"); return; }
    const path = resolve(dist, "." + new URL(req.url, "http://localhost").pathname);
    if (!path.startsWith(dist)) throw new Error("outside dist");
    res.setHeader("Content-Type", extname(path) === ".js" ? "application/javascript" : "application/octet-stream");
    res.end(await readFile(path));
  } catch { res.statusCode = 404; res.end(); }
});
await new Promise(r => server.listen(0, "127.0.0.1", r));
const results = { warning: "Characterization, not a constant-time proof. Real production engine Worker; fresh randomness; randomized interleaved equal-length password classes; timings include RPC and browser scheduling.", workerPath, browsers: {} };
try {
  for (const [name, launcher] of Object.entries({ chromium, firefox, webkit })) {
    const browser = await launcher.launch();
    try {
      const page = await browser.newPage();
      await page.goto(`http://127.0.0.1:${server.address().port}`);
      const samples = Number(process.env.PQ_TIMING_SAMPLES ?? 200);
      results.browsers[name] = await page.evaluate(async ({ workerPath, samples }) => {
        const worker = new Worker(workerPath, { type: "module" });
        let sequence = 0;
        const pending = new Map();
        worker.onmessage = ({ data }) => {
          const item = pending.get(data.id);
          if (!item) return;
          pending.delete(data.id);
          if (data.error) item.reject(new Error(data.error)); else item.resolve(data.result);
        };
        worker.onerror = e => { for (const p of pending.values()) p.reject(new Error(e.message)); pending.clear(); };
        const call = (method, args) => new Promise((resolve, reject) => {
          const id = ++sequence; pending.set(id, { resolve, reject }); worker.postMessage({ id, method, args });
        });
        const timed = async (method, args) => { const t = performance.now(); const value = await call(method, args); return [value, performance.now() - t]; };
        const rows = [], gaps = [];
        let previous = performance.now();
        const timer = setInterval(() => { const now = performance.now(); gaps.push(now - previous); previous = now; }, 5);
        const one = async (group, record) => {
          // Same 32-byte length. Class differs in password bytes, and alternates
          // valid/mismatched passwords to exercise implicit rejection at finish.
          const p = new Uint8Array(32).fill(group < 2 ? 0x31 : 0xf1), q = p.slice();
          if (group % 2) q[0] ^= 1;
          const [a, start] = await timed("pqStart", [p, "peer-transfer", "timing-room", ["sas-v1"]]);
          const [b, respond] = await timed("pqRespond", [q, "peer-transfer", "timing-room", a.frame, ["sas-v1"]]);
          const [c, finishInitiator] = await timed("pqFinish", [a.handle, b.frame]);
          const [d, finishResponder] = await timed("pqFinish", [b.handle, c.frame]);
          const agrees = c.keys.key.every((v, i) => v === d.keys.key[i]);
          if (agrees !== (group % 2 === 0)) throw new Error("Incorrect key agreement during timing run");
          for (const keys of [c.keys, d.keys]) for (const value of Object.values(keys)) value.fill(0);
          p.fill(0); q.fill(0);
          if (record) rows.push({ group, start, respond, finishInitiator, finishResponder });
        };
        try {
          for (let i = 0; i < 32; i++) await one(i % 4, false);
          const schedule = Array.from({ length: samples * 4 }, (_, i) => i % 4);
          for (let i = schedule.length - 1; i > 0; i--) {
            const j = crypto.getRandomValues(new Uint32Array(1))[0] % (i + 1);
            [schedule[i], schedule[j]] = [schedule[j], schedule[i]];
          }
          for (const group of schedule) await one(group, true);
          const summary = values => {
            const sorted = values.slice().sort((a,b) => a-b), n = values.length;
            const mean = values.reduce((a,b) => a+b,0)/n;
            return { n, mean, variance: values.reduce((a,b) => a+(b-mean)**2,0)/(n-1), median: sorted[Math.floor(n/2)], p95: sorted[Math.floor(n*.95)], max: sorted[n-1] };
          };
          const groups = Array.from({ length: 4 }, (_, group) => Object.fromEntries(["start","respond","finishInitiator","finishResponder"].map(k => [k, summary(rows.filter(r => r.group === group).map(r => r[k]))])));
          const contrasts = [];
          for (const [a,b] of [[0,1],[2,3],[0,2],[1,3]]) for (const operation of ["start","respond","finishInitiator","finishResponder"]) {
            const x = groups[a][operation], y = groups[b][operation], se = Math.sqrt(x.variance/x.n + y.variance/y.n);
            contrasts.push({ a,b,operation, deltaMeanMs: x.mean-y.mean, welchT: se ? (x.mean-y.mean)/se : 0 });
          }
          return { userAgent: navigator.userAgent, samplesPerGroup: samples, groups, contrasts, mainThreadHeartbeatMs: summary(gaps), rows };
        } finally { clearInterval(timer); worker.terminate(); }
      }, { workerPath, samples });
      console.log(`${name}: ${samples * 4} fresh exchanges; main-thread heartbeat p95=${results.browsers[name].mainThreadHeartbeatMs.p95.toFixed(1)} ms`);
    } finally { await browser.close(); }
  }
  await writeFile(new URL("browser-timing-results.json", import.meta.url), JSON.stringify(results, null, 2) + "\n");
} finally { await new Promise(r => server.close(r)); }
