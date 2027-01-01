#!/bin/sh
# Set up an Aries server on a fresh Ubuntu 24.04 LTS or 26.04 LTS
# machine: what the steps of docs/server.md do by hand, for a server of
# many projects, with Postgres on the machine or a Postgres the operator
# names; serving HTTPS by the deployment profile chosen
# (docs/design/transport.md, section 3), and SSH only when asked for,
# with sshd reading the keys ariesd writes from its control store.
#
#   curl -fsSLO https://raw.githubusercontent.com/ariesworx/aries/main/install-server.sh
#   sudo sh install-server.sh --admin alice --admin-key alice.pub --host aries.example.com
#
# Run with -h for the options. Each step checks before it acts, so a
# second run changes nothing and says so, and a run that was interrupted
# is finished by running it again. --dry-run prints what it would do.
#
# docs/server.md is the reference: "With the installer" maps each step
# below to the section it follows, and scripts/installserver_test.go
# fails when the two drift. The binaries are installed and verified by
# install.sh, which holds the release key; this script holds none.
#
# The database steps (2, 3 and 5) do not depend on how clients reach
# the server. --profile chooses the transports and where the TLS
# certificate comes from (steps 5 to 7); SSH's steps (sshd, the keys
# file, the forced command) run only with --enable-ssh or the profile
# ssh-only, so a default install exposes no SSH path, and --disable-ssh
# removes them from a server that had SSH on (step 12).
set -eu

usage() {
	cat <<'EOF'
usage: install-server.sh --admin NAME --admin-key FILE [--host HOST]
                         [--profile internet|private|airgapped|ssh-only]
                         [--enable-ssh | --disable-ssh]
                         [--url URL] [--listen ADDR] [--tls acme|files|proxy]
                         [--cert FILE --key FILE] [--acme-email ADDR] [--acme-directory URL]
                         [--trusted ADDRS] [--port PORT]
                         [--project NAME] [--prefix P] [--version vX.Y.Z] [--releases SOURCE]
                         [--dsn URL [--db-password-file FILE]]
                         [--legacy-signing] [--apparmor] [--dry-run]

Sets up an Aries server on Ubuntu 24.04 LTS or 26.04 LTS, as root,
following docs/server.md: Postgres, its role and database for ariesd,
ariesd and aries, the config file, TLS, the systemd unit, the first
admin, and sshd when SSH is on. Prints the .aries.yaml a repository
commits, and writes it to /etc/aries/first-project.aries.yaml.

  --admin NAME       the first server admin's principal name
  --admin-key FILE   that admin's SSH public key (a .pub file): it signs
                     in over HTTPS, and over SSH when SSH is on. P-384
                     (ssh-keygen -t ecdsa -b 384) or RSA: Ed25519 and
                     P-256 are refused without --legacy-signing
  --host HOST        the server's DNS name or address, for .aries.yaml
                     (default: this machine's hostname -f)
  --profile P        internet (the default): HTTPS with a certificate
                     whose key is P-384 or ML-DSA (--cert, --key);
                     private: HTTPS with the company CA's
                     certificate (--cert, --key) or behind a proxy;
                     airgapped: HTTPS with the site CA's certificate;
                     ssh-only: SSH alone, as servers were before HTTPS
  --enable-ssh       serve SSH beside HTTPS: sshd, its drop-in and the
                     keys file
  --disable-ssh      turn SSH off on a server that served it: import the
                     keys of the aries account's authorized_keys, then
                     remove it, sshd's drop-in, the keys file and its
                     unit drop-in, and the bridge's AppArmor profile.
                     Set transports: without ssh in the config file, and
                     restart ariesd, first
  --url URL          the https:// URL clients use, server.url
                     (default: https://HOST)
  --listen ADDR      the HTTPS listener's HOST:PORT (default :443, or
                     127.0.0.1:8443 behind a proxy)
  --tls MODE         files or proxy, in place of the profile's; acme
                     only with --legacy-signing, since its certificates
                     are P-256 (docs/server.md, Moving off ACME)
  --cert FILE        files: the certificate chain, PEM, leaf first
  --key FILE         files: its private key, PEM, copied to a 0600 file
  --acme-email ADDR  acme: an address the ACME server may write to
  --acme-directory URL
                     acme: an internal ACME server's directory URL
                     (default: Let's Encrypt)
  --trusted ADDRS    proxy: the proxy's addresses or networks, comma-
                     separated, which alone may connect (default 127.0.0.1)
  --port PORT        sshd's port, if not 22, for .aries.yaml
  --host-key TYPE    p384 or ed25519, with SSH on: whether sshd also
                     serves a P-384 host key, which this release's aries
                     takes before Ed25519. Default: p384 where this run
                     sets SSH up first, and pinned beside the Ed25519
                     key; on a server that served SSH before, the host
                     keys are left as they are, since its clients pin
                     Ed25519 alone (docs/server.md, Adding a P-384 host
                     key). p384 there serves it once it is pinned;
                     ed25519 serves Ed25519 alone
  --project NAME     the code name of the first project (default: first)
  --prefix P         what the first project's issue ids start with
                     (default: ar)
  --version V        the aries release to install (default: the latest)
  --releases SOURCE  where releases are read from, as install.sh's
                     ARIES_RELEASES; also written to the config file
                     for ariesd upgrade (default: $ARIES_RELEASES, or
                     GitHub)
  --dsn URL          use the Postgres 16 or newer this postgres:// URL
                     names, on another machine or a managed service, in
                     place of installing one here; its role and database
                     are made beforehand, as docs/server.md says. No
                     password in it
  --db-password-file FILE
                     the password of the role --dsn names, alone on one
                     line, which is copied to a 0600 file ariesd reads
  --legacy-signing   take Ed25519 and P-256 signatures, which ariesd
                     refuses by default: an --admin-key of those types,
                     and --tls acme. Writes crypto: legacy_signing: allow
                     into the config file, which a release by 31 March
                     2027 removes, with this option (docs/server.md,
                     Moving off Ed25519 and P-256)
  --apparmor         also confine ariesd with the AppArmor profiles
  --dry-run          print every action, and change nothing
  -h, --help         show this help

Without --dsn, Postgres comes from the PostgreSQL project's apt
repository (apt.postgresql.org), whose key is checked against the
fingerprint pinned below, unless a Postgres 16 or newer already runs
here, which is used as it is. ariesd signs in to it over its unix
socket as the role of its own user, so there is no password at all.

install.sh and the AppArmor profiles are read from beside this script
when it is run from a checkout of aries, and otherwise downloaded from
https://raw.githubusercontent.com/ariesworx/aries/main, as the guide
downloads them.

No secret is ever an argument or printed: the only password is the one
--db-password-file holds, read from that file and never shown.
EOF
}

# The Postgres release Aries is tested with, and the oldest ariesd opens:
# version.PostgresMajor and version.PostgresMin, which a test keeps
# these equal to.
pg_major=18
pg_min=16
# The PostgreSQL project's apt repository (PGDG), and the fingerprint of
# the key its packages are signed with, which a test keeps equal to CI's.
pgdg_url=https://apt.postgresql.org/pub/repos/apt
pgdg_key_url=https://www.postgresql.org/media/keys/ACCC4CF8.asc
pgdg_key_fingerprint=B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8
pgdg_key=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
pgdg_list=/etc/apt/sources.list.d/pgdg.list

raw_url=https://raw.githubusercontent.com/ariesworx/aries/main
config=/etc/aries/ariesd.yaml
first_project=/etc/aries/first-project.aries.yaml
home=/var/lib/aries
authorized=$home/.ssh/authorized_keys
keys_file=$home/.ssh/aries_keys
# With SSH off, the first admin's key line is in a file of ariesd's own,
# which no sshd reads, for control init to take into the control store.
admin_keys=/etc/aries/admin.keys
# HTTPS: the certificate's files, and ACME's cache.
tls_dir=/etc/aries/tls
tls_cert=$tls_dir/cert.pem
tls_key=$tls_dir/key.pem
acme_cache=$home/acme
control_schema=aries_control
pg_socket=/var/run/postgresql
db_files=/etc/aries/postgres
pgpass=$db_files/pgpass
# The connections ariesd may hold: db_conns_per_server, and one for the
# writers' locks. Postgres keeps superuser_reserved_connections for
# itself, and an operator's command or a dump needs a few more.
ariesd_conns=33
spare_conns=10

# The statements of docs/server.md, step 2, which a test keeps equal to
# the guide's block.
sql_role="CREATE ROLE aries LOGIN;"
sql_database="CREATE DATABASE aries OWNER aries TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER libc LOCALE 'C';"
sql_revoke="REVOKE ALL ON DATABASE aries FROM PUBLIC;"

say() { printf '%s\n' "$*"; }
die() { # message fix
	printf 'install-server.sh: %s\n' "$1" >&2
	if [ -n "${2:-}" ]; then printf 'fix: %s\n' "$2" >&2; fi
	exit 1
}
usage_die() { # message fix
	printf 'install-server.sh: %s\n' "$1" >&2
	printf 'fix: %s\n' "$2" >&2
	exit 2
}
have() { _have=$(command -v "$1" 2>&1) && [ -n "$_have" ]; }

admin='' admin_key='' host='' port='' project=first prefix='' version='' dry=0 apparmor=0 legacy=0
dsn_opt='' db_password_file=''
profile=internet enable_ssh=0 disable_ssh=0 plan=0 url='' listen='' tls='' cert_opt='' key_opt='' acme_email='' acme_directory='' trusted=''
host_key='' serve_p384=0 sshd_dir=/etc/ssh
releases=${ARIES_RELEASES:-}
while [ $# -gt 0 ]; do
	case $1 in
	--admin | --admin-key | --host | --port | --project | --prefix | --version | --releases | --dsn | --db-password-file | \
		--profile | --url | --listen | --tls | --cert | --key | --acme-email | --acme-directory | --trusted | --host-key)
		[ $# -ge 2 ] || usage_die "$1 needs a value" "run with -h for the options"
		_opt=$1 _val=$2
		shift ;;
	--admin=* | --admin-key=* | --host=* | --port=* | --project=* | --prefix=* | --version=* | --releases=* | --dsn=* | --db-password-file=* | \
		--profile=* | --url=* | --listen=* | --tls=* | --cert=* | --key=* | --acme-email=* | --acme-directory=* | --trusted=* | --host-key=*)
		_opt=${1%%=*} _val=${1#*=} ;;
	--apparmor | --dry-run | --enable-ssh | --disable-ssh | --plan | --legacy-signing) _opt=$1 ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; usage_die "unknown option $1" "run with -h for the options" ;;
	esac
	case $_opt in
	--admin) admin=$_val ;;
	--admin-key) admin_key=$_val ;;
	--host) host=$_val ;;
	--port) port=$_val ;;
	--project) project=$_val ;;
	--prefix) prefix=$_val ;;
	--version) version=$_val ;;
	--releases) releases=$_val ;;
	--dsn) dsn_opt=$_val ;;
	--db-password-file) db_password_file=$_val ;;
	--profile) profile=$_val ;;
	--url) url=$_val ;;
	--listen) listen=$_val ;;
	--tls) tls=$_val ;;
	--cert) cert_opt=$_val ;;
	--key) key_opt=$_val ;;
	--acme-email) acme_email=$_val ;;
	--acme-directory) acme_directory=$_val ;;
	--trusted) trusted=$_val ;;
	--host-key) host_key=$_val ;;
	--apparmor) apparmor=1 ;;
	--dry-run) dry=1 ;;
	--enable-ssh) enable_ssh=1 ;;
	--disable-ssh) disable_ssh=1 ;;
	--plan) plan=1 ;;
	--legacy-signing) legacy=1 ;;
	esac
	shift
done

# The options are checked before the machine is, so a mistake costs nothing.
[ -n "$admin" ] || usage_die "--admin is required" "--admin alice, the first server admin's principal name"
printf '%s\n' "$admin" | grep -Eq '^[a-z][a-z0-9._-]{0,63}$' ||
	usage_die "--admin $admin is not a principal name" "use a lowercase letter, then up to 63 lowercase letters, digits, '.', '_' or '-'"
case $admin in ariesd | import | ariesd-upgrade | ariesd-status)
	usage_die "--admin $admin is a name the server uses itself" "choose another name" ;;
