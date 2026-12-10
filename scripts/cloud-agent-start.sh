#!/bin/sh
# Boot step for a Cursor or Grok cloud agent. Append this to the
# dashboard environment's start script; do not replace that script.
# A missing or refused key is printed once and does not fail the boot:
# the agent can still edit the repository. The reason is also in
# ~/.cache/aries/cloud-key.log.
set -eu

if [ -f /usr/local/share/aries-client.yaml ]; then
	if [ -L .aries.yaml ]; then
		echo "aries: .aries.yaml is a symbolic link; leaving it" >&2
	else
		cp /usr/local/share/aries-client.yaml .aries.yaml
		chmod 644 .aries.yaml
	fi
fi

if [ -f scripts/cloud-aries.sh ]; then
	sh scripts/cloud-aries.sh --cloud-key >/dev/null 2>&1 || true
	if [ -n "${HOME:-}" ] && [ -f "$HOME/.cache/aries/cloud-key.log" ]; then
		echo "aries: $(tail -n 1 "$HOME/.cache/aries/cloud-key.log")" >&2
	fi
else
	echo "aries: scripts/cloud-aries.sh is not in this checkout; the cloud key was not installed" >&2
fi
exit 0
