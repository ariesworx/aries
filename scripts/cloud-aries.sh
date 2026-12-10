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
#
# version and guard always reach the real client. A refused key must
# not fail them: Claude Code's PreToolUse hook runs `aries guard --hook`
# and denies the edit when that command exits non-zero.
set -eu

# The real client. The install puts the release at the default and this
# script at /usr/local/bin/aries, which is what PATH finds. libexec is
# not on PATH: a shell that finds the client there skips this wrapper.
real=${ARIES_BIN:-/usr/local/libexec/aries}
keyfile=${HOME:?HOME is not set}/.ssh/aries_cloud
keylog=$HOME/.cache/aries/cloud-key.log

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

# --cloud-key installs the key and exits. The boot script prints the log.
cloud_only=0
if [ "${1:-}" = "--cloud-key" ]; then
	cloud_only=1
	shift
fi

# 0 when this command may exit because the key was refused. version and
# guard, in every form, may not: they do not sign in.
may_refuse() {
	while [ $# -gt 0 ]; do
		case $1 in
		-C | --C)
			if [ $# -lt 2 ]; then
				return 0
			fi
			shift 2
			;;
		-C=*)
			shift
			;;
		--json | -json | --no-queue | -no-queue)
			shift
			;;
		--version | -version | version | guard)
			return 1
			;;
		*)
			return 0
			;;
		esac
	done
	return 0
}

# record LINE [stderr]. LINE is one reason we wrote, never key bytes.
record() {
	mkdir -p "$HOME/.cache/aries"
	chmod 700 "$HOME/.cache/aries"
	touch "$keylog"
	chmod 600 "$keylog"
	printf '%s\n' "$1" >>"$keylog"
	if [ "${2:-}" = stderr ]; then
		printf '%s\n' "aries: $1" >&2
	fi
}

key_ok=0
key_reason=

# A fingerprint we may print: the SHA256: form, or a short value of that
# shape. Anything longer (a key pasted into the variable) is not printed.
show_fp() {
	printf '%s' "$1" | grep -Eq '^SHA256:[A-Za-z0-9+/_.=-]{1,70}$'
}

if [ -z "${AWX_ARIES_KEY_B64:-}" ]; then
	if [ -z "${ARIES_KEY_FILE:-}" ]; then
		rm -f "$keyfile"
		export ARIES_KEY_FILE="$keyfile"
		record "AWX_ARIES_KEY_B64 is unset, so this cloud agent has no key and will not sign in. fix: set it to the base64 of the OpenSSH private key." stderr
	fi
	key_ok=1
elif [ -n "${ARIES_KEY_FILE:-}" ]; then
	key_reason="ARIES_KEY_FILE and AWX_ARIES_KEY_B64 are both set. fix: unset one of them"
else
	if ! command -v python3 >/dev/null 2>&1; then
		key_reason="python3 is not installed, so AWX_ARIES_KEY_B64 cannot be read. fix: install python3"
	else
		old=$(umask)
		umask 077
		mkdir -p "$HOME/.ssh"
		tmp=$(mktemp "$HOME/.ssh/aries_cloud.XXXXXX")
		umask "$old"
		# KEY_OUT is the only path. The variable's value is never an
		# argument and never printed. python's own errors are dropped
		# so a traceback cannot carry the value.
		form=$tmp.form
		if ! KEY_OUT=$tmp KEY_FORM=$form python3 - <<'PY' 2>/dev/null
import base64, os, re, sys
raw = os.environ.get("AWX_ARIES_KEY_B64", "").strip()
raw = raw.replace("\\r\\n", "\n").replace("\\n", "\n").replace("\r\n", "\n").replace("\r", "\n").strip()
# A secret store may keep the PEM itself. After trimming, a value that
# starts with -----BEGIN is that PEM, not base64 of it.
was_pem = raw.startswith("-----BEGIN")