esac
[ -n "$admin_key" ] || usage_die "--admin-key is required" "--admin-key alice.pub, the admin's SSH public key"
if [ ! -f "$admin_key" ] || [ ! -r "$admin_key" ]; then
	usage_die "cannot read --admin-key $admin_key" "name the admin's public key file, such as id_ecdsa.pub"
fi
if grep -q 'PRIVATE KEY' "$admin_key"; then
	usage_die "--admin-key $admin_key is a private key, which this installer never uses" "name the public key, the file that ends in .pub"
fi
# One line, "TYPE BASE64 [COMMENT]", with nothing that would need quoting
# in authorized_keys.
admin_line=$(grep -v -e '^[[:space:]]*$' -e '^#' "$admin_key")
case $admin_line in *'
'*) usage_die "--admin-key $admin_key holds more than one key" "name a file with one public key" ;;
esac
printf '%s\n' "$admin_line" | grep -Eq '^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/]+={0,3}( [A-Za-z0-9@._+=:-]*)?$' ||
	usage_die "--admin-key $admin_key is not an SSH public key line" "name a file such as id_ecdsa.pub: TYPE KEY [COMMENT], with a plain comment"
admin_key_type=$(printf '%s\n' "$admin_line" | cut -d' ' -f1)
# ariesd refuses Ed25519 and P-256 keys by default (docs/design/pqc.md
# §5.4): an admin with one could not sign in.
case $admin_key_type in ssh-ed25519 | ecdsa-sha2-nistp256)
	[ "$legacy" = 1 ] || usage_die "--admin-key $admin_key is $admin_key_type, which ariesd refuses: NIST disallows signing with Ed25519 and P-256 after 2027" \
		"make a P-384 key (ssh-keygen -t ecdsa -b 384) and name its .pub; or add --legacy-signing, which keeps such keys until a release by 31 March 2027 removes it" ;;
esac
admin_key_blob=$(printf '%s\n' "$admin_line" | cut -d' ' -f2)
admin_key_comment=$(printf '%s\n' "$admin_line" | cut -s -d' ' -f3)
if ! printf '%s\n' "$project" | grep -Eq '^[a-z0-9]+(-[a-z0-9]+)*$' || [ ${#project} -gt 64 ]; then
	usage_die "--project $project is not a code name" "use lowercase letters and digits, with inner hyphens, such as acme"
fi
if [ -n "$prefix" ] && { ! printf '%s\n' "$prefix" | grep -Eq '^[a-z][a-z0-9]*(-[a-z0-9]+)*$' || [ ${#prefix} -gt 32 ]; }; then
	usage_die "--prefix $prefix is not an issue-id prefix" "use a lowercase letter, then lowercase letters and digits, with inner hyphens, at most 32, such as acme"
fi
if [ -n "$host" ]; then
	printf '%s\n' "$host" | grep -Eq '^[A-Za-z0-9.:-]+$' ||
		usage_die "--host $host is not a host name or an address" "give the name or address clients reach sshd at, such as aries.example.com"
fi
if [ -n "$port" ]; then
	if ! printf '%s\n' "$port" | grep -Eq '^[1-9][0-9]{0,4}$' || [ "$port" -gt 65535 ]; then
		usage_die "--port $port is not a port" "give sshd's port, such as 2222"
	fi
fi
if [ -n "$version" ]; then
	printf '%s\n' "$version" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' ||
		usage_die "--version $version is not a release version" "--version v0.6.0"
fi
case $releases in
'' | github | https://* | http://127.0.0.1* | 'http://[::1]'* | file:///* | file://localhost/* | /*) ;;
*) usage_die "--releases is not github, an https URL, a file:// URL or an absolute directory" "see docs/install.md, Where releases are read from" ;;
esac
case $releases in *[[:space:]\'\"\\]*)
	usage_die "--releases holds a space or a quote" "give the plain URL or path of the mirror" ;;
esac
# A --dsn is never quoted back: it is checked for a password first, and
# what it holds otherwise is the operator's.
if [ -n "$dsn_opt" ]; then
	case $dsn_opt in postgres://* | postgresql://*) ;;
	*) usage_die "--dsn is not a postgres:// URL" "give ariesd's role and database as postgres://aries@db.example.com/aries?sslmode=verify-full (docs/server.md, Managed services)" ;;
	esac
	_authority=${dsn_opt#*://}
	_authority=${_authority%%[/?]*}
	case $_authority in *:*@*)
		usage_die "--dsn holds a password, which would be on this command line" "leave it out of the URL, and give it in a file with --db-password-file FILE" ;;
	esac
	case $dsn_opt in *[?\&]password=*)
		usage_die "--dsn holds a password, which would be on this command line" "leave it out of the URL, and give it in a file with --db-password-file FILE" ;;
	esac
	case $dsn_opt in *[[:space:]\'\"\\]*)
		usage_die "--dsn holds a space or a quote" "give the plain URL, with any space percent-encoded (%20)" ;;
	esac
fi
if [ -n "$db_password_file" ]; then
	[ -n "$dsn_opt" ] || usage_die "--db-password-file is for the Postgres --dsn names" \
		"give --dsn too; without it this installer runs Postgres here, where ariesd needs no password"
	case $dsn_opt in *[?\&]passfile=*)
		usage_die "--dsn names a passfile, and --db-password-file gives another" "give one: leave passfile= out of the URL, or leave out --db-password-file" ;;
	esac
	if [ ! -f "$db_password_file" ] || [ ! -r "$db_password_file" ]; then
		usage_die "cannot read --db-password-file $db_password_file" "name a file that holds the role's password alone on one line, readable by root alone"
	fi
	_lines=$(grep -c '' "$db_password_file") || _lines=0
	if [ "$_lines" -gt 1 ]; then
		usage_die "--db-password-file $db_password_file holds more than one line" "put the password alone on its one line"
	fi
	[ -n "$(sed -n 1p "$db_password_file")" ] ||
		usage_die "--db-password-file $db_password_file is empty" "put the role's password alone on its one line"
fi

# The profile (docs/server.md, Profiles): the transports, and where the
# TLS certificate comes from unless --tls says. SSH is on only with
# --enable-ssh, or alone with ssh-only.
case $profile in
internet) ssh_on=$enable_ssh https_on=1 tls=${tls:-files} ;;
private | airgapped) ssh_on=$enable_ssh https_on=1 tls=${tls:-files} ;;
ssh-only) ssh_on=1 https_on=0 ;;
*) usage_die "--profile $profile is not internet, private, airgapped or ssh-only" "see docs/server.md, Profiles" ;;
esac
if [ "$disable_ssh" = 1 ]; then
	[ "$enable_ssh" = 0 ] || usage_die "--enable-ssh and --disable-ssh say opposite things" "give the one you mean"
	[ "$https_on" = 1 ] || usage_die "--profile ssh-only serves SSH alone, so with SSH off the server would serve nothing" \
		"give the profile the server serves HTTPS by, such as --profile private, with its options (docs/server.md, Profiles)"
fi
if [ "$https_on" = 0 ]; then
	[ -z "$url$listen$tls$cert_opt$key_opt$acme_email$acme_directory$trusted" ] ||
		usage_die "--url, --listen, --tls, --cert, --key, --acme-email, --acme-directory and --trusted are HTTPS's, and --profile ssh-only serves none" \
			"leave them out, or choose another profile"
else
	case $tls in
	acme | files | proxy) ;;
	*) usage_die "--tls $tls is not acme, files or proxy" "see docs/server.md, Certificates" ;;
	esac
	# ACME's certificates are P-256, which ariesd refuses by default
	# (docs/design/pqc.md §5.4, PQ-9).
	if [ "$tls" = acme ] && [ "$legacy" = 0 ]; then
		usage_die "--tls acme is refused: ACME's certificates are P-256, and NIST disallows signing with P-256 after 2027" \
			"give --cert and --key of a certificate whose key is P-384 or ML-DSA, in files mode (docs/server.md, Moving off ACME); or add --legacy-signing, which keeps ACME until a release by 31 March 2027 removes it"
	fi
	if [ "$tls" != files ] && [ -n "$cert_opt$key_opt" ]; then
		usage_die "--cert and --key are for --tls files, and TLS is $tls here" "leave them out, or give --tls files"
	fi
	if [ "$tls" != acme ] && [ -n "$acme_email$acme_directory" ]; then
		usage_die "--acme-email and --acme-directory are for --tls acme, and TLS is $tls here" "leave them out, or give --tls acme"
	fi
	if [ "$tls" != proxy ] && [ -n "$trusted" ]; then
		usage_die "--trusted is for --tls proxy, and TLS is $tls here" "leave it out, or give --tls proxy"
	fi
	if [ "$profile" = airgapped ] && [ "$tls" = acme ] && [ -z "$acme_directory" ]; then
		usage_die "--profile airgapped reaches nothing outside, and ACME without --acme-directory is Let's Encrypt's, on the internet" \
			"give the site CA's certificate with --cert and --key, or an internal ACME server with --acme-directory"
	fi
	case $tls in
	files)
		if [ -z "$cert_opt" ] || [ -z "$key_opt" ]; then
			usage_die "--tls files needs --cert and --key" "give the certificate chain and its key, in PEM, whose key is P-384 or ML-DSA, from the company's or the site's CA (docs/server.md, Moving off ACME)"
		fi
		for _f in "$cert_opt" "$key_opt"; do
			if [ ! -f "$_f" ] || [ ! -r "$_f" ]; then
				usage_die "cannot read $_f" "name the PEM files of the certificate and its key"
			fi
		done
		if ! grep -q 'BEGIN CERTIFICATE' "$cert_opt" || grep -q 'PRIVATE KEY' "$cert_opt"; then
			usage_die "--cert $cert_opt is not a certificate in PEM" "name the certificate chain, leaf first, and give its key with --key"
		fi
		grep -q 'PRIVATE KEY' "$key_opt" ||
			usage_die "--key $key_opt is not a private key in PEM" "name the certificate's key"
		# A P-256 or Ed25519 certificate is served, and warned of: the
		# operator's CA chose it (docs/design/pqc.md §5.4).
		if [ "$legacy" = 0 ] && have openssl &&
			openssl x509 -in "$cert_opt" -noout -text 2>/dev/null | grep -Eq 'ASN1 OID: prime256v1|NIST CURVE: P-256|Public Key Algorithm: ED25519'; then
			printf 'install-server.sh: warning: --cert %s has a P-256 or Ed25519 key, which NIST disallows signing with after 2027; ariesd serves it and warns at start: replace it with a certificate whose key is P-384 or ML-DSA (docs/server.md, Moving off ACME)\n' "$cert_opt" >&2
		fi
		;;
	acme)
		if [ -n "$acme_email" ]; then
			printf '%s\n' "$acme_email" | grep -Eq '^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+$' ||
				usage_die "--acme-email $acme_email is not an address" "give an address such as ops@example.com"
		fi
		if [ -n "$acme_directory" ]; then
			printf '%s\n' "$acme_directory" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$' ||
				usage_die "--acme-directory $acme_directory is not an https:// URL" "give the ACME server's directory URL"
		fi
		;;
	proxy)
		trusted=${trusted:-127.0.0.1}
		for _t in $(printf '%s\n' "$trusted" | tr ',' ' '); do
			printf '%s\n' "$_t" | grep -Eq '^[0-9A-Fa-f:.]+(/[0-9]{1,3})?$' ||
				usage_die "--trusted $_t is not an address or a network" "give the proxy's addresses, comma-separated, such as 10.0.0.5,10.0.1.0/24"
		done
		;;
	esac
	if [ -z "$listen" ]; then
		listen=:443
		[ "$tls" != proxy ] || listen=127.0.0.1:8443
	fi
	if ! printf '%s\n' "$listen" | grep -Eq '^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]*):[1-9][0-9]{0,4}$' || [ "${listen##*:}" -gt 65535 ]; then
		usage_die "--listen $listen is not HOST:PORT" "give the listener's address, such as :443 or 127.0.0.1:8443"
	fi
	if [ -n "$url" ]; then
		printf '%s\n' "$url" | grep -Eq '^https://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?(/[A-Za-z0-9._~-]+)*$' ||
			usage_die "--url $url is not an https:// URL of the server" "give the URL clients use, such as https://aries.example.com"
	fi
fi
if [ "$ssh_on" = 0 ] && [ -n "$port" ]; then
	usage_die "--port is sshd's, and SSH is off" "leave it out, or give --enable-ssh"
