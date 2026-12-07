// Loaded only by the protocol Worker when the peers select PQ.
import { start, respond, Suite, encodePublicContext } from "@schollz/pqpake";
import type { Result } from "@schollz/pqpake";
import { hkdf } from "@noble/hashes/hkdf.js";
import { hmac } from "@noble/hashes/hmac.js";
import { sha256 } from "@noble/hashes/sha2.js";
import { frame } from "./key";
import { bytesEqual, randomBytes, textEncoder } from "./bytes";
import { PQ_VERSION, PQ_SUITE, PQ_NONCE_SIZE } from "./pake-mode";
import type { PeerKeys } from "./engine-types";
import type { CrocMessage } from "./types";

const text = (s: string) => textEncoder.encode(s);
const int = (n: number) => {
  const b = new Uint8Array(8);
  new DataView(b.buffer).setBigUint64(0, BigInt(n), true);
  return b;
};
export function validatePQ(m: CrocMessage, step: number) {
  const sizes = [0, 99, 1759, 1600];
  if (
    step < 1 ||
    step > 3 ||
    m.t !== "pake" ||
    m.v !== PQ_VERSION ||
    m.n !== step ||
    m.m !== PQ_SUITE ||
    m.b2?.length !== PQ_NONCE_SIZE ||
    m.b?.length !== sizes[step]
  )
    throw new Error("Invalid PQ handshake frame");
  const features = m.f ?? [];
  if (
    !Array.isArray(features) ||
    features.length > 32 ||
    (step === 3 && features.length !== 0) ||
    features.some(
      (s) => typeof s !== "string" || !/^[\x21-\x7e]{1,64}$/.test(s),
    )
  )
    throw new Error("Invalid PQ feature advertisement");
}
function clone(m: CrocMessage): CrocMessage {
  return {
    t: "pake",
    v: m.v,
    n: m.n,
    m: m.m,
    b: m.b!.slice(),
    b2: m.b2!.slice(),
    f: m.f?.slice(),
  };
}
function publicContext(purpose: string, room: string, nonce: Uint8Array) {
  if (
    !["peer-transfer", "local-ip-probe", "peer-ssh"].includes(purpose) ||
    !room ||
    nonce.length !== PQ_NONCE_SIZE
  )
    throw new Error("Incomplete PQ session context");
  const session = frame(
    text("croc/pq/session/v3"),
    int(PQ_VERSION),
    text(PQ_SUITE),
    text(room),
    text(purpose),
    nonce,
  );
  const a = frame(text("croc/pq/participant/v3"), text("receiver"));
  const b = frame(text("croc/pq/participant/v3"), text("sender"));
  return encodePublicContext(session, a, b);
}
function transcriptFrame(m: CrocMessage) {
  return frame(
    text("pake"),
    int(m.v!),
    int(m.n!),
    text(m.m!),
    m.b2!,
    m.b!,
    frame(...(m.f ?? []).map(text)),
  );
}
export function derivePQKeys(
  result: Result,
  purpose: string,
  room: string,
  frames: [CrocMessage, CrocMessage, CrocMessage],
): PeerKeys {
  try {
    frames.forEach((m, index) => {
      validatePQ(m, index + 1);
      if (!bytesEqual(m.b2!, frames[0].b2!))
        throw new Error("PQ session nonce changed");
    });
    const context = publicContext(purpose, room, frames[0].b2!);
    const transcript = frame(
      text("croc/pq/channel/v3"),
      context,
      ...frames.map(transcriptFrame),
      result.transcriptHash,
    );
    const material = hkdf(sha256, result.key, frames[0].b2!, transcript, 96);
    try {
      return {
        key: material.slice(0, 32),
        confirmationA: hmac(sha256, material.subarray(32, 64), transcript),
        confirmationB: hmac(sha256, material.subarray(64, 96), transcript),
        sasRoot: hkdf(
          sha256,
          result.key,
          frames[0].b2!,
          frame(text("croc/sas/root/pq/v3"), transcript),
          32,
        ),
        sessionID: sha256(transcript),
      };
    } finally {
      material.fill(0);
    }
  } finally {
    result.key.fill(0);
  }
}
export type PQFinish = { frame?: CrocMessage; keys: PeerKeys };
export interface PQHandshake {
  finish(frame: CrocMessage): PQFinish;
  destroy(): void;
}
export function startPQ(
  password: Uint8Array,
  purpose: string,
  room: string,
  features: string[],
): { state: PQHandshake; frame: CrocMessage } {
  const nonce = randomBytes(PQ_NONCE_SIZE),
    context = publicContext(purpose, room, nonce);
  const initial = start(Suite.CPaceOQUAKEP384MLKEM1024, password, context);
  let state: typeof initial.state | undefined = initial.state;
  const first: CrocMessage = {
    t: "pake",
    v: PQ_VERSION,
    n: 1,
    m: PQ_SUITE,
    b2: nonce,
    b: initial.message,
    f: features.slice(),
  };
  try {
    validatePQ(first, 1);
  } catch (error) {
    state.destroy();
    throw error;
  }
  const stored = clone(first);
  return {
    frame: first,
    state: {
      finish(second) {
        if (!state) throw new Error("PQ state already consumed");
        const current = state;
        state = undefined;
        try {
          validatePQ(second, 2);
          second = clone(second);
          if (!bytesEqual(stored.b2!, second.b2!))
            throw new Error("PQ session nonce changed");
          const completed = current.finish(second.b!);
          const third: CrocMessage = {
            t: "pake",
            v: PQ_VERSION,
            n: 3,
            m: PQ_SUITE,
            b2: stored.b2!.slice(),
            b: completed.message,
          };
          return {
            frame: third,
            keys: derivePQKeys(completed.result, purpose, room, [
              stored,
              second,
              third,
            ]),
          };
        } finally {
          current.destroy();
        }
      },
      destroy() {
        state?.destroy();
        state = undefined;
      },
    },
  };
}
export function respondPQ(
  password: Uint8Array,
  purpose: string,
  room: string,
  first: CrocMessage,
  features: string[],
): { state: PQHandshake; frame: CrocMessage } {
  validatePQ(first, 1);
  first = clone(first);
  const context = publicContext(purpose, room, first.b2!);
  const response = respond(
    Suite.CPaceOQUAKEP384MLKEM1024,
    password,
    context,
    new Uint8Array(),
    first.b!,
  );
  let state: typeof response.state | undefined = response.state;
  const second: CrocMessage = {
    t: "pake",
    v: PQ_VERSION,
    n: 2,
    m: PQ_SUITE,
    b2: first.b2!.slice(),
    b: response.message,
    f: features.slice(),
  };
  try {
    validatePQ(second, 2);
  } catch (error) {
    state.destroy();
    throw error;
  }
  const stored = clone(second);
  return {
    frame: second,
    state: {
      finish(third) {
        if (!state) throw new Error("PQ state already consumed");
        const current = state;
        state = undefined;
        try {
          validatePQ(third, 3);
          third = clone(third);
          if (!bytesEqual(first.b2!, third.b2!))
            throw new Error("PQ session nonce changed");
          return {
            keys: derivePQKeys(current.finish(third.b!), purpose, room, [
              first,
              stored,
              third,
            ]),
          };
        } finally {
          current.destroy();
        }
      },
      destroy() {
        state?.destroy();
        state = undefined;
      },
    },
  };
}
