#!/bin/sh
# Aries on Kubernetes for evaluation, in one command: a kind cluster of
# its own (or, with --context, a cluster you name), a throwaway Postgres,
# the chart from this checkout, and an aries signed in to it
# (docs/deploy/kubernetes.md, Evaluate it on kind; docs/design/kubernetes.md
# §11). For evaluation, never production: its Postgres is a test fixture
# that loses its data with the cluster.
#
#   up.sh [--yes] [--context NAME] [--dir DIR] [--image REF] [--key FILE]
#         [--principal NAME] [--port N] [--cluster NAME]
#
# It makes every secret inside the cluster, from a temporary directory
# of its own that it removes, and passes each on stdin, never in an argv.
# Outside the cluster it leaves DIR (0700): the test CA's certificate,
# your key if it made one, .aries.yaml, the chart's install values and
# its state. down.sh, beside it, removes what it made.
set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
chart=$(CDPATH='' cd -- "$here/../.." && pwd)
root=$(CDPATH='' cd -- "$chart/../../.." && pwd)
ns=aries
release=aries
# The kind node image, by digest; .github/workflows/kubernetes.yml's
# KIND_NODE, which scripts/kubernetes_test.go holds equal.
kind_node=kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5

yes=
context=
cluster='aries-eval'
dir=${XDG_DATA_HOME:-$HOME/.local/share}/aries/kind-eval
image=
key=
principal='admin'
port=8443

say() { printf 'up.sh: %s\n' "$*"; }
die() {
	printf 'up.sh: %s\n' "$1" >&2
	[ -z "${2:-}" ] || printf 'up.sh: fix: %s\n' "$2" >&2
	exit 1
}
usage() {
	sed -n '2,/^set -eu$/p' "$0" | sed '$d; s/^# \{0,1\}//'
	exit "${1:-0}"
}

while [ $# -gt 0 ]; do
	case $1 in
	--yes | -y) yes=1 ;;
	--context) context=${2:?--context needs a name}; shift ;;
	--dir) dir=${2:?--dir needs a directory}; shift ;;
	--image) image=${2:?--image needs REPOSITORY@sha256:DIGEST}; shift ;;
	--key) key=${2:?--key needs a private key file}; shift ;;
	--principal) principal=${2:?--principal needs a name}; shift ;;
	--port) port=${2:?--port needs a number}; shift ;;
	--cluster) cluster=${2:?--cluster needs a name}; shift ;;
	-h | --help) usage 0 ;;
	*) printf 'up.sh: unknown argument %s\n' "$1" >&2; usage 2 >&2 ;;
	esac
	shift
done

case $principal in
'' | *[!a-z0-9_-]* | [!a-z]*) die "principal $principal is not a name" "give --principal a lowercase name, such as alice" ;;
esac
case $port in
'' | *[!0-9]*) die "port $port is not a number" "give --port a free port of this machine, such as 8443" ;;
esac
case $cluster in
'' | *[!a-z0-9-]*) die "cluster $cluster is not a name" "give --cluster lowercase letters, digits and dashes" ;;
esac

# confirm QUESTION asks on the terminal, unless --yes.
confirm() {
	[ -z "$yes" ] || return 0
	[ -r /dev/tty ] || die "$1, and there is no terminal to ask on" "run it again with --yes if that is what you want"
	printf 'up.sh: %s [y/N] ' "$1" >/dev/tty
	read -r answer </dev/tty || answer=
	case $answer in
	y | Y | yes) ;;
	*) die "stopped: nothing changed in the cluster" "" ;;
	esac
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "$1 is not on PATH" "$2"
}
need kubectl "install kubectl (https://kubernetes.io/docs/tasks/tools/)"
need helm "install helm 3.15 or later (https://helm.sh/docs/intro/install/)"
need openssl "install OpenSSL 3"
case $(openssl version) in
'OpenSSL 3.'*) ;;
*) die "openssl is $(openssl version), not OpenSSL 3, which the test CA's P-384 certificates are made with" "install OpenSSL 3 and put it first on PATH" ;;
esac
need ssh-keygen "install OpenSSH's client"
if [ -z "$context" ]; then
	need kind "install kind (https://kind.sigs.k8s.io/docs/user/quick-start/#installation), or name a cluster of yours with --context"
	need docker "install and start Docker, which kind runs the cluster in"
	docker info >/dev/null 2>&1 || die "docker is not running" "start Docker, then run up.sh again"
