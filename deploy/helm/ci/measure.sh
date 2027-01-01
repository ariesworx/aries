#!/bin/sh
# The measurements docs/design/kubernetes.md's slice 2 asks of kind (§6,
# then §2), as .github/workflows/kubernetes.yml's measure job takes them.
# A test, never a recommended setup. It prints each figure as a line
# "measure: KEY=VALUE", and a summary in Markdown to SUMMARY (the step
# summary) when it is set.
#
#   measure.sh DIR      DIR is a new directory for up.sh's files
#
#   §6. How a Secret volume's files look to uid 65532, with fsGroup and
#       without, at defaultMode 0440 and at the default 0644: the mode
#       and owner of the name, of ..data and of the file through it
#       (stat -L), and whether the process can read it.
#   §2. How long a pod on a node whose network is cut holds the writer's
#       lock: ariesd on one worker, Postgres on another, the first
#       worker's traffic dropped (no reset, as a lost node's is), and the
#       times at which the node goes NotReady, Postgres ends the old
#       pod's connections, and a new pod is ready on the other worker.
#       Twice: with the fixture's keepalives (tcp_keepalives_idle 60,
#       interval 10, count 6), and with Postgres's defaults, which leave
#       them to the kernel's (two hours), the latter stopped at a cap.
#
# Needs kind, kubectl, helm, docker, openssl and ssh-keygen on PATH, and
# KIND_NODE, the node image by digest.
set -eu

dir=${1:?usage: measure.sh DIR, a new directory for up.sh}
here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
chart=$(CDPATH='' cd -- "$here/../aries" && pwd)
root=$(CDPATH='' cd -- "$chart/../../.." && pwd)
example=$chart/examples/kind
cluster=aries-measure
ns=aries
release=aries
# The image the §6 pods run, for its shell and stat: deploy/docker's nginx.
probe_image=nginx:1.31.10@sha256:a786635fd3c7b9a57ea089ab1c0713e510f3b548b65fe699ce3d59e4a926b37e
: "${KIND_NODE:?set KIND_NODE to the node image, as kubernetes.yml pins it}"
# How long the run with Postgres's defaults waits, past the cut, before
# it records the lock as still held.
cap_default=${MEASURE_CAP_DEFAULT:-600}
cap_keepalive=${MEASURE_CAP_KEEPALIVE:-900}

die() {
	printf 'measure.sh: %s\n' "$1" >&2
	[ -z "${2:-}" ] || printf 'measure.sh: fix: %s\n' "$2" >&2
	exit 1
}
say() { printf 'measure.sh: %s\n' "$*"; }
out() {
	printf 'measure: %s=%s\n' "$1" "$2"
	printf '| %s | %s |\n' "$1" "$2" >>"$work/summary.md"
}
now() { date +%s; }

work=$(mktemp -d)
cut=
cleanup() {
	[ -z "$cut" ] || uncut "$cut" || true
	if [ -n "${SUMMARY:-}" ] && [ -s "$work/summary.md" ]; then
		{
			printf '### kubernetes, measure.sh\n\n| figure | value |\n|---|---|\n'
			cat "$work/summary.md"
		} >>"$SUMMARY"
	fi
	rm -rf "$work"
}
trap cleanup EXIT
chmod 0700 "$work"
: >"$work/summary.md"

# The cluster: a control plane and two workers, so that ariesd and
# Postgres can be on nodes of their own.
cat >"$work/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
  - role: worker
  - role: worker
EOF
if kind get clusters | grep -qx -- "$cluster"; then
	die "a kind cluster $cluster exists already" "delete it: kind delete cluster --name $cluster"
