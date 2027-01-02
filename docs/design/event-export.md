# Event export without a bus in ariesd

**Design, 28 December 2026, proposed (ar-ikhhnhaf).** How Aries hands
its activity to the systems around it (a pub/sub bus, a cloud event
router, Bearings) without mandating one bus and without linking a bus
client into `ariesd` or `aries`. The direction is the maintainer's, of
28 December 2026: `ariesd` ships one sink with no new dependency,
CloudEvents 1.0 over HTTPS, and the bus adapters, NATS first, live in a
separate binary as Sextant does (decision 98). This document designs
within that direction and does not argue it again. §9 has the decision
proposed for the maintainer to record. Nothing in it is built beyond
the port, `internal/eventbus`, on `main`. (2 January 2027: v0.13.0
releases E1 to E5, below.)

**Status, 31 December 2026.** E1 to E5 are built on `main`, for the
release after v0.12.0, which has not shipped (2 January 2027: they
shipped in v0.13.0): the sink (§3.8, As built:
E1), the events `ariesd` publishes through it (§3.9, As built: E2), the
op `events` with the log's epoch, protocol 15 (§4.1, As built: E3),
`aries-relay` with its log reader, receiver and stdout adapter (§4.5,
As built: E4), and its NATS adapter, core or JetStream (§4.6, As built:
E5). The decision of §9 is not yet recorded.

It replaces the plan of the epic ar-ps5j3rn5, which put a NATS
publisher in `ariesd` and in `aries`. PR 614 (ar-bjikocpd) built that
publisher and is on hold; §8 says what it becomes.

## 1. What is there today

- **The port.** `internal/eventbus` (on `main`) holds `Publisher`
  (`Publish` never returns an error and never blocks; `Close` drains),
  `NopPublisher`, `Of`, the v1 `Event` with its four payloads
  (`tool.started`, `tool.completed`, `usage.recorded`,
  `guard.decided`), `ArgSummary`, and `Subject`, which names a NATS
  subject. Standard library only. Nothing calls it.
- **PR 614** adds `internal/eventbus/natspub` over
  `github.com/nats-io/nats.go`: a bounded channel, one worker, drop the
  newest on a full buffer, a publish timeout, `Close` draining up to a
  deadline, and four instruments (`aries.eventbus.published`,
  `.dropped`, `.errors`, `.queue_depth`); and `nats:` settings in
  `ariesd.yaml` with `ARIESD_NATS_*` overrides, secrets as 0600 files
  named by absolute path, a URL with userinfo refused, and refusals
  that each carry a fix.
- **The event log.** Every mutation of a project appends an event in
  the same transaction (rule 7): issues, comments, dependencies,
  labels, claims, acceptance, gates, locks, memories, messages
  (`message.send`), briefs, conflicts, hours, prices, plans, the
  workflow, coordinators, organization memory's grants (`memory.grant`
  on an audience target), admin overrides, clock steps and
  `usage.add` (which records a batch's counts, `added`, `duplicates`,
  `from` and `to`, not its tokens). `seq` is gapless, so a reader can tell it missed nothing
  (`store.Store.Events(after, limit)`).
- **The push.** `watch` with `events: true` pushes, to that connection,
  every event committed on an *issue*, without its states
  (`proto.EvEvent`); `aries tui` uses it. It starts at "now", has no
  position to resume from, carries no event whose target is not an
  issue (a memory, a lock, a message, usage, hours, a price, a plan,
  the workflow, a coordinator, an audience, a clock step), and when the
  client reads too slowly it sends
  `resync` and stops. No op reads a project's log by `seq`: `history`
  reads one issue's, and the control store's audit stream reads its own
  log inside the daemon.
- **Telemetry** (aries.md §16): spans carry ids, codes and small
  numbers, never text (rule 2); a person on a span is the `p_` stand-in
  by default (`telemetry.principals`); names are kept from v0.5.0 on
  (`TestNamesKept`).

So the server has what a durable feed needs, a gapless log, but no op
that serves it, and the request and usage events ar-jmh4il54 wants are
not in any log.

## 2. The shape

```
                      ariesd                                 aries-relay
 requests ─┐   ┌──────────────────────────┐            ┌──────────────────────┐
 usage    ─┼──▶│ eventbus.Publisher       │  HTTPS     │ receiver (best effort)│──┐
 log      ─┘   │  └ CloudEvents sink ─────┼──POST────▶ │                      │  │  NATS /
               │                          │            │ log reader (durable) │──┼─▶ JetStream
               │ event log ── op events ◀─┼────────────│  cursor per project  │  │  (more on
               └──────────────────────────┘  aries     └──────────────────────┘──┘   request)
                         │ POST                protocol
                         ▼
          Event Grid, an HTTP gateway, any webhook
```

Two routes, each with one job:

1. **The sink, in `ariesd`: best effort, like telemetry.** It POSTs
   CloudEvents to one URL. It loses events when the target is down
   longer than its buffer lasts, and says so in its counters. It is the
   only route for what no log holds: requests and usage totals (§4.2).
2. **The relay's log reader: durable.** It reads each project's event
   log by `seq` as a principal and resumes after a restart from the
   last `seq` it delivered, so nothing in the log is lost while the
   relay or the bus is down (§4.1).

A consumer that must not miss a mutation reads it from the relay's log
reader. A consumer that wants live request metrics takes the sink's
events, directly or through the relay's receiver.

## 3. The sink in ariesd

### 3.1 What it sends

CloudEvents 1.0 in JSON, in either mode the operator chooses:

- **batched** (the default): one POST holds a JSON array of events,
  `Content-Type: application/cloudevents-batch+json; charset=utf-8`;
- **structured**: one event a POST,
  `Content-Type: application/cloudevents+json; charset=utf-8`, for a
  target that takes no batch.

Binary mode (attributes in headers) is not offered: it needs one POST
an event and gains nothing here.

Each event's attributes (proposed names, §9 question 3):

| Attribute | Value |
|---|---|
| `specversion` | `1.0` |
| `id` | The event's id: a random 128-bit id for a request or usage event; `PROJECT:EPOCH:SEQ` for a log event (§4.1, The log's epoch), so a target that deduplicates by id sees a log event once, and a log restored from an older dump never reuses an id |
| `source` | `events.source`, set by the operator (`aries/ariesd/NAME`, NAME of their choosing, never a host name by default); without it, `aries/ariesd`. No server id exists to put here: the control store has no such column, and a server of one project has no control store |
| `type` | `aries.v1.KIND`: `aries.v1.request.completed`, `aries.v1.usage.recorded`, `aries.v1.log.event` |
| `subject` | The project's UUID, or `control` for an admin op |
| `time` | When it happened, RFC 3339 in UTC, from the store's clock for a log event (rule 19) |
| `datacontenttype` | `application/json` |
| `traceparent` | The request's trace context, when it had one (the CloudEvents distributed tracing extension) |
| `data` | The payload, §3.4 |

