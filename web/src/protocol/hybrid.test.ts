// @vitest-environment node
import { describe, expect, it } from "vitest";
import vector from "../../../src/hybrid/testdata/schedule.json";
import { HybridHandshake, deriveHybrid, parseHybrid } from "./hybrid";
import { frame, identities } from "./key";
import { ProtocolOperations } from "./operations";
import { rejectDuplicateJSON } from "./strict-json";
const pw = new TextEncoder().encode("password");
const h = (
  role: 0 | 1,
  purpose = "peer-transfer",
  room = "room",
  password = pw,
) => new HybridHandshake(password, role, "p384", purpose, room);
const fields = (b: Uint8Array) => {
  const f: Uint8Array[] = [];
  for (let at = 0; at < b.length;) {
    const n = Number(
      new DataView(b.buffer, b.byteOffset + at, 8).getBigUint64(0, true),
    );
    at += 8;
    f.push(b.slice(at, at + n));
    at += n;
  }
  return f;
};
describe("hybrid schedule and state", () => {
  it("matches independently generated Python framing, identities and every KDF output", () => {
    const decode = (s: string) => new Uint8Array(Buffer.from(s, "hex"));
    const args = [
      decode(vector.pakeSecret),
      decode(vector.kemSecret),
      vector.purpose,
      vector.room,
      decode(vector.offer),
      decode(vector.response),
      decode(vector.salt),
    ] as const;
    const keys = deriveHybrid(...args);
    for (const name of [
      "key",
      "sasRoot",
      "sessionID",
      "confirmationA",
      "confirmationB",
    ] as const)
      expect(keys[name]).toEqual(decode(vector[name]));
    const ids = identities(vector.purpose, vector.room, 3);
    expect(ids[0]).toEqual(decode(vector.identityA));
    expect(ids[1]).toEqual(decode(vector.identityB));
    for (const i of [0, 1, 2, 3, 4, 5, 6]) {
      const changed: [...typeof args] = [...args];
      if (i === 2) changed[2] = "peer-ssh";
      else if (i === 3) changed[3] += "!";
      else {
        const value = (changed[i] as Uint8Array).slice();
        value[0] ^= 1;
        (changed as unknown[])[i] = value;
      }
      const altered = deriveHybrid(...changed);
      for (const name of [
        "key",
        "sasRoot",
        "confirmationA",
        "confirmationB",
      ] as const)
        expect(altered[name], `input ${i} output ${name}`).not.toEqual(
          keys[name],
        );
    }
  });
  it.each(["peer-transfer", "local-ip-probe", "peer-ssh"])(
    "browser/browser %s authenticates before exposing material",
    async (purpose) => {
      const a = h(0, purpose),
        b = h(1, purpose);
      const offer = a.offer(["sas-v1"]);
      const response = await b.exchange(offer, ["sas-v1"], []);
      const tag = await a.exchange(response, [], []);
      expect(() => a.keys()).toThrow();
      expect(() => b.keys()).toThrow();
      const reply = b.confirm(tag);
      a.confirm(reply);
      expect(a.keys()).toEqual(b.keys());
      expect(() => a.keys()).toThrow();
    },
  );
  it.each(["password", "room", "purpose"])(
    "rejects wrong %s and releases failed context",
    async (which) => {
      const a = h(0),
        b = h(
          1,
          which === "purpose" ? "peer-ssh" : "peer-transfer",
          which === "room" ? "other" : "room",
          which === "password" ? Uint8Array.of(1) : pw,
        );
      const tag = await a.exchange(
        await b.exchange(a.offer([]), [], []),
        [],
        [],
      );
      expect(() => b.confirm(tag)).toThrow();
      expect(() => b.keys()).toThrow();
      expect(() => b.confirm(tag)).toThrow();
      a.release();
    },
  );
  it("rejects reflection, replay, duplicate and out-of-order messages", async () => {
    const a = h(0),
      b = h(1);
    const offer = a.offer([]);
    const response = await b.exchange(offer, [], []);
    const tag = await a.exchange(response, [], []);
    expect(() => a.confirm(tag)).toThrow();
    const a2 = h(0),
      b2 = h(1);
    await a2.exchange(await b2.exchange(a2.offer([]), [], []), [], []);
    expect(() => b2.confirm(tag)).toThrow();
    await expect(b.exchange(offer, [], [])).rejects.toThrow();
    const c = h(0);
    await expect(c.exchange(response, [], [])).rejects.toThrow();
    expect(() => c.offer([])).toThrow();
    a.release();
    b.release();
    a2.release();
    b2.release();
  });
  it("binds every envelope field, canonical features and malformed wire bounds", async () => {
    for (let i = 0; i < 9; i++) {
      const a = h(0),
        b = h(1),
        f = fields(a.offer([]));
      if (f[i].length) f[i][0] ^= 1;
      else f[i] = Uint8Array.of(1);
      try {
        const response = await b.exchange(frame(...f), [], []);
        const tag = await a.exchange(response, [], []);
        expect(() => b.confirm(tag)).toThrow();
      } catch {
        expect(() => b.keys()).toThrow();
      } finally {
        a.release();
        b.release();
      }
    }
    const a = h(0),
      offer = a.offer([]);
    for (const wire of [
      new Uint8Array(),
      offer.slice(0, -1),
      new Uint8Array(12289),
      Uint8Array.of(...offer, 0),
    ])
      expect(() => parseHybrid(wire, 0, [])).toThrow();
    expect(() => parseHybrid(offer, 1, [])).toThrow();
    expect(() => parseHybrid(offer, 0, ["stripped"])).toThrow();
    for (const json of [
      '{"Role":0,"Role":0}',
      '{"Role":0,"R\\u006fle":0}',
      '{"unknown":0}',
    ]) {
      const f = fields(offer);
      f[5] = new TextEncoder().encode(json);
      expect(() => parseHybrid(frame(...f), 0, [])).toThrow();
    }
    a.release();
  });
  it("retains implicit rejection and fails confirmation for correctly sized changed ciphertext", async () => {
    const a = h(0),
      b = h(1),
      response = await b.exchange(a.offer([]), [], []),
      f = fields(response);
    f[6][0] ^= 1;
    const tag = await a.exchange(frame(...f), [], []);
    expect(() => b.confirm(tag)).toThrow();
    expect(() => a.keys()).toThrow();
    a.release();
  });
  it("uses fresh KEM state and rejects released worker handles", async () => {
    const engine = new ProtocolOperations();
    const a = engine.hybridInit(pw, 0, "p384", "peer-transfer", "room", []);
    const b = engine.hybridInit(pw, 0, "p384", "peer-transfer", "room", []);
    expect(parseHybrid(a.bytes, 0, []).kem).not.toEqual(
      parseHybrid(b.bytes, 0, []).kem,
    );
    engine.hybridRelease(a.handle);
    engine.hybridRelease(b.handle);
    await expect(
      engine.hybridExchange(a.handle, b.bytes, [], []),
    ).rejects.toThrow();
    expect(() =>
      engine.hybridInit(pw, 0, "p256", "peer-transfer", "room", []),
    ).toThrow();
  });
  it("rejects identical duplicate outer JSON keys and accepts escaped content", () => {
    expect(() => rejectDuplicateJSON('{"v":3,"v":3}')).toThrow();
    expect(() => rejectDuplicateJSON('{"v":3,"\\u0076":3}')).toThrow();
    expect(() =>
      rejectDuplicateJSON('{"text":"a: b, \\"v\\":0","v":3}'),
    ).not.toThrow();
  });
});
