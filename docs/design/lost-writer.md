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
connection until the keepalives start probing: it bounds data sent and
not acknowledged, which on an idle connection is only a probe. That is
why the session with 5000 ms and the kernel's 7200 s idle lived on.

### 2.2 What ariesd sets

On each connection it makes to Postgres, the pool's and the fence's,
ariesd sets on the backend:

| Setting | Value | |
|---|---|---|
| `tcp_keepalives_idle` | 60 s | |
| `tcp_keepalives_interval` | 10 s | |
| `tcp_keepalives_count` | 6 | A vanished ariesd's idle sessions end within 2 min of its last packet |
| `tcp_user_timeout` | the keepalive bound ariesd arrives at, at most 120000 ms | One with data unacknowledged ends within that time too, not the kernel's retransmission timeout (about 15 min). Not measured: see Q2 |

The keepalives are the values the guide recommends today, which kind
measured.

**`tcp_user_timeout` is never longer than the keepalives' bound.** On
Linux, a nonzero `TCP_USER_TIMEOUT` replaces the keepalive count: the
kernel ends the connection at the first probe past the timeout, and
counts probes only when the timeout is 0 (`tcp_keepalive_timer` in
`net/ipv4/tcp_timer.c`; tcp(7), `TCP_USER_TIMEOUT`). So 120 s set
beside an operator's shorter keepalives (10 s, 5 s, 3: about 25 s)
would lengthen them to about 120 s. ariesd therefore sets
`tcp_user_timeout` to the keepalive bound it arrives at (idle plus
interval times count, after shortening), capped at 120 s, and leaves a
nonzero one the session already has that is shorter. With ariesd's own
values the two agree at 120 s.

- **The pool's connections as well as the fence's.** A vanished pod's
  pool connections use `max_connections` until Postgres ends them. And
  one that was inside a write holds that write's transaction locks, the
  schema's barrier among them (§"The writer's lock" in fence.go), so the
  new ariesd's first write would wait on it. Setting them costs nothing
  more.
- **It shortens and never lengthens.** On each new connection, pgx's
  `AfterConnect` (`pgconn.Config`, which the fence's copy of the
  pool's config carries too, `store/db.go` and `fence.go`; pgxpool's
  own hook would not reach the fence) reads the four and then sets each
  that needs it, one `set_config` at a time, to the smaller of what the
  session already has and ariesd's value. A server whose operator set
  shorter keepalives keeps them. Where the count reads 0 over TCP
  (Postgres on Windows, §3.1), ariesd sets neither the count nor
  `tcp_user_timeout`, which would then be the only bound.
  Over TCP the keepalives read the kernel's values when Postgres's are
  0 (7200, 75 and 9 on Linux, §2.1), while `tcp_user_timeout` reads 0,
  which counts as none. Over a Unix socket all read zero and are left
  alone. One
  round trip per new connection: the pool's connections live for up to
  an hour.
- **The DSN overrides.** pgx passes a DSN's parameters that are not its
  own to Postgres as the session's settings. A DSN that sets any of the
  four is the operator's choice, and ariesd sets none of them. It counts
  when the DSN names one as a parameter (`?tcp_keepalives_idle=300`),
  or in its `options` (`-c tcp_keepalives_idle=300` or
  `--tcp_keepalives_idle=300`), or `PGOPTIONS` does, which pgx reads
  into `options`. `options` is matched as Postgres parses it: `-c name`
  with or without a space (`-ctcp_keepalives_idle=300`), `--name`, and
  a dash in the name read as an underscore (`--tcp-keepalives-idle=300`). That is the way to lengthen them, on a network whose
  pauses are longer than two minutes. A DSN that names only
  `tcp_user_timeout` leaves the keepalives at the kernel's, and §3's
  warning then says so. No `ariesd.yaml` setting is added. The four are
  not something a client can grow, so rule 18 does not ask for a
  `limits:` entry.