`type` carries no reverse-DNS prefix: CloudEvents recommends one and
does not require it, and a prefix would name an organization (rule 1).

### 3.2 Delivery

The pattern PR 614 built, kept: `Publish` puts the event on a bounded
queue and returns; a full queue drops the newest event and counts it.
One worker takes from the queue, fills a batch up to `batch_events` or
`batch_bytes`, or what came within `flush_interval`, and POSTs it with
`timeout`. Then:

- **2xx**: sent.
- **429 or 5xx, or no answer**: retried up to `retries` times with
  exponential backoff and full jitter, all within one `timeout` for
  the batch, the first attempt and every retry included. A
  `Retry-After` is honored up to the budget left, and past it the
  batch is dropped. A dropped batch is counted as `error`. Retries
  never block `Publish`: while the worker retries, the queue fills and
  drops.
- **Any other 4xx**: dropped at once and counted as `refused`, with one
  log line a minute naming the status, never the body (a target's
  words are text from outside, `safetext.Outside`).
- **The response body** is read through a limit (4 KiB) and thrown
  away, so a target cannot make the worker hold an unbounded answer.
- **A redirect** is not followed (as `internal/release` does with a
  static tree): it is `refused`.
- **Close** stops taking events and sends what is queued until
  `drain_timeout`. At that deadline it cancels the POST in flight,
  even one with budget left under `timeout`, and drops the rest,
  counted as `closed`.

The worker is the only goroutine, started only when `events.url` is
set; unset, `ariesd` uses `NopPublisher`, dials nothing and starts
nothing (ar-bjikocpd item 1, kept).

### 3.3 Settings

Proposed, under `events:` in `ariesd.yaml`, each with an
`ARIESD_EVENTS_*` override, refused at start with a fix when wrong, as
614's `nats:` were:

