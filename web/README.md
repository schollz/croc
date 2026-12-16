# croc web

The croc web client is a React/Vite app that sends and receives files, joins
shared `croc ssh` terminals, and exchanges short direct text messages with
ordinary `croc` CLI peers. Its production build and SSH WebAssembly runtime are embedded in
the separate `croc-web` binary. `croc-web` serves the website, runtime
configuration, health check, and opaque WebSocket-to-TCP bridge from one HTTP
address. File metadata and contents remain encrypted between the browser and
the other croc client.

When the server is started with `--store-dir`, the UI also offers an explicit
stored mode with a sender-selected finite lifetime. It encrypts file names,
metadata, and 4 MiB chunks in the browser, uploads only ciphertext, and
produces both a browser link and a CLI token. The transfer is deleted after its
verified-download allowance or selected lifetime, whichever comes first. The
normal direct-transfer mode remains the default.

Stored transfers use native Web Crypto (HKDF-SHA-256 and AES-256-GCM) and a
small SHA-256 module worker. Uploading, inspecting, downloading, and verifying
stored files use no WebAssembly. Direct files and text also run without
WebAssembly; only SSH transport uses the Go runtime.

Both send modes can display a QR code for the browser receive URL. Direct-mode
codes open the receive page with the croc code filled in and connecting, while
stored-mode codes contain the complete encrypted share link.

Direct mode also offers a secondary text composer compatible with
`croc send --text`. Text is reviewed before display, verified in memory, and is
never downloaded or placed in temporary storage. Text payloads are limited to
1 MiB of UTF-8 content.

Direct protocol operations use a lazily started TypeScript module worker:

- PAKE over exactly pinned `@noble/curves` 2.5.0, with all five Go curves
- lossless Go-compatible PAKE JSON through `lossless-json` 4.3.4
- Web Crypto PBKDF2-SHA-256, identity-bound HKDF using HMAC, mutual confirmation,
  and AES-GCM with reusable imported keys per transfer
- browser Compression Streams for raw DEFLATE with bounded decompression
- incremental zero-seed XXH64 using paired 32-bit words

Code generation uses the same vendored 7,223-word Google English list as the
CLI and `crypto.getRandomValues`. Entries are unique lowercase ASCII words of
at least three letters, without hyphens. Older EFF codes remain accepted.
Code parsing and SHA-256 relay selection do not start the protocol worker.
Files/text require current evergreen browsers on HTTPS or localhost with Web
Crypto and raw DEFLATE Compression Streams. Missing capabilities produce an
error before connecting. There is no WASM fallback. The Go interoperability
oracle and shared vectors live in `testdata/`; `npm test` builds the oracle
with the repository's pinned Go dependencies.

SSH mode accepts a pasted six-word invitation and joins through the ordinary
croc relay fallback. Shared PAKE authentication uses the native engine; the
pinned SSH client runs in browser WASM, while
the terminal uses xterm.js. The SSH UI, xterm.js, and the separate
`croc-ssh.wasm` module are loaded only after SSH mode is selected. A host's
role-specific browser links carry the invitation in the URL fragment, which is
not sent to the server; the page removes it from the address bar after reading
it and otherwise keeps it only in memory, not browser storage, logs, or
analytics.

Active sends and receives show total and per-file progress, measured bytes per
second, and an ETA calculated with `arrival-time`.

## Verify live transfers with two words

Select **Confirm with verification words** before sending or receiving live files or
text. A CLI peer can require the same step with `--confirm`. Both devices display
the same two PGP words; compare both, in order, with the other person over a
trusted call or independent authenticated channel, then choose **Words match**
on both devices. **Cancel** refuses the transfer. No file list or payload is
exchanged before approval. File acceptance remains a separate step afterward.
The CLI's `--ask` option retains its original machine-ID prompts independently
of `--confirm`.

This is a 16-bit SAS comparison adapted from RFC 6189, with fresh commitments
and random nonces bound to croc's confirmed PAKE session. It requires both users
to actually compare the words and has a 1-in-65,536 guessing probability per
independent attempt. It is not full ZRTP interoperability. Unsupported peers
must upgrade; stored transfers do not support live comparison. New PAKE sessions
require fresh words and fresh approval.

Protocol callers may pass `confirm: true` to `sendFiles` or `receiveFiles`. Both
must provide `onVerifySAS(challenge, signal)` whenever either peer requests
verification; returning false, throwing, cancellation, or disconnect refuses
verification. The callback must settle when its signal aborts.