fi
case $host_key in
'' | p384 | ed25519) ;;
*) usage_die "--host-key $host_key is not p384 or ed25519" "see docs/server.md, Adding a P-384 host key" ;;
esac
if [ "$ssh_on" = 0 ] && [ -n "$host_key" ]; then
	usage_die "--host-key is sshd's, and SSH is off" "leave it out, or give --enable-ssh"
fi
# aries refuses an Ed25519 host key by default (docs/design/pqc.md §5.4).
if [ "$host_key" = ed25519 ] && [ "$legacy" = 0 ]; then
	usage_die "--host-key ed25519 serves Ed25519 alone, which this release's aries refuses" \
		"leave --host-key out, or give p384; or add --legacy-signing, which also writes crypto: legacy_signing: allow into the first project's .aries.yaml, until a release by 31 March 2027 removes it"
fi
if [ "$https_on" = 1 ] && [ -z "$url" ]; then
	case $host in *:*)
		usage_die "--host $host is an IPv6 address, which a URL needs in brackets" "give the server's URL with --url, such as https://[2001:db8::5]" ;;
	esac
fi

# the_host prints the server's name or address, as clients have it.
the_host() { printf '%s\n' "${host:-$(hostname -f 2>/dev/null || hostname)}"; }

# the_url prints the URL clients use: --url, or https://HOST, with the
# listener's port where clients reach it directly on another than 443.
the_url() {
	if [ -n "$url" ]; then
		printf '%s\n' "$url"
	elif [ "$tls" = proxy ] || [ "${listen##*:}" = 443 ]; then
		printf 'https://%s\n' "$(the_host)"
	else
		printf 'https://%s:%s\n' "$(the_host)" "${listen##*:}"
	fi
}

# the_domain prints the host of the URL: the name ACME gets a
# certificate for.
the_domain() {
	_d=$(the_url)
	_d=${_d#https://}
	printf '%s\n' "${_d%%[:/]*}"
}

# the_transports prints transports: as the profile has it.
the_transports() {
	if [ "$https_on" = 0 ]; then
		printf '[ssh]\n'
	elif [ "$ssh_on" = 1 ]; then
		printf '[https, ssh]\n'
	else
		printf '[https]\n'
	fi
}

# print_plan says what the options serve and which files the run would
# write, from the options alone: what --dry-run then shows step by
# step, on the machine. Files ariesd writes itself are in parentheses.
print_plan() {
	say "profile: $profile"
	say "transports: $(the_transports)"
	if [ "$https_on" = 1 ]; then
		say "https: $(the_url), listening on $listen, TLS by $tls"
	fi
	[ "${legacy:-0}" = 0 ] || say "crypto: legacy_signing: allow, warned: the setting goes in a release by 31 March 2027"
	say "writes:"
	say "  /etc/aries/ariesd.yaml"
	say "  $first_project"
	say "  /etc/systemd/system/ariesd.service"
	say "  /etc/sudoers.d/aries"
	say "  $home/telemetry/ (and ariesd: the key for principals' stand-ins in it)"
	say "  /etc/systemd/system/ariesd.service.d/stand-ins.conf"
	if [ "$https_on" = 1 ]; then
		case $tls in
		files)
			say "  $tls_cert"
			say "  $tls_key"
			;;
		acme) say "  $acme_cache/ (and ariesd: the account's key and the certificates in it)" ;;
		esac
		[ "${listen##*:}" -ge 1024 ] || say "  /etc/systemd/system/ariesd.service.d/https.conf"
		[ "$tls" != acme ] || say "  /etc/systemd/system/ariesd.service.d/acme.conf"
	fi
	if [ "$ssh_on" = 1 ]; then
		say "  $authorized"
		say "  /etc/systemd/system/ariesd.service.d/keys.conf"
		say "  /etc/ssh/sshd_config.d/00-aries.conf"
		say "  /etc/ssh/sshd_config.d/00-aries-kex.conf (only where sshd -T does not list mlkem768x25519-sha256 and sshd takes it)"
		say "  ($keys_file)"
		case $host_key in
		p384) say "  /etc/ssh/ssh_host_ecdsa384_key and /etc/ssh/sshd_config.d/00-aries-hostkeys.conf, which serves it" ;;
		ed25519) ;;
		*) say "  /etc/ssh/ssh_host_ecdsa384_key and /etc/ssh/sshd_config.d/00-aries-hostkeys.conf, which serves it with the default keys there are, on a machine this run installs first" ;;
		esac
	else
		say "  $admin_keys"
	fi
	if [ "$apparmor" = 1 ]; then
		say "  /etc/apparmor.d/ariesd"
		if [ "$ssh_on" = 1 ]; then
			say "  /etc/apparmor.d/ariesd-stdio"
		else
			say "  /etc/apparmor.d/ariesd-default"
		fi
		say "  /etc/apparmor.d/abstractions/ariesd-admin"
		say "  /etc/apparmor.d/tunables/ariesd"
		say "  /etc/systemd/system/ariesd.service.d/apparmor.conf"
	fi
	if [ "$https_on" = 1 ] && [ "$tls" != proxy ]; then
		say "opens, if ufw is active: ${listen##*:}/tcp"
	fi
	if [ "$disable_ssh" = 1 ]; then
		say "removes, where they are:"
		say "  /etc/ssh/sshd_config.d/00-aries.conf"
		say "  /etc/ssh/sshd_config.d/00-aries-kex.conf"
		say "  $authorized (its keys imported into the control store first)"
		say "  $keys_file"
		say "  $home/.ssh/ (when nothing else is in it)"
		say "  /etc/systemd/system/ariesd.service.d/keys.conf"
		say "  /etc/apparmor.d/ariesd-stdio"
	fi
}

if [ "$plan" = 1 ]; then
	print_plan
	exit 0
fi

# The machine: an Ubuntu LTS release docs/server.md was run on, which
# scripts/installserver_test.go holds to the guide's list.
ubuntu_versions='24.04 26.04'
releases_text='Ubuntu 24.04 LTS or 26.04 LTS'
os_id=$(sed -n 's/^ID=//p' /etc/os-release 2>/dev/null | tr -d '"')
os_version=$(sed -n 's/^VERSION_ID=//p' /etc/os-release 2>/dev/null | tr -d '"')
os_codename=$(sed -n 's/^VERSION_CODENAME=//p' /etc/os-release 2>/dev/null | tr -d '"')
if [ "$os_id" != ubuntu ]; then
	die "this installer runs only on $releases_text, and this machine is not Ubuntu" \
		"run it on one of those, or follow docs/server.md by hand (other distributions are untested)"
fi
case " $ubuntu_versions " in
*" $os_version "*) ;;
*) die "this installer runs only on $releases_text, and this machine is Ubuntu $os_version" \
	"run it on one of those, or follow docs/server.md by hand" ;;
esac
[ "$(id -u)" = 0 ] || die "this installer must run as root" "run it with sudo: sudo sh install-server.sh ..."

# Where install.sh and the AppArmor profiles come from: beside this
# script in a checkout, or else where the guide downloads them.
here=
case $0 in
*/install-server.sh) here=${0%/*} ;;
install-server.sh) here=. ;;
esac
if [ -n "$here" ] && [ -f "$here/install.sh" ]; then
	from=$here
else
	from=$raw_url
fi

tmp=$(mktemp -d /tmp/aries-install-server.XXXXXX) || die "cannot make a temporary directory" "check that /tmp is writable"
pending=
cleanup() { rm -rf "$tmp"; [ -z "$pending" ] || rm -f "$pending"; }
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

changes=0
daemon_reload=0
restart_ariesd=0
aa_exec=
# The local Postgres: its major version and port, once step 2 has found
# or installed it.
pg_ver='' pg_cluster='' pg_status=''
pg_port=5432

# quote prints its arguments as a shell would need them typed.
quote() {
	_q=
	for _a in "$@"; do
		case $_a in
		'' | *[!A-Za-z0-9_./:=@,+%-]*) _a="'$(printf '%s' "$_a" | sed "s/'/'\\\\''/g")'" ;;
		esac
		_q="$_q${_q:+ }$_a"
	done
	printf '%s' "$_q"
}

step() { printf '\n%s. %s\n' "$1" "$2"; }
ok() { printf '   ok: %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }

# act runs a command that changes the machine, printing it first. No
# command given to act holds a secret.
act() {
	changes=$((changes + 1))
	if [ "$dry" = 1 ]; then
		say "   would run: $(quote "$@")"
		return 0
	fi
	say "   run: $(quote "$@")"
	"$@" || die "$(quote "$@") failed" "read the error above, correct it, and run this again: it skips every step that is done"
}

# meta PATH MODE OWNER GROUP sets what differs of a file's mode and owner.
meta() {
	[ -e "$1" ] || return 0
	_have_meta=$(stat -c '%a %U %G' "$1")
	if [ "$_have_meta" != "$2 $3 $4" ]; then
		note "$1 is $_have_meta, not $2 $3 $4"
		act chown "$3:$4" "$1"
		act chmod "$2" "$1"
	fi
}

# ensure_dir PATH OWNER GROUP MODE makes a directory, or sets what differs.
# GNU install -d follows a symbolic link and would then change the
# target's owner or mode. A path under aries's home is one aries can
# replace with a link, so those operations run as aries; a link already
# there is refused, not followed.
ensure_dir() {
	if [ -L "$1" ]; then
		die "$1 is a symbolic link; the installer will not follow it" \
			"move it aside, and run this again"
	fi
	if [ -d "$1" ]; then
		_have_meta=$(stat -c '%U %G %a' "$1")
		if [ "$_have_meta" = "$2 $3 $4" ]; then
			ok "$1"
			return 0
		fi
		note "$1 is $_have_meta, not $2 $3 $4"
	fi
	case $1 in
	"$home"|"$home"/*)
		# As aries, never as root: aries may replace this path with a
		# link, and install -d as root would follow it.
		if [ "$2" != aries ] || [ "$3" != aries ]; then
			die "$1 is in $home; this installer sets such a directory's owner only as aries" \
				"report it at https://github.com/ariesworx/aries/issues"
		fi
		# aries cannot change a directory another user owns, such as
		# one an operator made with mkdir as root: say so before acting.
		if [ -d "$1" ]; then
			_have_owner=${_have_meta% *}
			if [ "$_have_owner" != "aries aries" ]; then
				die "$1 is owned by ${_have_owner% *} (group ${_have_owner#* }), not aries; the installer changes a directory in $home only as aries" \
					"chown aries:aries $(quote "$1"), and run this again"
			fi
		fi
		act sudo -u aries -H install -d -m "$4" "$1"
		;;
	*)
		act install -d -o "$2" -g "$3" -m "$4" "$1"
		;;
	esac
}

# put PATH MODE OWNER GROUP GENERATOR [SOURCE] writes the file GENERATOR
# prints, or leaves it if it is already that. A file that holds anything
# else is not changed: its difference is shown, and the run stops. Sets
# wrote=1 when it writes. A dry run prints the text, or names SOURCE, a
# file of the repository, where the text is long. It is never given a
# file that holds a secret, since it shows a difference.
put() {
	wrote=0
	"$5" >"$tmp/new" || die "cannot make $1" "report it at https://github.com/ariesworx/aries/issues"
	if [ -e "$1" ] || [ -L "$1" ]; then
		if [ -f "$1" ] && [ ! -L "$1" ] && cmp -s "$tmp/new" "$1"; then
			ok "$1"
			meta "$1" "$2" "$3" "$4"
			return 0
		fi
		say "   $1 is not what this installer writes:"
		diff -u "$1" "$tmp/new" | sed 's/^/     /' || true
		die "$1 exists and differs from docs/server.md's; nothing in it was changed" \
			"make it the guide's (the + lines above), or move it aside, and run this again"
	fi
	wrote=1
	if [ -n "${6:-}" ]; then
		install_new "$1" "$2" "$3" "$4" "$6, $(wc -l <"$tmp/new" | tr -d ' ') lines"
	else
		install_new "$1" "$2" "$3" "$4"
	fi
}

# install_new PATH MODE OWNER GROUP [WHAT] writes $tmp/new to PATH, and
# counts the change. A dry run prints the text, or WHAT in its place.
install_new() {
	changes=$((changes + 1))
	if [ "$dry" = 1 ] && [ -n "${5:-}" ]; then
		say "   would write $1, mode $2, owner $3:$4: $5"
		return 0
	fi
	if [ "$dry" = 1 ]; then
		say "   would write $1, mode $2, owner $3:$4:"
		sed 's/^/     | /' "$tmp/new"
		return 0
	fi
	say "   write $1, mode $2, owner $3:$4"
	# Beside its name and then renamed, so an interrupted run leaves the
	# old file or the new one, never half of one.
	pending=${1%/*}/.${1##*/}.install-server
	install -o "$3" -g "$4" -m "$2" "$tmp/new" "$pending" || die "cannot write $1" "read the error above"
	mv -f "$pending" "$1" || die "cannot write $1" "read the error above"
	pending=
}

