#!/bin/sh
# The chart's checks on kind, as .github/workflows/kubernetes.yml runs
# them after the evaluator's script has made the cluster and installed
# the chart (deploy/helm/aries/examples/kind/up.sh --yes, docs/design/kubernetes.md
# §11, §12): what up.sh does not check itself. A test, never a
# recommended setup.
#
#   kind.sh DIR      DIR is the --dir up.sh was given
#
#   1. The probes as kubelet runs them, and the daemon's own report.
#   2. control init ran as the pre-install hook, once (D13).
#   3. A renewed certificate reaches ariesd through the sidecar, with no
#      restart (D3).
#   4. An upgrade that migrates nothing takes no dump; one with
#      upgradeDump.always takes one to the claim, read back (D5).
#   5. An upgrade whose plan or dump fails is refused with a fix, and
#      leaves the running release as it was (D5).
#   6. A reinstall on the same database runs control init again, which
#      adds nothing (D13), and aries still signs in.
#   7. tls.mode proxy behind deploy/helm/ci/proxy.yaml's nginx (D14):
#      aries signs in through it with X25519MLKEM768 over TLS 1.3, and
#      the NetworkPolicy is enforced both ways: a pod that is not the
#      proxy is kept from ariesd's port and one that is reaches it, and
#      ariesd's pods reach Postgres but not the API server or outside.
#   8. The Collector sidecar (D2) serves ariesd's figures on the pod's
#      port, to the scrapers the policy names alone.
#
# Needs kind, kubectl, helm, docker and openssl on PATH. Every generated
# secret is passed on stdin, never in an argv.
set -eu
# The helm flags below carry [0], which an unquoted expansion would glob.
set -f

dir=${1:?usage: kind.sh DIR, the directory up.sh was given}
here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
chart=$(CDPATH='' cd -- "$here/../aries" && pwd)
example=$chart/examples/kind
ns=aries
release=aries

die() {
	printf 'kind.sh: %s\n' "$1" >&2
	[ -z "${2:-}" ] || printf 'kind.sh: fix: %s\n' "$2" >&2
	exit 1
}
say() { printf 'kind.sh: %s\n' "$*"; }

[ -r "$dir/state" ] || die "no $dir/state" "run up.sh --dir $dir first"
cluster=$(sed -n 's/^cluster=//p' "$dir/state")
[ -n "$cluster" ] || die "$dir/state names no kind cluster" "run up.sh without --context"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
chmod 0700 "$work"
kind get kubeconfig --name "$cluster" >"$work/kubeconfig"
KUBECONFIG=$work/kubeconfig
export KUBECONFIG
values="-f $example/values.yaml -f $dir/install.yaml"

pod() { kubectl -n "$ns" get pod -l "app.kubernetes.io/name=aries,app.kubernetes.io/instance=$release" -o jsonpath='{.items[0].metadata.name}'; }
ariesd() { kubectl -n "$ns" exec "$(pod)" -c ariesd -- /usr/local/bin/ariesd "$@"; }
# upgrade ARGS... runs helm upgrade with the install's values and ARGS.
upgrade() {
	# shellcheck disable=SC2086 # $values is two -f flags with paths this script made
	helm upgrade "$release" "$chart" -n "$ns" $values --timeout 5m "$@"
}
# The dump Job's log, each container on its own, and only a container
# that started: when the plan fails, the dump's container never starts,
# and kubectl's "waiting to start" is no line of the Job's.
dumplog() {
	for c in plan dump; do
		if out=$(kubectl -n "$ns" logs "job/$release-upgrade-dump" -c "$c" 2>/dev/null); then
			printf '%s\n' "$out" | sed "s/^/[$c] /"
		fi
	done
}
# signedin says whether aries, as up.sh set it up, reaches the server and
# signs in, within a minute: so whether the principal is still in the
# control store.
aries=$(command -v aries 2>/dev/null || printf '%s' "$dir/bin/aries")
signedin() {
	i=0
	until "$aries" -C "$dir" ready >/dev/null 2>"$work/aries.err"; do
		i=$((i + 1))
		[ "$i" -lt 30 ] || return 1
		sleep 2
	done
}

# 1. The probes, and the report.
ariesd probe live --config /etc/aries/ariesd.yaml
ariesd probe ready --config /etc/aries/ariesd.yaml
ariesd status --config /etc/aries/ariesd.yaml

