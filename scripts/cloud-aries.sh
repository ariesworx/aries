#!/bin/sh
# The aries on PATH in a cloud environment. Claude Code's cloud setup
# and Cursor/Grok's install the same file, so both harnesses sign in
# from AWX_ARIES_KEY_B64 (base64 of an unencrypted OpenSSH private key,
# or the PEM text itself) and from no other key.
#
# The wrapper checks the key and exports its PEM as ARIES_PRIVATE_KEY,
# which aries reads from v0.11.0 on (the release cloud-agent-install.sh
# pins) and refuses set beside ARIES_KEY_FILE. It writes no key file: the
# key is on disk only while ssh-keygen checks it, in a 0700 directory
# removed before the client runs. A missing or refused key leaves
# ARIES_PRIVATE_KEY set and empty, which the client refuses under a
# harness rather than offering ~/.ssh's default identities.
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
# record_cloud_session writes id to ~/.cache/aries/cloud-session, mode
# 0600, in a directory of mode 0700. A failure leaves the command to run:
# the shell still has the id in its environment.
record_cloud_session() {
	id=$1
	dir=$HOME/.cache/aries
	mkdir -p "$dir" || return 0
	chmod 700 "$dir" || return 0
	tmp=$(mktemp "$dir/cloud-session.XXXXXX") || return 0
	chmod 600 "$tmp" || {
		rm -f "$tmp"
		return 0
	}
	printf '%s\n' "$id" > "$tmp" || {
		rm -f "$tmp"
		return 0
	}
	mv -f "$tmp" "$dir/cloud-session" || {
		rm -f "$tmp"
		return 0
	}
}

real=${ARIES_BIN:-/usr/local/libexec/aries}
# Where the wrapper wrote the key before it exported ARIES_PRIVATE_KEY.
# Removed on every run that owns the key, so no copy outlives the switch.
oldkeyfile=${HOME:?HOME is not set}/.ssh/aries_cloud
keylog=$HOME/.cache/aries/cloud-key.log
# The dashboard's client config. The wrapper copies it into the checkout
# it selects, never into the working directory. ARIES_CLIENT_YAML
# overrides the path; the image build leaves it unset.
client_yaml=${ARIES_CLIENT_YAML:-/usr/local/share/aries-client.yaml}

# One session per cloud-agent run. The client reads
# CURSOR_CONVERSATION_ID itself. This still exports ARIES_SESSION, so a
# released client that does not read the variable yet keeps the same
# session. A value already set, including a subagent's, wins.
# The MCP server on this VM does not see the variable. Record the
# conversation where it can read it: one file, this user only. Each
# cloud agent has a machine of its own, so the file is that agent's.
# A subagent's ARIES_SESSION is not recorded: the file is the VM's
# conversation, which is what the shell uses when it has not set its own.
cloud_session=
if [ -n "${CURSOR_CONVERSATION_ID:-}" ]; then
	case "$CURSOR_CONVERSATION_ID" in
	*[!A-Za-z0-9._:-]*)
		if [ -z "${ARIES_SESSION:-}" ]; then
			echo "aries: CURSOR_CONVERSATION_ID is not a session id; leaving ARIES_SESSION unset" >&2
		fi
		;;
	*)
		if [ -n "$CURSOR_CONVERSATION_ID" ] && [ "${#CURSOR_CONVERSATION_ID}" -le 255 ] && [ "$CURSOR_CONVERSATION_ID" != cli ] && [ "$CURSOR_CONVERSATION_ID" != ci ]; then
			cloud_session=$CURSOR_CONVERSATION_ID
		fi
		;;
	esac
fi
if [ -z "${ARIES_SESSION:-}" ] && [ -n "$cloud_session" ]; then
	export ARIES_SESSION="$cloud_session"
fi
if [ -n "$cloud_session" ]; then
	record_cloud_session "$cloud_session"