# --- The files whose text docs/server.md gives. scripts/installserver_test.go
# --- holds each to the guide's, byte for byte.

# file: /etc/systemd/system/ariesd.service
ariesd_unit() {
	cat <<'EOF'
[Unit]
Description=Aries server
After=network.target postgresql.service time-sync.target
Wants=postgresql.service time-sync.target

[Service]
Type=notify
NotifyAccess=main
TimeoutStartSec=600
WatchdogSec=120
User=aries
Group=aries
ExecStart=/opt/aries/bin/ariesd serve
ExecReload=+/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=5
RestartPreventExitStatus=75
RuntimeDirectory=aries
RuntimeDirectoryMode=0700
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX

[Install]
WantedBy=multi-user.target
EOF
}

# file: /etc/systemd/system/ariesd.service.d/stand-ins.conf
stand_ins_dropin() {
	cat <<'EOF'
[Service]
ReadWritePaths=/var/lib/aries/telemetry
EOF
}

# file: /etc/systemd/system/ariesd.service.d/keys.conf
keys_dropin() {
	cat <<'EOF'
[Service]
ReadWritePaths=/var/lib/aries/.ssh
EOF
}

# file: /etc/systemd/system/ariesd.service.d/https.conf
https_dropin() {
	cat <<'EOF'
[Service]
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
EOF
}

# file: /etc/systemd/system/ariesd.service.d/acme.conf
acme_dropin() {
	cat <<'EOF'
[Service]
ReadWritePaths=/var/lib/aries/acme
EOF
}

# file: /etc/sudoers.d/aries
sudoers() {
	cat <<'EOF'
aries ALL=(root) NOPASSWD: /usr/bin/systemctl restart ariesd.service
EOF
}

# file: /etc/ssh/sshd_config.d/00-aries.conf
sshd_dropin() {
	cat <<'EOF'
MaxStartups 10:30:60
ClientAliveInterval 60
Match User aries
    AuthenticationMethods publickey
    DisableForwarding yes
    PermitTTY no
    AuthorizedKeysFile .ssh/aries_keys .ssh/authorized_keys
    AuthorizedKeysCommand none
    TrustedUserCAKeys none
    AuthorizedPrincipalsFile none
EOF
}

# sshd_hostkeys prints /etc/ssh/sshd_config.d/00-aries-hostkeys.conf
# (docs/server.md, Adding a P-384 host key): a HostKey line for each of
# Ubuntu's default host keys there is, in sshd's order, since any
# HostKey line stops sshd loading them, and one for the P-384 key. A
# default key an admin removed stays removed. sshd_dir is /etc/ssh, and
# a test's directory in scripts/installserver_hostkeys_test.go.
sshd_hostkeys() {
	for _k in rsa ecdsa ed25519; do
		[ ! -f "$sshd_dir/ssh_host_${_k}_key" ] || printf 'HostKey %s\n' "$sshd_dir/ssh_host_${_k}_key"
	done
	printf 'HostKey %s\n' "$sshd_dir/ssh_host_ecdsa384_key"
}

# file: /etc/ssh/sshd_config.d/00-aries-kex.conf
sshd_kex_dropin() {
	cat <<'EOF'
KexAlgorithms ^mlkem768x25519-sha256
EOF
}

# file: /etc/systemd/system/ariesd.service.d/apparmor.conf
apparmor_dropin() {
	cat <<'EOF'
[Service]
AppArmorProfile=ariesd-serve
EOF
}

# The profiles come from beside this script or from the repository, and
# are the guide's because they are deploy/apparmor's.
apparmor_profile() { cat "$tmp/apparmor/ariesd"; }
apparmor_stdio() { cat "$tmp/apparmor/ariesd-stdio"; }
apparmor_default() { cat "$tmp/apparmor/ariesd-default"; }
apparmor_admin() { cat "$tmp/apparmor/admin"; }
apparmor_tunables() { cat "$tmp/apparmor/tunables"; }

# The apt source of step 2: PGDG's suite for this release of Ubuntu,
# trusting only the key that was checked.
pgdg_source() {
	printf 'deb [signed-by=%s] %s %s-pgdg main\n' "$pgdg_key" "$pgdg_url" "$os_codename"
}

# fetch SOURCE-RELATIVE-PATH FILE copies a file of the repository from
# beside this script, or downloads it.
fetch() {
	case $from in
	https://*) curl -fsSL --proto '=https' --retry 2 -o "$2" "$from/$1" ;;
	*) cp "$from/$1" "$2" ;;
	esac
}

# pg_sql runs SQL from stdin on the local Postgres as its superuser, the
# postgres user, by its unix socket: the way docs/server.md administers
# it. Its output is the query's, unaligned, one row a line.
pg_sql() {
	(cd / && sudo -u postgres psql -X -q -A -t -v ON_ERROR_STOP=1 -p "$pg_port" -d postgres)
}

# installed PACKAGE reports whether apt has PACKAGE installed.
installed() {
	[ "$(dpkg-query -W -f '${Status}' "$1" 2>/dev/null)" = "install ok installed" ]
}

# key_fingerprint FILE prints the fingerprint of the first key in FILE,
# read by gpg into a keyring of this run's alone.
key_fingerprint() {
	install -d -m 0700 "$tmp/gnupg"
	GNUPGHOME=$tmp/gnupg gpg --show-keys --with-colons "$1" 2>/dev/null | awk -F: '$1 == "fpr" { print $10; exit }'
}

# the_dsn prints ariesd's DSN: --dsn, with the password file the run
# writes; or the local Postgres's unix socket, where the role of
# ariesd's own user signs in with no password.
the_dsn() {
	if [ -n "$dsn_opt" ]; then
		if [ -z "$db_password_file" ]; then
			printf '%s\n' "$dsn_opt"
			return 0
		fi
		case $dsn_opt in
		*'?'*) printf '%s&passfile=%s\n' "$dsn_opt" "$pgpass" ;;
		*) printf '%s?passfile=%s\n' "$dsn_opt" "$pgpass" ;;
		esac
		return 0
	fi
	if [ "$pg_port" = 5432 ]; then
		printf 'postgres://aries@/aries?host=%s\n' "$pg_socket"
	else
		printf 'postgres://aries@/aries?host=%s&port=%s\n' "$pg_socket" "$pg_port"
	fi
}

#############################################################################

# decide_host_keys sets serve_p384, whether step 9 serves the P-384
# host key (docs/server.md, Adding a P-384 host key), and says which
# path this run takes. It is served on a machine this run installs
# first, or once a run served it, or with --host-key p384; never added
# unasked to a server whose clients may pin Ed25519 alone, which they
# would then refuse. A server set up before may have served SSH and
# been turned off since (--disable-ssh removes sshd's drop-in, the keys
# files and the first project's pin), so anything an earlier run left,
# the config file first, counts as set up before. Ed25519, the key
# pinned beside P-384, is checked before it.
decide_host_keys() {
	serve_p384=0 _before=0
	for _f in "$config" "$sshd_dir/sshd_config.d/00-aries.conf" "$keys_file" "$authorized"; do
		[ ! -e "$_f" ] || _before=1
	done
	if [ -f "$first_project" ] && grep -q '^  host_key' "$first_project"; then
		_before=1
	fi
	[ "$ssh_on" = 1 ] || return 0
	[ ! -e "$sshd_dir/sshd_config.d/00-aries-hostkeys.conf" ] || serve_p384=1
	case $host_key in
	p384) serve_p384=1 ;;
	ed25519) serve_p384=0 ;;
	*) [ "$_before" = 1 ] || serve_p384=1 ;;
	esac
	if [ "$serve_p384" = 1 ]; then
		ok "host keys: P-384 served beside Ed25519, and pinned first in .aries.yaml"
	elif [ "$host_key" = ed25519 ]; then
		note "host keys: Ed25519 alone (--host-key ed25519), which this release's aries takes only because .aries.yaml sets crypto: legacy_signing: allow (--legacy-signing), until a release by 31 March 2027 removes it (docs/server.md, Adding a P-384 host key)"
	else
		note "host keys left as they are: this server was set up before, and its clients may pin Ed25519 alone, which this release's aries refuses unless .aries.yaml sets crypto: legacy_signing: allow; to serve a P-384 key too, pin it first (docs/server.md, Adding a P-384 host key), then run this with --host-key p384"
	fi
}

check_machine() {
	step 1 'Check the machine'
	ok "Ubuntu $os_version ($os_codename)"
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported architecture $(uname -m)" "aries and Postgres's packages are released for amd64 and arm64" ;;
	esac
	ok "$arch"
	[ -d /run/systemd/system ] || die "systemd is not running this machine" \
		"run this on a machine booted with systemd; docs/server.md's units need it"
	ok systemd
	_missing=
	for _c in curl openssl sudo visudo install cmp diff stat useradd usermod getent ssh-keygen systemctl journalctl flock apt-get dpkg-query; do
		have "$_c" || _missing="$_missing $_c"
	done
	[ -x /usr/sbin/sshd ] || _missing="$_missing sshd"
	[ -z "$_missing" ] || die "missing:$_missing" \
		"apt-get install -y openssh-server curl openssl sudo, then run this again"
	ok "the commands it needs"
	grep -Eqi '^[[:space:]]*Include[[:space:]]+/etc/ssh/sshd_config\.d/\*\.conf' /etc/ssh/sshd_config ||
		die "/etc/ssh/sshd_config does not include /etc/ssh/sshd_config.d/*.conf" \
			"add 'Include /etc/ssh/sshd_config.d/*.conf' at its top, as Ubuntu ships it"
	ok "sshd reads /etc/ssh/sshd_config.d"
	[ -f /etc/ssh/ssh_host_ed25519_key.pub ] ||
		die "sshd has no ED25519 host key" "make the host keys: ssh-keygen -A"
	ok "sshd's ED25519 host key"
	decide_host_keys
	ssh-keygen -lf "$admin_key" >/dev/null 2>&1 ||
		die "ssh-keygen cannot read --admin-key $admin_key" "name the admin's public key file, such as id_ed25519.pub"
	ok "the admin's key: $(ssh-keygen -lf "$admin_key" | cut -d' ' -f2)"
	if [ -n "$dsn_opt" ]; then
		ok "the database: the Postgres --dsn names"
	fi
	if [ "$apparmor" = 1 ]; then
		if [ ! -d /sys/kernel/security/apparmor ] || ! have apparmor_parser || ! have aa-exec; then
			die "--apparmor, but AppArmor is not running here, or apparmor_parser or aa-exec is missing" \
				"apt-get install -y apparmor on a kernel with AppArmor, or leave out --apparmor"
		fi
		ok AppArmor
	fi
	if [ "$dry" = 0 ]; then
		exec 9>/run/lock/aries-install-server.lock
		flock -n 9 || die "another run of this installer holds /run/lock/aries-install-server.lock" "wait for it to finish"
	fi
}

# find_cluster sets pg_ver, pg_cluster, pg_port and pg_status (online or
# down) from the one Postgres cluster this machine runs, if it runs one
# (pg_lsclusters, of Debian's and Ubuntu's packaging). It stops on more
# than one, or on one older than ariesd opens.
find_cluster() {
	_clusters=
	if have pg_lsclusters; then
		_clusters=$(pg_lsclusters -h 2>/dev/null) || _clusters=
	fi
	[ -n "$_clusters" ] || return 0
	if [ "$(printf '%s\n' "$_clusters" | grep -c .)" -gt 1 ]; then
		die "this machine runs more than one Postgres cluster (pg_lsclusters), and this installer does not choose" \
			"name the one for ariesd with --dsn 'postgres://aries@/aries?host=$pg_socket&port=PORT', after making its role and database (docs/server.md, step 2)"
	fi
	# shellcheck disable=SC2086 # the fields of pg_lsclusters's one line
	set -- $_clusters
	if [ "${1%%.*}" -lt "$pg_min" ]; then
		die "this machine runs Postgres $1 (cluster $2), older than $pg_min, the oldest ariesd opens" \
			"upgrade the cluster (pg_upgradecluster), or give another Postgres with --dsn"
	fi
	pg_ver=$1 pg_cluster=$2 pg_port=$3 pg_status=$4
}

