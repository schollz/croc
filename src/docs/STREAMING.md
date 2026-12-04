# Streaming protocol v1 (T3.1)

`src/stream` provides `NewWriter(io.Writer, key)` (`io.WriteCloser`) and
`NewReader(io.Reader, key)` (`io.Reader`) over reliable TCP/QUIC byte streams.
Constructors do no I/O. `Write` sends immediately; `Close` sends FIN without
closing the transport. Read releases only authenticated plaintext. Objects are
not concurrency-safe; callers own deadlines, cancellation and transport closure.

## Metadata and negotiation contract

`croc.FileInfo.Streaming` is JSON `st,omitempty` (absent means false). Live input
has unknown final `Size`/`Hash`; FIN determines completion. T3.1 adds this field
and codec. T3.2 implements CLI, capability negotiation and live receive dispatch.
Integration **must** negotiate `stream-v1` over the authenticated PAKE channel
and reject unsupported peers, never interpreting a stream as a zero-byte file.
The capability is not advertised yet; ordinary file metadata stays unchanged.

## Wire format

Integers are unsigned, big endian. Each unidirectional stream uses one dedicated
reliable transport stream, without additional `comm` framing.

| Part | Layout |
| --- | --- |
| Preamble (40 bytes, once) | ASCII `crocstr`, version byte `0x01`, random 32-byte salt |
| Frame header (12 bytes) | `seq: uint64`, `len: uint32` (plaintext length) |
| Frame body (`len + 16` bytes) | AES-256-GCM ciphertext followed by its 16-byte tag |
| FIN | A normal authenticated frame with `len = 0` and no plaintext |

Sequence starts at zero, incrementing by one through FIN. `len` is 0..32768;
zero means FIN (`Write(nil)` emits nothing). Data uses sequence 0..2^32-2;
reserve 2^32-1 for FIN (at most 2^32 GCM invocations, under 128 TiB). Continue
beyond that using a fresh session. Read stops at FIN; the caller closes/finishes
the dedicated transport and must not consume trailing bytes as live data.

## Encryption and failure handling

Both ends supply the same **32-byte secret directional transfer key**, freshly
derived from the PAKE-authenticated session for each transfer/direction using a
streaming-specific label; never use the password or certificate fingerprint.
Writers generate the salt with `crypto/rand`, then derive:

```text
AES key = HMAC-SHA256(transfer key, "croc/stream/v1/aes-256-gcm\x00" || salt)
nonce   = 0x00000000 || big-endian uint64(seq)    # 12 bytes
AAD     = big-endian uint64(seq)                # 8 bytes
```

Domain/salt separate keys and prevent nonce reuse across writers. Salt changes
fail authentication; magic/version are validated. Length changes alter the
ciphertext/tag boundary and cannot authenticate. Reject oversized lengths before
body reads, missing/reordered/replayed sequences, invalid tags and EOF before FIN.
Earlier authenticated data may already have played when a later error occurs.
Read errors and writer I/O errors are terminal; restart on a fresh stream.
Frame replay is detected **within** a stream. Whole-session replay protection
requires fresh transfer keys and authenticated transfer identity at integration.

Only close the writer after source EOF. On source error/cancellation, abort the
transport, so the receiver sees an incomplete stream instead of a valid FIN.

## Acceptance checks

`go test ./src/stream` covers replay/reordering, tampering, truncation, size bounds,
partial I/O, independent .NET wire vectors, delivery before FIN, and **100 MiB
random data over `net.Pipe`** with matching counts/SHA-256. Metadata coverage:
`go test ./src/croc -run TestStreamingFileInfoWire`. Before merge, run
`go test ./...` and obtain another team member's PR review.
