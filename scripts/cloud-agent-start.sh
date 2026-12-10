#!/bin/sh
# Boot step for a Cursor or Grok cloud agent. A missing key is reported
# and does not fail the boot: the agent can still edit the repository,
# and aries refuses to sign in rather than use another key.
# The wrapper (scripts/cloud-aries.sh) does the same on each later run.
set -eu

if [ -f /usr/local/share/aries-client.yaml ]; then
	if [ -L .aries.yaml ]; then
		echo "aries: .aries.yaml is a symbolic link; leaving it" >&2
	else
		cp /usr/local/share/aries-client.yaml .aries.yaml
		chmod 644 .aries.yaml
	fi
fi

if [ -z "${AWX_ARIES_KEY_B64:-}" ]; then
	echo "aries: AWX_ARIES_KEY_B64 is unset, so this cloud agent has no key and will not sign in. The repository can still be edited." >&2
	echo "fix: set AWX_ARIES_KEY_B64 in the environment to the base64 of the OpenSSH private key." >&2
	exit 0
fi

if ! command -v aries >/dev/null 2>&1; then
	echo "aries: the wrapper is not on PATH, so the key was not installed" >&2
	echo "fix: rerun the environment install" >&2
	exit 0
fi

err=$(mktemp)
if ! aries version >/dev/null 2>"$err"; then
	echo "aries: AWX_ARIES_KEY_B64 was not accepted. The repository can still be edited." >&2
	cat "$err" >&2 || true
fi
rm -f "$err"
exit 0
