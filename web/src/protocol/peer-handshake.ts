import { BUNDLE_FEATURE } from "./bundle";
import { SAS_FEATURE } from "./sas";
import { randomBytes, textDecoder, textEncoder } from "./bytes";
import { protocolEngine } from "./engine";
import { DEFAULT_PAKE_CURVE } from "./key";
import { receiveControl, sendControl } from "./relay";
import {
  pqUpgradeFeature,
  validatePQSelection,
  validatePQUpgrade,
} from "./pake-negotiation";
import {
  pakeMode,
  PQ_VERSION,
  PQ_SUITE,
  PQ_SUPPORT,
  requireTransferVersion,
} from "./pake-mode";
import type { PakeMode } from "./pake-mode";
import type { CrocMessage } from "./types";
import type { PeerKeys } from "./engine-types";
import type { CrocSocket } from "./transport";

// The receiver initiates in both modes. Return keys only after mutual confirmation.
export async function peerHandshake(
  control: CrocSocket,
  sender: boolean,
  mode: PakeMode | undefined,
  room: string,
  passphrase: string,
  signal?: AbortSignal,
) {
  const policy = pakeMode(mode);
  let selected: "pq" | "spake2" = policy === "pq" ? "pq" : "spake2";
  let version = selected === "pq" ? PQ_VERSION : 2;
  let upgradeBinding = "";
  let legacyInitial: { handle: number; bytes: Uint8Array } | undefined;
  const engine = protocolEngine(),
    password = textEncoder.encode(passphrase);
  const features = [BUNDLE_FEATURE, SAS_FEATURE],
    purpose = "peer-transfer";
  if (policy !== "spake2") features.push(PQ_SUPPORT);
  let handle: number | undefined;
  let peer: CrocMessage | undefined;
  let keys: PeerKeys | undefined;
  let confirmed = false;
  const receive = async () => {
    const message = await receiveControl(control);
    requireTransferVersion(message.v, selected);
    return message;
  };
  try {
    if (sender) {
      peer = await receiveControl(control);
      if (peer.v === 2 && policy !== "spake2" && peer.f?.includes(PQ_SUPPORT)) {
        upgradeBinding = await pqUpgradeFeature(peer);
        await sendControl(control, {
          t: "pake-select",
          v: PQ_VERSION,
          m: PQ_SUITE,
        });
        selected = "pq";
        peer = await receiveControl(control);
      } else if (peer.v === PQ_VERSION) {
        requireTransferVersion(peer.v, policy);
        selected = "pq";
      } else {
        requireTransferVersion(peer.v, policy === "pq" ? "pq" : "spake2");
        selected = "spake2";
      }
      requireTransferVersion(peer.v, selected);
    } else if (selected === "spake2") {
      legacyInitial = await engine.pakeInitWithIdentities(
        password,
        0,
        DEFAULT_PAKE_CURVE,
        purpose,
        room,
        signal,
      );
      handle = legacyInitial.handle;
      const offer: CrocMessage = {
        t: "pake",
        v: 2,
        b: legacyInitial.bytes,
        b2: textEncoder.encode(DEFAULT_PAKE_CURVE),
        f: features,
      };
      if (policy === "auto") upgradeBinding = await pqUpgradeFeature(offer);
      await sendControl(control, offer);
      peer = await receiveControl(control);
      if (peer.t === "pake-select") {
        if (policy !== "auto")
          throw new Error("PAKE mode mismatch: SPAKE2 was explicitly required");
        validatePQSelection(peer);
        await engine.pakeRelease(handle);
        handle = undefined;
        legacyInitial = undefined;
        selected = "pq";
      } else {
        requireTransferVersion(peer.v, "spake2");
        upgradeBinding = "";
      }
    }
    version = selected === "pq" ? PQ_VERSION : 2;
    if (selected === "pq" && upgradeBinding) features.push(upgradeBinding);
    if (selected === "pq") {
      if (sender) {
        validatePQUpgrade(peer!.f, upgradeBinding);
        const state = await engine.pqRespond(
          password,
          purpose,
          room,
          peer!,
          features,
          signal,
        );
        handle = state.handle;
        await sendControl(control, state.frame);
        keys = (await engine.pqFinish(handle, await receive())).keys;
      } else {
        const state = await engine.pqStart(
          password,
          purpose,
          room,
          features,
          signal,
        );
        handle = state.handle;
        await sendControl(control, state.frame);
        peer = await receive();
        const finished = await engine.pqFinish(handle, peer);
        keys = finished.keys;
        await sendControl(control, finished.frame!);
      }
    } else {
      if (sender) {
        if (!peer || peer.t !== "pake" || !peer.b || !peer.b2)
          throw new Error("Recipient did not start a croc PAKE handshake");
        const curve = textDecoder.decode(peer.b2);
        const state = await engine.pakeInitWithIdentities(
          password,
          1,
          curve,
          purpose,
          room,
          signal,
        );
        handle = state.handle;
        const finished = await engine.pakeUpdate(handle, peer.b);
        const salt = randomBytes(32);
        keys = await engine.derivePeerKeys(
          finished.key,
          salt,
          purpose,
          room,
          curve,
          peer.b,
          finished.bytes,
        );
        await sendControl(control, {
          t: "pake",
          v: version,
          b: finished.bytes,
          b2: salt,
          f: features,
        });
      } else {
        const curve = DEFAULT_PAKE_CURVE;
        if (
          !legacyInitial ||
          handle === undefined ||
          !peer ||
          peer.t !== "pake" ||
          !peer.b ||
          peer.b2?.length !== 32
        )
          throw new Error(
            "Sender did not complete the croc PAKE handshake with a valid salt",
          );
        const finished = await engine.pakeUpdate(handle, peer.b);
        keys = await engine.derivePeerKeys(
          finished.key,
          peer.b2,
          purpose,
          room,
          curve,
          legacyInitial.bytes,
          peer.b,
        );
      }
    }
    if (!sender)
      await sendControl(control, {
        t: "pake-confirm",
        v: version,
        b: keys.confirmationA,
      });
    const confirmation = await receive();
    if (
      confirmation.t !== "pake-confirm" ||
      !confirmation.b ||
      (selected === "pq" &&
        (confirmation.b2?.length ||
          (confirmation.f !== undefined &&
            (!Array.isArray(confirmation.f) || confirmation.f.length !== 0)) ||
          (confirmation.n !== undefined && confirmation.n !== 0) ||
          (confirmation.m !== undefined && confirmation.m !== "")))
    )
      throw new Error("Invalid PAKE confirmation frame");
    if (
      !(await engine.confirmPeerKey(
        sender ? keys.confirmationA : keys.confirmationB,
        confirmation.b,
      ))
    )
      throw new Error("Peer PAKE confirmation failed");
    if (sender)
      await sendControl(control, {
        t: "pake-confirm",
        v: version,
        b: keys.confirmationB,
      });
    if (signal?.aborted)
      throw new DOMException("Transfer cancelled", "AbortError");
    confirmed = true;
    return { peerPake: peer!, peerKeys: keys };
  } finally {
    password.fill(0);
    if (!confirmed && keys)
      for (const value of Object.values(keys)) value.fill(0);
    if (handle !== undefined)
      await (
        selected === "pq"
          ? engine.pqRelease(handle)
          : engine.pakeRelease(handle)
      ).catch(() => undefined);
  }
}