# 2. control init, the pre-install hook, ran once, and adopted the
# project.
log=$(kubectl -n "$ns" logs "job/$release-control-init" -c control-init)
printf '%s\n' "$log" | grep -q '^project eval (.*) adopted from schema' || die "control init's log says no project adopted: $log" "read the Job's log"
printf '%s\n' "$log" | grep -q '^principals: 1 added' || die "control init did not add the admin: $log" "read up.sh's authorized_keys"
# The project, by its id, which the reinstall must find again.
project=$(sed -n 's/^  id: //p' "$dir/install.yaml")
printf '%s\n' "$log" | grep -q "^project eval ($project) adopted" || die "control init adopted no project $project: $log" "read $dir/install.yaml and the Job's log"
n=$(kubectl -n "$ns" get pods -l "app.kubernetes.io/component=control-init,app.kubernetes.io/instance=$release" -o name | wc -l)
[ "$n" -eq 1 ] || die "control init ran in $n pods, not once" "read kubectl -n $ns describe job/$release-control-init"

# 3. A renewal: a new certificate in the Secret reaches the copies by
# the sidecar, once kubelet has updated the volume, with no restart.
p=$(pod)
copied() {
	kubectl -n "$ns" logs "$p" -c secrets-watch | grep -c 'copied /run/pod/secrets/tls.key' || true
}
n0=$(copied)
umask 077
# tlssecret CRT KEY puts a pair in aries-tls, each file's base64 on stdin,
# server-side, so that the key is not copied into an annotation.
tlssecret() {
	{
		printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: aries-tls\n  namespace: %s\ntype: kubernetes.io/tls\ndata:\n' "$ns"
		printf '  tls.crt: %s\n' "$(base64 <"$1" | tr -d '\n')"
		printf '  tls.key: %s\n' "$(base64 <"$2" | tr -d '\n')"
	} | kubectl apply --server-side --force-conflicts -f - >/dev/null
}
# up.sh's pair, signed by the CA that DIR/ca.crt is and whose key is gone,
# kept to be put back once the renewal is checked: aries checks the
# server against that CA, after the reinstall below as before it.
kubectl -n "$ns" get secret aries-tls -o jsonpath='{.data.tls\.crt}' | base64 -d >"$work/orig.crt"
kubectl -n "$ns" get secret aries-tls -o jsonpath='{.data.tls\.key}' | base64 -d >"$work/orig.key"
if [ ! -s "$work/orig.crt" ] || [ ! -s "$work/orig.key" ]; then
	die "cannot read up.sh's certificate from aries-tls" "read kubectl -n $ns get secret aries-tls"
fi
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -days 2 \
	-subj /CN=localhost -addext subjectAltName=DNS:localhost \
	-keyout "$work/tls.key" -out "$work/tls.crt" 2>/dev/null
tlssecret "$work/tls.crt" "$work/tls.key"
renewed=
i=0
while [ "$i" -lt 60 ]; do
	if [ "$(copied)" -gt "$n0" ]; then
		renewed=1
		break
	fi
	sleep 5
	i=$((i + 1))
done
[ -n "$renewed" ] || die "the sidecar did not copy the renewed certificate within 5 minutes" "read kubectl logs $p -c secrets-watch"
# The handshake, through kind's port mapping on the runner's loopback, by
# an OpenSSL that offers X25519MLKEM768, since ariesd's key exchange is
# hybrid alone: the nginx image deploy/docker pins (scripts/kubernetes_test.go
# holds the two equal), whose OpenSSL is 3.5. The runner's 3.0 offers no
# ML-KEM.
tls_client=nginx:1.31.10@sha256:a786635fd3c7b9a57ea089ab1c0713e510f3b548b65fe699ce3d59e4a926b37e
docker pull -q "$tls_client" >/dev/null
port=$(sed -n 's|^publicUrls: \["https://localhost:\([0-9]*\)"\]$|\1|p' "$dir/install.yaml")
want=$(openssl x509 -in "$work/tls.crt" -noout -fingerprint -sha256)
got=
i=0
while [ "$i" -lt 30 ]; do
	got=$(docker run --rm --network host --entrypoint openssl "$tls_client" \
		s_client -connect "127.0.0.1:$port" -servername localhost -tls1_3 </dev/null 2>/dev/null |
		openssl x509 -noout -fingerprint -sha256 2>/dev/null || true)
	[ "$got" = "$want" ] && break
	sleep 2
	i=$((i + 1))
done
[ "$got" = "$want" ] || die "ariesd serves ${got:-no certificate}, not the renewed one ($want)" "read ariesd's log for tls.cert_reload_failed"
kubectl -n "$ns" logs "$p" -c ariesd | grep -q 'tls.cert_reloaded' ||
	die "ariesd served the renewed certificate without logging tls.cert_reloaded" "read its log"
