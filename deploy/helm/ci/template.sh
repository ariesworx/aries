#!/bin/sh
# The chart's renders and refusals, with helm template alone: no cluster.
# .github/workflows/kubernetes.yml runs it before up.sh; so can anyone with
# helm on PATH. A test, never a recommended setup.
#
#   template.sh      needs helm on PATH (or HELM naming one)
#
# Each case renders the chart with the kind example's values and some
# more, and checks what is rendered, or that it is refused with the fix
# named.
set -eu
# The flags below carry [0], which an unquoted expansion would glob.
set -f

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
chart=$(CDPATH='' cd -- "$here/../aries" && pwd)
helm=${HELM:-helm}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

base="-f $chart/examples/kind/values.yaml --set image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000 --set project.id=00000000-0000-4000-8000-000000000000"
# Proxy mode's values, less the ones a case leaves out: the pod network's
# CIDR, the proxy's peers, Postgres's peers, and no TLS settings of
# ariesd's own (kind's values set min_version).
proxy="--set tls.mode=proxy --set config.https=null --set service.type=ClusterIP --set service.nodePort=null"
trusted="--set tls.proxy.trusted[0]=10.244.0.0/16"
from="--set networkPolicy.proxyFrom[0].podSelector.matchLabels.app=proxy"
pg="--set networkPolicy.postgres.to[0].podSelector.matchLabels.app=postgres-fixture"

fail() {
	printf 'template.sh: FAIL %s: %s\n' "$1" "$2" >&2
	fails=$((fails + 1))
}

# render NAME ARGS... renders into $work/NAME.yaml, failing the case if helm refuses.
render() {
	name=$1
	shift
	# shellcheck disable=SC2086 # $base is flags with paths this script made
	if ! "$helm" template aries "$chart" $base "$@" >"$work/$name.yaml" 2>"$work/$name.err"; then
		fail "$name" "refused: $(tail -n 3 "$work/$name.err")"
		return 1
	fi
}

# has NAME PATTERN and hasnt NAME PATTERN check a render's output.
has() { grep -q -e "$2" "$work/$1.yaml" || fail "$1" "rendered no line matching $2"; }
hasnt() { if grep -q -e "$2" "$work/$1.yaml"; then fail "$1" "rendered a line matching $2"; fi; }

# refused NAME WANT ARGS... checks that helm refuses, with WANT in its error.
refused() {
	name=$1
	want=$2
	shift 2
	# shellcheck disable=SC2086 # as in render
	if "$helm" template aries "$chart" $base "$@" >/dev/null 2>"$work/$name.err"; then
		fail "$name" "rendered; want a refusal naming $want"
	elif ! grep -q -e "$want" "$work/$name.err"; then
		fail "$name" "refused without naming $want: $(tail -n 2 "$work/$name.err")"
	fi
}

