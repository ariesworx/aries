#!/bin/sh
# The aries on PATH in a cloud environment. Claude Code's cloud setup
# and Cursor/Grok's install the same file, so both harnesses sign in
# from AWX_ARIES_KEY_B64 (base64 of an unencrypted OpenSSH private key,
# or the PEM text itself) and from no other key.
#
# When https://github.com/ariesworx/aries/pull/453 lands, stop writing
# the key file. Export the decoded PEM as ARIES_PRIVATE_KEY and let
# aries read it. Until then aries does not read that variable.
#
# Claude Code cloud sessions still bridge the server with socat: aries
# dials TCP itself and does not use the session proxy. Grok Build
# reaches the server directly, so this wrapper starts no bridge.
set -eu

# The real client. The install puts the release at the default and this
# script at /usr/local/bin/aries, which is what PATH finds.
real=${ARIES_BIN:-/usr/local/libexec/aries}
keyfile=${HOME:?HOME is not set}/.ssh/aries_cloud

# One session per cloud-agent run. aries does not read
# CURSOR_CONVERSATION_ID (ar-hesklhs3); the environment sets ARIES_SESSION
# from it here. A value already set, including a subagent's, wins.
if [ -z "${ARIES_SESSION:-}" ] && [ -n "${CURSOR_CONVERSATION_ID:-}" ]; then
	case "$CURSOR_CONVERSATION_ID" in
	*[!A-Za-z0-9._:-]*)
		echo "aries: CURSOR_CONVERSATION_ID is not a session id; leaving ARIES_SESSION unset" >&2
		;;
	*)
		if [ "${#CURSOR_CONVERSATION_ID}" -le 255 ]; then
			export ARIES_SESSION="$CURSOR_CONVERSATION_ID"
		fi
		;;
	esac
fi
if [ -z "${ARIES_HARNESS:-}" ]; then
	if [ -n "${CURSOR_AGENT:-}" ]; then
		export ARIES_HARNESS=cursor
	elif [ "${CLAUDECODE:-}" = 1 ]; then
		export ARIES_HARNESS=claude-code
	fi
fi

if [ -n "${ARIES_KEY_FILE:-}" ] && [ -n "${AWX_ARIES_KEY_B64:-}" ]; then
	echo "aries: ARIES_KEY_FILE and AWX_ARIES_KEY_B64 are both set" >&2
	echo "fix: unset one of them" >&2
	exit 1
fi

# No cloud key: do not fall through to whatever else ~/.ssh holds.
# Point at the absent file, and remove a copy a previous boot left,
# so aries offers this key and no other.
if [ -z "${AWX_ARIES_KEY_B64:-}" ]; then
	if [ -z "${ARIES_KEY_FILE:-}" ]; then
		rm -f "$keyfile"
		export ARIES_KEY_FILE="$keyfile"
		echo "aries: AWX_ARIES_KEY_B64 is unset, so this cloud agent has no key and will not sign in. The repository can still be edited." >&2
		echo "fix: set AWX_ARIES_KEY_B64 to the base64 of the OpenSSH private key." >&2
	fi
	if [ ! -x "$real" ]; then
		echo "aries: $real is not the aries client" >&2
		echo "fix: rerun the environment install" >&2
		exit 1
	fi
	exec "$real" "$@"
fi

if ! command -v python3 >/dev/null 2>&1; then
	echo "aries: python3 is not installed, so AWX_ARIES_KEY_B64 cannot be read" >&2
	echo "fix: install python3" >&2
	exit 1
fi

old=$(umask)
umask 077
mkdir -p "$HOME/.ssh"
tmp=$(mktemp "$HOME/.ssh/aries_cloud.XXXXXX")
umask "$old"
trap 'rm -f "$tmp"' EXIT HUP INT TERM

# KEY_OUT is the only path. The variable's value is never an argument
# and never printed.
if ! KEY_OUT=$tmp python3 - <<'PY'
import base64, os, sys
raw = os.environ.get("AWX_ARIES_KEY_B64", "").strip()
if raw.startswith("-----BEGIN "):
    text = raw
else:
    compact = "".join(raw.split())
    pad = "=" * ((4 - len(compact) % 4) % 4)
    try:
        text = base64.b64decode(compact + pad, validate=True).decode("utf-8")
    except Exception:
        sys.exit(2)
text = text.replace("\r\n", "\n").replace("\r", "\n")
if "-----BEGIN " not in text or "PRIVATE KEY-----" not in text or "-----END " not in text:
    sys.exit(2)
if not text.endswith("\n"):
    text += "\n"
with open(os.environ["KEY_OUT"], "w", encoding="utf-8") as f:
    f.write(text)
PY
then
	echo "aries: AWX_ARIES_KEY_B64 is not the base64 of an OpenSSH private key" >&2
	echo "fix: set it to the base64 of the whole PEM, one line, as the Claude cloud environment does" >&2
	exit 1
fi

if ! ssh-keygen -y -P '' -f "$tmp" >/dev/null 2>&1; then
	echo "aries: the key in AWX_ARIES_KEY_B64 is not an unencrypted OpenSSH private key" >&2
	echo "fix: use an unencrypted OpenSSH key and set the variable to the base64 of the whole PEM" >&2
	exit 1
fi

if [ -n "${AWX_ARIES_KEY_FINGERPRINT:-}" ]; then
	fp=$(ssh-keygen -lf "$tmp" | awk '{print $2}')
	if [ "$fp" != "$AWX_ARIES_KEY_FINGERPRINT" ]; then
		echo "aries: AWX_ARIES_KEY_B64 has fingerprint $fp" >&2
		echo "fix: set the variable to the key whose fingerprint is $AWX_ARIES_KEY_FINGERPRINT" >&2
		exit 1
	fi
fi

mv -f "$tmp" "$keyfile"
chmod 600 "$keyfile"
trap - EXIT HUP INT TERM
export ARIES_KEY_FILE="$keyfile"

if [ ! -x "$real" ]; then
	echo "aries: $real is not the aries client" >&2
	echo "fix: rerun the environment install" >&2
	exit 1
fi
exec "$real" "$@"
