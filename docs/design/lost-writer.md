# A lost writer: Postgres's keepalives, and the fence's refusal

Design, 2 January 2027, agreed by the maintainer, 2 Jan 2027, with the
four recommendations of [§10](#10-questions-for-the-maintainer)
(ar-gen3s3qp). Nothing in it is built.

## 1. The problem

ariesd holds each schema's writer's lock, a session advisory lock, on a
connection of its own, the fence (`internal/store/fence.go`), whose
`application_name` is `ariesd writer locks`. Postgres gives the lock up
when that session ends. When ariesd's host vanishes without a FIN or an
RST (a lost Kubernetes node, a powered-off VM, a cut network), nothing
ends the session but TCP's keepalive on Postgres's side.

PR 662 measured it on kind ([kubernetes.md §14](kubernetes.md#14-slices),
slice 2 part 3, As built). With Postgres's defaults, which are the
kernel's (idle 7200 s, interval 75 s, count 9), the stale session and its
lock stand for about 2 h 15 min, whether or not the node returns. Every
new ariesd is refused meanwhile:

```
the control store aries_control is served by another ariesd on this database; fix: stop that ariesd first, or give this one a control_schema: of its own
```

The refusal is right, since the fence is what keeps two from writing,
and its fix does not help, since no other ariesd runs. With
`tcp_keepalives_idle = 60`, `interval = 10` and `count = 6` on the
server, Postgres ended the session at 125 s and a new pod was ready at
358 s. The guide ([deploy/kubernetes.md, Postgres](../deploy/kubernetes.md#postgres))
now tells the operator to set those, and gives a safe recovery by hand.

This design does two things:

1. ariesd bounds the outage itself, by setting the keepalives on its own
   sessions (§2), and says so when it could not (§3).
2. The fence's refusal names the lock's holder and the safe recovery
   (§4).

## 2. ariesd sets the keepalives on its own sessions

### 2.1 Measured: which side's setting ends the session

A client setting cannot end a backend whose client is gone: the
backend's socket is on Postgres's machine, and only its options decide
when the kernel there gives up. There are two kinds of setting, and they
are easy to confuse:

- **libpq's and pgx's `keepalives`, `keepalives_idle`,
  `keepalives_interval`, `keepalives_count` and `tcp_user_timeout`**
  set the client's own socket. Postgres's documentation calls them
  "client-side TCP keepalives" (libpq, Parameter Key Words). They tell
  the client that the server is gone, not the other way round.
- **Postgres's settings `tcp_keepalives_idle`, `tcp_keepalives_interval`,
  `tcp_keepalives_count` and `tcp_user_timeout`** set the backend's
  socket, on the server (Postgres's documentation, Connection Settings).
  They are of context `user`: any role may set them for its own session,
  with `SET`, or in the startup packet's options, with nothing granted.
  Over a Unix-domain socket they are ignored and read as zero.

Measured on 2 January 2027, Postgres 18 on Linux over TCP loopback.
Four idle sessions, three of them as a role with no privileges. Each
client's packets were then dropped both ways with iptables, and the
client was killed, so no FIN or RST reached the server. The time is how
long each backend lived on:

| The session's settings | What it read | Backend ended |
|---|---|---|
| None | 7200, 75, 9 (the kernel's) | not within 40 s |
| libpq's client-side keepalives (3 s, 1 s, 3) and `tcp_user_timeout=5000` | 7200, 75, 9 | not within 40 s |
| `options=-c tcp_user_timeout=5000` alone | 7200, 75, 9; 5000 | not within 40 s |
| `options=-c tcp_keepalives_idle=3 -c tcp_keepalives_interval=1 -c tcp_keepalives_count=3` | 3, 1, 3 | at 6 s: `could not receive data from client: Connection timed out` |

So the session's own Postgres settings are what end it, at idle plus
interval times count. An unprivileged role can set them, and the server
needs no change. `tcp_user_timeout` does nothing for an idle
connection: it bounds only data sent and not acknowledged.

### 2.2 What ariesd sets

On each connection it makes to Postgres, the pool's and the fence's,
ariesd sets on the backend:

| Setting | Value | |
|---|---|---|
| `tcp_keepalives_idle` | 60 s | |
| `tcp_keepalives_interval` | 10 s | |
| `tcp_keepalives_count` | 6 | A vanished ariesd's idle sessions end within 2 min of its last packet |
| `tcp_user_timeout` | 120000 ms | One with data unacknowledged ends within 2 min too, not the kernel's retransmission timeout (about 15 min). Not measured: see Q2 |

These are the values the guide recommends today, which kind measured.

- **The pool's connections as well as the fence's.** A vanished pod's
  pool connections use `max_connections` until Postgres ends them. And
  one that was inside a write holds that write's transaction locks, the
  schema's barrier among them (§"The writer's lock" in fence.go), so the
  new ariesd's first write would wait on it. Setting them costs nothing
  more.
- **It shortens and never lengthens.** On each new connection, pgx's
  `AfterConnect` (`pgconn.Config`, which the fence's copy of the
  pool's config carries too, `store/db.go`) sends one statement that
  sets each to the smaller of what the session already has and ariesd's
  value. A server whose operator set shorter keepalives keeps them.
  Over TCP the keepalives read the kernel's values when Postgres's are
  0 (7200, 75 and 9 on Linux, §2.1), while `tcp_user_timeout` reads 0,
  which counts as none. Over a Unix socket all read zero and are left
  alone. One
  round trip per new connection: the pool's connections live for up to
  an hour.
- **The DSN overrides.** pgx passes a DSN's parameters that are not its
  own to Postgres as the session's settings. A DSN that names any of
  the four (`?tcp_keepalives_idle=300`) is the operator's choice, and
  ariesd sets none of them. That is the way to lengthen them, on a
  network whose pauses are longer than two minutes. No `ariesd.yaml`
  setting is added. The four are not something a client can grow, so
  rule 18 does not ask for a `limits:` entry.
- **A refusal is not fatal.** A Postgres on a system without
  `TCP_KEEPIDLE` refuses a value that is not zero. ariesd ignores that
  refusal, and §3's check then reports what the session has.

## 3. The check, and where it is shown

### 3.1 What is read, and when

When the fence connects, it reads on its own connection what the backend
has, in the statement that takes its own key:
`current_setting('tcp_keepalives_idle')`, `_interval`, `_count`, and
`tcp_user_timeout`. It keeps them with the connection. So they are read
at start (the control store's lock is the fence's first), and again at
each reconnect, at no cost to a write. The fence is what matters: its
session is the one whose end frees the schema.

The **bound** is idle plus interval times count: how long Postgres keeps
a vanished ariesd's idle session, and so its writers' locks. Over a Unix
socket all three read 0, and there is no bound to report: nothing
vanishes without the server's kernel knowing.

### 3.2 The warning at start

When the bound is over **10 minutes**, ariesd warns at start, once, after
it opens the control store (or, with one project, its store), beside
`database.tls_unverified` (`cmd/ariesd/main.go`, `warnUnverifiedTLS`).
It still starts: a managed service or a pooler may not let the settings
through, and refusing to start would turn a slow recovery into none.

- **Event** `database.keepalives_long`, at warn, in `internal/logs`'s
  list, and in its `testdata/names.golden` (rule 2, names kept from
  v0.5.0).
- **Fields**, all numbers, of kind `KindWord`, so they may be exported:
  `keepalive_idle`, `keepalive_interval` and `keepalive_count` in
  seconds and probes, and `keepalive_bound` in seconds. No DSN, host,
  address or role.
- **Message**, a string literal, with the fix in it:

  ```
  Postgres keeps the session of an ariesd whose host vanished, with its writers' locks, for up to the keepalives' idle plus interval times count, over 10 minutes here, and no other ariesd can start meanwhile; fix: let ariesd's settings through (a pooler in between keeps its own), or set tcp_keepalives_idle 60, tcp_keepalives_interval 10 and tcp_keepalives_count 6 on the server (docs/server.md, A lost writer)
  ```

The threshold is a constant, not a setting. Ten minutes is past
Kubernetes's five before it evicts a pod of a lost node, and far short
of the two hours a default server gives.

### 3.3 In `aries admin status` and `ariesd status`

`proto.PostgresStatus` gains result fields, `omitempty`:
`keepalive_idle`, `keepalive_interval`, `keepalive_count` and
`keepalive_bound`, in seconds and probes, set from the fence's read when
the link is TCP or TLS. Clients ignore result fields they do not know,
so this is no protocol change (rule 10); an older `aries` shows the
status as before. `internal/statustext` adds them to the `postgres`
line, and says it in capitals past the threshold, as it does for a
failed write of the keys file:

```
postgres 18.6, over TLS (X25519MLKEM768), a lost writer's locks outlive it by 2m0s: connections 14 of 100, …
postgres 18.6, over TCP without TLS, A LOST WRITER'S LOCKS OUTLIVE IT BY 2h15m0s (docs/server.md, A lost writer): connections …
```

Over a Unix socket the line is as it is today.

### 3.4 No metric

The bound is a setting read once per connection, not a measure of
anything that happens. The start warning and the status report say it
where an operator looks, and an instrument added now would be kept for
good (docs/server.md, Names that are kept). None is added.

## 4. The fence's refusal names the holder

### 4.1 Who holds the lock

When `fence.take` is refused, it looks the holder up at once, on the same
connection, before it returns the `ServedError`:

```sql
SELECT a.pid, a.application_name, a.usename, a.state,
       a.backend_start, a.state_change, now() - a.state_change,
       a.client_addr, a.client_port
  FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
 WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
   AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
   AND l.classid::bigint = (($1::bigint >> 32) & 4294967295)
   AND l.objid::bigint = ($1::bigint & 4294967295)
```

`$1` is the schema's `writerKey`. Postgres shows a lock on a bigint key
with its high half in `classid`, its low half in `objid` and `objsubid`
1 (Postgres's documentation, pg_locks). The lookup runs only on a
refusal, so its cost does not matter.

**What ariesd's role may see.** `pg_locks` is readable by every role.
`pg_stat_activity` shows every column of a session of the reader's own
role, and of another role's only `pid`, `application_name` and
`usename`, unless the reader has `pg_read_all_stats`. Checked on
Postgres 18 with the query above, against a lock held by the role
`aries`: as `aries`, every column; as another role, pid,
`ariesd writer locks` and `aries`, and `backend_start`, `state_change`
and `client_addr` null. The holder is ariesd's own role in every case
this design is for: another ariesd, a lost one, or `ariesd import-bd`.
A holder of another role is named by what is visible, with "its times
are that role's to see". ariesd's role needs nothing granted
(`store/account.go`).

A holder that let go between the refused try and the lookup has no row:
the refusal then says so, and to start again.

`ServedError` gains the holder (`Holder *LockHolder`), so each caller
words it for its reader. Its `Error()` adds the holder to today's text.

### 4.2 The refusal to the operator

The operator's refusals are ariesd's at start (the control store,
`cmd/ariesd/control.go`; one project's store) and the operator's
commands (`openStore` in `cmd/ariesd/admin.go`, for `import-bd`). They
print the holder and the recovery. For the control store at start:

```
the control store aries_control is served by another session on this database, which holds its writer's lock: pid 4242 ("ariesd writer locks"), connected 2027-01-02 10:00:00 UTC, idle since 10:05:12 UTC (41m0s), from 10.0.3.7 as Postgres sees it; fix: if another ariesd runs, on this machine, another or another pod, stop it, or give this one a control_schema: of its own. If none runs anywhere, the session is a vanished ariesd's, which Postgres ends within its keepalives (2m0s for this ariesd's sessions). Not to wait: stop ariesd everywhere (kubectl scale --replicas=0, or systemctl stop ariesd on each machine), confirm none runs, then in this database end every such session: SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = 'ariesd writer locks' AND datname = current_database(); and start ariesd (docs/server.md, A lost writer)
```

- **The recovery** is the guide's (PR 662): stop every ariesd, confirm
  none runs, end every `ariesd writer locks` session of this database,
  start again. It ends sessions by their `application_name`, and only
  once nothing can be alive, never by an address: behind NAT, a node's
  masquerade or a managed service's gateway, `client_addr` is not the
  pod's, and the live ariesd's session may share it.
- **`import-bd`** keeps its fix, to stop ariesd, run the command and
  start it again, and gains the holder, so the operator sees it is the
  running ariesd.
- **The times** are Postgres's, printed as it gives them in UTC (every
  session ariesd opens is in UTC, `store/db.go`), with the idle time
  computed by Postgres. Nothing is written or compared by the store, so
  rule 19 does not apply; the store's clock is not consulted.
- **Rule 11.** Every form keeps a fix.

### 4.3 The refusal to a client, and the journal

A client's refusals, when a project's store is served elsewhere
(`servedElsewhere` in `internal/server/server.go`, and the lost lock in
`internal/server/errors.go`), go to any member of the project. They keep
today's text and fix (ask the operator, naming `ariesd writer locks`),
and add only the holder's pid and since when, which say nothing of the
network. The fix names docs/server.md, A lost writer. The daemon logs
the holder for the operator at warn, with the existing event of each
path.

### 4.4 `client_addr`

Proposed: `client_addr` and `client_port` appear only where the operator
reads them, as a clue that is labeled as Postgres's view ("as Postgres
sees it") and never as the key to end a session:

- in the start and command refusals of §4.2, on ariesd's stderr, which
  is the journal or the pod's log;
- in the daemon's log line of §4.3 as a field `client_addr` of kind
  `KindLocal`, so it stays in the journal and is never exported (rule 2);
- never in a `proto.Error` to a client, never on a span, a metric or an
  exported record.

A Unix-socket holder reads as "over a local socket".

The alternative is to leave the address out everywhere. The pid and
`backend_start` identify the session without it. But on a node that was
lost, its address is what tells an operator which node the stale
session was from (PR 662 found two from the old pod's address). See Q3.

## 5. Tests

- **`internal/pgtest`** gains an option to listen on TCP, on 127.0.0.1,
  at a port the test binary chooses, beside its Unix socket. Today it has
  no TCP port, and over a Unix socket the keepalives read zero. It gains
  too the server settings a test passes at start (`-c`), so a test can
  run a server with shorter keepalives. No `ALTER SYSTEM`: the tests'
  role is locked down, as ariesd's is.
- **`internal/store`**, over TCP: the fence's keepalives read 60, 10, 6
  and 120000 against a server with the defaults; a server started with
  `tcp_keepalives_idle=30` keeps 30 (never lengthens); a DSN naming
  `tcp_keepalives_idle=300` keeps 300 and ariesd sets none; a pool
  connection has them too; over the Unix socket all read zero, and
  there is no bound.
- **`internal/store`**, the refusal: a second DB refused a schema another
  holds gets a `ServedError` whose holder's pid is the first's fence's
  (from `pg_stat_activity` by `application_name`), with its
  `backend_start` and `state_change` set, and `client_addr` empty over
  the socket; its text holds `pg_terminate_backend` with
  `application_name = 'ariesd writer locks'` and no statement that
  names an address. A holder that let go before the lookup yields the
  "start again" form.
- **`cmd/ariesd`**: the start warning, as a pure function from the
  bound (under, at and over 10 minutes, and zero), and the control
  store's refusal text with a holder; `internal/logs`' tests hold the
  new event and fields, and `TestNamesKept` the names.
- **`internal/statustext`**: golden lines for TCP under and over the
  threshold, TLS, and the Unix socket unchanged.
- **`internal/server`**: the client's refusal holds the pid and no
  address (the fakes of `fake_test.go`).
- **kind**: `kubernetes.yml`'s measure job runs today with Postgres's
  defaults and expects the stale session, then recovers by hand. With
  ariesd's settings, the defaults' run should recover by itself within
  the keepalive run's times (the old session ended near 125 s, a new
  pod ready near six minutes). The job then expects that, and keeps the
  recovery by hand for a case where the settings do not get through (a
  DSN that lengthens them).

What cannot run in CI: the vanishing client of §2.1 needs root for
iptables. The kind job is its end-to-end form.

## 6. Docs

- **docs/server.md**: a section "A lost writer", under One writer for
  each project: what happens when ariesd's host vanishes, what ariesd
  sets and how to override it, the start warning, the status line, and
  the recovery (moved from deploy/kubernetes.md's Postgres section, with
  systemd's commands beside kubectl's). Managed services: the keepalives
  need nothing from the service; a pooler in session mode keeps its own,
  towards ariesd. The Events table: `database.keepalives_long`. The
  Fields table: the four `keepalive_*` and `client_addr`. Troubleshooting:
  the control store's row gains the holder and the recovery. ariesd
  status: the line. No row in the Limits table, as no limit is added.
- **docs/deploy/kubernetes.md**, Postgres: ariesd sets the keepalives
  itself, so the server's settings are needed only where they do not get
  through; the recovery points to server.md's.
- **docs/design/kubernetes.md**, §2: "once Postgres notices" is now
  bounded by ariesd's own settings, with a link here.
- **plugins/aries-ops**, `references/database.md`: the recovery, citing
  server.md's new section (`scripts/opsskill_test.go` holds its
  citations).

## 7. Upgrades

If this lands in v0.14.0, the upgrade guide for v0.13.0
(`docs/upgrade-to-0.13.md`, ar-4zf7g3dh) says nothing of it. The release
after notes it: from that release ariesd sets Postgres's keepalives on
its own sessions, a DSN that names them overrides, and the server
settings the Kubernetes guide asked for become optional. An operator has
nothing to do.

## 8. Known gaps

- **A pooler between ariesd and Postgres** (in session mode, as
  docs/server.md requires) puts the backend's socket towards the pooler,
  not ariesd. ariesd's settings then reach the backend but bound the
  pooler's sessions, and the pooler's own keepalives towards ariesd
  (PgBouncer's `tcp_keepalive`, `tcp_keepidle` and the rest) decide when
  a vanished ariesd is noticed. The check reads the backend's, so it
  may report a bound that does not hold. The docs say so.
- **A managed service's proxy** that drops the startup options or pins
  settings: §3's read then shows what the backend has, and the warning
  fires.
- **A write in flight** when the host vanished holds its transaction's
  locks until its session ends too. §2 bounds it, with
  `tcp_user_timeout` where data was unacknowledged (Q2).

## 9. Slices

One pull request under ar-gen3s3qp, with both parts: the settings and
the check (§2, §3), and the refusal (§4), their tests and docs. Neither
changes the protocol, a migration or a dependency.

## 10. Questions for the maintainer

Answered by the maintainer on 2 January 2027: each as recommended. So
ariesd sets the keepalives and also warns (1); it sets
`tcp_user_timeout` to 120 s (2); `client_addr` appears in the
operator's refusals and the local journal alone, as a `KindLocal`
field, never exported or sent to a client (3); and the design is this
page of its own (4).

1. **ariesd sets the keepalives itself** (§2), shortening and never
   lengthening, with the DSN as the override and no new setting. The
   issue proposed a warning first and setting them "alternatively, or as
   well". Recommended: both, as here, since §2.1 shows a session can set
   them unprivileged and that they are what ends it.
2. **`tcp_user_timeout` too**, at 120 s? It bounds a session with data
   unacknowledged, which an idle fence does not have; §2.1 could not
   show it help. Its cost is that Postgres ends a session whose network
   stalls for over two minutes mid-send, which ariesd reconnects.
   Recommended: set it, as the guide already names it.
3. **`client_addr`** (§4.4): in the operator's refusals and the journal,
   labeled as Postgres's view, never to a client or in telemetry; or
   nowhere. Recommended: the operator's only.
4. **The page.** A design of its own, here, rather than a section of
   kubernetes.md: the problem holds for any host that vanishes, and the
   change is to the store, the status report and the log, not the chart.
   kubernetes.md §2 links here. Recommended: as is.
