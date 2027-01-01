#!/bin/sh
# The chart's pre-upgrade dump (docs/design/kubernetes.md §8, D5;
# docs/deploy/kubernetes.md, Upgrades). It runs in the official Postgres
# image, for its pg_dump, after an init container of the new ariesd image
# has written the migration plan with `ariesd migrations --plan --out`.
# A plan of none takes no dump, unless ARIES_DUMP_ALWAYS is true; a plan
# to migrate takes one, or with a managed service's snapshot checks that
# one was taken within the hour. Anything else exits 1 with a fix: the
# hook fails, and helm leaves the running release as it was.
#
#   ARIESD_DSN               ariesd's DSN, a postgres:// URL
#   ARIES_PLAN_FILE          the plan (default /run/pod/plan/plan.json)
#   ARIES_DUMP_MODE          pvc or snapshot
#   ARIES_DUMP_DIR           pvc: the claim's mount (default /dumps)
#   ARIES_DUMP_KEEP          pvc: the newest dumps kept (default 5)
#   ARIES_DUMP_ALWAYS        true to dump whatever the plan
#   ARIES_DUMP_TAKEN_AT      snapshot: when it was taken, RFC 3339
#   ARIES_RELEASE_REVISION   the revision being installed, for the name
#
# The password a DSN holds goes to pg_dump in PGPASSWORD, never on its
# command line (AGENTS.md, rule 2), and nothing here prints the DSN.
set -eu

plan_file=${ARIES_PLAN_FILE:-/run/pod/plan/plan.json}
mode=${ARIES_DUMP_MODE:-}
dir=${ARIES_DUMP_DIR:-/dumps}
keep=${ARIES_DUMP_KEEP:-5}
always=${ARIES_DUMP_ALWAYS:-false}
revision=${ARIES_RELEASE_REVISION:-0}

die() {
	printf 'dump: %s\n' "$1" >&2
	printf 'dump: fix: %s\n' "$2" >&2
	exit 1
}

case $mode in
pvc | snapshot) ;;
*) die "upgradeDump.mode is not pvc or snapshot" "set upgradeDump.mode in the chart's values" ;;
esac

[ -s "$plan_file" ] || die "no plan at $plan_file: the plan step wrote none" "read the plan container's log in this Job (kubectl logs JOB -c plan)"
# The document's own "plan", the last key of one line: a name inside it
# that holds the same words is escaped, \"plan\", and does not match.
plan=$(grep -o '"plan":"[a-z]*"' "$plan_file" | tail -n 1 | cut -d'"' -f4)
case $plan in
none)
	if [ "$always" != true ]; then
		echo "dump: the new ariesd runs no migration at its start: no dump taken"
		exit 0
	fi
	echo "dump: no migration to run, and upgradeDump.always is true: dumping"
	;;
migrate) echo "dump: the new ariesd runs migrations at its start: dumping first" ;;
newer) die "a schema is newer than the new ariesd, which would refuse it" "install the release that migrated it, or restore the dump taken before that release (docs/server.md, Restore)" ;;
*) die "the plan in $plan_file says neither none nor migrate" "read the plan container's log in this Job" ;;
esac

if [ "$mode" = snapshot ]; then
	taken=${ARIES_DUMP_TAKEN_AT:-}
	fix="take a snapshot of the database now and set upgradeDump.snapshot.takenAt to its time (RFC 3339), then run helm upgrade again"
	[ -n "$taken" ] || die "upgradeDump.snapshot.takenAt is not set" "$fix"
	at=$(date -u -d "$taken" +%s 2>/dev/null) || die "upgradeDump.snapshot.takenAt is not a time" "$fix"
	now=$(date -u +%s)
	age=$((now - at))
	# A minute of skew either way, and an hour, as `ariesd upgrade --dump`.
	[ "$age" -ge -60 ] || die "upgradeDump.snapshot.takenAt is in the future" "$fix"
	[ "$age" -le 3600 ] || die "the snapshot was taken $((age / 60)) minutes ago, more than an hour" "$fix"
	echo "dump: a snapshot taken $((age / 60)) minutes ago stands for the dump"
	exit 0