fi
kind create cluster --name "$cluster" --image "$KIND_NODE" --config "$work/kind.yaml" --kubeconfig "$work/kubeconfig" --wait 180s
KUBECONFIG=$work/kubeconfig
export KUBECONFIG
ctx=kind-$cluster
out kubernetes "$(kubectl version -o json | sed -n 's/.*"gitVersion": "\([^"]*\)".*/\1/p' | tail -n 1)"
out node_kernel "$(docker exec "$cluster-control-plane" uname -r)"
wa=$cluster-worker
wb=$cluster-worker2

# §6 first: a Secret volume as uid 65532 sees it.
kubectl create namespace stat >/dev/null
openssl rand -hex 16 | kubectl -n stat create secret generic probe --from-file=key=/dev/stdin >/dev/null
for fsgroup in with without; do
	if [ "$fsgroup" = with ]; then fsg='    fsGroup: 65532'; else fsg=''; fi
	kubectl -n stat apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: stat-$fsgroup
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
$fsg
  containers:
    - name: stat
      image: $probe_image
      command:
        - /bin/sh
        - -c
        - |
          for m in m0440 m0644; do
            cd /s/\$m
            printf '%s name %s\n' \$m "\$(stat -c '%a %u:%g %F' key)"
            printf '%s ..data %s\n' \$m "\$(stat -c '%a %u:%g %F' ..data)"
            printf '%s through %s\n' \$m "\$(stat -L -c '%a %u:%g %F' key)"
            if cat key >/dev/null 2>&1; then printf '%s read yes\n' \$m; else printf '%s read no\n' \$m; fi
          done
      securityContext:
        allowPrivilegeEscalation: false
        capabilities: {drop: [ALL]}
      volumeMounts:
        - {name: m0440, mountPath: /s/m0440}
        - {name: m0644, mountPath: /s/m0644}
  volumes:
    - name: m0440
      secret: {secretName: probe, defaultMode: 0440}
    - name: m0644
      secret: {secretName: probe}
EOF
done
for fsgroup in with without; do
	kubectl -n stat wait --for=jsonpath='{.status.phase}'=Succeeded "pod/stat-$fsgroup" --timeout=180s >/dev/null ||
		die "the stat pod stat-$fsgroup did not finish" "read kubectl -n stat describe pod/stat-$fsgroup"
	kubectl -n stat logs "stat-$fsgroup" | while read -r mode what rest; do
		out "stat_fsgroup_${fsgroup}_${mode}_${what}" "$rest"
	done
done
kubectl delete namespace stat --wait=false >/dev/null

# The install, as an evaluator's on a cluster of theirs: up.sh --context,
# with the image built here and loaded into every node.
local_image=ariesd-eval:dev
docker build -q -f "$root/deploy/docker/ariesd.Dockerfile" --build-arg VERSION=measure \
	--build-arg "REVISION=$(git -C "$root" rev-parse HEAD 2>/dev/null || echo unknown)" -t "$local_image" "$root" >/dev/null
kind load docker-image "$local_image" --name "$cluster"
ref=docker.io/library/$local_image
repository=${ref%:*}
digest=
for node in "$cluster-control-plane" "$wa" "$wb"; do
	d=$(docker exec "$node" ctr -n k8s.io images ls | awk -v ref="$ref" '$1 == ref { print $3 }')
	case $d in sha256:*) ;; *) die "no digest for $ref on $node" "check kind load docker-image" ;; esac
	[ -z "$digest" ] || [ "$d" = "$digest" ] || die "$node has $ref at $d, not $digest" "load the image again"
	digest=$d
	docker exec "$node" crictl inspecti "$repository@$digest" >/dev/null 2>&1 ||
		docker exec "$node" ctr -n k8s.io images tag "$ref" "$repository@$digest" >/dev/null
done
"$example/up.sh" --yes --context "$ctx" --image "$repository@$digest" --dir "$dir"

