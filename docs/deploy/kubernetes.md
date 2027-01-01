# Kubernetes

A Helm chart, [`deploy/helm/aries`](../../deploy/helm/aries), runs
`ariesd` in a cluster: one replica, over HTTPS, with Postgres outside
the chart, `ariesd control init` as a hook before the first start, and a
dump before every upgrade that migrates. The design is
[kubernetes.md](../design/kubernetes.md), and what is still to come is
listed [at the end](#not-yet-in-the-chart).

The chart is used from the repository at a tag. A release will also
publish it, signed, as an OCI artifact
([kubernetes.md §11](../design/kubernetes.md#11-the-evaluators-path-kind-or-k3d-in-one-command)).

## Evaluate it on kind

One command, from a checkout, makes a kind cluster of its own, a
throwaway Postgres, every Secret, the install, and an `aries` signed in
to it:

```sh
deploy/helm/aries/examples/kind/up.sh
```

It needs `kind`, `docker`, `kubectl`, `helm`, OpenSSL 3 and
`ssh-keygen` on `PATH`, and `aries` or Go (it builds `aries` from the
checkout when there is none), and says which one is missing and how to
get it. It takes a few minutes, most of them building the `ariesd`
image, which it loads into the node until a release publishes the
image for anyone to pull. It ends by printing the server, the project,
your key, what it made and where, and how to use, upgrade and remove
it. **This is for evaluation, never production.** Its Postgres is a
test fixture, one pod whose data, on a 1 GiB claim, is lost with the
cluster or with `down.sh`.

What it does, in order:

1. **The cluster**: a kind cluster named `aries-eval`, with the node
   port 30443 mapped to `127.0.0.1:8443`. It refuses a kind cluster of
   that name that it did not make, and keeps the cluster's admin
   credential only while it runs (`kind get kubeconfig --name
   aries-eval` gives it again).
2. **A test CA and certificates**: a P-384 CA, a certificate for
   `localhost` that ariesd serves, and one for the Postgres fixture, all
   valid for 30 days. The CA's key is deleted when the script ends, so
   nothing can be signed with it later.
3. **The Secrets**, made in the cluster from generated values and passed
   on stdin, never on a command line: the DSN, with
   `sslmode=verify-full` and the CA; Postgres's passwords and its
   certificate; ariesd's certificate; the stand-in key; and the CA.
4. **Your key**: a P-384 key, `DIR/admin.key`, unless `--key` names
   one of yours, and an `authorized_keys` ConfigMap that makes it the
   server's admin, `admin` (`--principal` names another).
5. **The Postgres fixture** ([`postgres.yaml`](../../deploy/helm/aries/examples/kind/postgres.yaml)),
   with the role and database of
   [step 2](../server.md#2-create-the-role-and-the-database), serving
   TLS 1.3 alone over TCP, with its data on a 1 GiB claim,
   `postgres-fixture-data`, so that it outlives the pod; and another,
   `aries-dumps`, for the dumps taken before an upgrade.
6. **The chart**, with [`values.yaml`](../../deploy/helm/aries/examples/kind/values.yaml)
   beside the script and `DIR/install.yaml`, which it writes: the image,
   the project's UUID, the admin and the port. `control init` runs as
   its pre-install hook, then ariesd starts.
7. **aries, signed in**: `DIR/.aries.yaml` names the server, and the CA
   and your key by paths relative to `DIR`, as aries takes them; a key
   of yours outside `DIR` is named by `ARIES_KEY_FILE` instead, which
   the script prints. It then runs `aries ready` against the server.

Outside the cluster it leaves only `DIR`, mode 0700: the CA's
certificate, your key if it made it, `.aries.yaml`, `install.yaml` and
its state. It keeps no credential of the cluster's. `DIR` is
`~/.local/share/aries/kind-eval` unless `--dir` names another, which
must be new or empty: it refuses a directory that holds anything but
the key an earlier evaluation left.

It changes nothing it did not make. It refuses a kind cluster of its
name that exists already, and, with `--context`, a release `aries` in
the namespace `aries` or any object of the names it makes there; a
namespace `aries` that exists already is used only after asking.

| Flag | What |
|---|---|
| `--yes` | Ask nothing: the answer to every question is yes |
| `--context NAME` | A cluster of yours, by its kubectl context, instead of a kind cluster: it asks before it installs into it, and needs `--image`. It runs `kubectl port-forward` to check the sign-in, and prints the line to run it yourself |
| `--dir DIR` | Where it keeps what is not in the cluster |
| `--image REPO@sha256:…` | An ariesd image by digest, instead of one built from the checkout |
| `--key FILE` | Your own P-384 private key |
| `--principal NAME` | The admin's name (default `admin`) |
| `--port N` | The host's port for the server (default 8443) |
| `--cluster NAME` | The kind cluster's name (default `aries-eval`) |

Then, in `DIR`:

```sh
aries ready
aries create "Try aries" -t task
```

Every `kubectl` and `helm` command it prints names the cluster's
context, so none reaches whatever context is current. A kind cluster's
context is `kind-aries-eval`, in your kubeconfig once you run
`kind export kubeconfig --name aries-eval`. Upgrade it, which takes a
dump to `aries-dumps` first if the new ariesd migrates the database:

```sh
kind export kubeconfig --name aries-eval    # once
helm upgrade aries deploy/helm/aries --kube-context kind-aries-eval -n aries \
  -f deploy/helm/aries/examples/kind/values.yaml -f DIR/install.yaml \
  --wait --timeout 65m
```

Remove it: `deploy/helm/aries/examples/kind/down.sh`, after asking,
deletes the kind cluster it made. With `--context`, it uninstalls the
release and deletes the namespace `aries` if up.sh made it, and
otherwise each object up.sh made there by name, the hooks' Jobs and
ConfigMap among them, leaving the namespace and the rest of it. Then it
removes up.sh's files from `DIR` by name, and `DIR` if up.sh made it;
`--keep` keeps the key up.sh made, for the next evaluation. It reads
what to remove from `DIR/state`.

The rest of this page installs the chart by hand, as on a cluster of
your own.

## What the chart runs

- **One replica, `Recreate`.** `ariesd` is the one writer of each
  schema, and a second `ariesd` on the same control store refuses to
  start ([One writer for each project](../server.md#one-writer-for-each-project)).
  So `replicas` is held to 1, and an upgrade stops the old pod before
  the new one starts. Clients queue their writes meanwhile.
- **The image by digest.** `image.digest` is required and the chart names
  no tag. A release's summary gives the digest
  ([Production ariesd image](ariesd-image.md)).
- **HTTPS alone**, on port 8443 in the pod, behind a `ClusterIP` Service
  on 443 (`service.type: LoadBalancer` for one with an external
  address), or plain HTTP on 8080 to an Ingress that ends TLS
  ([Behind a proxy](#behind-a-proxy)). There is no SSH: a pod has no sshd.
- **Many projects.** The chart sets `control_schema`, so the server is
  one of [many projects](../server.md#serving-many-projects), and runs
  `ariesd control init` as a `pre-install` hook Job before the
  Deployment exists ([Install](#install)).
- **A dump before an upgrade that migrates**, by a `pre-upgrade` hook
  Job, and the upgrade refused when the dump fails ([Upgrades](#upgrades)).
- **Postgres outside.** The chart runs no database. ariesd's role is the
  one [step 2](../server.md#2-create-the-role-and-the-database) makes,
  on a Postgres the pod can reach, or a
  [managed service](../server.md#managed-services).
- **The restricted Pod Security Standard.** It runs as uid and gid 65532,
  not as root, with a read-only root file system, no capabilities, no
  privilege escalation, and seccomp and AppArmor `RuntimeDefault`
  (`appArmor.type: Localhost` names a profile your nodes have loaded).
  No service account token is mounted: ariesd calls no Kubernetes API.
  A node whose kernel has no AppArmor, such as a kind node on a host
  without it, rejects the pod at admission with `Cannot enforce
  AppArmor: AppArmor is not enabled on the host`, and its ReplicaSet
  makes a new pod every second; there, set `appArmor.enabled: false`
  and the pod asks for no profile.

## TLS

Two modes, `tls.mode`:

- **`files`, the default and the recommended one.** ariesd ends TLS
  itself, with the pair in `tls.secretName`: TLS 1.3 with
  `X25519MLKEM768`, and the key proof bound to the client's TLS session,
  as on a machine. To reach it from outside the cluster, forward TLS
  unopened: a `LoadBalancer` Service, a Gateway's `TLSRoute`, or an
  Ingress controller's passthrough mode.
- **`proxy`, behind an Ingress or a proxy that ends TLS**
  ([Behind a proxy](#behind-a-proxy)). It works, with what
  [server.md's Behind a proxy](../server.md#behind-a-proxy) says, and the
  key proof is not bound to the client's TLS session: use passthrough
  when you can.

ACME is not offered: cert-manager does its job with a P-384 key.

## Behind a proxy

With `tls.mode: proxy`, ariesd serves plain HTTP on `tls.proxy.port`
(8080) to the addresses in `tls.proxy.trusted`, and closes any other
connection unanswered. An Ingress controller's pods get their addresses
from the pod network, which changes as they restart, so `trusted` names
the pod network's CIDR, and every pod in it could claim to be the proxy.
What keeps them out is the chart's NetworkPolicy, which it renders in
this mode and which admits only `networkPolicy.proxyFrom` to ariesd's
port:

```sh
helm install aries deploy/helm/aries -n NS \
  … the values of Install, less tls.secretName … \
  --set tls.mode=proxy \
  --set 'tls.proxy.trusted={10.244.0.0/16}' \
  --set 'networkPolicy.proxyFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=ingress-nginx' \
  --set 'networkPolicy.proxyFrom[0].podSelector.matchLabels.app\.kubernetes\.io/name=ingress-nginx' \
  --set 'networkPolicy.postgres.to[0].ipBlock.cidr=10.0.5.10/32' \
  --set ingress.enabled=true --set ingress.className=nginx \
  --set ingress.tlsSecretName=aries-tls
```

The policy, `RELEASE`, selects ariesd's pods alone:

- **Ingress**: ariesd's port from `networkPolicy.proxyFrom`, and nothing
  else. kubelet's exec probes need no network.
- **Egress**: DNS (`networkPolicy.dns`, kube-dns's labels by default),
  Postgres (`networkPolicy.postgres.to`, required, on its `port`), and
  `networkPolicy.extraEgress`, each a NetworkPolicy egress rule, for what
  else ariesd reaches: identity providers' discovery and keys, an OTLP
  endpoint, the event sink. Nothing else leaves the pod.

The install refuses proxy mode without `tls.proxy.trusted`,
`networkPolicy.proxyFrom` or `networkPolicy.postgres.to`, naming each;
a `proxyFrom` peer that selects a whole namespace, the whole cluster or
every address (a selector with no `matchLabels` or `matchExpressions`,
or an `ipBlock` wider than `/8` for IPv4 or `/16` for IPv6), since the
policy would then admit everyone; a
`service.type` other than `ClusterIP`, which would publish plain HTTP
outside the cluster; `podLabels` that change the labels the policy
selects ariesd by; and a selector label or annotation whose value is not
a string (give it with `--set-string`, or quote it).
A NetworkPolicy does nothing unless the cluster's network plugin
enforces it. On a cluster whose plugin does not, `networkPolicy.enforced:
false` installs proxy mode without the policy, and the install's notes
warn that any pod in the CIDR can then claim to be the proxy; switch to
passthrough there instead if you can. The same policy is available with
`files` too, off by default: `networkPolicy.enabled: true`, with
`networkPolicy.from` for who may reach port 8443 (empty: anyone).

**The proxy's TLS is the one clients check.** Every `aries`, Sextant and
aries-relay refuses a server that offers no hybrid key exchange, and
behind a proxy the server they shake hands with is the proxy. So the
controller must offer TLS 1.3 with `X25519MLKEM768`, which needs a TLS
library that has it, such as OpenSSL 3.5 or later; ingress-nginx's
controller ConfigMap sets them with `ssl-protocols: "TLSv1.3"` and
`ssl-ecdh-curve: "X25519MLKEM768"`. ariesd builds no TLS in this mode,
so the chart sets neither `https.tls.min_version` nor `key_exchange`,
and refuses both in `config:`. Check the controller:

```sh
openssl s_client -connect aries.example.com:443 -tls1_3 -groups X25519MLKEM768 </dev/null | grep 'Negotiated TLS1.3 group'
```

**What the Ingress must also do** (server.md's list): pass the WebSocket
upgrade on `/v1/connect` (ingress-nginx does by itself), keep an idle
connection at least 60 seconds, and set the limits per client address
that ariesd no longer can, since every connection it sees is the
proxy's. With ingress-nginx, in `ingress.annotations`:

```yaml
nginx.ingress.kubernetes.io/proxy-read-timeout: "75"
nginx.ingress.kubernetes.io/proxy-send-timeout: "75"
nginx.ingress.kubernetes.io/limit-connections: "64"    # https_conns_per_addr
nginx.ingress.kubernetes.io/limit-rps: "10"            # /v1/connect: 10 a second held,
nginx.ingress.kubernetes.io/limit-burst-multiplier: "20"  # a burst of 200
```

ingress-nginx limits a whole Ingress alike; server.md's tighter limit on
`/oauth/authorize` and `/oauth/token` (1 a second, a burst of 30) needs
a second Ingress of your own for those two paths, with `limit-rps: "1"`
and `limit-burst-multiplier: "30"`.

## Telemetry and the Collector

ariesd pushes metrics, traces and log records over OTLP from the
`OTEL_*` variables in `env` ([Observability](../server.md#observability)),
and its `/metrics` answers on the pod's loopback alone. For a cluster
whose Prometheus scrapes, `collector.enabled: true` adds the
OpenTelemetry Collector as a sidecar, off by default, pinned by digest:

- It scrapes ariesd's `/metrics` at `127.0.0.1:9464`, in the pod's own
  network namespace, so the listener stays on loopback, and serves the
  figures, under the names the [alert rules](../../deploy/observability/alerts.yaml)
  use, on the pod's port 9090 (`collector.prometheus`). ariesd then pushes
  no metrics of its own (`OTEL_METRICS_EXPORTER=none`).
- With `collector.otlp.endpoint`, an `https://` URL, it also pushes the
  metrics, and ariesd's traces and log records, which it receives on
  `127.0.0.1:4318`, to that backend, with a bearer token from
  `collector.otlp.tokenSecret`, never in the values.
- Its receivers and processors are
  [deploy/observability's Collector](../../deploy/observability/collector.yaml)'s,
  held to it by a test. It adds nothing to what ariesd exports, which
  carries no text (ids, codes and numbers alone).
- With a NetworkPolicy, port 9090 admits `collector.scrapers` (empty:
  anyone, which proxy mode refuses), and a push needs an `extraEgress`
  rule to the endpoint. An endpoint with a user or password in it is
  refused: the token goes in `collector.otlp.tokenSecret`.

## Postgres

ariesd holds the writer's lock on a connection of its own. A pod on a
node that stops answering (a lost node, a cut network) cannot close it,
and its replacement cannot start until Postgres ends it, which Postgres
does only when TCP's keepalives find the peer gone. Linux's defaults
take over two hours, so set Postgres's own, as the kind example's
fixture does:

```
tcp_keepalives_idle = 60
tcp_keepalives_interval = 10
tcp_keepalives_count = 6
```

Postgres then ends a vanished client's idle connections within two
minutes of its last packet; the writer's lock's connection is idle
between writes. A connection with data sent and not yet acknowledged is
ended instead by the kernel's retransmission timeout
(`net.ipv4.tcp_retries2`, about 15 minutes by default), which
`tcp_user_timeout` shortens. A managed service exposes these as its
parameters.
Measured on kind with ariesd's node cut off: with these, a new pod was
ready on another node about six minutes after the cut, most of it
Kubernetes's five minutes before it evicts a pod of an unreachable node.
With the defaults, the new pod was still refused ten minutes on, in
`CrashLoopBackOff`, its log saying `the control store aries_control is
served by another ariesd on this database`, and would be for over two
hours ([As built](../design/kubernetes.md#14-slices)). That refusal is
the writer's lock doing its job: no two pods ever write.

**A node that comes back does not end it.** The old pod is gone by then,
but its Postgres session, which holds the writer's lock, is not: nothing
at the pod's old address answers, not even with a reset, so Postgres
waits for its keepalive. With Postgres's defaults, losing a node leaves
the server down for up to about two hours and a quarter, whether the
node returns or not. Until then, end the stale session yourself, with
no ariesd running, so that the one you end cannot be a live one's. A
session's address does not tell them apart: every ariesd's
writer's-lock session holds advisory locks, and behind NAT or a managed
service `client_addr` is a node's or a gateway's, which no pod has.

1. **Stop ariesd**: `kubectl -n NS scale deployment/RELEASE --replicas=0`.
2. **Wait until no pod of ariesd exists at all**, a Terminating one
   included:

   ```sh
   kubectl -n NS get pods -l app.kubernetes.io/name=aries,app.kubernetes.io/instance=RELEASE -o wide
   ```

   A pod on the lost node stays listed, Terminating, until its node
   answers. Delete it with `--force --grace-period=0` only once you know
   that node is gone for good (powered off, or removed from the
   cluster): a node that comes back would run it again beside the next
   pod. If you cannot know, wait for the node instead, and do not go on:
   the writer's lock is what keeps two from writing.
3. **End every session of ariesd's writers' locks**, which are now all
   stale, in ariesd's database, as ariesd's role or an administrator:

   ```sql
   SELECT pid, client_addr, backend_start, pg_terminate_backend(pid)
     FROM pg_stat_activity
    WHERE application_name = 'ariesd writer locks' AND datname = current_database();
   ```

   Several rows are usual: one for each ariesd that ran since Postgres
   last noticed one go. If another server of Aries (another release, a
   `control_schema` of its own) uses the same database, its sessions are
   listed too: stop it as well first, or leave out its rows.
4. **Start ariesd again**: `kubectl -n NS scale deployment/RELEASE
   --replicas=1`. It takes the locks at its start.

## Before you install

Make three Secrets in the release's namespace, and the first principals'
keys. None of them goes in the values. `NS` is the namespace:

1. **The DSN**: the whole `postgres://` URL under the key `dsn`, which
   the pod gets as `ARIESD_DSN`. Over TCP, give it `sslmode=verify-full`
   and the CA ([Managed services](../server.md#managed-services)). A
   password goes in the URL's user part, percent-encoded, not in a
   `password=` parameter, which the dump before an upgrade refuses.

   ```sh
   kubectl -n NS create secret generic aries-dsn --from-file=dsn=dsn.txt
   ```

   Postgres's CA, when the DSN needs it as a file, is a Secret of its
   own, named by `postgres.caSecretName` under the key `ca.crt`, and
   mounted at `/etc/aries-pg/ca.crt` in ariesd and both hook Jobs:
   give the DSN `sslrootcert=/etc/aries-pg/ca.crt`.

   ```sh
   kubectl -n NS create secret generic aries-postgres-ca --from-file=ca.crt=ca.pem
   ```

2. **The certificate**: a Secret of type `kubernetes.io/tls` with
   `tls.crt` and `tls.key`, for the name clients reach the server by.
   cert-manager can fill it: its `Certificate` asks for
   `privateKey.algorithm: ECDSA` and `size: 384`. A renewal needs no
   restart, since ariesd reads the pair again when it changes.

   ```sh
   kubectl -n NS create secret tls aries-tls --cert=tls.crt --key=tls.key
   ```

3. **The stand-in key**, which the journal and traces name people by.
   It must outlive every pod and every upgrade: a new key makes every live
   claim and lock someone else's
   ([Settings](../server.md#settings), `record_machine`). Make it once:

   ```sh
   openssl rand -hex 32 |
     kubectl -n NS create secret generic aries-stand-in --from-file=principals.key=/dev/stdin
   ```

4. **The first principals' keys**: a ConfigMap whose key
   `authorized_keys` holds a line for each, in the form
   `ariesd control init` imports ([Opt in](../server.md#opt-in)). Public
   keys only, so a ConfigMap, named by
   `controlInit.authorizedKeys.configMapName`. P-384 keys, as
   `ssh-keygen -t ecdsa -b 384` makes them:

   ```sh
   printf 'restrict,command="/usr/local/bin/ariesd stdio --principal alice" %s\n' \
     "$(cut -d' ' -f1,2 alice.pub)" >authorized_keys
   kubectl -n NS create configmap aries-authorized-keys --from-file=authorized_keys
   ```

5. **Where upgrades are dumped** ([Upgrades](#upgrades)): a
   PersistentVolumeClaim in the namespace, for `upgradeDump.mode: pvc`,
   which the chart never deletes, or a managed service's snapshots, for
   `upgradeDump.mode: snapshot`. The install refuses neither.

ariesd refuses a key's file that its group or others may read. A
Secret's files are group-readable to the pod's `fsGroup`, so an init
container copies the certificate and the stand-in key into a memory
`emptyDir` first, at mode 0600 and ariesd's own, with
`ariesd secrets copy` ([ariesd commands](../server.md#ariesd-commands)).
ariesd reads only the copies. The DSN is not copied: it comes from the
environment.

A sidecar, `secrets-watch`, runs the same command with `--watch` for
the pod's life. kubelet updates a Secret's volume about a minute after
the Secret changes; the sidecar reads the files again every
`secretsWatch.interval` (30s), replaces the copies that changed, and
ariesd reads the pair again at the next handshake, so a renewal reaches
it with no restart. A read that fails, such as a Secret missing a key,
is logged in the sidecar's log (`secrets copy: copy failed; will
retry:`), writes nothing and leaves the last copies in place.

## Install

```sh
helm install aries deploy/helm/aries -n NS \
  --set image.digest=sha256:… \
  --set host=aries.example.com \
  --set tls.secretName=aries-tls \
  --set dsn.secretName=aries-dsn \
  --set principalsKey.secretName=aries-stand-in \
  --set 'admins={alice}' \
  --set project.id=7c0e9f3a-2b4d-4e6f-8a1b-3c5d7e9f1a2b \
  --set project.name=web \
  --set controlInit.authorizedKeys.configMapName=aries-authorized-keys \
  --set upgradeDump.mode=pvc \
  --set upgradeDump.pvc.claimName=aries-dumps \
  --wait --timeout 10m
```

`project.id` is a UUID of your own (`uuidgen` makes one), and
`project.name` a code name.

A server of many projects starts only once its control store exists, so
the install runs `ariesd control init` first, as a `pre-install` hook
Job, `RELEASE-control-init`: it makes the control store, adopts the
first project from the database the DSN names, and imports the
ConfigMap's principals and keys as its members
([Opt in](../server.md#opt-in)). helm creates nothing else until it
succeeds, so the Deployment never starts without it. It runs with the
Deployment's image, security context and Secret copy, and its own copy
of `ariesd.yaml`, a hook ConfigMap `RELEASE-hooks`, since the release's
own ConfigMap does not exist yet.

It runs at install alone, not at an upgrade. Run against a database
that has them already, as by a reinstall, it adds nothing already there
and undoes nothing an admin changed since, and says so:
`principals: 0 added, 1 already there; …`. The Job is kept after it
ends, until the next install replaces it, so its log can be read:

```sh
kubectl -n NS logs job/aries-control-init -c control-init
kubectl -n NS rollout status deployment/aries
kubectl -n NS logs deployment/aries -c ariesd
```

If it fails, the install fails, and the log says why with a fix, such
as a Postgres the Job cannot reach or a `project.name` that differs
from the one the project was adopted with.

## Upgrades

An upgrade is `helm upgrade` with a new `image.digest`. The new pod runs
the release's migrations at its start, and migrations only go forward:
after one ran, the way back is a dump, restored
([Restore](../server.md#restore)), then `helm rollback`. So, as
`ariesd upgrade` does on a machine, **no upgrade that migrates is
installed without a fresh dump**.

```sh
helm upgrade aries deploy/helm/aries --kube-context CONTEXT -n NS \
  -f values.yaml --set image.digest=sha256:… --wait --timeout 65m
```

helm waits for a hook only as long as `--timeout`, 5 minutes by
default, and the dump may take up to `upgradeDump.activeDeadlineSeconds`
(an hour), so give `--timeout` the deadline and a margin: 65m for the
default. Name the context, so that the upgrade reaches the cluster you
mean.

**From a release of the chart's first part**, which had no hooks, an
upgrade is refused until the values this part requires are set:
`project.id` and `project.name` (the project the server already serves),
`controlInit.authorizedKeys.configMapName` (read only by the install's
hook, so any ConfigMap of the form, even one with the lines you already
imported), and `upgradeDump.mode` with its claim or snapshot. The
refusal names each.

Before helm changes anything, a `pre-upgrade` hook Job,
`RELEASE-upgrade-dump`, runs while the old pod still serves:

1. **The plan**, in the new image:
   [`ariesd migrations --plan --out`](../server.md#ariesd-status) compares
   the new binary's migrations with the database's, read only.
2. **The dump**, in the official Postgres image, pinned by digest at the
   major version Aries tests, for its `pg_dump`
   ([`files/dump.sh`](../../deploy/helm/aries/files/dump.sh)):
   - Nothing to migrate: no dump (`no dump taken`), unless
     `upgradeDump.always` is true.
   - Migrations to run, `upgradeDump.mode: pvc`: `pg_dump` of the whole
     database in custom format to the claim, as
     `aries-TIME-rREVISION.dump`, mode 0600, read back with
     `pg_restore --list` and synced before it is kept. Then only the
     newest `upgradeDump.keep` dumps (5) of that name stay; any other
     file on the claim is left alone. The DSN's password reaches
     `pg_dump` in `PGPASSWORD`, never on its command line, and a DSN
     with a `password=` or `sslpassword=` parameter is refused.
   - Migrations to run, `upgradeDump.mode: snapshot`: no dump of its own,
     but `upgradeDump.snapshot.takenAt` must say when your managed
     service's snapshot was taken, RFC 3339, within the hour, as
     `ariesd upgrade --dump` asks of a dump.

If any step fails, the Job fails with a `fix:` line in its log, helm
stops the upgrade, and the running release is left as it was: no pod is
replaced and nothing migrates. A schema newer than the new image, which
it would refuse to start on, is refused here too. Read the Job's log:

```sh
kubectl -n NS logs job/aries-upgrade-dump -c plan
kubectl -n NS logs job/aries-upgrade-dump -c dump
```

The dump's `pg_dump` dumps a server of its major version or older; for
a newer Postgres, set `upgradeDump.image` to that version's image, by
digest. The Job's pod runs as uid 65532, as ariesd's does, so the claim
must be writable by it, which `fsGroup` 65532 gives on most storage.

**What `helm uninstall` leaves.** helm does not delete a hook's
objects with the release: the Jobs `RELEASE-control-init` and
`RELEASE-upgrade-dump`, and the ConfigMap `RELEASE-hooks`, which holds
`ariesd.yaml` (no secret), stay until the next install or upgrade
replaces them, or you delete them. So do the Secrets, the keys'
ConfigMap and the dumps' claim, which are yours.

```sh
kubectl -n NS delete job/aries-control-init job/aries-upgrade-dump configmap/aries-hooks --ignore-not-found
```

## Values

A few values at the top for a first install, and `config:` for every
other setting of `ariesd.yaml`:

| Value | What | Default |
|---|---|---|
| `image.repository`, `image.digest` | The image, by digest alone | `ghcr.io/ariesworx/ariesd`, none (required) |
| `host` | The name clients reach, which gives `public_urls`: `https://HOST`, with `:PORT` when `service.port` is not 443 | none (required) |
| `publicUrls` | In place of `host`'s, for a server reached by several URLs | `[]` |
| `tls.mode`, `tls.secretName` | `files`, from a `kubernetes.io/tls` Secret, or `proxy` ([Behind a proxy](#behind-a-proxy)) | `files`, none (required with `files`) |
| `tls.proxy.trusted`, `tls.proxy.port` | With `proxy`: the addresses or CIDRs the proxy connects from, and ariesd's plain HTTP port | none (required with `proxy`), 8080 |
| `networkPolicy.enabled`, `networkPolicy.enforced` | The NetworkPolicy with `files`; with `proxy` it always renders, unless `enforced` is false, which the notes warn of | `false`, `true` |
| `networkPolicy.proxyFrom`, `networkPolicy.from` | Who may reach ariesd's port: the proxy's peers with `proxy`, anyone in `from` with `files` (empty: anyone) | none (required with `proxy`), `[]` |
| `networkPolicy.dns`, `networkPolicy.postgres.to`, `.port`, `networkPolicy.extraEgress` | Where ariesd may connect: DNS, Postgres, and each further egress rule | kube-dns, none (required when the policy renders), 5432, `[]` |
| `ingress.enabled`, `.className`, `.annotations`, `.tlsSecretName` | An Ingress, with `proxy` alone, for `host`, serving the Secret named | `false` |
| `collector.enabled`, `collector.image` | The Collector sidecar, by digest, with a `pullPolicy` of its own | `false`, deploy/docker's pin, `IfNotPresent` |
| `collector.prometheus.enabled`, `.port`, `collector.scrapers` | The figures for a Prometheus that scrapes, on the pod's port, and who may scrape with a policy | `true`, 9090, `[]` |
| `collector.otlp.endpoint`, `collector.otlp.tokenSecret` | An `https://` OTLP backend, and the Secret and key of its bearer token | none |
| `collector.resources` | The sidecar's requests and limits | 20m and 64 MiB, at most 320 MiB |
| `dsn.secretName`, `dsn.key` | The Secret and key that hold the DSN | none (required), `dsn` |
| `principalsKey.secretName`, `principalsKey.key` | The stand-in key's Secret | none (required), `principals.key` |
| `secretsWatch.interval`, `secretsWatch.resources` | How often the sidecar reads the Secrets again (1s to 1h; the install refuses anything else, which would leave the sidecar crash-looping), and its requests and limits, which the one-shot copy shares | 30s; 5m and 16 MiB, at most 64 MiB |
| `admins` | The server's admins, by principal | `[]` |
| `controlSchema` | The control store's schema | `aries_control` |
| `project.id`, `project.name` | The first project, which `control init` adopts: a UUID and a code name | none (required) |
| `controlInit.authorizedKeys.configMapName`, `.key` | The ConfigMap of the first principals' `authorized_keys` lines | none (required), `authorized_keys` |
| `controlInit.backoffLimit`, `controlInit.activeDeadlineSeconds` | The `control init` Job's retries and deadline | 2, 300 |
| `postgres.caSecretName`, `postgres.caSecretKey` | A Secret with Postgres's CA, mounted at `/etc/aries-pg/ca.crt` | none, `ca.crt` |
| `upgradeDump.mode` | `pvc` or `snapshot` ([Upgrades](#upgrades)); the install refuses neither | none (required) |
| `upgradeDump.pvc.claimName` | The claim dumps are kept on, with `pvc` | none (required with `pvc`) |
| `upgradeDump.keep` | The newest dumps kept on the claim | 5 |
| `upgradeDump.snapshot.takenAt` | When the managed snapshot was taken, RFC 3339, with `snapshot` | none |
| `upgradeDump.always` | Dump at every upgrade, whether or not it migrates | `false` |
| `upgradeDump.image` | The image with `pg_dump`, by digest | the official `postgres` image at the tested major version |
| `upgradeDump.backoffLimit`, `.activeDeadlineSeconds`, `.resources` | The dump Job's retries, deadline, and requests and limits | 0, 3600; 50m and 64 MiB, at most 512 MiB |
| `config` | Any other setting ([Settings](../server.md#settings)), checked by ariesd at start | `{}` |
| `service.type`, `service.port`, `service.nodePort` | `ClusterIP`, `LoadBalancer`, or `NodePort` with its `nodePort` (30000 to 32767), and the Service's port | `ClusterIP`, 443, none |
| `probeTimeout`, `probes.*` | The probes' budgets ([below](#probes)) | |
| `resources` | Requests and limits | 50m and 64 MiB, at most 512 MiB |
| `terminationGracePeriodSeconds` | Above `events.drain_timeout` and telemetry's last export | 90 |
| `appArmor.enabled`, `appArmor.type`, `appArmor.localhostProfile` | Whether the containers ask for an AppArmor profile, and which: `RuntimeDefault`, or `Localhost` with a profile the nodes have loaded | `true`, `RuntimeDefault` |
| `env`, `envFrom` | `OTEL_*` variables for OTLP push, and a Secret for a backend's token | `[]` |

`config:` may not set what the chart owns: `transports`, `socket`,
`control_schema`, `dsn`, `admins`, `https.listen`, `https.public_urls`,
`https.tls.mode`, `https.tls.files`, `https.tls.proxy`,
`telemetry.listen` and `telemetry.principals_key`, nor, with `proxy`,
`https.tls.min_version` or `key_exchange`. The install refuses them with
the value to use. Everything else is passed as it is, such as `https.tls.min_version:
"1.3"` or `limits:`, and ariesd refuses a setting it does not know, with
a fix, at start.

## Probes

kubelet's HTTP probes connect to the pod's address, and ariesd's
`/healthz` and `/readyz` answer on loopback alone
([The listener](../server.md#the-listener-metrics-to-scrape-and-health)).
So the probes are exec probes: `ariesd probe live` or `ariesd probe ready`
runs in the pod and asks the listener, which the chart always puts on
`127.0.0.1:9464`.

| Probe | Command | Every | Fails after | What it says |
|---|---|---|---|---|
| Startup | `probe live` | 10s | 60 failures, ten minutes | The process answers. The long budget lets a start that migrates many projects finish |
| Liveness | `probe live` | 20s | 3 failures | The process answers. A daemon that loses Postgres stays alive, and is not restarted for it |
| Readiness | `probe ready` | 10s | 3 failures | The store is open and serving, so the Service sends traffic. Not ready while starting, stopping or away from Postgres |

Each probe waits `probeTimeout` (800ms) for its answer, and kubelet's
`timeoutSeconds` (2) is more, so that the probe's reason reaches the
pod's events before kubelet gives up on it. Change them together.

What a probe's failure looks like:

- **Startup never passes**: the pod restarts, and its log says why. A
  common reason is a Postgres the pod cannot reach, or a clock behind the server's history
  ([The server's clock](../server.md#the-servers-clock)). Look at the
  node's time service first.
- **Readiness fails after a start**: `kubectl describe pod` shows the
  probe's line, such as Postgres being away. The pod stays running and
  becomes ready again by itself.

`kubectl exec deploy/aries -c ariesd -- /usr/local/bin/ariesd status
--config /etc/aries/ariesd.yaml` prints the daemon's
[status report](../server.md#ariesd-status).

## Tested on kind

`.github/workflows/kubernetes.yml` runs the evaluator's path every
night, and on a pull request that changes the chart or what it runs:
`helm lint`, `deploy/helm/ci/template.sh`, which renders the chart in
each mode and checks every refusal with `helm template` alone, then
`up.sh --yes` as [above](#evaluate-it-on-kind), so the
path a person takes is the tested one, with `aries` built from the
checkout. Then `deploy/helm/ci/kind.sh` checks what `up.sh` does not:

- The probes as kubelet runs them, and `ariesd status`.
- `control init` ran once, as the pre-install hook, and adopted the
  project.
- A new certificate in the TLS Secret reaches ariesd through the
  sidecar: a TLS 1.3 handshake with `X25519MLKEM768` through kind's port
  mapping until ariesd serves it, with ariesd not restarted and no
  failed reload in its log.
- An upgrade with nothing to migrate takes no dump; one with
  `upgradeDump.always` writes one to the claim, read back, and leaves
  ariesd's pod as it was.
- With Postgres scaled to nothing, an upgrade is refused by its hook,
  with a fix in the Job's log, and the Deployment is left unchanged.
- A reinstall on the same database runs `control init` again, which adds
  nothing, and `aries` still signs in.
- An upgrade to `tls.mode: proxy` behind an nginx of the test's own
  (`deploy/helm/ci/proxy.yaml`, TLS 1.3 alone): `aries` signs in through
  it, the proxy negotiates `X25519MLKEM768`, and the NetworkPolicy is
  enforced both ways. A pod without the proxy's label cannot reach
  ariesd's port, and the same pod with it can, which shows the first is
  the policy's doing. A pod with ariesd's labels reaches Postgres and
  neither the API server nor an address outside the cluster. kind's own
  network plugin, kindnet, enforces NetworkPolicy.
- The Collector: its port serves ariesd's `aries_` figures to a pod the
  policy names as a scraper, and to no other.

kind, helm and the node image are pinned by checksum and digest, and the
job ends with `down.sh --yes`. Its `measure` job, run by hand or on a
pull request labeled `kubernetes-measure`, takes the design's
measurements on a cluster of three nodes (`deploy/helm/ci/measure.sh`).

## Not yet in the chart

- Postgres's client certificate as a file (its CA is
  `postgres.caSecretName`).
