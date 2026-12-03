# Experimental hybrid handshake implementation report

Implemented 2026-12-02 against baseline `69ec5b2e8b821635dc71fe01131fa6d576aebea2`.
Protocol: [HYBRID_HANDSHAKE.md](HYBRID_HANDSHAKE.md).
**Qualified external cryptographic review has not occurred. This is experimental,
not a production-ready post-quantum PAKE or a security proof.** No release,
publication, deployment, push, tag, or dependency change to PAKE was performed.

## Result and migration

Live transfers, local endpoint discovery and SSH rendezvous now require peer
version 3, P-384, and fresh ephemeral ML-KEM-768. The binary suite envelope binds
both PAKE messages, KEM public key/ciphertext, salt, identities, room, purpose,
roles, version, curve, suite and canonical feature advertisements. RFC 5869
extract/expand combines both secrets with separate traffic, confirmation and SAS
labels. Application keys and SAS material remain private until confirmation.
The public session ID hashes the transcript; it intentionally does not depend
on either secret. Correctly sized corrupted ciphertext uses implicit rejection
and fails combined-key confirmation.

The Go component owns the state machine; browser state belongs to serialized
worker handles. Release, cancellation, completion and failure drop private
references. Garbage-collected languages cannot guarantee erasure. Native peer
pre-authentication reads and decompression are capped at 24 KiB, PAKE at 4 KiB,
and binary envelopes at 12 KiB. Browser control decompression is capped at
24 KiB and its envelope parser at 12 KiB; its existing generic frame transport
retains the 64 MiB hard ceiling used for large authenticated file metadata.

CLI transfers and SSH guests default to P-384, as do browser transfers/SSH.
Other configured curves fail with a clear error, including remembered CLI
settings; select `--curve p384`. Both peers and self-hosted browser clients must
upgrade. There is no legacy peer mode, capability downgrade or timeout-based
classical retry. Version 2 helpers remain solely to check old frozen vectors;
production flows no longer call them. Existing relays forward the new opaque
messages. Local routing fallback discards probe state before a fresh hybrid
transfer handshake.

