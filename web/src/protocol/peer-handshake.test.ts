// @vitest-environment node
import { expect, it, vi } from "vitest";
import { ProtocolOperations } from "./operations";
import { peerHandshake } from "./peer-handshake";
import type { CrocMessage } from "./types";
import type { CrocSocket } from "./transport";
import type { PakeMode } from "./pake-mode";

const { owner } = vi.hoisted(() => ({
  owner: { operations: undefined as unknown },
}));
vi.mock("./engine", () => ({ protocolEngine: () => owner.operations }));
class Wire {
  other!: Wire;
  inbox: CrocMessage[] = [];
  pending?: { resolve: (m: CrocMessage) => void; reject: (e: Error) => void };
  failure?: Error;
  frames: CrocMessage[] = [];
  change = (m: CrocMessage) => m;
  send(m: CrocMessage) {
    if (this.failure) throw this.failure;
    const frame = this.change(structuredClone(m));
    this.frames.push(frame);
    if (this.other.pending) {
      this.other.pending.resolve(frame);
      this.other.pending = undefined;
    } else this.other.inbox.push(frame);
  }
  receive() {
    if (this.failure) return Promise.reject(this.failure);
    const m = this.inbox.shift();
    if (m) return Promise.resolve(m);
    return new Promise<CrocMessage>((resolve, reject) => {
      this.pending = { resolve, reject };
    });
  }
  close(error: Error) {
    this.failure = error;
    this.pending?.reject(error);
    this.pending = undefined;
  }
}
vi.mock("./relay", () => ({
  sendControl: async (socket: Wire, m: CrocMessage) => socket.send(m),
  receiveControl: async (socket: Wire) => socket.receive(),
}));
async function pair(
  alter: string,
  senderMode: PakeMode | undefined = "pq",
  receiverMode: PakeMode | undefined = "pq",
) {
  const ops = new ProtocolOperations();
  owner.operations = new Proxy(ops, {
    get(target, property) {
      const value = Reflect.get(target, property);
      return typeof value === "function"
        ? async (...args: unknown[]) => value.apply(target, args)
        : value;
    },
  });
  const a = new Wire(),
    b = new Wire();
  a.other = b;
  b.other = a;
  const abort = new AbortController();
  const mutate = (m: CrocMessage) => {
    if (m.t === "pake") {
      if (m.v === 2 && alter === "offer") m.f = [...(m.f ?? []), "tampered"];
      if (m.v === 2 && alter === "stripped capability")
        m.f = m.f?.filter((f) => f !== "pake-pq-v3");
      if (alter === `features${m.n}`) m.f = [];
      if (alter === `payload${m.n}`) m.b![m.b!.length - 1] ^= 1;
      if (alter === `nonce${m.n}`) m.b2![0] ^= 1;
      if (alter === `step${m.n}`) m.n = 4;
      if (alter === "cancel" && m.n === 2) {
        abort.abort();
        a.close(new Error("cancelled"));
        b.close(new Error("cancelled"));
      }
    } else if (m.t === "pake-select" && alter === "selection fields") {
      m.n = 1;
    } else if (alter === "confirmation fields" && m.t === "pake-confirm") {
      m.f = {} as string[];
    } else if (
      alter === "confirmationA" &&
      m.t === "pake-confirm" &&
      a.frames.some((f) => f.n === 3)
    )
      m.b![0] ^= 1;
    return m;
  };
  a.change = b.change = mutate;
  const track = (promise: ReturnType<typeof peerHandshake>) =>
    promise.catch((e) => {
      a.close(e);
      b.close(e);
      throw e;
    });
  const results = await Promise.allSettled([
    track(
      peerHandshake(
        a as unknown as CrocSocket,
        false,
        alter === "default mode" ? undefined : receiverMode,
        "room",
        "password",
        abort.signal,
      ),
    ),
    track(
      peerHandshake(
        b as unknown as CrocSocket,
        true,
        alter === "default mode" ? undefined : senderMode,
        "room",
        alter === "password" ? "wrong" : "password",
        abort.signal,
      ),
    ),
  ]);
  expect((ops as unknown as { pqs: Map<number, unknown> }).pqs.size).toBe(0);
  return { results, frames: [...a.frames, ...b.frames] };
}
it("runs all three PQ flights and mutual confirmation before returning matching keys", async () => {
  const { results, frames } = await pair("none");
  expect(results.every((r) => r.status === "fulfilled")).toBe(true);
  const [a, b] = results;
  if (a.status !== "fulfilled" || b.status !== "fulfilled")
    throw new Error("failed");
  expect(a.value.peerKeys).toEqual(b.value.peerKeys);
  expect(
    frames
      .filter((f) => f.t === "pake")
      .map((f) => f.n)
      .sort(),
  ).toEqual([1, 2, 3]);
  expect(frames.filter((f) => f.t === "pake-confirm")).toHaveLength(2);
});
it("omitting the mode prefers PQ on both peers", async () => {
  const { results, frames } = await pair("default mode");
  expect(results.every((r) => r.status === "fulfilled")).toBe(true);
  expect(frames.filter((m) => m.t === "pake-confirm").map((m) => m.v)).toEqual([3, 3]);
});
for (const alteration of [
  "password",
  "features1",
  "features2",
  "payload1",
  "payload2",
  "payload3",
  "nonce1",
  "nonce2",
  "nonce3",
  "step1",
  "step2",
  "step3",
  "confirmationA",
  "confirmation fields",
  "cancel",
]) {
  it(`PQ state machine rejects ${alteration} without returning a traffic key`, async () => {
    const { results, frames } = await pair(alteration);
    expect(results.every((r) => r.status === "rejected")).toBe(true);
    expect(frames.every((f) => f.t === "pake" || f.t === "pake-confirm")).toBe(
      true,
    );
  });
}
for (const [sender, receiver] of [
  ["pq", "spake2"],
  ["spake2", "pq"],
] as const) {
  it(`enforces ${sender} sender / ${receiver} receiver without fallback`, async () => {
    const { results } = await pair("none", sender, receiver);
    expect(results.every((r) => r.status === "rejected")).toBe(true);
  });
}