fi
if [ -n "$image" ]; then
	case $image in
	*@sha256:????????????????????????????????????????????????????????????????) ;;
	*) die "--image $image is not pinned by digest" "give --image as REPOSITORY@sha256:DIGEST; the chart takes an image by digest alone" ;;
	esac
elif [ -n "$context" ]; then
	die "--context needs --image: a cluster not made here cannot load an image built here" "push the ariesd image to a registry the cluster pulls from, and give --image REPOSITORY@sha256:DIGEST"
else
	need docker "install Docker, to build the ariesd image"
fi
aries=$(command -v aries 2>/dev/null || true)
if [ -z "$aries" ]; then
	need go "install aries (https://github.com/ariesworx/aries#install), or Go, to build it from this checkout"
fi

# DIR holds what is not secret, and your key. A DIR with a state file is
# an evaluation already up.
# An existing DIR is taken only empty, or holding nothing but the key a
# down.sh --keep left: up.sh never writes into, or down.sh removes, a
# directory of yours.
umask 077
[ ! -e "$dir/state" ] || die "$dir holds an evaluation already ($dir/state)" "remove it with $here/down.sh --dir $dir, then run up.sh again"
if [ -e "$dir" ]; then
	[ -d "$dir" ] || die "$dir is not a directory" "give --dir a new directory"
	# Empty, it is yours and stays; holding only the key, it is what
	# down.sh --keep left of one up.sh made.
	dir_made=0
	for f in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
		[ -e "$f" ] || continue
		case ${f##*/} in
		"$principal.key" | "$principal.key.pub") dir_made=1 ;;
		*) die "$dir is not empty, and up.sh did not make it" "give --dir a new or empty directory; up.sh and down.sh write and remove files there" ;;
		esac
	done
else
	mkdir -p "$dir"
	dir_made=1
