# Kubernetes: ariesd, Sextant, workload sign-in from pods and the dispatcher

**Design, 31 December 2026, proposed (ar-jf6gy642).** Slice 1 of the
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
March 2027). §13 has the questions for the maintainer. Nothing in it is
built: no chart, no code.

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
13. [Questions for the maintainer](#13-questions-for-the-maintainer)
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
  for the next release, as the quickstart's plan does.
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
  Kubernetes in v1.0.0"; server.md says Kubernetes service account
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
     pods to `ariesd`'s port is what makes the CIDR safe. *Proposed*,
     not decided (question 14): the chart renders that policy with
     `proxy` and refuses to render `proxy` without it, unless a value
     turns the check off for a cluster that enforces no NetworkPolicy,
     with a warning in the notes.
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
be held to readiness. Question 1 asks which, together with §8's other
new subcommand.

**Metrics: OTLP push by default.** `ariesd` already pushes metrics,
traces and log records over OTLP/HTTP from the `OTEL_*` variables
([server.md, Observability](../server.md#observability)); a cluster
usually runs a Collector. The chart sets those variables from values
and a token for a hosted backend from a Secret (`envFrom` a Secret's
keys, never in the values). For a Prometheus that only scrapes, two
ways, and question 2 asks which:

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
*Proposed*: the operator's Secret, required, which `up.sh` (§11) makes
for an evaluator. A Secret the chart makes itself with Helm's `lookup`
is the obvious alternative and is not proposed: `lookup` returns
nothing under `helm template` and the GitOps tools that render with it,
so the key would be made again at every render, which is the failure
this is meant to prevent. Question 15.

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
`PGPASSWORD` from the environment. For the rest, question 3 chooses
between:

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
to ask for. Whether to ship a container variant of `ariesd`'s profile
in `deploy/apparmor`, with the image's paths (they are the same as a
machine's: `/usr/local/bin/ariesd`, `/etc/aries`, `/var/lib/aries`,
`/run/aries`), is question 4.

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
  would let the Job decide. *Proposed*, a product change: question 1
  asks it with `ariesd probe`.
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

Which of the two the chart does by default, and whether the Job fails
the upgrade when no dump is possible, is question 5. The recommendation
is the PVC dump by default, the snapshot as a value, and a refusal
otherwise, as `ariesd upgrade` refuses.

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
  directory (the sign-in, 0700) an `emptyDir`, since a new pod signs in
  again.
- **Its image** does not exist: the release publishes `ariesd`'s alone.
  A Sextant image built as `ariesd`'s is (static, `scratch`, 65532) is
  part of slice 3, with its own entry in the release's publishing and
  in `deps.allow` if it takes any new base. Question 6.
- **Its sign-in**: a key from a Secret (`key:`, mode as §6), or a
  workload sign-in of the `kubernetes` kind (§10), which suits it,
  since each sign-in mints a fresh token bound to its key and Sextant
  signs in again. `gitlab` and `oidc` are refused for Sextant for the
  reason server.md gives: their token is spent once.
- **Its listener** is loopback-only like `ariesd`'s, so §5's answer
  applies to it too: an exec probe (Sextant would need the same `probe`
  subcommand) and OTLP push, or whichever of §5's two scrape ways the
  maintainer picks.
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
meets none of them; TokenRequest meets all three. So:

- **The kind `kubernetes`, bound**: `aries login --workload kubernetes`
  reads the pod's own API token (the default mount, or a projected one
  with the API server's audience), asks TokenRequest for a token for
  its own service account with the audience `AUDIENCE/n/THUMBPRINT` and
  the shortest life Kubernetes allows, and exchanges it at once. It
  reaches the API server at `KUBERNETES_SERVICE_HOST` and
  `KUBERNETES_SERVICE_PORT`, checking it against the cluster's CA at
  `/var/run/secrets/kubernetes.io/serviceaccount/ca.crt`, on the
  standard library: one HTTPS POST, no client library.
- **The Role, and what it gives.** *Proposed*, with its trade-off for
  the maintainer to weigh: the pod's service account gets a Role
  allowing `create` on `serviceaccounts/token` with `resourceNames` its
  own name, so it mints tokens for itself alone, never for another
  account. Two things come with it. The pod must have an API token
  mounted, which §7 turns off for `ariesd` and which a Job of this kind
  needs on. And Kubernetes does not limit the audience the pod asks
  for, so the pod can also mint tokens for any other relying party
  that trusts the same cluster's issuer for that service account; a
  pod that holds its own projected token for that audience already
  could, but one that holds none gains it. `aries` narrows what a
  minted token is good for by asking for it bound to its own pod
  (`boundObjectRef` naming the pod, from the downward API), so that it
  dies with the pod, and for the shortest life; the Role cannot narrow
  the audience. The example Job of slice 5 carries that Role. Question
  16.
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
- **Until it is built**, the existing `oidc` kind takes a projected
  token from `ARIES_WORKLOAD_TOKEN` with `required:
  [kubernetes.io.namespace, kubernetes.io.serviceaccount.uid]`. It is
  bound to no key, so it is refused unless issued after the server
  started and is spent once; and its `iat` must be within the server's
  `fresh` (2 minutes by default, 10 at most), while a projected token's
  `iat` may be up to 80% of its life old when kubelet has not yet
  replaced it. So it suits a Job that signs in once, at its start, with
  a projected token of the shortest life (600 seconds, which keeps its
  age within `fresh: 10m` but not the default), and does not suit
  Sextant. The chart's guide may say so as configuration, untested, as
  identity.md proposed.

**Whether it is a protocol change.** A new kind is a value of the
`workload:` settings, of `/.well-known/aries`'s list of kinds, and of
`aries login --workload`; the exchange at `/oauth/token` and its
arguments do not change. Slice 4 checks that against rule 10 and
`internal/proto` before it is built, and decision 85 ("no Kubernetes in
v1.0.0") is the maintainer's to revisit: question 7. The slice itself is
in scope, by the epic's decisions of 14 December 2026.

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
   `helm install --wait` never returns, and the hook never runs. In the
   chart, *proposed*: a `pre-install` hook Job, ordered after the
   Secrets it reads by a hook weight, that runs `control init` once and
   is safe to rerun; the example's script uses it. Question 13 asks
   whether the chart always serves many projects (`control_schema` set,
   which workload sign-in needs) or offers a server of one project too.
5. **The chart**, from the checkout, with `examples/kind/values.yaml`:
   `files` TLS from step 3's Secret, `public_urls:
   [https://localhost:8443]`, the DSN Secret of step 2, and the image.
   Until the image can be pulled anonymously, the script builds it with
   `scripts/ariesd-image.sh build` and loads it into the cluster (`kind
   load docker-image`); after the next release, the values pin its
   digest and the build step goes, as the quickstart's plan has it.
6. **Wait and print.** `helm install --wait` on readiness, then the
   `.aries.yaml` to paste (`server.url`, `server.ca`, the project, the
   key's path) and the `aries setup claude-code` line, as the
   quickstart ends.

**CI.** Slice 2's kind job runs the same script, with `--yes` and no
prompt, and then a smoke over HTTPS, so the evaluator's path is the
tested path, not a second one. It needs Docker on the runner and no
live cloud, and its Actions are pinned by commit (rule 4).

Where the Postgres example lives (beside the chart, or in
`deploy/docker`'s fixtures), and whether the chart's repository
publishing (an OCI chart in GHCR) is part of this, are questions 8 and
9.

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
  carries it (§6, question 3). `aries doctor`
  runs as the pod's first step and stops the Job at the first broken
  link. The provider's API key is a Secret in the environment, which
  setup.md §6 already treats as a key in a shared environment.
- **The image** for such pods is the user's, not the release's: the
  release publishes no `aries` image. Whether it should, as a base for
  CI and agent pods, is question 10.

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
the run-slot lock) are built here as permanent Aries parts. Question 11
asks the maintainer to confirm.

## 13. Questions for the maintainer

Each has a recommendation; none is decided.

1. **Two new subcommands of `ariesd`.** `ariesd probe live|ready`, an
   exec probe that reads the loopback listener from inside the pod so
   the listener stays loopback-only (§5), and a read-only migration plan
   from the binary in hand whose exit status says whether a dump is
   needed (§8)? Or, for the probes, `ariesd status` over the status
   socket, which needs no new code but reports no readiness reasons?
   *Recommended:* both subcommands.
2. **Prometheus scraping.** OTLP push by default; for a cluster that
   only scrapes, a Collector sidecar the chart pins, or a second opt-in
   `/metrics` listener on the pod's address behind a NetworkPolicy
   (§5)? *Recommended:* the sidecar, which changes no rule of the
   product.
3. **Secret volumes and the 0600 checks.** A Secret volume's files are
   group-readable under `fsGroup` and root's without it, so every mode
   check refuses them (§6), and `aries` refuses a ConfigMap's
   `.aries.yaml`, which is root's (§12). (a) Copy them at start into a
   memory `emptyDir` at 0600, by a mode of `ariesd`'s own in an init
   container; (b) accept a read-only file owned by root and readable by
   the process's own group alone, a change to every check and to the
   security model; or (c) the environment, which covers the DSN's
   password alone? *Recommended:* (a), which changes no check, with (c)
   for the password as today; and for `.aries.yaml`, a copy by the
   pod's first step.
4. **AppArmor.** `RuntimeDefault` in the chart, `Localhost` as a value,
   and no profile loaded by the chart; and a container variant of
   `ariesd`'s profile in `deploy/apparmor`, or none (§7)?
   *Recommended:* the defaults as said, and no container profile until
   an operator asks.
5. **The pre-upgrade dump.** A hook Job that dumps to a PVC by default,
   with the official `postgres` image pinned, a managed snapshot as a
   value, and the upgrade refused when neither (§8)? *Recommended:* yes,
   as `ariesd upgrade` refuses.
6. **A Sextant image.** Publish one with each release, built as
   `ariesd`'s (§9)? *Recommended:* yes, in slice 3, published only
   once it is turned on in the chart.
7. **The `kubernetes` workload kind before v1.0.0?** Slice 4 is in
   scope by the epic; build it before v1.0.0, revisiting decision 85's
   "no Kubernetes in v1.0.0", or after (§10)? *Recommended:* after
   v1.0.0 unless a user asks first; the `oidc` kind covers a Job that
   signs in once meanwhile.
8. **Where the evaluator's Postgres example lives.** Beside the chart
   (`deploy/helm/aries/examples/kind/postgres.yaml`), or among
   `deploy/docker`'s fixtures, pinned as the Docker test server's is
   (§11)? *Recommended:* beside the chart, with the script that uses it.
9. **Publishing the chart.** As an OCI artifact in GHCR at each
   release, signed and pinned by digest like the image, or only from
   the repository at a tag? *Recommended:* from the repository at a tag
   first; OCI once the image is public.
10. **An `aries` image** for CI and agent pods (§12)? *Recommended:*
    not now; the example Job installs the release with `install.sh`,
    verified, into the user's own image.
11. **The dispatcher in the cluster.** Defer slice 6 to Bearings' B0,
    as §12 argues? *Recommended:* yes.
12. **The values schema and `ariesd.yaml`.** The chart renders the keys
    it owns (`transports`, `https`, `telemetry.listen`, `socket`) and
    passes a free-form `config:` block for the rest, which `ariesd`
    checks at start with its own refusals and fixes; or it models every
    setting in its schema? *Recommended:* the pass-through, so that the
    chart and server.md's Settings table cannot drift; with `proxy` it
    sets neither `key_exchange`, which `ariesd` refuses there, nor
    `min_version` (§4).
13. **A server of many projects, and `control init`.** The chart always
    sets `control_schema`, which workload sign-in needs, and runs
    `ariesd control init` as a `pre-install` hook Job after the Secrets
    it reads, since `serve` refuses a control store with no active
    project (§11); or it offers a server of one project too?
    *Recommended:* many projects only.
14. **`proxy` without a NetworkPolicy.** The chart refuses to render
    `proxy` without the policy that admits only the Ingress
    controller's pods, unless a value turns the check off (§4)?
    *Recommended:* yes.
15. **The stand-in key's Secret.** Required of the operator, with
    `up.sh` making it for an evaluator, rather than made by the chart
    with Helm's `lookup`, which renders a new key under `helm template`
    and GitOps (§6)? *Recommended:* required.
16. **The TokenRequest Role.** A pod that signs in by the `kubernetes`
    kind gets an API token mounted and a Role to mint tokens for its
    own service account, of any audience, which can reach other relying
    parties that trust the cluster's issuer; `aries` binds each to its
    pod and asks the shortest life (§10). Accept that trade-off, or
    keep pods to the `oidc` kind's projected token? *Recommended:*
    accept it, with the Role documented in the example Job.

## 14. Slices

The epic's, with what this design adds to each:

| Slice | What | Adds |
|---|---|---|
| 1 | This design | |
| 2 | The `ariesd` chart, its install on kind in CI, the evaluator's script | `ariesd probe` (Q1), the migration plan from the binary in hand (§8), the pre-upgrade Job (Q5), the run of §6's modes first (Q3), the throwaway Postgres example (Q8), the `control init` hook (Q13), docs/deploy/kubernetes.md's first part |
| 3 | Sextant in the chart, off by default | Its image (Q6) and its probe |
| 4 | The `kubernetes` workload kind | TokenRequest on the standard library, the Role, the claims (§10, Q7, Q16) |
| 5 | CI jobs and agents in pods | The example Job with `ARIES_SESSION`, `ARIES_DATA_DIR` and `ARIES_NO_QUEUE` (§12) |
| 6 | The dispatcher in the cluster | Deferred to Bearings' B0 (Q11) |
| 7 | Docs | docs/deploy/kubernetes.md whole, server.md's table of deployments, the README's map |

Slice 2 ships on its own, as the epic says, and needs none of 3 to 7.
Each slice that adds an image or an Action admits it by `deps.allow`
and the cooldown (rule 4); nothing in the chart's defaults names a real
host, principal or account (rule 1); and no secret is in the values,
the ConfigMap or an argv (rule 2).
