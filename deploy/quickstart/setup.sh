#!/usr/bin/env bash
# The quickstart's setup (docs/quickstart.md): a one-shot container, on
# the official Postgres image for its bash and openssl, that the compose
# file runs before ariesd on every start. For evaluation, never
# production: docs/deploy/ has the deployments.
#
# On the first start it makes what a server needs and a person would
# otherwise make by hand: a CA and the listener's certificate for
# localhost, the first person's key, the first project's id, and the
# password file of ariesd's role, from the password Postgres's init
# generated. Every key is P-384, as docs/design/pqc.md asks. On every
# start it writes ariesd's config, which follows the profiles in use,
# and the files the person uses next to the compose file:
#
#   .aries.yaml                   the project, the server's URL, its CA
#                                 and the key, by paths in this directory
#   aries-quickstart/ca.pem       the CA, public
#   aries-quickstart/NAME.key     the person's key, mode 0600, theirs
#   aries-quickstart/next.txt     what to run next, also printed here
#
# Secrets (the CA's key, the server's key, the database's password)
# stay on the volumes, mode 0600, and are never printed; the person's
# key is a file of theirs, never printed either.
#
# QUICKSTART_USER is the first person's principal, alice by default;
# QUICKSTART_PORT the HTTPS port on 127.0.0.1, 8443 by default;
# QUICKSTART_OBSERVE=1 turns ariesd's telemetry on, for the observe
# profile. The identity profile is found by Keycloak's name on the
# network, so it needs no switch.
set -euo pipefail
umask 077

etc=/etc/aries
config=$etc/ariesd.yaml
tls_dir=$etc/tls
secret_dir=$etc/secret
login_dir=$etc/login
pgpass=$etc/postgres/pgpass
authorized=$etc/authorized_keys
project_file=$etc/project
user_file=$etc/user
db_secret=/aries-db/password
identity_secrets=/run/aries-identity/aries
work=/work
out=$work/aries-quickstart
# The uid ariesd runs as in its image (docs/deploy/ariesd-image.md).
ariesd_uid=65532

user=${QUICKSTART_USER:-alice}
https_port=${QUICKSTART_PORT:-8443}
identity_port=${QUICKSTART_IDENTITY_PORT:-8180}
control_schema=aries_control
dsn="postgres://aries@postgres:5432/aries?sslmode=disable&passfile=$pgpass"

name_re='^[a-z][a-z0-9._-]{0,63}$'

log() { printf 'aries-quickstart: %s\n' "$*" >&2; }

die() {
  log "$1"
  log "fix: $2"
  exit 1
}

observe_on() { [[ ${QUICKSTART_OBSERVE:-} == 1 ]]; }

# identity_on: Keycloak's container is on the network, which the
# identity profile alone runs; the compose file starts this container
# once Keycloak is healthy when it runs. Its alias answers with the
# container's address. Without it the name may still resolve, to
# loopback, where the host's resolver answers for every name under
# .localhost (RFC 6761): that is not Keycloak.
identity_on() {
  local addr
  addr=$(getent ahostsv4 keycloak.localhost 2>/dev/null | awk 'NR == 1 { print $1 }')
  [[ -n $addr && $addr != 127.* ]]
}

check_settings() {
  [[ $user =~ $name_re ]] ||
    die "QUICKSTART_USER is '$user'" "use lowercase letters, digits, '.', '_' or '-', starting with a letter"
  case $user in ariesd | import | ariesd-upgrade | ariesd-status)
    die "QUICKSTART_USER '$user' is a name the server keeps for itself" "choose another name" ;;
  esac
  [[ $https_port =~ ^[1-9][0-9]{0,4}$ ]] ||
    die "QUICKSTART_PORT is '$https_port'" "set it to a free port of this machine, such as 8443"
  [[ $identity_port =~ ^[1-9][0-9]{0,4}$ ]] ||
    die "QUICKSTART_IDENTITY_PORT is '$identity_port'" "set it to a free port of this machine, such as 8180"
  if [[ -n ${QUICKSTART_OBSERVE:-} ]] && ! observe_on; then
    die "QUICKSTART_OBSERVE is '${QUICKSTART_OBSERVE}'" "set it to 1 with the observe profile, or leave it unset"
  fi
  [[ -d $work ]] || die "the compose file's directory is not mounted at $work" "run docker compose from the directory that holds compose.yaml"
}