fi
chmod 0700 "$dir"
dir=$(CDPATH='' cd -- "$dir" && pwd)
work=$(mktemp -d)
pf=
cleanup() {
	[ -z "$pf" ] || kill "$pf" 2>/dev/null || true
	rm -rf "$work"
	# A DIR up.sh made and left empty, by a refusal before it wrote its
	# state, goes, so that the next run makes it again as its own.
	if [ "$dir_made" = 1 ] && [ ! -e "$dir/state" ]; then
		rmdir "$dir" 2>/dev/null || true
	fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# 1. The cluster.
if [ -n "$context" ]; then
	kubectl config get-contexts -o name | grep -qx -- "$context" ||
		die "no kubectl context $context" "name one of kubectl config get-contexts -o name"
	kubectl() { command kubectl --context "$context" "$@"; }
	helm() { command helm --kube-context "$context" "$@"; }
	# Nothing of another's is overwritten, and so nothing of another's is
	# what down.sh removes: a release of this name, or any object up.sh
	# makes, is refused before anything is written.
	if helm status "$release" -n "$ns" >/dev/null 2>&1; then
		die "context $context has a release $release in namespace $ns already" "remove it (helm uninstall $release -n $ns --kube-context $context), or evaluate in a cluster of its own, without --context"
	fi
	if kubectl get namespace "$ns" >/dev/null 2>&1; then
		taken=$(kubectl -n "$ns" get secret/aries-dsn secret/aries-tls secret/aries-stand-in secret/aries-postgres-ca \
			secret/postgres-fixture secret/postgres-fixture-tls configmap/aries-authorized-keys configmap/postgres-fixture-init \
			pvc/aries-dumps pvc/postgres-fixture-data deployment/postgres-fixture service/postgres -o name --ignore-not-found 2>/dev/null) ||
			die "cannot read namespace $ns in context $context" "check that your kubectl context may read it"
		[ -z "$taken" ] || die "namespace $ns in context $context already holds what up.sh makes: $(printf '%s' "$taken" | tr '\n' ' ')" "remove them, or evaluate in a cluster of its own, without --context"
		confirm "context $context already has a namespace $ns: add Aries's evaluation to it (down.sh then removes only what up.sh made)?"
	else
		confirm "install Aries for evaluation into the cluster of context $context, namespace $ns?"
	fi
	printf 'kind=context\ncontext=%s\n' "$context" >"$dir/state"
else
	clusters=$(kind get clusters) || die "kind get clusters failed" "read kind's error above: Docker must be running and reachable"
	if printf '%s\n' "$clusters" | grep -qx -- "$cluster"; then
		die "a kind cluster $cluster exists already, and up.sh did not make it for $dir" "delete it (kind delete cluster --name $cluster), or give up.sh --cluster another name"
	fi
	cat >"$work/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 30443
        hostPort: $port
        listenAddress: "127.0.0.1"
        protocol: TCP
EOF
	say "making the kind cluster $cluster"
	printf 'kind=kind\ncluster=%s\n' "$cluster" >"$dir/state"
	# The cluster's admin credential stays in the temporary directory: kind
	# get kubeconfig gives it again when you want it.
	kind create cluster --name "$cluster" --image "$kind_node" --config "$work/kind.yaml" --kubeconfig "$work/kubeconfig" --wait 180s
	KUBECONFIG=$work/kubeconfig
	export KUBECONFIG
fi
printf 'namespace=%s\nrelease=%s\ndir_made=%s\n' "$ns" "$release" "$dir_made" >>"$dir/state"
# What up.sh prints for you to run names the cluster's context always, so
# that it never reaches whatever context is current. A kind cluster's is
# kind-NAME, in your kubeconfig once you run kind export kubeconfig: up.sh
# keeps no credential of the cluster's itself.
if [ -n "$context" ]; then
	uctx=$context
	uprep=
else
	uctx=kind-$cluster
	uprep="kind export kubeconfig --name $cluster   # once: adds the context $uctx to your kubeconfig"
fi
ukubectl="kubectl --context $uctx -n $ns"
# The namespace is up.sh's only if up.sh is what made it: down.sh deletes
# it whole then, and otherwise only what up.sh made in it.
if kubectl get namespace "$ns" >/dev/null 2>&1; then
	ns_made=0
else
	kubectl create namespace "$ns"
	ns_made=1
fi
printf 'namespace_made=%s\n' "$ns_made" >>"$dir/state"

# secret TYPE NAME KEY=FILE... applies a Secret from files, on stdin.
secret() {
	type=$1
	name=$2
	shift 2
	manifest=$work/secret.yaml
	printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n  namespace: %s\ntype: %s\ndata:\n' "$name" "$ns" "$type" >"$manifest"
	for kv in "$@"; do
		b64=$(base64 <"${kv#*=}" | tr -d '\n')
		[ -n "$b64" ] || die "${kv#*=} is empty" "check the step that makes it"
		printf '  %s: %s\n' "${kv%%=*}" "$b64" >>"$manifest"
	done
	# Server-side, so that the data is not copied into the object's
	# last-applied-configuration annotation too.
	kubectl apply --server-side -f - <"$manifest" >/dev/null
	rm -f "$manifest"
	say "made the Secret $name"
}

# cert NAME CN SAN... makes a P-384 key and a certificate for it, signed
# by the test CA, in the temporary directory.
cert() {
	name=$1
	cn=$2
	shift 2
	sans=
	for s in "$@"; do sans=${sans:+$sans,}DNS:$s; done
	printf 'subjectAltName=%s\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\n' "$sans" >"$work/$name.ext"
	openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -subj "/CN=$cn" \
		-keyout "$work/$name.key" -out "$work/$name.csr" 2>/dev/null
	openssl x509 -req -in "$work/$name.csr" -CA "$dir/ca.crt" -CAkey "$work/ca.key" -days 30 -sha384 \
		-extfile "$work/$name.ext" -out "$work/$name.crt" 2>/dev/null
}

# 2 and 3. A test CA, P-384 (PQ-0), whose key never leaves the temporary
# directory; the server's certificate and Postgres's; the passwords; the
# stand-in key (D15).
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -nodes -days 30 -sha384 \
	-subj '/CN=Aries evaluation CA' \
	-addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign,cRLSign \
	-keyout "$work/ca.key" -out "$dir/ca.crt" 2>/dev/null
chmod 0644 "$dir/ca.crt"
cert server localhost localhost
cert postgres postgres "postgres.$ns.svc.cluster.local" "postgres.$ns.svc" postgres
# No newline: the DSN is built from the file whole.
openssl rand -hex 24 | tr -d '\n' >"$work/superuser"
openssl rand -hex 24 | tr -d '\n' >"$work/aries"
printf 'postgres://aries:%s@postgres.%s.svc.cluster.local:5432/aries?sslmode=verify-full&sslrootcert=/etc/aries-pg/ca.crt' \
	"$(cat "$work/aries")" "$ns" >"$work/dsn"
openssl rand -hex 32 >"$work/principals.key"

secret Opaque postgres-fixture "superuser=$work/superuser" "aries=$work/aries"
secret kubernetes.io/tls postgres-fixture-tls "tls.crt=$work/postgres.crt" "tls.key=$work/postgres.key"
secret Opaque aries-postgres-ca "ca.crt=$dir/ca.crt"
secret Opaque aries-dsn "dsn=$work/dsn"
secret Opaque aries-stand-in "principals.key=$work/principals.key"
secret kubernetes.io/tls aries-tls "tls.crt=$work/server.crt" "tls.key=$work/server.key"

# 4. Your key, and the first admin.
if [ -z "$key" ]; then
	key=$dir/$principal.key
	if [ -e "$key" ]; then
		say "using your key $key, which an earlier evaluation made"
	else
		ssh-keygen -q -t ecdsa -b 384 -N '' -C "$principal" -f "$key"
		say "made your key $key (P-384)"
	fi
	printf 'key=%s.key\n' "$principal" >>"$dir/state"
fi
[ -r "$key" ] || die "cannot read the key $key" "give --key a private key file you can read"
# Absolute, so that what is printed below works from DIR too.
case $key in
/*) ;;
*) key=$(CDPATH='' cd -- "$(dirname -- "$key")" && pwd)/${key##*/} ;;
esac
pub=$(ssh-keygen -y -f "$key") || die "cannot read the public half of $key" "give --key an unencrypted P-384 private key (ssh-keygen -t ecdsa -b 384)"
case $pub in
ecdsa-sha2-nistp384\ *) ;;
*) die "the key $key is not P-384" "make one with ssh-keygen -t ecdsa -b 384, or leave --key out and up.sh makes one" ;;
esac
printf 'restrict,command="/usr/local/bin/ariesd stdio --principal %s" %s\n' "$principal" "$(printf '%s' "$pub" | cut -d' ' -f1,2)" >"$work/authorized_keys"
kubectl -n "$ns" create configmap aries-authorized-keys --from-file=authorized_keys=/dev/stdin --dry-run=client -o yaml <"$work/authorized_keys" |
	kubectl apply -f - >/dev/null

