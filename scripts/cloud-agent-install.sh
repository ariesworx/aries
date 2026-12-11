#!/bin/sh
# Install the released aries client, the shared cloud wrapper, and the
# boot helper. The image build runs this from the main checkout, by
# path: the files it installs are the ones beside this script, not
# whatever a later task checkout holds. A second run replaces the same
# files. The key is not read here: a build snapshot must not contain it.
#
# ARIES_CLOUD_PREFIX overrides /usr/local. ARIES_CLOUD_CLIENT, when set,
# is a client binary to install instead of downloading the release. The
# environment build sets neither.
set -eu

# The release the README calls current. A client built from main speaks
# a newer protocol than the released server accepts. v0.11.0 is the
# first that reads the key from the variable cloud-aries.sh exports: the
# two move together.
version=v0.11.0
prefix=${ARIES_CLOUD_PREFIX:-/usr/local}

root=$(unset CDPATH; cd -- "$(dirname "$0")/.." && pwd)
wrapper=$root/scripts/cloud-aries.sh
start=$root/scripts/cloud-agent-start.sh
[ -f "$wrapper" ] || {
	echo "cloud-agent-install: $wrapper is not in this checkout" >&2
	exit 1
}
[ -f "$start" ] || {
	echo "cloud-agent-install: $start is not in this checkout" >&2
	exit 1
}

# 0 when prefix is not writable by this user. /usr/local is root's.
use_sudo() {
	uid=$(id -u) || return 0
	if [ "$uid" -eq 0 ]; then
		return 1
	fi
	case $prefix in
	/usr/local | /usr/local/*) return 0 ;;
	esac
	dir=$prefix
	while [ ! -d "$dir" ]; do
		next=$(dirname "$dir")
		if [ "$next" = "$dir" ]; then
			break
		fi
		dir=$next
	done
	if [ -w "$dir" ]; then
		return 1
	fi
	return 0
}

run_as() {
	if use_sudo; then
		sudo "$@"
	else
		"$@"
	fi
}

run_as mkdir -p "$prefix/bin" "$prefix/libexec" "$prefix/libexec/aries-cloud"

if [ -n "${ARIES_CLOUD_CLIENT:-}" ]; then
	[ -f "$ARIES_CLOUD_CLIENT" ] || {
		echo "cloud-agent-install: ARIES_CLOUD_CLIENT is not a file" >&2
		exit 1
	}
	run_as install -m 0755 "$ARIES_CLOUD_CLIENT" "$prefix/libexec/aries"
else
	url="https://raw.githubusercontent.com/ariesworx/aries/${version}/install.sh"
	tmp=$(mktemp)
	trap 'rm -f "$tmp"' EXIT
	curl -fsSL "$url" -o "$tmp"
	run_as sh "$tmp" --version "$version" --dir "$prefix/libexec" --require-signature
fi

run_as install -m 0755 "$wrapper" "$prefix/bin/aries"
run_as install -m 0755 "$start" "$prefix/libexec/aries-cloud/start"
echo "cloud-agent-install: aries ${version} client is $prefix/libexec/aries and is not on PATH; the wrapper is $prefix/bin/aries; the boot helper is $prefix/libexec/aries-cloud/start"
