#!/usr/bin/env bash
# Runs the quickstart as a person would (docs/quickstart.md), for
# .github/workflows/quickstart.yml and for anyone checking a change to
# it: the compose file alone, copied into an empty directory, started,
# then the commands next.txt prints, with the aries on PATH in place of
# its install line. Everything it starts and makes is removed at the
# end, whatever happened.
#
#   QUICKSTART_ARIESD=IMAGE deploy/quickstart/check.sh [MODE]
#
# MODE is https (the default), identity or observe: the profile it
# starts beside the server, and what it then checks of it. It needs
# docker with Compose, curl, openssl, and aries on PATH.
set -euo pipefail

mode=${1:-https}
here=$(cd "$(dirname "$0")" && pwd)
project=aries-quickstart-check
port=${QUICKSTART_PORT:-8443}
grafana_port=${QUICKSTART_GRAFANA_PORT:-3000}

log() { printf 'quickstart-check: %s\n' "$*" >&2; }
fail() {
  log "FAIL: $*"
  exit 1
}

[[ -n ${QUICKSTART_ARIESD:-} ]] || fail "set QUICKSTART_ARIESD to the ariesd image to run"
command -v aries >/dev/null || fail "no aries on PATH"
export QUICKSTART_ARIESD

profiles=()
case $mode in
https) ;;
identity) profiles=(--profile identity) ;;
observe)
  profiles=(--profile observe)
  export QUICKSTART_OBSERVE=1
  ;;
*) fail "mode '$mode' is not https, identity or observe" ;;
esac

dir=$(mktemp -d)
compose() { docker compose -p "$project" --project-directory "$dir" -f "$dir/compose.yaml" "${profiles[@]}" "$@"; }
cleanup() {
  local status=$?
  if ((status != 0)); then
    compose logs --no-color --tail 80 >&2 || true
  fi
  compose down -v --remove-orphans >/dev/null 2>&1 || true
  # setup wrote these as the directory's owner; the directory is ours.
  rm -rf "$dir"
  exit "$status"
}
trap cleanup EXIT

cp "$here/compose.yaml" "$dir/compose.yaml"
cd "$dir"

log "starting the quickstart ($mode)"
compose up -d --wait --quiet-pull || fail "docker compose up --wait"

[[ -s aries-quickstart/next.txt ]] || fail "no aries-quickstart/next.txt"
[[ -s .aries.yaml ]] || fail "no .aries.yaml"
user=$(sed -n 's/^key: aries-quickstart\/\(.*\)\.key$/\1/p' .aries.yaml)
[[ $user == "${QUICKSTART_USER:-alice}" ]] || fail ".aries.yaml names the key of '$user'"
[[ $(stat -c %a "aries-quickstart/$user.key") == 600 ]] || fail "the key is not mode 0600"
[[ $(stat -c %u "aries-quickstart/$user.key") == "$(id -u)" ]] || fail "the key is not the directory owner's"
if compose logs setup | grep -q 'PRIVATE KEY'; then
  fail "setup's log holds a private key"
fi

log "the listener refuses TLS 1.2"
if openssl s_client -connect "127.0.0.1:$port" -tls1_2 </dev/null >/dev/null 2>&1; then
  fail "the listener took TLS 1.2"
fi
openssl s_client -connect "127.0.0.1:$port" -tls1_3 -CAfile aries-quickstart/ca.pem -verify_return_error \
  -servername localhost </dev/null >/dev/null 2>&1 || fail "TLS 1.3 against the quickstart's CA"

# run_block HEADING runs the indented lines that follow HEADING in
# next.txt, up to the first blank line after them, but the install line.
run_block() {
  local cmds
  cmds=$(awk -v h="$1" 'index($0, h) { on = 1; next } on && /^  [^ ]/ { print substr($0, 3); seen = 1; next } on && seen && /^$/ { exit }' aries-quickstart/next.txt |
    grep -v '/install.sh | sh$' || true)
  [[ -n $cmds ]] || fail "next.txt has no commands after '$1'"
  local c
  while IFS= read -r c; do
    log "next.txt: $c"
    bash -c "$c" || fail "next.txt's command failed: $c"
  done <<<"$cmds"
}

run_block "paste:"
# The agent's block: Claude Code's files written here, then all of
# doctor, the agent's steps included.
run_block "Using an agent?"

log "a second start keeps the project and the key"
key_before=$(sha256sum "aries-quickstart/$user.key")
compose up -d --wait --quiet-pull || fail "the second docker compose up --wait"
[[ $(sha256sum "aries-quickstart/$user.key") == "$key_before" ]] || fail "the second start changed the key"
aries ready >/dev/null || fail "aries ready after the second start"

case $mode in
identity)
  # aries login needs a browser; what is checked is that the server
  # names the provider and an admin can invite at it.
  curl -fsS --cacert aries-quickstart/ca.pem "https://localhost:$port/.well-known/aries" | grep -q keycloak ||
    fail "/.well-known/aries does not name the provider keycloak"
  grep -q 'aries login' aries-quickstart/next.txt || fail "next.txt does not say how to sign in"
  aries admin principal add bob --invite bob@example.com --provider keycloak || fail "inviting bob at keycloak"
  ;;
observe)
  curl -fsS "http://127.0.0.1:$grafana_port/api/health" >/dev/null || fail "Grafana does not answer"
  curl -fsS "http://127.0.0.1:$grafana_port/api/search?query=Aries" | grep -q '"type":"dash-db"' ||
    fail "Grafana has no Aries dashboard"
  ;;
esac

log "PASS ($mode)"