if kubectl -n "$ns" logs "$p" -c ariesd | grep -q 'tls.cert_reload_failed'; then
	die "ariesd logged tls.cert_reload_failed during the renewal" "read its log: the copies were read as a mixed pair"
fi
restarts=$(kubectl -n "$ns" get pod "$p" -o jsonpath='{.status.containerStatuses[?(@.name=="ariesd")].restartCount}')
[ "$restarts" = 0 ] || die "ariesd restarted $restarts times during the renewal" "read its log"
# up.sh's pair back, and served again before going on.
tlssecret "$work/orig.crt" "$work/orig.key"
want=$(openssl x509 -in "$work/orig.crt" -noout -fingerprint -sha256)
i=0
while :; do
	got=$(docker run --rm --network host --entrypoint openssl "$tls_client" \
		s_client -connect "127.0.0.1:$port" -servername localhost -tls1_3 </dev/null 2>/dev/null |
		openssl x509 -noout -fingerprint -sha256 2>/dev/null || true)
	[ "$got" = "$want" ] && break
	i=$((i + 1))
	[ "$i" -lt 90 ] || die "ariesd did not serve up.sh's certificate again within 3 minutes" "read kubectl logs $p -c secrets-watch"
	sleep 2
done

# 4. An upgrade that migrates nothing takes no dump; with always, one
# is taken to the claim and read back.
upgrade --wait
dumplog | grep -q 'no dump taken' || die "an upgrade with nothing to migrate did not say so: $(dumplog | tail -n 5)" "read the dump Job's log"
upgrade --wait --set upgradeDump.always=true
dumplog | grep -q 'dump: wrote /dumps/aries-.*-r3.dump (.* bytes), read back by pg_restore --list' ||
	die "the upgrade with upgradeDump.always took no dump: $(dumplog | tail -n 8)" "read the dump Job's log"
[ "$(pod)" = "$p" ] || die "an upgrade that changed only the dump's values replaced ariesd's pod" "read the Deployment's template for a value it should not hold"

# 5. With Postgres away, the plan cannot be read: the upgrade is
# refused, with a fix, and the Deployment is left as it was.
gen=$(kubectl -n "$ns" get deployment "$release" -o jsonpath='{.metadata.generation}')
kubectl -n "$ns" scale deployment/postgres-fixture --replicas=0
kubectl -n "$ns" wait --for=delete pod -l app=postgres-fixture --timeout=120s
if upgrade --set upgradeDump.always=true --set podAnnotations.refused=yes; then
	die "helm upgrade succeeded with Postgres away" "read the dump Job's log: the hook must fail"
fi
dumplog | grep -q 'fix:' || die "the refused upgrade's Job gave no fix: $(dumplog | tail -n 8)" "read the dump Job's log"
[ "$(kubectl -n "$ns" get deployment "$release" -o jsonpath='{.metadata.generation}')" = "$gen" ] ||
	die "the refused upgrade changed the Deployment" "the pre-upgrade hook must fail before helm applies anything"
say "refused as it should be:"
dumplog | tail -n 4
kubectl -n "$ns" scale deployment/postgres-fixture --replicas=1
kubectl -n "$ns" rollout status deployment/postgres-fixture --timeout=300s
kubectl -n "$ns" wait --for=condition=Ready pod -l "app.kubernetes.io/name=aries,app.kubernetes.io/instance=$release" --timeout=300s
# Postgres's pod was replaced: its data, on its claim, must be what it
# was, or the reinstall below would meet an empty database and pass for
# the wrong reason.
signedin || die "aries cannot sign in after Postgres's pod was replaced: $(tail -n 2 "$work/aries.err")" "the fixture's data must be on its claim, postgres-fixture-data, not in the pod"

# 6. A reinstall on the same database: control init runs again and adds
# nothing, and the server comes back with the same project.
helm uninstall "$release" -n "$ns" --wait
# shellcheck disable=SC2086 # as in upgrade
helm install "$release" "$chart" -n "$ns" $values --wait --timeout 10m
log=$(kubectl -n "$ns" logs "job/$release-control-init" -c control-init)
printf '%s\n' "$log" | grep -q "^project eval ($project) adopted" ||
	die "the rerun of control init did not find the project $project: $log" "the database must be the one the first install adopted"
printf '%s\n' "$log" | grep -q '^principals: 0 added, [1-9][0-9]* already there; keys: 0 added, [1-9][0-9]* already there; members: 0 added, ' ||
	die "the rerun of control init changed something: $log" "control init must leave what is there as it is"
signedin || die "aries cannot reach the reinstalled server: $(tail -n 2 "$work/aries.err")" "run aries -C $dir doctor"

