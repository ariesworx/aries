# Kubernetes: ariesd, Sextant, workload sign-in from pods and the dispatcher

**Design, 31 December 2026, decided by the maintainer the same day
(ar-jf6gy642).** Slice 1 of the
epic ar-nf6h7kkv: how `ariesd` and the pieces of Aries that work beside
it run on Kubernetes. The epic's decisions, the maintainer's of 14
December 2026, bind it and are not argued again: a Helm chart at
`deploy/helm/aries` and no Kustomize base; Postgres external only, its
DSN from a Secret, the chart running no Postgres; Sextant, CI jobs and
agents in pods with a workload sign-in, and the dispatcher in scope
beside the server, which ships first and on its own. The maintainer
added on 31 December 2026 an evaluator's path that matches the Docker
quickstart (ar-6pq543gr): the chart on a local kind or k3d cluster in
one command (§11). It follows [pqc.md](pqc.md)'s decided defaults
(P-384 keys, hybrid key exchange, TLS 1.3 from R2, everything by 31
March 2027). §13 has the maintainer's decisions on its sixteen
questions, taken on 31 December 2026 with the goal of a quick, easy and
secure experience for developers and non-developers alike; the
sections say what each decided. Nothing in it is built: no chart, no
code. (2 January 2027: `ariesd probe`, `ariesd migrations --plan`,
`ariesd secrets copy` and slice 2's chart, a preview, shipped in
v0.13.0, as the As built notes say.)

Each fact about Kubernetes is from its documentation, and was not run
for this design; each fact about Aries cites the guide or the file it
is from. Where the two meet in a way that only a cluster can settle,
the text says so and the slice that settles it.

## Contents

