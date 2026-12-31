#!/bin/sh
# The chart's install on kind, as .github/workflows/kubernetes.yml runs it:
# a cluster of its own, the throwaway Postgres fixture (postgres.yaml),
# the Secrets the chart names, the chart from the checkout with the image
# the job built, `ariesd control init` as a Job (the chart's own hook is
# a later part, docs/design/kubernetes.md D13), and a wait until the pod
# is ready by its exec probes. A test, never a recommended setup.
#
# Needs kind, helm and docker on PATH; kubectl is the node's own. The
# image, ARIES_IMAGE (default ariesd-kind:ci), is built and on docker
# already; KIND_NODE names the node image by digest. Every generated
# secret is passed on stdin, never in an argv.
set -eu

cluster=${ARIES_KIND_CLUSTER:-aries-ci}
image=${ARIES_IMAGE:-ariesd-kind:ci}
ns=aries
release=aries
here=$(cd "$(dirname "$0")" && pwd)
chart=$here/../aries
node=$cluster-control-plane
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
chmod 0700 "$work"

die() {
	printf 'kind.sh: %s\n' "$1" >&2
	[ -n "${2:-}" ] && printf 'kind.sh: fix: %s\n' "$2" >&2
	exit 1
}

for tool in kind helm docker openssl ssh-keygen; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH" "install it, as kubernetes.yml does"
done
case ${KIND_NODE:-} in
kindest/node:*@sha256:????????????????????????????????????????????????????????????????) ;;
*) die "KIND_NODE is not a kindest/node image pinned by digest" "set it to the image kind's release notes name, with its @sha256 digest" ;;
esac

# kubectl is the control plane's own, as root on the node.
kubectl() { docker exec -i "$node" kubectl --kubeconfig /etc/kubernetes/admin.conf "$@"; }

# secret TYPE NAME KEY=FILE... applies a Secret from files, by stdin.
# The manifest is built into a file first, each file's base64 checked
# under set -e, so that a file that cannot be read stops the script
# rather than applying a Secret without it.
secret() {
	type=$1
	name=$2
	shift 2
	manifest=$work/secret.yaml
	printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n  namespace: %s\ntype: %s\ndata:\n' "$name" "$ns" "$type" >"$manifest"
	for kv in "$@"; do
		b64=$(base64 -w0 "${kv#*=}")
		[ -n "$b64" ] || die "${kv#*=} is empty" "check the step that makes it"
		printf '  %s: %s\n' "${kv%%=*}" "$b64" >>"$manifest"
	done
	kubectl apply -f - <"$manifest"
	rm -f "$manifest"
}

kind create cluster --name "$cluster" --image "$KIND_NODE" --wait 120s
kind get kubeconfig --name "$cluster" >"$work/kubeconfig"
KUBECONFIG=$work/kubeconfig
export KUBECONFIG
kubectl create namespace "$ns"

