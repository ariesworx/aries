# Production ariesd image

The production image of `ariesd`, for `linux/amd64` and `linux/arm64`.
It is published to GHCR on a release. The [Docker test
server](docker.md) is a different image, built from the checkout, with
sshd and a test entrypoint, and is never published.

## What a release publishes

A pushed `vMAJOR.MINOR.PATCH` tag runs the CI gate, then builds the
image and does not publish it. The maintainer's signing run publishes
the GitHub release and then the image
([Releasing](../../RELEASING.md#cutting-a-release)):

| Tag | Image |
|---|---|
| `vX.Y.Z` | `ghcr.io/ariesworx/ariesd:vX.Y.Z` and `ghcr.io/ariesworx/ariesd:vX.Y` |
| `vX.Y.Z-pre` | `ghcr.io/ariesworx/ariesd:vX.Y.Z-pre` alone |

The signing run's summary gives the digest
`ghcr.io/ariesworx/ariesd@sha256:…`. Pin a Helm chart or any other
deployment to that digest, not to a moving tag. Build provenance is
attached to the digest (`gh attestation verify
oci://ghcr.io/ariesworx/ariesd@sha256:… --repo ariesworx/aries`).

The first publish creates the GHCR package. The maintainer sets its
visibility; until then a pull needs a token that can read packages.
The [Quickstart](../quickstart.md) runs this image, and pins the first
public release's digest once there is one.

## What the image is

[`deploy/docker/ariesd.Dockerfile`](../../deploy/docker/ariesd.Dockerfile)
builds `ariesd` with `CGO_ENABLED=0` on the same digest-pinned Go image
as the test server, and copies the static binary onto `scratch` with
the CA certificates. There is no shell and no sshd. The process runs as
uid and gid 65532.

HTTPS is the transport, as a fresh server's is. Config is
`/etc/aries/ariesd.yaml` or `ARIESD_*`, as [Running a
server](../server.md#settings) describes. The database is external.

A read-only root filesystem, as a Kubernetes `securityContext` asks,
needs writable mounts:

| Path | Why |
|---|---|
| `/run/aries` | The daemon's unix socket (`socket`, default `/run/aries/ariesd.sock`) |
| `/var/lib/aries` | The account's home: the stand-in key under `telemetry/` |
| `/tmp` | Temporary files |

TLS certificates from files, the DSN password file and the config are
mounted read-only. ACME needs a writable cache directory of its own.

## Build it

From the repository root, with Docker and buildx:

```sh
scripts/ariesd-image.sh build
```

That builds both platforms, checks that each image runs as 65532, and
runs the native image with a read-only root. CI's `ariesd-image` job
runs the same command. Nothing in a pull request pushes to GHCR.