# files mode, as up.sh installs it: no NetworkPolicy, no Ingress, no
# Collector; the TLS pair copied and watched.
# shellcheck disable=SC2086 # each is flags
{
	if render files; then
		hasnt files 'kind: NetworkPolicy'
		hasnt files 'kind: Ingress'
		hasnt files 'name: collector'
		has files 'name: secrets-watch'
		has files '/run/secrets/aries/tls/tls.key'
		has files 'containerPort: 8443'
	fi

	# files with the policy on: ingress from anyone to 8443, egress to DNS and Postgres.
	if render files-policy --set networkPolicy.enabled=true $pg; then
		has files-policy 'kind: NetworkPolicy'
		has files-policy 'port: https'
		has files-policy 'k8s-app: kube-dns'
		has files-policy 'app: postgres-fixture'
	fi
	refused files-policy-no-pg 'networkPolicy.postgres.to is required' --set networkPolicy.enabled=true

	# proxy mode: plain HTTP on 8080 to the trusted CIDR, behind the policy.
	if render proxy $proxy $trusted $from $pg; then
		has proxy 'kind: NetworkPolicy'
		has proxy 'app: proxy'
		has proxy 'port: http$'
		has proxy 'containerPort: 8080'
		has proxy 'mode: proxy'
		has proxy '10.244.0.0/16'
		has proxy 'listen: :8080'
		hasnt proxy 'name: secrets-watch'
		hasnt proxy '/run/secrets/aries/tls/'
		hasnt proxy 'min_version'
		hasnt proxy 'key_exchange'
	fi
	refused proxy-no-trusted 'tls.proxy.trusted is required' $proxy $from $pg
	refused proxy-no-from 'networkPolicy.proxyFrom is required' $proxy $trusted $pg
	refused proxy-no-pg 'networkPolicy.postgres.to is required' $proxy $trusted $from
	# kind's values set min_version 1.3, which proxy mode refuses unless
	# config.https goes.
	keep="--set tls.mode=proxy --set service.type=ClusterIP --set service.nodePort=null"
	refused proxy-min-version 'config.https.tls.min_version cannot apply with tls.mode proxy' $keep $trusted $from $pg
	refused proxy-kex 'config.https.tls.key_exchange cannot apply' $keep $trusted $from $pg --set config.https.tls.min_version=null --set config.https.tls.key_exchange=hybrid
	# A label's value that --set reads as a boolean or a number is refused
	# with its fix, before the API server refuses the policy with none;
	# given as a string, it renders quoted.
	refused proxy-label-bool 'networkPolicy.proxyFrom\[0\].podSelector.matchLabels.aries-proxy is true, a bool, not a string' $proxy $trusted $pg --set networkPolicy.proxyFrom[0].podSelector.matchLabels.aries-proxy=true
	refused scraper-label-int 'collector.scrapers\[0\].namespaceSelector.matchLabels.tier is 1, a int64' --set collector.enabled=true --set collector.scrapers[0].namespaceSelector.matchLabels.tier=1
	if render proxy-label-string $proxy $trusted $pg --set-string networkPolicy.proxyFrom[0].podSelector.matchLabels.aries-proxy=true; then
		has proxy-label-string 'aries-proxy: "true"'
	fi
	# A proxy peer that admits a whole namespace, the cluster or every
	# address would make the "enforced" policy open the plain port to all.
	refused proxy-from-any-ns 'networkPolicy.proxyFrom\[0\] selects a whole namespace' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"namespaceSelector":{}}]'
	refused proxy-from-any-pod 'networkPolicy.proxyFrom\[0\] selects a whole namespace' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"podSelector":{}}]'
	refused proxy-from-v4-all 'ipBlock.cidr 0.0.0.0/0 is wider than /8' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"0.0.0.0/0"}}]'
	refused proxy-from-v6-all 'ipBlock.cidr ::/0 is wider than /16' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"::/0"}}]'
	refused proxy-from-v4-00 'ipBlock.cidr 0.0.0.0/00 is wider than /8' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"0.0.0.0/00"}}]'
	refused proxy-from-v4-halves 'networkPolicy.proxyFrom\[1\].ipBlock.cidr 128.0.0.0/1 is wider than /8' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"128.0.0.0/1"}}]'
	refused proxy-from-no-length 'ipBlock.cidr 10.0.0.5 is wider than /8' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"10.0.0.5"}}]'
	if render proxy-from-v4-8 $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"ipBlock":{"cidr":"10.0.0.0/8"}}]'; then
		has proxy-from-v4-8 'cidr: 10.0.0.0/8'
	fi
	if render proxy-from-expr $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress"}},"podSelector":{}}]'; then
		has proxy-from-expr 'kubernetes.io/metadata.name: ingress'
	fi
	refused proxy-expr-bool 'matchExpressions\[0\].values holds true, a bool' $proxy $trusted $pg --set-json 'networkPolicy.proxyFrom=[{"podSelector":{"matchExpressions":[{"key":"a","operator":"In","values":[true]}]}}]'
	refused egress-label-bool 'networkPolicy.extraEgress\[0\].to\[0\].podSelector.matchLabels.app is true' $proxy $trusted $from $pg --set-json 'networkPolicy.extraEgress=[{"to":[{"podSelector":{"matchLabels":{"app":true}}}]}]'
	# podLabels may not change the labels the policy selects ariesd by.
	refused podlabels-component 'podLabels.app.kubernetes.io/component is the chart' $proxy $trusted $from $pg --set-string 'podLabels.app\.kubernetes\.io/component=other'
	refused podlabels-name 'podLabels.app.kubernetes.io/name is the chart' --set-string 'podLabels.app\.kubernetes\.io/name=other'
	# Plain HTTP is never published outside the cluster.
	refused proxy-loadbalancer 'service.type LoadBalancer with tls.mode proxy' $proxy $trusted $from $pg --set service.type=LoadBalancer
	refused proxy-nodeport 'service.type NodePort with tls.mode proxy' $proxy $trusted $from $pg --set service.type=NodePort --set service.nodePort=30080
	# enforced is required, so that null cannot turn the check off unseen.
	refused enforced-null "missing property 'enforced'" $proxy $trusted $from $pg --set networkPolicy.enforced=null
	refused annotation-int 'ingress.annotations.x is 75, a int64' $proxy $trusted $from $pg --set ingress.enabled=true --set ingress.tlsSecretName=t --set ingress.annotations.x=75
	# D14's switch: proxy with no policy, for a cluster that enforces none.
	if render proxy-unenforced $proxy $trusted --set networkPolicy.enforced=false; then
		hasnt proxy-unenforced 'kind: NetworkPolicy'
	fi
	# ... and its notes warn of it, as a client-side dry run prints them.
	# shellcheck disable=SC2086 # as in render
	if "$helm" install aries "$chart" --dry-run=client $base $proxy $trusted --set networkPolicy.enforced=false >"$work/notes.yaml" 2>"$work/notes.err"; then
		has notes 'WARNING: networkPolicy.enforced is false'
		has notes 'X25519MLKEM768'
	else
		fail notes "refused: $(tail -n 3 "$work/notes.err")"
	fi
	# The Ingress, with proxy alone.
	if render proxy-ingress $proxy $trusted $from $pg --set ingress.enabled=true --set ingress.className=nginx --set ingress.tlsSecretName=aries-ingress-tls; then
		has proxy-ingress 'kind: Ingress'
		has proxy-ingress 'secretName: aries-ingress-tls'
		has proxy-ingress 'name: http$'
	fi
	refused ingress-files 'ingress.enabled is for tls.mode proxy' --set ingress.enabled=true --set ingress.tlsSecretName=x
	refused ingress-no-secret 'ingress.tlsSecretName is required' $proxy $trusted $from $pg --set ingress.enabled=true
	refused mode-acme 'tls.mode' --set tls.mode=acme

	# The Collector: off by default, opt-in by digest, ariesd's metrics not pushed.
	if render collector --set collector.enabled=true; then
		has collector 'name: collector'
		has collector 'otel/opentelemetry-collector:0.162.0@sha256:'
		has collector 'targets:'
		has collector '127.0.0.1:9464'
		has collector 'endpoint: 0.0.0.0:9090'
		has collector 'name: OTEL_METRICS_EXPORTER'
		hasnt collector 'otlphttp/backend'
		hasnt collector 'OTEL_EXPORTER_OTLP_ENDPOINT'
		hasnt collector 'debug'
	fi
	# Its pull policy is its own: kind's ariesd is Never, loaded by hand,
	# and the Collector is pulled.
	if render collector-pull --set collector.enabled=true --set image.pullPolicy=Never; then
		has collector-pull 'imagePullPolicy: IfNotPresent'
		has collector-pull 'imagePullPolicy: Never'
	fi
	if render collector-otlp --set collector.enabled=true --set collector.prometheus.enabled=false --set collector.otlp.endpoint=https://otlp.example.com --set collector.otlp.tokenSecret.name=otlp-token; then
		has collector-otlp 'otlphttp/backend'
		# shellcheck disable=SC2016 # the Collector's own ${env:…}, literally
		has collector-otlp 'Bearer ${env:BACKEND_TOKEN}'
		has collector-otlp 'name: BACKEND_TOKEN'
		has collector-otlp 'value: http://127.0.0.1:4318'
		hasnt collector-otlp 'endpoint: 0.0.0.0:9090'
	fi
	refused collector-nowhere 'collector.enabled needs somewhere to send' --set collector.enabled=true --set collector.prometheus.enabled=false
	refused collector-http 'is not an https:// URL' --set collector.enabled=true --set collector.otlp.endpoint=http://otlp.example.com
	refused collector-userinfo 'carries a user or password before its host' --set collector.enabled=true --set collector.otlp.endpoint=https://u:hunter2@otlp.example.com
	if grep -q hunter2 "$work/collector-userinfo.err"; then fail collector-userinfo "the refusal printed the URL's password"; fi
	refused collector-userinfo-http 'carries a user or password' --set collector.enabled=true --set collector.otlp.endpoint=http://u:hunter2@otlp.example.com
	refused collector-userinfo-noscheme 'carries a user or password' --set collector.enabled=true --set collector.otlp.endpoint=u:hunter2@otlp.example.com
	if grep -q hunter2 "$work/collector-userinfo-noscheme.err"; then fail collector-userinfo-noscheme "the refusal printed the URL's password"; fi
	if grep -q hunter2 "$work/collector-userinfo-http.err"; then fail collector-userinfo-http "the refusal printed the URL's password"; fi
	# In proxy mode the figures' port needs its scrapers named, and a port
	# of its own.
	refused proxy-collector-no-scrapers 'collector.scrapers is required with tls.mode proxy' $proxy $trusted $from $pg --set collector.enabled=true
	refused proxy-collector-port 'tls.proxy.port and collector.prometheus.port are both 9090' $proxy $trusted $from $pg --set collector.enabled=true --set tls.proxy.port=9090 --set-string collector.scrapers[0].podSelector.matchLabels.app=prometheus
	refused collector-port-listener "/collector/prometheus/port': 'not' failed" --set collector.enabled=true --set collector.prometheus.port=9464
	refused collector-scraper-any 'collector.scrapers\[0\] selects a whole namespace' --set collector.enabled=true --set-json 'collector.scrapers=[{"namespaceSelector":{}}]'
	# With the policy, the metrics port is admitted, to the scrapers alone.
	if render collector-policy --set collector.enabled=true --set networkPolicy.enabled=true $pg --set collector.scrapers[0].namespaceSelector.matchLabels.name=monitoring; then
		# By number, not the sidecar's port name, which a plugin may not resolve.
		has collector-policy 'port: 9090$'
		hasnt collector-policy 'port: metrics'
		has collector-policy 'name: monitoring'
	fi
}

if [ "$fails" -gt 0 ]; then
	printf 'template.sh: %d checks failed\n' "$fails" >&2
	exit 1
fi
printf 'template.sh: every render and refusal as it should be\n'