The wire protocol and shared Go/TypeScript fixtures live in
[`src/sas`](../src/sas). Browser verification uses native Web Crypto.

## Local development

To manually try SAS verification with the local website, run `make serve` from
the repository root in one terminal. In another terminal, run `make send-test`:
croc generates a fresh code and prints a receive link at `http://localhost:9014`.
Open that link to receive in the browser. To try the other direction, send from
the local website and run `make receive-test`, then paste its code or browser
link at the prompt; links automatically load the site's relay settings. The two
Make targets can also exchange files by pasting the sender's code at the prompt.

Both targets use `--confirm`: compare both words and explicitly approve on each
side, then accept the offered file. `send-test` sends `README.md` by default;
override with `make send-test TEST_FILE=path/to/file`. `receive-test` saves to
`tmp/receive-test`, configurable with `TEST_OUT_DIR`. Set `TEST_WEB_URL` if the
website is served at a different local URL. These targets use separate croc
config directories under `tmp/` and do not start a server.

Use Node.js 22.22.2+, 24.15.0+, or 26+ to match the build and test tools.
CI uses Node.js 24.

From this directory:

```bash
npm install
npm run dev:stack
```

This builds and embeds the complete client, then runs:

```bash
croc-web localhost:5173
```

The local shortcut binds directly to `localhost:5173`; both the website and
WebSocket relay are available there. For frontend hot reloading, run:

```bash
npm run dev:hot
```

Useful checks:

```bash
npm test
npm run test:e2e
npm run typecheck
npm run build
npm run embed
make build-web
go test ./...
```

`npm run embed` builds only SSH WASM and the Vite client and copies the result
into
the ignored `src/webassets/dist` directory, where Go's embed package includes
it only in `croc-web`. The generated files are not committed. A deployed
`croc-web` binary does not need this directory or any external static files.

The Playwright suite builds real `croc` and `croc-web` binaries, starts an
isolated local croc relay and unified embedded server on temporary ports, then
verifies file transfers byte-for-byte and a real CLI-hosted SSH session through
the browser. Install the browsers once with
`npx playwright install chromium firefox webkit`. Files, text, and Store run
in Chromium, Firefox, and mobile-sized WebKit with WebAssembly disabled in
pages and workers and all WASM/Go glue requests blocked. SSH integration runs
separately in Chromium with WASM enabled. To test Store with ads and analytics
configured, run
`CROC_E2E_PRIVACY=1 npx playwright test stored-native.spec.ts` after `npm run embed`.
Test processes use an isolated
`CROC_CONFIG_DIR` and storage directory and do not read or change remembered
croc settings.

## Custom relay

The server fixes an ordered upstream host list and allowlists every TCP port so
`/ws` cannot be used as an arbitrary network proxy. A one-host self-hosted
pool can be configured with:

```bash
croc-web --pass YOUR_RELAY_PASSWORD \
  --bind 127.0.0.1:9014 \
  --relays relay.example.com \
  --ports 9009,9010,9011,9012,9013,9014,9015,9016,9017 \
  files.example.com
```

The server supplies relay settings through `/config.js`. By default it reads
`relays.getcroc.com` TXT every 60 seconds, preserving the listed order:

```text
v=croc1;relays=relay-one.example:9009,relay-two.example:9009
```

Failed lookups fall back to `1.getcroc.com:9009` through `4.getcroc.com:9009`.
Use `--relays` to override discovery. Directory updates leave active transfers
on their selected relays.

For generated direct sends, the browser stores the winning relay address in the
functional `croc-best-relay` cookie for 30 days. Later sends reuse that exact
address without probing or extending the cookie lifetime. Invalid pool entries
are replaced automatically. A relay connection failure clears the cookie, so
the next send races the configured pool again; clearing site cookies forces the
same refresh manually.

The unified server exposes:

- `GET /` and embedded static client assets; curl and wget receive the
  installer script at `/` while browsers receive the web client
- `GET /config.js`
- `GET /healthz`
- `GET /ws?relay=<zero-based-index>&port=<allowlisted-port>` upgraded to a
  binary WebSocket; both values must be in the configured allowlists
- `/api/v1/store/transfers` and its descendants when `--store-dir` is set

## Requiring a login

