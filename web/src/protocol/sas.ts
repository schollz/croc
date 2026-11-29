import lists from "../../../src/sas/words.json";
import {
  bytesEqual,
  concatBytes,
  randomBytes,
  textEncoder,
  hex,
} from "./bytes";
import { frame, sha256 } from "./key";
import { receiveControl, sendControl } from "./relay";
import type { CrocSocket } from "./transport";
import type { PeerKeys } from "./engine-types";
import type { CrocMessage, TransferCallbacks } from "./types";

export const SAS_FEATURE = "sas-b256-v1";
export const SAS_FORMAT = "B256";
const flag = (required: boolean) => Uint8Array.of(required ? 1 : 0);

export async function sasCommitment(
  sessionID: Uint8Array,
  role: string,
  confirm: boolean,
  nonce: Uint8Array,
) {
  if (
    sessionID.length !== 32 ||
    nonce.length !== 32 ||
    !["sender", "receiver"].includes(role)
  )
    throw new Error("Invalid SAS commitment context");
  return sha256(
    frame(
      textEncoder.encode("croc/sas/commit/v1"),
      sessionID,
      textEncoder.encode(role),
      flag(confirm),
      textEncoder.encode(SAS_FORMAT),
      nonce,
    ),
  );
}

export async function sasHash(
  root: Uint8Array,
  sessionID: Uint8Array,
  receiverConfirm: boolean,
  senderConfirm: boolean,
  receiverNonce: Uint8Array,
  senderNonce: Uint8Array,
) {
  if (
    [root, sessionID, receiverNonce, senderNonce].some((x) => x.length !== 32)
  )
    throw new Error("Invalid SAS derivation context");
  const context = frame(
    textEncoder.encode("croc/sas/context/v1"),
    sessionID,
    flag(receiverConfirm),
    flag(senderConfirm),
    textEncoder.encode(SAS_FORMAT),
    receiverNonce,
    senderNonce,
  );
  const key = await crypto.subtle.importKey(
    "raw",
    root.slice(),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign"],
  );
  return new Uint8Array(
    await crypto.subtle.sign(
      "HMAC",
      key,
      concatBytes(
        Uint8Array.of(0, 0, 0, 1),
        textEncoder.encode("SAS\0"),
        context,
        Uint8Array.of(0, 0, 1, 0),
      ),
    ),
  );
}

export function sasWords(hash: Uint8Array): [string, string] {
  if (hash.length < 2) throw new Error("SAS hash is too short");
  return [lists.even[hash[0]].toLowerCase(), lists.odd[hash[1]].toLowerCase()];
}

// Both session keys are fixed before fresh nonce commitments are exchanged.
// Reveal only after receiving a commitment, and require two human approvals.
export async function verifySAS(options: {
  control: CrocSocket;
  key: Uint8Array;
  peerKeys: PeerKeys;
  isSender: boolean;
  confirm: boolean;
  peerCapable: boolean;
  callbacks: TransferCallbacks;
  signal?: AbortSignal;
}) {
  const { control, key, peerKeys, isSender, confirm, peerCapable, callbacks } =
    options;
  try {
    if (!peerCapable) {
      if (confirm)
        throw new Error(
          "Verification words require a compatible peer; upgrade both croc clients",
        );
      return false;
    }
    const controller = new AbortController();
    const signal = AbortSignal.any([
      controller.signal,
      control.closedSignal,
      ...(options.signal ? [options.signal] : []),
    ]);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const aborted = new Promise<never>((_, reject) => {
      const abort = () =>
        reject(signal.reason ?? new Error("SAS verification cancelled"));
      if (signal.aborted) abort();
      else signal.addEventListener("abort", abort, { once: true });
    });
    // Handling is attached immediately, including while other crypto awaits.
    void aborted.catch(() => undefined);
    const send = (m: CrocMessage) =>
      Promise.race([sendControl(control, m, key), aborted]);
    const receive = () =>
      Promise.race([receiveControl(control, key, 4096), aborted]);
    const nonce = randomBytes(32);
    const sessionID = peerKeys.sessionID;
    const role = isSender ? "sender" : "receiver";
    const peerRole = isSender ? "receiver" : "sender";
    try {
      timer = setTimeout(
        () =>
          controller.abort(new Error("SAS initialization/reveal timed out")),
        30_000,
      );
      await send({
        t: "sas-init",
        v: 1,
        m: SAS_FORMAT,
        b2: sessionID,
        n: confirm ? 1 : 0,
        b: await sasCommitment(sessionID, role, confirm, nonce),
      });
      const init = await receive();
      if (
        init.t !== "sas-init" ||
        init.v !== 1 ||
        init.m !== SAS_FORMAT ||
        !init.b2 ||
        !bytesEqual(init.b2, sessionID) ||
        init.b?.length !== 32 ||
        (init.n !== undefined && init.n !== 0 && init.n !== 1)
      )
        throw new Error("Invalid SAS initialization");
      const peerConfirm = init.n === 1;
      if (!confirm && !peerConfirm) return false;
      await send({ t: "sas-reveal", v: 1, b: nonce });
      const reveal = await receive();
      if (
        reveal.t !== "sas-reveal" ||
        reveal.v !== 1 ||
        reveal.b?.length !== 32 ||
        !bytesEqual(
          await sasCommitment(sessionID, peerRole, peerConfirm, reveal.b),
          init.b,
        )
      )
        throw new Error("SAS commitment mismatch or unexpected reveal");
      clearTimeout(timer);
      const hash = await sasHash(
        peerKeys.sasRoot,
        sessionID,
        isSender ? peerConfirm : confirm,
        isSender ? confirm : peerConfirm,
        isSender ? reveal.b : nonce,
        isSender ? nonce : reveal.b,
      );
      const words = sasWords(hash);
      hash.fill(0);
      nonce.fill(0);
      peerKeys.sasRoot.fill(0);
      if (!callbacks.onVerifySAS)
        throw new Error("SAS verification requires an onVerifySAS callback");
      callbacks.onStatus?.("Compare verification words");
      const local = (async () => {
        let approved = false;
        try {
          approved = await callbacks.onVerifySAS!(
            { format: SAS_FORMAT, sessionID: hex(sessionID), words },
            signal,
          );
        } catch {
          /* Callback errors refuse verification. */
        }
        signal.throwIfAborted();
        await send({
          t: "sas-result",
          v: 1,
          b: sessionID,
          n: approved ? 1 : 0,
        });
        if (!approved) throw new Error("SAS verification refused");
      })();
      const remote = (async () => {
        const result = await receive();
        if (
          result.t !== "sas-result" ||
          result.v !== 1 ||
          !result.b ||
          !bytesEqual(result.b, sessionID) ||
          result.n !== 1
        )
          throw new Error(
            "Peer refused SAS verification or sent an unexpected message",
          );
      })();
      await Promise.race([Promise.all([local, remote]), aborted]);
      return true;
    } finally {
      clearTimeout(timer);
      nonce.fill(0);
      controller.abort();
    }
  } catch (error) {
    control.close();
    throw error;
  } finally {
    peerKeys.sasRoot?.fill(0);
  }
}