| Setting | Meaning | Default |
|---|---|---|
| `events.url` | Where to POST. `https://` only; `http://` only to a literal loopback IP, `127.0.0.1` or `[::1]` (a relay on the same machine), never a name such as `localhost` that resolves elsewhere. A URL with userinfo is refused | none: off |
| `events.source` | The CloudEvents `source` (§3.1) | `aries/ariesd` |
| `events.mode` | `batched` or `structured` | `batched` |
| `events.header` | The name of the header that carries the credential, such as `Authorization` or `aeg-sas-key`. `Host`, `Content-Type` and `Content-Length` are refused, as is any name that is not an HTTP token | none |
| `events.header_file` | The file whose content is that header's value: mode 0600, absolute path, read at start, one line with its trailing newline trimmed; a value with a CR, an LF or another control is refused. Never inline, never in argv (rule 2) | none |
| `events.ca_file` | A CA bundle added to the system's roots, for a private target | none |
| `events.kinds` | Which classes to send: any of `requests`, `usage`, `log` | all three |
| `events.buffer` | The queue, in events | 4096 (1 to 65,536) |
| `events.batch_events` | Events in one POST | 100 (1 to 1,000) |
| `events.batch_bytes` | Bytes in one POST | 1,000,000 (4,096 to 1,000,000: Event Grid's limit of 1 MB a request) |
| `events.flush_interval` | How long a part batch waits | `1s` |
| `events.rate` | Events a second the sink takes; past it, drops counted as `rate` | 1,000 (1 to 100,000) |
| `events.timeout` | One batch's delivery, the first attempt and every retry included | `10s` |
| `events.retries` | Retries of one POST | 3 (0 to 10) |
| `events.drain_timeout` | How long `Close` sends what is queued | `5s` |

`header` and `header_file` go together or not at all. The sink
honors `HTTPS_PROXY` and `NO_PROXY` by Go's standard reading of them
(`http.ProxyFromEnvironment`), which never sends a loopback `url`
through a proxy. A target that
signs requests instead of taking a header (AWS's `PutEvents`, with
SigV4) is not a target of the sink; §3.6.

**Rule 18.** `buffer`, `batch_events`, `batch_bytes` and `rate` are
the caps on what clients can make the sink hold or send. They are
settings of the sink rather than `server.Limits`, since no principal
adds to them directly; each still gets a default, a ceiling, a
table-driven test and a row in docs/server.md's Settings table, and
the Limits table points to them. **This is a new limit (rule 18)**,
and putting it outside `limits:` departs from the rule's letter:
§10 question 6 asks the maintainer.

### 3.4 The payloads and the redaction rule

**An exported event carries what a span may carry, and nothing more**
(rule 2, design §16.4): ids, codes, fixed values and small numbers.
Never an issue's, a comment's, a memory's or a message's text, a title,
a tool's arguments, an error's message, a key, a token, a lock's name,
a memory's key or a path. The payloads:

- **`request.completed`**: `op` (from `proto`'s fixed set, else
  `other`), `result` (`ok`, or the `proto.Error` code), `duration_ms`,
  `project`, `principal`, `session`, `harness` (from a fixed list, else
  `other`), and the trace and span ids.
- **`usage.recorded`**: one event for each (harness, model) in a
  committed `AddUsage` batch, summing that batch's new records
  (duplicates left out): `harness`, `model` (a model the server's price
  list names, else `(other)`, as telemetry's `ModelOther` is; the
  server never reads `.aries/models.yaml`), `input_tokens`,
  `output_tokens`, `cache_read_tokens`, `cache_write_tokens` (five
  minutes), `cache_write_1h_tokens`, `records`, `principal`, `session`.
- **`log.event`**: `seq`, `epoch` (§4.1), `op` (the event's op, from
  `store`'s fixed set), `target_kind` (`issue`, `memory`, `lock`,
  `inbox`, `usage`, `gate`, `brief`, `conflict`, `hours`, `price`,
  `plan`, `workflow`, `coordinator`, `audience`, `clock`, else
  `other`), `issue` (the issue's id, only when the target is an
  issue), `principal`, `session`. Never `before` or `after`, which hold
  text; never a target that is not an issue's id, since a lock's name
  or a memory's key is chosen by people and can carry a name.

`principal` and `session` follow `telemetry.principals`: the `p_`
stand-in with `pseudonym` (the default), the name with `name`, absent
with `omit`. One setting governs every export, spans, log records and
events alike. With `pseudonym` and no stand-in key (a key file that
could not be read or made, which spans already treat as "nothing about
who"), events and the sink omit `principal` and `session` rather than
write a name. The redaction is the export's: a member's own `history`
still shows names, as it does today.

`ArgSummary` and `NewArgSummary`, on `main`, are removed: a redacted
summary of arguments is still text, which rule 2 keeps out of
telemetry. **This changes `internal/eventbus` on `main`.**
`include_arg_summaries` is not carried over from 614.

`tool.started` is not sent by `ariesd`: an op takes milliseconds, and a
start event doubles the volume for an in-flight view nobody has asked
for. The kind stays reserved. `guard.decided` stays reserved too
(§5.3). `tool.completed` from the port is renamed `request.completed`
in this design, since what `ariesd` sees is a request for an op, not a
harness's tool call; the port's `Kind*` constants change with it
before anything ships.

### 3.5 Versioning and names

- The `type`'s `v1` is the envelope's version. A field may be added to
  a v1 payload; none is renamed, retyped or removed. A change that
  would do so is a new type, `aries.v2.KIND`, sent beside v1 for at
  least one minor release.
- From the release that ships the sink, its types, payload fields,
  settings, instruments, attribute values and log events are names
  kept (docs/server.md, Names that are kept), recorded in each
  package's `testdata/names.golden`.
- The sink adds no op and no argument: **no protocol change.**

### 3.6 Targets

Each is as its documentation describes it; none was tried for this
design.

- **Azure Event Grid** (namespace topics and custom topics) takes
  CloudEvents 1.0 batches over HTTPS, up to 1 MB a request (hence
  `batch_bytes`' ceiling). A custom topic must be created with the
  CloudEvents v1.0 input schema, and takes its key in `aeg-sas-key`; a
  namespace topic takes `Authorization: SharedAccessKey …`. The sink's
  `header` and `header_file` cover both; a key that rotates is a new
  file and a restart (reading it again without one is a later
  refinement). Entra ID tokens are not covered in v1 of the
  sink.
- **Amazon EventBridge.** The issue names "EventBridge API
  destinations"; those are EventBridge's outbound targets, rules that
  POST to an HTTP endpoint, not a way in. Putting an event onto an
  event bus is `PutEvents`, signed with SigV4, which the sink does not
  do. The route in is the relay with an EventBridge adapter (on
  request), or an HTTP gateway the operator runs that signs.
- **Any HTTP gateway or webhook** that takes a header credential:
  Knative's broker, Dapr, an API gateway, a collector.
- **`aries-relay`'s receiver** (§4.2).

### 3.7 What an operator sees

Proposed instruments, on `ariesd`'s meter, with fixed attribute values
only (rule 18's bound on series):

| Instrument | Kind | Attributes |
|---|---|---|
| `aries.events.sent` | counter | `kind` (`requests`, `usage`, `log`) |
| `aries.events.dropped` | counter | `kind`, `reason` (`full`, `rate`, `refused`, `error`, `closed`) |
| `aries.events.posts` | counter | `result` (`ok`, `retried`, `refused`, `error`, `timeout`) |
| `aries.events.post.duration` | histogram, seconds | `result` |
| `aries.events.queued` | gauge | none |

These replace 614's `aries.eventbus.*`, which never shipped, so no kept
name changes. Log events, at most one a minute each:
`events.post_failed` (status code and result) and `events.dropped`
(counts since the last line). An alert rule in
`deploy/observability` fires on a dropped rate above zero for ten
minutes. `aries admin status` gets one line: the sink's URL host,
queued, sent and dropped since start.

### 3.8 As built: E1 (29 December 2026, ar-bjikocpd)

The sink as §3 gives it, with these names and choices, which the
maintainer accepted on 29 December 2026:

- **The package** is `internal/eventbus/cesink`, on the standard
  library, the port and `internal/logs`; ariesd adapts its `Metrics` to
  the instruments in `cmd/ariesd/events.go`. ariesd opens it from
  `events:` at start and drains it at the stop, before telemetry
  stops. Nothing publishes to it until E2.
- **The port.** `Event` is an `Envelope` (`EventID`, `OccurredAt`,
  `Subject`, `TraceID`, `SpanID`), a `Kind` and one payload:
  `RequestCompleted`, `UsageRecorded` (its `count` is `records`, and it
  gains `cache_write_1h_tokens`) or `LogEvent`, each the event's
  CloudEvents `data` with §3.4's fields, the ids as `trace_id` and
  `span_id`. `log.event`'s payload is in the port now, since the sink's
  `kinds: log` encodes it. `tool.started` and `guard.decided` stay as
  reserved kinds with no payload, and the sink drops one, counted as
  `error`. The port's own JSON envelope (`schema_version`, `payload`)
  and `Source` are gone: the sink writes CloudEvents.
- **An empty `EventID`** is a random 128-bit id in hex, made by the sink.
- **The variables** are `ARIESD_EVENTS_` and the key in capitals, for
  every key; `ARIESD_EVENTS_KINDS` takes a comma-separated list.
  `header`, `header_file` or `ca_file` set without `url` is refused.
- **`posts`' results:** `ok` a 2xx; `retried` a failure that is tried
  again; `refused` another 4xx or a redirect; `error` the last try
  failed, or a `Retry-After` past the budget; `timeout` the batch's
  `timeout` ran out. An event bigger than `batch_bytes` alone is
  dropped as `error`.
- **Header names refused** beside the three of §3.3: `Transfer-Encoding`
  and `User-Agent`, which the sink sets, and the hop-by-hop headers
  (`Connection`, `Keep-Alive`, `Proxy-Connection`, `Upgrade`, `TE`),
  with which Go's HTTP/2 transport fails every request.
- **More checks:** a URL with no host name (`https://:443/`) is
  refused; `source` must be a URI-reference of at most 256 bytes with
  no space or control; `flush_interval` and `drain_timeout` are at most
  a minute and `timeout` at most five, since a long drain would hold
  ariesd's stop past systemd's kill. `events:` is checked whether or
  not `url` is set, and zero is refused, never the default.
- **The log events'** fields: `events.post_failed` has `status` (the
  HTTP status, 0 for no answer), `result` and `reason` (below);
  `events.dropped` has
  `full`, `rate`, `refused`, `error` and `closed`, counts since its
  last line, and writes once more at the stop.
- **Why no answer** (ar-73kmt5ui, 30 December 2026):
  `events.post_failed`'s `reason` is a fixed word, read from the
  error's types and never its text: `tls`, `dns`, `dial`, `timeout` or
  `other`, set only when there was no answer. A certificate that does
  not verify (not trusted, invalid or for another host) is not
  retried, since it will not heal within the timeout: the batch is
  dropped as `error` at once. Another failure with no answer, another
  TLS handshake failure included, is retried as before.
  `aries.events.posts` has no such attribute.
- **The alert** is `AriesEventsDropped`, on
  `rate(aries_events_dropped_total[5m]) > 0` by reason for ten minutes.
- **`aries admin status`'s line** moves to E2 (ar-jmh4il54): it changes
  the status report.

### 3.9 As built: E2 (29 December 2026, ar-jmh4il54)

`ariesd` publishes to the sink, with these choices:

- **Where.** `internal/server/export.go` holds `Exporter`, which
  `ariesd` builds from the sink and its telemetry, and which is nil
  without `events.url`, so that no event is built. `request.completed`
  is published in the request loop beside `observeRequest`, outside its
  early return, for every request answered, `errUnanswered`'s included;
  its `time` is when it was answered, and its trace and span ids are
  the log line's (`LogIDs`): the server's span when it traces, else the
  caller's. `usage.recorded` and `log.event` come from the store's
  `Observer`, which `committed` calls once each write's transaction has
  committed: it gains `Logged`, given each write's events with their
  seq, time, actor, op and target and never their states, as an
  `iter.Seq` that builds nothing unless the sink takes log events; and
  its usage is grouped by harness as well as model, with a record count.
  The observer reports to `server.StoreHooks` (the telemetry and the
  exporter), which `StoreObserver` and `ProjectOpener` take, so that E3
  adds the epoch without another sweep of their callers. An event of a
  kind `events.kinds` leaves out is never built (`cesink.Sink.Takes`).
- **Order.** Within a write, `log.event`s are published in `seq` order.
  Across writes they are not: writes commit one at a time, but each is
  reported after the writer is free, so two writes' events may reach
  the sink in either order. A consumer that needs the log's order sorts
  by `seq`, or reads the log through the relay (§4.1).
- **People** come from `Telemetry.Who`, which applies
  `telemetry.principals` as a span's `SetWho` does: with `pseudonym`
  and no key, or no telemetry at all, an event names nobody. `ariesd`
  makes the key at its start whether or not it exports telemetry,
  since its journal wants it.
- **The fixed lists.** An op is one the server answers, else `other`;
  a harness is one of `aries setup`'s agents (`server.Harnesses`, which
  a test holds to `internal/agentsetup`), else `other`, for a request's
  hello and a usage record alike; a usage record with an unlisted
  harness is `other`, never left out, and the store's groups that an
  event names alike (two unlisted harnesses with one model) are one
  event, their counts summed. A log event's `target_kind` is listed for
  every op of a project's log, failing closed: `issue` for the issue,
  claim and acceptance ops when the target is an issue's id; `gate.*`,
  `lock.*`, `memory.*` (with `memory.grant` and `memory.revoke` as
  `audience`), `message.send` as `inbox`, `usage.add`, `brief.bind`,
  `conflict.*`, `hours.*`, `price.set`, `plan.set`, `workflow.set`,
  `coordinator.*` and `clock.step` as their own kinds; and `other` for
  an op the list does not know, or an issue's op whose target is not an
  issue's id. A test parses the store's `events.go` and fails for an
  op in neither `opTargets` nor `otherOps`.
- **The epoch** waited for E3, which fills it: `log.event`'s `epoch` is
  the log's and its id `PROJECT:EPOCH:SEQ` (§4.1, As built: E3); a
  schema from before migration 0013, which none served is, would give
  none and the sink's random id.
- **Only projects' logs.** The control store's events are not
  published; the audit stream copies its access changes to the log.
- **`usage.recorded` has no store time**: the observer is not given
  one, so the sink dates it when it takes it.
- **The status line**: `proto.ServerStatus` gains `events`, with
  `host` (the URL's host and port), `queued`, `sent` and `dropped`
  since the start, from `cesink.Sink.Status`. A result field: no
  protocol change (rule 10).

## 4. aries-relay

A binary of its own, `aries-relay` (proposed name), in this repository
under AGPL-3.0-only, as `sextant` is (decision 98): `cmd/aries-relay`,
`internal/relay`. `aries` and `ariesd` link none of it, and
`internal/depcheck` holds both to that, with a link set,
`testdata/links-aries-relay.golden`, of its own.

Each adapter's modules join the relay's link set alone, under a new
`deps.allow` scope, `relay`, so a line that admits `nats.go` admits it
to the relay and nowhere else. Sextant has no scope of its own because
it links only what `ariesd` may (`linksAs` maps it to `ariesd`'s); the
relay links `internal/client` and `internal/telemetry` as Sextant does,
so its scope is **what `ariesd` may link, plus the lines scoped
`relay`**. `both` and `ariesd` lines then permit the relay too, and a
`relay` line permits neither `aries` nor `ariesd`. **This changes
`internal/depcheck`**: `entry.linked` and `entry.permits`
(`allow_test.go`) learn the scope, `linksAs` gives way to that rule
for the relay, and `deps.allow`'s header lists it. The line for
`nats.go` is the maintainer's to add (rule 4), in the relay's slice.

Adapters: NATS, core and JetStream, first (Bearings' use). Others
(Kafka, Google Pub/Sub, EventBridge, MQTT) only when someone asks for
one, each behind the same interface, each a separate `deps.allow`
review.

### 4.1 The log reader: durable

For each project in its config, the relay signs in as a service
principal, as Sextant does (a workload sign-in or a key file), with
the rights of a member and no more, and:

1. reads its cursor, the log's epoch and the last `seq` it delivered,
   from its state file (0600, in its data directory);
2. reads events after the cursor a page at a time with the new op
   `events` (below), and publishes each, waiting for the bus's
   acknowledgment (JetStream's `PubAck`) before it moves the cursor;
3. at the log's head, sends `watch` with `events: true` and treats each
   push as a doorbell: it reads by `seq` from the cursor again, so the
   push's gaps and its `resync` do not matter. The doorbell rings only
   for an issue's events, so the relay also reads `events` every
   `poll_interval` (default 30s, 5s to 10m) whatever rings: an event
   on a memory, a lock, a message, usage or anything else whose target
   is not an issue waits at most that long. A `watch` that rings on
   every commit would end the wait; it is a separate change, not part
   of this design;
4. on a restart, a lost connection or a bus that was down, goes back
   to 1.

Delivery is at least once. The message id is `PROJECT:EPOCH:SEQ`
(`Nats-Msg-Id`), so JetStream's duplicate window drops a replay of
what it already holds, and a consumer can drop the rest by `seq`.

**The log's epoch.** `seq` alone does not name an event for good: a
project restored from an older dump numbers its next events with
`seq`s already delivered, and a consumer that deduplicates by id would
drop new events silently. So each project's schema holds an epoch: a
random id written once when the schema is created, and written again
after a restore, so that a restored log is a new one. A restore is the
operator's `pg_restore` (docs/server.md, Backups and restore), which
`ariesd` does not see, so the restore steps there (and the installer's
and the operations skill's copies of them) gain one: a proposed admin
command, `ariesd control new-epoch`, run before `ariesd` starts again,
which writes a new epoch to every restored schema. A restore that
skips it is caught by the relay's check below whenever the restored
head is behind its cursor, and not otherwise; the guide says so.
`events` returns the epoch with each page. The relay:

- with the same epoch and `head` below its cursor (a log that went
  back without a restore the epoch saw), refuses to move, alerts
  (`relay.cursor_ahead`, and a gauge an alert rule watches), and
  waits for an operator: it never silently skips or replays;
- with a new epoch, logs it, alerts, and starts the new log from its
  first `seq`, so a consumer sees the restored history again under new
  ids, and decides itself what to do with it.

**This adds a column or a row to a project's schema**: a migration, in
E3.

The relay's events are the sink's `log.event` payload (§3.4), with the
same redaction, so a consumer sees one shape whichever route an event
took.

**The `events` op. A protocol change (rule 10).** `watch` cannot serve
this as it is: it has no position, so a reader that was down loses what
happened meanwhile. Proposed:

```
events  EventsArgs{after int64, limit int}  →  EventsResult{events []Event, epoch string, head int64}
```

- `events` is `Store.Events` served to a member: the events after
  `after`, oldest first, `limit` 100 by default and 1,000 at most (the
  store's own clamp, so no new cap), each without `before` and `after`;
  `head` is the log's last `seq`, so a reader knows its lag, and
  `epoch` is the log's (above).
- **Visibility: an allowlist by op, failing closed.** Each `store.Op`
  is listed with who may see its events whole: every member for an
  issue's, a gate's, a claim's, a lock's, a project memory's and the
  workflow's; the owner alone for a user-scoped memory's; the sender
  alone for a message's (its after state holds `to` and a count, not
  the recipients, and inbox items are pruned, so who received it
  cannot be decided later). Every other op (team- and org-scoped
  memory, `memory.grant`, hours, `price.set`, `plan.set`,
  `coordinator.*`, `org_admin.*`, `conflict.*`, `admin.override`,
  `clock.step`, and any op added later until it is listed) is a stub
  for everyone: its `seq` and `op` alone, so `seq` stays gapless for
  the reader without saying what was there. A test holds every
  `store.Op` constant to the list by a parse of the package, as
  `internal/offline`'s `ops_test.go` holds every `proto` op to its
  lists, so a new op fails the test until it is classified.
- `principal` and `session` are returned as `telemetry.principals`
  sets them (§3.4: the stand-in with `pseudonym`, absent without the
  stand-ins' key). The relay then never holds the key, and one setting
  governs every export.
- **Scopes and offline.** In `internal/server/scopes.go`, `events` is
  open to `cli` and `ci` (`ciOnly`), not `mcp`: a relay with a workload
  sign-in holds scope `ci`. In `internal/offline`'s lists it is not
  cached, refused offline and never queued, since a feed served from a
  cache would skip what it never saw.
- Not an MCP tool (rule 12). `aries events --after N --json` prints a
  page, for an operator checking a feed.
- New argument types and a new op: it joins protocol 15, the next
  release's on `main` (`Proto = ProtoMax = 15`, `ProtoMin = 14`), or the
  protocol of the first release after the one that ships 15, raising
  `Proto` and `ProtoMax` then. An older server refuses it at the
  handshake's version check, so a relay needs a server of that release
  or later, and says so.
- sextant.md §6, recommendation 4, and decision 100's "or an event
  feed" name such a feed as a later need; Sextant can read this op
  too.

**As built: E3 (30 December 2026, ar-67udnx63).** As above, with these
names and choices, which the maintainer accepted on 29 December 2026:

- **The wire.** `EventsArgs{after, limit}` and `EventsResult{events,
  epoch, head}` (`internal/proto/events.go`), in protocol 15 with no
  further bump. Each event is `proto.LogEvent`: §3.4's `log.event`
  payload (`seq`, `epoch`, `op`, `target_kind`, `issue`, `principal`,
  `session`) and `at`, so a relay passes it through unchanged. A stub
  is `{seq, op}` alone.
- **The allowlist** is `eventViews` (`internal/server/events_view.go`):
  whole for every member, an issue's, its dependencies', labels',
  comments', claims', brief's and acceptance items' events, a gate's,
  a lock's, the workflow's and `log.epoch`; a memory's by the scope its
  state names, every member for `project`, the event's own principal
  for `user`, and a stub for any other (team, organization); a
  message's for its sender, the event's own principal. The rest are
  stubs, usage among them; the control store's ops, which no project's
  log holds, are listed as stubs so that the list names every op.
  `TestEveryStoreOpHasAView` parses `internal/store` for every exported
  `Op` constant; `opOrgMemory`, unexported, names a refusal and is
  never recorded.
- **The epoch** is the `settings` row `log_epoch`, a JSON string of 32
  lowercase hex digits, from `gen_random_uuid()` in migration 0013 and
  from 128 random bits in `Store.NewLogEpoch` (`Store.LogEpoch` reads
  it; "log epoch" in the API and the glossary, since a claim's or a
  lock's epoch is another thing). A rerun of 0013 keeps the
  epoch there. `ariesd control new-epoch [--project UUID]` renews every
  project of a server of many, archived ones too, or the one named, or
  the one schema of a server of one; it opens each store to write, so
  the writer's lock refuses a schema the daemon serves, and records
  `log.epoch` (target `log`, the old epoch before and the new after),
  which every member sees. It writes as the operator, `import`.
- **The restore steps** in docs/server.md#restore and the operations
  skill's two copies (`references/backup.md`, `references/database.md`)
  run it before ariesd starts again. The installer has no copy of them,
  only a pointer to the guide. `ariesd upgrade --rollback --restore-dump`
  renews the epoch itself, the maintainer's choice of 30 December 2026:
  after it puts the previous binary back, and before it restarts the
  unit, it runs that binary's `ariesd control new-epoch`, so that the
  binary writes to schemas at its own migrations; a previous binary
  without migration 0013 keeps no epoch and is skipped. A renewal that
  fails leaves the unit stopped, with the fix.
- **Scopes and offline.** `events` is `ciOnly` in `scopes.go`, a read in
  `readOps`, and `RefusedOffline` in `internal/offline`: a read has one
  offline rule, and refused is the one that neither caches nor queues.
- **`aries events [--after N] [--limit N] [--json]`**, under
  Coordination in `aries help`. No MCP tool.
- **The sink's `log.event`** now carries the epoch and the id
  `PROJECT:EPOCH:SEQ` (`eventbus.LogEventID`). E2's `store.Observer.Logged`
  gains the epoch: the store reads it once, in its first write that has
  events to report, and keeps it. NewLogEpoch's write forgets it while
  it still holds the writer, so the next write reads the new one.
- **Two findings.** The page's query is written apart from
  `Store.Events`': the control store's `events.target` is wider than a
  project's, and Postgres refused a plan cached on a shared connection
  ("cached plan must not change result type"). And the allowlist is
  built at its first use, which `TestInitAllocations` asked for.

### 4.2 The receiver: best effort

The relay listens for the sink's POSTs on one address (loopback by
default; TLS with a certificate when not), checks the header against
its own 0600 file, takes `batched` and `structured` CloudEvents, and
publishes each event to the bus. It answers 2xx once the bus
acknowledged the batch and 503 otherwise, so the sink's retry and drop
counters describe the whole path. It adds nothing to what an event
holds. Its own buffer, batch and rate caps mirror the sink's.

This is how request and usage events reach NATS: `ariesd` POSTs them
to the relay, which needs no protocol change.

### 4.3 Subjects

`PREFIX.v1.PROJECT.KIND`, PREFIX `aries` by default, PROJECT the
project's UUID, KIND the type's last part (`request.completed`,
`usage.recorded`, `log.event`). PREFIX and PROJECT are sanitized to
`[A-Za-z0-9_-]`, as the port's `Subject` did until E1 removed it; KIND
is not sanitized but held to the fixed list, and since each kind holds
a dot, a subject has five tokens, not four
(`aries.v1.PROJECT.log.event`), which a consumer's wildcards must allow
for. That sanitizing belongs in the relay's NATS adapter, since only a
bus has subjects. A
JetStream stream on `aries.v1.>` captures everything; a consumer of
mutations alone filters on `aries.v1.*.log.event`.

### 4.4 Settings, limits and metrics

`relay.yaml`, read strictly, secrets as 0600 files named by absolute
path, as Sextant's config is: the server's URL and the projects; the
sign-in; the receiver's address, TLS files and header file; the bus
(`nats.url`, the auth files 614 designed, TLS, `jetstream`); and the
caps: `poll_interval` (§4.1), pages per second against the server, the receiver's buffer and
batch, the bus's publish timeout. The relay exports its own metrics on
its own meter provider (as `internal/telemetry`'s `Sextant` does):
events read, published, duplicated, dropped by reason, lag in `seq`
per project, and the bus's errors.

### 4.5 As built: E4 (30 December 2026, ar-zijie6am)

The relay as §4 gives it, with one adapter, `stdout`, and these names
and choices ([docs/relay.md](../relay.md) is the guide):

- **The packages** are `cmd/aries-relay` and `internal/relay`, as
  Sextant's are; the relay links `internal/client`, `internal/eventbus`
  and its sink's checks, and `internal/telemetry`. Its link set,
  `links-aries-relay.golden`, is Sextant's today. In
  `internal/depcheck` the scope `relay` is linked (its licenses are
  held to the linkable ones), `linksAs` gives each binary that is not
  `aries` or `ariesd` a list of scopes, the relay's `ariesd` and
  `relay`, so that a `both` or `ariesd` line permits it and a `relay`
  line permits neither `aries` nor `ariesd` nor Sextant, and
  `TestNoneLinksTheRelay` holds `aries` and `ariesd` to none of its
  packages. `deps.allow` gains no line, only the scope in its header.
- **`relay.yaml`** takes Sextant's `server:`, `key:`, `workload:` and
  `data_dir:` as they are, `data_dir:` required always since it holds
  the cursors; `projects`, `poll_interval` (30s, 5s to 10m), `source`
  (`aries/aries-relay`), `adapter`, `listen` (`127.0.0.1:9467`, beside
  Sextant's 9466), `receiver:` and `limits:` (`projects`, `page`,
  `pages_per_second`, `request_timeout`, `publish_timeout`). Each cap
  has a default, a ceiling and a table-driven test; they are the
  relay's settings, not `server.Limits`, as the sink's are (§3.3).
- **The cursor** is `DATA_DIR/cursors/PROJECT.json`, 0600, `{v, epoch,
  seq}`, written to a temporary file that is synced and renamed, the
  directory 0700 and the relay's user's alone, as the outbox's is. A
  file of another version, or one that does not parse, is refused with
  a fix rather than guessed at. A log never read is delivered from its
  first seq.
- **A page** is handed to the adapter whole, `Publish(ctx, msgs)`,
  bounded by `publish_timeout`, and the cursor moves to its last seq
  only when that returns nil. A stub is delivered too, with no `time`,
  so a consumer sees the seqs gapless. Each event is a CloudEvent whose
  `data` is the port's `eventbus.LogEvent`, the sink's shape, with the
  page's epoch.
- **The head behind the cursor** under the same epoch: the reader
  returns `ErrCursorAhead`, logs `relay.cursor_ahead` with the fix at
  most every ten minutes, sets `relay.cursor.ahead` to 1, and tries
  again at each round, moving on (and logging `relay.cursor_moves`)
  once the log passes the cursor or its epoch changes. A new epoch logs
  `relay.epoch_new`, counts `relay.epoch.changes`, and saves a cursor
  at seq 0 of the new epoch before it reads.
- **The doorbell.** Each project has its own connection and goroutine;
  after each dial it sends `watch` with events, and any push rings a
  channel of one. A `watch` that fails is counted and the poll goes on.
  `pages_per_second` is one ticker that every project's reads share.
- **The receiver** serves `POST /v1/events` with the sink's two content
  types; it checks the credential header in constant time before it
  reads the body, then each event's envelope (§4.2), and hands the
  events to the adapter compacted onto a line each. The envelope's keys
  are read exactly, by a token reader, since `encoding/json` matches a
  field without regard to case and keeps the last of a duplicate while
  the event is forwarded as it came: a key twice, or one that is not
  lowercase letters, digits and underscores, is refused, and `data`
  must be an object. Its answers are 204, 401, 405, 415, 400, 413, 429
  (with `Retry-After` the seconds until the batch fits the rate) and 503
  (with `Retry-After: 1`). POSTs in flight are capped before a body is
  read, at `buffer` ÷ `batch_events` rounded up, and `buffer` must be at
  least `batch_events`; `buffer` then caps their events, checked before
  `rate`, so a full buffer spends no rate. `rate` is a token bucket
  whose burst is a second's events or one batch, whichever is more, so
  that a batch within `batch_events` is always taken in time. Off
  loopback it needs TLS, and its address is a literal IP. At the stop
  the POSTs in flight have five seconds; then every request's context
  (the server's `BaseContext`) is cancelled, the server closed, and the
  relay waits for every handler before it closes the adapter.
- **Ready** is every project read to its head once, or refused for a
  head behind its cursor; a first read that fails is not ready.
- **Metrics**, on a meter provider of their own in
  `internal/telemetry/relay.go`, service name `aries-relay`:
  `relay.events.read`, `relay.events.published` (`route`),
  `relay.events.dropped` (`reason`), `relay.log.lag`,
  `relay.cursor.ahead`, `relay.epoch.changes`, `relay.read.errors`
  (`op`, `code`) and `relay.publish.errors`. `relay.events.duplicated`
  waits for a bus that can see a duplicate (E5). Sextant's and the
  relay's provider setup is one function, `ownMeterProvider`.
  `deploy/observability/alerts-relay.yaml` has six rules, held to the
  series by `internal/telemetry`'s harness; `prometheus.yaml` does not
  load it, so the Docker test server is unchanged.
- **Log events** are the relay's own (`relay/events.go`), as Sextant's
  are, not `internal/logs`'s, which holds ariesd's.
- **Tests**: the project loop in a `testing/synctest` bubble against a
  fake connection (a push mid-read gives one more round at once, a lost
  connection and a new sign-in redial, readiness, no goroutine left);
  the reader against a fake log (delivery in pages, resume
  after a restart, the cursor held while the adapter fails, the head
  behind the cursor, a new epoch), the receiver against the real sink
  in both modes and each refusal, and `TestRelayDeliversTheLog`
  (`internal/e2e`) against a real daemon over SSH and HTTPS: the whole
  log, a restart, the doorbell, the refusal, and a new epoch written as
  `ariesd control new-epoch` writes it.
- **No release yet.** The maintainer chose (30 December 2026) to leave
  `aries-relay` out of the release until E5, as Sextant is: it is built
  from a checkout. (2 January 2027: v0.13.0 releases it, for Linux.)

### 4.6 As built: E5 (31 December 2026, ar-e3ewjeam)

The NATS adapter as §4 and §4.3 give it ([docs/relay.md](../relay.md#the-nats-adapter)
is the guide), with these names and choices, the maintainer's of 30
December 2026:

- **Settings**: `adapter: nats` and a top-level `nats:` block, so E4's
  `adapter:` stays a scalar; `nats:` without `adapter: nats`, or the
  reverse, is refused. Its keys are 614's: `url` (one server, `nats://`,
  `tls://` or `HOST:PORT`, userinfo refused), `subject_prefix` (one
  token of `[A-Za-z0-9_-]`, at most 64 bytes, refused rather than
  sanitized), `jetstream`, `username_file` with `password_file`,
  `creds_file`, `nkey_file`, `token_file` (one method), `tls_ca_file`,
  `tls_cert_file` with `tls_key_file`. Every file is absolute, and those
  holding a secret are 0600; the user, password and token are read at
  start. A password or a token is refused over plain NATS, unless
  `nats.url` is `tls://` or `tls_ca_file` is set (the maintainer, 31
  December 2026); `creds_file` and `nkey_file` sign the server's nonce,
  send no secret, and may go over `nats://`. Left out of 614's: `buffer_size` (the relay has no queue; a
  page is at most `limits.page` messages), `publish_timeout` and
  `drain_timeout` (`limits.publish_timeout` bounds a page and the
  close), `include_arg_summaries` (§3.4) and the `ARIESD_NATS_*`
  variables.
- **Messages**: the CloudEvent unchanged, with `Nats-Msg-Id` (the id)
  and `Content-Type: application/cloudevents+json`. The project is
  sanitized to `[A-Za-z0-9_-]`; a kind outside the list fails the page.
- **Delivery**: core NATS publishes a page in order and returns once a
  flush is answered; JetStream publishes it asynchronously and returns
  once every message has a `PubAck` naming a stream (a duplicate's
  included), within `limits.publish_timeout`, which is also the stall
  wait. The connection starts while NATS is down, reconnects for good,
  and has no reconnect buffer (`ReconnectBufSize(-1)`), so a page fails
  at once rather than seeming taken. After a failed page JetStream may
  store one of its events after a later one; consumers order by `seq`.
- **No new metric, log event or alert**: a failed page is
  `relay.publish.errors` and `relay.publish.failed`, as for any adapter.
  `relay.events.duplicated` (§4.5) is not built.
- **Tests**: unit tests over a stand-in connection behind the adapter's
  own interface (`natsConn`) and stand-in `PubAck`s; and tests against a
  `nats-server` on `PATH`, skipped without one and failing under
  `ARIES_REQUIRE_NATS=1`: a JetStream consumer reading subjects, the v1
  envelope, ids and order, a redelivered log dropped by id, a stream
  that is missing, the outage (cursor held, each page failing within
  the timeout, caught up once NATS is back with nothing lost or stored
  twice), core NATS, and the guide's `relay.yaml` and stream. CI does
  not install `nats-server` yet, so they skip there; pinning one in CI
  is a follow-up.
- **The dependency**: `github.com/nats-io/nats.go` v1.56.0, linking
  `nats-io/nkeys`, `nats-io/nuid` and `klauspost/compress` into the
  relay alone (`links-aries-relay.golden`), with `deps.allow`'s line,
  scoped `relay`, the maintainer's.
- **Release**: `aries-relay` is built for Linux on amd64 and arm64
  beside `ariesd`, ten archives in all, under the same signed
  `checksums.txt`.

## 5. The open choices

### 5.1 Mutation events

Settled by the direction: they come from the event log, read through
the relay (§4.1). The one choice left is how the relay reads the log.

| Option | Durable | Protocol change | Notes |
|---|---|---|---|
| A. `watch` with `events` as it is | No: starts at now, drops on `resync`, issues only | No | Loses everything while the relay is down |
| B. A new `after` on `watch` | Yes | Yes | Mixes replay into a push that is per connection and unacknowledged |
| **C. A new op `events`, with `watch` as the doorbell** | **Yes** | **Yes** | **Recommended.** A plain paged read; the push stays as it is |

**Recommendation: C.** It costs one read op, which Sextant can use as
well, and changes nothing that `aries tui` relies on.

### 5.2 Request and usage events

The request events ar-jmh4il54 wants are in no log, and usage is
stored as records whose `usage.add` event holds counts, not tokens.

| Option | What it costs | Durable |
|---|---|---|
| **A. The sink alone carries them, best effort, as telemetry** | **Nothing new on the wire; `ariesd` publishes where each request is answered and after `AddUsage` commits (§7, E2)** | **No; drops are counted** |
| B. A new op or stream exposes them | A protocol change, and a store or buffer of every request on the server to serve it from, which rule 18 must bound | Only as far as that store |
| C. They stay OpenTelemetry spans and metrics only | Nothing; a consumer reads a Collector, which can forward to a bus itself | As the Collector is |

**Recommendation: A**, with the relay's receiver to carry them to NATS
(§4.2). A request event is a span by another name; making it durable
would cost a store of every request, which nobody has asked for. An
operator who already runs a Collector can choose C and leave the sink
off. Usage totals stay exact where they always were, `aries cost` and
Sextant.

### 5.3 Client-side events

ar-zp6hbazb wanted `aries mcp`'s tool calls and the harness hooks'
decisions on the bus. `aries` links no bus client.

| Option | What it costs |
|---|---|
| A. `aries` POSTs to the sink's URL itself | A target URL and a credential on every machine an agent runs on; a hook that waits on the network (the guard opens no connection today, and is held to its latency budget) |
| B. `aries` sends them to `ariesd` to forward | A new op (a protocol change), a connection from the guard's hook, which has none, and a cap on what each client may send (rule 18) |
| **C. Drop the slice for now** | **Nothing. `aries mcp`'s tool calls already reach `ariesd` as requests, so §5.2's `request.completed` sees them; what it misses is calls answered from the cache or queued offline, and those arrive as requests when the outbox replays** |

**Recommendation: C.** The guard's decisions stay where they are, the
hook's denial count. If Bearings needs them, B is the route: it keeps
credentials off agents' machines, and the guard's hook would hand them
to `aries mcp`'s connection rather than open one. That would be a
design of its own.

## 6. Security

- **No secret in argv, logs or the repository** (rule 2): the sink's
  and the relay's credentials are 0600 files by absolute path; a URL
  with userinfo is refused; a target's answer is never logged whole.
- **No text** leaves the server in an event (§3.4), so a compromised
  target learns ids, ops, codes and counts, and stand-ins for people.
- **TLS** by the system's roots and an optional CA; `http://` only to
  a literal loopback IP; a header that could smuggle another (CR or LF
  in its value, or `Host` and the framing headers as its name) is
  refused at start.
- **The relay reads as a member**, through the same checks as a
  person, never the database (rule 5), and `events` returns only what
  the member could read otherwise (§4.1).
- **AppArmor.** `ariesd-serve` gains: read the header file and CA
  under `/etc/aries/events`, and connect out over TCP to the target,
  which it already may for a collector. `deploy/apparmor` changes in
  the sink's slice.

## 7. Slices

| Slice | What | Protocol | New dependency |
|---|---|---|---|
| E1 | The sink: `internal/eventbus`'s port trimmed (`ArgSummary` and `Subject` out, `request.completed` in), an HTTPS CloudEvents publisher on the standard library, `events:` settings, the instruments and log events, docs/server.md, AppArmor, and AGENTS.md's `internal/eventbus` row (it names a NATS adapter as a later slice) | No | No |
| E2 | `ariesd` publishes `request.completed` where each request is answered, outside `observeRequest`'s early return with telemetry off (`internal/server/observe.go`), so the sink works whether or not telemetry does; `usage.recorded` after `AddUsage` commits; and `log.event` from each write's events after its final commit, never inside the write closure, which may run again (rule 8) | No | No |
| E3 | The op `events` with its visibility allowlist and its test, its scopes and offline classification, the log's epoch (a migration) and `ariesd control new-epoch` with the restore steps, `aries events`, docs | Yes, rule 10 | No |
| E4 | `aries-relay`: the binary, its config, the log reader and the receiver, with a stdout adapter for tests; its link set and the `relay` scope in `internal/depcheck` | No | No |
| E5 | The relay's NATS adapter, core and JetStream, carrying 614's auth and TLS settings; tests against a `nats-server` on `PATH`, skipped without it as Postgres's are; a deploy guide with example hosts only (rule 1) | No | `nats.go`, the relay's scope, the maintainer's line |

E1 and E2 serve Event Grid and any webhook on their own; E3 to E5 give
Bearings a durable feed on NATS.

## 8. The issues

Proposed, for the coordinator to file once the maintainer agrees; this
document changes none of them.

- **ar-ps5j3rn5** (the epic): retitled "Event export: a CloudEvents
  sink in ariesd, NATS through aries-relay", its items replaced by
  §7's slices, and its principle 5 (`nats.go` in `ariesd`) dropped.
- **ar-bjikocpd**: rescoped to E1. Its items 1, 3 and 4 stand with
  "NATS" read as "the sink"; item 2 becomes the `events:` settings;
  item 5 (`nats.go`'s line) moves to E5.
- **PR 614**: closed unmerged, by the maintainer or the coordinator.
  E1 carries over its bounded queue, drop-and-count, drain on `Close`,
  settings validation with fixes, secret files and their tests, by
  hand; E5 carries its NATS auth and TLS options and its publish over
  core and JetStream. Its instrument names are not kept, since they
  never shipped.
- **ar-jmh4il54**: rescoped to E2: publish through the port, with no
  NATS words; `tool.started` dropped, `request.completed` and
  `usage.recorded` kept, and `log.event` added.
- **ar-zp6hbazb**: closed as not planned, citing §5.3, until Bearings
  names a need for the guard's decisions.
- **ar-e3ewjeam**: rescoped to E5, its in-cluster and LAN hosts
  replaced by `example.com` names (rule 1).
- **New**: E3 (the op `events`, the log's epoch and
  `ariesd control new-epoch`) and E4 (`aries-relay`), E4 depending on
  E3 and E5 on E4.

## 9. Proposed decision

For the maintainer to record in aries.md §14, as decision 107 (the
next number as this is written):

> Aries exports its activity without a bus in `ariesd` or `aries`, from
> 28 Dec 2026 ([event-export.md](event-export.md), ar-ikhhnhaf).
> `ariesd` ships one sink, on the standard library: CloudEvents 1.0 in
> JSON, batched or structured, POSTed over HTTPS to one URL, with a
> header credential read from a 0600 file, a bounded queue that drops
> and counts, and a drain on close. It carries request, usage and
> log events best effort, as telemetry, with what a span may carry and
> no text, people as `telemetry.principals` sets them. Bus adapters
> live in `aries-relay`, a binary of its own in this repository as
> Sextant is (decision 98), which `aries` and `ariesd` do not link, with
> a `deps.allow` scope of its own; NATS and JetStream first, others on
> request. The relay reads each project's event log durably through a
> new op, `events` (a protocol change), with a visibility allowlist by
> op that fails closed, resuming from the last `seq` it delivered under
> the log's epoch, which a restore renews, and receives the sink's events for what no log holds.
> Client-side events are not exported for now. PR 614 is closed
> unmerged and its parts carried over by hand; the epic ar-ps5j3rn5 and
> its children are rescoped as event-export.md §8 says.

## 10. Questions for the maintainer

Each has a recommendation; the doc assumes it.

1. **Request and usage events** (§5.2): the sink alone, best effort?
   Recommended: yes.
2. **Client-side events** (§5.3): drop the slice for now? Recommended:
   yes.
3. **Names**: the binary `aries-relay`, the setting block `events:`,
   the types `aries.v1.request.completed`, `aries.v1.usage.recorded`
   and `aries.v1.log.event`, the op `events`, the instruments
   `aries.events.*`, the scope `relay`. Recommended: as proposed; each
   is kept once it ships.
4. **`log.event` in the sink** (§3.3's `kinds`): on by default, for a
   target such as Event Grid with no relay? Recommended: yes, marked
   best effort in the guide.
5. **`ArgSummary`** (§3.4): removed from the port, so no argument text
   is ever exported? Recommended: yes.
6. **Where the sink's caps live** (§3.3): `buffer`, `batch_events`,
   `batch_bytes` and `rate` as `events:` settings rather than
   `server.Limits` and `limits:`, which departs from rule 18's letter
   (each cap still has a default, a ceiling, a test and a row in the
   Limits table)? Recommended: yes, since no principal adds to them
   directly and they belong with the sink's other settings; the
   alternative is `limits: events_*` beside the others.
7. **The log's epoch** (§4.1): a per-schema epoch written at creation
   and by a new `ariesd control new-epoch` after a restore, with the
   relay refusing to move when the head is behind its cursor?
   Recommended: yes.
