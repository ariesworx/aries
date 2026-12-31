# Running aries-relay

`aries-relay` carries Aries's events to a bus. It is a binary of its
own that runs beside `ariesd` (or anywhere that can reach it), with
two routes in, each with one job:

- **The log reader, durable.** For each project it is given, it reads
  the project's event log by `seq` through the op `events`, as a
  member, and hands each page to its adapter. It moves its cursor only
  once the adapter took a page, so a restart, a lost connection or a
  bus that was down resumes from the last event delivered. Delivery is
  at least once; each event's id, `PROJECT:EPOCH:SEQ`, names it for
  good.
- **The receiver, best effort.** It takes what `ariesd`'s sink POSTs
  ([docs/server.md](server.md#event-export)), batched or
  structured CloudEvents, and hands them to its adapter, answering 2xx
  only once the adapter took them, so the sink's own counters describe
  the whole path. This is how request and usage events, which no log
  holds, reach a bus.

It changes nothing in Aries, never touches the database, and reads
with its principal's rights. `aries` and `ariesd` link none of it.
[docs/design/event-export.md](design/event-export.md) §4 is the
design.

**What is built (slices E4 and E5).** The binary, its config, the log
reader with its cursors, the receiver, and two adapters: `stdout`,
which writes each event as a line of JSON, for tests and for a pipe
into another program; and `nats`, core NATS or JetStream
([below](#the-nats-adapter)). `aries-relay` needs a server of the
release that has the op `events` or later; an older one refuses it at
the handshake.

## Install it

A release has `aries-relay` for Linux on amd64 and arm64, as
`aries-relay_VERSION_linux_ARCH.tar.gz` beside `ariesd`'s archives,
covered by the release's signed `checksums.txt` (README, Install, says
how to check a download). Or build it from a checkout, on the Go its
`go.mod` names:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o aries-relay ./cmd/aries-relay
./aries-relay -version
```

## Give it a principal

The relay reads as a member of each project, with no admin right:
`events` and `watch` are a member's ops, open to the sessions `cli`
and `ci`. Give it a principal of its own, as
[Sextant's guide](sextant.md#give-it-a-principal) does for Sextant:
by key, with `aries admin principal add aries-relay --kind service
--owner alice --pubkey FILE` and `aries admin member add aries-relay
--project acme` for each project; or as a service principal that signs
in with its platform's token (`workload:`), which is a sign-in of
scope `ci`.

What it reads is what a member may: `events` returns an event it may
not see whole as a stub, its `seq` and `op` alone, so the log stays
gapless. People are as the server's `telemetry: principals:` sets
them, `p_` stand-ins by default; the relay never holds the key that
makes them.

## Configure it

`/etc/aries-relay/relay.yaml`, or the file `-config` names. It is read
strictly: an unknown key is refused. A file others may write is
refused, since it names the key the relay offers and the server it
trusts.

```yaml
server:                      # as .aries.yaml's server: (docs/aries.md)
  url: https://aries.example.com
key: /etc/aries-relay/id_ecdsa     # the only key it offers (ssh-keygen -t ecdsa -b 384)
# workload:                  # or as a service principal
#   kind: google             # azure, github-actions or google
#   provider: gcp            # the server's workload provider, if it has several
data_dir: /var/lib/aries-relay     # its cursors, and a workload's sign-in
projects:
  - 6f1c2b3a-4d5e-4f60-8a7b-9c0d1e2f3a4b
poll_interval: 30s           # read every log this often, whatever rings
source: aries/aries-relay    # the CloudEvents source of the log's events
adapter: stdout
listen: 127.0.0.1:9467       # /metrics, /healthz and /readyz; or off
receiver:
  listen: 127.0.0.1:9468     # or off (the default)
  header: Authorization      # as ariesd's events.header
  header_file: /etc/aries-relay/receiver-header   # 0600, the value
limits:
  page: 1000
```

| Key | Meaning | Default |
|---|---|---|
| `server` | The server, as `.aries.yaml`'s `server:` | required |
| `key` | The key file it signs in with; the only key it offers, never ssh-agent's or `~/.ssh`'s | one of `key` and `workload` |
| `workload` | `kind` and `provider`: a service principal's sign-in with its platform's token, over HTTPS | |
| `data_dir` | An absolute path to a directory of the relay's user's own, 0700: its cursors, and a workload's sign-in | required |
| `projects` | The ids of the projects whose logs it reads | required |
| `poll_interval` | How often each log is read whatever rings | `30s` (5s to 10m) |
| `source` | The CloudEvents `source` of the log's events | `aries/aries-relay` |
| `adapter` | Where the events go: `stdout` or `nats` | `stdout` |
| `nats` | The NATS adapter's settings ([below](#the-nats-adapter)); set with `adapter: nats` alone | |
| `listen` | A loopback address for `/metrics`, `/healthz` and `/readyz`, or `off` | `127.0.0.1:9467` |
| `receiver.listen` | `IP:PORT` for the sink's POSTs: a loopback IP, or any with TLS; or `off` | `off` |
| `receiver.tls_cert`, `receiver.tls_key` | PEM files by absolute path; required off loopback | none |
| `receiver.key_exchange` | `hybrid`, the default with `tls_cert`, which takes the ML-KEM hybrids and TLS 1.3 alone, refusing a sink without them; or `any`, the opt-out, warned at start, which a release by 31 March 2027 removes ([Key exchange](server.md#key-exchange)). Set only with `tls_cert`. relay.yaml has no `crypto:`, so `cnsa2` is not read for it or for the projects' `server:` | `hybrid` |
| `receiver.header` | The header that carries the sink's credential | `Authorization` |
| `receiver.header_file` | The credential's value: an absolute path, mode 0600, one line; required when the receiver listens | none |
| `receiver.buffer` | Events in flight across POSTs, and so POSTs in flight: as many as hold a whole batch each, `buffer` ÷ `batch_events` rounded up, a cap taken before a body is read; at least `batch_events` | 4096 (1 to 65,536) |
| `receiver.batch_events` | Events in one POST | 100 (1 to 1,000) |
| `receiver.batch_bytes` | Bytes in one POST | 1,000,000 (4,096 to 1,000,000) |
| `receiver.rate` | Events a second taken; a batch within `batch_events` is always taken in time | 1,000 (1 to 100,000) |
| `limits.projects` | Projects listed, and the `project` label | 50 (1 to 500) |
| `limits.page` | Events asked for in one read | 1,000 (1 to 1,000) |
| `limits.pages_per_second` | Reads of every project together | 10 (1 to 100) |
| `limits.request_timeout` | A connection's start, and each request | `30s` (1s to 2m) |
| `limits.publish_timeout` | The adapter's taking a page or a POST | `10s` (1s to 1m) |

The receiver's caps mirror the sink's `events:` settings. Give the
sink the same credential: `events.url: http://127.0.0.1:9468/v1/events`,
`events.header: Authorization` and `events.header_file` naming a file
with the same line.

`aries-relay -check` reads the config, says what it found, and exits.

## How it reads a log

For each project, the relay:

1. reads its cursor, the log's epoch and the last `seq` delivered, from
   `DATA_DIR/cursors/PROJECT.json` (0600; written to a temporary file,
   synced and renamed, so a crash leaves the old cursor or the new);
2. reads the events after it, a page at a time, and hands each page to
   the adapter, moving the cursor once the adapter took it;
3. at the head, waits: an issue's event rings it at once (it sends
   `watch` with events), and every `poll_interval` it reads whatever
   rang, so an event of a memory, a lock or a message waits at most
   that long;
4. on a restart, a lost connection or an adapter that failed, goes
   back to step 1, from its cursor.

Each event is a CloudEvent of the sink's `log.event` shape:

```json
{"specversion":"1.0","id":"PROJECT:EPOCH:SEQ","source":"aries/aries-relay","type":"aries.v1.log.event",
 "subject":"PROJECT","time":"2026-12-30T12:00:00Z","datacontenttype":"application/json",
 "data":{"seq":12,"epoch":"EPOCH","op":"issue.create","target_kind":"issue","issue":"ar-abc","principal":"p_1a2b"}}
```

A stub, an event the relay's principal may not see whole, has no
`time`, and its `data` holds `seq`, `epoch` and `op`, with
`target_kind` empty.

### When the log goes back

A log's epoch is renewed by `ariesd control new-epoch`, which the
restore steps run ([docs/server.md](server.md#restore)).

- **A new epoch**: the relay logs `relay.epoch_new`, counts
  `relay.epoch.changes`, and delivers the new log from its first `seq`,
  under new ids. What a consumer does with the restored history is its
  own choice.
- **The same epoch with the head behind the cursor** (a restore that
  skipped `new-epoch`): the relay refuses to move that project, logs
  `relay.cursor_ahead` with the fix, sets `relay.cursor.ahead` to 1,
  and waits; it never skips or replays. Run `ariesd control new-epoch`
  on the server if the project was restored; otherwise remove the
  project's cursor file to deliver its log from the first `seq`.
  Every other project goes on.

## The receiver

`POST /v1/events`, with the content type the sink sends
(`application/cloudevents-batch+json` or `application/cloudevents+json`)
and the credential header. Each event's envelope is checked
(`specversion` 1.0, a type `aries.v1.request.completed`,
`aries.v1.usage.recorded` or `aries.v1.log.event`, an id, a source, and
a subject that is a project's id, or `control` for an admin op's
request); the event itself goes to the adapter unchanged, on one line.
Its keys are read exactly: a key given twice, or one that is not
lowercase letters, digits and underscores, as CloudEvents names its
attributes, is refused, so that no event reads one way here and
another downstream. `data` must be an object, as the sink's is.

| Answer | When |
|---|---|
| 204 | The adapter took every event |
| 401 | No credential, or another; the body is not read |
| 405, 415 | Not a POST, or another content type |
| 400 | Not JSON, or an event that fails the check |
| 413 | More than `batch_bytes` or `batch_events` |
| 429 | Past `rate`, with `Retry-After` the seconds until the batch's events fit |
| 503 | Every POST slot is taken (the body is not read), `buffer` is full, the adapter failed, or the relay is stopping; with `Retry-After: 1` |

The sink retries a 429 and a 503 and drops the rest, counting each.
At the stop, the POSTs in flight have five seconds to finish; then
what is left is cancelled and answered 503, and the relay stops only
once every one has returned.

## The NATS adapter

With `adapter: nats`, each event is published to
`PREFIX.v1.PROJECT.KIND`: PREFIX `aries` by default, PROJECT the
project's UUID (`control` for an admin op's request), KIND the type's
last part. Since each kind holds a dot, a subject has five tokens:

| Subject | Events |
|---|---|
| `aries.v1.PROJECT.log.event` | The project's log, by the log reader |
| `aries.v1.PROJECT.request.completed` | Requests, by the receiver |
| `aries.v1.PROJECT.usage.recorded` | Usage, by the receiver |

A stream on `aries.v1.>` captures everything; a consumer of the log
alone filters on `aries.v1.*.log.event`. Each message is the CloudEvent
unchanged, with two headers: `Nats-Msg-Id`, the event's id
(`PROJECT:EPOCH:SEQ` for a log's event), and `Content-Type:
application/cloudevents+json`.

- **Core NATS** (`jetstream: false`, the default): the relay publishes
  a page in order, then flushes; the page is taken once the server
  answers the flush, with no reconnect and no refused publish (a
  permissions violation) since the page's first publish. Taken means
  read by the server, not delivered: nothing is kept for a consumer
  that is away, unless a JetStream stream on the subjects captures it.
- **JetStream** (`jetstream: true`): the relay publishes a page and
  takes it only once every message has its `PubAck`, so the cursor moves
  on JetStream's word alone. With no stream on the subjects, no message
  is acknowledged and the relay goes no further: make the stream first.

The connection starts while NATS is down and keeps trying for good, and
it holds nothing while it reconnects: each page fails at once, or
within `limits.publish_timeout`, counted in `relay.publish.errors` and
logged as `relay.publish.failed`, and the cursor stays where it was.
Once NATS is back the reader delivers from its cursor. A page in flight
when the relay or NATS stopped is published again: JetStream drops what
it already holds by `Nats-Msg-Id` within the stream's duplicate window,
and a consumer drops the rest by `data.seq`. After a failed page,
JetStream may store an event of it after a later one; order by
`data.seq` where the order matters.

| Key | Meaning | Default |
|---|---|---|
| `nats.url` | One NATS server: `tls://HOST:PORT`, `nats://HOST:PORT` or `HOST:PORT`; a cluster tells the relay of the others. A URL with a user or password is refused | required |
| `nats.subject_prefix` | The subjects' first token: letters, digits, `_` and `-`, at most 64 bytes | `aries` |
| `nats.jetstream` | Publish with JetStream and wait for every `PubAck` | `false` |
| `nats.username_file`, `nats.password_file` | A user and its password, each a line in a file; set together; over TLS only | none |
| `nats.creds_file` | A user's credentials file (its JWT and seed), as `nsc` writes it | none |
| `nats.nkey_file` | A user's NKey seed | none |
| `nats.token_file` | A token, one line; over TLS only | none |
| `nats.tls_ca_file` | A CA bundle for the server's certificate, in place of the system's roots | the system's |
| `nats.tls_cert_file`, `nats.tls_key_file` | The relay's client certificate and key; set together | none |

At most one of the four ways to sign in is set. A password or a token
is sent to the server as it is, so either is refused unless the
connection is TLS: `nats.url` is `tls://`, or `nats.tls_ca_file` is
set. A credentials file or an NKey signs the server's nonce and sends
no secret, so either may go over `nats://`. Every file is named by
its absolute path; those holding a secret (the user, password, token,
credentials, seed and client key) must be the relay's user's alone,
mode 0600, and the user, password and token are read once, at start.
A credential never goes in the URL or on the command line.

The NATS user the relay signs in as needs to publish on
`aries.v1.>` (or `PREFIX.v1.>`) and, with JetStream, to subscribe on
`_INBOX.>`, where the acknowledgments come back.

### A relay.yaml for NATS

```yaml
server:
  url: https://aries.example.com
key: /etc/aries-relay/id_ecdsa
data_dir: /var/lib/aries-relay
projects:
  - 6f1c2b3a-4d5e-4f60-8a7b-9c0d1e2f3a4b
adapter: nats
nats:
  url: tls://nats.example.com:4222
  jetstream: true
  creds_file: /etc/aries-relay/nats.creds      # 0600
  tls_ca_file: /etc/aries-relay/nats-ca.pem    # if the server's CA is private
  # tls_cert_file: /etc/aries-relay/nats.crt   # a client certificate, if the server asks
  # tls_key_file: /etc/aries-relay/nats.key    # 0600
receiver:
  listen: 127.0.0.1:9468
  header: Authorization
  header_file: /etc/aries-relay/receiver-header   # 0600
limits:
  publish_timeout: 10s
```

### The JetStream stream

One stream on `aries.v1.>`. Its duplicate window bounds how late a page
published again is still dropped by id: an hour covers a relay that was
down for that long. Keep what consumers need, here 30 days:

```sh
nats stream add ARIES --subjects 'aries.v1.>' --storage file --retention limits \
  --discard old --max-age 30d --dupe-window 1h --replicas 3 --defaults
```

or, as a file for `nats stream add ARIES --config aries-stream.json`
(durations in nanoseconds):

```json
{
  "name": "ARIES",
  "subjects": ["aries.v1.>"],
  "retention": "limits",
  "storage": "file",
  "discard": "old",
  "max_age": 2592000000000000,
  "duplicate_window": 3600000000000,
  "num_replicas": 3
}
```

`--replicas 3` needs a JetStream cluster of three servers or more; give
1 on a single server. A consumer of the log alone:

```sh
nats consumer add ARIES bearings --filter 'aries.v1.*.log.event' --ack explicit --deliver all --defaults
```

## Watching it

`listen:` serves `/metrics` in Prometheus's format, `/healthz`, and
`/readyz`, which is ready once every project's log was read to its
head once (or refused for a head behind its cursor); the
`OTEL_*` variables push the same over OTLP, under the service name
`aries-relay`. Its log is text on standard error, each line with an
`event`.

| Instrument | Kind | Attributes |
|---|---|---|
| `relay.events.read` | counter | `project` |
| `relay.events.published` | counter | `route` (`log`, `receiver`) |
| `relay.events.dropped` | counter | `reason` (`refused`, `invalid`, `rate`, `full`, `error`); a POST refused unread counts one |
| `relay.log.lag` | gauge | `project`: the head less the cursor, in `seq` |
| `relay.cursor.ahead` | gauge | `project`: 1 while it refuses to move |
| `relay.epoch.changes` | counter | `project` |
| `relay.read.errors` | counter | `project`, `op` (`connect`, `events`, `watch`), `code` |
| `relay.publish.errors` | counter | `route` |

| Log event | When |
|---|---|
| `relay.start`, `relay.stop` | It starts and stops |
| `relay.read.failed`, `relay.read.recovered` | A project's log cannot be read, at most once in ten minutes while it goes on, and is read again |
| `relay.publish.failed` | The adapter failed a page |
| `relay.cursor_ahead`, `relay.cursor_moves` | It refuses to move a project, and moves again |
| `relay.epoch_new` | A project's log has a new epoch |
| `relay.receiver.refused` | The receiver refused a POST, at most once a minute, never with its body |
| `relay.receiver.key_exchange_any` | At start: the receiver has TLS and its `key_exchange` is `any` |
| `relay.key_exchange.classical` | A project's server negotiated no post-quantum key exchange, under `server.key_exchange: any` in the project's `server:`, or over SSH, once a process for each project, with `project`, `transport` and `key_exchange`; over TLS, `hybrid`, the default, refuses it instead ([Key exchange](server.md#key-exchange)) |

[alerts-relay.yaml](../deploy/observability/alerts-relay.yaml) has
rules for the head behind the cursor, a new epoch, lag, a log that
cannot be read or published, and the receiver dropping, for a scrape
job named `aries-relay`; add it to a
Prometheus's `rule_files`.

## What it does not do

- It has one bus adapter, NATS. There is no installer line, systemd
  unit or AppArmor profile for it yet.
- It does not deduplicate: a restart redelivers the page that was in
  flight. A bus that drops by message id (JetStream's, within its
  duplicate window) or a consumer that drops by `seq` sees each event
  once.
- The receiver keeps nothing: an event it could not hand on is the
  sink's to retry or drop.
