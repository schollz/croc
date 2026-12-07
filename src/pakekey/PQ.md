# Experimental PQ transfer handshake (v3)

`croc --pake pq send file.txt` and `croc --pake pq` select the symmetric
CPaceOQUAKE P-384/ML-KEM-1024 suite from draft-vos-cfrg-pqpake-04.
The browser's **Require post-quantum key exchange (experimental)** control
selects the same requirement. The default is `auto`, preferring PQ when the peer
advertises support and using SPAKE2 otherwise. Either endpoint can require PQ;
the other may remain on auto. `--pake spake2` forces the classical exchange.
An explicit `--curve` selects SPAKE2, overriding auto mode or a remembered PQ
preference. Explicit `--pake pq --curve ...` is rejected as conflicting.
A default or remembered curve alone does not disable automatic PQ negotiation.
SSH sharing, encrypted storage, and local address discovery retain their existing
protocols. A local discovery exchange does not establish the transfer traffic key.

In auto mode the receiver sends a compatible v2 SPAKE2 offer with feature
`pake-pq-v3`. A capable sender replies with `pake-select`, `v=3`, and the fixed
suite in `m`; all other fields are empty. The receiver discards its unused
SPAKE2 state and initiates PQ with a fresh nonce. Peers without the feature
continue v2 directly. An explicitly PQ receiver starts v3 directly, and an
explicitly PQ sender rejects offers without PQ support.

The initial offer and fixed selection are bound into PQ frame 1 using feature
`pq-upgrade-` plus unpadded base64url of
`SHA256(frame("croc/pq/upgrade/v3", offer.transcript(), selection))`.
Here `offer.transcript()` uses the setup-frame encoding described below, with
v2, step 0, an empty suite, the curve bytes as nonce, and the original PAKE
payload and ordered features. `selection` is
`frame("pake-select", 3, suite)`. The sender verifies this binding before
responding to PQ frame 1. Invalid/repeated selections and any failure after
selecting PQ terminate the exchange; they never retry SPAKE2. Auto permits
compatibility fallback on missing capabilities; require `pq` when that fallback
is unacceptable.

The receiver initiates with a fresh 32-byte random session nonce for each attempt.
Three plaintext `pake` setup messages use `v=3`, `n=1/2/3`, the fixed suite in `m`,
the nonce in `b2`, and the PAKE payload in `b`. Payload lengths are 99, 1759, and
1600 bytes. Messages 1 and 2 advertise ordered features in `f`; message 3 has none.
A changed suite, version, message order, nonce, invalid feature list, or payload
length is rejected. States are single-use and destroyed on failure or cancellation.

All framing below is the existing croc `frame`: each argument is prefixed by its
8-byte little-endian length. Integers are 8-byte little-endian values.

The PAKE public context is the draft's `EncodePublicContext(session,idA,idB)`:

- `session = frame("croc/pq/session/v3", 3, suite, room, purpose, nonce)`
- `idA = frame("croc/pq/participant/v3", "receiver")`
- `idB = frame("croc/pq/participant/v3", "sender")`

For transfers, `purpose` is `peer-transfer`; `room` is the resolved relay room.
The participant ordering is fixed, independent of which device implements a role.

Each complete setup frame contributes
`frame("pake", version, step, suite, nonce, payload, frame(features...))`.
The final transcript is
`frame("croc/pq/channel/v3", publicContext, frame1, frame2, frame3, PAKE.TranscriptHash)`.
This binds the semantic contents of all supported wire fields, including both
feature advertisements. JSON layout/compression are not transcript inputs.

Only the final PAKE result feeds HKDF-SHA256 (salt = nonce, info = transcript,
96 output bytes). Bytes 0–31 are the AES-256-GCM traffic key; bytes 32–63 and
64–95 are separate HMAC-SHA256 confirmation keys. Each tag authenticates the
complete transcript. The receiver sends tag A; the sender checks A and sends B;
the receiver checks B. No endpoint releases filenames or contents before this
exchange completes. Existing SAS verification and file consent follow it.

The verification-word root is a separate 32-byte HKDF-SHA256 output from the final
result with salt = nonce and info = frame("croc/sas/root/pq/v3", transcript).
The session ID is SHA256(transcript). Existing commit/reveal SAS binds this root
and session ID to fresh comparison randomness; `--confirm` requires approval on
both endpoints, including when only one endpoint requests verification.

Both implementations come from [github.com/schollz/pqpake](https://github.com/schollz/pqpake).
Go uses release `v0.1.0`; the browser dependency pins the same release commit
`6a12240e01a387c19f5273bb9efb6bf6c7883bd0` in `web/package-lock.json`.
GitHub npm installs run the library's `prepare` script to build its TypeScript
exports. No vendored copy, sibling checkout, or npm registry publication is required.
This is an experimental, unaudited draft implementation. The TypeScript library
uses BigInt arithmetic and does not claim constant-time execution. Do not treat
interoperability tests as a cryptographic security review.
