// @vitest-environment node
import { expect, it } from "vitest";
import { startPQ, respondPQ } from "./pq";
import { pakeMode, requireTransferVersion } from "./pake-mode";
const password = new TextEncoder().encode("correct horse");
for (const alteration of [
  "none",
  "password",
  "room",
  "features1",
  "features2",
  "payload3",
  "nonce",
  "suite",
  "version",
  "step",
  "cancel",
]) {
  it(`PQ transcript ${alteration}`, () => {
    const a = startPQ(password, "peer-transfer", "room", ["sas-v1"]);
    try {
      if (alteration === "features1") a.frame.f = [];
      const b = respondPQ(
        alteration === "password" ? new Uint8Array([1]) : password,
        "peer-transfer",
        alteration === "room" ? "other" : "room",
        a.frame,
        ["bundle-v1"],
      );
      try {
        if (alteration === "features2") b.frame.f = [];
        if (alteration === "nonce") b.frame.b2![0] ^= 1;
        if (alteration === "suite") b.frame.m = "other";
        if (alteration === "version") b.frame.v = 2;
        if (alteration === "step") b.frame.n = 3;
        if (alteration === "cancel") a.state.destroy();
        if (
          ["nonce", "suite", "version", "step", "cancel"].includes(alteration)
        ) {
          expect(() => a.state.finish(b.frame)).toThrow();
          expect(() => a.state.finish(b.frame)).toThrow();
          return;
        }
        const done = a.state.finish(b.frame);
        if (alteration === "payload3") done.frame!.b![1599] ^= 1;
        const keys = b.state.finish(done.frame!).keys;
        if (alteration === "none") expect(keys).toEqual(done.keys);
        else {
          expect(keys.confirmationA).not.toEqual(done.keys.confirmationA);
          expect(keys.confirmationB).not.toEqual(done.keys.confirmationB);
        }
        expect(() => a.state.finish(b.frame)).toThrow();
        expect(() => b.state.finish(done.frame!)).toThrow();
      } finally {
        b.state.destroy();
      }
    } finally {
      a.state.destroy();
    }
  });
}
it("keeps transfer modes separate without changing default", () => {
  expect(pakeMode()).toBe("auto");
  expect(() => pakeMode("invalid" as never)).toThrow();
  for (const [version, mode] of [
    [2, "pq"],
    [3, "spake2"],
    [0, "pq"],
  ] as const)
    expect(() => requireTransferVersion(version, mode)).toThrow(
      /mode mismatch/,
    );
  requireTransferVersion(3, "pq");
  requireTransferVersion(2, "spake2");
});
