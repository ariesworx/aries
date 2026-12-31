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
# docker with Compose, curl, openssl, and aries on PATH. Its requests to
# the server's HTTPS port as a browser run curl and openssl in
# deploy/docker's pinned nginx image (in_tls_image), whose OpenSSL 3.5
# has the ML-KEM hybrids the listener takes alone by default; Ubuntu
# 24.04's has none. That container takes the host's network (--network
# host) to reach the server on localhost, which needs Docker on Linux,
# or Docker Desktop with host networking turned on.
set -euo pipefail

mode=${1:-https}
here=$(cd "$(dirname "$0")" && pwd)
# The proxy profile's nginx service's image, pinned by digest.
tls_image=$(awk '/^  nginx:$/ { in_svc = 1; next } in_svc && /^  [^ #]/ { exit } in_svc && $1 == "image:" { print $2; exit }' "$here/../docker/compose.yaml")
project=aries-quickstart-check
port=${QUICKSTART_PORT:-8443}
grafana_port=${QUICKSTART_GRAFANA_PORT:-3000}
identity_port=${QUICKSTART_IDENTITY_PORT:-8180}

log() { printf 'quickstart-check: %s\n' "$*" >&2; }
fail() {
  log "FAIL: $*"
  exit 1
}

[[ -n ${QUICKSTART_ARIESD:-} ]] || fail "set QUICKSTART_ARIESD to the ariesd image to run"
[[ $tls_image =~ ^nginx:[^@[:space:]]+@sha256:[0-9a-f]{64}$ ]] || fail "deploy/docker/compose.yaml's nginx service pins no image by digest for in_tls_image: '$tls_image'"

# in_tls_image CMD... runs CMD (curl or openssl) on this machine's
# network in $tls_image, with the quickstart's CA at /ca.pem, from the
# directory the quickstart runs in.
in_tls_image() { docker run --rm -q --network host -v "$PWD/aries-quickstart/ca.pem:/ca.pem:ro" "$tls_image" "$@"; }
command -v aries >/dev/null || fail "no aries on PATH"
command -v openssl >/dev/null || fail "no openssl on PATH"
command -v curl >/dev/null || fail "no curl on PATH"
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

# refused WHAT ALERT ARGS... runs this machine's openssl s_client
# against the listener with ARGS, and fails unless the listener refused
# the handshake with ALERT: a handshake that failed for another reason
# (the listener not up, a flag openssl does not take) proves nothing.
refused() {
  local what=$1 alert=$2 out
  shift 2
  if out=$(openssl s_client -connect "127.0.0.1:$port" "$@" </dev/null 2>&1); then
    fail "the listener took $what"
  fi
  grep -q "$alert" <<<"$out" || fail "the listener did not refuse $what with '$alert': $(tail -n 2 <<<"$out")"
}
log "the listener refuses TLS 1.2"
refused "TLS 1.2" "alert protocol version" -tls1_2
log "the listener refuses a classical key exchange, and takes X25519MLKEM768"
refused "TLS 1.3 with a classical key exchange" "alert handshake failure" -tls1_3 -groups X25519:P-384:P-256
out=$(in_tls_image openssl s_client -connect "127.0.0.1:$port" -tls1_3 -groups X25519MLKEM768 -CAfile /ca.pem -verify_return_error \
  -servername localhost </dev/null 2>&1) || fail "TLS 1.3 with X25519MLKEM768 against the quickstart's CA: $(tail -n 2 <<<"$out")"
grep -q '^Negotiated TLS1.3 group: X25519MLKEM768$' <<<"$out" || fail "the listener did not negotiate X25519MLKEM768: $(grep -i group <<<"$out")"