1. [What there is today](#1-what-there-is-today)
2. [The server's shape: one writer, one replica](#2-the-servers-shape-one-writer-one-replica)
3. [Transports: HTTPS only](#3-transports-https-only)
4. [TLS](#4-tls)
5. [Probes, metrics and telemetry](#5-probes-metrics-and-telemetry)
6. [Files, Secrets and the data directory](#6-files-secrets-and-the-data-directory)
7. [The security context, and AppArmor's place](#7-the-security-context-and-apparmors-place)
8. [Upgrades and migrations](#8-upgrades-and-migrations)
9. [Sextant](#9-sextant)
10. [Workload sign-in from a pod](#10-workload-sign-in-from-a-pod)
11. [The evaluator's path: kind or k3d in one command](#11-the-evaluators-path-kind-or-k3d-in-one-command)
12. [CI jobs and agents in pods, and the dispatcher](#12-ci-jobs-and-agents-in-pods-and-the-dispatcher)
13. [Decisions (maintainer, 31 Dec 2026)](#13-decisions-maintainer-31-dec-2026)
14. [Slices](#14-slices)

## 1. What there is today

- **The production image** ([ariesd-image.md](../deploy/ariesd-image.md)):
  `ariesd` built `CGO_ENABLED=0` onto `scratch` with the CA
  certificates, for `linux/amd64` and `linux/arm64`, running as uid and
  gid 65532, with no shell and no sshd, `EXPOSE 8443`, `ENTRYPOINT
  ["/usr/local/bin/ariesd"]`, `CMD ["serve"]`. Under a read-only root
  the image's guide names `/run/aries` (the socket), `/var/lib/aries`
  (the stand-in key) and `/tmp` writable; in a pod the stand-in key
  comes from a Secret instead (§6), which leaves two. A release publishes it to GHCR; the package is
  not yet pullable without a token, so a chart pinned by digest waits
  for the next release, as the quickstart's plan does (2 January 2027:
  v0.13.0 is the first release to publish it).
- **HTTPS is a fresh server's transport**, SSH off by default
  ([server.md, The HTTPS listener](../server.md#the-https-listener)), with
  TLS by `acme`, `files` or `proxy`.
- **One writer per schema**: an advisory lock on a dedicated connection
  (`internal/store/fence.go`), so a second `ariesd` on the same control
  store refuses to start ([server.md, One writer for each
  project](../server.md#one-writer-for-each-project)).
- **The loopback listener** for `/metrics`, `/healthz` and `/readyz`,
  which refuses any address that is not loopback
  ([server.md, The listener](../server.md#the-listener-metrics-to-scrape-and-health)),
  and OTLP push from the standard `OTEL_*` variables.
- **Workload sign-in** for GitHub Actions, Google, Azure, GitLab and any
  `oidc` issuer (`internal/oidc/workload.go`), on a server of many
  projects over HTTPS. identity.md §7.2 lists a `kubernetes` kind as
  optional and outside v1.0.0's tested set, and decision 85 says "no
  Kubernetes in v1.0.0", which D7 revises for the kind; server.md says Kubernetes service account
  tokens are not a kind of 1.0.
- **`ariesd upgrade`** downloads, verifies and swaps the binary, takes a
  `pg_dump` before a release that migrates, and restarts a systemd unit
  ([server.md, Upgrades](../server.md#upgrades)). None of that is how a
  pod is upgraded (§8).
- **The dispatcher** (`internal/dispatch`, decision 96) is internal and
  experimental, runs on one developer's macOS or Linux machine, and is
  removed when Bearings' B0 takes the loop over.

## 2. The server's shape: one writer, one replica

`ariesd` is the only writer of each schema it serves, and a second
`ariesd` on the same control store refuses to start. So the chart runs
**one replica**, and the values schema holds `replicas` to 1: a second
replica is not a standby. It would fail at start, again and again, in
`CrashLoopBackOff`, and serve nothing.

- **A Deployment with the `Recreate` strategy**, as the epic says. A
  rolling update would start the new pod while the old one holds the
  lock; the new one fails until the old one stops, and Kubernetes reads
  its failure as a bad release. `Recreate` stops the old pod first.
  The cost is a gap in service at every upgrade, of the old pod's stop
  plus the new one's start and its migrations; clients queue writes in
  their outbox meanwhile (design §18.3), and `/readyz` keeps the Service
  from sending traffic before the store is open.
- **Not a StatefulSet.** A StatefulSet does not start a replacement
  until the old pod is known to be gone, which is the property one
  wants; but on a node that stops answering it waits until a person
  deletes the pod by force, so the server stays down. The fence already
  gives what that waiting would: a pod that Kubernetes started while
  the old one still runs on a lost node cannot write until Postgres has
  ended the old pod's lock connection. A Deployment therefore recovers
  by itself once Postgres notices, which a StatefulSet does not. How
  fast Postgres notices a connection whose peer vanished is its TCP
  keepalive's settings (`tcp_keepalives_idle` and the rest), which
  slice 2 measures on kind with the node's network cut.
- **What the second pod does**, whichever way it got there: the
  control store's lock refuses it at start, with the message server.md
  names, and its logs say so. A second release of the chart against the
  same database with another `control_schema` is a second server, as on
  a machine.
- **No PodDisruptionBudget by default.** One with `maxUnavailable: 0`
  on a single replica would block every node drain; one that allows the
  disruption only documents it. The chart offers neither and says why;
  the operator plans node maintenance as a server's downtime.
- **Stopping.** `ariesd` drains on SIGTERM, the event sink for at most
  `events.drain_timeout` (at most a minute) and telemetry's last export
  after it, so `terminationGracePeriodSeconds` defaults above both: 90
  seconds. systemd's notify socket is absent, which `internal/sdnotify`
  takes as a no-op.
- **The clock** is the node's. A pod rescheduled onto a node whose
  clock is behind the server's history by more than
  `clock_behind_tolerance` refuses to start under `clock_behind: stop`
  ([server.md, The server's clock](../server.md#the-servers-clock)),
  which is right, and shows as `CrashLoopBackOff` with the refusal in
  the log. The chart keeps `stop`, and its guide says to look at the
  node's time service first.
- **Sizing.** server.md's figures hold, less sshd's share: over HTTPS
  there is no `ariesd stdio` bridge per connection. The chart's default
  requests are small (64 MiB, 50m) with a memory limit of 512 MiB, and
  its guide points at [Sizing Postgres](../server.md#sizing-postgres) for
  the database's `max_connections`, which must leave room for
  `db_conns_per_server` and the writer-lock connection.

## 3. Transports: HTTPS only

The chart serves `transports: [https]` and nothing else, and its values
offer no SSH. sshd's forced command (`ariesd stdio` as the account's
command, a keys file sshd reads) supposes a machine with sshd, a home
directory and an account; a pod has none of them, and the image has no
sshd. Clients reach a pod over HTTPS as they reach any fresh server.
`keys_file`, `authorized_keys` and `bridge` stay at their defaults and
are never read with SSH off.

- **The port.** `ariesd` listens on `:8443` (the image's `EXPOSE`), and
  the Service maps 443 to it. A port below 1024 would need
  `CAP_NET_BIND_SERVICE`, which the security context drops (§7).
- **`public_urls`** is required in the values and has no default (rule
  1): it is what clients put in `server.url`, and what the key proof is
  bound to, never the request's `Host`.
- **The Service** is `ClusterIP` by default, with `LoadBalancer` as a
  value, and an Ingress only for `tls.mode: proxy` (§4).
- **The values** (D12): a few at the top, for what a first install
  needs (the host, which gives `public_urls`; the TLS mode and its
  Secret; the DSN's Secret and key; the admins), and a free-form
  `config:` passed to `ariesd.yaml` for every other setting, which
  `ariesd` checks at start with its own refusals and fixes, so that the
  chart and server.md's Settings table cannot drift. The chart owns
  `transports`, `https.listen`, `telemetry.listen`, `socket` and
  `control_schema`, and refuses them in `config:`.

## 4. TLS

Three ways, in the order the chart recommends them:

1. **`files`, from a Secret of type `kubernetes.io/tls`**, which
   cert-manager fills, or the operator does. `ariesd` reads the pair
   again at the first handshake after either file changes, with no
   restart ([server.md, Certificates](../server.md#certificates)), and a
   Secret mounted as a volume, not by `subPath`, is updated in place, so
   a renewal needs no restart. cert-manager's `Certificate` asks for
   `privateKey.algorithm: ECDSA` and `size: 384`, the interim P-384 that
   PQ-0 sets and PQ-9 puts in ACME's place. TLS ends at `ariesd`, so the key proof is bound
   to the TLS session as it is on a machine.
2. **TLS passthrough**: a load balancer or a Gateway's `TLSRoute`, or an
   Ingress controller's passthrough mode, that forwards TLS unopened to
   `ariesd` in `files` mode. To Aries this is the first way.
3. **`proxy`, behind an Ingress that ends TLS.** It works, with
   everything [Behind a proxy](../server.md#behind-a-proxy) says, and
   two things worse in a cluster:
   - **The key proof is not bound to the TLS session**, as behind any
     proxy.
   - **`trusted` cannot name the proxy alone.** An Ingress controller's
     pods have addresses from the pod network that change as they
     restart, so `trusted` names a CIDR, and any pod in it can claim to
     be the proxy. A NetworkPolicy that admits only the controller's
     pods to `ariesd`'s port is what makes the CIDR safe. Decided
     (14): the chart renders that policy with `proxy` and refuses to
     render `proxy` without it, unless a value turns the check off for a
     cluster that enforces no NetworkPolicy, with a warning in the
     notes.
   - **The per-address limits are the proxy's**, as server.md says;
     the chart's guide gives the ingress-nginx annotations that set the
     same limits as server.md's nginx block.
   - **The proxy's TLS is the one clients check.** `aries`, Sextant and
     aries-relay warn in R1, and from R2 refuse, a server that
     negotiates no hybrid key exchange (pqc.md §5.3, item 2), and behind
     an Ingress the server they handshake with is the Ingress. So from
     R2 the Ingress controller must offer `X25519MLKEM768`, or every
     client refuses it. `ariesd` itself builds no TLS in proxy mode, and
     refuses `key_exchange` there as a setting that cannot apply
     (pqc.md §5.3, item 1), so the chart sets neither `key_exchange`
     nor `min_version` with `proxy`; the controller's own configuration
     carries both.

**ACME is not offered.** Its cache must survive restarts, so it would
need a PersistentVolumeClaim; the ACME server must reach the pod's
port 443; and PQ-9 refuses ACME mode by default from R2, since
`autocert` makes P-256 certificate keys. cert-manager does the same job
with a P-384 key and is what a cluster already runs.

TLS 1.3 alone needs nothing new of the chart: `https.tls.min_version:
"1.3"` exists today ([server.md, The HTTPS listener](../server.md#the-https-listener)),
R2 makes it the default, and the chart passes it through with `files`.

## 5. Probes, metrics and telemetry

The loopback listener is the one place this design meets a rule of
Aries's head on. kubelet's `httpGet` probes connect to the pod's
address, never to its loopback, and Prometheus scrapes the pod's
address too; the listener refuses any address that is not loopback,
because it has no authentication
([security-model.md, The telemetry listener](../security-model.md#the-telemetry-listener)).
So neither can reach it as it is.

**Probes: an exec probe, by a new subcommand.** The image has no shell
and no `curl`, but it has `ariesd`. A subcommand, `ariesd probe live`
and `ariesd probe ready`, would GET `/healthz` or `/readyz` on the
loopback listener named by the config, print the answer's line and exit
0 on 200 and 1 otherwise. It runs inside the pod's network namespace,
where loopback is the listener's, so the listener stays loopback-only
and nothing new is exposed. The chart sets `telemetry.listen:
127.0.0.1:9464` always, and:

- **startup probe**: `ariesd probe live`, with a long budget
  (`failureThreshold` × `periodSeconds` of ten minutes by default), so
  that a start which migrates many projects is not killed; the listener
  starts before the database is opened, so `/healthz` answers at once.
- **liveness**: `ariesd probe live` every 20 seconds. It says only that
  the process answers: a running daemon that loses Postgres is alive,
  and is not restarted for Postgres's sake, since it outlives a restart
  of Postgres. At start it is otherwise: `serve` exits when it cannot
  open the store, so a pod started while Postgres is unreachable shows
  as `CrashLoopBackOff` with the error in its log, and recovers by
  itself once Postgres answers.
- **readiness**: `ariesd probe ready` every 10 seconds, so the Service
  sends nothing to a pod that is starting, stopping or cannot reach
  Postgres.

An exec probe starts a process each time; `ariesd`'s start is bounded
by `TestInitAllocations`, and one every ten seconds is little. A
gRPC or TCP probe would need a listener on the pod's address, which is
what this avoids. The alternative that needs no new code is `ariesd
status` over the status socket as the exec probe: it says the daemon
answers, but not `/readyz`'s reasons, and its exit status would have to
be held to readiness. Decided (1): `ariesd probe live|ready`, with §8's
migration plan the other new subcommand.

**As built (D1, 31 Dec 2026).** `ariesd probe live|ready [--config
FILE] [--timeout D]` (`cmd/ariesd/probe.go`) resolves the settings as
`serve` does and GETs `/healthz` or `/readyz` at `telemetry.listen`,
through no proxy and following no redirect, with one deadline over the
dial, the request and a body read capped at 256 bytes. It prints the
answer's first line, escaped to one line, and exits 0 on a 200 and 1
on anything else; no answer, nothing listening and no address set are
refusals with a `fix:` on stderr, and a signal's cancellation says only
that. `--timeout` is 800ms by default and at most a minute: it starts
once the process has read its settings, so it stays under kubelet's
default `timeoutSeconds` of 1s, and the chart sets `timeoutSeconds`
above it, or kubelet kills the probe before it says why. The paths are
a switch, not a package map, so it adds nothing to what initialization
allocates (`TestInitAllocations`; with `GODEBUG=inittrace=1`, `ariesd
stdio` prints no `init main` line). Tested against the daemon's own
handlers on a live listener, ready and not, a listener that accepts and
never answers (`clienttest.SilentPort`), headers sent and the body
stalled, a 302 to a 200 (exit 1, one request), a dead port, a
cancellation and an odd body.
On a machine with SSH on, the bridge's AppArmor profile reaches no
network, so the probe runs under `ariesd-admin`; no profile changed.

**Metrics: OTLP push by default.** `ariesd` already pushes metrics,
traces and log records over OTLP/HTTP from the `OTEL_*` variables
([server.md, Observability](../server.md#observability)); a cluster
usually runs a Collector. The chart sets those variables from values
and a token for a hosted backend from a Secret (`envFrom` a Secret's
keys, never in the values). For a Prometheus that only scrapes, there
were two ways; decided (2): OTLP push by default, and the Collector
sidecar, opt-in, pinned by the chart. The second is recorded as the way
not taken:

- **A Collector sidecar** in the pod, which reads the loopback listener
  (the pod's containers share its network namespace) and serves
  Prometheus on the pod's address, or pushes. Nothing in `ariesd`
  changes. It adds an image the chart pins (rule 4, the cooldown) and
  the operator's own scrape authentication is the Collector's.
- **A second, opt-in listener for `/metrics` alone** on the pod's
  address, held to a NetworkPolicy the chart renders, with `/healthz`
  and `/readyz` still loopback's. A product change to the rule that
  the listener is loopback-only, and to the security model's text.

**The data directory and the stand-in key** are §6's; `aries-relay`
for event export is out of this design's scope beyond the note that it
is a binary of its own and would take Sextant's shape (§9).

## 6. Files, Secrets and the data directory

| What | Where in the pod | From |
|---|---|---|
| `ariesd.yaml` | `/etc/aries/ariesd.yaml`, read-only | A ConfigMap the chart renders from values. It holds no secret, so its mode does not matter to `ariesd`'s check, which applies only to a config whose DSN holds a password |
| The DSN | `ARIESD_DSN` | A Secret the operator makes, `secretKeyRef`; never in the values or the ConfigMap. `--dsn` with a password is refused, and the chart never passes one on the command line (rule 2) |
| Or the password alone | `PGPASSWORD`, with a DSN that names none | A Secret, `secretKeyRef` |
| Postgres's CA, a client certificate | Files under `/etc/aries/pg`, named by `sslrootcert=`, `sslcert=`, `sslkey=` | A Secret volume |
| TLS pair (`files`) | `/etc/aries/tls/tls.crt`, `tls.key` | A `kubernetes.io/tls` Secret volume (§4) |
| The stand-in key | `/var/lib/aries/telemetry/principals.key` | A Secret (below) |
| The socket | `socket: /run/pod/aries/ariesd.sock`, in a directory `ariesd` makes | An `emptyDir` with `medium: Memory` at `/run/pod` |
| Temporary files | `/tmp` | An `emptyDir` |

Those are the two writable mounts; `/var/lib/aries` needs no write once
the stand-in key comes from a Secret.

**The socket's directory is one level below the mount.** An `emptyDir`
is mode 0777 and root's, and `ariesd` refuses a socket directory that
group or others may enter or another user owns
(`internal/server/listen.go`, with `peer_linux.go`). Mounted at
`/run/aries` it would be refused. Mounted at `/run/pod`, with the socket
at `/run/pod/aries/ariesd.sock`, `ariesd` makes `/run/pod/aries` itself,
0700 and its own, which passes. The Docker image passes today only
because `scripts/ariesd-image.sh` mounts a tmpfs with `uid=65532` and
`mode=0700`, which Kubernetes' `emptyDir` cannot ask for. §12's data
directory for `aries` takes the same shape.

**The DSN from a Secret.** `ARIESD_DSN` may carry a password: only a
DSN on the command line and a config file open to others are refused.
The Secret's key is the whole `postgres://` URL, so that a managed
service's parameters (`sslmode=verify-full`, which PQ-12 warns for in
R1 and requires of a TCP DSN in R3, and `sslrootcert=`) are the
operator's to write. The chart names the Secret and the key; it never
builds a DSN from parts.

**The stand-in key must outlive the pod.** `ariesd` makes
`telemetry.principals_key` at start when it is missing. On an
`emptyDir` every new pod would make a new key, and that key is also
what `record_machine: hash` makes a machine's stand-in with: a new key
makes every live claim and lock someone else's
([server.md, Settings](../server.md#settings), `record_machine`), and the
journal's `p_` handles change. So the chart mounts it from a Secret.
Decided (15): the operator's Secret, required, which `up.sh` (§11)
makes for an evaluator, and whose `kubectl create secret` command the
chart's install notes print, with a key made by `openssl rand`. A
Secret the chart makes itself with Helm's `lookup` was not taken:
`lookup` returns nothing under `helm template` and the GitOps tools
that render with it, so the key would be made again at every render,
which is the failure this is meant to prevent.

**A key that does not load fails quietly.** A stand-in key that cannot
be read or made does not stop `ariesd`: its journal writes
`unavailable` for every principal, and machines are recorded as under
`record_machine: off` ([server.md, Settings](../server.md#settings)).
So a pod that started has not shown its key loaded; slice 2's check is
the log and `ariesd status`, which say why, not the pod's readiness.

**Secret volumes fail every mode check as Aries stands.** Aries refuses
a secret's file that group or others may read (mode `& 0o077`): the
TLS key (`internal/server/tls.go`), the DSN's password file and client
key (`internal/server/dbfiles.go`), the stand-in key
(`internal/telemetry/people.go`), and on the client side `aries`'s key
file (`internal/client/conn.go`), as libpq does. A Secret volume gives
one of two outcomes, by Kubernetes' documented behavior, and neither
passes:

- **With `fsGroup`**, its files are made readable by that group, so
  each is group-readable and refused.
- **Without it**, they are root's, and a mode of 0400 or 0600 leaves
  them unreadable by uid 65532.

(The `..data` symlink a Secret volume is built of is harmless: the
checks `stat` through it.) The client's `.aries.yaml` has a rule of its
own: `aries` reads only one owned by its own user
(`internal/client/config.go`), so a ConfigMap's, which is root's, is
refused (§12).

Only the DSN's password escapes it today, by `ARIESD_DSN` or
`PGPASSWORD` from the environment. For the rest there were three ways.
**Decided (3): (a)**, so that no check changes; the DSN's password comes
from the environment, as (c) has it; and an agent pod's first step
copies `.aries.yaml` into the checkout as its own (§12). The chart's
init container runs the copy mode, and `ariesd`'s settings name the
copies (`https.tls.files`, `telemetry.principals_key`, the DSN's
`sslkey=`), not the Secret volumes. The ways:

- **(a) A copy at start**: a mode of `ariesd`'s own (the image has no
  `cp`) that an init container runs to copy each file from the Secret
  volume into a memory `emptyDir` at 0600 and its own, beneath a
  directory it makes 0700, as the socket's is.
- **(b) A narrower check**: take a file that is read-only to the
  process, owned by root and readable by the process's own group alone,
  as a Secret volume under `fsGroup` is. A product change to every
  check above, and to the security model's text.
- **(c) The environment** for what can be given that way. It covers the
  password and nothing that must be a file; the owner Kubernetes sets
  for a projected file applies to service account tokens, not to
  Secrets, so it is no way out for the TLS key.

Slice 2 still records `stat` on kind before anything else, to confirm
the two outcomes on the versions it runs.

**As built (D3, 31 Dec 2026).** `ariesd secrets copy --to DIR [--watch
D] SRC...` (`cmd/ariesd/secrets_copy.go`). The chart runs it twice from
the same image. First as an init container, which copies once and
finishes before ariesd starts. Then, with `--watch`, as a native
sidecar (an init container with `restartPolicy: Always`), because a
copy taken once would never see cert-manager's renewal; that was found
in review. The watch reads every source again each D (1s to 1h, 30s in
the chart; polling, so no inotify and no new dependency), and writes
a new pass when a source changed. DIR is laid out as kubelet lays out
a Secret volume: each pass's files, 0600, in a directory `..N` of their
own, `..data` a link to it swapped by one rename, and each name a link
through `..data`, which ariesd's checks follow. A pass that a kubelet
update crossed between two reads (the sources' `..data` links read
before and after differ) is dropped, so a certificate is never copied
with another's key; review found that copying file by file could, which
would log `tls.cert_reload_failed` and fire its alert on a healthy
renewal. ariesd then reads the pair again at the next handshake, so
§4's renewal with no restart holds; kind.sh checks it by a handshake
through the Service. A pass that fails is one fixed line on stderr
(`copy failed; will retry`) and is tried again: one that fails before
the swap leaves the last pass current, and the swap is the only step
that changes what a reader sees. A run beside copies of the same
sources writes no pass, so the sidecar's first pass after the init
copy is no false renewal, and the pass before the current one is kept
until the next, for a reader that went through `..data` just before a
swap. It ends cleanly on SIGTERM. Each source is read through an `os.Root` of its
own directory and stat'ed before it is opened, so kubelet's `..data`
links resolve, and a link out of the volume, a FIFO, a file that is not
regular and an unreadable file are each refused with their own fix.

## 7. The security context, and AppArmor's place

The pod meets the Pod Security Standards' `restricted` profile:

```yaml
securityContext:              # the pod's
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532              # subject to §6's check on modes
  seccompProfile: {type: RuntimeDefault}
containers:
  - securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities: {drop: [ALL]}
      appArmorProfile: {type: RuntimeDefault}   # or Localhost, below
automountServiceAccountToken: false             # ariesd calls no API
```

**What AppArmor's profiles were for, and what does it here.** The
profiles in `deploy/apparmor` confine `ariesd` on a machine where it
shares a kernel and a file system with sshd, Postgres and the
operator's shell: which paths it reads and writes, which programs it
runs (`pg_dump`, `pg_restore` for upgrade), and which sockets. In a pod
most of that is the container's: its own file system, read-only but
for two mounts, no other program in the image, no capability, and a
seccomp filter. What AppArmor would add is a second check on the
mounts and on the network. So the chart uses `RuntimeDefault`, which
the container runtime's own profile gives where the nodes run
AppArmor, and offers `Localhost` with a profile name for an operator
whose nodes have a profile loaded. The chart loads no profile onto
nodes: that is node administration, and a DaemonSet that writes into
the host's `/etc/apparmor.d` would need privileges the chart refuses
to ask for. Decided (4): no container variant of `ariesd`'s profile in
`deploy/apparmor` until an operator asks for one; the image's paths
would make it close to a machine's (`/usr/local/bin/ariesd`,
`/etc/aries`, `/var/lib/aries`), less the socket's, which moves (§6).

SELinux nodes: server.md says SELinux is not supported on machines yet;
in a pod, the container runtime's default type applies, and the chart
sets no `seLinuxOptions`. Nothing here has been run on such nodes.

## 8. Upgrades and migrations

`ariesd upgrade` is for a machine: it swaps a binary and restarts a
systemd unit. In a cluster the image is the release, and an upgrade is
`helm upgrade` with a new digest; the new pod runs the release's
migrations at start, in one transaction each, and an older `ariesd`
refuses a schema a newer one migrated (`ErrSchemaTooNew`). What carries
over from `ariesd upgrade` is its rule: **no release that migrates is
installed without a fresh dump.** The steps it takes in order, and
what each becomes:

| `ariesd upgrade` | In the chart |
|---|---|
| 1. Download and verify the release | The image by digest. Its provenance is attested ([ariesd-image.md](../deploy/ariesd-image.md)); the chart's guide gives the `gh attestation verify` line. Verifying in the cluster (an admission policy) is the operator's |
| 2. Check the clock against history | The new pod's own start does it; a refusal is `CrashLoopBackOff` with the reason (§2) |
| 3. List the release's migrations, dump if any | A `pre-upgrade` hook Job (below) |
| 4. Swap and restart | `Recreate` (§2) |
| 5. Health check; `--rollback` on failure | `helm upgrade --wait` on readiness; `helm rollback` swaps the image back, which works only while no migration ran. After one ran, the way back is the dump: restore it, then roll back ([server.md, Restore](../server.md#restore)) |

**The pre-upgrade Job** runs the new image with the old pod still up,
and needs two things the image lacks today:

- **A plan from the binary in hand.** `ariesd migrations` lists what a
  release carries, and `upgrade --check` compares that with the
  database, but only after downloading a release. A flag or subcommand
  that compares the running binary's migrations with the database's
  (read only, beside the daemon, as `upgrade`'s check already is)
  and says by its exit status whether any are to run, printing them,
  would let the Job decide. A product change, decided with `ariesd
  probe` (1).
- **`pg_dump`.** The image is `scratch`, and `upgrade` takes its dump
  with the `pg_dump` of the server's major version. The Job's second
  container would be the official `postgres` image, pinned by digest
  as the Docker test server's is (`deploy/docker/compose.yaml`, held to
  `version.PostgresMajor` by a test in `scripts`), writing the dump in
  custom format to a PersistentVolumeClaim the operator names, mode
  0600, and checking it with `pg_restore --list`. Its DSN is
  `ariesd`'s, held to `sslmode=verify-full` over TCP as `ariesd`'s is
  (PQ-12), with the CA mounted for `sslrootcert=`. Or the operator's
  managed service takes a snapshot, and the Job only checks that a
  value says one was taken within the hour, as `--dump FILE` does.

**As built (D1, 31 Dec 2026).** The plan is a flag of the existing
command, `ariesd migrations --plan [--json] [--config FILE] [--dsn
DSN]` (`cmd/ariesd/migrations_plan.go`); plain `ariesd migrations`,
which `upgrade` runs in a staged release, is unchanged. It reads what
`status --schema` and `upgrade`'s plan read (`readSchemas`: the control
store's table and every active or archived project's, without opening
the control store), compares them with this binary's migrations by
`schemasDoc`, and exits 0 with nothing to run, 10 with migrations to
run (printed by schema: take a dump), 11 when a schema is newer than
the binary (`ErrSchemaTooNew` at its start), on stderr with a fix, and
1 when the database cannot be read. `--json` is `status --schema
--json`'s document with `plan`: `none`, `migrate` or `newer`, and with
`newer` a `fix`, so that a Job that reads only the document sees it.
Tested on a server of many projects with its daemon open: migrated,
the project's schema a migration behind, and the control store's a
migration ahead, the recorded migrations unchanged by each run; an
archived project's schema a migration behind (10); a server of one
project, migrated and behind; and an unreachable database with `--json`
(`{"error": …}`, exit 1).

Decided (5): the PVC dump by default, the managed snapshot as an
option, and the upgrade refused with neither, as `ariesd upgrade`
refuses. `up.sh` turns the PVC on for an evaluator (§11), so the first
upgrade of an evaluation takes its dump like any other.

**The protocol.** A release that changes it still accepts the version
before it, so the order of server-then-clients holds in a cluster as on
a machine: the chart first, then `aries upgrade` on people's machines,
then agents restarted. A CI job's or an agent pod's image is upgraded
after the server's (§12).

## 9. Sextant

Sextant is a binary of its own (decision 98), reads Aries through its
public API, and needs no database. In the chart it is optional and off
by default (the epic's slice 3):

- **Its own Deployment**, one replica, `Recreate` for no reason of a
  lock (it holds none) but because two would export each project's
  figures twice. Its `sextant.yaml` from a ConfigMap; its data
  directory (the sign-in, 0700) a directory it makes below an
  `emptyDir`, as `ariesd`'s socket is (§6), since a new pod signs in
  again.
- **Its image** does not exist: the release publishes `ariesd`'s alone.
  Decided (6): a Sextant image, built as `ariesd`'s is (static,
  `scratch`, 65532), is published with each release, from slice 3,
  with its own entry in the release's publishing (the maintainer's
  workflow, rule 3) and in `deps.allow` if it takes any new base.
- **Its sign-in**: a key from a Secret (`key:`, copied as §6 decides),
  or a workload sign-in of the `kubernetes` kind (§10). Its projected
  mode suits Sextant, which signs in again: kubelet's refreshed token,
  or one token exchanged again within `workload_projected_exchanges_per_token`;
  the TokenRequest opt-in suits it best, a fresh token bound to its key
  at each sign-in. `gitlab` and `oidc` are refused for Sextant for the
  reason server.md gives: their token is spent once.
- **Its listener** is loopback-only like `ariesd`'s, so §5's answer
  applies to it too: an exec probe (Sextant would need the same `probe`
  subcommand) and OTLP push, with the same opt-in Collector sidecar
  for a cluster that scrapes (D2).
- **In the same cluster as the server**, it reaches `ariesd` by the
  Service's in-cluster name only if `public_urls` names that URL too,
  since a key proof and a sign-in are bound to a configured URL.
  Simplest is to reach the server by its public URL; the chart's guide
  says so, and `public_urls` may list both.

## 10. Workload sign-in from a pod

A pod signs in as a service principal with its Kubernetes service
account's token, as a GitHub Actions job does with GitHub's. identity.md
§7.2 sketched the kind; this section designs it.

**The token.** Kubernetes gives a pod two ways to a token for its
service account:

- **A projected volume** (`serviceAccountToken` with an `audience` and
  `expirationSeconds`, at least 600), written by kubelet and replaced
  before it ends, at 80% of its life or after 24 hours. Its audience is
  fixed in the pod's spec, so it can name no DPoP key; its `iat` may be
  minutes old when read; and it is the same token until kubelet
  replaces it.
- **The TokenRequest API** (`POST
  /api/v1/namespaces/NS/serviceaccounts/NAME/token`), which mints a
  token of the audience and life the caller asks, if RBAC lets it
  `create` the subresource `serviceaccounts/token` for that account.

Aries's exchange wants three things of a token: an audience bound to
the job's key where the platform lets the job choose it
(`AUDIENCE/n/THUMBPRINT`), an `iat` within `fresh` (2 minutes by
default, 10 at most), and a token spent once. The projected volume
meets none of them; TokenRequest meets all three, at the price of a
Role. **Decided (16):** the projected token is the default, with no
Role, and TokenRequest is an opt-in value. The trade-off, stated: by
default a sign-in's token is bound to the service account, not to the
job's key. So the kind `kubernetes` has two modes, chosen by the pod,
under one provider:

- **By default, the projected token.** The pod mounts a projected
  `serviceAccountToken` whose `audience` is `ariesd`'s URL (`workload:
  audience`, the first of `public_urls` by default) and whose
  `expirationSeconds` is the shortest Kubernetes allows, 600; kubelet
  refreshes it. `aries login --workload kubernetes` reads it from its
  path (`ARIES_WORKLOAD_TOKEN_FILE`, with the chart's and the example's
  default) and exchanges it, with a DPoP proof by the key it makes, as
  every kind does. No API token is mounted and no Role is needed.
- **Opt-in, TokenRequest bound to the key.** With the value on, the pod
  also has an API token mounted and a Role allowing `create` on
  `serviceaccounts/token` with `resourceNames` its own name, so it
  mints tokens for itself alone. `aries` asks TokenRequest for a token
  with the audience `AUDIENCE/n/THUMBPRINT`, bound to its own pod
  (`boundObjectRef` naming the pod, from the downward API), of the
  shortest life, and exchanges it at once: a token that is fresh,
  spent once and good for nothing without the job's key, as GitHub's
  and Google's are. It reaches the API server at
  `KUBERNETES_SERVICE_HOST` and `KUBERNETES_SERVICE_PORT`, checked
  against the cluster's CA at
  `/var/run/secrets/kubernetes.io/serviceaccount/ca.crt`, on the
  standard library: one HTTPS POST, no client library. What the Role
  gives besides, documented with it: Kubernetes does not limit the
  audience the pod asks for, so the pod can mint tokens for any other
  relying party that trusts the same cluster's issuer for that service
  account. The server tells the two modes apart by the token's
  audience: the bare audience is the projected token's, and
  `AUDIENCE/n/THUMBPRINT` with the proof's key is the bound one's. A
  provider may refuse the projected mode (`bound_only: true`), for an
  operator who has given every pod the Role.

**How the server checks a projected token, which no key binds.** The
rules for a token bound to no key (`gitlab`, `oidc`) are that its `iat`
is within `fresh`, that it is issued after the server started, and that
it is spent once. Those break a projected token: kubelet hands the same
token to a pod for up to 80% of its life, so a pod that restarts, or
Sextant signing in again, presents a token already spent and, after two
minutes, too old; this is why the `oidc` kind cannot serve pods (D7).
The `kubernetes` kind's projected mode replaces them, *as this design
proposes for slice 4's review*:

- **Life, not age.** In place of `fresh`, the token's whole life
  (`exp - iat`) must be at most `workload: projected_max_life` (default
  1h, 10m to 24h), and it must be unexpired past the skew. A projected
  token of 600 seconds is good for at most ten minutes from its issue,
  whenever in that window it is read.
- **Bound to a pod.** The token must carry `kubernetes.io.pod.uid`: a
  kubelet-projected token is bound to its pod, and Kubernetes revokes
  it when the pod is deleted, though `ariesd` verifies offline and does
  not see that. A token with no pod claim (a TokenRequest made without
  `boundObjectRef`) is refused in this mode.
- **Exchanged more than once, a bounded number of times.** One token
  may be exchanged again, each time for a sign-in bound to the DPoP key
  of that exchange, up to `workload_projected_exchanges_per_token`
  (default 4), a new cap with its row in server.md's Limits (rule 18);
  past it, `busy` with the fix to wait for kubelet's next token. The
  count is kept by a hash of the token, in memory, for its life; a
  restart of `ariesd` resets it, which the limit's row says. Each
  exchange's `signin.grant` records the pod's uid and name and the
  count, so a token exchanged from two pods' worth of keys is visible
  in the audit stream.
- **What that leaves open.** Anyone who reads the token from the pod's
  file system, within its life, can exchange it from anywhere for a
  sign-in of the service's scope, `ci`, up to the cap. That is what
  "bound to the service account, not to the key" means, and why the
  opt-in exists. A rule's claims narrow who may (the namespace and the
  service account's uid always; the pod's name, never stable, cannot),
  the short life bounds when, and the sign-in itself, once exchanged,
  is bound to its own key like any other.
- **Its claims**, from Kubernetes' documentation of bound tokens: `iss`
  the cluster's issuer, `sub` `system:serviceaccount:NS:NAME`, and a
  nested `kubernetes.io` with `namespace`, `serviceaccount.name` and
  `.uid`, and `pod.name` and `.uid` when the token is bound to a pod.
  The required claims, which every rule pins, are identity.md's:
  `kubernetes.io.namespace` and `kubernetes.io.serviceaccount.uid` (a
  service account deleted and made again has a new uid, so a rule does
  not follow a name). The launch claims, which a sign-in's event
  records: `kubernetes.io.pod.name`, `kubernetes.io.pod.uid` and
  `kubernetes.io.node.name` where present. `oidc.FlatClaims` already
  reads nested claims by their dotted path.
- **The issuer, and its keys.** A provider names the cluster's issuer
  (`--service-account-issuer`). Managed clusters publish theirs on a
  public URL with discovery; there `discovery` works as for any
  provider. A cluster whose issuer is only inside it
  (`https://kubernetes.default.svc.cluster.local` on kind) serves
  discovery and keys at the API server, which by default answers them
  to authenticated service accounts only. For `ariesd` in the same
  cluster, or outside it, the provider then reads `jwks_file`, the
  output of `kubectl get --raw /openid/v1/jwks` put in a ConfigMap, with
  `discovery: static`, and the operator refreshes it when the cluster
  rotates its signing key. Fetching with `ariesd`'s own service account
  token is possible and is not proposed: it would give `ariesd` an API
  credential it otherwise does not need (§7).
- **Several clusters** are several providers, each of its issuer: a
  service account's uid is unique within one cluster only, as a
  repository's id is within one GitHub instance.
- **Signatures.** Kubernetes signs these tokens with the API server's
  service account key, RS256 by default and ES256 where the operator
  gave it an EC key. `internal/jose` verifies both. RS256 stands as it
  does for every provider: pqc.md keeps accepting it, which NIST allows
  through 2028 (pqc.md §5.3, §5.4). A cluster that signs with ES256
  falls under PQ-5 as any provider does: refused with the rest from 31
  March 2027, and named to the operator in R1.
- **Not the `oidc` kind in the meantime.** The `oidc` kind would take a
  projected token from `ARIES_WORKLOAD_TOKEN` with `required:
  [kubernetes.io.namespace, kubernetes.io.serviceaccount.uid]`, but it
  holds the token to `fresh`, to the server's start and to one
  exchange, so a pod that restarts within the token's life cannot sign
  in again. D7 builds the `kubernetes` kind for that reason, as
  slice 4, right after the server; the chart's guide does not offer the
  `oidc` route.

**Whether it is a protocol change.** A new kind is a value of the
`workload:` settings, of `/.well-known/aries`'s list of kinds, and of
`aries login --workload`; the exchange at `/oauth/token` and its
arguments do not change. Slice 4 checks that against rule 10 and
`internal/proto` before it is built. Decision 85's "no Kubernetes in
v1.0.0" is revised for this kind by D7, and decision 85
carries a dated note saying so ([aries.md §14](aries.md#14-decisions)).

## 11. The evaluator's path: kind or k3d in one command

The maintainer's addition: the chart on a local cluster in one command,
with no manual key or certificate step, ending with an `aries` setup
ready to paste, as the Docker quickstart (ar-6pq543gr) does for
compose. Since the chart runs no Postgres, the evaluator's Postgres
comes from a separate example, never the chart's default.

**One script, `deploy/helm/aries/examples/kind/up.sh`** (POSIX shell,
checked by shellcheck like the rest), with `down.sh` beside it, needing `kind`
or `k3d`, `kubectl`, `helm`, `openssl` and `ssh-keygen`, each checked
first with the fix for a missing one:

1. **The cluster.** A kind cluster of its own name (`aries-eval`), with
   a port mapping to the host's loopback, or the current k3d context if
   `--k3d` is given. It never touches another cluster: it refuses a
   context it did not make unless told its name.
2. **A throwaway Postgres**, from `examples/kind/postgres.yaml`: the
   official image pinned by digest at `version.PostgresMajor`, as the
   Docker test server pins it, one pod on an `emptyDir`, the superuser's
   and `aries`'s passwords generated into Secrets, the role and
   database made as server.md's step 2 makes them (the same SQL, held
   to the guide by a test as `install-server.sh`'s is). It serves TLS
   with a certificate from step 3's test CA, and `ariesd`'s DSN is
   `sslmode=verify-full` with `sslrootcert=` that CA, since a TCP DSN
   without it is warned in R1 and refused from R3 (PQ-12); the
   pre-upgrade Job's `pg_dump` uses the same (§8). Lost with the
   cluster, and named a fixture in every comment, as `deploy/docker`
   is. Step 3 therefore runs first.
3. **The certificate.** A test CA and a server certificate for
   `localhost`, both P-384 (PQ-0, PQ-9), made by `openssl` into a
   directory under the user's data directory, mode 0700, and loaded as
   a `kubernetes.io/tls` Secret; the CA's file is what `server.ca`
   names. As the Docker entrypoint does, with the curve raised.
4. **The first admin's key.** The evaluator's own P-384 key, made with
   `ssh-keygen -t ecdsa -b 384` in that directory if none is given;
   its public half into a Secret as an `authorized_keys` line, and a Job
   that runs `ariesd control init --authorized-keys` with it and adopts
   the first project, **before** the chart is installed. It cannot be a
   `post-install` hook: `serve` refuses a control store with no active
   project (`cmd/ariesd/main.go`), so the pod is never ready,
   `helm install --wait` never returns, and the hook never runs.
   Decided (13): the chart serves many projects only (`control_schema`
   set, which workload sign-in needs), and runs `control init` as a
   `pre-install` hook Job, ordered after the Secrets it reads by a hook
   weight, once and safe to rerun; the example's script uses it.
5. **The stand-in key and the dump's volume.** The script makes the
   stand-in key's Secret (D15) with `openssl rand`, and turns on
   the pre-upgrade dump's PersistentVolumeClaim (D5) with the
   cluster's default storage class.
6. **The chart**, from the checkout, with `examples/kind/values.yaml`:
   `files` TLS from step 3's Secret, `public_urls:
   [https://localhost:8443]`, the DSN Secret of step 2, and the image.
   Until the image can be pulled anonymously, the script builds it with
   `scripts/ariesd-image.sh build` and loads it into the cluster (`kind
   load docker-image`); after the next release, the values pin its
   digest and the build step goes, as the quickstart's plan has it.
   (2 January 2027: v0.13.0 releases the image; the digest pin follows
   the tag.)
7. **Wait and print.** `helm install --wait` on readiness, then the
   `.aries.yaml` to paste (`server.url`, `server.ca`, the project, the
   key's path) and the `aries setup claude-code` line, as the
   quickstart ends.

**CI.** Slice 2's kind job runs the same script, with `--yes` and no
prompt, and then a smoke over HTTPS, so the evaluator's path is the
tested path, not a second one. It needs Docker on the runner and no
live cloud, and its Actions are pinned by commit (rule 4).

**Where it lives, and how the chart is published.** Decided (8): the
Postgres example lives beside the chart, at
`deploy/helm/aries/examples/kind/`, with the script. Decided (9): the
chart is used from the repository at a tag, and is also published as an
OCI artifact in GHCR, signed and pinned by digest as the image is, from
the release that makes the image public; the evaluator's script then
installs the published chart by digest, as it pins the image. Any
change to the release workflow for it is the maintainer's (rule 3).

## 12. CI jobs and agents in pods, and the dispatcher

**A CI job or an agent in a pod** (the epic's slice 5) runs `aries`
from an image that has it, signs in by §10 and works as in any CI job
([ci.md](../ci.md)). What a pod changes:

- **`ARIES_SESSION`, for CI Jobs only**: set per Job, from the Job's
  name or the pod's uid through the downward API, so that two pods of
  one principal are two sessions. It wins over every other source of a
  session id (`internal/client/session_identity.go`), a harness's
  included, so an agent pod never sets it: the harness's own id is its
  session, and the refusal's fix says to leave that as the harness set
  it. The fallbacks, for a pod with neither `ARIES_SESSION` nor a
  harness's id: `CI=true` gives the session `ci`, and without it the
  session is `cli`. `cli` is refused under an agent harness, known by
  its variables or by an ancestor process; `ci` is refused under a
  strong harness signal unless `CI=true` is set, so a CI Job sets
  `CI=true` whether or not it runs a harness. A pod's host name is its own and random, so under
  `record_machine: hash` each pod is a new machine, which is what one
  wants of jobs that do not share work.
- **`ARIES_DATA_DIR` one level below an `emptyDir`**, as `ariesd`'s
  socket is (§6): `aries` refuses a data directory that is not its own
  and 0700 (`internal/offline`), and an `emptyDir` is root's and 0777,
  so the mount is at, say, `/run/pod` and `ARIES_DATA_DIR` names
  `/run/pod/aries`, which `aries` makes. It holds the sign-in, the
  outbox and the cache. The outbox on an `emptyDir` dies with
  the pod, so a write queued and not yet replayed is lost; a Job sets
  `ARIES_NO_QUEUE=1` and fails loudly instead, and an agent pod that
  must survive the server's absence puts the data directory on a
  PersistentVolumeClaim of its own. The example takes `ARIES_NO_QUEUE`.
- **An agent harness in a pod** (Claude Code headless) needs what
  setup.md lists for a cloud environment: `aries` on `PATH`, a
  `.aries.yaml`, the MCP entry, the hooks and the guard. `aries` reads
  only a `.aries.yaml` its own user owns (`internal/client/config.go`),
  so one mounted from a ConfigMap, which is root's, is refused; the
  pod's first step copies it into the checkout as its own, or the image
  carries it (§6, D3). `aries doctor`
  runs as the pod's first step and stops the Job at the first broken
  link. The provider's API key is a Secret in the environment, which
  setup.md §6 already treats as a key in a shared environment.
- **The image.** The release publishes no `aries` image today. Decided
  (10): an `aries` image, a base for CI and agent pods, comes with slice
  5 and not before; until then the pod's image is the user's, with the
  release installed by `install.sh`, verified.
- **The sign-in.** The example Job mounts the projected token of §10's
  default and needs no Role; the TokenRequest opt-in is shown beside it
  with its Role.

**The dispatcher in the cluster: deferred to Bearings.** The epic says
to build it only if it survives Bearings' B0. It does not:

- Decision 96 made it "an internal experimental loop over permanent,
  reusable parts, removed when Bearings B0 takes over", on one
  developer's macOS or Linux machine.
- What it is made of supposes that machine: worktrees of one checkout
  on a local disk, the run-slot lock per principal, `claude -p` as a
  child process, the credential in the keychain, the Secret Service or
  a 0600 file, a state file that caches Aries and git. In a cluster
  each run would be a pod, the credential a Secret, the state the
  Bearings schema (principle 2's "no state outside Postgres"), which is
  B0's own design (dispatcher.md §12).
- Building an in-cluster loop now would be a second throwaway beside
  the first, and the epic's other slices give a cluster what B0 needs
  of Aries: the server, workload sign-in from a pod and the agent pod's
  shape.

So slice 6 is recorded as deferred to Bearings, with this section as
the reason, and the parts B0 reuses (workload sign-in, the agent pod,
the run-slot lock) are built here as permanent Aries parts. Decided
(11): deferred.

## 13. Decisions (maintainer, 31 Dec 2026)

The maintainer answered the sixteen questions on 31 December 2026:
"Accept all 16 as recommended", with the goal of a quick, easy and
secure experience for developers and non-developers alike, after five
of the recommendations were changed (7, 9, 10, 12 and 16, marked
*changed*; 5 and 15 gained a step for the evaluator). The record is the
coordinator's comment on ar-jf6gy642. The questions as they were put
are in this document's history. The sections cite these as D1 to D16,
and "Decided (N)" in a section is item N here; a decision by number
alone, such as decision 85, is aries.md §14's.

1. **Two new subcommands of `ariesd`:** `ariesd probe live|ready` as an
   exec probe, so the listener stays loopback-only (§5), and a
   read-only migration plan from the binary in hand whose exit status
   says whether a dump is needed (§8).
2. **OTLP push by default,** and an opt-in OpenTelemetry Collector
   sidecar that the chart pins, for clusters that scrape (§5).
3. **An init container copies the Secrets** at 0600 into a memory
   `emptyDir`, by a mode of `ariesd`'s own, so that no check changes.
   The DSN's password comes from the environment. An agent pod's first
   step copies `.aries.yaml` (§6, §12).
4. **`RuntimeDefault`,** with `Localhost` as a value. No container
   AppArmor profile until an operator asks (§7).
5. **A hook Job dumps to a PVC by default,** with a managed snapshot as
   an option, and the upgrade is refused with neither (§8). `up.sh`
   turns the PVC on for evaluators (§11).
6. **A Sextant image is published with each release** (§9).
7. *Changed.* **The `kubernetes` workload kind is built as slice 4,**
   right after the server, revising decision 85's "no Kubernetes in
   v1.0.0" for that kind: the `oidc` interim's spend-once tokens break
   restarted pods (§10).
8. **The evaluator's Postgres example lives beside the chart,** at
   `deploy/helm/aries/examples/kind/` (§11).
9. *Changed.* **The chart is published as an OCI artifact in GHCR,**
   signed and pinned by digest, from the release that makes the image
   public, and from the repository at a tag too. Any change to the
   release workflow is the maintainer's (rule 3) (§11).
10. *Changed.* **An `aries` image** for CI and agent pods comes at
    slice 5, not before (§12).
11. **The in-cluster dispatcher** (slice 6) is deferred to Bearings' B0
    (§12).
12. *Changed.* **A few top-level values** (the host, the TLS mode, the
    DSN's Secret and the admins) plus a free-form `config:` passed to
    `ariesd`, which checks it at start with its own refusals and fixes.
    With `proxy`, the chart sets neither `key_exchange` nor
    `min_version` (§3, §4).
13. **Many projects only** (`control_schema`), with `ariesd control
    init` as a `pre-install` hook Job after its Secrets (§11).
14. **The chart refuses to render `proxy` without a NetworkPolicy,**
    unless a value turns the check off (§4).
15. **The stand-in key's Secret is required of the operator,** with no
    Helm `lookup`. `up.sh` makes one, and the chart's install notes
    print the `kubectl` command (§6, §11).
16. *Changed.* **No TokenRequest Role by default.** A pod signs in with
    a projected service-account token whose audience is `ariesd`'s URL,
    which kubelet refreshes. TokenRequest, bound to the pod and to the
    DPoP key, is an opt-in value with its Role documented. The
    trade-off is stated: by default the token is bound to the service
    account, not to the key (§10, which says how the server checks such
    a token).

## 14. Slices

The epic's, with what this design adds to each:

| Slice | What | Adds |
|---|---|---|
| 1 | This design | |
| 2 | The `ariesd` chart, its install on kind in CI, the evaluator's script | `ariesd probe` and the migration plan (D1), the opt-in Collector sidecar (D2), the copy mode and its init container (D3), the pre-upgrade Job with its PVC (D5), the throwaway Postgres example (D8), the top-level values and `config:` (D12), the `control init` hook (D13), the NetworkPolicy check (D14), the stand-in key's install notes (D15), docs/deploy/kubernetes.md's first part. The chart's OCI publishing (D9) from the release that makes the image public, in the release workflow, the maintainer's |
| 3 | Sextant in the chart, off by default | Its image, published with each release (D6), and its probe |
| 4 | The `kubernetes` workload kind, right after the server (D7) | The projected mode by default with its checks and `workload_projected_exchanges_per_token`, and the TokenRequest opt-in on the standard library with its Role (§10, D16); decision 85's note |
| 5 | CI jobs and agents in pods | The `aries` image (D10), and the example Job with `ARIES_SESSION`, `ARIES_DATA_DIR`, `ARIES_NO_QUEUE` and the projected token (§12) |
| 6 | The dispatcher in the cluster | Deferred to Bearings' B0 (D11) |
| 7 | Docs | docs/deploy/kubernetes.md whole, server.md's table of deployments, the README's map |

**As built (slice 2, part 1, 31 Dec 2026).** The chart is at
`deploy/helm/aries` (chart `aries`, 0.1.0, no appVersion): a Deployment of
one `Recreate` replica by digest, `replicas` held to 1 by
`values.schema.json` and the template, a Service for HTTPS, the
top-level values with `config:` merged under the settings the chart
owns, which it refuses there (D12), the startup, liveness and readiness
exec probes of §5 with `timeoutSeconds` 2 over `--timeout` 800ms, and
§7's security context. The copy mode (D3) is `ariesd secrets copy --to
DIR SRC...` (`cmd/ariesd/secrets_copy.go`): each source read through an
`os.Root` of its own directory, so kubelet's `..data` links resolve and
a link out of the volume is refused; a regular file of at most 256 KiB,
16 at most; DIR made 0700 and refused if others may enter it or another
user owns it; every source read before anything is written; each copy
written 0600 and renamed into place, so a rerun replaces it, and
`--watch` copies again as a sidecar (§6's As built note). The init
container copies the TLS pair and the stand-in key from Secret volumes
mounted 0440 under `fsGroup` 65532 into `/run/pod/secrets`, and the
socket is `/run/pod/aries/ariesd.sock`, both below one memory
`emptyDir`. `.github/workflows/kubernetes.yml`, not a required check,
runs `deploy/helm/ci/kind.sh`: kind and helm downloaded and checked by
SHA-256 (`deps.allow`, `internal/depcheck`'s `checksumPinned`), the
node image by digest, the image built from the checkout and loaded,
Postgres from a fixture with `sslmode=disable`, `control init` as a
plain Job, and a wait on readiness. The rest of slice 2 is still to
come: the `control init` hook (D13), the dump Job (D5), `proxy` with
its NetworkPolicy (D14), the Collector sidecar (D2), the Postgres
example and `up.sh` (D8, §11), and the measurements of §2 and §6 on
kind.

**As built (slice 2, part 2, 1 Jan 2027).** The `control init` hook
(D13), the dump before an upgrade (D5) and the evaluator's path (D8,
§11), with the maintainer's answers to the worker's plan of the same
day:

- **`control init`** is `templates/control-init-job.yaml`, a
  `pre-install` hook alone: an upgrade does not run it, and a reinstall
  on the same database runs it again, which adds nothing (`0 added, N
  already there`). A pre-install hook runs before the release's own
  ConfigMap exists, so the hooks read a copy of `ariesd.yaml` of their
  own, `RELEASE-hooks`, a hook at weight -10 that also holds the dump's
  script. The Job has the Deployment's security context and its
  `secrets copy` init container; its pods carry none of the Service's
  selector labels. Its delete policy is `before-hook-creation` alone, so
  a failure's log, and a success's counts, stay readable until the next
  install. New values, required and with no default (rule 1):
  `project.id`, `project.name` and
  `controlInit.authorizedKeys.configMapName`, a ConfigMap of
  `authorized_keys` lines, since public keys are no secret.
- **The dump** is `templates/upgrade-dump-job.yaml`, a `pre-upgrade`
  hook on the new image and settings. ariesd's image is `scratch`, so
  an init container cannot read the plan's exit status of 10 as
  anything but a failure: the plan gained `--out FILE`
  (`cmd/ariesd/migrations_plan.go`), which writes the `--json` document
  0600 through a file renamed into place, prints the text, and exits 0
  for `none` and `migrate` alike; `newer` still exits 11, which fails
  the hook with the fix. The dump's container is deploy/docker's
  `postgres` image by digest (`upgradeDump.image`, held to it by
  `scripts/kubernetes_test.go`), running `files/dump.sh`: no dump for
  `none` unless `upgradeDump.always`; for `migrate`, `pg_dump
  --format=custom` of the whole database to the claim as
  `aries-TIME-rREVISION.dump`, 0600, read back with `pg_restore --list`
  and synced before it is renamed into place, then the newest
  `upgradeDump.keep` (5) of the chart's own names kept, never another
  file on the claim; or, with `mode: snapshot`, `snapshot.takenAt`, in
  RFC 3339, within the hour. The DSN's password is split from the URL
  and percent-decoded into `PGPASSWORD`, as `pgRun` does, and a
  `password=` or `sslpassword=` parameter, its name decoded as libpq
  decodes it, is refused, so none reaches `pg_dump`'s argv (rule 2). Each failure exits
  1 with a `dump: fix:` line (rule 11), the hook fails and helm changes
  nothing. `upgradeDump.mode` is required at install, not first at an
  upgrade, so that an operator decides before the first one. Nothing
  in it is shared with `ariesd upgrade`'s dump code (ar-fojvo5oc): that
  runs `pg_dump` from ariesd, which a `scratch` image cannot.
- **Postgres's CA** is `postgres.caSecretName`, mounted at
  `/etc/aries-pg/ca.crt` in ariesd and both Jobs, not §6's
  `/etc/aries/pg`: `/etc/aries` is a ConfigMap's read-only volume, in
  which kubelet cannot make a mount point. The client certificate is
  still to come.
- **The evaluator's path** is `examples/kind/up.sh` and `down.sh`,
  POSIX shell, with `postgres.yaml` and `values.yaml`. `up.sh` makes a
  kind cluster of its own, or with `--context NAME` installs into a
  cluster of yours after asking (with `--image`, since it cannot load a
  local image there, and `kubectl port-forward` to check). There is no
  `--k3d`: `--context` covers it. The kind cluster's admin credential
  is kept in a temporary directory while the script runs, and the test
  CA's key likewise, so outside the cluster only `DIR` is left: the
  CA's certificate, the evaluator's key when it made one, `.aries.yaml`,
  `install.yaml` and its state. The Service is a `NodePort` (a new
  `service.type`, with `service.nodePort`) that kind maps to
  `127.0.0.1:8443`. The Postgres fixture keeps its data on a claim of
  the default storage class, not §11's `emptyDir`, so that it outlives
  its pod: the kind job found an `emptyDir` lost with the pod when the
  refusal check scaled it to nothing. It serves TLS 1.3 alone over TCP
  (`hostssl` in its `pg_hba.conf`), with the role and database of
  server.md's step 2, held to it by a test. `up.sh` ends with `aries
  ready`, from `aries` on `PATH` or one it builds from the checkout, both
  offering `X25519MLKEM768`. It needs `kubectl` on the host, as §11
  says, and names the default admin `admin`. Review found three ways it
  could reach what was not its own, each now closed: a `--dir` of the
  person's (it takes only a new or empty one, or one holding only the
  key a `down.sh --keep` left, and `down.sh` removes its files by name);
  a namespace, release or object of the person's under `--context` (a
  release or an object of the names it makes is refused before anything
  is written, and `down.sh` deletes the namespace only when `up.sh` made
  it, else each object by name, the hooks' leftovers among them); and
  the printed `helm upgrade`, which named no context. Every command it
  prints names one, `kind-NAME` for its kind cluster after `kind export
  kubeconfig`, which is the person's step: keeping the cluster's
  kubeconfig in `DIR` would leave a credential outside the cluster,
  which the issue rules out. The upgrade it prints waits `--timeout
  65m`, past the dump Job's deadline of an hour, since helm gives hooks
  only `--timeout`. An upgrade from part 1's release is refused until
  the new required values are set, which the guide says.
- **CI**: `kubernetes.yml` lints the chart, runs `up.sh --yes` with
  `aries` built by the pinned `setup-go`, then `deploy/helm/ci/kind.sh`,
  which now holds only what `up.sh` does not check: the probes, the hook
  once, the renewal, an upgrade with nothing to migrate, one with
  `always` that dumps, one refused with Postgres away with the
  Deployment unchanged, and a reinstall whose `control init` adds
  nothing. `deploy/helm/ci/postgres.yaml` and `values.yaml` are gone. No
  new image or download: kind, helm, the node image, `postgres` and
  `nginx` are the pins already admitted.

**As built (slice 2, part 3, 1 Jan 2027).** The measurements first, then
`proxy` with its NetworkPolicy (D14) and the Collector sidecar (D2), with
the maintainer's answers to the worker's plan of the same day.

- **§6, measured** on kind (Kubernetes v1.37.0, the runner's kernel
  7.0.0-1020-azure), by `deploy/helm/ci/measure.sh` before anything else:
  one Secret mounted in a pod running as uid and gid 65532, at
  `defaultMode` 0440 and at the default 0644, with `fsGroup: 65532` and
  without. In every case the name and `..data` are symbolic links, 0777,
  and `stat` through them (`stat -L`) gives the file's own mode and owner,
  as §6 says the checks see it.

  | `fsGroup` | `defaultMode` | The file, through `..data` | uid 65532 reads it |
  |---|---|---|---|
  | 65532 | 0440 | 0440, root:65532 | yes |
  | 65532 | 0644 (default) | 0644, root:65532 | yes |
  | none | 0440 | 0440, root:root | no |
  | none | 0644 (default) | 0644, root:root | yes |

  So §6's two outcomes hold: with `fsGroup` every file is readable by the
  group, which Aries's `& 0o077` check refuses, and without it a mode
  narrow enough to pass is unreadable by the process. A Secret's default
  0644 is readable without `fsGroup`, and refused as others may read it.
  D3's copy stands.
- **§2, measured** on a cluster of a control plane and two workers, by
  the same script: ariesd on one worker, the Postgres fixture on the
  other, then every packet of ariesd's worker dropped (iptables on its
  `eth0`, no reset sent, as a lost node's), timed from the cut in
  five-second polls. Twice, the fixture's keepalives read over a TCP
  session as ariesd connects, the node's `tcp_keepalive_time` 7200:

  | | Postgres's keepalives (idle, interval, count) | Node NotReady | Postgres ends the old pod's connections | A new pod ready on the other worker | The new pod's restarts |
  |---|---|---|---|---|---|
  | The fixture's, the guide's | 60 s, 10 s, 6 | 53 s | 126 s | 373 s | 0 |
  | Postgres's defaults, the kernel's | 7200 s, 75 s, 9 | 47 s | over 600 s | over 600 s | 5 |

  With the keepalives, Postgres ends the lock's connection at idle plus
  six probes, two minutes, well before Kubernetes evicts the pod (its
  default toleration of an unreachable node is 300 s); the new pod then
  starts at once and is ready about six minutes after the cut, with no
  refusal. With the defaults, the old connection would stand for over two
  hours: the new pod is refused at each start, `the control store
  aries_control is served by another ariesd on this database` with the
  fix to stop that ariesd first, and waits in `CrashLoopBackOff`. So the
  fence holds as §2 says, a Deployment recovers by itself once Postgres
  notices, and Postgres's keepalives are what bound the outage; the
  guide (Postgres) recommends 60, 10 and 6. Found on the way: after a
  restart of Postgres, an idle ariesd holds no writer's lock until its
  next write, which takes them back (`internal/store/fence.go`); the
  fence still lets no two processes write, and a pod's start takes them
  at once.

  Two more runs, with the node given back after the cut, repeated the
  figures (NotReady 42 to 53 s, the old connections ended at 121 to
  126 s, a new pod ready at 358 to 373 s with the keepalives, no restart).
  With the keepalives, one pod was ready 11 s and 33 s after the node's
  return (it had been ready since the failover). With the defaults, the node's return
  changed nothing: the old pod was gone, but its Postgres session, and
  with it the writer's lock, stood, since nothing at the pod's old
  address answers, not even with a reset, and the kernel's keepalive
  would not probe for two hours and more. The one pod left was still
  refused by the fence 15 minutes later, eight restarts on; in the next
  run, with two stale sessions from the old pod's address, a pod was
  ready 97 s after they were ended. So with
  Postgres's defaults a lost node leaves the server down for up to about
  two hours and a quarter, whether or not the node returns; §2's "once
  Postgres notices" is that long. The guide gives the operator's
  recovery, which ends no live ariesd's session however addresses look
  behind NAT: scale ariesd to 0, wait until no pod of it is listed (one on
  a lost node is deleted by force only once that node is gone for good),
  end every session whose `application_name` is `ariesd writer locks`,
  and scale back to 1. `measure.sh` now expects the stale session with
  the defaults, follows those steps, and records the time from the first
  to a ready pod: 21 s in CI, where of the old pod's two stale sessions
  one was `ariesd writer locks`, holding the lock, and was ended, and the
  other a connection of its pool, holding none (the keepalive run there
  gave 125 s, 362 s and, after the node's return, 24 s). Review found the first version of the recovery, which
  ended a session by its `client_addr` once no pod had it, unsafe
  wherever that address is a node's or a gateway's.
- **`proxy` (D14).** `tls.mode: proxy` has ariesd serve plain HTTP on
  `tls.proxy.port` (8080) to `tls.proxy.trusted`, a required list with no
  default, and the chart renders `templates/networkpolicy.yaml` with it:
  ariesd's pods (`name`, `instance`, `component: server`) admit their port
  from `networkPolicy.proxyFrom` alone, and reach DNS
  (`networkPolicy.dns`, kube-dns's labels), Postgres
  (`networkPolicy.postgres.to`, required, and its port) and
  `networkPolicy.extraEgress`, nothing else. The install refuses proxy
  without `trusted`, `proxyFrom` or `postgres.to`, each with its fix, and
  `networkPolicy.enforced: false` (D14's switch) renders proxy with no
  policy, the notes warning that any pod in the CIDR may claim to be the
  proxy. The same policy is there for `files`, off by default
  (`networkPolicy.enabled`), as the maintainer chose. In proxy mode the
  pod copies only the stand-in key and runs no `secrets-watch`, since
  there is no pair to renew; the chart sets neither `min_version` nor
  `key_exchange`, refuses both in `config:` (D12), and its notes and guide
  say the proxy must offer TLS 1.3 with `X25519MLKEM768` and recommend
  passthrough to `files`, which keeps the key proof bound to the
  client's TLS session; the maintainer allowed the plain in-cluster hop
  that proxy mode is. An optional Ingress, proxy's alone. The kind job
  found that `--set …matchLabels.x=true` reaches the API server as a
  boolean, which it refuses naming no value: the chart now refuses a
  selector label that is not a string in any peer list, with the fix
  (`--set-string`, or quote it). Review then found four ways the policy
  could render "enforced" and still admit all, each now refused with its
  fix: a proxy peer that selects a whole namespace, the cluster or every
  address (an empty selector, an `ipBlock` of `/0`, v4 or v6); a
  `podLabels` that changes the labels the policy selects ariesd by, which
  it now takes from the Deployment's own selector; a `service.type` other
  than `ClusterIP` in proxy mode, which would publish plain HTTP outside;
  and, with the Collector in proxy mode, no `collector.scrapers`. It also
  made `networkPolicy.enforced` required by the schema, so that `null`
  cannot turn the check off unseen, and refused an OTLP endpoint with a
  user or password in it.
- **Enforcement, checked.** `deploy/helm/ci/kind.sh`'s step 7 upgrades the
  installed release to proxy mode behind `deploy/helm/ci/proxy.yaml`, an
  nginx of deploy/docker's pin (TLS 1.3 alone, OpenSSL 3.5) on kind's node
  port, and checks that `aries` signs in through it, that it negotiates
  `X25519MLKEM768`, that a pod without the proxy's label is kept from
  ariesd's port while the same pod with it gets in (so the first is the
  policy's doing), and that a pod with ariesd's labels reaches Postgres
  and neither the API server nor an address outside. kind's own plugin,
  kindnet, enforces NetworkPolicy, as the job's first run of step 7 showed
  on kind v0.33 with its node image v1.37.0, so no CNI was added.
- **The Collector (D2).** `collector.enabled`, off by default, runs
  `otel/opentelemetry-collector` at deploy/docker's digest as a native
  sidecar, so that it starts before ariesd and takes its last export.
  Its receivers and processors are `files/collector-base.yaml`, held to
  `deploy/observability/collector.yaml`'s by `scripts/kubernetes_test.go`
  (helm reads no file outside the chart): it scrapes ariesd's
  `127.0.0.1:9464` in the pod's namespace, so the listener stays on
  loopback, and serves Prometheus on the pod's port 9090, or pushes OTLP
  to an `https://` endpoint with a bearer token from a Secret, with
  ariesd's traces and log records by OTLP on loopback. ariesd pushes no
  metrics then (`OTEL_METRICS_EXPORTER=none`), so none reaches a backend
  twice. The core distribution 0.162.0 has every component it uses. Its
  pull policy is `collector.image.pullPolicy` (`IfNotPresent`): the kind
  job found the sidecar taking ariesd's, which is `Never` where ariesd's
  image is loaded into the nodes by hand, and never starting. The policy
  admits its port by number: named, the port is the sidecar's, an init
  container's, which kindnet's policy did not resolve, so that every
  scrape was dropped. kind.sh's step 8 scrapes it from a pod the policy names and is refused
  from one it does not.
- **Images in `deps.allow`.** At the maintainer's asking, a scope
  `images`: every image `deploy/` and the workflows run has a line with
  its license, read at its source repository, and `internal/depcheck`'s
  `TestImagesAreAllowed` holds every pin to a line, one tag and digest a
  repository, every image named outside a comment to a digest (the forms
  are in supply-chain.md's SC1 note), and every line to a pin.
- **CI.** `deploy/helm/ci/template.sh` renders the chart in each mode and
  checks every refusal with `helm template`; the kind job runs it before
  `up.sh`. The `measure` job runs `measure.sh` on a cluster of three
  nodes, by hand (`measure: true`) or on a pull request labeled
  `kubernetes-measure`, and not as a gate. No new image or download.

Slice 2 is done, less Postgres's client certificate as a file.

Slice 2 ships on its own, as the epic says, and needs none of 3 to 7.
Each slice that adds an image or an Action admits it by `deps.allow`
and the cooldown (rule 4); nothing in the chart's defaults names a real
host, principal or account (rule 1); and no secret is in the values,
the ConfigMap or an argv (rule 2).
