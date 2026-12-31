# Harness SDK protocol

Design, 31 December 2026 (ar-3mu2temr, epic ar-aac4gtjr). It turns the
approved design note on ar-bi7iu5od (§2, §4 and Decisions, Edward,
31 December 2026) and the spike report on ar-n6jqswk2 into the protocol
the Python and TypeScript SDKs implement. Nothing of the SDK packages
is built here: this page and the fixtures under
`sdk/conformance/testdata` are the contract those packages will run.

The SDK is a library that speaks ariesd's wire protocol itself. It does
not wrap MCP and does not shell out to `aries`. Examples use
`example.com` and `alice`. The principal always comes from the key or
the sign-in, never from an argument.

## Contents

1. [Transport and frames](#1-transport-and-frames)
2. [Handshake and versioning](#2-handshake-and-versioning)
3. [Authentication](#3-authentication)
4. [TLS and X25519MLKEM768](#4-tls-and-x25519mlkem768)
5. [Operations the SDK exposes](#5-operations-the-sdk-exposes)
6. [Idempotency and fail-fast](#6-idempotency-and-fail-fast)
7. [Usage records and trace context](#7-usage-records-and-trace-context)
8. [Errors](#8-errors)
9. [Harness names](#9-harness-names)
10. [Adapter run lifecycle](#10-adapter-run-lifecycle)
11. [Packages, runtimes and candidate dependencies](#11-packages-runtimes-and-candidate-dependencies)
12. [Conformance fixtures](#12-conformance-fixtures)
13. [What waits on other work](#13-what-waits-on-other-work)

## 1. Transport and frames

HTTPS only in the first release. The client opens
`GET /v1/connect` as a WebSocket (`wss://aries.example.com/v1/connect`)
and then speaks the same newline-delimited JSON frames as
`internal/proto`. There is no REST API for ops. SSH stays out of the
SDK: it would need an SSH client library in each language.

`GET /.well-known/aries` is what a client may read before it signs in:
the server's version, the transports on, and how one signs in (`key`,
`signin`, `workload`). Discovery is an HTTPS GET, not a protocol frame.
The same TLS rules as [§4](#4-tls-and-x25519mlkem768) apply to it and
to the token endpoint.

Frames, short keys and the request sequence are those of
`internal/proto/doc.go`. A request is
`{"t":"req","id":1,"op":"show","a":{"id":"ar-a1b2c3d4"}}` and may carry
the caller's W3C `traceparent` in `tp` (and `ts`). Empty fields are
omitted. A frame is at most 4 MiB. Clients ignore unknown result fields
and frame types.

Over HTTPS with a principal key, three messages pass after the upgrade
and before hello: `key.offer`, `key.challenge`, `key.proof`
([§3](#3-authentication)). With a sign-in, the token and a DPoP proof
go on the upgrade and hello follows at once.

## 2. Handshake and versioning

The SDK package has its own semantic version. At connect it sends
**protocol 14**, which v0.12.0 (accepts 13 to 14) and `main` and the
next release (accept 14 to 15) both take.

Hello carries `v` (the SDK's version), `p` (14), `proj` (the project
UUID), `s` (session), `m` (machine) and `h` (harness). The welcome
echoes the session and names the principal the key or sign-in proved,
and the server's protocol range `min`/`max`. The SDK reads that range
and, when 14 is outside it, refuses with the server's `version` error
and its fix. There is no step-down.

The SDK uses a protocol 15 feature only when the welcome's `max` is at
least 15. A protocol 14 server refuses those fields and ops as unknown.

A hello at protocol 14 or 15, a welcome from each of those server
ranges, and a refusal are in `hello-welcome.json`.

Session id: the harness's own run or thread id when it has one, else
one per process, sent as hello `s`.

## 3. Authentication

Identity is implicit. No SDK call takes a principal. The welcome's
`pr` is who the server took the connection for.

### 3.1 Principal key

The key is read from a file named by `ARIES_KEY_FILE` or an explicit
path, or from `ARIES_PRIVATE_KEY` as the CLI accepts it. A key file
that group or others can read is refused. Key text never appears in
logs, errors, `repr`, adapter settings or span attributes.

The documented default is an ECDSA P-384 key (`ecdsa-sha2-nistp384`).
Ed25519 and P-256 keys are accepted only while the server still takes
them, and are never the documented default
([pqc.md](pqc.md), spike ar-n6jqswk2).

After the TLS handshake and the group check ([§4](#4-tls-and-x25519mlkem768)),
and before any request:

1. The client sends `{"t":"key.offer","url":URL,"keys":[KEY,…]}`. `URL`
   is the server's URL as the client has it, normalized
   (`keyproof.NormalizeURL`): `https`, host in lower case, no default
   port, no trailing slash.
2. The server answers
   `{"t":"key.challenge","key":I,"nonce":NONCE,"bind":B}`. `B` is
   `tls-exporter` where ariesd terminates TLS, or `none` behind a proxy
   that terminates TLS itself. A challenge that names no binding is a
   server older than protocol 9; the SDK signs nothing for it.
3. The client signs the v2 transcript and sends
   `{"t":"key.proof","v":2,"sig":SIG}`. The signature is in SSH wire
   form. For P-384 the algorithm is `ecdsa-sha2-nistp384`.

The v2 transcript is the domain `aries-keyproof-v2`, then the URL, the
nonce, the public key blob and the exporter, each as an SSH string (a
32-bit big-endian length and the bytes). The exporter is RFC 9266's
tls-exporter: label `EXPORTER-Channel-Binding`, no context, 32 bytes.
When `bind` is `none`, the exporter is empty. `key-proof.json` holds a
fixed P-384 public key, a fixed nonce, a fixed exporter, the offer, both
challenges, and the v2 transcript bytes for each binding. ECDSA
signatures are randomized, so the fixture holds the bytes the key
signs, not a signature.

Python's standard library `ssl` cannot produce that tls-exporter on
any version from 3.11 to 3.15 (`CHANNEL_BINDING_TYPES` is only
`tls-unique`). The Python SDK therefore uses pyOpenSSL for the TLS
layer of the WebSocket: `export_keying_material` matches Go byte for
byte, and `get_group_name()` reads the negotiated group. Node's
`exportKeyingMaterial` works on every version the spike tested.

### 3.2 Workload sign-in and DPoP

A CI job or a cloud workload signs in as a service principal with its
platform's token and no stored secret. Kinds the SDK covers:
`github-actions`, `google`, `azure`. `gitlab` and `oidc` only where the
job's token is single-use (`ARIES_WORKLOAD_TOKEN`).

The client reads `/.well-known/aries` for the workload provider, makes
a DPoP key in process, asks the platform for a token for the server's
audience (bound to the key's thumbprint where the platform lets the
job choose its audience), and exchanges it at `POST /oauth/token`
(RFC 8693) with a DPoP proof. The grant is scope `ci`, DPoP-bound, with
no refresh token.

On later connections the token goes on the WebSocket upgrade as
`Authorization: DPoP TOKEN` with a `DPoP` proof for `GET` of
`/v1/connect`. The proof is a compact JWS, `typ` `dpop+jwt`, carrying
the public JWK. Claims: `jti`, `htm`, `htu` (the URL without query),
`iat`, and `ath` (base64url of SHA-256 of the access token) when a
token is presented. At the token endpoint there is no access token yet
and no `ath`.

**The SDK always signs DPoP with ES384 and a P-384 key.** There is no
ES256 fallback. The `aries` CLI still makes a P-256 key for a server
that lists ES256 alone; that behavior is unchanged and is not the
SDK's.

Before any DPoP proof, key offer, token, or other credential, the SDK
reads the algorithms the server lists: `dpop_algs` on
`GET /.well-known/aries`, and `dpop_signing_alg_values_supported` on
the authorization-server metadata when that document is used. If
ES384 is not listed — the field is absent, empty, or names only other
algorithms — the SDK refuses and sends nothing. The refusal is a
typed error:

```json
{"c":"auth","m":"the server does not list ES384 for DPoP","fix":"upgrade the server to a release that lists ES384 in /.well-known/aries dpop_algs"}
```

The fixtures record ES384 proof *inputs* (header, claims, JWK,
thumbprint, `ath`) generated from `main`, and that refusal. ECDSA
signatures are randomized, so the DPoP fixture holds inputs, not a
signed proof.

`dpop.json` has those inputs, the refusal, and the token-exchange form.

## 4. TLS and X25519MLKEM768

Every connection the SDK opens to ariesd — discovery, the token
exchange, and `/v1/connect` — uses TLS 1.3.

**Default, before 31 March 2027.** The SDK offers `X25519MLKEM768`
and `X25519`. A successful handshake does not prove the hybrid was
used: every runtime the spike tested fell back to X25519 against a
classical-only server. After the handshake, and **before** the key
offer, the sign-in headers, or any request, the SDK reads the
negotiated group. If the group is `X25519MLKEM768`, it proceeds. If
the group is any other named group, or cannot be confirmed, it warns
and proceeds.

**Strict mode, from 31 March 2027, or when a caller opts in earlier.**
The SDK offers **only** `X25519MLKEM768`. A successful handshake is
then hybrid by construction: a classical-only server cannot complete
it. Node's `{}` from `getEphemeralKeyInfo()` does not matter in this
mode, because the only group that could have been negotiated is
`X25519MLKEM768`. If the handshake fails, the connection is refused
before credentials or requests are sent.

`OPENSSL_CONF` is not a sound enforcement mechanism: Node ignores it,
it is process-wide, and an invalid group name is silently ignored.

How each runtime confirms the group in default mode (spike
ar-n6jqswk2):

- **Python.** pyOpenSSL `get_group_name()`. Standard library
  `SSLSocket.group()` is 3.15+. A name other than `X25519MLKEM768`,
  or a missing name, is unconfirmed.
- **Node 24.19+.** `getEphemeralKeyInfo()` returns
  `{type:"TLSGroup", name:"X25519MLKEM768"}` when the hybrid was
  negotiated. Any other name is not the hybrid.
- **Node 22.20+ or 24.5+.** The hybrid can be negotiated, but
  `getEphemeralKeyInfo()` returns `{}` for any KEM group. In default
  mode `{}` is unconfirmed: warn and proceed. In strict mode the
  offered group is only `X25519MLKEM768`, so `{}` needs no further
  check.
- **Node 22.0–22.19 and 24.0–24.4.** The hybrid is not negotiated.

`tls-policy.json` holds these modes, the offered groups, and the
per-runtime check.

## 5. Operations the SDK exposes

Typed methods, one per op. Domain types mirror `internal/proto` names.
`ops.json` has one request and result for each wire op below.

| SDK method | Wire op | Notes |
|---|---|---|
| `prime` | *(none)* | Composed on the client, as `aries mcp` does: `list` of the caller's `in_progress` issues, `ready`, `inbox`, `subscribe`, `recall` with `prime`, `dates`, `workflow`. Optional reads an older server lacks are left out. |
| `ready` | `ready` | |
| `show` | `show` | |
| `list` | `list` | |
| `start` | `start` | Claims. The SDK never sends `force` or `take`. |
| `renew` | `renew` | Heartbeat while a run is active. |
| `comment` | `comment` | |
| `handoff` | `handoff` | Used to hand an issue back when a run fails. |
| `finish` | `finish` | Closes on success, subject to the workflow. |
| `accept` | `accept` | |
| `remember` / `recall` | `remember` / `recall` | |
| `inbox` | `inbox` | |
| `send` | `send` | Protocol 14. |
| `gates` | `gates` | Read only. Passing, waiving or reporting a gate is not an SDK call. |
| `usage` | `usage` | [§7](#7-usage-records-and-trace-context). |

No admin op is exposed. An agent refused for want of access is told to
ask a person.

## 6. Idempotency and fail-fast

Every write that takes `idem` gets one key per logical call: prefix
`sdk-` plus 32 lowercase hex digits (`internal/proto.NewIdem`). The
server accepts 1–64 letters, digits and `._:-`, starting with a letter
or digit. A retry of that call reuses the same key. Usage records also
deduplicate by session and `request_id`.

**v1 fails fast.** When the server is not reached, the call returns an
error and nothing is queued. A caller may retry a write with the same
idempotency key. The SDK does not queue writes. Offline buffering is
deferred to ar-ucbfkdm4.

`idempotency.json` holds the format, the pattern, an example key, and
the ops the SDK exposes that take `idem`.

## 7. Usage records and trace context

Cost reaches Sextant only through the `usage` op. The SDK does not
compute dollars. A record names `harness`, `request_id`, `model`, `at`,
`granularity` (`request`, `turn` or `session`), optional `span_start`,
and token counts. The principal, session and machine come from the
connection.

The SDK checks a record before it sends the batch, because one record
out of shape refuses the whole batch:

- `harness`: 1–32 lowercase letters, digits or hyphens
- `request_id`: `UsageRequestID`
- `model`: `UsageModel`
- `at`: after 2020, and not more than the server's client-ahead bound
  past the server's clock
- a `request` has no `span_start`; a `turn` or `session` span is at
  most 7 days
- each count is from 0 to `MaxUsageCount`, or left out when unknown
- `cache_write_1h` needs `cache_write` and cannot exceed it

`usage.json` holds those patterns, valid records for each SDK harness
name, and refused cases.

Each request may carry the current span's W3C `traceparent` in `tp`.
The server accepts only version `00`, lowercase hex, neither id all
zeros; anything else is ignored, never refused. `ops.json` shows one
request with `tp` set.

## 8. Errors

A result error is `{"c":CODE,"m":MESSAGE,"fix":FIX}`. The SDK surfaces
the code and the fix. Codes: `not_found`, `conflict`, `exists`,
`cycle`, `invalid`, `acceptance`, `forbidden`, `unavailable`,
`version`, `auth`, `busy`, `stale`. `errors.json` lists them.

A version refusal arrives as a welcome with `err`, not as a `res`.

## 9. Harness names

Hello `h` and usage `harness` are one of `langchain`, `langgraph`,
`crewai`, `autogen`, `adk`, or `sdk` for an in-house harness.
`harnesses.json` lists them. ariesd exports these names once
ar-ycqn6kic lands; until then an exported event reports `other`. This
change does not edit `internal/server/export.go`.

## 10. Adapter run lifecycle

Core knows nothing of frameworks. All adapters share one run
lifecycle.

**By default**, each outermost run claims the issue the caller names,
or the next ready issue, before the agent works; primes the agent with
context (text from others marked untrusted); renews the claim while
active; provides memory and comment tools; and closes the issue when
the run succeeds. Nested steps reuse the run's claim. If the run fails
or is cancelled, the adapter hands the issue back with a note
(`handoff` with release) and does not close it. If claiming fails, the
agent does not start. Adapters never take another session's claim and
never pass or waive a human gate. If the server refuses to close, the
issue stays open and the refusal is reported.

An **opt-in observe-only mode** records only spans and usage and makes
no coordination writes. In either mode, telemetry errors never fail
the run.

Adapters do not change tool outputs. They change a model request only
to add the prime context in default mode.

## 11. Packages, runtimes and candidate dependencies

Both packages live in this repository under `sdk/`:

| Path | Package | Runtime |
|---|---|---|
| `sdk/python` | `aries-sdk` | Python 3.11+ |
| `sdk/typescript` | `@ariesworx/aries` | Node 22+ (see [§4](#4-tls-and-x25519mlkem768) for hybrid TLS; strict mode needs a Node that negotiates `X25519MLKEM768`) |
| `sdk/conformance` | fixtures and the Go test that writes them | |

Python first, then TypeScript. Google ADK is Python only in this epic.

Dependencies, when the packages are added, go in a separate
`sdk/deps.allow`. Candidate entries from the spike, **not added here**:

| Name | Why |
|---|---|
| `cryptography` | P-384 keys and signatures; loads OpenSSH keys |
| `pyOpenSSL` | TLS layer: tls-exporter and the negotiated group; bundles a current OpenSSL |
| `cffi` | pyOpenSSL's dependency |
| `bcrypt` | encrypted OpenSSH keys only |
| `ws` | Node WebSocket with TLS options and socket access |

Node cannot read OpenSSH-format keys (`createPrivateKey`); the
TypeScript SDK needs its own parser, or PKCS#8 keys. `websockets` is
needed only if the Python SDK uses it instead of its own framing over
pyOpenSSL.

This change adds no Go module and does not edit `deps.allow`.

## 12. Conformance fixtures

`go test ./sdk/conformance/` compares each golden file with what the
Go types encode. Drift fails the test. To rewrite the files after a
protocol change:

```sh
go test ./sdk/conformance/ -update
```

| File | Holds |
|---|---|
| `hello-welcome.json` | hello at protocols 14 and 15, SDK harness names, welcomes, version refusals |
| `key-proof.json` | P-384 offer, challenges, v2 transcript bytes |
| `dpop.json` | ES384 DPoP proof inputs from `main`, and the refusal when ES384 is not listed |
| `tls-policy.json` | default and strict TLS group policy, and the per-runtime check |
| `ops.json` | one request and result per op the SDK exposes |
| `errors.json` | error codes and the `{c,m,fix}` shape |
| `idempotency.json` | `sdk-` key format |
| `usage.json` | usage record validation |
| `harnesses.json` | SDK harness names |

Keys in the fixtures are generated inside the test from fixed scalars.
They are not secrets and not production keys. Each language's SDK runs
the same files unchanged.

## 13. What waits on other work

- **Export of the SDK harness names** waits on ar-ycqn6kic. The SDK
  still sends the names in hello and usage records.
- **Python and TypeScript packages, `sdk/deps.allow`, packaging and
  CI** are later issues (ar-33lh37fw, ar-pab7u4wv, ar-dmigldqy).
- **Offline buffering** is ar-ucbfkdm4, not a v1 dependency.