# 2. The Postgres fixture.
say "starting the throwaway Postgres (a test fixture, lost with the cluster)"
kubectl -n "$ns" apply -f - <"$here/postgres.yaml" >/dev/null
kubectl -n "$ns" rollout status deployment/postgres-fixture --timeout=300s

# 5. The dump's claim (D5), on the cluster's default storage class.
kubectl -n "$ns" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: aries-dumps
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 1Gi
EOF

# 6. The image: given, or built from this checkout and loaded into the
# node, and named there by the digest containerd gave it.
pull=IfNotPresent
if [ -z "$image" ]; then
	local_image=ariesd-eval:dev
	say "building the ariesd image from $root"
	docker build -q -f "$root/deploy/docker/ariesd.Dockerfile" --build-arg VERSION=eval \
		--build-arg "REVISION=$(git -C "$root" rev-parse HEAD 2>/dev/null || echo unknown)" -t "$local_image" "$root" >/dev/null
	kind load docker-image "$local_image" --name "$cluster"
	node=$cluster-control-plane
	ref=docker.io/library/$local_image
	repository=${ref%:*}
	digest=$(docker exec "$node" ctr -n k8s.io images ls | awk -v ref="$ref" '$1 == ref { print $3 }')
	case $digest in
	sha256:*) ;;
	*) die "no digest for $ref in the node's images" "check that kind load docker-image loaded $local_image" ;;
	esac
	# kubelet resolves REPOSITORY@DIGEST through the CRI's references, and
	# a loaded image has a tag there and no digest: give it one.
	docker exec "$node" crictl inspecti "$repository@$digest" >/dev/null 2>&1 ||
		docker exec "$node" ctr -n k8s.io images tag "$ref" "$repository@$digest" >/dev/null
	docker exec "$node" crictl inspecti "$repository@$digest" >/dev/null ||
		die "the node's CRI does not resolve $repository@$digest" "read crictl images --digests on $node"
	image=$repository@$digest
	pull=Never
fi

# The install's own values, which are no secret, kept for helm upgrade.
if [ -r /proc/sys/kernel/random/uuid ]; then
	project=$(cat /proc/sys/kernel/random/uuid)
else
	h=$(openssl rand -hex 16)
	project=$(printf '%s-%s-4%s-8%s-%s' "$(echo "$h" | cut -c1-8)" "$(echo "$h" | cut -c9-12)" "$(echo "$h" | cut -c14-16)" "$(echo "$h" | cut -c18-20)" "$(echo "$h" | cut -c21-32)")
fi
{
	printf '# Written by up.sh: the install values that are not in examples/kind/values.yaml.\n'
	printf 'image:\n  repository: %s\n  digest: %s\n  pullPolicy: %s\n' "${image%@*}" "${image#*@}" "$pull"
	printf 'project:\n  id: %s\n' "$project"
	printf 'admins: [%s]\n' "$principal"
	printf 'publicUrls: ["https://localhost:%s"]\n' "$port"
	if [ -n "$context" ]; then
		printf 'service:\n  type: ClusterIP\n  nodePort: null\n'
	fi
} >"$dir/install.yaml"
chmod 0644 "$dir/install.yaml"

