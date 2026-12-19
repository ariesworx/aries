# The production ariesd image: a static binary on scratch, linux/amd64
# and linux/arm64. Published to GHCR on a release (RELEASING.md). Not the
# Docker test server: that image is deploy/docker/Dockerfile and is never
# published.
#
# Build from the repository root:
#   scripts/ariesd-image.sh build
#
# The runtime is scratch, so the image has no shell. Config, TLS files
# and the database password are mounted; the process runs as uid 65532.
# A read-only root filesystem needs writable mounts at /run/aries (the
# socket), /var/lib/aries (the account's home and the stand-in key) and
# /tmp. docs/deploy/ariesd-image.md has the rest.

# golang:1.27.5-trixie
FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export SSL_CERT_FILE=/run/secrets/ca; fi; \
    go mod download && go mod verify
COPY cmd cmd
COPY internal internal
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/ariesworx/aries/internal/version.Version=${VERSION}" \
      -o /out/ariesd ./cmd/ariesd
# Directories the runtime copies onto scratch, owned by the non-root
# user. The CA bundle is the builder's, so Postgres and identity
# providers over TLS can be verified.
RUN mkdir -p /out/rootfs/etc/ssl/certs /out/rootfs/etc/aries \
      /out/rootfs/run/aries /out/rootfs/tmp \
      /out/rootfs/var/lib/aries/telemetry \
 && cp /etc/ssl/certs/ca-certificates.crt /out/rootfs/etc/ssl/certs/ \
 && printf 'aries:x:65532:65532:aries:/var/lib/aries:/usr/sbin/nologin\n' > /out/rootfs/etc/passwd \
 && printf 'aries:x:65532:\n' > /out/rootfs/etc/group \
 && chown -R 65532:65532 /out/rootfs/run/aries /out/rootfs/var/lib/aries /out/rootfs/tmp \
 && chmod 0700 /out/rootfs/run/aries /out/rootfs/var/lib/aries /out/rootfs/var/lib/aries/telemetry \
 && chmod 1777 /out/rootfs/tmp

FROM scratch
COPY --from=build /out/ariesd /usr/local/bin/ariesd
COPY --from=build /out/rootfs/ /
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="ariesd" \
      org.opencontainers.image.description="Aries server daemon" \
      org.opencontainers.image.source="https://github.com/ariesworx/aries" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
USER 65532:65532
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/ariesd"]
CMD ["serve"]