def pem(text):
    m = re.search(r"(-----BEGIN [A-Z0-9 ]+-----)\s*(.*?)\s*(-----END [A-Z0-9 ]+-----)", text, re.S)
    if not m or "PRIVATE KEY" not in m.group(1):
        return None
    body = "".join(m.group(2).split())
    wrapped = "\n".join(body[i:i + 70] for i in range(0, len(body), 70))
    return m.group(1) + "\n" + wrapped + "\n" + m.group(3) + "\n"

text = pem(raw) if was_pem else None
if text is None and not was_pem:
    compact = "".join(raw.split()).replace("-", "+").replace("_", "/")
    pad = "=" * ((4 - len(compact) % 4) % 4)
    try:
        blob = base64.b64decode(compact + pad, validate=True)
    except Exception:
        sys.exit(2)
    try:
        decoded = blob.decode("utf-8")
    except UnicodeDecodeError:
        decoded = ""
    text = pem(decoded)
    if text is None and blob.startswith(b"openssh-key-v1\x00"):
        b64 = base64.b64encode(blob).decode("ascii")
        wrapped = "\n".join(b64[i:i + 70] for i in range(0, len(b64), 70))
        text = "-----BEGIN OPENSSH PRIVATE KEY-----\n" + wrapped + "\n-----END OPENSSH PRIVATE KEY-----\n"
if not text:
    sys.exit(2)
with open(os.environ["KEY_OUT"], "w", encoding="utf-8") as f:
    f.write(text)
with open(os.environ["KEY_FORM"], "w", encoding="utf-8") as f:
    f.write("pem\n" if was_pem else "b64\n")
PY
		then
			rm -f "$tmp" "$form"
			key_reason="AWX_ARIES_KEY_B64 is not an OpenSSH private key. Expected the base64 of the PEM (base64 -w0 < key on Linux, base64 -i key | tr -d '\\n' on macOS), or the PEM itself beginning with -----BEGIN."
		else
			chmod 600 "$tmp"
			pub=$(mktemp)
			if ! ssh-keygen -y -P '' -f "$tmp" >"$pub" 2>/dev/null; then
				rm -f "$tmp" "$pub" "$form"
				key_reason="the key in AWX_ARIES_KEY_B64 is not an unencrypted OpenSSH private key. fix: use an unencrypted OpenSSH key"
			else
				fp=$(ssh-keygen -lf "$pub" | awk '{print $2}')
				rm -f "$pub"
				want=$(printf '%s' "${AWX_ARIES_KEY_FINGERPRINT:-}" | tr -d '[:space:]')
				if [ -n "$want" ] && [ "$fp" != "$want" ]; then
					rm -f "$tmp" "$form"
					if show_fp "$want"; then
						key_reason="fingerprint $fp does not match $want"
					else
						n=$(printf '%s' "$want" | wc -c | tr -d ' ')
						key_reason="fingerprint $fp does not match AWX_ARIES_KEY_FINGERPRINT ($n characters, not a SHA256: fingerprint)"
					fi
				else
					mv -f "$tmp" "$keyfile"
					chmod 600 "$keyfile"
					export ARIES_KEY_FILE="$keyfile"
					key_ok=1
					record "cloud key installed $fp"
					if [ -f "$form" ] && [ "$(tr -d '[:space:]' <"$form")" = pem ]; then
						record "AWX_ARIES_KEY_B64 is a PEM, not base64. It was accepted. fix: set the base64 of that PEM (base64 -w0 < key on Linux, base64 -i key | tr -d '\\n' on macOS)." stderr
					fi
					rm -f "$form"
				fi
			fi
		fi
	fi
fi

if [ -n "$key_reason" ]; then
	record "$key_reason" stderr
fi

if [ "$cloud_only" = 1 ]; then
	exit 0
fi

if [ "$key_ok" -ne 1 ] && may_refuse "$@"; then
	exit 1
fi

if [ ! -x "$real" ]; then
	record "$real is not the aries client. fix: rerun the environment install" stderr
	exit 1
fi
exec "$real" "$@"