# run_block HEADING [SKIP] runs the indented lines that follow HEADING
# in next.txt, up to the first blank line after them, but the install
# line and those that match the extended regular expression SKIP.
run_block() {
  local cmds skip=${2:-'^$'}
  cmds=$(awk -v h="$1" 'index($0, h) { on = 1; next } on && /^  [^ ]/ { print substr($0, 3); seen = 1; next } on && seen && /^$/ { exit }' aries-quickstart/next.txt |
    grep -v '/install.sh | sh$' | grep -Ev "$skip" || true)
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

# login_by_url signs bob in through the server, as next.txt's sign-in
# block does, with curl as the browser: aries login --url prints the
# server's address, the server sends the browser to Keycloak, bob signs
# in with his password from Keycloak's volume, Keycloak sends the
# browser back to the server, which exchanges the code with Keycloak
# from its own container (the server's side of sign-in, by the
# issuer's name), and the browser's last stop is pasted back to aries.
# deploy/docker/smoke.sh's own does the same, with more checks. bob's
# password goes from Keycloak's volume to the form through a pipe.
login_by_url() {
  local kc=(curl -sS --max-time 20 --resolve "keycloak.localhost:$identity_port:127.0.0.1")
  local issuer=http://keycloak.localhost:$identity_port/realms/aries
  local fifo=$dir/login.fifo errf=$dir/login.err authorize='' location page action jar pid i
  mkfifo "$fifo"
  ARIES_DATA_DIR=$PWD/aries-quickstart/bob aries login --url <"$fifo" >"$dir/login.out" 2>"$errf" &
  pid=$!
  exec 4>"$fifo"
  for ((i = 0; i < 150; i++)); do
    authorize=$(grep -Eo "https://localhost:$port/oauth/authorize[?][^ ]+" "$errf" | head -n 1 || true)
    [[ -n $authorize ]] && break
    sleep 0.2
  done
  [[ -n $authorize ]] || fail "aries login --url printed no URL: $(cat "$errf")"
  location=$(in_tls_image curl -sS --max-time 20 --cacert /ca.pem -o /dev/null -w '%{redirect_url}' "$authorize")
  [[ $location == "$issuer/protocol/openid-connect/auth?"* ]] || fail "the server did not send the browser to Keycloak: ${location:-no redirect}"
  jar=$(mktemp "$dir/jar.XXXXXX")
  page=$("${kc[@]}" -D "$jar" "$location") || fail "Keycloak's sign-in page did not load"
  printf 'Cookie: %s\n' "$(sed -n 's/^[Ss]et-[Cc]ookie: \([^;]*\);.*/\1/p' "$jar" | paste -sd ';' -)" >"$jar.cookie"
  action=$(grep -o 'action="[^"]*"' <<<"$page" | head -n 1 | sed 's/^action="//; s/"$//; s/&amp;/\&/g')
  [[ $action == "$issuer/login-actions/authenticate?"* ]] || fail "Keycloak's sign-in page has no login form"
  location=$(compose exec -T keycloak cat /opt/keycloak/data/aries/bob.pass |
    "${kc[@]}" -H @"$jar.cookie" -o /dev/null -w '%{redirect_url}' \
      --data-urlencode username=bob --data-urlencode 'password@-' "$action") || fail "Keycloak did not take the login form"
  [[ $location == "https://localhost:$port/auth/callback?"* ]] || fail "Keycloak did not send the browser back to the server: ${location:-no redirect}"
  location=$(in_tls_image curl -sS --max-time 20 --cacert /ca.pem -o /dev/null -w '%{redirect_url}' "$location")
  [[ $location =~ ^http://127[.]0[.]0[.]1:[0-9]+/callback[?] ]] ||
    fail "the server did not exchange Keycloak's code and send the browser back to aries: ${location:-no redirect}"
  printf '%s\n' "$location" >&4
  exec 4>&-
  wait "$pid" || fail "aries login --url failed: $(cat "$dir/login.out" "$errf")"
}

if [[ $mode != observe ]] && compose ps --format '{{.Ports}}' | grep -q ':3000->'; then
  fail "Grafana's port is published without the observe profile"
fi

if [[ $mode == https ]]; then
  log "another QUICKSTART_USER is refused"
  if QUICKSTART_USER=carol compose run --rm --no-deps setup >"$dir/carol.log" 2>&1; then
    fail "setup took QUICKSTART_USER=carol after a start as $user"
  fi
  grep -q "started as '$user'" "$dir/carol.log" || fail "setup's refusal does not name the first user: $(tail -n 3 "$dir/carol.log")"
fi

case $mode in
identity)
  in_tls_image curl -fsS --cacert /ca.pem "https://localhost:$port/.well-known/aries" | grep -q keycloak ||
    fail "/.well-known/aries does not name the provider keycloak"
  # next.txt's sign-in block, with its interactive login done by
  # login_by_url and its password line, which prints the password, left
  # out.
  run_block "Sign-in (the identity profile)" 'aries login|aries whoami|bob[.]pass'
  login_by_url
  ARIES_DATA_DIR=$PWD/aries-quickstart/bob aries whoami | grep -q 'signed in .*at keycloak' ||
    fail "bob is not signed in at keycloak"
  ;;
observe)
  curl -fsS "http://127.0.0.1:$grafana_port/api/health" >/dev/null || fail "Grafana does not answer"
  curl -fsS "http://127.0.0.1:$grafana_port/api/search?query=Aries" | grep -q '"type":"dash-db"' ||
    fail "Grafana has no Aries dashboard"
  ;;
esac

log "PASS ($mode)"
