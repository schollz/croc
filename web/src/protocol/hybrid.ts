import { rejectDuplicateJSON } from "./strict-json";
// Experimental croc peer v3. Byte schema: src/docs/HYBRID_HANDSHAKE.md.
import { ml_kem768 } from "@noble/post-quantum/ml-kem.js";
import { hmac } from "@noble/hashes/hmac.js";
import { sha256 } from "@noble/hashes/sha2.js";
import { parse } from "lossless-json";
import { Pake } from "./pake";
import { frame, identities, confirmPeerKey } from "./key";
import { bytesEqual, concatBytes, randomBytes, textEncoder } from "./bytes";
import type { PeerKeys } from "./engine-types";

export const HYBRID_VERSION = 3;
export const HYBRID_SUITE = "croc-pake-p384-mlkem768-v1";
export const HYBRID_CURVE = "p384";
export const MAX_HYBRID_ENVELOPE = 12288;
const v = Uint8Array.of(3, 0, 0, 0, 0, 0, 0, 0);
const text = (s: string) => textEncoder.encode(s);
function unframe(input: Uint8Array, max: number) {
  const fields: Uint8Array[] = [];
  let at = 0;
  while (at < input.length) {
    if (input.length - at < 8 || fields.length >= max)
      throw new Error("Invalid hybrid framing");
    const n = new DataView(input.buffer, input.byteOffset + at, 8).getBigUint64(
      0,
      true,
    );
    at += 8;
    if (n > BigInt(input.length - at))
      throw new Error("Truncated hybrid field");
    fields.push(input.slice(at, at + Number(n)));
    at += Number(n);
  }
  return fields;
}
function featuresBytes(features: string[]) {
  if (features.length > 32) throw new Error("Too many hybrid features");
  const sorted = [...features].sort();
  sorted.forEach((f, i) => {
    if (!/^[\x21-\x7e]{1,128}$/.test(f) || (i > 0 && f === sorted[i - 1]))
      throw new Error("Invalid hybrid feature");
  });
  return frame(...sorted.map(text));
}
const allowed = new Set([
  "Role",
  "Uᵤ",
  "Uᵥ",
  "Vᵤ",
  "Vᵥ",
  "Xᵤ",
  "Xᵥ",
  "Yᵤ",
  "Yᵥ",
  "P",
  "Pw",
  "Vpwᵤ",
  "Vpwᵥ",
  "Upwᵤ",
  "Upwᵥ",
  "Aα",
  "Aαᵤ",
  "Aαᵥ",
  "Zᵤ",
  "Zᵥ",
  "K",
]);
function validatePake(b: Uint8Array) {
  if (!b.length || b.length > 4096) throw new Error("Invalid hybrid PAKE size");
  // lossless-json rejects duplicate object keys by default, including escaped keys.
  const raw = new TextDecoder("utf-8", { fatal: true }).decode(b);
  rejectDuplicateJSON(raw);
  const q = parse(raw);
  if (
    !q ||
    typeof q !== "object" ||
    Array.isArray(q) ||
    Object.keys(q).some((k) => !allowed.has(k))
  )
    throw new Error("Invalid hybrid PAKE object");
}
function encode(
  role: number,
  p: Uint8Array,
  k: Uint8Array,
  s: Uint8Array,
  features: string[],
) {
  const b = frame(
    text("croc/hybrid/wire/v1"),
    v,
    text(HYBRID_SUITE),
    text(HYBRID_CURVE),
    Uint8Array.of(role),
    p,
    k,
    s,
    featuresBytes(features),
  );
  if (b.length > MAX_HYBRID_ENVELOPE)
    throw new Error("Hybrid envelope too large");
  return b;
}
export function parseHybrid(b: Uint8Array, role: number, features: string[]) {
  if (b.length > MAX_HYBRID_ENVELOPE)
    throw new Error("Hybrid envelope too large");
  const f = unframe(b, 9);
  if (
    f.length !== 9 ||
    !bytesEqual(f[0], text("croc/hybrid/wire/v1")) ||
    !bytesEqual(f[1], v) ||
    !bytesEqual(f[2], text(HYBRID_SUITE)) ||
    !bytesEqual(f[3], text(HYBRID_CURVE)) ||
    !bytesEqual(f[4], Uint8Array.of(role))
  )
    throw new Error(
      "Unsupported hybrid version, suite, curve or role; upgrade both croc clients",
    );
  if (!bytesEqual(f[8], featuresBytes(features)))
    throw new Error("Hybrid features changed");
  if (
    f[6].length !== (role === 0 ? 1184 : 1088) ||
    f[7].length !== (role === 0 ? 0 : 32)
  )
    throw new Error("Invalid hybrid KEM or salt size");
  validatePake(f[5]);
  return { pake: f[5], kem: f[6], salt: f[7] };
}
export function deriveHybrid(
  p: Uint8Array,
  k: Uint8Array,
  purpose: string,
  room: string,
  offer: Uint8Array,
  response: Uint8Array,
  salt: Uint8Array,
): PeerKeys {
  if (p.length !== 32 || k.length !== 32 || salt.length !== 32)
    throw new Error("Invalid hybrid secret or salt size");
  const [a, b] = identities(purpose, room, 3);
  const t = frame(
    text("croc/hybrid/channel/v1"),
    v,
    text(HYBRID_SUITE),
    text(purpose),
    text(room),
    text(HYBRID_CURVE),
    a,
    b,
    offer,
    response,
  );
  const prk = hmac(sha256, salt, frame(text("croc/hybrid/secrets/v1"), p, k));
  const expand = (label: string) =>
    hmac(
      sha256,
      prk,
      concatBytes(
        frame(text("croc/hybrid/keys/v1"), text(label), t),
        Uint8Array.of(1),
      ),
    );
  return {
    key: expand("traffic"),
    confirmationA: hmac(sha256, expand("confirmation-a"), t),
    confirmationB: hmac(sha256, expand("confirmation-b"), t),
    sasRoot: expand("sas"),
    sessionID: sha256(t),
  };
}
export class HybridHandshake {
  private stage = 0;
  private pake?: Pake;
  private kemPrivate?: Uint8Array;
  private offerBytes?: Uint8Array;
  private pending?: PeerKeys;
  constructor(
    password: Uint8Array,
    private role: 0 | 1,
    curve: string,
    private purpose: string,
    private room: string,
  ) {
    if (curve !== HYBRID_CURVE)
      throw new Error(
        "Hybrid peer handshake requires p384; upgrade both croc clients",
      );
    this.pake = new Pake(password, role, curve, purpose, room, 3);
  }
  offer(features: string[]) {
    try {
      if (this.role !== 0 || this.stage !== 0)
        throw new Error("Unexpected hybrid handshake state");
      const k = ml_kem768.keygen();
      this.kemPrivate = k.secretKey;
      this.offerBytes = encode(
        0,
        this.pake!.bytes(),
        k.publicKey,
        new Uint8Array(),
        features,
      );
      this.stage = 1;
      return this.offerBytes.slice();
    } catch (e) {
      this.release();
      throw e;
    }
  }
  async exchange(
    peer: Uint8Array,
    peerFeatures: string[],
    ourFeatures: string[],
  ) {
    try {
      if (this.stage !== (this.role === 0 ? 1 : 0))
        throw new Error("Unexpected hybrid handshake state");
      const q = parseHybrid(peer, 1 - this.role, peerFeatures);
      const p = await this.pake!.update(q.pake);
      let kemSecret: Uint8Array, response: Uint8Array, salt: Uint8Array;
      if (this.role === 1) {
        const k = ml_kem768.encapsulate(q.kem);
        kemSecret = k.sharedSecret;
        salt = randomBytes(32);
        response = encode(1, p.bytes, k.cipherText, salt, ourFeatures);
        this.offerBytes = peer.slice();
      } else {
        kemSecret = ml_kem768.decapsulate(q.kem, this.kemPrivate!);
        response = peer;
        salt = q.salt;
      }
      this.pending = deriveHybrid(
        p.key,
        kemSecret,
        this.purpose,
        this.room,
        this.offerBytes!,
        response,
        salt,
      );
      this.pake!.release();
      this.pake = undefined;
      this.kemPrivate?.fill(0);
      this.kemPrivate = undefined;
      this.offerBytes = undefined;
      this.stage = 2;
      return this.role === 0 ? this.pending.confirmationA.slice() : response;
    } catch (e) {
      this.release();
      throw e;
    }
  }
  confirm(tag: Uint8Array) {
    if (
      this.stage !== 2 ||
      !confirmPeerKey(
        this.role === 0
          ? this.pending!.confirmationB
          : this.pending!.confirmationA,
        tag,
      )
    ) {
      this.release();
      throw new Error("Hybrid peer confirmation failed");
    }
    this.stage = 3;
    return this.role === 1
      ? this.pending!.confirmationB.slice()
      : new Uint8Array();
  }
  keys() {
    if (this.stage !== 3)
      throw new Error("Hybrid handshake is not authenticated");
    const keys = this.pending!;
    this.pending = undefined;
    this.release();
    return keys;
  }
  release() {
    this.pake?.release();
    this.pake = undefined;
    this.kemPrivate?.fill(0);
    this.kemPrivate = undefined;
    this.offerBytes = undefined;
    this.pending = undefined;
    this.stage = -1;
  }
}