# install_pgpass writes the password file ariesd's DSN names, from the
# password Postgres's init generated, as Postgres reads one: for any
# host, port, database and role, with \ and : escaped. The password goes
# from file to file and is never an argument or printed.
install_pgpass() {
  [[ -s $db_secret ]] || die "Postgres left no password for ariesd's role in $db_secret" \
    "docker compose logs postgres; a volume from an earlier failed start is removed with docker compose down -v"
  install -d -o root -g "$ariesd_uid" -m 0750 "$etc/postgres"
  {
    printf '*:*:*:*:'
    sed -n '1{s/\\/\\\\/g;s/:/\\:/g;p;}' "$db_secret"
  } | install -o "$ariesd_uid" -g "$ariesd_uid" -m 0600 /dev/stdin "$pgpass"
}

# make_tls makes, on the first start, a CA and a certificate it signs
# for localhost and 127.0.0.1, both P-384. The CA's key stays in the
# root-only directory; ariesd reads the certificate's key alone.
make_tls() {
  install -d -o root -g root -m 0755 "$tls_dir"
  if [[ -s $tls_dir/cert.pem && -s $tls_dir/key.pem && -s $tls_dir/ca.pem ]]; then
    return 0
  fi
  local tmp
  tmp=$(mktemp -d)
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -sha384 -nodes -days 3650 -subj '/CN=Aries quickstart CA' \
    -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign' \
    -keyout "$tmp/ca.key" -out "$tmp/ca.pem" 2>/dev/null || die "could not make the CA" "read openssl's error: docker compose run --rm setup"
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -subj '/CN=localhost' \
    -keyout "$tmp/key.pem" -out "$tmp/req.pem" 2>/dev/null || die "could not make the certificate's key" "read openssl's error"
  printf 'subjectAltName=DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >"$tmp/ext"
  openssl x509 -req -in "$tmp/req.pem" -CA "$tmp/ca.pem" -CAkey "$tmp/ca.key" -CAcreateserial -sha384 -days 825 \
    -extfile "$tmp/ext" -out "$tmp/cert.pem" 2>/dev/null || die "could not sign the certificate" "read openssl's error"
  install -o root -g root -m 0600 "$tmp/ca.key" "$secret_dir/ca.key"
  install -o root -g root -m 0644 "$tmp/ca.pem" "$tls_dir/ca.pem"
  install -o root -g root -m 0644 "$tmp/cert.pem" "$tls_dir/cert.pem"
  install -o "$ariesd_uid" -g "$ariesd_uid" -m 0600 "$tmp/key.pem" "$tls_dir/key.pem"
  rm -rf "$tmp"
  log "made a P-384 CA and a certificate for localhost and 127.0.0.1"
}

# ssh_pub KEY prints the authorized_keys form of a P-384 key in PEM:
# the type, then the SSH wire form (RFC 5656 §3.1) in base64. The point
# is the last 97 bytes of the public key's DER, uncompressed.
ssh_pub() {
  local type=ecdsa-sha2-nistp384 blob
  blob=$(
    {
      printf '\0\0\0\023%s\0\0\0\010%s\0\0\0\141' "$type" nistp384
      openssl pkey -in "$1" -pubout -outform DER 2>/dev/null | tail -c 97
    } | base64 -w0
  )
  printf '%s %s\n' "$type" "$blob"
}

# make_key makes the person's key on the first start, P-384, and keeps
# a copy in the root-only directory, from which a deleted
# aries-quickstart/ is made again.
make_key() {
  local key=$secret_dir/person.key
  if [[ -s $key ]]; then
    return 0
  fi
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -out "$key.new" 2>/dev/null ||
    die "could not make the person's key" "read openssl's error: docker compose run --rm setup"
  chmod 0600 "$key.new"
  mv "$key.new" "$key"
  log "made a P-384 key for $user"
}

