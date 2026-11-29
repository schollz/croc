import { describe, expect, it, vi } from "vitest";
import vectors from "../../../src/sas/testdata/vectors.json";
import { derivePeerKeys } from "./key";
import { hex } from "./bytes";
import type { CrocMessage, SASChallenge } from "./types";
import type { CrocSocket } from "./transport";
import { sasCommitment, sasHash, sasWords, verifySAS } from "./sas";

vi.mock("./relay", () => ({
  sendControl: (
    socket: { send(m: CrocMessage): Promise<void> },
    m: CrocMessage,
  ) => socket.send(m),
  receiveControl: (socket: { receive(): Promise<CrocMessage> }) =>
    socket.receive(),
}));

const decode = (s: string) =>
  Uint8Array.from(s.match(/../g) ?? [], (x) => parseInt(x, 16));
const peerKeys = () => ({
  key: decode(vectors[0].encryptionKey),
  sasRoot: decode(vectors[0].root),
  sessionID: decode(vectors[0].sessionID),
  confirmationA: new Uint8Array(32),
  confirmationB: new Uint8Array(32),
});

function pair(mutate = (_sender: number, m: CrocMessage) => m) {
  const queues: CrocMessage[][] = [[], []];
  const readers: Array<
    { resolve(m: CrocMessage): void; reject(e: Error): void } | undefined
  > = [];
  const controller = new AbortController();
  const messages: Array<{ sender: number; message: CrocMessage }> = [];
  const sockets = [0, 1].map((sender) => ({
    closedSignal: controller.signal,
    send: async (message: CrocMessage) => {
      controller.signal.throwIfAborted();
      message = mutate(sender, structuredClone(message));
      messages.push({ sender, message });
      const peer = 1 - sender;
      if (readers[peer]) {
        const reader = readers[peer]!;
        readers[peer] = undefined;
        reader.resolve(message);
      } else queues[peer].push(message);
    },
    receive: () => {
      if (queues[sender].length)
        return Promise.resolve(queues[sender].shift()!);
      if (controller.signal.aborted)
        return Promise.reject(controller.signal.reason);
      return new Promise<CrocMessage>((resolve, reject) => {
        readers[sender] = { resolve, reject };
      });
    },
    close: () => {
      const err = new Error("Connection closed");
      controller.abort(err);
      readers.forEach((reader) => reader?.reject(err));
    },
  })) as unknown as [CrocSocket, CrocSocket];
  return { sockets, messages };
}

describe("shared Go/TypeScript SAS vectors", () => {
  for (const v of vectors)
    it(`matches both languages, receiver=${v.receiverConfirm} sender=${v.senderConfirm}`, async () => {
      const keys = await derivePeerKeys(
        decode(v.sharedKey),
        decode(v.salt),
        "peer-transfer",
        v.room,
        v.curve,
        decode(v.initiator),
        decode(v.responder),
      );
      expect(hex(keys.sasRoot)).toBe(v.root);
      expect(hex(keys.sessionID)).toBe(v.sessionID);
      expect(hex(keys.key)).toBe(v.encryptionKey);
      expect(hex(keys.confirmationA)).toBe(v.confirmationA);
      expect(hex(keys.confirmationB)).toBe(v.confirmationB);
      expect(
        hex(
          await sasCommitment(
            keys.sessionID,
            "receiver",
            v.receiverConfirm,
            decode(v.receiverNonce),
          ),
        ),
      ).toBe(v.receiverCommit);
      expect(
        hex(
          await sasCommitment(
            keys.sessionID,
            "sender",
            v.senderConfirm,
            decode(v.senderNonce),
          ),
        ),
      ).toBe(v.senderCommit);
      const hash = await sasHash(
        keys.sasRoot,
        keys.sessionID,
        v.receiverConfirm,
        v.senderConfirm,
        decode(v.receiverNonce),
        decode(v.senderNonce),
      );
      expect(hex(hash)).toBe(v.hash);
      expect(sasWords(hash)).toEqual(v.words);
    });
  it("uses even then odd PGP lists in network byte order", () => {
    expect(sasWords(Uint8Array.of(0, 0))).toEqual(["aardvark", "adroitness"]);
    expect(sasWords(Uint8Array.of(255, 255))).toEqual(["zulu", "yucatan"]);
    expect(() => sasWords(new Uint8Array())).toThrow();
  });
});