# start_cluster starts the cluster find_cluster found, if it is down.
start_cluster() {
	if [ "$pg_status" = online ]; then
		ok "cluster $pg_ver/$pg_cluster runs, on port $pg_port"
	else
		act systemctl start "postgresql@$pg_ver-$pg_cluster"
	fi
}

install_postgres() {
	step 2 'Install Postgres'
	_pkg=postgresql-$pg_major
	if [ -n "$dsn_opt" ]; then
		note "the database is the Postgres --dsn names; this installs only Postgres's client programs, for the checks and the backups"
		_pkg=postgresql-client-$pg_major
	else
		find_cluster
		if [ -n "$pg_ver" ]; then
			ok "Postgres $pg_ver, cluster $pg_cluster, used as it is"
			start_cluster
			return 0
		fi
	fi
	if installed "$_pkg"; then
		ok "$_pkg"
	else
		apt_source
		act env DEBIAN_FRONTEND=noninteractive apt-get install -y "$_pkg"
	fi
	[ -z "$dsn_opt" ] || return 0
	# The package makes a cluster and starts it, unless postgresql-common
	# is told not to (create_main_cluster = false).
	if [ "$dry" = 1 ] && ! installed "$_pkg"; then
		note "the package makes the cluster $pg_major/main, on port $pg_port, and starts it"
		pg_ver=$pg_major
		return 0
	fi
	find_cluster
	if [ -z "$pg_ver" ]; then
		act pg_createcluster --start "$pg_major" main
		pg_ver=$pg_major pg_cluster=main
		return 0
	fi
	start_cluster
}

# apt_source has apt trust PGDG's repository, by the key whose
# fingerprint is pinned above, and reads its index.
apt_source() {
	if [ -f "$pgdg_key" ]; then
		_got=$(key_fingerprint "$pgdg_key")
		[ "$_got" = "$pgdg_key_fingerprint" ] ||
			die "$pgdg_key has the key ${_got:-of no fingerprint}, not $pgdg_key_fingerprint; nothing was changed" \
				"move it aside if you did not put it there, and run this again"
		ok "$pgdg_key, fingerprint $pgdg_key_fingerprint"
	else
		have gpg || die "gpg, which checks the key of PGDG's repository, is missing" "apt-get install -y gnupg, then run this again"
		if [ "$dry" = 1 ]; then
			changes=$((changes + 1))
			say "   would download $pgdg_key_url, check its fingerprint is $pgdg_key_fingerprint, and install it as $pgdg_key"
		else
			say "   download $pgdg_key_url"
			curl -fsSL --proto '=https' --retry 2 -o "$tmp/pgdg.asc" "$pgdg_key_url" || die "cannot download $pgdg_key_url" "check the network"
			_got=$(key_fingerprint "$tmp/pgdg.asc")
			[ "$_got" = "$pgdg_key_fingerprint" ] ||
				die "the key at $pgdg_key_url has fingerprint ${_got:-none}, not $pgdg_key_fingerprint; nothing was installed" \
					"do not trust this download; report it at https://github.com/ariesworx/aries/issues"
			say "   fingerprint $_got, as pinned"
			act install -D -m 0644 "$tmp/pgdg.asc" "$pgdg_key"
		fi
	fi
	put "$pgdg_list" 644 root root pgdg_source
	act apt-get update
}

create_database() {
	step 3 'Create the role and the database'
	if [ -n "$dsn_opt" ]; then
		note "on the Postgres --dsn names, its administrator runs, once, in psql (docs/server.md, Managed services):"
		say "     $sql_role"
		say "     \\password aries"
		say "     GRANT aries TO CURRENT_USER;"
		say "     $sql_database"
		say "     $sql_revoke"
		say "     REVOKE aries FROM CURRENT_USER;"
		note "step 9 checks them, when ariesd first opens its database"
		return 0
	fi
	if [ "$dry" = 1 ] && { ! getent passwd postgres >/dev/null || ! echo 'SELECT 1;' | pg_sql >/dev/null 2>&1; }; then
		changes=$((changes + 1))
		say "   would run, as postgres, once Postgres runs: sudo -u postgres psql, with on stdin:"
		say "     $sql_role"
		say "     $sql_database"
		say "     $sql_revoke"
		return 0
	fi
	_role=$(echo "SELECT rolsuper::int::text || rolcreaterole::int::text || rolcreatedb::int::text || rolreplication::int::text || rolbypassrls::int::text || rolcanlogin::int::text FROM pg_roles WHERE rolname = 'aries';" | pg_sql) ||
		die "cannot query Postgres as its superuser" "read journalctl -u postgresql@$pg_ver-$pg_cluster"
	_db=$(echo "SELECT pg_get_userbyid(datdba) || ' ' || datlocprovider::text || ' ' || datcollate || ' ' || datctype || ' ' || pg_encoding_to_char(encoding) FROM pg_database WHERE datname = 'aries';" | pg_sql) ||
		die "cannot query Postgres" "read journalctl -u postgresql@$pg_ver-$pg_cluster"
	: >"$tmp/sql"
	case $_role in
	'') printf '%s\n' "$sql_role" >>"$tmp/sql" ;;
	000001) ok "role aries: it may log in, and nothing more" ;;
	*) die "the role aries exists with rights ariesd refuses (superuser, CREATEROLE, CREATEDB, REPLICATION or BYPASSRLS), or may not log in; nothing was changed" \
		"as postgres: ALTER ROLE aries NOSUPERUSER NOCREATEROLE NOCREATEDB NOREPLICATION NOBYPASSRLS LOGIN; then run this again" ;;
	esac
	case $_db in
	'') printf '%s\n%s\n' "$sql_database" "$sql_revoke" >>"$tmp/sql" ;;
	'aries c C C UTF8')
		ok "database aries: owned by aries, collation C"
		_public=$(echo "SELECT EXISTS (SELECT 1 FROM pg_database d, aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a WHERE d.datname = 'aries' AND a.grantee = 0);" | pg_sql) ||
			die "cannot query Postgres" "read journalctl -u postgresql@$pg_ver-$pg_cluster"
		if [ "$_public" = f ]; then
			ok "no right on it for every role (PUBLIC)"
		else
			printf '%s\n' "$sql_revoke" >>"$tmp/sql"
		fi
		;;
	*) die "the database aries exists, as '$_db' (owner, locale provider, collation, ctype, encoding), not owned by aries with collation C; nothing was changed" \
		"if nothing uses it, drop it as postgres (DROP DATABASE aries;) and run this again; otherwise follow docs/server.md by hand" ;;
	esac
	[ -s "$tmp/sql" ] || return 0
	sed 's/^/     /' "$tmp/sql"
	changes=$((changes + 1))
	if [ "$dry" = 1 ]; then
		say "   would run the statements above, as postgres: sudo -u postgres psql, on stdin"
		return 0
	fi
	say "   run the statements above, as postgres: sudo -u postgres psql, on stdin"
	pg_sql <"$tmp/sql" >/dev/null || die "Postgres refused the statements" "read the error above, and run this again"
}

install_ariesd() {
	step 4 'Install ariesd'
	if getent passwd aries >/dev/null; then
		_shome=$(getent passwd aries | cut -d: -f6)
		_shell=$(getent passwd aries | cut -d: -f7)
		[ "$_shome" = "$home" ] || die "the user aries exists with home $_shome, not $home" \
			"this machine has another aries account; follow docs/server.md by hand"
		[ "$_shell" = /bin/sh ] || die "the user aries has the shell $_shell; sshd runs each key's forced command through it" \
			"usermod -s /bin/sh aries, then run this again"
		ok "user aries"
	else
		act useradd --system --create-home --home-dir "$home" --shell /bin/sh aries
	fi
	_pw=$(getent shadow aries | cut -d: -f2) || _pw=
	if [ "$_pw" = '*' ]; then
		ok "aries's password is *, which nothing matches"
	else
		act usermod -p '*' aries
	fi
	# /opt/aries must not belong to aries: GNU install -d -o aries on
	# /opt/aries/bin would also create the parent as aries, and aries
	# could then replace bin with a link that a later root install -d
	# would follow.
	ensure_dir /opt/aries root root 755
	ensure_dir /opt/aries/bin aries aries 755
	if [ -x /opt/aries/bin/ariesd ]; then
		# As aries, never as root: aries may replace this file (ariesd upgrade
		# does), so root must not run it.
		ok "$( (cd "$home" && sudo -u aries -H /opt/aries/bin/ariesd version 2>&1) | head -n 1) in /opt/aries/bin (ariesd upgrade replaces it)"
	else
		run_installer aries "$home" --server --dir /opt/aries/bin
	fi
	if [ "$(readlink /usr/local/bin/ariesd 2>/dev/null)" = /opt/aries/bin/ariesd ]; then
		ok "/usr/local/bin/ariesd links to /opt/aries/bin/ariesd"
	elif [ -e /usr/local/bin/ariesd ] || [ -L /usr/local/bin/ariesd ]; then
		die "/usr/local/bin/ariesd exists and is not a link to /opt/aries/bin/ariesd; nothing was changed" \
			"move it aside, and run this again"
	else
		act ln -sfn /opt/aries/bin/ariesd /usr/local/bin/ariesd
	fi
	# aries beside it, for the operator to try the server from the server.
	if [ -x /usr/local/bin/aries ]; then
		ok "$(/usr/local/bin/aries version 2>&1 | head -n 1) in /usr/local/bin"
	else
		run_installer root / --dir /usr/local/bin
	fi
}

# run_installer USER DIR ARGS... runs install.sh as USER in DIR, which
# checks the release's signature against the key it holds, which no
# variable replaces, and the checksum. It is given only the variables it
# documents.
run_installer() {
	_user=$1 _in=$2
	shift 2
	set -- "$@" --require-signature
	[ -z "$version" ] || set -- "$@" --version "$version"
	_args=$(quote "$@")
	set -- sh -s -- "$@"
	_show=
	if [ -n "$releases" ]; then
		set -- "ARIES_RELEASES=$releases" "$@"
		_show="$_show $(quote "ARIES_RELEASES=$releases")"
	fi
	_show="as $_user, in $_in: ${_show:+env$_show }sh install.sh $_args"
	changes=$((changes + 1))
	if [ "$dry" = 1 ]; then
		say "   would run, $_show"
		return 0
	fi
	if [ ! -f "$tmp/install.sh" ]; then
		fetch install.sh "$tmp/install.sh" || die "cannot read install.sh from $from" "check the network, or run this from a checkout of aries"
	fi
	say "   run, $_show"
	# install.sh is read from stdin, so the user need not be able to
	# read this run's temporary directory.
	# shellcheck disable=SC2024 # root opens it, on purpose
	(cd "$_in" && sudo -u "$_user" -H env "$@" <"$tmp/install.sh") ||
		die "install.sh did not install what it was asked to" "read its error above"
}

# setting KEY prints a top-level key's value from the config file.
setting() { sed -n "s/^$1: *//p" "$config"; }

# the_https prints the https: setting of the profile.
the_https() {
	printf 'https:\n  listen: "%s"\n  public_urls: [%s]\n  tls:\n    mode: %s\n' "$listen" "$(the_url)" "$tls"
	case $tls in
	acme)
		printf '    acme:\n      domains: [%s]\n      cache: %s\n' "$(the_domain)" "$acme_cache"
		[ -z "$acme_email" ] || printf '      email: %s\n' "$acme_email"
		[ -z "$acme_directory" ] || printf '      directory: %s\n' "$acme_directory"
		;;
	files) printf '    files:\n      cert: %s\n      key: %s\n' "$tls_cert" "$tls_key" ;;
	proxy) printf '    proxy:\n      trusted: [%s]\n' "$(printf '%s' "$trusted" | sed 's/,/, /g')" ;;
	esac
}

