// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { p256, p384, p521 } from "@noble/curves/nist.js";
import { parse } from "lossless-json";
import * as bytes from "./bytes";
import { integerBytes, Pake } from "./pake";

afterEach(() => vi.restoreAllMocks());

describe("PAKE secret scalars", () => {
  for (const [name, group] of [
    ["p256", p256.Point],
    ["p384", p384.Point],
    ["p521", p521.Point],
  ] as const) {
    for (const role of [0, 1] as const) {
      it(`${name} role ${role} rejects zero and out-of-range scalars`, async () => {
        const order = group.Fn.ORDER;
        const size = Math.ceil(order.toString(2).length / 8);
        const secret = integerBytes(order - 1n, size);
        // P-521 must mask the seven unused high bits before rejection.
        if (name === "p521") secret[0] |= 0xfe;
        // Prepare the other role before replacing the entropy source.
        const peer = new Pake(Uint8Array.of(1), 0, name);
        const draws = [new Uint8Array(size), integerBytes(order, size), secret];
        const random = vi
          .spyOn(bytes, "randomBytes")
          .mockImplementation((length) => {
            expect(length).toBe(size);
            const next = draws.shift();
            if (!next) throw new Error("Unexpected entropy request");
            return next.slice();
          });
        const local = new Pake(Uint8Array.of(1), role, name);
        if (role === 1) await local.update(peer.bytes());
        expect(random).toHaveBeenCalledTimes(3);
        // Check the resulting public point, so accepting/reducing an invalid
        // candidate or truncating to 32 bytes cannot pass this test.
        const wire = parse(
          new TextDecoder().decode(local.bytes()),
          null,
          (value) => BigInt(value),
        ) as Record<string, bigint>;
        const maskX = role === 0 ? wire["Uᵤ"] : wire["Vᵤ"];
        const maskY = role === 0 ? wire["Uᵥ"] : wire["Vᵥ"];
        const expected = group
          .fromAffine({ x: maskX, y: maskY })
          .add(group.BASE.multiply(order - 1n))
          .toAffine();
        const prefix = role === 0 ? "X" : "Y";
        expect(wire[prefix + "ᵤ"]).toBe(expected.x);
        expect(wire[prefix + "ᵥ"]).toBe(expected.y);
        expect(draws).toHaveLength(0);
        peer.release();
        local.release();
      });
    }
  }

  it.each([0, 1] as const)("aborts role %d if entropy fails", async (role) => {
    const peer = new Pake(Uint8Array.of(1), 0, "p384");
    vi.spyOn(bytes, "randomBytes").mockImplementation(() => {
      throw new Error("Entropy unavailable");
    });
    if (role === 0) {
      expect(() => new Pake(Uint8Array.of(1), role, "p384"))
        .toThrow("Entropy unavailable");
    } else {
      const local = new Pake(Uint8Array.of(1), role, "p384");
      await expect(local.update(peer.bytes())).rejects.toThrow("Entropy unavailable");
      local.release();
    }
    peer.release();
  });
});