fi

case $keep in
'' | *[!0-9]*) die "upgradeDump.keep is not a number" "set upgradeDump.keep to how many dumps to keep, 1 or more" ;;
esac
[ "$keep" -ge 1 ] || die "upgradeDump.keep is 0, which would delete the dump just taken" "set upgradeDump.keep to 1 or more"
if [ ! -d "$dir" ] || [ ! -w "$dir" ]; then
	die "the dump's directory $dir is missing or not writable" "check upgradeDump.pvc.claimName names a claim this namespace has, bound and writable by uid 65532"
fi

# The DSN, split as ariesd's own dump splits it: the password to
# PGPASSWORD, percent-decoded, and the URL without it to pg_dump.
dsn=${ARIESD_DSN:-}
[ -n "$dsn" ] || die "ARIESD_DSN is empty" "check dsn.secretName and dsn.key in the chart's values"
case $dsn in
postgres://* | postgresql://*) ;;
*) die "ARIESD_DSN is not a postgres:// URL" "give the DSN as a postgres:// URL, as docs/server.md's Managed services does" ;;
esac
case $dsn in
*[?\&]password=*) die "ARIESD_DSN holds a password= parameter, which would reach pg_dump's command line" "put the password in the URL's user part (postgres://aries:PASSWORD@host/aries), percent-encoded" ;;
esac
scheme=${dsn%%://*}
rest=${dsn#*://}
authority=${rest%%[/?]*}
path=${rest#"$authority"}
uri=$dsn
unset PGPASSWORD
case $authority in
*@*)
	userinfo=${authority%@*}
	host=${authority##*@}
	case $userinfo in
	*:*)
		user=${userinfo%%:*}
		PGPASSWORD=$(printf '%s' "${userinfo#*:}" | awk '
			BEGIN { hex = "0123456789abcdef" }
			{
				out = ""
				s = $0
				while ((i = index(s, "%")) > 0) {
					h = tolower(substr(s, i + 1, 2))
					a = index(hex, substr(h, 1, 1)) - 1
					b = index(hex, substr(h, 2, 1)) - 1
					if (a < 0 || b < 0 || length(h) < 2) { out = out substr(s, 1, i); s = substr(s, i + 1); continue }
					out = out substr(s, 1, i - 1) sprintf("%c", a * 16 + b)
					s = substr(s, i + 3)
				}
				printf "%s", out s
			}')
		export PGPASSWORD
		uri=$scheme://$user@$host$path
		;;
	esac
	;;
esac

umask 077
name=aries-$(date -u +%Y%m%dT%H%M%SZ)-r$revision.dump
part=$dir/.$name.part
trap 'rm -f "$part"' EXIT
if ! pg_dump --format=custom --dbname="$uri" >"$part"; then
	die "pg_dump failed, so the upgrade stops before anything migrates" "read pg_dump's error above: check that Postgres is running, that the claim has room, and that the server's major version is at most this image's pg_dump's, then run helm upgrade again"
fi
if ! pg_restore --list <"$part" >/dev/null; then
	die "the dump cannot be read back by pg_restore --list, so the upgrade stops" "read pg_restore's error above and the claim's free space, then run helm upgrade again"
fi
mv "$part" "$dir/$name"
trap - EXIT
size=$(wc -c <"$dir/$name" | tr -d ' ')
echo "dump: wrote $dir/$name ($size bytes), read back by pg_restore --list"

# Only once the new dump passed: parts of dumps that failed, and dumps
# past the newest keep. The names sort by time.
rm -f "$dir"/.aries-*.dump.part
n=$(find "$dir" -maxdepth 1 -name 'aries-*.dump' | wc -l | tr -d ' ')
if [ "$n" -gt "$keep" ]; then
	find "$dir" -maxdepth 1 -name 'aries-*.dump' | sort | head -n "$((n - keep))" | while IFS= read -r old; do
		rm -f "$old"
		echo "dump: removed $old, past the newest $keep"
	done
fi