# the_config prints the config file, with PROJECT.
the_config() {
	printf 'dsn: %s\nproject: %s\n' "$(the_dsn)" "$1"
	[ -z "$prefix" ] || printf 'prefix: %s\n' "$prefix"
	printf 'systemd_unit: ariesd.service\nadmins: [%s]\ncontrol_schema: %s\ntransports: %s\n' \
		"$admin" "$control_schema" "$(the_transports)"
	[ -z "$releases" ] || printf 'releases: %s\n' "$releases"
	[ "$https_on" = 0 ] || the_https
	[ "${legacy:-0}" = 0 ] || printf 'crypto:\n  legacy_signing: allow\n'
}

# the_pgpass prints the password file of --db-password-file, as Postgres
# reads one: for any host, port, database and role, with \ and :
# escaped.
the_pgpass() {
	printf '*:*:*:*:'
	sed -n '1{s/\\/\\\\/g;s/:/\\:/g;p;}' "$db_password_file"
}

# write_pgpass writes the password file ariesd's DSN names, 0600 and the
# aries user's, or leaves it if it is already that. It is never shown,
# nor any difference from what is there.
write_pgpass() {
	ensure_dir "$db_files" root aries 750
	(umask 077 && the_pgpass >"$tmp/pgpass") || die "cannot read --db-password-file $db_password_file" "read the error above"
	if [ -e "$pgpass" ]; then
		cmp -s "$tmp/pgpass" "$pgpass" || die "$pgpass exists and holds another password; nothing in it was changed, and nothing of it is shown" \
			"if the role's password changed, move the file aside and run this again"
		ok "$pgpass, with the password of --db-password-file"
		meta "$pgpass" 600 aries aries
		return 0
	fi
	changes=$((changes + 1))
	if [ "$dry" = 1 ]; then
		say "   would write $pgpass, mode 600, owner aries:aries, with the password of --db-password-file"
		return 0
	fi
	say "   write $pgpass, mode 600, owner aries:aries, with the password of --db-password-file"
	pending=$db_files/.pgpass.install-server
	install -o aries -g aries -m 0600 "$tmp/pgpass" "$pending" || die "cannot write $pgpass" "read the error above"
	mv -f "$pending" "$pgpass" || die "cannot write $pgpass" "read the error above"
	pending=
}

write_config() {
	step 5 'Write the config file'
	if [ "$https_on" = 1 ] && [ "$tls" = acme ] && printf '%s\n' "$(the_domain)" | grep -Eq '^[0-9.]*$'; then
		die "ACME issues certificates for DNS names, and the server's URL names the address $(the_domain)" \
			"give --host, or --url, with the server's DNS name; or the certificate's files with --tls files --cert FILE --key FILE"
	fi
	ensure_dir /etc/aries root aries 750
	[ -z "$db_password_file" ] || write_pgpass
	_dsn=$(the_dsn)
	if [ -e "$config" ]; then
		meta "$config" 600 aries aries
		[ "$(setting dsn)" = "$_dsn" ] || die "$config has a dsn this installer did not write for this database; nothing was changed" \
			"this server was set up another way, or with another --dsn: follow docs/server.md by hand, or give the --dsn it was set up with"
		[ "$(setting control_schema)" = "$control_schema" ] || die "$config names no control schema $control_schema; nothing was changed" \
			"this is a server of one project: follow docs/server.md, Serving many projects, Opt in, by hand"
		case " $(setting admins | tr -d '[]",') " in
		*" $admin "*) ;;
		*) die "$config does not name $admin under admins:; nothing was changed" \
			"run again with --admin set to an admin it names ($(setting admins)), or add $admin there and restart ariesd" ;;
		esac
		# The project is adopted with the config's prefix, and an adopted
		# project keeps it.
		_have=$(setting prefix)
		if [ -n "$prefix" ] && [ "$prefix" != "${_have:-ar}" ]; then
			die "$config gives the first project the prefix ${_have:-ar}, not $prefix; nothing was changed" \
				"an adopted project keeps its prefix: run again without --prefix, or with --prefix ${_have:-ar}"
		fi
		ok "$config, project $(setting project)"
		# The config is the operator's from here: turning a transport on
		# or off is theirs to set (docs/server.md, SSH on and off).
		_have=$(setting transports)
		# Turning SSH off removes the drop-in that lets ariesd write the
		# keys file, so ariesd must have stopped serving SSH first: it
		# would otherwise fail to write the file, and so to start.
		if [ "$disable_ssh" = 1 ]; then
			case ${_have:-[https]} in *ssh*)
				die "$config still serves SSH (transports: $_have), and --disable-ssh removes what ariesd needs for it; nothing was changed" \
					"set transports: $(the_transports) in $config, run systemctl restart ariesd, then run this again (docs/server.md, SSH on and off)" ;;
			esac
		fi
		if [ "${legacy:-0}" = 1 ] && ! grep -Eq '^[[:space:]]+legacy_signing:[[:space:]]*["'"'"']?allow["'"'"']?[[:space:]]*(#.*)?$' "$config"; then
			note "$config does not set crypto: legacy_signing: allow, which --legacy-signing asks for; this run leaves the config file as it is: add it there, then: systemctl restart ariesd"
		fi
		if [ "${_have:-[https]}" != "$(the_transports)" ]; then
			note "$config has transports: ${_have:-[https], its default}, and these options serve $(the_transports); this run sets up what they need, and leaves the config file as it is"
			note "to serve them, set transports: $(the_transports) in $config, then: systemctl restart ariesd"
		fi
	else
		_project=$(cat /proc/sys/kernel/random/uuid)
		changes=$((changes + 1))
		if [ "$dry" = 1 ]; then
			say "   would write $config, mode 600, owner aries:aries, with a generated project:"
			the_config '<generated>' | sed 's/^/     | /'
		else
			say "   write $config, mode 600, owner aries:aries"
			pending=/etc/aries/.ariesd.yaml.install-server
			if ! (umask 077 && the_config "$_project" >"$pending") ||
				! chown aries:aries "$pending" || ! mv -f "$pending" "$config"; then
				die "cannot write $config" "read the error above"
			fi
			pending=
			note "project $_project"
		fi
		[ "${legacy:-0}" = 0 ] || note "warning: crypto: legacy_signing: allow takes Ed25519 and P-256 signatures until a release by 31 March 2027 removes it, and --legacy-signing with it (docs/server.md, Moving off Ed25519 and P-256)"
	fi
	check_connection
}

# check_connection signs in to the database as ariesd will, as its user
# and with its DSN, and checks what Postgres it is and how many
# connections it allows.
check_connection() {
	if [ "$dry" = 1 ] || ! getent passwd aries >/dev/null || ! have psql; then
		note "the next run checks that ariesd's user signs in to the database"
		return 0
	fi
	_got=$( (cd "$home" && sudo -u aries -H psql -X -q -A -t -F ' ' -v ON_ERROR_STOP=1 -d "$(the_dsn)" \
		-c "SELECT current_setting('server_version_num')::int / 10000, current_setting('max_connections'), current_setting('superuser_reserved_connections'), current_user, current_database()") 2>&1) ||
		die "ariesd's user cannot sign in to the database: $_got" \
			"for Postgres on this machine, rerun this so step 3 makes the role; for --dsn, have the role and database made (docs/server.md, Managed services) and check the URL and the password file"
	# shellcheck disable=SC2086 # the five fields of the query's one row
	set -- $_got
	[ "$1" -ge "$pg_min" ] || die "the database is Postgres $1, older than $pg_min, the oldest ariesd opens" \
		"upgrade it to Postgres $pg_min or later (Aries is tested with $pg_major)"
	ok "ariesd's user signs in to Postgres $1, as role $4, to database $5"
	if [ $(($2 - $3)) -lt $((ariesd_conns + spare_conns)) ]; then
		note "warning: Postgres allows $2 connections, $3 of them kept for superusers: ariesd may hold $ariesd_conns, and an operator's command or a dump needs more (docs/server.md, Sizing Postgres)"
	else
		ok "max_connections $2, room for ariesd's $ariesd_conns and more"
	fi
}

setup_tls() {
	step 6 'Set up TLS'
	if [ "$https_on" = 0 ]; then
		note "skipped: --profile ssh-only serves no HTTPS"
		return 0
	fi
	case $tls in
	files)
		ensure_dir "$tls_dir" root aries 750
		put "$tls_cert" 644 root root cert_text "the certificate of --cert $cert_opt"
		write_tls_key
		;;
	acme)
		ensure_dir "$acme_cache" aries aries 700
		_ca=$acme_directory
		[ -n "$_ca" ] || _ca="Let's Encrypt"
		note "ariesd gets the certificate for $(the_domain) from $_ca at its first TLS handshake, by the challenge TLS-ALPN-01 to port 443"
		[ "${listen##*:}" = 443 ] || note "warning: the listener is on port ${listen##*:}, and the ACME server reaches port 443, which must lead to it"
		;;
	proxy)
		note "TLS is the proxy's: ariesd serves plain HTTP on $listen to $trusted alone; the proxy passes WebSocket upgrades on /v1/connect and keeps an idle connection at least 60 seconds (docs/server.md, Behind a proxy)"
		;;
	esac
}

# cert_text prints the certificate of --cert, which is public.
cert_text() { cat "$cert_opt"; }

# write_tls_key copies the key of --key to the 0600 file ariesd reads,
# or leaves it if it is already that key. Neither it nor a difference
# from what is there is ever shown.
write_tls_key() {
	if [ -e "$tls_key" ]; then
		cmp -s "$key_opt" "$tls_key" || die "$tls_key exists and holds another key; nothing in it was changed, and nothing of it is shown" \
			"to renew the certificate, replace both files by hand: ariesd reads them again when they change (docs/server.md, Certificates)"
		ok "$tls_key, the key of --key"
		meta "$tls_key" 600 aries aries
		return 0
	fi
	changes=$((changes + 1))
	if [ "$dry" = 1 ]; then
		say "   would write $tls_key, mode 600, owner aries:aries, with the key of --key"
		return 0
	fi
	say "   write $tls_key, mode 600, owner aries:aries, with the key of --key"
	pending=$tls_dir/.key.pem.install-server
	install -o aries -g aries -m 0600 "$key_opt" "$pending" || die "cannot write $tls_key" "read the error above"
	mv -f "$pending" "$tls_key" || die "cannot write $tls_key" "read the error above"
	pending=
}

