# Experimental peer handshake version 3

Status: implementation specification; **external cryptographic review pending**.
Suite: `croc-pake-p384-mlkem768-v1`. No negotiation or classical fallback.
Both clients must upgrade. `--curve` defaults to `p384`; all other values fail
before a peer handshake. Remembered CLI configurations selecting an older curve
are also rejected; pass `--curve p384` and update the saved configuration.
Version 2 peers fail with an upgrade error. There is
no user-selectable legacy peer mode. The pinned PAKE library is unchanged.

## Security scope

The intended confidentiality target is live peer sessions recorded now and
attacked later after loss of the classical assumption, assuming ML-KEM remains
secure and this composition is correct. Authentication remains classical PAKE;
this is not a post-quantum PAKE, a formally proven PAKE combiner, or protection
against an attacker breaking P-384 during the exchange. Successful tests are
not a security proof. Historical transcripts and reused passwords are not
upgraded. P-256 and Curve25519 are not claimed publicly broken.

## Encoding

`F(x1,...,xn)` concatenates each byte string preceded by its unsigned 64-bit
little-endian byte length. Strings are UTF-8. `V` is the eight-byte little-endian
integer 3. All framed fields are mandatory, including empty fields; trailing
bytes, truncated lengths, unexpected field counts and values fail closed.

The binary offer/response envelope is:

```
F("croc/hybrid/wire/v1", V, "croc-pake-p384-mlkem768-v1", "p384",
  role, pake, kem, salt, features)
```

`role` is exactly one byte (0=A receiver/guest, 1=B sender/host).
`pake` is the exact pinned-library JSON wire value, 1..4096 bytes, passed
unchanged to the library. No JSON reconstruction is used in the transcript.
The PAKE JSON must be an object with unique, known field names. Integers and
points are validated by the pinned implementation. No private PAKE values are
sent. `kem` is A's 1184-byte ML-KEM-768 public encapsulation key or B's 1088-byte
ciphertext. A's salt is empty; B's is 32 random bytes. `features` is F of unique
ASCII feature strings sorted lexicographically; each is 1..128 bytes, at most
32 entries. Outer feature lists must equal the envelope's list. This binds SAS,
SSH rendezvous and transfer transport capabilities to the combined schedule.

The envelope limit is 12288 bytes, independent of the 4096-byte PAKE limit.
It is base64 in existing `b` / `Bytes` fields. Main/SSH messages use `t=pake`,
`v=3`, `b=envelope`, `f=features`; `b2` must be absent/empty. Local probes use
`Kind=pake1/pake2`, `Version=3`, `Curve=p384`, `Bytes=envelope`, empty `Bytes2`.
Fixed inner schemas avoid duplicate/unknown envelope fields. Outer JSON is
transport framing; duplicate keys, case aliases of schema fields and
noncanonical base64 (including whitespace and nonzero padding bits) are rejected
by the unauthenticated control decoder. Empty, null and absent optional outer
fields are equivalent. Unknown outer fields do not carry negotiation semantics.

## Identity and schedule

For role strings `receiver` and `sender`, ordered identities are
`F("croc/spake2/participant/v3", V, purpose, room, role-string)`.
These are supplied to the pinned identity-bound PAKE. Version 2 identity and
KDF helpers remain solely for old test vectors; production peers use version 3.
Purposes are `peer-transfer`, `local-ip-probe`, `peer-ssh`; room must be nonempty.

```
T = F("croc/hybrid/channel/v1", V, suite, purpose, room, "p384", idA, idB,
      exact-offer-envelope, exact-response-envelope)
IKM = F("croc/hybrid/secrets/v1", PAKE-session-key, ML-KEM-shared-secret)
PRK = HKDF-Extract-SHA256(B.salt, IKM)
K(label) = HKDF-Expand-SHA256(PRK, F("croc/hybrid/keys/v1", label, T), 32)
traffic = K("traffic")
confirmA = HMAC-SHA256(K("confirmation-a"), T)
confirmB = HMAC-SHA256(K("confirmation-b"), T)
SAS-root = K("sas")
session-ID = SHA256(T)
```

Both secret inputs are exactly 32 bytes. Every secret output depends on both.
Session ID is a public transcript identifier, not a secret output. This is an
RFC 5869 extract/expand construction requiring composition review, not a claim
that TLS hybrid analysis proves security here. Browser code uses HMAC directly
for RFC 5869 to avoid Web Crypto HKDF info limits; neither transcript is hashed
or truncated as a workaround.

## State machine and transport

A generates a fresh PAKE and KEM key per attempt and sends the offer. B validates
it, generates its PAKE response, encapsulates once and generates salt, then sends
the response. A updates PAKE, decapsulates, derives pending keys and sends
`t=pake-confirm,v=3,b=confirmA`. B validates A's confirmation and sends the
matching B confirmation before sending application data. A activates only after
validating B's confirmation. B activates only after validating A and successfully
sending its confirmation. Confirmation messages have no other negotiation fields.
No PAKE-only tag is ever sent. Correctly sized corrupted KEM ciphertext uses
ML-KEM implicit rejection and fails at combined-key confirmation.

Local probes use the same four flights (`pake1`, `pake2`, `confirm1`, `confirm2`)
before the existing encrypted endpoint request and response. SSH uses the same
component before terminal authorization; its subsequent SSH protocol stays at
its existing version. SAS commit/reveal and AES-256-GCM data formats are unchanged.

Unexpected roles, order, duplicates, versions, suites, malformed encodings or
failed confirmations abort the attempt. Failures expose no password-validity
signal beyond exchange failure. There is no timeout/capability-based downgrade.
Existing cancellation, invitation deadlines and transport routing apply; routing
fallback discards the probe state and creates fresh hybrid state. The fixed
pre-transfer handoff marker may terminate a probe after a delayed reply has
been drained, but releases no endpoint data or pending keys. Completion/failure/release drops private
state and pending keys. Go/JS garbage collection cannot guarantee erasure.
Instances are owned by one handshake/control loop; worker calls are serialized.

## Implementations and excluded surfaces

Go uses standard `crypto/mlkem` (FIPS 203). Browser uses pinned
`@noble/post-quantum` 0.7.1, MIT licensed, from the maintained noble project;
its official documentation specifies browser support, ML-KEM-768, ACVP tests,
and its security policy. Its library audit status is distinct from review of
this protocol. No universal Web Crypto ML-KEM support or transfer WASM is needed.
Worker release, cancellation and crashes terminate owned KEM state. SSH retains
its existing WASM transport.

Relay SIEC PAKE and relay PBKDF2/AES transport remain separate classical
surfaces with known/shared relay credentials. They provide no substitute for
peer security. Stored uploads retain their independent password-derived
format and are not upgraded; recorded stored ciphertext remains exposed to
password guessing. SSH host signatures are unchanged.

References checked 2026-12-02:
- https://pkg.go.dev/crypto/mlkem
- https://csrc.nist.gov/pubs/fips/203/final
- https://www.rfc-editor.org/rfc/rfc5869.html
- https://github.com/paulmillr/noble-post-quantum (API, MIT license, security policy)
- https://eprint.iacr.org/2024/1621 (two-PAKE combiners; not a proof of this KEM composition)
- https://www.rfc-editor.org/rfc/rfc10024.html (TLS context only; no conformance claim)
