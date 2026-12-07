# PQ handshake review and reproducible checks

Reviewed on 2026-12-07 against croc base `93dd713fb88bcc58dafd74e340d027d7c91cd0b2`
plus the working-tree PQ files. Both dependencies use schollz/pqpake `v0.1.0`
(commit `6a12240e01a387c19f5273bb9efb6bf6c7883bd0`). No changes were pushed.
This is a source review and empirical validation, not an independent professional
audit or a proof of the protocol, compiler, dependency, or browser runtime.

## Cryptographic review

The implementation follows the symmetric CPaceOQUAKE construction in
[draft-vos-cfrg-pqpake-04](https://datatracker.ietf.org/doc/html/draft-vos-cfrg-pqpake-04).
The full hybrid was checked against upstream code as described below. The source
review covered CPace's P-384 SHA-384 SSWU mapping and point validation, the
Kemeleon encoding, Tempo split public keys, the sequential combiner, implicit
rejection, application key derivation, confirmation, negotiation, and state disposal.

The application binding in [PQ.md](../../src/pakekey/PQ.md) includes the fixed
suite and version, purpose, room, ordered receiver/sender identities, fresh
32-byte nonce, all three payloads, ordered feature lists, and final PAKE
transcript hash. Altering these values either fails validation or changes the
confirmed key. The compatible v2 offer and PQ selection are bound into the
upgraded PQ exchange. The receiver remains initiator.

Only the **final** hybrid result enters the application HKDF. Traffic and the two
role-specific confirmation keys occupy separate HKDF output segments; the SAS
root has a separate domain. Neither endpoint activates the traffic key until it
checks its peer's confirmation; the sender sends its confirmation before key
activation. Wrong passwords yield unrelated provisional keys and then fail
application confirmation. Metadata and content remain behind confirmation and
any requested word verification. Tests compare matching verification words.

The Go P-384 map uses fixed-capacity saferith operations and nistec; Kemeleon
uses fixed-size byte arithmetic and a fixed batch for multiplier sampling.
Fresh scalar rejection depends on independent randomness. Tempo keeps `rho`
public while masking the other public-key component: the variable-time ML-KEM
matrix expansion consequently does not use a password-derived seed. This is the
specific timing concern described in [draft section 11.6](https://datatracker.ietf.org/doc/html/draft-vos-cfrg-pqpake-04#section-11.6).
This inspection is not a machine-code constant-time verification of Go or its
dependencies.

### Findings and limits

- **Browser side-channel risk remains.** Password-dependent P-384 mapping and
  curve work use JavaScript BigInt/Noble. Fixed byte loops in Kemeleon do not
  give the whole implementation constant-time behavior. A Worker keeps this
  work off the UI thread; it does not remove timing leakage. Keep the draft
  implementation labeled experimental. A hardened backend and specialist
  side-channel review remain necessary for stronger assurances.
- **Auto is opportunistic.** Per the requested compatibility policy, removing a
  peer's unauthenticated PQ capability can cause SPAKE2 selection in auto mode.
  This is not a guaranteed-PQ mode. Explicit `--pake pq` at either endpoint
  rejects a peer without PQ support, including a stripped advertisement.
  After selecting PQ, errors never retry SPAKE2.
- **Dropped messages can stall.** There is no short overall peer-handshake
  deadline. Some missing messages cause immediate order/confirmation rejection;
  otherwise cancellation closes the connection and releases handshake state.
  The tests exercise this explicitly without having the proxy close the socket.
  A bounded handshake deadline would improve availability.
- **Erasure is best effort.** Go and browser runtimes/dependencies can retain
  secret copies. In particular, the Go library's CPace generator buffer is not
  explicitly cleared after scalar multiplication. This is a memory-hygiene
  follow-up, not evidence of an on-wire authentication bypass.

### Browser timing behavior

`browser-timing.mjs` calls the actual built production engine Worker. It warms up
32 exchanges, then runs 800 fresh exchanges per browser: 200 per equal-length
password class, interleaving two byte patterns with correct/wrong passwords in
random order. It checks expected key agreement every time. RPC/clone time,
fresh entropy, garbage collection, and browser scheduling are included.
[Raw measurements and contrasts](browser-timing-results.json) are retained.

| Browser | Median start / respond / finish initiator / finish responder (ms) | UI heartbeat p95 / max (ms) |
| --- | --- | --- |
| Chromium | 0.9 / 2.4 / 3.0 / 0.8–0.9 | 5.8 / 6.2 |
| Firefox | 3 / 7 / 5 / 1 | 6 / 18 |
| WebKit | 1 / 2 / 3 / 1 | 9 / 9 |

The largest absolute Welch t statistic among the recorded comparisons was 4.19
(Chromium final responder, correct versus wrong password, mean difference about
0.030 ms). These small, noisy, timer-quantized samples do **not** establish the
absence of leakage or an exploitable attack. No statistical threshold is used as
a security acceptance test. The measurements demonstrate responsive UI timers
while the Worker runs; the structural BigInt limitation above remains.

Run from the croc root after `cd web && npm run embed`:

```sh
node security/pqpake/browser-timing.mjs
```

## Independent interoperability

The PQ-PAKE authors' reference explicitly omits P-384 configurations. We therefore
configured its **unchanged generic CPaceOQUAKE/OQUAKE/Kemeleon/ML-KEM code** with
the **unchanged independent CFRG CPace P-384/Sage/hash-to-curve code**. This is a
configuration adapter, not a separately maintained ready-made suite-5 library.
The independent process loads no croc, schollz/pqpake, CIRCL, or Noble code.

Pinned upstream sources:

- [PQ-PAKE reference](https://github.com/chris-wood/draft-pqpake/tree/1d8cc01e56dfe3d92a6d768aaa720a4615bb305f)
- [CPace reference](https://github.com/cfrg/draft-irtf-cfrg-cpace/tree/8fb4056e1b9201927d9f651b9970d9d5660c7892)
- [Hash-to-curve reference](https://github.com/cfrg/draft-irtf-cfrg-hash-to-curve/tree/d58a30aa856d8d7a67c1799702d24fde13e23feb)

`reference_adapter.py` adapts the method signatures, samples scalars using the
reference's 96-byte reduction, and tells the generic combiner that a full P-384
point occupies 97 bytes (its API otherwise assumes scalar/point sizes coincide).
It selects SHA-384, ML-BUA-sKEM-1024, and the draft's suite-specific DST. No
cryptographic operation was copied from our implementation. Sage preprocessing
changes syntax only; upstream source files are not patched.

**128 fresh full exchanges passed**: Go and TypeScript public APIs against the
independent process, both initiator/responder roles, eight cases for each of
matching inputs, different passwords, different public contexts, and different
secret contexts. Inputs include empty values and passwords longer than a hash
block. Success requires exact final-key and transcript agreement; mismatched
inputs must produce different keys. All three wire lengths are checked:
99 / 1759 / 1600 bytes.

[Results](independent-interop-results.json) retain case outcomes and wire digests.
[A deterministic full reference fixture](reference-suite5-fixture.json) retains
all three messages, inputs, test RNG seeds, final key, transcript, and source pins.
All fixture secrets are synthetic. The fixture is generated by the independent
process alone; live cross-implementation exchanges supply the interoperability
evidence. Agreement is evidence of compatibility, not a security proof.

Reproduce with SageMath 10.10 (we used an isolated conda-forge osx-arm64
environment), Go, Node, and croc's installed web dependencies:

```sh
git clone https://github.com/chris-wood/draft-pqpake.git /tmp/pqpake-reference
git -C /tmp/pqpake-reference checkout 1d8cc01e56dfe3d92a6d768aaa720a4615bb305f
git clone https://github.com/cfrg/draft-irtf-cfrg-cpace.git /tmp/cpace-reference
git -C /tmp/cpace-reference checkout 8fb4056e1b9201927d9f651b9970d9d5660c7892
git -C /tmp/cpace-reference -c url.https://github.com/.insteadOf=git@github.com: submodule update --init
# Activate the Sage environment first, so GAP and shared libraries are available.
python security/pqpake/prepare_reference.py /tmp/cpace-reference
SAGE_PYTHON="$(command -v python)" \
  PQPAKE_REFERENCE=/tmp/pqpake-reference CPACE_REFERENCE=/tmp/cpace-reference \
  node security/pqpake/independent-interop.mjs
```

The runner verifies source commits and rejects modifications to tracked upstream
source. Sage 10.10 removed `sage --preparse`; `prepare_reference.py` invokes
Sage's own preparser and writes the generated modules into upstream `sagelib/`.

## Adversarial relay transfers

**207 checks passed**: Chromium, Firefox, and WebKit; CLI→browser,
browser→CLI, and browser→browser; one byte-verified successful baseline plus
22 faults for each combination. The real CLI binary, production browser assets,
normal relay admission, WebSocket gateway, and real relay are used. A separate
loopback-only test proxy intercepts framed control messages sent by that relay.
No cryptographic primitive or peer state machine is mocked. Data ports use the
normal relay unchanged.

Faults cover payload mutation in flights 1/2/3; changed suite/nonce/features;
changed initial capability offer; both confirmation tags; duplicate flights
1/2/3; replay of flights 1/2/3 cached **only from a byte-verified successful
previous session**; confirmation A reordered before flight 3; and dropping each
flight and confirmation without closing its connection.

Every fault must actually hit the intended frame. Each rejected or cancelled
transfer must leave the receiver without a file offer, downloaded contents, or
output files. CLI receivers must not print the private filenames. Observed
protocol versions after PQ selection must stay v3. Drop cases check the metadata
gate over a live stalled connection and cancel when still pending. A dropped
flight 3 may fail immediately when the subsequent confirmation arrives early;
a dropped confirmation B can fail when encrypted control follows it. Those are
failures, not successful timeout detection.

Run from `web/`:

```sh
CROC_E2E_ADVERSARIAL=1 npm run test:e2e -- --grep 'Adversarial relay'
```

The harness records `relay-observations.json` in each Playwright output folder
and attaches it to the test result. It logs frame kinds and versions, not keys,
codes, filenames, or file contents. The proxy accepts only explicit loopback
addresses and is located in `web/testdata`; it is never part of croc binaries.
This matrix exercises handshake/control faults, not arbitrary encrypted file
chunk corruption or every possible malicious TCP schedule.

After adding persisted observations, an additional 18-case smoke run passed
(successful baselines and dropped flight 2, all direction/browser combinations).
[Its retained observations](adversarial-relay-smoke-results.json) confirm nine
successful baselines and nine actual fault hits followed by cancellation.

The separate default-negotiation check also passed all 30 cases across the same
three browsers: both CLI/browser directions; auto↔auto; either side explicitly
requiring PQ; genuine pre-PQ CLI fallback; and rejection of that CLI when PQ is
required. The pre-PQ binary was built from croc commit `442f513e`.

```sh
CROC_E2E_PQ_LEGACY_BINARY=/path/to/pre-pq-croc \
  npm run test:e2e -- --grep 'Automatic PAKE|Pre-PQ compatibility'
```
