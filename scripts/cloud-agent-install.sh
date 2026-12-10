#!/bin/sh
# Install the released aries client and the shared cloud wrapper.
# Runs from the repository root, during the environment build.
# The key is not read here: a build snapshot must not contain it.
# scripts/cloud-agent-start.sh and the wrapper read AWX_ARIES_KEY_B64
# when an agent boots.
set -eu

# The release the README calls current. A client built from main speaks
# a newer protocol than the released server accepts.
version=v0.10.0

root=$(unset CDPATH; cd -- "$(dirname "$0")/.." && pwd)
wrapper=$root/scripts/cloud-aries.sh
[ -f "$wrapper" ] || {
	echo "cloud-agent-install: $wrapper is not in this checkout" >&2
	exit 1
}

url="https://raw.githubusercontent.com/ariesworx/aries/${version}/install.sh"
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
curl -fsSL "$url" -o "$tmp"

sudo mkdir -p /usr/local/libexec /usr/local/bin
sudo sh "$tmp" --version "$version" --dir /usr/local/libexec --require-signature
sudo install -m 0755 "$wrapper" /usr/local/bin/aries
# libexec stays off PATH. Commands must run the wrapper, which execs the client.
echo "cloud-agent-install: aries ${version} is /usr/local/libexec/aries and is not on PATH; the wrapper is /usr/local/bin/aries"
