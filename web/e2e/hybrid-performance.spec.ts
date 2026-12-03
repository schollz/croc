import { expect, test } from "@playwright/test";
import { writeFile } from "node:fs/promises";
import { disableWasm } from "./no-wasm";

test("hybrid worker startup, mobile viewport latency and retained memory", async ({
  page,
  context,
  browser,
  browserName,
}, info) => {
  const verify = await disableWasm(context);
  await page.goto("/");
  await page.getByRole("button", { name: "Send files", exact: true }).click();
  await page
    .locator('.send-panel input[type="file"]')
    .setInputFiles({
      name: "probe.bin",
      mimeType: "application/octet-stream",
      buffer: Buffer.from([1]),
    });
  await expect.poll(() => page.workers().length).toBeGreaterThan(0);
  const workerURL = page
    .workers()
    .find((w) => w.url().includes("engine-worker"))!
    .url();
  const cdp =
    browserName === "chromium"
      ? await browser.newBrowserCDPSession()
      : undefined;
  const before = cdp
    ? (await cdp.send("Target.getTargets")).targetInfos.map((t) => t.targetId)
    : [];
  const result = await page.evaluate(async (url) => {
    const start = performance.now(),
      worker = new Worker(url, { type: "module" });
    Object.assign(window, { __hybridPerfWorker: worker });
    let next = 0;
    const pending = new Map<
      number,
      { resolve(value: unknown): void; reject(reason: Error): void }
    >();
    worker.onmessage = (e) => {
      const { id, result, error } = e.data;
      const p = pending.get(id)!;
      pending.delete(id);
      if (error !== undefined) p.reject(new Error(error));
      else p.resolve(result);
    };
    const call = <T>(method: string, ...args: unknown[]) =>
      new Promise<T>((resolve, reject) => {
        const id = ++next;
        pending.set(id, { resolve: resolve as (v: unknown) => void, reject });
        worker.postMessage({ id, method, args });
      });
    const cold = await call<number>("hashInit");
    await call("hashRelease", cold);
    const startupMs = performance.now() - start;
    const times: number[] = [];
    let wireBytes = 0;
    for (let i = 0; i < 12; i++) {
      const started = performance.now();
      const password = new TextEncoder().encode("perf-password");
      const a = await call<{ handle: number; bytes: Uint8Array }>(
        "hybridInit",
        password,
        0,
        "p384",
        "peer-transfer",
        "perf-room",
        [],
      );
      const b = await call<{ handle: number }>(
        "hybridInit",
        password,
        1,
        "p384",
        "peer-transfer",
        "perf-room",
        [],
      );
      const response = await call<Uint8Array>(
        "hybridExchange",
        b.handle,
        a.bytes,
        [],
        [],
      );
      const ta = await call<Uint8Array>(
        "hybridExchange",
        a.handle,
        response,
        [],
        [],
      );
      const tb = await call<Uint8Array>("hybridConfirm", b.handle, ta);
      await call("hybridConfirm", a.handle, tb);
      await call("hybridKeys", a.handle);
      await call("hybridKeys", b.handle);
      wireBytes = a.bytes.length + response.length + ta.length + tb.length;
      times.push(performance.now() - started);
    }
    // The established AES chunk operation has no PAKE or KEM call per chunk.
    const cipher = await call<number>("cipherInit", new Uint8Array(32)),
      chunk = new Uint8Array(1 << 20);
    const encStart = performance.now();
    for (let i = 0; i < 16; i++)
      await call("encodeChunk", cipher, chunk, false);
    const aesMiBps = 16 / ((performance.now() - encStart) / 1000);
    await call("cipherRelease", cipher);
    return {
      startupMs,
      firstHandshakeMs: times[0],
      warmHandshakeMedianMs: times.slice(1).sort((a, b) => a - b)[5],
      wireBytes,
      aesMiBps,
    };
  }, workerURL);
  let workerHeap: unknown = "unavailable on this engine";
  if (cdp) {
    const targets = (await cdp.send("Target.getTargets")).targetInfos;
    const target = targets.find(
      (t) =>
        t.type === "worker" &&
        t.url === workerURL &&
        !before.includes(t.targetId),
    );
    expect(target).toBeDefined();
    const { sessionId } = await cdp.send("Target.attachToTarget", {
      targetId: target!.targetId,
      flatten: false,
    });
    let id = 0;
    const send = (method: string) =>
      new Promise<unknown>((resolve, reject) => {
        const request = ++id;
        const timer = setTimeout(() => {
          cdp.off("Target.receivedMessageFromTarget", onMessage);
          reject(new Error("worker memory probe timed out"));
        }, 10000);
        const onMessage = (event: { sessionId: string; message: string }) => {
          const m = JSON.parse(event.message);
          if (event.sessionId !== sessionId || m.id !== request) return;
          clearTimeout(timer);
          cdp.off("Target.receivedMessageFromTarget", onMessage);
          if (m.error) reject(new Error(m.error.message));
          else resolve(m.result);
        };
        cdp.on("Target.receivedMessageFromTarget", onMessage);
        void cdp
          .send("Target.sendMessageToTarget", {
            sessionId,
            message: JSON.stringify({ id: request, method }),
          })
          .catch(reject);
      });
    await send("HeapProfiler.collectGarbage");
    workerHeap = await send("Runtime.getHeapUsage");
    await cdp.detach();
  }
  const metrics = {
    project: info.project.name,
    viewport: info.project.use.viewport ?? "desktop default",
    ...result,
    workerHeap,
    note: "Local CPU; mobile viewport emulation is not physical mobile hardware. Wire bytes exclude JSON/base64/compression and transport framing.",
  };
  await info.attach("hybrid-performance", {
    body: JSON.stringify(metrics, null, 2),
    contentType: "application/json",
  });
  await writeFile(
    `.e2e/hybrid-performance-${info.project.name}.json`,
    JSON.stringify(metrics, null, 2) + "\n",
  );
  expect(result.wireBytes).toBeGreaterThan(3000);
  await page.evaluate(() =>
    (
      window as typeof window & { __hybridPerfWorker: Worker }
    ).__hybridPerfWorker.terminate(),
  );
  await verify();
});