run_ariesd_unit() {
	step 7 'Run ariesd under systemd'
	put /etc/systemd/system/ariesd.service 644 root root ariesd_unit
	[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	ensure_dir /etc/systemd/system/ariesd.service.d root root 755
	# The key ariesd names principals in its journal by, and in traces,
	# is in a directory ariesd may write to and does not make: made
	# before the drop-in names it, since systemd starts no unit whose
	# ReadWritePaths is not there. The drop-in's name is for this alone:
	# an operator's own for telemetry's variables, which may hold a
	# token, is never one this compares and shows.
	ensure_dir "$home/telemetry" aries aries 700
	put /etc/systemd/system/ariesd.service.d/stand-ins.conf 644 root root stand_ins_dropin
	[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	# The keys file is SSH's; the capability to bind a port below 1024,
	# and ACME's cache, are HTTPS's.
	if [ "$ssh_on" = 1 ]; then
		put /etc/systemd/system/ariesd.service.d/keys.conf 644 root root keys_dropin
		[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	fi
	if [ "$https_on" = 1 ] && [ "${listen##*:}" -lt 1024 ]; then
		put /etc/systemd/system/ariesd.service.d/https.conf 644 root root https_dropin
		[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	fi
	if [ "$https_on" = 1 ] && [ "$tls" = acme ]; then
		put /etc/systemd/system/ariesd.service.d/acme.conf 644 root root acme_dropin
		[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	fi
	# The sudo rule, checked by visudo before it is in place. sudo-rs's
	# visudo, Ubuntu 26.04's, says "parsed OK" despite -q; its errors go
	# to stderr.
	if [ ! -e /etc/sudoers.d/aries ]; then
		sudoers >"$tmp/sudoers"
		visudo -c -q -f "$tmp/sudoers" >/dev/null || die "visudo refuses the sudo rule" "report it at https://github.com/ariesworx/aries/issues"
	fi
	put /etc/sudoers.d/aries 440 root root sudoers
	reload_units
	open_port
}

# open_port lets the HTTPS listener's port through ufw when ufw is
# active, and says so. Behind a proxy the listener is the proxy's to
# reach, and nothing is opened.
open_port() {
	[ "$https_on" = 1 ] && [ "$tls" != proxy ] || return 0
	_p=${listen##*:}
	if ! have ufw || ! ufw status 2>/dev/null | head -n 1 | grep -q 'Status: active'; then
		note "ufw is not active: nothing opened; the HTTPS port, $_p/tcp, must reach this machine"
		return 0
	fi
	if ufw status 2>/dev/null | grep -Eq "^$_p/tcp[[:space:]]+ALLOW"; then
		ok "ufw allows $_p/tcp"
	else
		act ufw allow "$_p/tcp"
	fi
}

# reload_units has systemd read the unit files again when this run wrote
# one, or when systemd says it has not read one since it changed: a run
# interrupted between the two leaves that.
reload_units() {
	if [ "$(systemctl show -p NeedDaemonReload --value ariesd.service 2>/dev/null)" = yes ]; then
		daemon_reload=1
	fi
	if [ "$daemon_reload" = 1 ]; then
		act systemctl daemon-reload
		daemon_reload=0
	fi
}

# admin_line is the first admin's key as a line of authorized_keys that
# forces the bridge for the admin.
admin_line() {
	printf 'restrict,command="/usr/local/bin/ariesd stdio --principal %s" %s %s%s\n' "$admin" "$admin_key_type" "$admin_key_blob" "${admin_key_comment:+ $admin_key_comment}"
}

first_admin() {
	step 8 'Let the first admin in'
	if [ "$ssh_on" = 0 ]; then
		# No sshd reads this file: control init (step 11) takes the key
		# into the control store, and it signs in over HTTPS.
		put "$admin_keys" 640 root aries admin_line
		return 0
	fi
	ensure_dir "$home/.ssh" aries aries 700
	_line=$(admin_line)
	_found=
	if [ -f "$authorized" ]; then
		_found=$(awk -v t="$admin_key_type" -v b="$admin_key_blob" '{ for (i = 1; i < NF; i++) if ($i == t && $(i + 1) == b) { print; exit } }' "$authorized")
	fi
	if [ -n "$_found" ]; then
		case $_found in
		*"--principal $admin\""*) ok "$admin's key is in $authorized" ;;
		*) die "$authorized already has the admin's key for another principal; nothing was changed" \
			"name that principal with --admin, or remove its line" ;;
		esac
	else
		changes=$((changes + 1))
		if [ "$dry" = 1 ]; then
			say "   would add to $authorized:"
		else
			say "   add to $authorized:"
		fi
		say "     $_line"
		if [ "$dry" = 0 ]; then
			if [ ! -e "$authorized" ]; then
				install -o aries -g aries -m 0600 /dev/null "$authorized" || die "cannot create $authorized" "read the error above"
			elif [ -s "$authorized" ] && [ -n "$(tail -c 1 "$authorized")" ]; then
				# Its last line has no newline, and would run into this one.
				printf '\n' >>"$authorized" || die "cannot write $authorized" "read the error above"
			fi
			printf '%s\n' "$_line" >>"$authorized" || die "cannot write $authorized" "read the error above"
		fi
	fi
	meta "$authorized" 600 aries aries
}

# kex_hybrid has sshd offer mlkem768x25519-sha256, the post-quantum
# hybrid aries negotiates (docs/design/pqc.md §5.2, PQ-4). In SSH the
# client's order decides, and OpenSSH 9.9 and later offers the hybrid by
# default, so where sshd -T lists it nothing is written. Where it does
# not, but this sshd takes it (sshd -t), 00-aries-kex.conf prepends it
# to sshd's own list, keeping the rest; otherwise, as on 24.04's 9.6, the
# exchange is classical, which aries warns of until 31 March 2027.
kex_hybrid() {
	_kex_new=0
	_kex=/etc/ssh/sshd_config.d/00-aries-kex.conf
	if [ -e "$_kex" ] || [ -L "$_kex" ]; then
		put "$_kex" 644 root root sshd_kex_dropin
		return 0
	fi
	if [ ! -x /usr/sbin/sshd ]; then
		note "warning: no /usr/sbin/sshd to ask whether it offers mlkem768x25519-sha256"
		return 0
	fi
	if /usr/sbin/sshd -T 2>/dev/null | grep -i '^kexalgorithms ' | grep -q 'mlkem768x25519-sha256'; then
		ok "sshd offers mlkem768x25519-sha256 (sshd -T)"
	elif /usr/sbin/sshd -t -o 'KexAlgorithms=^mlkem768x25519-sha256' 2>/dev/null; then
		put "$_kex" 644 root root sshd_kex_dropin
		_kex_new=$wrote
	else
		note "warning: this sshd has no mlkem768x25519-sha256 (it is in OpenSSH 9.9 and later), so SSH's key exchange is classical: aries warns of it until 31 March 2027 and refuses it after; update OpenSSH, or use HTTPS, the default transport"
	fi
}

serve_ssh() {
	step 9 'Have sshd read the keys file'
	if [ "$ssh_on" = 0 ]; then
		note "skipped: SSH is off; --enable-ssh turns it on (docs/server.md, SSH on and off)"
		if [ "$disable_ssh" = 1 ]; then
			note "step 12 removes what an earlier run set up for it"
		elif [ -e /etc/ssh/sshd_config.d/00-aries.conf ]; then
			note "warning: /etc/ssh/sshd_config.d/00-aries.conf, from an earlier run, is left as it is: --disable-ssh removes it, and $authorized, to keep sshd from letting keys in for aries"
		fi
		return 0
	fi
	# The P-384 host key's drop-in comes before 00-aries.conf, so that a
	# run stopped between them serves it when run again: the drop-in's
	# presence is what says a run served it. A first run stopped before
	# this step leaves the config file, and a rerun then counts the
	# server as set up before, and serves Ed25519 alone, which is safe.
	_hostkeys_new=0
	if [ "$serve_p384" = 1 ]; then
		if [ -f /etc/ssh/ssh_host_ecdsa384_key ]; then
			ok /etc/ssh/ssh_host_ecdsa384_key
		else
			act ssh-keygen -q -t ecdsa -b 384 -N '' -C '' -f /etc/ssh/ssh_host_ecdsa384_key
		fi
		put /etc/ssh/sshd_config.d/00-aries-hostkeys.conf 644 root root sshd_hostkeys
		_hostkeys_new=$wrote
	elif [ "$host_key" = ed25519 ]; then
		drop /etc/ssh/sshd_config.d/00-aries-hostkeys.conf sshd_hostkeys
		_hostkeys_new=$dropped
	fi
	put /etc/ssh/sshd_config.d/00-aries.conf 644 root root sshd_dropin
	_sshd_new=$wrote
	_reload=$_sshd_new
	[ "$_hostkeys_new" = 0 ] || _reload=1
	if [ -d /run/sshd ]; then
		ok /run/sshd
	else
		act install -d -m 0755 /run/sshd
	fi
	kex_hybrid
	# sshd is reloaded when this run changed any of its drop-ins: this
	# step's, the host key's, or the key exchange's (kex_hybrid).
	[ "$_kex_new" = 0 ] || _reload=1
	if [ "$dry" = 1 ]; then
		[ "$_reload" = 0 ] || say "   would run: sshd -t, and only if it passes: systemctl try-reload-or-restart ssh"
		return 0
	fi
	if ! /usr/sbin/sshd -t; then
		_hostkeys_wrote=0
		[ "$serve_p384" = 0 ] || _hostkeys_wrote=$_hostkeys_new
		if [ "$_sshd_new" = 1 ] || [ "$_hostkeys_wrote" = 1 ] || [ "$_kex_new" = 1 ]; then
			# Every drop-in this run wrote is removed again; one it dropped
			# (--host-key ed25519) is not put back.
			[ "$_sshd_new" = 0 ] || rm -f /etc/ssh/sshd_config.d/00-aries.conf
			[ "$_hostkeys_wrote" = 0 ] || rm -f /etc/ssh/sshd_config.d/00-aries-hostkeys.conf
			[ "$_kex_new" = 0 ] || rm -f /etc/ssh/sshd_config.d/00-aries-kex.conf
			die "sshd -t refuses the configuration with the files this run wrote; they were removed again and sshd was not reloaded" \
				"correct what sshd says above, and run this again"
		fi
		die "sshd -t refuses the configuration; sshd was not reloaded" "correct what sshd says above, and run this again"
	fi
	ok "sshd -t"
	if [ "$_reload" = 1 ]; then
		act systemctl try-reload-or-restart ssh
	fi
}

# unload_profile NAME removes the profile NAME from the kernel, if it is
# loaded, and its file. Two profiles are never loaded together, the
# bridge's and the default: AppArmor attaches one profile to a path.
unload_profile() {
	if [ -e "/etc/apparmor.d/$1" ]; then
		if grep -q "^$1 " /sys/kernel/security/apparmor/profiles 2>/dev/null; then
			act apparmor_parser -R "/etc/apparmor.d/$1"
		fi
		act rm -f "/etc/apparmor.d/$1"
	fi
}

confine() {
	step 10 'Confine ariesd with AppArmor'
	if [ -e /etc/systemd/system/ariesd.service.d/apparmor.conf ]; then
		aa_exec="aa-exec -p ariesd-admin --"
	fi
	# The path carries the bridge's profile with SSH on, whose sshd cannot
	# ask for another, and the operator's rules, ariesd-default, with SSH
	# off, so that no command runs unconfined.
	_stdio=/etc/apparmor.d/ariesd-stdio
	_default=/etc/apparmor.d/ariesd-default
	if [ "$apparmor" = 0 ]; then
		if [ -n "$aa_exec" ]; then
			ok "installed by an earlier run; left as they are"
			if [ "$ssh_on" = 1 ]; then
				[ -e "$_stdio" ] || note "the bridge's profile, $_stdio, is not installed: --apparmor installs it"
			else
				[ -e "$_default" ] || note "the default profile, $_default, is not installed: --apparmor installs it"
			fi
		else
			note "skipped: --apparmor installs them"
		fi
		[ "$ssh_on" = 1 ] || [ "$disable_ssh" = 1 ] || [ ! -e "$_stdio" ] ||
			note "warning: $_stdio, from an earlier run with SSH on, is left as it is: --disable-ssh removes it"
		[ "$ssh_on" = 0 ] || [ ! -e "$_default" ] ||
			note "warning: $_default, from an earlier run with SSH off, is left as it is, and holds the path the bridge's profile needs: --apparmor swaps them"
		return 0
	fi
	mkdir "$tmp/apparmor"
	fetch deploy/apparmor/ariesd "$tmp/apparmor/ariesd" || die "cannot read deploy/apparmor/ariesd from $from" "check the network"
	fetch deploy/apparmor/abstractions/ariesd-admin "$tmp/apparmor/admin" || die "cannot read deploy/apparmor/abstractions/ariesd-admin from $from" "check the network"
	fetch deploy/apparmor/tunables/ariesd "$tmp/apparmor/tunables" || die "cannot read deploy/apparmor/tunables/ariesd from $from" "check the network"
	put /etc/apparmor.d/tunables/ariesd 644 root root apparmor_tunables "deploy/apparmor/tunables/ariesd from $from"
	_aa_new=$wrote
	ensure_dir /etc/apparmor.d/abstractions root root 755
	put /etc/apparmor.d/abstractions/ariesd-admin 644 root root apparmor_admin "deploy/apparmor/abstractions/ariesd-admin from $from"
	[ "$wrote" = 0 ] || _aa_new=1
	put /etc/apparmor.d/ariesd 644 root root apparmor_profile "deploy/apparmor/ariesd from $from"
	[ "$wrote" = 0 ] || _aa_new=1
	if [ "$_aa_new" = 0 ] && grep -q '^ariesd-serve ' /sys/kernel/security/apparmor/profiles 2>/dev/null; then
		ok "the profiles are loaded"
	else
		act apparmor_parser -r /etc/apparmor.d/ariesd
	fi
	if [ "$ssh_on" = 1 ]; then
		unload_profile ariesd-default
		fetch deploy/apparmor/ariesd-stdio "$tmp/apparmor/ariesd-stdio" || die "cannot read deploy/apparmor/ariesd-stdio from $from" "check the network"
		put "$_stdio" 644 root root apparmor_stdio "deploy/apparmor/ariesd-stdio from $from"
		if [ "$wrote" = 0 ] && [ "$_aa_new" = 0 ] && grep -q '^ariesd-stdio ' /sys/kernel/security/apparmor/profiles 2>/dev/null; then
			ok "the bridge's profile is loaded"
		else
			act apparmor_parser -r "$_stdio"
		fi
	else
		# Turning SSH off: the bridge's profile goes first, for the path.
		unload_profile ariesd-stdio
		fetch deploy/apparmor/ariesd-default "$tmp/apparmor/ariesd-default" || die "cannot read deploy/apparmor/ariesd-default from $from" "check the network"
		put "$_default" 644 root root apparmor_default "deploy/apparmor/ariesd-default from $from"
		if [ "$wrote" = 0 ] && [ "$_aa_new" = 0 ] && grep -q '^ariesd-default ' /sys/kernel/security/apparmor/profiles 2>/dev/null; then
			ok "the default profile is loaded"
		else
			act apparmor_parser -r "$_default"
		fi
	fi
	ensure_dir /etc/systemd/system/ariesd.service.d root root 755
	put /etc/systemd/system/ariesd.service.d/apparmor.conf 644 root root apparmor_dropin
	[ "$wrote" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	reload_units
	aa_exec="aa-exec -p ariesd-admin --"
}

adopt() {
	step 11 'Adopt the database as the first project'
	# control init makes the control schema, adds what is new and leaves
	# the rest, so it is run every time; it says what it found. It takes
	# the first admin's key from the file step 8 wrote it to.
	_keys=$authorized
	[ "$ssh_on" = 1 ] || _keys=$admin_keys
	# Turning SSH off removes authorized_keys (step 12): the keys it holds
	# are taken into the control store first, so that they still sign in
	# over HTTPS.
	if [ "$disable_ssh" = 1 ] && [ -f "$authorized" ]; then
		_keys="$_keys $authorized"
	fi
	for _k in $_keys; do
		# shellcheck disable=SC2086 # aa_exec is words or none
		set -- sudo -u aries -H $aa_exec ariesd control init --name "$project" --authorized-keys "$_k"
		if [ "$dry" = 1 ]; then
			say "   would run, in $home, which adds only what is new: $(quote "$@")"
			continue
		fi
		say "   run, in $home: $(quote "$@")"
		(cd "$home" && "$@") || die "ariesd control init failed" "read its error above, and run this again"
	done
}

# drop PATH GENERATOR removes the file GENERATOR prints, or says it is
# not there. A file there that holds anything else is not removed: its
# difference is shown, and the run stops. Sets dropped=1 when it
# removes.
drop() {
	dropped=0
	if [ ! -e "$1" ] && [ ! -L "$1" ]; then
		ok "$1: not there"
		return 0
	fi
	droppable "$1" "$2"
	act rm -f "$1"
	dropped=1
}

# droppable PATH GENERATOR stops the run, showing the difference, when a
# file at PATH holds anything but what GENERATOR prints: what drop would
# refuse, checked before anything is removed.
droppable() {
	if [ ! -e "$1" ] && [ ! -L "$1" ]; then
		return 0
	fi
	"$2" >"$tmp/new" || die "cannot make the text of $1" "report it at https://github.com/ariesworx/aries/issues"
	if [ ! -f "$1" ] || [ -L "$1" ] || ! cmp -s "$tmp/new" "$1"; then
		say "   $1 is not what this installer writes:"
		diff -u "$tmp/new" "$1" | sed 's/^/     /' || true
		die "$1 differs from docs/server.md's; nothing in it was removed" \
			"remove it by hand if nothing else needs it, and run this again"
	fi
}

turn_ssh_off() {
	step 12 'Remove what served SSH'
	if [ "$disable_ssh" = 0 ]; then
		note "skipped: --disable-ssh removes it, from a server that served SSH (docs/server.md, SSH on and off)"
		return 0
	fi
	# sshd first: from its reload on, it lets no key in for aries. Both
	# files are checked before either is removed, so a refusal leaves
	# sshd's configuration as it was.
	droppable /etc/ssh/sshd_config.d/00-aries.conf sshd_dropin
	droppable /etc/ssh/sshd_config.d/00-aries-kex.conf sshd_kex_dropin
	drop /etc/ssh/sshd_config.d/00-aries.conf sshd_dropin
	_dropped=$dropped
	drop /etc/ssh/sshd_config.d/00-aries-kex.conf sshd_kex_dropin
	[ "$dropped" = 0 ] || _dropped=1
	if [ "$_dropped" = 1 ]; then
		if [ "$dry" = 1 ]; then
			say "   would run: sshd -t, and only if it passes: systemctl try-reload-or-restart ssh"
		else
			/usr/sbin/sshd -t || die "sshd -t refuses the configuration without aries's drop-ins; sshd was not reloaded" \
				"correct what sshd says above, then: systemctl try-reload-or-restart ssh"
			ok "sshd -t"
			act systemctl try-reload-or-restart ssh
		fi
	fi
	# The forced command's lines, whose keys step 11 imported.
	if [ -e "$authorized" ]; then
		act rm -f "$authorized"
	else
		ok "$authorized: not there"
	fi
	# ariesd removes its keys file when SSH is off; one left from before
	# is removed here, but only if ariesd wrote it.
	if [ -e "$keys_file" ]; then
		head -n 1 "$keys_file" | grep -q '^# Generated by ariesd' ||
			die "$keys_file was not written by ariesd; nothing in it was removed" "remove it by hand if nothing else needs it, and run this again"
		act rm -f "$keys_file"
	else
		ok "$keys_file: not there"
	fi
	if [ ! -d "$home/.ssh" ]; then
		ok "$home/.ssh: not there"
	else
		# What is left once the two files above are gone, as a dry run
		# leaves them.
		_rest=
		for _f in "$home/.ssh"/* "$home/.ssh"/.[!.]* "$home/.ssh"/..?*; do
			case ${_f##*/} in authorized_keys | aries_keys) continue ;; esac
			[ -e "$_f" ] || [ -L "$_f" ] || continue # a glob that matched nothing
			_rest="$_rest ${_f##*/}"
		done
		if [ -z "$_rest" ]; then
			act rmdir "$home/.ssh"
		else
			note "$home/.ssh is left: it holds$_rest"
		fi
	fi
	drop /etc/systemd/system/ariesd.service.d/keys.conf keys_dropin
	[ "$dropped" = 0 ] || { daemon_reload=1; restart_ariesd=1; }
	reload_units
	_stdio=/etc/apparmor.d/ariesd-stdio
	if [ -e "$_stdio" ]; then
		if grep -q '^ariesd-stdio ' /sys/kernel/security/apparmor/profiles 2>/dev/null; then
			act apparmor_parser -R "$_stdio"
		fi
		act rm -f "$_stdio"
	else
		ok "$_stdio: not there"
	fi
}

start_ariesd() {
	step 13 'Start ariesd'
	if systemctl is-enabled --quiet ariesd 2>/dev/null; then
		ok "ariesd.service enabled"
	else
		act systemctl enable ariesd
	fi
	if systemctl is-active --quiet ariesd 2>/dev/null; then
		if [ "$restart_ariesd" = 1 ]; then
			act systemctl restart ariesd
		else
			ok "ariesd.service running"
		fi
	else
		act systemctl start ariesd
	fi
	[ "$dry" = 0 ] || return 0
	if [ "$ssh_on" = 1 ]; then
		[ -f "$keys_file" ] || die "ariesd runs but wrote no $keys_file" "read journalctl -u ariesd"
		_m=$(stat -c '%a %U' "$keys_file")
		[ "$_m" = "600 aries" ] || die "$keys_file is $_m, not 600 aries" "read journalctl -u ariesd"
		ok "$keys_file, keys: $(grep -c '^restrict' "$keys_file")"
	elif [ -e "$keys_file" ]; then
		die "SSH is off, and ariesd left $keys_file" "read journalctl -u ariesd, and check transports: in $config"
	fi
	journalctl -u ariesd -n 3 --no-pager -o cat 2>/dev/null | sed 's/^/   | /' || true
}

# the_aries_yaml prints the first project's .aries.yaml, with PROJECT,
# and fails when sshd's host key has no fingerprint to pin.
the_aries_yaml() {
	if [ "$ssh_on" = 1 ]; then
		_fpr=$(ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub 2>/dev/null | cut -d' ' -f2)
		case $_fpr in
		SHA256:?*) ;;
		*) return 1 ;;
		esac
		# With the P-384 key served, this release's aries sees it, and an
		# older one Ed25519: both are pinned, P-384 first.
		_fpr384=
		if [ "$serve_p384" = 1 ] && [ "$dry" = 1 ] && [ ! -e /etc/ssh/ssh_host_ecdsa384_key.pub ]; then
			_fpr384='SHA256:<the P-384 key step 9 would make>'
		elif [ "$serve_p384" = 1 ]; then
			_fpr384=$(ssh-keygen -lf /etc/ssh/ssh_host_ecdsa384_key.pub 2>/dev/null | cut -d' ' -f2)
			case $_fpr384 in
			SHA256:?*) ;;
			*) return 1 ;;
			esac
		fi
	fi
	printf 'project: %s\nserver:\n' "$1"
	[ "$https_on" = 0 ] || printf '  url: %s\n' "$(the_url)"
	if [ "$ssh_on" = 1 ]; then
		printf '  host: %s\n' "$(the_host)"
		[ -z "$port" ] || [ "$port" = 22 ] || printf '  port: %s\n' "$port"
		if [ -n "$_fpr384" ]; then
			printf '  host_keys:\n    - %s\n    - %s\n' "$_fpr384" "$_fpr"
		else
			printf '  host_key: %s\n' "$_fpr"
		fi
	fi
	# An Ed25519 host key pinned alone is refused by this release's aries
	# unless the file takes it (docs/design/pqc.md §5.4).
	if [ "$ssh_on" = 1 ] && [ -z "$_fpr384" ] && [ "${legacy:-0}" = 1 ]; then
		printf 'crypto:\n  legacy_signing: allow\n'
	fi
}

