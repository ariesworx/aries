#!/bin/sh
# Build, check or push the production ariesd image
# (deploy/docker/ariesd.Dockerfile). CI builds; the release's signing
# run pushes to GHCR. See docs/deploy/ariesd-image.md and RELEASING.md.
#
#   scripts/ariesd-image.sh build   # both platforms, checks, no push
#   scripts/ariesd-image.sh push    # both platforms, to $IMAGE:$TAG
#
# VERSION and REVISION stamp the binary and the OCI labels. push reads
# IMAGE (default ghcr.io/<owner>/ariesd) and TAG, logs in with
# GITHUB_TOKEN on stdin, and writes image= and digest= to GITHUB_OUTPUT
# when that is set.
set -eu

root=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
cd "$root"

cmd=${1:-}
VERSION=${VERSION:-dev}
REVISION=${REVISION:-unknown}
dockerfile=deploy/docker/ariesd.Dockerfile
platforms=linux/amd64,linux/arm64

die() {
	echo "ariesd-image: $*" >&2
	exit 1
}

need_docker() {
	command -v docker >/dev/null 2>&1 || die "docker is not on PATH"
	docker info >/dev/null 2>&1 || die "docker is not running"
	docker buildx version >/dev/null 2>&1 || die "docker buildx is not available"
}

build_one() {
	platform=$1
	tag=$2
	docker buildx build --platform "$platform" --load \
		-f "$dockerfile" \
		--build-arg "VERSION=$VERSION" \
		--build-arg "REVISION=$REVISION" \
		-t "$tag" \
		.
}

image_field() {
	docker image inspect -f "$2" "$1"
}

check_image() {
	tag=$1
	want_arch=$2
	user=$(image_field "$tag" '{{.Config.User}}')
	arch=$(image_field "$tag" '{{.Architecture}}')
	os=$(image_field "$tag" '{{.Os}}')
	[ "$user" = "65532:65532" ] || die "$tag user is '$user', want 65532:65532"
	[ "$os" = linux ] || die "$tag os is $os, want linux"
	[ "$arch" = "$want_arch" ] || die "$tag architecture is $arch, want $want_arch"
	labels=$(image_field "$tag" '{{json .Config.Labels}}')
	echo "$labels" | grep -q 'org.opencontainers.image.source' || die "$tag has no OCI source label"
	echo "$labels" | grep -q 'org.opencontainers.image.version' || die "$tag has no OCI version label"
}

# Run the native image with a read-only root. serve refuses incomplete
# config; a write to the root filesystem would fail first, and differently.
check_read_only() {
	tag=$1
	out=$(mktemp)
	set +e
	docker run --rm --read-only --network none \
		--tmpfs /run/aries:rw,uid=65532,gid=65532,mode=0700 \
		--tmpfs /var/lib/aries:rw,uid=65532,gid=65532,mode=0700 \
		--tmpfs /tmp:rw \
		"$tag" serve >"$out" 2>&1
	status=$?
	set -e
	if grep -qiE 'read-only file system|permission denied' "$out"; then
		cat "$out" >&2
		rm -f "$out"
		die "$tag wrote to a read-only root filesystem"
	fi
	if ! grep -q '^ariesd:' "$out"; then
		cat "$out" >&2
		rm -f "$out"
		die "$tag serve did not start far enough to refuse its config (exit $status)"
	fi
	rm -f "$out"
}

check_index() {
	oci=$1
	dir=$(mktemp -d)
	tar -xf "$oci" -C "$dir"
	index="$dir/index.json"
	[ -f "$index" ] || die "OCI layout has no index.json"
	# buildx writes a top-level index whose one entry is the multi-arch
	# index; the platforms are on that nested index.
	python3 - "$dir" <<'PY' || die "OCI index is not linux/amd64 and linux/arm64"
import json, os, sys
root = sys.argv[1]

def load_digest(digest):
    algo, hexdigest = digest.split(":", 1)
    return json.load(open(os.path.join(root, "blobs", algo, hexdigest)))

def walk(idx, arches):
    for m in idx.get("manifests", []):
        p = m.get("platform") or {}
        if p.get("os") == "linux" and p.get("architecture") in ("amd64", "arm64"):
            arches.add(p["architecture"])
        media = m.get("mediaType") or ""
        if media.endswith("image.index.v1+json") or media.endswith("manifest.list.v2+json"):
            walk(load_digest(m["digest"]), arches)

arches = set()
walk(json.load(open(os.path.join(root, "index.json"))), arches)
if arches != {"amd64", "arm64"}:
    sys.stderr.write("platforms: %s\n" % sorted(arches))
    sys.exit(1)
PY
	rm -rf "$dir"
}

do_build() {
	need_docker
	amd=ariesd-prod:amd64
	arm=ariesd-prod:arm64
	build_one linux/amd64 "$amd"
	build_one linux/arm64 "$arm"
	check_image "$amd" amd64
	check_image "$arm" arm64
	native=$(uname -m)
	case $native in
	x86_64 | amd64) check_read_only "$amd" ;;
	aarch64 | arm64) check_read_only "$arm" ;;
	esac
	oci=$(mktemp)
	docker buildx build --platform "$platforms" \
		-f "$dockerfile" \
		--build-arg "VERSION=$VERSION" \
		--build-arg "REVISION=$REVISION" \
		--output "type=oci,dest=$oci" \
		.
	check_index "$oci"
	rm -f "$oci"
	echo "built ariesd for $platforms"
}

owner_lc() {
	printf '%s' "${GITHUB_REPOSITORY_OWNER:-ariesworx}" | tr '[:upper:]' '[:lower:]'
}

do_push() {
	need_docker
	TAG=${TAG:-}
	[ -n "$TAG" ] || die "TAG is required to push"
	IMAGE=${IMAGE:-ghcr.io/$(owner_lc)/ariesd}
	if [ -n "${GITHUB_TOKEN:-}" ]; then
		printf '%s\n' "$GITHUB_TOKEN" | docker login ghcr.io -u "${GITHUB_ACTOR:-token}" --password-stdin
	fi
	# Semver tags: vX.Y.Z always; vX.Y for a plain release, not a prerelease.
	set -- -t "$IMAGE:$TAG"
	case $TAG in
	v[0-9]*.[0-9]*.[0-9]*)
		minor=${TAG%.*}
		set -- "$@" -t "$IMAGE:$minor"
		;;
	esac
	meta=$(mktemp)
	docker buildx build --platform "$platforms" --push \
		-f "$dockerfile" \
		--build-arg "VERSION=$VERSION" \
		--build-arg "REVISION=$REVISION" \
		--metadata-file "$meta" \
		"$@" \
		.
	digest=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["containerimage.digest"])' "$meta")
	rm -f "$meta"
	[ -n "$digest" ] || die "push wrote no digest"
	echo "image=$IMAGE"
	echo "digest=$digest"
	echo "$IMAGE@$digest"
	if [ -n "${GITHUB_OUTPUT:-}" ]; then
		{
			echo "image=$IMAGE"
			echo "digest=$digest"
		} >>"$GITHUB_OUTPUT"
	fi
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		{
			echo "## ariesd image"
			echo
			echo "\`$IMAGE:$TAG\`"
			echo
			echo "Digest for Helm pinning: \`$IMAGE@$digest\`"
		} >>"$GITHUB_STEP_SUMMARY"
	fi
}

case $cmd in
build) do_build ;;
push) do_push ;;
*)
	echo "usage: scripts/ariesd-image.sh build|push" >&2
	exit 2
	;;
esac