sel="app.kubernetes.io/name=aries,app.kubernetes.io/instance=$release"
nodeof() { kubectl -n "$ns" get pod -l "$1" -o jsonpath='{.items[0].spec.nodeName}'; }
ariesd_ready() {
	kubectl -n "$ns" get pods -l "$sel" -o jsonpath='{range .items[*]}{.spec.nodeName} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}'
}
psql() { kubectl -n "$ns" exec deployment/postgres-fixture -c postgres -- psql -U postgres -d aries -Atc "$1"; }
# tcp_psql runs a query over TCP, as ariesd connects: psql's own session
# over the Unix socket reads every tcp_keepalives_* setting as 0, which
# says nothing of a TCP connection's. The superuser's password is the
# container's own variable, expanded inside it, never in an argv here.
tcp_psql() {
	# shellcheck disable=SC2016 # expanded by the container's sh, on purpose
	kubectl -n "$ns" exec deployment/postgres-fixture -c postgres -- sh -c \
		'PGPASSWORD=$POSTGRES_PASSWORD exec psql "host=127.0.0.1 sslmode=require user=postgres dbname=aries" -Atc "$0"' "$1"
}
# ariesd_log prints the last lines of ariesd's log, on a failure.
ariesd_log() { kubectl -n "$ns" logs deployment/"$release" -c ariesd --tail=40 2>&1 | sed 's/^/measure.sh: ariesd: /' >&2 || true; }

# place puts ariesd on the worker Postgres is not on, and prints that
# worker's name.
place() {
	pg=$(nodeof app=postgres-fixture)
	case $pg in
	"$wa") other=$wb ;;
	"$wb") other=$wa ;;
	*) die "Postgres is on $pg, not a worker" "read kubectl get pods -o wide" ;;
	esac
	if [ "$(nodeof "$sel")" != "$other" ]; then
		kubectl cordon "$pg" >/dev/null
		kubectl -n "$ns" delete pod -l "$sel" --wait=true >/dev/null
		kubectl -n "$ns" wait --for=condition=Ready pod -l "$sel" --timeout=300s >/dev/null
		kubectl uncordon "$pg" >/dev/null
	fi
	[ "$(nodeof "$sel")" = "$other" ] || die "ariesd did not move to $other" "read kubectl get pods -o wide"
	printf '%s\n' "$other"
}

# cutoff NODE drops every packet the node's eth0 carries, its pods'
# included, as a lost node's are: no reset reaches anyone. uncut undoes it.
cutoff() {
	for rule in "INPUT -i eth0" "OUTPUT -o eth0" "FORWARD -i eth0" "FORWARD -o eth0"; do
		# shellcheck disable=SC2086 # the chain and its match, words on purpose
		docker exec "$1" iptables -I $rule -j DROP
	done
}
uncut() {
	for rule in "INPUT -i eth0" "OUTPUT -o eth0" "FORWARD -i eth0" "FORWARD -o eth0"; do
		# shellcheck disable=SC2086 # as in cutoff
		docker exec "$1" iptables -D $rule -j DROP || true
	done
}