# write_aries_yaml writes the first project's .aries.yaml to
# $first_project, which holds no secret, so that it is read from the
# machine rather than from this run's output: on a cloud machine that is
# the serial console. It is rewritten when what it says changes, such as
# SSH turned on.
write_aries_yaml() {
	the_aries_yaml "$1" >"$tmp/new" || die "cannot read the fingerprint of sshd's host key, /etc/ssh/ssh_host_ed25519_key.pub or /etc/ssh/ssh_host_ecdsa384_key.pub; $first_project was not written" \
		"check those files (ssh-keygen -lf), and run this again"
	if [ -f "$first_project" ] && [ ! -L "$first_project" ] && cmp -s "$tmp/new" "$first_project"; then
		ok "$first_project"
		meta "$first_project" 644 root root
		return 0
	fi
	install_new "$first_project" 644 root root "the text below"
}

connect() {
	step 14 'Connect a repository'
	if [ -e "$config" ]; then _project=$(setting project); else _project='<made by step 5>'; fi
	write_aries_yaml "$_project"
	say "   Commit this as .aries.yaml in the project's repository (it is $first_project):"
	say
	cat "$tmp/new"
	say
	if [ "$https_on" = 1 ] && [ "$tls" = files ]; then
		say "   If machines do not trust the certificate's CA, add server.ca: the CA's certificate in PEM (docs/cli.md)."
	fi
	say "   Then, as $admin, in that repository: aries whoami"
	if [ "$https_on" = 1 ]; then
		_ca=
		[ "$tls" != files ] || _ca=' --ca CA.pem'
		say "   With no .aries.yaml at hand: aries admin --server $(the_url) --project $_project$_ca project list"
	fi
	say "   Add someone: aries admin principal add NAME --pubkey FILE --project $project"
	if [ "$ssh_on" = 1 ]; then
		say "   Keep $admin's line in $authorized: it is the way in when nothing else is."
	fi
	say "   Back up the database: docs/server.md, Backups and restore."
}

check_machine
install_postgres
create_database
install_ariesd
write_config
setup_tls
run_ariesd_unit
first_admin
serve_ssh
confine
adopt
turn_ssh_off
start_ariesd
connect

say
if [ "$dry" = 1 ]; then
	say "Dry run: $changes changes above would be made; nothing was changed."
elif [ "$changes" = 0 ]; then
	say "Nothing to change: the server is set up as docs/server.md says."
else
	say "Done: $changes changes made."
fi
