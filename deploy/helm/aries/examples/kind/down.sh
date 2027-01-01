#!/bin/sh
# Removes what up.sh made for an evaluation (docs/deploy/kubernetes.md,
# Evaluate it on kind): the kind cluster it made, or, in a cluster named
# with --context, the release, its namespace and everything in it; then
# DIR, unless --keep.
#
#   down.sh [--yes] [--dir DIR] [--keep]
#
# It reads what to remove from DIR/state, which up.sh wrote, and removes
# nothing else: a kind cluster up.sh did not make, or a namespace in a
# cluster it was not told of, is never touched.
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
# state's own lines, key=value; nothing in it is run.
get() { sed -n "s/^$1=//p" "$state" | head -n 1; }
kind=$(get kind)
ns=$(get namespace)
release=$(get release)

case $kind in
kind)
	cluster=$(get cluster)
	[ -n "$cluster" ] || die "$state names no cluster" "delete the cluster yourself with kind delete cluster --name NAME"
	command -v kind >/dev/null 2>&1 || die "kind is not on PATH" "install kind, or run kind delete cluster --name $cluster where it is"
	confirm "delete the kind cluster $cluster, and Aries's evaluation in it?"
	if kind get clusters 2>/dev/null | grep -qx -- "$cluster"; then
		kind delete cluster --name "$cluster"
		say "deleted the kind cluster $cluster"
	else
		say "no kind cluster $cluster: nothing to delete there"
	fi
	;;
context)
	context=$(get context)
	if [ -z "$context" ] || [ -z "$ns" ] || [ -z "$release" ]; then
		die "$state is incomplete" "remove the release and namespace yourself"
	fi
	command -v kubectl >/dev/null 2>&1 || die "kubectl is not on PATH" "install kubectl"
	confirm "in context $context, uninstall the release $release and delete the namespace $ns with everything in it?"
	if command -v helm >/dev/null 2>&1; then
		helm --kube-context "$context" -n "$ns" uninstall "$release" --wait 2>/dev/null || true
	fi
	kubectl --context "$context" delete namespace "$ns" --ignore-not-found --wait=true
	say "deleted the namespace $ns in context $context"
	;;
*) die "$state names no cluster up.sh made" "remove it yourself" ;;
esac

if [ -n "$keep" ]; then
	rm -f "$state"
	say "kept $dir, less its state"
else
	confirm "remove $dir, with the key up.sh made there if it made one?"
	rm -rf "$dir"
	say "removed $dir"
fi