# run NAME CAP cuts ariesd's node off and records, as seconds after the
# cut, when the node is NotReady, when Postgres holds no connection of the
# old pod's, and when a pod on the other worker is ready; each "over CAP"
# when it has not happened by then.
run() {
	name=$1
	cap=$2
	# stale: the run expects the old pod's backend to outlive it, and
	# terminates it, as the guide says, after wait_after seconds.
	stale=${3:-}
	wait_after=${4:-900}
	node=$(place) || exit 1
	[ -n "$node" ] || die "$name: no worker to cut" "read kubectl get pods -o wide"
	oldip=$(kubectl -n "$ns" get pod -l "$sel" -o jsonpath='{.items[0].status.podIP}')
	held=$(psql "select count(*) from pg_stat_activity where client_addr = '$oldip'")
	locks=$(psql "select count(*) from pg_locks l join pg_stat_activity a using (pid) where l.locktype = 'advisory' and l.granted and a.client_addr = '$oldip'")
	out "${name}_before_connections" "$held"
	out "${name}_before_advisory_locks" "$locks"
	[ "$locks" -gt 0 ] || die "the old pod holds no advisory lock before the cut" "read pg_locks: the writer's lock is an advisory lock (internal/store/fence.go)"
	out "${name}_postgres_keepalives_tcp_session" "$(tcp_psql "select string_agg(name || '=' || setting, ' ' order by name) from pg_settings where name like 'tcp_keepalives_%'")"
	out "${name}_postgres_args" "$(kubectl -n "$ns" exec deployment/postgres-fixture -c postgres -- cat /proc/1/cmdline | tr '\0' ' ' | grep -o 'tcp_keepalives_[a-z]*=[0-9]*' | tr '\n' ' ')"
	out "${name}_node_tcp_keepalive_time" "$(kubectl -n "$ns" exec deployment/postgres-fixture -c postgres -- cat /proc/sys/net/ipv4/tcp_keepalive_time)"
	say "$name: cutting $node off"
	t0=$(now)
	# Named first, so that the exit's cleanup removes any rule a failed
	# cutoff left.
	cut=$node
	cutoff "$node"
	notready=''
	dropped=''
	ready=''
	while :; do
		t=$(($(now) - t0))
		if [ -z "$notready" ] && [ "$(kubectl get node "$node" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" != True ]; then
			notready=$t
		fi
		if [ -z "$dropped" ] && [ "$(psql "select count(*) from pg_stat_activity where client_addr = '$oldip'" 2>/dev/null || echo x)" = 0 ]; then
			dropped=$t
		fi
		if [ -z "$ready" ] && ariesd_ready | grep -v "^$node " | grep -q ' True$'; then
			ready=$t
		fi
		if [ -n "$dropped" ] && [ -n "$ready" ]; then break; fi
		[ "$t" -lt "$cap" ] || break
		sleep 5
	done
	out "${name}_node_notready_s" "${notready:-over $cap}"
	out "${name}_postgres_ended_old_connections_s" "${dropped:-over $cap}"
	out "${name}_new_pod_ready_s" "${ready:-over $cap}"
	out "${name}_new_pod_restarts" "$(kubectl -n "$ns" get pods -l "$sel" -o jsonpath='{range .items[*]}{.spec.nodeName}={.status.containerStatuses[?(@.name=="ariesd")].restartCount} {end}')"
	# The new pod's refusals while the old one held the lock, in its own words.
	newpod=$(kubectl -n "$ns" get pods -l "$sel" -o jsonpath='{range .items[*]}{.metadata.name} {.spec.nodeName}{"\n"}{end}' | awk -v n="$node" '$2 != n { print $1; exit }')
	if [ -n "$newpod" ]; then
		kubectl -n "$ns" logs "$newpod" -c ariesd --previous 2>/dev/null | tail -n 3 | sed "s/^/measure.sh: $name: the new pod's last start: /" || true
	fi
	uncut "$node"
	cut=
	t1=$(now)
	kubectl wait --for=condition=Ready "node/$node" --timeout=300s >/dev/null
	# With the keepalives, the old pod's connections ended long ago, and a
	# pod is ready at once. With the defaults, its backend outlives it.
	if one_ready "$wait_after"; then
		out "${name}_one_pod_ready_after_reconnect_s" "$(($(now) - t1))"
		return
	fi
	if [ "$stale" != stale ]; then
		dump_pods
		die "$name: no one pod of ariesd ready within $wait_after s of the node's return" "read the pods above: an old pod still running on the rejoined node would still hold the writer's lock"
	fi
	# Expected with Postgres's defaults: the old pod is gone, but its
	# backend, which holds the writer's lock, stands until the kernel's
	# keepalive finds its peer dead, two hours and more, since nothing of
	# the pod's address answers, not even with a reset. The new pod is
	# refused by the fence meanwhile. The recovery the guide gives
	# (docs/deploy/kubernetes.md, Postgres), step by step: stop ariesd,
	# wait until no pod of it exists, end every writer's-lock session,
	# start it again.
	out "${name}_one_pod_ready_after_reconnect_s" "over $wait_after (a stale backend holds the writer's lock)"
	out "${name}_stale_backends" "$(psql "select count(*) from pg_stat_activity where client_addr = '$oldip'")"
	t2=$(now)
	kubectl -n "$ns" scale deployment/"$release" --replicas=0 >/dev/null
	i=0
	until [ -z "$(kubectl -n "$ns" get pods -l "$sel" -o name)" ]; do
		i=$((i + 5))
		if [ "$i" -ge 300 ]; then
			dump_pods
			die "$name: a pod of ariesd is still listed 300 s after scaling to 0" "the guide's step 2: wait for it, or delete it by force once its node is gone for good"
		fi
		sleep 5
	done
	ended=$(psql "select count(pg_terminate_backend(pid)) from pg_stat_activity where application_name = 'ariesd writer locks' and datname = current_database()")
	out "${name}_writer_sessions_ended" "$ended"
	[ "$ended" -gt 0 ] || die "$name: no writer's-lock session to end, yet the pod was refused" "read pg_stat_activity: the refusal's session is not named 'ariesd writer locks'"
	kubectl -n "$ns" scale deployment/"$release" --replicas=1 >/dev/null
	if ! one_ready 600; then
		dump_pods
		die "$name: no one pod of ariesd ready within 600 s of the recovery" "read the pods above"
	fi
	out "${name}_one_pod_ready_after_recovery_s" "$(($(now) - t2))"
}

