import { base64ToBytes, bytesToBase64, textDecoder, textEncoder } from "./bytes";
import { protocolEngine } from "./engine";
import { DEFAULT_PAKE_CURVE } from "./key";
import { connectRelay, controlPort, relayAddress, type RelayConnection } from "./relay";
import type { TransferSettings } from "./types";

export function pinnedRelayIndex(settings: TransferSettings, address: string) {
  const index = settings.relayAddresses.indexOf(address);
  if (index < 0) throw new Error("The relay in this link is not available on this website");
  return index;
}

export async function legacyRelayIndices(secret: string, count: number) {
  const indices: number[] = [];
  for (let poolSize = count; poolSize > 0; poolSize--) {
    const index = await protocolEngine().relayIndex(secret, poolSize);
    if (!indices.includes(index)) indices.push(index);
  }
  for (let index = 0; index < count; index++) if (!indices.includes(index)) indices.push(index);
  return indices;
}

// The existing encrypted local-endpoint probe proves knowledge of the code
// without committing the sender to a transfer or exposing its file list.
async function authenticateSender(relay: RelayConnection, room: string, passphrase: string, signal?: AbortSignal) {
  const engine = protocolEngine();
  const purpose = "local-ip-probe";
  const curve = DEFAULT_PAKE_CURVE;
  const initial = await engine.pakeInitWithIdentities(textEncoder.encode(passphrase), 0, curve, purpose, room, signal);
  let key: Uint8Array | undefined;
  try {
    await relay.socket.send(textEncoder.encode(JSON.stringify({
      Kind: "pake1", Version: 2, Curve: curve, Bytes: bytesToBase64(initial.bytes),
    })));
    const response = JSON.parse(textDecoder.decode(await relay.socket.receive()));
    if (response.Kind !== "pake2" || response.Version !== 2 || response.Curve !== curve ||
        typeof response.Bytes !== "string" || typeof response.Bytes2 !== "string") {
      throw new Error("Invalid sender authentication response");
    }
    const responder = base64ToBytes(response.Bytes);
    const salt = base64ToBytes(response.Bytes2);
    if (salt.length !== 32) throw new Error("Invalid sender authentication salt");
    const finished = await engine.pakeUpdate(initial.handle, responder);
    const keys = await engine.derivePeerKeys(finished.key, salt, purpose, room, curve, initial.bytes, responder);
    key = keys.key;
    await relay.socket.send(await engine.encrypt(textEncoder.encode("ips?"), key));
    const ips = JSON.parse(textDecoder.decode(await engine.decrypt(await relay.socket.receive(), key)));
    if (ips !== null && (!Array.isArray(ips) || ips.some((ip) => typeof ip !== "string"))) {
      throw new Error("Invalid authenticated sender response");
    }
  } finally {
    key?.fill(0);
    await engine.pakeRelease(initial.handle).catch(() => {});
  }
}

export async function receiveRelay(settings: TransferSettings, secret: string, room: string, passphrase: string, hint?: string, signal?: AbortSignal) {
  const available = [...settings.relayAddresses];
  for (const address of settings.relayCandidates ?? []) if (!available.includes(address)) available.push(address);
  const selectedSettings = { ...settings, relayAddresses: available };
  if (hint !== undefined) {
    const index = pinnedRelayIndex(selectedSettings, hint);
    const relay = await connectRelay(selectedSettings, room, controlPort(relayAddress(selectedSettings, index)), index, signal);
    return { relay, index, settings: selectedSettings };
  }
  const failures: unknown[] = [];
  // Try sequentially because distinct relay names may be aliases for one server.
  const indices = await legacyRelayIndices(secret, settings.relayAddresses.length);
  for (let index = settings.relayAddresses.length; index < available.length; index++) indices.push(index);
  for (const index of indices) {
    signal?.throwIfAborted();
    const controller = new AbortController();
    const attemptSignal = signal ? AbortSignal.any([signal, controller.signal]) : controller.signal;
    const timer = window.setTimeout(() => controller.abort(), 3_000);
    let relay: RelayConnection | undefined;
    try {
      relay = await connectRelay(selectedSettings, room, controlPort(relayAddress(selectedSettings, index)), index, attemptSignal);
      await authenticateSender(relay, room, passphrase, attemptSignal);
      return { relay, index, settings: selectedSettings };
    } catch (error) {
      relay?.socket.close();
      controller.abort();
      signal?.throwIfAborted();
      failures.push(error);
    } finally {
      window.clearTimeout(timer);
    }
  }
  throw new AggregateError(failures, "Could not authenticate the sender. Check the code and keep the sender running.");
}