Browser ML-KEM uses exact `@noble/post-quantum` 0.7.1, MIT licensed, whose
[official security policy](https://github.com/paulmillr/noble-post-quantum/blob/main/SECURITY.md)
lists 0.7.1 as supported. API and license were checked against the official
project. Its dependency graph uses the same pinned noble curves/hashes versions
already present. Files/text remain free of WASM; SSH retains its WASM transport.

SAS commit/reveal and explicit consent remain in place. Browser receivers can
again request word comparison, and separate word elements now contain a literal
space so DOM/copy/assistive text matches the CLI. AES-256-GCM chunk encryption,
nonce/tag layout, file hashing and stored-transfer formats are unchanged.

## Validation

Environment: Linux amd64, Intel i9-13900K, Go 1.27.4, Node 22.23.2. Node was
selected explicitly from `/home/zns/.nvm/versions/node/v22.23.2/bin` to meet the
repository's engine requirement.

Passed:

```sh
go test ./src/pakekey ./src/hybrid ./src/message ./src/croc ./src/sshshare ./src/tcp ./src/sas
go test -race ./src/pakekey ./src/hybrid ./src/croc ./src/sshshare ./src/tcp
go test -race ./src/hybrid ./src/croc ./src/sshshare ./src/message
go test -tags croc_no_tailcat ./src/croc ./src/cli ./src/hybrid -run 'TestRelayOnly|TestIndependentSchedule|TestMutualConfirmation'
go test ./src/hybrid -run '^$' -fuzz '^FuzzEnvelope$' -fuzztime 10s
go test ./src/hybrid -run '^$' -fuzz '^FuzzHandshakeState$' -fuzztime 10s
npm --prefix web test
npm --prefix web run typecheck
npm --prefix web run embed
```

The frontend suite passed **382 tests in 38 files**. The two fuzz smoke runs
executed 269,261 envelope inputs and 247,647 state sequences without failures.
Go/native, JavaScript/native in both roles for all three purposes, and
JavaScript/JavaScript exchanges verify all secret outputs and public session
IDs. Frozen Python-stdlib vectors independently check framing, identities and
RFC 5869 outputs; selected NIST ACVP FIPS 203 vectors check key generation and
encapsulation. The Go standard library and JavaScript implementation also agree
on decapsulation and implicit rejection.

Negative coverage includes each secret's independent influence on every secret
output, context and transcript changes, suite/version/curve/salt/feature
alteration, PAKE and KEM substitution, invalid roles, noncanonical public keys,
truncation/oversize, duplicate JSON keys and case aliases, noncanonical base64,
reflection, replay, ordering, failed confirmation, cancellation/released
handles, worker failure, concurrency, fresh attempts and authenticated endpoint
withholding. Existing reconnect, delayed-discovery routing fallback, SAS,
metadata gates, terminal authorization and file-data tests remain active.

The applicable Playwright matrix passed **104 tests**, with **12 optional
frozen-browser tests skipped** because their separate historical browser builds
were not supplied. Chromium and Firefox ran desktop settings; WebKit used the
390×844 mobile viewport. SSH ran in Chromium using its established WASM
transport; files, text, stored transfers and worker primitives ran with WASM
blocked. An actual version 2 baseline CLI was supplied: all twelve mixed
version browser/CLI rejection cases (both directions, with/without requested
SAS, across three browsers) passed. Command, from `web/`:

```sh
CROC_E2E_PRIVACY=1 \
CROC_E2E_SAS_LEGACY_BINARY=/tmp/croc-hybrid-baseline-v2 \
CROC_E2E_PERF_OUTPUT=/tmp/hybrid-transfer-perf.json \
npx playwright test --grep 'native worker|hybrid worker|native browser|native CLI|CLI → Web|Web → CLI|Web → Web|CLI SSH host|SAS |Hybrid rejects version 2|Legacy --ask'
```

The real frozen native compatibility script also passed all nine cases against
`ebcdc31b413991e4892260b9f43697eb1797f7ca`: six mixed-version attempts rejected
before metadata, plus SHA-256-verified version 3 transfers of 3, 4 and 256 files
through the frozen version 2 relay. The script's bundle-count expectation now
matches the existing native 1024-file capability. Command:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 scripts/test-bundle-compatibility.py \
  --artifacts /tmp/croc-hybrid-compatibility-verified \
  --old /tmp/croc-hybrid-compatibility-final/bin/old \
  --new /tmp/croc-hybrid-final
```

The unfiltered matrix was attempted first. It encountered stale UI assertions
(the old “Send live” button and an expected 12px receive button versus current
14px). Worker and transfer navigation selectors were updated so protocol checks
could run; the unrelated font-size assertion remains. No claim is made that
the entire unfiltered UI suite is green.

`go test ./... ./web/testdata/oracle` was run and fails only these three
pre-existing relay-pool assertions, which also fail in an untouched Git archive
of the baseline:

- `src/cli: TestAssignPublicRelayForCode`
- `src/publicrelay: TestRelaysReturnsProtocolOrderAndCopy`
- `src/webrelay: TestNormalizeConfigAllowsPublicRelayPortPools`

Their fixtures expect a four-relay pool while production already has five.
All other packages passed. Generated embedded outputs remain ignored according
to repository policy. CI now includes hybrid portability/race/fuzz checks and
uses fail-closed migration expectations for historical peers.

## Performance observations

`go test ./src/hybrid -run '^$' -bench BenchmarkHandshake -benchmem -count=3`
measured 1.90–2.18 ms for both peers in one process, approximately 146 kB allocated
and 938–949 allocations per exchange. Minimal binary envelopes plus both tags
occupied 4,429–4,430 bytes, excluding JSON/base64, compression and transport
headers. Production feature lists add their advertised bytes. KEM work occurs
once at startup, never per file or chunk.

The reproducible `web/e2e/hybrid-performance.spec.ts` probe measured both roles
in one worker, with no network RTT included:

| Browser | Cold worker start | First exchange | Warm median | Established AES worker throughput |
| --- | ---: | ---: | ---: | ---: |
| Chromium | 16.8 ms | 33.6 ms | 10.4 ms | 442 MiB/s |
| Firefox | 137 ms | 51 ms | 20 ms | 471 MiB/s |
| WebKit, mobile viewport | 18 ms | 35 ms | 11 ms | 762 MiB/s |

Chromium's retained worker usage after GC was 1,530,892 bytes of JS heap plus
100,260 bytes of backing storage (and 21,392 embedder bytes). Other engines did
not expose comparable worker heap counters. The worker bundle is 97.44 kB
minified. The matrix verified a roughly 35.5 MB executable transfer; the final
WebKit observation was 12.3 MiB/s including transfer startup and verification.
These are noisy local observations, not physical-mobile benchmarks or
cross-version throughput guarantees. Source inspection and interoperability
checks confirm the established file cipher path and data format are unchanged;
no PAKE/KEM operations were added to chunk processing.

## Remaining security surfaces and review

Relay login/rendezvous transport still uses classical SIEC PAKE and the relay's
shared weak credential/PBKDF2 path; peer security does not rely on it. Stored
uploads retain their independent password-derived encryption and remain exposed
to recorded-ciphertext password guessing. Historical sessions, reused passwords
and SSH signature algorithms are not upgraded. Authentication remains classical;
an attacker already breaking P-384 during a live exchange is outside the target.

External analysis of this exact PAKE/KEM composition and its Go/TypeScript
implementation is still required before claiming production post-quantum
security. The cited PAKE-combiner and TLS-hybrid research does not prove this
protocol. Physical mobile memory/CPU measurements and the optional historical
browser-artifact matrix remain separate validation limits.

## Modified files
- `.github/workflows/ci.yml`
- `README.md`
- `scripts/test-bundle-compatibility.py`
- `src/cli/cli.go`
- `src/croc/bundle_test.go`
- `src/croc/croc.go`
- `src/croc/croc_test.go`
- `src/croc/file_manifest_test.go`
- `src/croc/git_transfer_test.go`
- `src/croc/local_probe_test.go`
- `src/croc/outdir_test.go`
- `src/croc/prompt_test.go`
- `src/croc/relay_only_build_test.go`
- `src/croc/socks5_test.go`
- `src/croc/stdout_cleanup_test.go`
- `src/croc/tailcat_negotiation_test.go`
- `src/croc/tailcat_transfer_test.go`
- `src/croc/throttle_test.go`
- `src/docs/HYBRID_HANDSHAKE.md`
- `src/docs/HYBRID_IMPLEMENTATION_REPORT.md`
- `src/docs/NATIVE_BROWSER_TRANSFERS.md`
- `src/hybrid/hybrid.go`
- `src/hybrid/hybrid_test.go`
- `src/hybrid/testdata/generate.py`
- `src/hybrid/testdata/mlkem-acvp.json`
- `src/hybrid/testdata/schedule.json`
- `src/message/json.go`
- `src/message/json_test.go`
- `src/message/message.go`
- `src/pakekey/pakekey.go`
- `src/sshshare/client.go`
- `src/sshshare/protocol.go`
- `src/sshshare/protocol_test.go`
- `src/tcp/tcp_test.go`
- `web/e2e/hybrid-performance.spec.ts`
- `web/e2e/native-primitives.spec.ts`
- `web/e2e/transfers.spec.ts`
- `web/package-lock.json`
- `web/package.json`
- `web/src/App.tsx`
- `web/src/SASVerification.test.tsx`
- `web/src/SASVerification.tsx`
- `web/src/protocol/client.test.ts`
- `web/src/protocol/client.ts`
- `web/src/protocol/codec.test.ts`
- `web/src/protocol/codec.ts`
- `web/src/protocol/engine.test.ts`
- `web/src/protocol/engine.ts`
- `web/src/protocol/hybrid.test.ts`
- `web/src/protocol/hybrid.ts`
- `web/src/protocol/key.ts`
- `web/src/protocol/native-interop.test.ts`
- `web/src/protocol/operations.ts`
- `web/src/protocol/pake.ts`
- `web/src/protocol/relay.ts`
- `web/src/protocol/ssh.ts`
- `web/src/protocol/strict-json.ts`
- `web/testdata/oracle/main.go`