describe("SAS session state machine", () => {
  for (const requests of [
    [true, false],
    [false, true],
    [true, true],
    [false, false],
  ])
    it(`requires both approvals when either requests: ${requests}`, async () => {
      const { sockets, messages } = pair();
      const challenges: SASChallenge[] = [];
      const verify = vi.fn(async (challenge: SASChallenge) => {
        challenges.push(challenge);
        expect(messages.filter((x) => x.message.t === "sas-init")).toHaveLength(
          2,
        );
        return true;
      });
      await Promise.all(
        sockets.map((control, i) =>
          verifySAS({
            control,
            key: new Uint8Array(32),
            peerKeys: peerKeys(),
            isSender: i === 0,
            confirm: requests[i],
            peerCapable: true,
            callbacks: { onVerifySAS: verify },
          }),
        ),
      );
      expect(verify).toHaveBeenCalledTimes(requests.some(Boolean) ? 2 : 0);
      if (requests.some(Boolean)) {
        expect(challenges[0]).toEqual(challenges[1]);
        expect(
          messages.filter((x) => x.message.t === "sas-result"),
        ).toHaveLength(2);
      } else
        expect(messages.map((x) => x.message.t)).toEqual([
          "sas-init",
          "sas-init",
        ]);
      // The wire contains commitments, nonces, and decisions, never words/hash.
      expect(
        messages.every((x) => !JSON.stringify(x.message).includes('"words"')),
      ).toBe(true);
    });

  for (const bad of [
    "session",
    "commitment",
    "reveal",
    "version",
    "early result",
    "early fileinfo",
    "reject",
    "missing verifier",
    "callback error",
  ])
    it(`aborts both sides for ${bad}`, async () => {
      const { sockets } = pair((sender, m) => {
        if (sender !== 0) return m;
        if (m.t === "sas-init") {
          if (bad === "session") m.b2 = new Uint8Array(32);
          if (bad === "commitment") m.b = new Uint8Array(32);
          if (bad === "version") m.v = 2;
          if (bad === "early result") m.t = "sas-result";
          if (bad === "early fileinfo") m.t = "fileinfo";
        }
        if (m.t === "sas-reveal" && bad === "reveal") m.b = new Uint8Array(32);
        return m;
      });
      const results = await Promise.allSettled(
        sockets.map((control, i) =>
          verifySAS({
            control,
            key: new Uint8Array(32),
            peerKeys: peerKeys(),
            isSender: i === 0,
            confirm: i === 0,
            peerCapable: true,
            callbacks: {
              onVerifySAS:
                bad === "missing verifier" && i === 0
                  ? undefined
                  : async () => {
                      if (bad === "callback error" && i === 0)
                        throw new Error("UI failed");
                      return !(bad === "reject" && i === 0);
                    },
            },
          }),
        ),
      );
      expect(results.map((r) => r.status)).toEqual(["rejected", "rejected"]);
    });

  it("cancels a pending human decision when the peer refuses", async () => {
    const { sockets } = pair();
    let cancelled = false;
    let ready!: () => void;
    const started = new Promise<void>((resolve) => {
      ready = resolve;
    });
    const result = await Promise.allSettled(
      sockets.map((control, i) =>
        verifySAS({
          control,
          key: new Uint8Array(32),
          peerKeys: peerKeys(),
          isSender: i === 0,
          confirm: true,
          peerCapable: true,
          callbacks: {
            onVerifySAS: async (_, signal) => {
              if (i === 0) {
                await started;
                return false;
              }
              ready();
              return new Promise<boolean>((resolve) =>
                signal.addEventListener(
                  "abort",
                  () => {
                    cancelled = true;
                    resolve(false);
                  },
                  { once: true },
                ),
              );
            },
          },
        }),
      ),
    );
    expect(result.every((r) => r.status === "rejected")).toBe(true);
    expect(cancelled).toBe(true);
  });

  it("fails closed with an unsupported peer when verification is requested", async () => {
    const { sockets } = pair();
    await expect(
      verifySAS({
        control: sockets[0],
        key: new Uint8Array(32),
        peerKeys: peerKeys(),
        isSender: true,
        confirm: true,
        peerCapable: false,
        callbacks: {},
      }),
    ).rejects.toThrow("upgrade both");
  });

  it("preserves legacy transfers without a verification request", async () => {
    const { sockets, messages } = pair();
    await verifySAS({
      control: sockets[0],
      key: new Uint8Array(32),
      peerKeys: peerKeys(),
      isSender: false,
      confirm: false,
      peerCapable: false,
      callbacks: {},
    });
    expect(messages).toEqual([]);
  });

  it("times out initialization after 30 seconds", async () => {
    vi.useFakeTimers();
    try {
      const { sockets } = pair();
      const run = verifySAS({
        control: sockets[0],
        key: new Uint8Array(32),
        peerKeys: peerKeys(),
        isSender: true,
        confirm: true,
        peerCapable: true,
        callbacks: {},
      });
      const check = expect(run).rejects.toThrow("timed out");
      await vi.advanceTimersByTimeAsync(30_000);
      await check;
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not time out while both humans are deciding", async () => {
    vi.useFakeTimers();
    try {
      const { sockets } = pair();
      let count = 0;
      let ready!: () => void;
      let approve!: (value: boolean) => void;
      const started = new Promise<void>((resolve) => { ready = resolve; });
      const decision = new Promise<boolean>((resolve) => { approve = resolve; });
      let finished = false;
      const run = Promise.all(sockets.map((control, i) => verifySAS({
        control, key: new Uint8Array(32), peerKeys: peerKeys(), isSender: i === 0,
        confirm: true, peerCapable: true, callbacks: { onVerifySAS: async () => {
          if (++count === 2) ready();
          return decision;
        } },
      }))).then(() => { finished = true; });
      await started;
      await vi.advanceTimersByTimeAsync(120_000);
      expect(finished).toBe(false);
      approve(true);
      await run;
      expect(finished).toBe(true);
    } finally { vi.useRealTimers(); }
  });
});