# The image, loaded into the node, and named by the digest containerd
# gave it: the chart takes an image by digest alone.
kind load docker-image "$image" --name "$cluster"
case $image in
*/*) ref=docker.io/$image ;;
*) ref=docker.io/library/$image ;;
esac
repository=${ref%:*}
digest=$(docker exec "$node" ctr -n k8s.io images ls | awk -v ref="$ref" '$1 == ref { print $3 }')
case $digest in
sha256:*) ;;
*) die "no digest for $ref in the node's images" "check that kind load docker-image loaded $image" ;;
esac
# kubelet resolves REPOSITORY@DIGEST through the CRI's own references,
# and a loaded image has a tag there and no digest: give it one, the
# manifest's, and check that the CRI now resolves it.
if ! docker exec "$node" crictl inspecti "$repository@$digest" >/dev/null 2>&1; then
	docker exec "$node" ctr -n k8s.io images tag "$ref" "$repository@$digest" ||
		die "could not tag $ref as $repository@$digest in the node" "read the ctr error above"
fi
docker exec "$node" crictl inspecti "$repository@$digest" >/dev/null ||
	die "the node's CRI does not resolve $repository@$digest" "read crictl images --digests on $node"

# The fixture's passwords, the DSN, the stand-in key (D15) and a test
# certificate, P-384 as PQ-0 sets it.
umask 077
# No newline: the Secret takes a file whole, and the role's password
# would end in one that the DSN, built by $(cat), does not.
openssl rand -hex 24 | tr -d '\n' >"$work/superuser"
openssl rand -hex 24 | tr -d '\n' >"$work/aries"
printf 'postgres://aries:%s@postgres.%s.svc.cluster.local:5432/aries?sslmode=disable' "$(cat "$work/aries")" "$ns" >"$work/dsn"
openssl rand -hex 32 >"$work/principals.key"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -days 2 \
	-subj /CN=aries.example.com -addext subjectAltName=DNS:aries.example.com \
	-keyout "$work/tls.key" -out "$work/tls.crt" 2>/dev/null
ssh-keygen -q -t ecdsa -b 384 -N '' -C alice -f "$work/alice"
printf 'restrict,command="/usr/local/bin/ariesd stdio --principal alice" %s\n' "$(cut -d' ' -f1,2 "$work/alice.pub")" >"$work/authorized_keys"

secret Opaque postgres-fixture "superuser=$work/superuser" "aries=$work/aries"
secret Opaque aries-dsn "dsn=$work/dsn"
secret Opaque aries-stand-in "principals.key=$work/principals.key"
secret kubernetes.io/tls aries-tls "tls.crt=$work/tls.crt" "tls.key=$work/tls.key"
kubectl -n "$ns" create configmap aries-authorized-keys --from-file=authorized_keys=/dev/stdin <"$work/authorized_keys"

kubectl -n "$ns" apply -f - <"$here/postgres.yaml"
kubectl -n "$ns" rollout status deployment/postgres-fixture --timeout=180s

helm lint "$chart" -f "$here/values.yaml" --set "image.repository=$repository" --set "image.digest=$digest"
helm template "$release" "$chart" -n "$ns" -f "$here/values.yaml" \
	--set "image.repository=$repository" --set "image.digest=$digest" >"$work/rendered.yaml"
# Installed without --wait: a server of many projects starts only once
# control init has made the control store, which the Job below does
# with the chart's own config.
helm install "$release" "$chart" -n "$ns" -f "$here/values.yaml" \
	--set "image.repository=$repository" --set "image.digest=$digest"

kubectl -n "$ns" apply -f - <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: aries-control-init
spec:
  backoffLimit: 4
  template:
    spec:
      restartPolicy: OnFailure
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      initContainers:
        - name: secrets
          image: $repository@$digest
          imagePullPolicy: Never
          args: [secrets, copy, --to, /run/pod/secrets, /run/secrets/aries/tls/tls.crt, /run/secrets/aries/tls/tls.key, /run/secrets/aries/stand-in/principals.key]
          securityContext: &sc
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
          volumeMounts:
            - {name: run, mountPath: /run/pod}
            - {name: tls, mountPath: /run/secrets/aries/tls, readOnly: true}
            - {name: stand-in, mountPath: /run/secrets/aries/stand-in, readOnly: true}
      containers:
        - name: control-init
          image: $repository@$digest
          imagePullPolicy: Never
          args: [control, init, --name, ci, --config, /etc/aries/ariesd.yaml, --authorized-keys, /etc/aries-keys/authorized_keys]
          env:
            - name: ARIESD_DSN
              valueFrom: {secretKeyRef: {name: aries-dsn, key: dsn}}
            - name: ARIESD_PROJECT
              value: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f
          securityContext: *sc
          volumeMounts:
            - {name: config, mountPath: /etc/aries, readOnly: true}
            - {name: keys, mountPath: /etc/aries-keys, readOnly: true}
            - {name: run, mountPath: /run/pod}
      volumes:
        - {name: config, configMap: {name: $release}}
        - {name: keys, configMap: {name: aries-authorized-keys}}
        - {name: run, emptyDir: {medium: Memory}}
        - {name: tls, secret: {secretName: aries-tls, defaultMode: 0440}}
        - {name: stand-in, secret: {secretName: aries-stand-in, defaultMode: 0440}}
EOF
if ! kubectl -n "$ns" wait --for=condition=complete job/aries-control-init --timeout=180s; then
	kubectl -n "$ns" describe pods -l job-name=aries-control-init | tail -n 40 || true
	kubectl -n "$ns" logs -l job-name=aries-control-init --all-containers --prefix --tail=80 || true
	die "control init did not complete within 180s" "read its log above"
fi
kubectl -n "$ns" logs job/aries-control-init -c control-init

# The pod has been restarting while it waited; start it again now, so
# its back-off does not hold the wait.
kubectl -n "$ns" delete pod -l app.kubernetes.io/instance="$release" --wait=false
kubectl -n "$ns" rollout status deployment/"$release" --timeout=300s
kubectl -n "$ns" wait --for=condition=Ready pod -l app.kubernetes.io/instance="$release" --timeout=300s

pod=$(kubectl -n "$ns" get pod -l app.kubernetes.io/instance="$release" -o jsonpath='{.items[0].metadata.name}')
# The probes as kubelet runs them, and the daemon's own report.
kubectl -n "$ns" exec "$pod" -c ariesd -- /usr/local/bin/ariesd probe live --config /etc/aries/ariesd.yaml
kubectl -n "$ns" exec "$pod" -c ariesd -- /usr/local/bin/ariesd probe ready --config /etc/aries/ariesd.yaml
kubectl -n "$ns" exec "$pod" -c ariesd -- /usr/local/bin/ariesd status --config /etc/aries/ariesd.yaml

# A renewal: a new certificate in the Secret reaches the copies by the
# sidecar, once kubelet has updated the volume, with no restart. The
# sidecar's start writes no pass beside the init copy's same files, so
# its log may hold no copied line yet: count them before, and wait for
# one more.
copied() {
	kubectl -n "$ns" logs "$pod" -c secrets-watch | grep -c 'copied /run/pod/secrets/tls.key' || true
}
n0=$(copied)
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -days 2 \
	-subj /CN=aries.example.com -addext subjectAltName=DNS:aries.example.com \
	-keyout "$work/tls.key" -out "$work/tls.crt" 2>/dev/null
secret kubernetes.io/tls aries-tls "tls.crt=$work/tls.crt" "tls.key=$work/tls.key"
renewed=
i=0
while [ "$i" -lt 60 ]; do
	n=$(copied)
	if [ "$n" -gt "$n0" ]; then
		renewed=1
		break
	fi
	sleep 5
	i=$((i + 1))
done
[ -n "$renewed" ] || die "the sidecar did not copy the renewed certificate within 5 minutes" "read kubectl logs $pod -c secrets-watch"

# A TLS handshake through the Service, from the runner: the node's
# kubectl forwards a port on the node's address, and the certificate
# served must be the renewed one.
docker exec -d "$node" kubectl --kubeconfig /etc/kubernetes/admin.conf -n "$ns" \
	port-forward --address 0.0.0.0 service/"$release" 8443:443
addr=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$node")
want=$(openssl x509 -in "$work/tls.crt" -noout -fingerprint -sha256)
# The handshake is made by an OpenSSL that offers X25519MLKEM768, so that
# it works whether ariesd's key_exchange is any or hybrid: the nginx
# image deploy/docker pins (scripts/kubernetes_test.go holds the two
# equal), whose OpenSSL is 3.5. The runner's 3.0 offers no ML-KEM.
tls_client=nginx:1.31.10@sha256:a786635fd3c7b9a57ea089ab1c0713e510f3b548b65fe699ce3d59e4a926b37e
docker pull -q "$tls_client" >/dev/null
got=
i=0
while [ "$i" -lt 30 ]; do
	got=$(docker run --rm --network host --entrypoint openssl "$tls_client" \
		s_client -connect "$addr:8443" -servername aries.example.com -tls1_3 </dev/null 2>/dev/null |
		openssl x509 -noout -fingerprint -sha256 2>/dev/null || true)
	[ "$got" = "$want" ] && break
	sleep 2
	i=$((i + 1))
done
[ "$got" = "$want" ] || die "ariesd serves ${got:-no certificate}, not the renewed one ($want)" "read ariesd's log for tls.cert_reload_failed"
kubectl -n "$ns" logs "$pod" -c ariesd | grep -q 'tls.cert_reloaded' ||
	die "ariesd served the renewed certificate without logging tls.cert_reloaded" "read its log"
if kubectl -n "$ns" logs "$pod" -c ariesd | grep -q 'tls.cert_reload_failed'; then
	die "ariesd logged tls.cert_reload_failed during the renewal" "read its log: the copies were read as a mixed pair"
fi
restarts=$(kubectl -n "$ns" get pod "$pod" -o jsonpath='{.status.containerStatuses[?(@.name=="ariesd")].restartCount}')
[ "$restarts" = 0 ] || die "ariesd restarted $restarts times during the run" "read its log"
kubectl -n "$ns" exec "$pod" -c ariesd -- /usr/local/bin/ariesd probe ready --config /etc/aries/ariesd.yaml
docker exec "$node" pkill -f 'kubectl.*port-forward' || true
printf 'kind.sh: %s is ready in %s on kind, and serves a renewed certificate with no restart\n' "$release" "$cluster"