fi
if [ -z "${ARIES_HARNESS:-}" ]; then
	if [ -n "${CURSOR_AGENT:-}" ]; then
		export ARIES_HARNESS=cursor
	elif [ "${CLAUDECODE:-}" = 1 ]; then
		export ARIES_HARNESS=claude-code
	fi
fi

# --cloud-key checks the key, logs the result and exits. The boot script
# prints the log. Nothing is kept: every run checks the key again.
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

# gave_c is true when the arguments already name a directory.
gave_c() {
	while [ $# -gt 0 ]; do
		case $1 in
		-C | --C | -C=* | --C=*)
			return 0
			;;
		*)
			shift
			;;
		esac
	done
	return 1
}

# config_above is true when dir or a parent holds .aries.yaml.
config_above() {
	dir=$1
	while :; do
		if [ -e "$dir/.aries.yaml" ] || [ -L "$dir/.aries.yaml" ]; then
			return 0
		fi
		parent=$(dirname "$dir")
		if [ "$parent" = "$dir" ]; then
			return 1
		fi
		dir=$parent
	done
}

# place_client_yaml copies the dashboard's client config into a checkout.
# A symbolic link, and a file already there, stay. It writes only in dir.
place_client_yaml() {
	dir=$1
	[ -n "$dir" ] || return 0
	[ -f "$client_yaml" ] || return 0
	[ -d "$dir" ] || return 0
	if [ -e "$dir/.aries.yaml" ] || [ -L "$dir/.aries.yaml" ]; then
		return 0
	fi
	cp "$client_yaml" "$dir/.aries.yaml"
	chmod 644 "$dir/.aries.yaml"
}