# one_ready SECONDS waits up to SECONDS for one pod of ariesd, ready:
# kubectl wait would also wait on an old one, never ready again, then gone.
one_ready() {
	i=0
	until [ "$(ariesd_ready | grep -c .)" = 1 ] && ariesd_ready | grep -q ' True$'; do
		i=$((i + 5))
		[ "$i" -lt "$1" ] || return 1
		sleep 5
	done
}

# dump_pods prints the pods and ariesd's log, on a failure.
dump_pods() {
	kubectl -n "$ns" get pods -o wide >&2 || true
	kubectl -n "$ns" get pods -l "$sel" -o jsonpath='{range .items[*]}{.metadata.name} {.spec.nodeName} {.metadata.deletionTimestamp} {.status.phase} {.status.containerStatuses[?(@.name=="ariesd")].state}{"\n"}{end}' >&2 || true
	ariesd_log
}

run keepalive "$cap_keepalive"

# Postgres's defaults: 0 leaves the keepalives to the kernel's.
kubectl -n "$ns" get deployment postgres-fixture -o yaml |
	sed 's/tcp_keepalives_idle=60/tcp_keepalives_idle=0/; s/tcp_keepalives_interval=10/tcp_keepalives_interval=0/; s/tcp_keepalives_count=6/tcp_keepalives_count=0/' |
	kubectl apply -f - >/dev/null
kubectl -n "$ns" rollout status deployment/postgres-fixture --timeout=300s >/dev/null
# ariesd outlives Postgres's restart, but takes its writer's locks back
# only at its next write (internal/store/fence.go), and an idle one makes
# none: restart it, so that it takes them at its start, as a pod does.
locks=$(psql "select count(*) from pg_locks where locktype = 'advisory' and granted")
out postgres_restart_advisory_locks_while_idle "$locks"
kubectl -n "$ns" rollout restart deployment/"$release" >/dev/null
kubectl -n "$ns" rollout status deployment/"$release" --timeout=300s >/dev/null
i=0
until [ "$(psql "select count(*) from pg_locks where locktype = 'advisory' and granted")" -gt 0 ]; do
	i=$((i + 1))
	if [ "$i" -ge 60 ]; then
		ariesd_log
		die "ariesd holds no advisory lock after its restart" "read its log above"
	fi
	sleep 5
done
run default "$cap_default" stale 300
say "done"
