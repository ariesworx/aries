#!/bin/sh
# Removes what up.sh made for an evaluation (docs/deploy/kubernetes.md,
# Evaluate it on kind), and nothing else: the kind cluster it made; or,
# in a cluster named with --context, the release, its hook Jobs, and each
# object up.sh made, or the namespace with everything in it when up.sh
# made the namespace; then up.sh's files in DIR, and DIR if up.sh made it.
#
#   down.sh [--yes] [--dir DIR] [--keep]
#
# --keep keeps the key up.sh made in DIR, so that a later up.sh with the
# same --dir signs in with it again. What to remove is read from
# DIR/state, which up.sh wrote; its lines are read as data, never run.
set -eu

yes=
keep=
dir=${XDG_DATA_HOME:-$HOME/.local/share}/aries/kind-eval

say() { printf 'down.sh: %s\n' "$*"; }
die() {
	printf 'down.sh: %s\n' "$1" >&2
	[ -z "${2:-}" ] || printf 'down.sh: fix: %s\n' "$2" >&2
	exit 1
}
usage() {
	sed -n '2,/^set -eu$/p' "$0" | sed '$d; s/^# \{0,1\}//'
	exit "${1:-0}"
}

while [ $# -gt 0 ]; do
	case $1 in
	--yes | -y) yes=1 ;;
	--dir) dir=${2:?--dir needs a directory}; shift ;;
	--keep) keep=1 ;;
	-h | --help) usage 0 ;;
	*) printf 'down.sh: unknown argument %s\n' "$1" >&2; usage 2 >&2 ;;
	esac
	shift
done

confirm() {
	[ -z "$yes" ] || return 0
	[ -r /dev/tty ] || die "$1, and there is no terminal to ask on" "run it again with --yes if that is what you want"
	printf 'down.sh: %s [y/N] ' "$1" >/dev/tty
	read -r answer </dev/tty || answer=
	case $answer in
	y | Y | yes) ;;
	*) die "stopped: nothing removed" "" ;;
	esac
}

state=$dir/state
[ -r "$state" ] || die "no evaluation in $dir: it has no state file" "give --dir the directory up.sh named"
get() { sed -n "s/^$1=//p" "$state" | head -n 1; }
kind=$(get kind)
ns=$(get namespace)
release=$(get release)
ns_made=$(get namespace_made)
dir_made=$(get dir_made)
key=$(get key)
# The key's name only, as up.sh writes it, so that no state's line can
# name a file outside DIR.
case $key in
'') ;;
*[!a-z0-9_.-]* | [!a-z]* | *..* | */*) die "$state names the key ${key}, which is not a name up.sh writes" "remove $dir's files yourself" ;;
*.key) ;;
*) die "$state names the key ${key}, which is not a name up.sh writes" "remove $dir's files yourself" ;;
esac
# A state an earlier up.sh wrote records neither whether it made DIR nor
# its key: nothing of either is removed then, and down.sh says so below.
old_state=
[ -n "$dir_made" ] || old_state=1

case $kind in
kind)
	cluster=$(get cluster)
	[ -n "$cluster" ] || die "$state names no cluster" "delete the cluster yourself with kind delete cluster --name NAME"
	command -v kind >/dev/null 2>&1 || die "kind is not on PATH" "install kind, or run kind delete cluster --name $cluster where it is"
	confirm "delete the kind cluster $cluster, which up.sh made, with everything in it?"
	clusters=$(kind get clusters) || die "kind get clusters failed" "read kind's error above: Docker must be running"
	if printf '%s\n' "$clusters" | grep -qx -- "$cluster"; then
		kind delete cluster --name "$cluster"
		say "deleted the kind cluster $cluster"
	else
		say "no kind cluster $cluster: nothing to delete there"
	fi
	;;
context)
	context=$(get context)
	if [ -z "$context" ] || [ -z "$ns" ] || [ -z "$release" ]; then
		die "$state is incomplete" "remove the release and what up.sh made yourself"
	fi
	command -v kubectl >/dev/null 2>&1 || die "kubectl is not on PATH" "install kubectl"
	k() { kubectl --context "$context" -n "$ns" "$@"; }
	if [ "$ns_made" = 1 ]; then
		confirm "in context $context, uninstall the release $release and delete the namespace $ns, which up.sh made, with everything in it?"
	else
		confirm "in context $context, uninstall the release $release and delete what up.sh made in namespace $ns, which was there before it?"
	fi
	if command -v helm >/dev/null 2>&1; then
		helm --kube-context "$context" -n "$ns" uninstall "$release" --wait 2>/dev/null || true
	fi
	if [ "$ns_made" = 1 ]; then
		kubectl --context "$context" delete namespace "$ns" --ignore-not-found --wait=true
		say "deleted the namespace $ns in context $context"
	else
		# helm uninstall leaves its hooks' objects, and up.sh's own were never
		# the release's: each by name.
		k delete --ignore-not-found --wait=true \
			"job/$release-control-init" "job/$release-upgrade-dump" "configmap/$release-hooks" \
			deployment/postgres-fixture service/postgres configmap/postgres-fixture-init \
			secret/aries-dsn secret/aries-tls secret/aries-stand-in secret/aries-postgres-ca \
			secret/postgres-fixture secret/postgres-fixture-tls configmap/aries-authorized-keys pvc/aries-dumps \
			pvc/postgres-fixture-data
		say "deleted what up.sh made in namespace $ns in context $context, and left the namespace"
	fi
	;;
*) die "$state names no cluster up.sh made" "remove it yourself" ;;
esac

# up.sh's files, each by name, and DIR if up.sh made it and it is empty.
for f in ca.crt .aries.yaml install.yaml bin/aries; do
	rm -f "$dir/$f"
done
rmdir "$dir/bin" 2>/dev/null || true
if [ -n "$key" ]; then
	if [ -n "$keep" ]; then
		say "kept your key $dir/$key"
	else
		rm -f "$dir/$key" "$dir/$key.pub"
	fi
fi
rm -f "$state"
if [ -n "$old_state" ]; then
	say "removed up.sh's files from $dir; its state, from an earlier up.sh, did not say whether up.sh made $dir or a key there, so both are left: remove them yourself if they are up.sh's"
elif [ "$dir_made" = 1 ] && rmdir "$dir" 2>/dev/null; then
	say "removed $dir"
else
	say "removed up.sh's files from $dir, and left it"
fi
