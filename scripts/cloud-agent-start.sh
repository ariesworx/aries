#!/bin/sh
# Boot helper for a Cursor or Grok cloud agent. Install copies this to
# /usr/local/libexec/aries-cloud/start. The dashboard runs that path,
# not this file in the task checkout: start runs before that checkout
# exists.
#
# A missing wrapper is a no-op, so the line is safe before the first
# image that installs it. A missing or refused key is printed once and
# does not fail the boot. The reason is also in
# ~/.cache/aries/cloud-key.log.
#
# This helper does not write .aries.yaml. The working directory is not
# the checkout yet. The wrapper copies the client config into the
# checkout on first use.
set -eu

wrapper=${ARIES_CLOUD_WRAPPER:-/usr/local/bin/aries}

if [ ! -x "$wrapper" ]; then
	exit 0
fi

# --cloud-key exits 0 even when the key is refused. The || true keeps a
# later wrapper bug from failing the boot.
"$wrapper" --cloud-key >/dev/null 2>&1 || true
if [ -n "${HOME:-}" ] && [ -f "$HOME/.cache/aries/cloud-key.log" ]; then
	echo "aries: $(tail -n 1 "$HOME/.cache/aries/cloud-key.log")" >&2
fi
exit 0