for (const [sender, receiver, pq] of [
  ["auto", "auto", true],
  ["pq", "auto", true],
  ["auto", "pq", true],
  ["spake2", "auto", false],
  ["auto", "spake2", false],
  ["spake2", "spake2", false],
] as const) {
  it(`negotiates ${sender} sender / ${receiver} receiver`, async () => {
    const { results, frames } = await pair("none", sender, receiver);
    const [a, b] = results;
    expect(results.every((r) => r.status === "fulfilled")).toBe(true);
    if (a.status !== "fulfilled" || b.status !== "fulfilled")
      throw new Error("failed");
    expect(a.value.peerKeys).toEqual(b.value.peerKeys);
    expect(
      frames
        .filter((m) => m.t === "pake-confirm")
        .every((m) => m.v === (pq ? 3 : 2)),
    ).toBe(true);
    if (pq)
      expect(
        frames
          .filter((m) => m.t === "pake" && m.v === 3)
          .map((m) => m.n)
          .sort(),
      ).toEqual([1, 2, 3]);
  });
}
for (const alteration of [
  "password",
  "offer",
  "selection fields",
  "features1",
  "payload2",
  "payload3",
  "confirmationA",
  "cancel",
]) {
  it(`auto rejects ${alteration} without retrying SPAKE2`, async () => {
    const { results, frames } = await pair(alteration, "auto", "auto");
    expect(results.every((r) => r.status === "rejected")).toBe(true);
    expect(frames.filter((m) => m.t === "pake" && m.v === 2)).toHaveLength(1);
  });
}
it("strict PQ rejects a stripped capability instead of falling back", async () => {
  const { results, frames } = await pair("stripped capability", "pq", "auto");
  expect(results.every((r) => r.status === "rejected")).toBe(true);
  expect(frames.filter((m) => m.t === "pake" && m.v === 2)).toHaveLength(1);
});
it("auto permits SPAKE2 when the peer does not advertise PQ", async () => {
  const { results, frames } = await pair("stripped capability", "auto", "auto");
  expect(results.every((r) => r.status === "fulfilled")).toBe(true);
  expect(frames.some((m) => m.v === 3)).toBe(false);
});
