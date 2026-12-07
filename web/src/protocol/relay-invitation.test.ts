import { beforeEach, describe, expect, it, vi } from "vitest";
import { bytesToBase64, textEncoder } from "./bytes";
import type { TransferSettings } from "./types";

const mocks = vi.hoisted(() => ({
  connectRelay: vi.fn(), relayIndex: vi.fn(), pakeInitWithIdentities: vi.fn(),
  pakeUpdate: vi.fn(), derivePeerKeys: vi.fn(), encrypt: vi.fn(), decrypt: vi.fn(), pakeRelease: vi.fn(),
}));
vi.mock("./engine", () => ({ protocolEngine: () => mocks }));
vi.mock("./relay", async (original) => ({ ...await original<typeof import("./relay")>(), connectRelay: mocks.connectRelay }));
import { receiveRelay, legacyRelayIndices } from "./relay-invitation";

const settings: TransferSettings = { gatewayURL: "/ws", relayAddresses: ["first.example:9009", "second.example:9009"], relayPassword: "pass123", storeAPI: "/store" };
function relay(valid: boolean) {
  return { banner: "9010", externalIP: "127.0.0.1", socket: {
    send: vi.fn().mockResolvedValue(undefined), close: vi.fn(),
    receive: vi.fn()
      .mockResolvedValueOnce(textEncoder.encode(JSON.stringify({ Kind: "pake2", Version: 2, Curve: "p384", Bytes: bytesToBase64(new Uint8Array(32)), Bytes2: bytesToBase64(new Uint8Array(32)) })))
      .mockResolvedValueOnce(Uint8Array.of(valid ? 1 : 0)),
  } };
}
beforeEach(() => {
  vi.resetAllMocks();
  mocks.relayIndex.mockImplementation(async (_secret, count) => count - 1);
  mocks.pakeInitWithIdentities.mockResolvedValue({ handle: 1, bytes: new Uint8Array(32) });
  mocks.pakeUpdate.mockResolvedValue({ key: new Uint8Array(32) });
  mocks.derivePeerKeys.mockImplementation(async () => ({ key: new Uint8Array(32) }));
  mocks.encrypt.mockResolvedValue(new Uint8Array(32));
  mocks.decrypt.mockImplementation(async (bytes) => {
    if (bytes[0] !== 1) throw new Error("authentication failed");
    return textEncoder.encode("[]");
  });
  mocks.pakeRelease.mockResolvedValue(undefined);
});

describe("relay invitation routing", () => {
  it("requires sender authentication before choosing a legacy candidate", async () => {
    const wrong = relay(false), right = relay(true);
    mocks.connectRelay.mockResolvedValueOnce(wrong).mockResolvedValueOnce(right);
    const result = await receiveRelay(settings, "custom-code", "room", "password");
    expect(result.index).toBe(0);
    expect(result.relay).toBe(right);
    expect(wrong.socket.close).toHaveBeenCalledOnce();
    expect(right.socket.close).not.toHaveBeenCalled();
    expect(mocks.pakeRelease).toHaveBeenCalledTimes(2);
  });
  it("uses an address hint regardless of the published order", async () => {
    const chosen = relay(true);
    mocks.connectRelay.mockResolvedValue(chosen);
    const result = await receiveRelay({ ...settings, relayAddresses: [...settings.relayAddresses].reverse() }, "custom-code", "room", "password", "first.example:9009");
    expect(result.index).toBe(1);
    expect(mocks.relayIndex).not.toHaveBeenCalled();
    expect(mocks.pakeInitWithIdentities).not.toHaveBeenCalled();
  });
  it("rejects an unconfigured address hint", async () => {
    await expect(receiveRelay(settings, "custom-code", "room", "password", "arbitrary.example:9009")).rejects.toThrow("not available");
    expect(mocks.connectRelay).not.toHaveBeenCalled();
  });
  it("retains the selected cached address for data connections", async () => {
    mocks.connectRelay.mockRejectedValueOnce(new Error("offline")).mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(relay(true));
    const result = await receiveRelay({ ...settings, relayCandidates: ["old.example:9009"] }, "custom-code", "room", "password");
    expect(result.settings.relayAddresses[result.index]).toBe("old.example:9009");
    expect(result.index).toBe(2);
  });
  it("tries every directory member, with the current hash choice first", async () => {
    mocks.relayIndex.mockResolvedValue(0);
    expect(await legacyRelayIndices("code", 3)).toEqual([0, 1, 2]);
  });
  it("honors cancellation without trying other relays", async () => {
    const controller = new AbortController();
    controller.abort();
    await expect(receiveRelay(settings, "custom-code", "room", "password", undefined, controller.signal)).rejects.toThrow();
    expect(mocks.connectRelay).not.toHaveBeenCalled();
  });
});
