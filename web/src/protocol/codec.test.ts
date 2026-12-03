import { describe, expect, it, vi } from "vitest";
import { decodeMessage, encodeMessage } from "./codec";
import { MAX_FRAME_SIZE } from "./framing";
import type { CrocProtocolEngine } from "./engine";

function identityWasm() {
  return {
    compress: vi.fn(async (bytes: Uint8Array) => bytes),
    decompress: vi.fn(async (bytes: Uint8Array) => bytes),
    encrypt: vi.fn(async (bytes: Uint8Array) => bytes),
    decrypt: vi.fn(async (bytes: Uint8Array) => bytes),
  } as unknown as CrocProtocolEngine;
}

describe("control message codec", () => {
  it("bounds bundle envelopes before base64 content decoding", async () => {
    const engine = identityWasm();
    await expect(
      encodeMessage(engine, { t: "bundle-request", b: new Uint8Array(16384) }),
    ).rejects.toThrow(/16 KiB/);
    const invalid = new TextEncoder().encode(
      JSON.stringify({ t: "bundle-request", b: "!".repeat(16384) }),
    );
    await expect(decodeMessage(engine, invalid)).rejects.toThrow(/16 KiB/);
    const legacy = await encodeMessage(engine, {
      t: "fileinfo",
      b: new Uint8Array(16384),
    });
    expect((await decodeMessage(engine, legacy)).b?.byteLength).toBe(16384);
  });
  it("rejects duplicate keys, case aliases, malformed features and noncanonical base64 before authentication",async()=>{
    const engine=identityWasm();
    for(const json of ['{"t":"pake","v":3,"v":3}','{"t":"pake","v":3,"V":3}','{"t":"pake","b":"AB=="}','{"t":"pake","b":"AA==\\n"}','{"t":"pake","f":"sas-v1"}']) {
      await expect(decodeMessage(engine,new TextEncoder().encode(json))).rejects.toThrow();
    }
  });
  it("round trips croc's compact JSON and base64 byte fields", async () => {
    const engine = identityWasm();
    const encoded = await encodeMessage(
      engine,
      {
        t: "pake",
        v: 2,
        b: new Uint8Array([0, 1, 2, 255]),
        b2: new Uint8Array([9, 8]),
        f: ["relay"],
      },
      new Uint8Array(32),
    );
    const decoded = await decodeMessage(engine, encoded, new Uint8Array(32));
    expect(engine.decompress).toHaveBeenCalledWith(encoded, MAX_FRAME_SIZE);
    expect(decoded).toEqual({
      t: "pake",
      v: 2,
      m: undefined,
      b: new Uint8Array([0, 1, 2, 255]),
      b2: new Uint8Array([9, 8]),
      n: undefined,
      f: ["relay"],
    });
  });
});
