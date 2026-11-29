# croc SAS extension v1

`sas-b256-v1` is an optional transfer capability carried in the existing PAKE
messages. It keeps PAKE version 2, its traffic key, and its confirmation tags.
The Go and browser implementations share `words.json` and the fixed test
vectors in `testdata/vectors.json`. Those vectors were calculated independently
using Python's SHA-256, HMAC, and struct primitives.

This adapts RFC 6189 sections 4.4.1.1, 4.5.1–4.5.2, 5.1.6, and 7 to croc's
PAKE. It does not implement ZRTP's DH messages, retained-secret cache, or wire
interoperability. The standardized PGP word lists are transcribed from
https://github.com/wernerd/ZRTPCPP/blob/master/zrtp/ZrtpTextData.cpp.

## Derivation and commitment

`frame` encodes each field with its unsigned 64-bit little-endian byte length.
Strings below are UTF-8; flags are single bytes, zero or one. The existing PAKE
transcript supplies the ordered roles, room, purpose, curve, public values, and
salt. Derive a separate root using HKDF-SHA256(shared secret, existing salt,
frame("croc/sas/root/v1", transcript), 32). The session ID is SHA-256(transcript).
Neither the traffic key nor a code phrase is used as the SAS root.

After mutual PAKE confirmation fixes the keys, each peer creates a fresh,
cryptographically random 32-byte nonce and commits to:

```
SHA256(frame("croc/sas/commit/v1", sessionID, role, confirm, "B256", nonce))
```

Both commitments must be sent and received before either nonce is revealed.
The nonce supplies hidden randomness even against an intermediary that knows
the code and establishes separate PAKE sessions with the users. Binding the
commitment to the session, role, and request flag prevents their substitution.
There are no silent retries after a verification failure.

The SAS context is:

```
frame("croc/sas/context/v1", sessionID, receiverConfirm, senderConfirm,
      "B256", receiverNonce, senderNonce)
```

The SAS hash is HMAC-SHA256(root, BE32(1) || "SAS" || 0x00 || context ||
BE32(256)). Its first byte selects the even PGP word, and its second selects the
odd word. The comparison has 16 bits of strength per independent attempt and
depends on users comparing both words over a trusted independent channel. The
SAS is not a persistent machine identity. Displaying or automatically accepting
the words without comparison supplies no human authentication.

## Encrypted messages and ordering

All extension messages use the ordinary encrypted croc message envelope with
`v=1`. `b` and `b2` are base64 byte strings; omitted `n` means zero.

| Type | Fields |
| --- | --- |
| `sas-init` | `m="B256"`, `b=commitment`, `b2=sessionID`, `n=confirm` |
| `sas-reveal` | `b=nonce` |
| `sas-result` | `b=sessionID`, `n=approved` |

Capable peers always exchange init messages. If neither requests confirmation,
they discard the
commitments and activate the transfer without reveals or prompts. Otherwise
they validate reveals, ask both users independently, and exchange approval
results. Neither the SAS hash nor its words appear in protocol messages.

Only SAS messages and peer errors are accepted during verification. Unexpected
versions, lengths, flags, sessions, duplicates, and ordering abort the attempt.
No file metadata or transfer channels are activated until both approvals have
arrived. The init/reveal exchange has a 30-second deadline; human decisions do
not expire automatically. Refusal, callback errors, cancellation, or disconnect
cancel outstanding prompts. Reconnects derive fresh keys and require another
comparison. No trust is cached.

A client using `--confirm` fails closed if the peer lacks the capability.
Transfers without a request retain legacy interoperability. The existing
`--ask` machine-ID prompts remain independent of SAS verification.