# 7. tls.mode proxy behind its NetworkPolicy (D14): ariesd serves plain
# HTTP to the pod network's CIDR, and the policy admits the proxy's pods
# alone to it. The proxy is deploy/helm/ci/proxy.yaml's nginx, which ends
# TLS 1.3 with X25519MLKEM768 on the node port kind maps, so aries reaches
# ariesd through it as before, with the same .aries.yaml.
cidr=$(kubectl get nodes -o jsonpath='{.items[0].spec.podCIDR}')
[ -n "$cidr" ] || die "the node names no pod CIDR" "read kubectl get nodes -o yaml"
proxied="--set tls.mode=proxy --set config.https=null --set service.type=ClusterIP --set service.nodePort=null"
# A label's value is a string: --set would make true a boolean, which
# the chart refuses.
proxied="$proxied --set tls.proxy.trusted[0]=$cidr --set-string networkPolicy.proxyFrom[0].podSelector.matchLabels.aries-proxy=true"
proxied="$proxied --set networkPolicy.postgres.to[0].podSelector.matchLabels.app=postgres-fixture"
# shellcheck disable=SC2086 # $proxied is flags this script made
upgrade --wait $proxied
kubectl -n "$ns" get networkpolicy "$release" >/dev/null || die "proxy mode rendered no NetworkPolicy" "read the chart's templates/networkpolicy.yaml"
kubectl -n "$ns" apply -f "$here/proxy.yaml" >/dev/null
kubectl -n "$ns" rollout status deployment/aries-proxy --timeout=300s
# (a) aries, through the proxy, signs in: its TLS is the proxy's, which it
# holds to TLS 1.3 and a hybrid group.
signedin || die "aries cannot reach ariesd through the proxy: $(tail -n 2 "$work/aries.err")" "read kubectl -n $ns logs deployment/aries-proxy, and ariesd's log"
# (b) the proxy's handshake, as an OpenSSL that offers the hybrid alone sees it.
out=$(docker run --rm --network host --entrypoint openssl "$tls_client" \
	s_client -connect "127.0.0.1:$port" -servername localhost -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 || true)
printf '%s\n' "$out" | grep -q '^Negotiated TLS1.3 group: X25519MLKEM768$' ||
	die "the proxy did not negotiate X25519MLKEM768 over TLS 1.3: $(printf '%s\n' "$out" | grep -i -e group -e protocol | head -n 3)" "read proxy.yaml's ssl_protocols"

# probe NAME LABELS SCRIPT runs SCRIPT in bash, in a pod of the pinned
# nginx image with LABELS (k=v,…), and returns its exit status.
probe() {
	kubectl -n "$ns" delete pod "$1" --ignore-not-found --wait=true >/dev/null
	kubectl -n "$ns" run "$1" --image="$tls_client" --restart=Never --labels="$2" --command -- bash -c "$3" >/dev/null
	i=0
	while :; do
		phase=$(kubectl -n "$ns" get pod "$1" -o jsonpath='{.status.phase}')
		case $phase in
		# Gone before the next step: a probe with ariesd's labels is also
		# what the Service and pod() select.
		Succeeded) kubectl -n "$ns" delete pod "$1" --wait=true >/dev/null; return 0 ;;
		Failed)
			# What it saw, for the failure that follows.
			kubectl -n "$ns" logs "$1" 2>&1 | tail -n 20 | sed "s/^/kind.sh: $1: /" >&2 || true
			kubectl -n "$ns" delete pod "$1" --wait=true >/dev/null
			return 1
			;;
		esac
		i=$((i + 1))
		if [ "$i" -ge 120 ]; then
			kubectl -n "$ns" logs "$1" 2>&1 | tail -n 20 | sed "s/^/kind.sh: $1: /" >&2 || true
			die "the probe pod $1 did not finish in 4 minutes: $phase" "read kubectl -n $ns describe pod/$1"
		fi
		sleep 2
	done
}
# connects HOST PORT, in a probe's script: up to ten tries, so that a new
# pod's address is in the policy's rules before the last one.
connects() { printf 'for i in 1 2 3 4 5 6 7 8 9 10; do timeout 3 bash -c "exec 3<>/dev/tcp/%s/%s" && exit 0; sleep 2; done; exit 1' "$1" "$2"; }
# refused HOST PORT: one try of five seconds, which must not connect.
refused() { printf 'sleep 5; if timeout 5 bash -c "exec 3<>/dev/tcp/%s/%s"; then exit 1; fi; exit 0' "$1" "$2"; }
svc=$release.$ns.svc.cluster.local
# (c) and (d): a pod without the proxy's label is kept out of ariesd's
# port, and the same pod with it is let in. The second is what shows the
# first is the policy's doing, and not a port that answers no one.
probe np-other app=np-probe "$(refused "$svc" 8080)" ||
	die "a pod that is not the proxy reached ariesd's plain HTTP port: the cluster's network plugin does not enforce the NetworkPolicy" "run kind with a network plugin that enforces NetworkPolicy; kindnet has since kind v0.24"