# install_principal writes the authorized_keys file control init reads,
# with the person's key under QUICKSTART_USER. It is the server's input,
# not sshd's: SSH is off.
install_principal() {
  local pub
  pub=$(ssh_pub "$secret_dir/person.key")
  [[ $pub == ecdsa-sha2-nistp384\ * ]] || die "could not read the person's public key" "remove the volumes (docker compose down -v) and start again"
  printf 'restrict,command="/usr/local/bin/ariesd stdio --principal %s" %s %s\n' "$user" "$pub" "$user" |
    install -o "$ariesd_uid" -g "$ariesd_uid" -m 0600 /dev/stdin "$authorized"
}

# kc_get PATH prints the body of what Keycloak answers to GET PATH, by
# its name. The image has no curl, so bash asks.
kc_get() {
  (
    exec 3<>"/dev/tcp/keycloak.localhost/$identity_port" &&
      printf 'GET %s HTTP/1.0\r\nHost: keycloak.localhost:%s\r\n\r\n' "$1" "$identity_port" >&3 &&
      sed '1,/^\r$/d' <&3
  ) 2>/dev/null
}

# setup_login, with the identity profile, keeps for ariesd the server's
# client secret that Keycloak generated, mode 0600, and the realm's key
# set, so that ariesd fetches nothing to check a token.
setup_login() {
  identity_on || return 0
  install -d -o root -g "$ariesd_uid" -m 0750 "$login_dir"
  local i jwks
  for ((i = 0; i < 120; i++)); do
    if [[ -s $identity_secrets/aries-server.secret ]] && jwks=$(kc_get /realms/aries/protocol/openid-connect/certs) && [[ $jwks == *'"keys"'*'"ES256"'* ]]; then
      install -o "$ariesd_uid" -g "$ariesd_uid" -m 0600 "$identity_secrets/aries-server.secret" "$login_dir/keycloak.secret"
      printf '%s\n' "$jwks" | install -o "$ariesd_uid" -g "$ariesd_uid" -m 0644 /dev/stdin "$login_dir/keycloak-jwks.json"
      log "sign-in at Keycloak: its client secret and key set are kept for ariesd"
      return 0
    fi
    sleep 1
  done
  die "Keycloak's realm and client secret did not appear within 120s" "docker compose logs keycloak"
}

kc_issuer() { printf 'http://keycloak.localhost:%s/realms/aries' "$identity_port"; }

# write_config writes ariesd's config, mode 0600, on every start: HTTPS
# alone with TLS 1.3, so that the key exchange is the hybrid Go offers
# first (docs/design/pqc.md), the first person as the server's admin,
# and sign-in and telemetry as the profiles in use ask.
write_config() {
  {
    printf 'dsn: %s\nproject: %s\nadmins: ["%s"]\ncontrol_schema: %s\ntransports: [https]\n' \
      "$dsn" "$(cat "$project_file")" "$user" "$control_schema"
    printf 'https:\n  listen: ":8443"\n  public_urls: [https://localhost:%s]\n  tls:\n    min_version: "1.3"\n    mode: files\n    files:\n      cert: %s/cert.pem\n      key: %s/key.pem\n' \
      "$https_port" "$tls_dir" "$tls_dir"
    printf 'telemetry:\n  principals_key: /var/lib/aries/telemetry/principals.key\n'
    if identity_on; then
      local iss
      iss=$(kc_issuer)
      printf 'login:\n  providers:\n    - name: keycloak\n      kind: oidc\n      issuer: %s\n      client_id: aries-server\n' "$iss"
      printf '      client_secret_file: %s/keycloak.secret\n      discovery: static\n' "$login_dir"
      printf '      authorization_endpoint: %s/protocol/openid-connect/auth\n      token_endpoint: %s/protocol/openid-connect/token\n' "$iss" "$iss"
      printf '      jwks_file: %s/keycloak-jwks.json\n' "$login_dir"
    fi
  } | install -o "$ariesd_uid" -g "$ariesd_uid" -m 0600 /dev/stdin "$config"
}