A self-hosted site is open to anyone who can reach it. To require signing in,
set a username and a password:

```bash
CROC_WEB_USER=ada \
CROC_WEB_PASSWORD=/run/secrets/croc-web-password \
croc-web --bind 127.0.0.1:9014 files.example.com
```

The same settings are available as `--login-user` and `--login-password`. The
password may be given directly or as the path of a file that contains it; avoid
the flag on shared machines, where other users can see command lines. Visitors
get a sign-in page that password managers can fill, and stay signed in for 12
hours or until the server restarts. Every route except `GET /healthz` needs the
session, including `/ws` and the stored-transfer API.

Serve the site over HTTPS and have the reverse proxy set `X-Forwarded-Proto`,
so the session cookie is marked `Secure`. The login covers the website only: it
does not protect the relay, and command-line transfers do not use it. `croc
store` cannot upload to or download from a site that requires a login. A stored
link opened while signed out loses its `#` key during sign-in; open it again
afterwards.

## Production topology

Run `croc-web` behind an HTTPS reverse proxy:

```bash
croc-web --bind 127.0.0.1:9014 getcroc.com
```

Optional Umami analytics are enabled only when both runtime variables are set:

```bash
UMAMI_URL=https://umami.schollz.com \
UMAMI_WEBSITE_ID=website-uuid \
croc-web --bind 127.0.0.1:9014 getcroc.com
```

Successful browser transfers emit the custom events `send-direct`,
`send-with-storage`, and `receive`; a successfully connected browser SSH
session emits `ssh-browser-session` once, excluding automatic reconnections.
When Umami is not configured, event tracking is disabled and transfers and SSH
sessions behave identically. When configured, the server injects Umami's
deferred script into page `<head>` elements except stored-link routes (`/s/…`).
Stored-link pages exclude both ads and analytics scripts, including on invalid
links, because scripts can read the fragment's decryption key. Umami records its normal
pageviews, and custom activity events remove query strings and fragments from
the reported URL. The server also emits the `installer-curl` event after
successfully serving the installer script for a curl `GET /`; wget downloads
and HEAD requests are not counted. This server-side event reports only the site
hostname, `/` path, event name, and croc version.

Proxy the complete origin—including WebSocket upgrades—to
`127.0.0.1:9014`, preserving the original `Host` header. The server returns the
site at `/` and the WebSocket bridge at `/ws`, so no split routing or external
static file deployment is required. TLS certificates remain at the reverse
proxy.

Temporary storage is disabled unless a directory is explicitly configured:

```bash
croc-web \
  --bind 127.0.0.1:9014 \
  --store-dir /var/lib/croc/store \
  --store-max-transfer 1GiB \
  --store-quota 5GiB \
  --store-min-free 512MiB \
  --store-max-expiration 2w \
  getcroc.com
```

The store directory is locked to one server process and should be persistent,
private, writable only by the croc service account, and excluded from backups.
If a trusted reverse proxy supplies `X-Forwarded-For`, identify its network
with repeatable `--store-trusted-proxy CIDR` flags; untrusted forwarding
headers are ignored. See
[`src/docs/STORED_TRANSFERS.md`](../src/docs/STORED_TRANSFERS.md) for all
limits and operational details.

`--bind` defaults to `127.0.0.1:9014`. When an explicit loopback website
address with a port is used, such as `localhost:5173`, the local shortcut binds
there unless `--bind` is explicitly provided.

## Current boundaries

- One peer and one transfer at a time.
- Text messages are direct-only; stored mode accepts regular files only.
- Multiple selected files can be sent; sending folders and ZIP creation are not
  implemented.
- Nested folders and empty folders sent by a CLI can be received when the
  browser supports directory access. The individual-download fallback flattens
  names and adds numeric suffixes for collisions.
- Local multicast, direct browser-to-browser transfers, and non-xxhash live
  transfers are not implemented.
- Stored uploads accept regular files only. CLI stored downloads can resume
  completed chunks; browser stored downloads stream when supported and do not
  resume after the tab closes.
- Browser SSH is join-only and relay-only. It cannot host a shell or connect to
  an arbitrary SSH server; mobile terminal interaction is best-effort.
- Current evergreen browsers are targeted; directory access depends on browser support.

See [native transfer implementation and performance evidence](../src/docs/NATIVE_BROWSER_TRANSFERS.md)
for protocol details, interoperability checks, and benchmark methods.
