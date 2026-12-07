import { frame, sha256 } from "./key";
import { bytesToBase64, textEncoder } from "./bytes";
import { PQ_SUPPORT, PQ_VERSION, PQ_SUITE } from "./pake-mode";
import type { CrocMessage } from "./types";
const prefix = "pq-upgrade-";
const text = (s: string) => textEncoder.encode(s);
function int(n: number) {
  const b = new Uint8Array(8);
  new DataView(b.buffer).setBigUint64(0, BigInt(n), true);
  return b;
}
export async function pqUpgradeFeature(offer: CrocMessage) {
  const features = offer.f ?? [];
  if (
    offer.t !== "pake" ||
    offer.v !== 2 ||
    (offer.n ?? 0) !== 0 ||
    (offer.m ?? "") !== "" ||
    !offer.b?.length ||
    offer.b.length > 4096 ||
    !offer.b2?.length ||
    offer.b2.length > 16 ||
    !Array.isArray(features) ||
    features.length > 32 ||
    !features.includes(PQ_SUPPORT) ||
    features.some(
      (s) =>
        typeof s !== "string" ||
        !/^[\x21-\x7e]{1,64}$/.test(s) ||
        s.startsWith(prefix),
    )
  )
    throw new Error("Invalid PAKE capability offer");
  const original = frame(
    text("pake"),
    int(2),
    int(0),
    text(""),
    offer.b2,
    offer.b,
    frame(...features.map(text)),
  );
  const selection = frame(text("pake-select"), int(PQ_VERSION), text(PQ_SUITE));
  const digest = await sha256(
    frame(text("croc/pq/upgrade/v3"), original, selection),
  );
  return (
    prefix +
    bytesToBase64(digest)
      .replace(/=/g, "")
      .replace(/\+/g, "-")
      .replace(/\//g, "_")
  );
}
export function validatePQSelection(m: CrocMessage) {
  if (
    m.t !== "pake-select" ||
    m.v !== PQ_VERSION ||
    m.m !== PQ_SUITE ||
    (m.n !== undefined && m.n !== 0) ||
    m.b?.length ||
    m.b2?.length ||
    (m.f !== undefined && (!Array.isArray(m.f) || m.f.length))
  )
    throw new Error("Invalid PQ selection");
}
export function validatePQUpgrade(
  features: string[] | undefined,
  expected: string,
) {
  const bindings = (features ?? []).filter((s) => s.startsWith(prefix));
  if (
    expected
      ? bindings.length !== 1 || bindings[0] !== expected
      : bindings.length !== 0
  )
    throw new Error("PQ capability transcript changed");
}