# next_steps prints what the person runs next. It names files, never a
# secret's value.
next_steps() {
  cat <<EOF
Aries quickstart is ready: for evaluation, not production.
  server   https://localhost:$https_port
  project  $(cat "$project_file")
  you      $user, the server's admin, with the key aries-quickstart/$user.key

In this directory (the one with compose.yaml), paste:

  curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
  aries doctor
  aries create "Try aries" -t task
  aries ready

The first line installs aries into ~/.local/bin, and says what to add
to your PATH if that is not on it. The second checks that aries reaches
the server and signs in; with no agent set up, it notes the agent's
files and still passes. .aries.yaml here names the server, its CA and
your key, so aries works in this directory and below it.

Using an agent? Set Claude Code up in this directory, then check all of it:

  aries setup claude-code --write
  aries doctor

Another agent: aries setup codex --write, for example, or
aries setup --all --write for every one aries knows.
EOF
  if identity_on; then
    cat <<EOF

Sign-in (the identity profile): invite bob, then sign him in at Keycloak,
in a data directory of his own so that you stay $user.

  aries admin principal add bob --invite bob@example.com --provider keycloak
  docker compose --profile identity exec keycloak cat /opt/keycloak/data/aries/bob.pass; echo
  mkdir -p -m 0700 aries-quickstart/bob
  ARIES_DATA_DIR="\$PWD/aries-quickstart/bob" aries login
  ARIES_DATA_DIR="\$PWD/aries-quickstart/bob" aries whoami

Sign in as bob, with that password, in the browser that opens.
EOF
  fi
  if observe_on; then
    cat <<EOF

Dashboards (the observe profile): http://127.0.0.1:${QUICKSTART_GRAFANA_PORT:-3000}
EOF
  fi
  cat <<EOF

Stop: docker compose down. Start over: docker compose down -v, then
delete .aries.yaml and aries-quickstart/. More: docs/quickstart.md.
EOF
}

# install_out writes the person's files beside the compose file, owned
# by whoever owns that directory, so that they can read their key.
install_out() {
  local owner
  owner=$(stat -c '%u:%g' "$work")
  if [[ -e $work/.aries.yaml ]] && ! grep -q '^# Written by the Aries quickstart' "$work/.aries.yaml"; then
    die "$work/.aries.yaml is not the quickstart's" "run the quickstart in a directory of its own"
  fi
  install -d -o "${owner%:*}" -g "${owner#*:}" -m 0755 "$out"
  install -o "${owner%:*}" -g "${owner#*:}" -m 0644 "$tls_dir/ca.pem" "$out/ca.pem"
  install -o "${owner%:*}" -g "${owner#*:}" -m 0600 "$secret_dir/person.key" "$out/$user.key"
  {
    printf '# Written by the Aries quickstart (docs/quickstart.md), on every start.\n'
    printf 'project: %s\nserver:\n  url: https://localhost:%s\n  ca: aries-quickstart/ca.pem\nkey: aries-quickstart/%s.key\n' \
      "$(cat "$project_file")" "$https_port" "$user"
  } | install -o "${owner%:*}" -g "${owner#*:}" -m 0644 /dev/stdin "$work/.aries.yaml"
  next_steps | install -o "${owner%:*}" -g "${owner#*:}" -m 0644 /dev/stdin "$out/next.txt"
}

main() {
  check_settings
  install -d -o root -g root -m 0755 "$etc"
  install -d -o root -g root -m 0700 "$secret_dir"
  if [[ ! -s $project_file ]]; then
    tr -d '\n' </proc/sys/kernel/random/uuid | install -o root -g root -m 0644 /dev/stdin "$project_file"
    log "the first project is $(cat "$project_file")"
  fi
  # The person's key and the admins follow the user of the first start:
  # another name would be an admin with no key, and the first one's key
  # an admin no more.
  if [[ ! -s $user_file ]]; then
    printf '%s\n' "$user" | install -o root -g root -m 0644 /dev/stdin "$user_file"
  elif [[ $(cat "$user_file") != "$user" ]]; then
    die "QUICKSTART_USER is '$user', and this quickstart was started as '$(cat "$user_file")'" \
      "start with QUICKSTART_USER=$(cat "$user_file"), or remove everything (docker compose down -v) to start again as $user"
  fi
  install_pgpass
  make_tls
  make_key
  install_principal
  setup_login
  write_config
  install_out
  next_steps
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  main "$@"
fi