- **Nothing here fails a connection.** An error that `AfterConnect`
  returns closes the connection (pgconn), so it returns none for a
  refused setting: each `set_config` is sent on its own, and an error
  from one is dropped. The exception is a context canceled meanwhile,
  or a connection that closed (`IsClosed`): then it returns
  `ctx.Err()`, or the error, so that the pool is not handed a closed
  connection.
  §3's check then reports what the session has. A Postgres on a system
  without `TCP_KEEPIDLE` may refuse a value that is not zero, or log
  the failure to set the socket option and go on; which it does is to
  be read in Postgres's `src/backend/libpq/pqcomm.c` and tested in the
  code's pull request, and either way no connection is lost.

## 3. The check, and where it is shown

### 3.1 What is read, and when

When the fence connects, it reads on its own connection what the backend
has, in the statement that takes its own key:
`current_setting('tcp_keepalives_idle')`, `_interval`, `_count`, and
`tcp_user_timeout`. So they are read at start (the control store's lock
is the fence's first), and again at each reconnect, at no cost to a
write. The fence is what matters: its session is the one whose end
frees the schema. It keeps them apart from `f.mu`, in an atomic value
of their own, so that the status report never waits behind a
reconnect that holds the mutex.

The **bound** is how long Postgres keeps a vanished ariesd's idle
session, and so its writers' locks, by Linux's rule (§2.2): with
`tcp_user_timeout` 0, idle plus interval times count; with it set, the
timeout rounded up to the next probe, at least one interval past idle
(the first probe must be out): idle + interval × ceil(max(timeout −
idle, interval) / interval). So 60 s and 10 s with a timeout of 95 s
end at 100 s, and ariesd's own values at 120 s. On a server of another system it is computed the same way, as
an estimate. It is **unknown** where the keepalives cannot be read:
over a Unix socket all read 0, and nothing vanishes without the
server's kernel knowing, so there is none to report; over TCP, a count
of 0 (Postgres on Windows, which has no setting for it) gives no bound,
and the status report says unknown and the start warning does not
fire. There ariesd sets neither the count nor `tcp_user_timeout`
(§2.2), only the idle time and the interval.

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
  seconds and probes, `keepalive_user_timeout` in milliseconds, and
  `keepalive_bound` in seconds. No DSN, host, address or role.
- **Message**, a string literal, with the fix in it:

  ```
  Postgres keeps the session of an ariesd whose host vanished, with its writers' locks, for as long as its keepalives allow, over 10 minutes here, and no other ariesd can start meanwhile; fix: let ariesd's settings through (a DSN that sets any of them overrides all of ariesd's, and a pooler in between keeps its own), or set tcp_keepalives_idle 60, tcp_keepalives_interval 10 and tcp_keepalives_count 6 on the server (docs/server.md, A lost writer)
  ```

The threshold is a constant, not a setting. Ten minutes is past
Kubernetes's five before it evicts a pod of a lost node, and far short
of the two hours a default server gives.

### 3.3 In `aries admin status` and `ariesd status`

`proto.PostgresStatus` gains result fields, `omitempty`:
`keepalive_idle`, `keepalive_interval`, `keepalive_count`,
`keepalive_user_timeout` and `keepalive_bound`, set from the fence's
read when the link is TCP or TLS. The server reads them through a new
method of its `Postgres` interface (`internal/server/stores.go`), which
`*store.DB` satisfies and `fake_test.go`'s fake gains. Clients ignore result fields they do not know,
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

The fence looks the holder up at once, on its own connection, wherever
its try of a schema's lock is refused:

- in `take`, before it returns the `ServedError`;
- in `connect`, when it takes back, after a reconnect, the locks of the
  schemas it held, and one was taken meanwhile. It keeps the holder
  beside `f.lost`, and `verify` puts it on the `ServedError` it returns
  for that schema, which is the one a client's lost-lock refusal comes
  from (§4.3).

The query:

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
the refusal then says so, and to start again. A lookup that fails (the
connection dropped, a statement timeout) leaves the holder unknown: the
refusal is still a `ServedError`, with today's text and its fix, and
the recovery of §4.2 without the pid.

`ServedError` gains the holder (`Holder *LockHolder`) and the lock's key
halves, so each caller words it for its reader. Its `Error()` adds the
holder's pid, `application_name` and times to today's text, and never
its address: an `err.Error()` that finds its way into a `proto.Error`
one day cannot carry it to a client. `cmd/ariesd`'s formatting for the
operator adds the address (§4.4).

**The times.** pgx decodes a `timestamptz` into Go's local time zone, so
the code calls `.UTC()` on `backend_start` and `state_change` before it
prints them. The idle time is computed by Postgres, `now() -
state_change`. Nothing is written or compared by the store, so rule 19
does not apply, and the store's clock is not consulted.

**"Idle since" does not mean dead.** A live fence is idle nearly all
the time: its `state_change` moves only when it takes a lock or pings,
since writes check it from the pool's connections (fence.go). So a live
ariesd's fence can read idle for hours. The refusal says so beside the
time, so that an operator does not read it as a vanished one's.

### 4.2 The refusal to the operator

The operator's refusals are ariesd's at start (the control store,
`cmd/ariesd/control.go`; one project's store) and the operator's
commands (`openStore` in `cmd/ariesd/admin.go`, for `import-bd`). They
print the holder and the recovery. For the control store at start:

```
the control store aries_control is served by another session on this database, which holds its writer's lock: pid 4242 ("ariesd writer locks"), connected 2027-01-02 10:00:00 UTC, idle since 10:05:12 UTC (41m0s; a live ariesd's is idle too), from 10.0.3.7 as Postgres sees it; fix: if another ariesd serves control_schema aries_control, on this machine, another or another pod, stop it, or give this one a control_schema: of its own. If none does, the session is a vanished ariesd's, which Postgres ends when its keepalives find the peer gone: within 2m0s if that ariesd set them as this one does, and up to hours if it was of a release that set none. Not to wait: stop every ariesd serving control_schema aries_control (kubectl scale --replicas=0, or systemctl stop ariesd on each machine), confirm none runs, then end the one session that holds this lock: SELECT pg_terminate_backend(l.pid) FROM pg_locks l WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1 AND l.classid::bigint = 1234567890 AND l.objid::bigint = 987654321 AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database()); and start ariesd (docs/server.md, A lost writer)
```

- **The recovery ends the one session that holds the refused lock**,
  by the lock itself: the statement is printed with the key's two
  halves filled in, as Postgres shows them in `pg_locks`. Both are
  unsigned, since `classid` and `objid` are oids: the code computes
  them as `uint32(uint64(key) >> 32)` and `uint32(key)`, never from the
  signed key, so a negative key, or a low half of 2^31 or more, prints
  what `pg_locks` shows. It does not
  end every `ariesd writer locks` session of the database, as the
  guide's statement of PR 662 does: several servers of Aries may share
  one database, each with a `control_schema` of its own (docs/server.md,
  One writer for each project), and the refusal's own fix suggests
  one; ending by `application_name` would end their fences too.
  Only once nothing can be alive, never by an address: behind NAT, a
  node's masquerade or a managed service's gateway, `client_addr` is not
  the pod's, and the live ariesd's session may share it. The stale
  session holds every lock of the vanished ariesd, its projects' among
  them, so ending it frees them all.
- **"Stop ariesd everywhere"** means every ariesd of this server: those
  serving the same `control_schema`. Another server on the same
  database is left running. For a project's schema, refused to an
  operator's command, it is the ariesd serving the control store that
  names the project.
- **The bound shown is this ariesd's**, as its own sessions have it.
  What decides when Postgres ends the stale session is the holder's
  settings, which the refusal cannot read: so it says "if that ariesd
  set them as this one does". The first failover after an upgrade from
  a release that sets nothing still waits the server's bound, over two
  hours with Postgres's defaults (§7).
- **`import-bd`** keeps its fix, to stop ariesd, run the command and
  start it again, and gains the holder, so the operator sees it is the
  running ariesd.
- **Rule 11.** Every form keeps a fix, with the holder unknown too.

### 4.3 The refusal to a client, and the journal

A client's refusals, when a project's store is served elsewhere
(`servedElsewhere` in `internal/server/server.go`, and the lost lock in
`internal/server/errors.go`), go to any member of the project. They keep
today's text and fix (ask the operator, naming `ariesd writer locks`),
and add only the holder's pid and since when, which say nothing of the
network. The fix names docs/server.md, A lost writer. The daemon logs
the holder for the operator at warn, with the existing event of each
path, and three fields: `pid`, new, of kind `KindWord`; `since`, which
the clock's lines already have, of kind `KindWord`, the holder's
`backend_start`; and `client_addr`, new, of kind `KindLocal` (§4.4).
Each new field gets its entry in `internal/logs/schema.go` with its
kind (rule 2).

### 4.4 `client_addr`

Decided (Q3): `client_addr` and `client_port` appear only where the operator
reads them, as a clue that is labeled as Postgres's view ("as Postgres
sees it") and never as the key to end a session:

- in the start and command refusals of §4.2, on ariesd's stderr, which
  is the journal or the pod's log, added by `cmd/ariesd`'s formatting
  of the holder, never by `ServedError.Error()` (§4.1);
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

- **`internal/pgtest`** gains a server that also listens on TCP, on
  127.0.0.1, beside its Unix socket. Today it has no TCP port, and over
  a Unix socket the keepalives read zero.
  - **Its authentication.** pgtest runs `initdb -A trust`
    (`pgtest.go`), which on a loopback port would give every local user
    its superuser. The TCP server's `pg_hba.conf` keeps `trust` for the
    Unix socket, which is in a 0700 directory, and for TCP has one line,
    `host all aries 127.0.0.1/32 scram-sha-256`, so the superuser cannot
    sign in over TCP at all and the tests' role only with a password.
    The password is generated for each server, set with `ALTER ROLE`
    over the socket, and kept in a 0600 file in the server's directory,
    whose `passfile=` the test's DSN names.
  - **Its port.** The server is started on a port the test binary picks
    free, and started again on another if Postgres fails to bind it,
    since another process may take a port between the pick and the bind
    (as `clienttest.DeadPort` notes).
  - **Settings at start.** It takes server settings a test passes
    (`-c tcp_keepalives_idle=30`). No `ALTER SYSTEM`: the tests' role is
    locked down, as ariesd's is.
  - **Outside the pool.** A server with a TCP listener or settings of
    its own is not one of `pgtest.Pool`'s shared servers. A test starts
    it for itself through pgtest, which gives it the watcher every
    server has (it does not outlive a killed test binary) and stops it
    and removes its files in the test's cleanup. Few tests take one.
- **`internal/store`**, over TCP:
  - the fence's keepalives read 60, 10, 6 and 120000, and the bound
    120 s, against a server with the defaults;
  - a server started with 10, 5 and 3 keeps them, with
    `tcp_user_timeout` set to exactly 25000, and a bound of 25 s
    (never lengthens, §2.2);
  - a server with `tcp_user_timeout=60000` keeps it;
  - a DSN naming `tcp_keepalives_idle=300`, and one whose `options` set
    it, keep 300, and ariesd sets none;
  - a DSN naming only `tcp_user_timeout` keeps the kernel's keepalives,
    and the bound is over the threshold;
  - a pool connection has the same values as the fence;
  - over the Unix socket all read zero, and the bound is unknown;
  - a count of 0 over TCP gives an unknown bound, and ariesd sets
    neither the count nor `tcp_user_timeout` (pure functions, since no
    Linux server reads 0 there);
  - the bound, as a pure function, with the timeout 0, with it on a
    probe tick, and between ticks (60 s, 10 s and 95 s give 100 s);
  - the DSN override, as a pure function over parameters, `options`
    in each of Postgres's forms, and `PGOPTIONS`;
  - `AfterConnect` returns nothing for a refused setting, and the
    context's error when it is canceled.
- **`internal/store`**, the refusal:
  - a second DB refused a schema another holds gets a `ServedError`
    whose holder's pid is the first's fence's (from `pg_stat_activity`
    by `application_name`), with `backend_start` and `state_change` set
    and in UTC, and `client_addr` empty over the socket;
  - the key's halves, as a pure function: a negative key and one whose
    low half is 2^31 or more give the unsigned halves `pg_locks` shows
    (a schema's fixed key may not set either high bit);
  - the recovery statement names the lock's `classid` and `objid`,
    which match the row of `pg_locks` for the first's lock; ending the
    session it names frees the schema, and a third DB's fence on
    another control schema, in the same database, lives on;
  - no statement it prints names `application_name` or an address;
    `Error()` holds no address;
  - a holder that let go before the lookup yields the "start again"
    form, and a lookup that fails a `ServedError` with its fix;
  - after the fence's connection is ended and another DB takes the
    schema, the first's next write is refused with the holder, from
    `connect`'s lookup.
- **`cmd/ariesd`**: the start warning, as a pure function from the
  bound (under, at and over 10 minutes, and unknown); the control
  store's refusal text with a holder, with the address, and with the
  holder unknown; `internal/logs`' tests hold the new event and fields,
  and `TestNamesKept` the names.
- **`internal/statustext`**: golden lines for TCP under and over the
  threshold, TLS, an unknown bound, and the Unix socket unchanged.
- **`internal/server`**: the client's refusal holds the pid and no
  address; the status report carries the keepalives from the new
  method of `Postgres`, and does not wait while the fence reconnects
  (the fakes of `fake_test.go`, which gain the method).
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
  systemd's commands beside kubectl's, and its statement keyed to the
  one lock, as §4.2's, in place of the guide's by `application_name`,
  which would end another server's fences on a shared database).
  Managed services: the keepalives need nothing from the service; a
  pooler in session mode keeps its own, towards ariesd (§8). The Events
  table: `database.keepalives_long`. The Fields table: the five
  `keepalive_*`, `pid` and `client_addr`, and `since` as the holder's
  connection time. Troubleshooting:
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
nothing to do, with one caution the notes give: the first failover after
the upgrade is bounded by the old release's sessions, which set nothing,
so on a server with Postgres's defaults a lost host can still keep the
lock for over two hours until every ariesd has run the new release once.
The server settings, or the recovery, cover that window.

## 8. Known gaps

- **A pooler between ariesd and Postgres** (in session mode, as
  docs/server.md requires) puts the backend's socket towards the pooler,
  not ariesd. ariesd's settings then reach the backend but bound the
  pooler's sessions, and the pooler's own keepalives towards ariesd
  (PgBouncer's `tcp_keepalive`, `tcp_keepidle` and the rest) decide when
  a vanished ariesd is noticed. The check reads the backend's, so it
  may report a bound that does not hold. The docs say so.
  ariesd's settings go in `AfterConnect`'s `set_config`, not in the
  startup packet, so PgBouncer passes them in session mode: it refuses
  a startup parameter it does not track unless
  `ignore_startup_parameters` names it (PgBouncer's documentation,
  `ignore_startup_parameters`; not run). A DSN that names them puts them
  in the startup packet, where PgBouncer refuses the connection unless
  told to ignore them. In transaction mode, which docs/server.md already
  says ariesd does not support, a `set_config` lands on whichever server
  connection the pooler chose, and the check means nothing.
- **A managed service's proxy** that drops or pins settings: §3's read
  then shows what the backend has, and the warning fires.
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

Review of the agreed page (PR 663, 2 January 2027) refined 2 within its
intent: on Linux a nonzero `tcp_user_timeout` replaces the keepalive
count, so 120 s set beside shorter keepalives would lengthen them.
ariesd sets it to the keepalive bound it arrives at, at most 120 s, and
the bound follows Linux's rule (§2.2, §3.1). The maintainer confirmed
this refinement on 2 Jan 2027: `tcp_user_timeout` is the keepalive
bound, at most 120 s, and a shorter one the session has is kept. The
same review keyed the
recovery to the one lock, so that it ends no other server's fence on a
shared database (§4.2), and tightened the rest: the holder found on a
reconnect too (§4.1), the address kept out of `ServedError.Error()`
(§4.1, §4.4), the holder's bound told apart from this ariesd's (§4.2,
§7), pgtest's authentication on TCP (§5), the times in UTC, the DSN's
`options`, `AfterConnect` that fails no connection, the status report
that does not wait on the fence, and poolers (§2.2, §3, §8).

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