# project_dir prints the checkout to pass as -C, or nothing. The caller
# gave -C, or a .aries.yaml is already on the walk up: nothing. Otherwise
# ARIES_PROJECT_DIR, or the one directory under $PWD/repos that holds
# .aries.yaml. Zero or several: nothing, and the client's own error stands.
# When repos holds exactly one directory and it has no config, the share
# file is copied there first, so a fresh checkout still resolves.
project_dir() {
	if gave_c "$@"; then
		return 0
	fi
	if config_above "$PWD"; then
		return 0
	fi
	if [ -n "${ARIES_PROJECT_DIR:-}" ]; then
		place_client_yaml "$ARIES_PROJECT_DIR"
		printf '%s\n' "$ARIES_PROJECT_DIR"
		return 0
	fi
	[ -d "$PWD/repos" ] || return 0
	nd=0
	only=
	for d in "$PWD/repos"/*; do
		[ -d "$d" ] || continue
		nd=$((nd + 1))
		only=$d
	done
	if [ "$nd" -eq 1 ]; then
		place_client_yaml "$only"
	fi
	n=0
	found=
	for d in "$PWD/repos"/*; do
		[ -d "$d" ] || continue
		if [ -e "$d/.aries.yaml" ] || [ -L "$d/.aries.yaml" ]; then
			n=$((n + 1))
			found=$d
		fi
	done
	if [ "$n" -eq 1 ]; then
		printf '%s\n' "$found"
	fi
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

# The key file an earlier wrapper wrote goes, unless the environment
# names a key file of its own.
if [ -z "${ARIES_KEY_FILE:-}" ]; then
	rm -f "$oldkeyfile"
fi

# work is the 0700 directory the key is checked in; removed on every path.
work=
if [ -z "${AWX_ARIES_KEY_B64:-}" ]; then
	if [ -z "${ARIES_KEY_FILE:-}" ] && [ -z "${ARIES_PRIVATE_KEY:-}" ]; then
		export ARIES_PRIVATE_KEY=
		record "AWX_ARIES_KEY_B64 is unset, so this cloud agent has no key and will not sign in. fix: set it to the base64 of the OpenSSH private key." stderr
	fi
	key_ok=1
elif [ -n "${ARIES_KEY_FILE:-}" ]; then
	key_reason="ARIES_KEY_FILE and AWX_ARIES_KEY_B64 are both set. fix: unset one of them"
elif [ -n "${ARIES_PRIVATE_KEY+x}" ]; then
	key_reason="ARIES_PRIVATE_KEY and AWX_ARIES_KEY_B64 are both set. fix: unset one of them"
else
	if ! command -v python3 >/dev/null 2>&1; then
		key_reason="python3 is not installed, so AWX_ARIES_KEY_B64 cannot be read. fix: install python3"
	elif ! work=$(umask 077 && mktemp -d "${TMPDIR:-/tmp}/aries-cloud-key.XXXXXX"); then
		work=
		key_reason="no private directory to check AWX_ARIES_KEY_B64 in. fix: make ${TMPDIR:-/tmp} writable"
	else
		trap 'rm -rf "$work"' EXIT
		tmp=$work/key
		pub=$work/key.pub
		form=$work/form
		# KEY_OUT is the only path. The variable's value is never an
		# argument and never printed. python's own errors are dropped
		# so a traceback cannot carry the value.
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
			key_reason="AWX_ARIES_KEY_B64 is not an OpenSSH private key. Expected the base64 of the PEM (base64 -w0 < key on Linux, base64 -i key | tr -d '\\n' on macOS), or the PEM itself beginning with -----BEGIN."
		else
			chmod 600 "$tmp"
			if ! ssh-keygen -y -P '' -f "$tmp" >"$pub" 2>/dev/null; then
				key_reason="the key in AWX_ARIES_KEY_B64 is not an unencrypted OpenSSH private key. fix: use an unencrypted OpenSSH key"
			else
				fp=$(ssh-keygen -lf "$pub" | awk '{print $2}')
				want=$(printf '%s' "${AWX_ARIES_KEY_FINGERPRINT:-}" | tr -d '[:space:]')
				if [ -n "$want" ] && [ "$fp" != "$want" ]; then
					if show_fp "$want"; then
						key_reason="fingerprint $fp does not match $want"
					else
						n=$(printf '%s' "$want" | wc -c | tr -d ' ')
						key_reason="fingerprint $fp does not match AWX_ARIES_KEY_FINGERPRINT ($n characters, not a SHA256: fingerprint)"
					fi
				else
					# An assignment, not an argument: the PEM is never in
					# argv. $(...) drops the final newline; it goes back.
					nl='
'
					ARIES_PRIVATE_KEY=$(cat "$tmp")$nl
					export ARIES_PRIVATE_KEY
					key_ok=1
					record "cloud key accepted $fp"
					if [ "$(tr -d '[:space:]' <"$form")" = pem ]; then
						record "AWX_ARIES_KEY_B64 is a PEM, not base64. It was accepted. fix: set the base64 of that PEM (base64 -w0 < key on Linux, base64 -i key | tr -d '\\n' on macOS)." stderr
					fi
				fi
			fi
		fi
	fi
fi
if [ -n "$work" ]; then
	rm -rf "$work"
	trap - EXIT
fi

# The cloud key, accepted or refused, is the only key offered. A refused
# value leaves ARIES_PRIVATE_KEY set and empty, which the client refuses
# under a harness instead of falling back to ~/.ssh's default identities
# (id_ed25519 and the rest) or ssh-agent's keys.
if [ -n "${AWX_ARIES_KEY_B64:-}" ] && [ -z "${ARIES_KEY_FILE:-}" ] && [ -z "${ARIES_PRIVATE_KEY+x}" ]; then
	export ARIES_PRIVATE_KEY=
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

# The MCP server's working directory is above the repository. -C is
# added only when the client was not given one. The chosen directory is
# logged and is the only place a missing config may be written.
project=$(project_dir "$@")
if [ -n "$project" ]; then
	record "project dir $project"
	set -- -C "$project" "$@"
fi

if [ ! -x "$real" ]; then
	record "$real is not the aries client. fix: rerun the environment install" stderr
	exit 1
fi
exec "$real" "$@"