probe np-proxy app=np-probe,aries-proxy=true "$(connects "$svc" 8080)" ||
	die "a pod with the proxy's label could not reach ariesd's port" "read kubectl -n $ns get networkpolicy $release -o yaml"
# (e) egress: a pod with ariesd's labels reaches Postgres and DNS, and
# neither the API server nor an address outside the cluster.
as_ariesd="app.kubernetes.io/name=aries,app.kubernetes.io/instance=$release,app.kubernetes.io/component=server"
probe np-egress-pg "$as_ariesd" "$(connects "postgres.$ns.svc.cluster.local" 5432)" ||
	die "ariesd's policy does not let it reach Postgres" "read networkPolicy.postgres.to"
probe np-egress-api-control app=np-probe "$(connects kubernetes.default.svc.cluster.local 443)" ||
	die "a pod no policy selects cannot reach the API server, so the egress check below would prove nothing" "read kubectl -n $ns get networkpolicy"
probe np-egress-api "$as_ariesd" "$(refused kubernetes.default.svc.cluster.local 443)" ||
	die "ariesd's policy lets it reach the API server" "read networkPolicy.extraEgress: it must name no more than ariesd needs"
# The same address, from a pod the policy does not select, must connect,
# or the refusal below would pass on a runner with no route out.
probe np-egress-control app=np-probe "$(connects 1.1.1.1 443)" ||
	die "a pod no policy selects cannot reach 1.1.1.1:443, so the egress check below would prove nothing" "run the job where the runner reaches the internet"
probe np-egress-out "$as_ariesd" "$(refused 1.1.1.1 443)" ||
	die "ariesd's policy lets it reach an address outside the cluster" "read networkPolicy.extraEgress"
signedin || die "aries cannot reach ariesd through the proxy after the probes: $(tail -n 2 "$work/aries.err")" "read the proxy's log"
say "proxy mode: aries through the proxy with X25519MLKEM768, the policy enforced both ways"

# 8. The Collector sidecar (D2), opt-in: it scrapes ariesd's loopback
# listener and serves the figures on the pod's port 9090, to the scrapers
# the policy names alone.
# shellcheck disable=SC2086 # as above
upgrade --wait $proxied --set collector.enabled=true --set-string collector.scrapers[0].podSelector.matchLabels.aries-scraper=true
ip=$(kubectl -n "$ns" get pod -l "app.kubernetes.io/name=aries,app.kubernetes.io/instance=$release" -o jsonpath='{.items[0].status.podIP}')
# Twenty tries, each a GET of at most five seconds with Connection: close
# into a file, three seconds apart, so the whole fits the probe's four
# minutes; the Collector scrapes every 15. Each try prints the answer's
# first lines and its count of aries_ lines, so a failure shows what the
# port said.
get="exec 3<>/dev/tcp/$ip/9090 && printf 'GET /metrics HTTP/1.0\\r\\nHost: x\\r\\nConnection: close\\r\\n\\r\\n' >&3 && cat <&3"
scrape="for i in \$(seq 1 20); do timeout 5 bash -c \"$get\" >/tmp/m 2>&1; n=\$(grep -c '^aries_' /tmp/m); echo \"try \$i: \$(wc -c </tmp/m) bytes, \$n aries_ lines\"; head -n 3 /tmp/m; [ \"\$n\" -gt 0 ] && exit 0; sleep 3; done; exit 1"
probe collector-scrape app=np-probe,aries-scraper=true "$scrape" ||
	die "the Collector served no aries_ figures on $ip:9090 in twenty tries; its answers are above" "read kubectl -n $ns logs deployment/$release -c collector"
# The scrape above is this refusal's control: the same port, from a pod
# the policy names, answered.
probe collector-other app=np-probe "$(refused "$ip" 9090)" ||
	die "a pod that is no scraper reached the Collector's port" "read the policy's metrics rule"
say "the Collector: ariesd's figures on the pod's port, to the scrapers alone"
say "$release on kind: probes, control init once and its rerun, a renewal with no restart, a dump before an upgrade and a refused one, proxy mode behind its enforced NetworkPolicy, and the Collector all checked"
