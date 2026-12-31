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
  ["/usr/local/bin/ariesd"]`, `CMD ["serve"]`. Under a read-only root it
  needs `/run/aries` (the socket), `/var/lib/aries` (the stand-in key)
  and `/tmp` writable. A release publishes it to GHCR; the package is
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
   `privateKey.algorithm: ECDSA` and `size: 384`, the P-384 that PQ-6
   and PQ-9 settle on. TLS ends at `ariesd`, so the key proof is bound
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
     be the proxy. The chart then requires a NetworkPolicy that admits
     only the controller's pods to `ariesd`'s port, and refuses to
     render `proxy` without one (a value turns the check off, for a
     cluster without NetworkPolicy enforcement, with a warning in the
     notes).
   - **The per-address limits are the proxy's**, as server.md says;
     the chart's guide gives the ingress-nginx annotations that set the
     same limits as server.md's nginx block.
   - **The proxy's TLS is the proxy's.** From R2 hybrid key exchange and
     TLS 1.3 are the default and from 31 March 2027 classical exchange
     is refused with no per-peer exception (PQ-3); an Ingress
     controller in front of Aries must then offer `X25519MLKEM768`
     itself, which Aries cannot check from behind it.

**ACME is not offered.** Its cache must survive restarts, so it would
need a PersistentVolumeClaim; the ACME server must reach the pod's
port 443; and PQ-9 refuses ACME mode by default from R2, since
`autocert` makes P-256 certificate keys. cert-manager does the same job
with a P-384 key and is what a cluster already runs.

TLS 1.3 alone, from R2's default, needs nothing of the chart: it is
`ariesd`'s own setting, which the chart's `config:` passes through.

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
  the process answers: a daemon waiting for Postgres is alive, and is
  not restarted for Postgres's sake, since it outlives a restart of
  Postgres.
- **readiness**: `ariesd probe ready` every 10 seconds, so the Service
  sends nothing to a pod that is starting, stopping or cannot reach
  Postgres.

An exec probe starts a process each time; `ariesd`'s start is bounded
by `TestInitAllocations`, and one every ten seconds is little. A
gRPC or TCP probe would need a listener on the pod's address, which is
what this avoids. Question 1 asks whether to build the subcommand.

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
| The socket | `/run/aries` | An `emptyDir` with `medium: Memory` |
| Temporary files | `/tmp` | An `emptyDir` |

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
journal's `p_` handles change. So the chart mounts it from a Secret:
the operator's, or one the chart makes once with Helm's `lookup` (kept
across upgrades, never regenerated) and marks with
`helm.sh/resource-policy: keep`.

**Modes, which only a cluster can settle.** `ariesd` refuses a TLS key,
a password file or a client key that group or others may read (mode
`& 0o077`, `internal/server/tls.go`, `internal/server/settings.go`), as
libpq does, and makes and expects its stand-in key 0600. Kubernetes
documents Secret volumes with a `defaultMode` and, under a pod's
`fsGroup`, files made readable by that group; without `fsGroup` the
files are root's and a mode of 0400 or 0600 is unreadable by uid
65532. If that is how the files appear, every mode check refuses them.
Slice 2 runs this on kind before anything else, with `runAsUser`,
`runAsGroup` and `fsGroup` of 65532 and `defaultMode: 0400`, and
records what `stat` says. If it fails, question 3 chooses between:
(a) an init container that copies each file into a memory `emptyDir`
at 0600 (the image has no `cp`; it would be a mode of `ariesd`'s own),
(b) taking a file that is read-only to the process, owned by root and
readable by the process's own group alone, as a Secret volume's, or
(c) the DSN's password and the like by environment only, and the TLS
key by a projected volume whose owner Kubernetes sets.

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
for three mounts, no other program in the image, no capability, and a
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
  and exits 0 for none to run and 10 for some, printing them, would let
  the Job decide. Slice 2 adds it.
- **`pg_dump`.** The image is `scratch`, and `upgrade` takes its dump
  with the `pg_dump` of the server's major version. The Job's second
  container would be the official `postgres` image, pinned by digest
  as the Docker test server's is (`deploy/docker/compose.yaml`, held to
  `version.PostgresMajor` by a test in `scripts`), writing the dump in
  custom format to a PersistentVolumeClaim the operator names, mode
  0600, and checking it with `pg_restore --list`. Or the operator's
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
  standard library: one HTTPS POST, no client library. The pod's
  service account needs a Role allowing `create` on
  `serviceaccounts/token` with `resourceNames` its own name; it can
  then mint tokens for itself alone, and for no other account. The
  example Job of slice 5 carries that Role.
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
  gave it an EC key. `internal/jose` verifies both. PQ-5 refuses
  providers' ES256 with Aries's own P-256 after 31 March 2027 and says
  nothing of RS256; question 7 asks how the `kubernetes` kind stands.
- **Until it is built**, the existing `oidc` kind takes a projected
  token from `ARIES_WORKLOAD_TOKEN` with `required:
  [kubernetes.io.namespace, kubernetes.io.serviceaccount.uid]`. It is
  bound to no key, so it is refused unless issued after the server
  started and is spent once: it suits a Job that signs in once, at its
  start, with a projected token of the shortest life, and does not suit
  Sextant. The chart's guide may say so as configuration, untested, as
  identity.md proposed.

**Whether it is a protocol change.** A new kind is a value of the
`workload:` settings, of `/.well-known/aries`'s list of kinds, and of
`aries login --workload`; the exchange at `/oauth/token` and its
arguments do not change. Slice 4 checks that against rule 10 and
`internal/proto` before it is built, and decision 85 ("no Kubernetes in
v1.0.0") is the maintainer's to revisit: question 8.

## 11. The evaluator's path: kind or k3d in one command

The maintainer's addition: the chart on a local cluster in one command,
with no manual key or certificate step, ending with an `aries` setup
ready to paste, as the Docker quickstart (ar-6pq543gr) does for
compose. Since the chart runs no Postgres, the evaluator's Postgres
comes from a separate example, never the chart's default.

**One script, `deploy/helm/aries/examples/kind/up.sh`** (POSIX shell,
shellcheck'd like the rest), with `down.sh` beside it, needing `kind`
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
   to the guide by a test as `install-server.sh`'s is). Lost with the
   cluster, and named a fixture in every comment, as
   `deploy/docker` is.
3. **The certificate.** A test CA and a server certificate for
   `localhost`, both P-384 (PQ-6, PQ-9), made by `openssl` into a
   directory under the user's data directory, mode 0700, and loaded as
   a `kubernetes.io/tls` Secret; the CA's file is what `server.ca`
   names. As the Docker entrypoint does, with the curve raised.
4. **The first admin's key.** The evaluator's own P-384 key, made with
   `ssh-keygen -t ecdsa -b 384` in that directory if none is given;
   its public half into a Secret as an `authorized_keys` line, for a
   `post-install` hook Job that runs `ariesd control init
   --authorized-keys` with it and adopts the first project.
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
publishing (an OCI chart in GHCR) is part of this, are question 9 and
10.

## 12. CI jobs and agents in pods, and the dispatcher

**A CI job or an agent in a pod** (the epic's slice 5) runs `aries`
from an image that has it, signs in by §10 and works as in any CI job
([ci.md](../ci.md)). What a pod changes:

- **`ARIES_SESSION`**: set per Job, from the Job's name or the pod's
  uid through the downward API, so that two pods of one principal are
  two sessions. A pod's host name is its own and random, so under
  `record_machine: hash` each pod is a new machine, which is what one
  wants of jobs that do not share work.
- **`ARIES_DATA_DIR`** on an `emptyDir`, which holds the sign-in, the
  outbox and the cache, mode 0700. The outbox on an `emptyDir` dies with
  the pod, so a write queued and not yet replayed is lost; a Job sets
  `ARIES_NO_QUEUE=1` and fails loudly instead, and an agent pod that
  must survive the server's absence puts the data directory on a
  PersistentVolumeClaim of its own. The example takes `ARIES_NO_QUEUE`.
- **An agent harness in a pod** (Claude Code headless) needs what
  setup.md lists for a cloud environment: `aries` on `PATH`, a
  `.aries.yaml`, the MCP entry, the hooks and the guard. `aries doctor`
  runs as the pod's first step and stops the Job at the first broken
  link. The provider's API key is a Secret in the environment, which
  setup.md §6 already treats as a key in a shared environment.
- **The image** for such pods is the user's, not the release's: the
  release publishes no `aries` image. Whether it should, as a base for
  CI and agent pods, is question 11.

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
the run-slot lock) are built here as permanent Aries parts. Question 12
asks the maintainer to confirm.

## 13. Questions for the maintainer

Each has a recommendation; none is decided.

1. **Probes.** Add `ariesd probe live|ready`, an exec probe that reads
   the loopback listener from inside the pod, and keep the listener
   loopback-only (§5)? *Recommended:* yes.
2. **Prometheus scraping.** OTLP push by default; for a cluster that
   only scrapes, a Collector sidecar the chart pins, or a second opt-in
   `/metrics` listener on the pod's address behind a NetworkPolicy
   (§5)? *Recommended:* the sidecar, which changes no rule of the
   product.
3. **Secret volumes and the 0600 checks.** If slice 2 finds Secret
   files group-readable or root's (§6): copy them into a memory
   `emptyDir` at 0600 by a mode of `ariesd`'s own, accept a read-only
   file readable by the process's own group alone, or move the secrets
   to the environment and projected volumes? *Recommended:* decide on
   slice 2's evidence; the copy if a change to the checks is not
   wanted.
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
7. **Kubernetes' RS256 tokens and PQ-5.** PQ-5 refuses providers' ES256
   after 31 March 2027. Does that cover RS256, which clusters sign
   service account tokens with by default (§10)? *Recommended:* treat
   RS256 as PQ-5 treats ES256, named in R1's notes, since no cluster
   signs these tokens post-quantum today; the `kubernetes` kind then
   ships knowing its date.
8. **The `kubernetes` workload kind, bound by TokenRequest, and
   decision 85.** Build it in 1.x as designed in §10, or before v1.0.0,
   revisiting decision 85's "no Kubernetes in v1.0.0"? *Recommended:*
   after v1.0.0 unless a user asks first; the `oidc` kind covers a Job
   that signs in once meanwhile.
9. **The evaluator's Postgres.** An example manifest beside the chart
   (`deploy/helm/aries/examples/kind/postgres.yaml`), never a
   dependency or subchart, pinned as the Docker test server's is
   (§11)? Or a subchart off by default, which the epic's "the chart runs
   no Postgres" rules out? *Recommended:* the example manifest.
10. **Publishing the chart.** As an OCI artifact in GHCR at each
    release, signed and pinned by digest like the image, or only from
    the repository at a tag? *Recommended:* from the repository at a
    tag first; OCI once the image is public.
11. **An `aries` image** for CI and agent pods (§12)? *Recommended:*
    not now; the example Job installs the release with `install.sh`,
    verified, into the user's own image.
12. **The dispatcher in the cluster.** Defer slice 6 to Bearings' B0,
    as §12 argues? *Recommended:* yes.
13. **The values schema and `ariesd.yaml`.** The chart renders the keys
    it owns (`transports`, `https`, `telemetry.listen`, `socket`) and
    passes a free-form `config:` block for the rest, which `ariesd`
    checks at start with its own refusals and fixes; or it models every
    setting in its schema? *Recommended:* the pass-through, so that
    the chart and server.md's Settings table cannot drift.

## 14. Slices

The epic's, with what this design adds to each:

| Slice | What | Adds |
|---|---|---|
| 1 | This design | |
| 2 | The `ariesd` chart, its install on kind in CI, the evaluator's script | `ariesd probe` (Q1), the migration plan from the binary in hand (§8), the pre-upgrade Job (Q5), the run of §6's modes first (Q3), the throwaway Postgres example (Q9), docs/deploy/kubernetes.md's first part |
| 3 | Sextant in the chart, off by default | Its image (Q6) and its probe |
| 4 | The `kubernetes` workload kind | TokenRequest on the standard library, the Role, the claims (§10, Q7, Q8) |
| 5 | CI jobs and agents in pods | The example Job with `ARIES_SESSION`, `ARIES_DATA_DIR` and `ARIES_NO_QUEUE` (§12) |
| 6 | The dispatcher in the cluster | Deferred to Bearings' B0 (Q12) |
| 7 | Docs | docs/deploy/kubernetes.md whole, server.md's table of deployments, the README's map |

Slice 2 ships on its own, as the epic says, and needs none of 3 to 7.
Each slice that adds an image or an Action admits it by `deps.allow`
and the cooldown (rule 4); nothing in the chart's defaults names a real
host, principal or account (rule 1); and no secret is in the values,
the ConfigMap or an argv (rule 2).