# 7. The chart, with control init as its pre-install hook (D13).
say "installing the chart: control init runs first, then ariesd"
helm install "$release" "$chart" -n "$ns" -f "$here/values.yaml" -f "$dir/install.yaml" --wait --timeout 10m ||
	die "helm install did not finish" "read the control init Job's log ($ukubectl logs job/$release-control-init --all-containers) and ariesd's ($ukubectl logs deployment/$release -c ariesd)${uprep:+, after $uprep}; then '$here/down.sh' --dir '$dir'"
kubectl -n "$ns" logs "job/$release-control-init" -c control-init | sed 's/^/control init: /'

# aries, signed in: .aries.yaml names the server, its CA and your key,
# each by a path relative to DIR, as aries takes them (a committed file
# may name only what is inside its repository). A key of yours elsewhere
# is named by ARIES_KEY_FILE instead.
if [ "$key" = "$dir/$principal.key" ]; then
	keyline="key: $principal.key"
	keyenv=
else
	keyline=
	keyenv="ARIES_KEY_FILE='$key' "
	ARIES_KEY_FILE=$key
	export ARIES_KEY_FILE
fi
cat >"$dir/.aries.yaml" <<EOF
# Written by up.sh, for an evaluation on Kubernetes.
project: $project
server:
  url: https://localhost:$port
  ca: ca.crt
$keyline
EOF
chmod 0644 "$dir/.aries.yaml"
if [ -z "$aries" ]; then
	say "building aries from $root"
	mkdir -p "$dir/bin"
	go -C "$root" build -o "$dir/bin/aries" ./cmd/aries
	aries=$dir/bin/aries
fi
if [ -n "$context" ]; then
	kubectl -n "$ns" port-forward "service/$release" "$port:443" >/dev/null 2>&1 &
	pf=$!
fi
i=0
until "$aries" -C "$dir" ready >/dev/null 2>"$work/aries.err"; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || die "aries cannot reach the server: $(tail -n 2 "$work/aries.err")" "run $aries -C $dir doctor, which says which step fails"
	sleep 2
done
say "aries reaches the server and signs in as $principal"

if [ -n "$context" ]; then
	reach="$ukubectl port-forward service/$release $port:443   # in a terminal of its own"
	where="the cluster of context $context, namespace $ns"
	[ "$ns_made" = 1 ] || where="$where (which was there already: only what is named here is up.sh's)"
else
	reach="nothing to run: kind maps the server to 127.0.0.1:$port"
	where="the kind cluster $cluster"
fi
# The upgrade waits as long as the dump may take (upgradeDump's deadline,
# an hour) and a little more: helm gives its hooks --timeout, 5m by default.
upgrade="helm upgrade $release '$chart' --kube-context $uctx -n $ns -f '$here/values.yaml' -f '$dir/install.yaml' --wait --timeout 65m"
cat <<EOF

Aries is up on Kubernetes, for evaluation, not production.
  server     https://localhost:$port ($reach)
  project    $project
  you        $principal, the server's admin, with the key $key

What up.sh made:
  in $where:
    the namespace $ns, the release $release (ariesd, and its control init Job),
    the throwaway Postgres postgres-fixture (a test fixture: its data,
    on the claim postgres-fixture-data, is lost with the cluster or
    down.sh), the claim aries-dumps for the dumps taken
    before an upgrade, the Secrets aries-dsn, aries-tls, aries-stand-in,
    aries-postgres-ca, postgres-fixture and postgres-fixture-tls, and the
    ConfigMap aries-authorized-keys
  in $dir:
    ca.crt (the test CA; its key is gone), .aries.yaml, install.yaml, state$( [ "$key" != "$dir/$principal.key" ] || printf ', your key %s.key' "$principal")

Use it:
  cd '$dir'
  $keyenv'$aries' ready
  $keyenv'$aries' create "Try aries" -t task
  # For a project of yours, copy .aries.yaml and ca.crt to its top, then:
  '$aries' setup claude-code --write

kubectl and helm, each naming the cluster's context:
${uprep:+  $uprep
}  $ukubectl get pods

Upgrade it (a dump to aries-dumps first, if the new ariesd migrates):
  $upgrade

Remove it:
  '$here/down.sh' --dir '$dir'
EOF
