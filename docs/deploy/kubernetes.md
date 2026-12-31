# Kubernetes

A Helm chart, [`deploy/helm/aries`](../../deploy/helm/aries), runs
`ariesd` in a cluster: one replica, over HTTPS, with Postgres outside
the chart. This is its first part, the install and the probes. The
design is [kubernetes.md](../design/kubernetes.md), and what is still to
come is listed [at the end](#not-yet-in-the-chart).

The chart is used from the repository at a tag. A release will also
publish it, signed, as an OCI artifact
([kubernetes.md §11](../design/kubernetes.md#11-the-evaluators-path-kind-or-k3d-in-one-command)).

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
  address). There is no SSH: a pod has no sshd.
- **Many projects.** The chart sets `control_schema`, so the server is
  one of [many projects](../server.md#serving-many-projects).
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

## Before you install

Make three Secrets in the release's namespace. None of them goes in the
values. `NS` is the namespace:

1. **The DSN**: the whole `postgres://` URL under the key `dsn`, which
   the pod gets as `ARIESD_DSN`. Over TCP, give it `sslmode=verify-full`
   and the CA ([Managed services](../server.md#managed-services)).

   ```sh
   kubectl -n NS create secret generic aries-dsn --from-file=dsn=dsn.txt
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
   kubectl -n NS create secret generic aries-stand-in \
     --from-file=principals.key=<(openssl rand -hex 32)
   ```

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
  --set 'admins={alice}'
```

A server of many projects starts only once its control store exists.
On a new database, run `ariesd control init` once, with the same image,
config and DSN, to make the control store and adopt the first project
([Opt in](../server.md#opt-in)). Until then the pod restarts, with the
refusal in its log. The chart's own hook Job for this is the next part.
`deploy/helm/ci/kind.sh` shows it as a plain Job.

```sh
kubectl -n NS rollout status deployment/aries
kubectl -n NS logs deployment/aries -c ariesd
```

## Values

A few values at the top for a first install, and `config:` for every
other setting of `ariesd.yaml`:

| Value | What | Default |
|---|---|---|
| `image.repository`, `image.digest` | The image, by digest alone | `ghcr.io/ariesworx/ariesd`, none (required) |
| `host` | The name clients reach, which gives `public_urls`: `https://HOST`, with `:PORT` when `service.port` is not 443 | none (required) |
| `publicUrls` | In place of `host`'s, for a server reached by several URLs | `[]` |
| `tls.mode`, `tls.secretName` | `files`, from a `kubernetes.io/tls` Secret | `files`, none (required) |
| `dsn.secretName`, `dsn.key` | The Secret and key that hold the DSN | none (required), `dsn` |
| `principalsKey.secretName`, `principalsKey.key` | The stand-in key's Secret | none (required), `principals.key` |
| `secretsWatch.interval`, `secretsWatch.resources` | How often the sidecar reads the Secrets again (1s to 1h; the install refuses anything else, which would leave the sidecar crash-looping), and its requests and limits, which the one-shot copy shares | 30s; 5m and 16 MiB, at most 64 MiB |
| `admins` | The server's admins, by principal | `[]` |
| `controlSchema` | The control store's schema | `aries_control` |
| `config` | Any other setting ([Settings](../server.md#settings)), checked by ariesd at start | `{}` |
| `service.type`, `service.port` | `ClusterIP` or `LoadBalancer`, and its port | `ClusterIP`, 443 |
| `probeTimeout`, `probes.*` | The probes' budgets ([below](#probes)) | |
| `resources` | Requests and limits | 50m and 64 MiB, at most 512 MiB |
| `terminationGracePeriodSeconds` | Above `events.drain_timeout` and telemetry's last export | 90 |
| `appArmor.enabled`, `appArmor.type`, `appArmor.localhostProfile` | Whether the containers ask for an AppArmor profile, and which: `RuntimeDefault`, or `Localhost` with a profile the nodes have loaded | `true`, `RuntimeDefault` |
| `env`, `envFrom` | `OTEL_*` variables for OTLP push, and a Secret for a backend's token | `[]` |

`config:` may not set what the chart owns: `transports`, `socket`,
`control_schema`, `dsn`, `admins`, `https.listen`, `https.public_urls`,
`https.tls.mode`, `https.tls.files`, `telemetry.listen` and
`telemetry.principals_key`. The install refuses them with the value to
use. Everything else is passed as it is, such as `https.tls.min_version:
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
  common reason is no control store yet (run `control init`), a
  Postgres the pod cannot reach, or a clock behind the server's history
  ([The server's clock](../server.md#the-servers-clock)). Look at the
  node's time service first.
- **Readiness fails after a start**: `kubectl describe pod` shows the
  probe's line, such as Postgres being away. The pod stays running and
  becomes ready again by itself.

`kubectl exec deploy/aries -c ariesd -- /usr/local/bin/ariesd status
--config /etc/aries/ariesd.yaml` prints the daemon's
[status report](../server.md#ariesd-status).

## Tested on kind

`.github/workflows/kubernetes.yml` installs the chart on a kind cluster
every night, and on a pull request that changes the chart or what it
runs, with `deploy/helm/ci/kind.sh`. It builds the image from the
checkout and loads it into the node, starts a throwaway Postgres from
`deploy/helm/ci/postgres.yaml`, makes the three Secrets, installs the
chart, runs `control init` as a Job, and waits until the pod is ready by
its probes. It sets `appArmor.enabled: false`, since the kind node
cannot enforce a profile. Then it puts a new certificate in the TLS
Secret, waits until the sidecar has copied it, and makes a TLS
handshake through the Service until ariesd serves the new certificate,
with ariesd not restarted and no failed reload in its log. kind, helm
and the node image are pinned by checksum and digest.

That Postgres is a **test fixture, never a recommended setup**: one pod
on an `emptyDir`, reached with `sslmode=disable`.

## Not yet in the chart

The next parts of [slice 2](../design/kubernetes.md#14-slices):

- `control init` as the chart's own `pre-install` hook Job (D13).
- The pre-upgrade dump Job, with its PersistentVolumeClaim or a managed
  snapshot, and upgrades refused without one (D5).
- `tls.mode: proxy` behind an Ingress, with the NetworkPolicy the chart
  renders for it (D14).
- The opt-in OpenTelemetry Collector sidecar, for a cluster that
  scrapes (D2).
- Postgres's client certificate and CA as files.
- The evaluator's script, `up.sh`, with a Postgres example that serves
  TLS (D8, §11).
