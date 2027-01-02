{{/* The release's name for every object: RELEASE-aries, or RELEASE when it already says aries. */}}
{{- define "aries.fullname" -}}
{{- if contains "aries" .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-aries" .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "aries.selectorLabels" -}}
app.kubernetes.io/name: aries
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "aries.labels" -}}
{{ include "aries.selectorLabels" . }}
app.kubernetes.io/component: server
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{/* A hook Job's labels, (list . COMPONENT): not the Service's selector, which names ariesd's pods alone. */}}
{{- define "aries.hookLabels" -}}
{{- $root := index . 0 -}}
app.kubernetes.io/part-of: aries
app.kubernetes.io/instance: {{ $root.Release.Name }}
app.kubernetes.io/component: {{ index . 1 }}
app.kubernetes.io/managed-by: {{ $root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" $root.Chart.Name $root.Chart.Version }}
{{- end -}}

{{/* The image by digest alone (docs/design/kubernetes.md §2). */}}
{{- define "aries.image" -}}
{{- if not .Values.image.digest -}}
{{- fail "image.digest is required: the image's sha256:… digest, which a release's summary gives (docs/deploy/ariesd-image.md); the chart names no tag" -}}
{{- end -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- end -}}

{{/* An exec probe's command: (list . "live") or (list . "ready"). */}}
{{- define "aries.probeCommand" -}}
{{- $root := index . 0 -}}
{{- toJson (list "/usr/local/bin/ariesd" "probe" (index . 1) "--config" "/etc/aries/ariesd.yaml" "--timeout" $root.Values.probeTimeout) -}}
{{- end -}}

{{/* `ariesd secrets copy`'s args: (list . "") copies once, (list . INTERVAL) watches. Flags come before the sources. */}}
{{- define "aries.secretsCopyArgs" -}}
{{- $root := index . 0 -}}
{{- $args := list "secrets" "copy" "--to" (include "aries.secretsDir" $root) -}}
{{- if index . 1 -}}
{{- $args = concat $args (list "--watch" (index . 1)) -}}
{{- end -}}
{{- if eq (include "aries.proxy" $root) "true" -}}
{{- $args = concat $args (list "/run/secrets/aries/stand-in/principals.key") -}}
{{- else -}}
{{- $args = concat $args (list "/run/secrets/aries/tls/tls.crt" "/run/secrets/aries/tls/tls.key" "/run/secrets/aries/stand-in/principals.key") -}}
{{- end -}}
{{- toJson $args -}}
{{- end -}}

{{/* "true" when the proxy ends TLS (tls.mode proxy), so that ariesd has no TLS pair. */}}
{{- define "aries.proxy" -}}
{{- eq .Values.tls.mode "proxy" -}}
{{- end -}}

{{/* ariesd's port in the pod, and its name: https with files, http behind a proxy. */}}
{{- define "aries.port" -}}
{{- if eq (include "aries.proxy" .) "true" }}{{ int .Values.tls.proxy.port }}{{ else }}8443{{ end -}}
{{- end -}}
{{- define "aries.portName" -}}
{{- if eq (include "aries.proxy" .) "true" }}http{{ else }}https{{ end -}}
{{- end -}}

{{/* The copy's mounts: the memory emptyDir, and the Secret volumes read-only. */}}
{{- define "aries.secretsMounts" -}}
- name: run
  mountPath: /run/pod
{{- if ne (include "aries.proxy" .) "true" }}
- name: tls
  mountPath: /run/secrets/aries/tls
  readOnly: true
{{- end }}
- name: stand-in
  mountPath: /run/secrets/aries/stand-in
  readOnly: true
{{- end -}}

{{/* Each container's security context: the Pod Security Standards' restricted profile (docs/design/kubernetes.md §7). */}}
{{- define "aries.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- if .Values.appArmor.enabled }}
appArmorProfile:
  type: {{ .Values.appArmor.type }}
  {{- if eq .Values.appArmor.type "Localhost" }}
  localhostProfile: {{ .Values.appArmor.localhostProfile }}
  {{- end }}
{{- end }}
{{- end -}}

{{/* The pod's security context, the Deployment's and each hook Job's (docs/design/kubernetes.md §7). */}}
{{- define "aries.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
# Makes the Secret volumes readable by the copy; ariesd itself reads
# only the copies, which are 0600 and its own.
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{/* ARIESD_DSN from the operator's Secret, never in values or argv (rule 2). */}}
{{- define "aries.dsnEnv" -}}
- name: ARIESD_DSN
  valueFrom:
    secretKeyRef:
      name: {{ .Values.dsn.secretName }}
      key: {{ .Values.dsn.key }}
{{- end -}}

{{/* The Secret volumes the copy reads: the TLS pair and the stand-in key. */}}
{{- define "aries.secretVolumes" -}}
{{- if ne (include "aries.proxy" .) "true" }}
- name: tls
  secret:
    secretName: {{ .Values.tls.secretName }}
    defaultMode: 0440
    items:
      - {key: tls.crt, path: tls.crt}
      - {key: tls.key, path: tls.key}
{{- end }}
- name: stand-in
  secret:
    secretName: {{ .Values.principalsKey.secretName }}
    defaultMode: 0440
    items:
      - {key: {{ .Values.principalsKey.key | quote }}, path: principals.key}
{{- end -}}

{{/* Postgres's CA, when postgres.caSecretName names one: a certificate, no secret, read by pgx and libpq at the path the DSN's sslrootcert= names. A mount of its own, not below /etc/aries, a ConfigMap's read-only volume, where kubelet cannot make the mount point. Callers include these only when postgres.caSecretName is set. */}}
{{- define "aries.pgCAVolume" -}}
- name: pg-ca
  secret:
    secretName: {{ .Values.postgres.caSecretName }}
    defaultMode: 0444
    items:
      - {key: {{ .Values.postgres.caSecretKey | quote }}, path: ca.crt}
{{- end -}}
{{- define "aries.pgCAMount" -}}
- name: pg-ca
  mountPath: /etc/aries-pg
  readOnly: true
{{- end -}}

{{/* The values a first install needs beyond the server's own: the first project, its keys, and how upgrades are dumped (D5, D13). */}}
{{- define "aries.checkInstall" -}}
{{- if not .Values.project.id -}}
{{- fail "project.id is required: a UUID of your own for the first project, which control init adopts from the database (docs/deploy/kubernetes.md, Values)" -}}
{{- end -}}
{{- if not .Values.project.name -}}
{{- fail "project.name is required: a code name for the first project, such as web" -}}
{{- end -}}
{{- if not .Values.controlInit.authorizedKeys.configMapName -}}
{{- fail "controlInit.authorizedKeys.configMapName is required: a ConfigMap holding the first principals' authorized_keys lines (docs/deploy/kubernetes.md, Before you install)" -}}
{{- end -}}
{{- $m := .Values.upgradeDump.mode -}}
{{- if not (has $m (list "pvc" "snapshot")) -}}
{{- fail "upgradeDump.mode is required: pvc, a dump to a PersistentVolumeClaim you name before each upgrade that migrates, or snapshot, a managed service's snapshot; an upgrade is refused with neither (docs/deploy/kubernetes.md, Upgrades)" -}}
{{- end -}}
{{- if and (eq $m "pvc") (not .Values.upgradeDump.pvc.claimName) -}}
{{- fail "upgradeDump.pvc.claimName is required with upgradeDump.mode pvc: an existing PersistentVolumeClaim in the release's namespace" -}}
{{- end -}}
{{- end -}}

{{/* The pinned image with pg_dump. */}}
{{- define "aries.dumpImage" -}}
{{- $i := .Values.upgradeDump.image -}}
{{- if $i.tag -}}
{{- printf "%s:%s@%s" $i.repository $i.tag $i.digest -}}
{{- else -}}
{{- printf "%s@%s" $i.repository $i.digest -}}
{{- end -}}
{{- end -}}

{{/* The paths the chart owns in the pod (docs/design/kubernetes.md §6). */}}
{{- define "aries.secretsDir" -}}/run/pod/secrets{{- end -}}
{{- define "aries.socket" -}}/run/pod/aries/ariesd.sock{{- end -}}
{{- define "aries.telemetryListen" -}}127.0.0.1:9464{{- end -}}

{{/* public_urls: publicUrls, or https://HOST with the Service's port unless it is 443. */}}
{{- define "aries.publicUrls" -}}
{{- if .Values.publicUrls -}}
{{- toJson .Values.publicUrls -}}
{{- else -}}
{{- if not .Values.host -}}
{{- fail "host is required: the name clients reach the server by, which gives https.public_urls (set publicUrls instead for several)" -}}
{{- end -}}
{{- if or (eq (include "aries.proxy" .) "true") (eq (int .Values.service.port) 443) -}}
{{- toJson (list (printf "https://%s" .Values.host)) -}}
{{- else -}}
{{- toJson (list (printf "https://%s:%d" .Values.host (int .Values.service.port))) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The settings the chart owns, which config: may not set. */}}
{{- define "aries.checkConfig" -}}
{{- $c := .Values.config -}}
{{- range $k := list "transports" "socket" "control_schema" "dsn" "admins" -}}
{{- if hasKey $c $k -}}
{{- fail (printf "config.%s is the chart's: set it with the chart's own value, or not at all (docs/deploy/kubernetes.md, Values)" $k) -}}
{{- end -}}
{{- end -}}
{{- $https := get $c "https" | default dict -}}
{{- range $k := list "listen" "public_urls" -}}
{{- if hasKey $https $k -}}
{{- fail (printf "config.https.%s is the chart's: set host or publicUrls instead" $k) -}}
{{- end -}}
{{- end -}}
{{- $tls := get $https "tls" | default dict -}}
{{- range $k := list "mode" "files" "acme" "proxy" -}}
{{- if hasKey $tls $k -}}
{{- fail (printf "config.https.tls.%s is the chart's: set tls.mode and tls.secretName, or tls.proxy.trusted, instead" $k) -}}
{{- end -}}
{{- end -}}
{{- if eq (include "aries.proxy" .) "true" -}}
{{- range $k := list "min_version" "key_exchange" -}}
{{- if get $tls $k -}}
{{- fail (printf "config.https.tls.%s cannot apply with tls.mode proxy, where the proxy ends TLS: remove it, and set the proxy's own TLS to TLS 1.3 with X25519MLKEM768 (docs/deploy/kubernetes.md, Behind a proxy)" $k) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $tel := get $c "telemetry" | default dict -}}
{{- range $k := list "listen" "principals_key" -}}
{{- if hasKey $tel $k -}}
{{- fail (printf "config.telemetry.%s is the chart's: the listener is always on loopback for the probes, and the key comes from principalsKey" $k) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* ariesd.yaml: config:, with the chart's own settings over it. */}}
{{- define "aries.config" -}}
{{- include "aries.checkConfig" . -}}
{{- include "aries.checkProxy" . -}}
{{- $dir := include "aries.secretsDir" . -}}
{{- $tlsOwned := dict "mode" "files" "files" (dict "cert" (printf "%s/tls.crt" $dir) "key" (printf "%s/tls.key" $dir)) -}}
{{- if eq (include "aries.proxy" .) "true" -}}
{{- $tlsOwned = dict "mode" "proxy" "proxy" (dict "trusted" .Values.tls.proxy.trusted) -}}
{{- end -}}
{{- $owned := dict
  "transports" (list "https")
  "socket" (include "aries.socket" .)
  "control_schema" .Values.controlSchema
  "https" (dict
    "listen" (printf ":%s" (include "aries.port" .))
    "public_urls" (include "aries.publicUrls" . | fromJsonArray)
    "tls" $tlsOwned)
  "telemetry" (dict
    "listen" (include "aries.telemetryListen" .)
    "principals_key" (printf "%s/principals.key" $dir))
-}}
{{- if .Values.admins -}}
{{- $_ := set $owned "admins" .Values.admins -}}
{{- end -}}
{{- $merged := mustMergeOverwrite (deepCopy .Values.config) $owned -}}
{{- toYaml $merged -}}
{{- end -}}

{{/* The TLS mode's values (D14): files needs its Secret, proxy its trusted addresses and, unless networkPolicy.enforced is false, the proxy's peers. */}}
{{- define "aries.checkProxy" -}}
{{- $m := .Values.tls.mode -}}
{{- if not (has $m (list "files" "proxy")) -}}
{{- fail (printf "tls.mode %q: want files, which ariesd ends TLS with, or proxy, behind an Ingress that ends it; ACME is not offered (docs/deploy/kubernetes.md, TLS)" $m) -}}
{{- end -}}
{{- $np := .Values.networkPolicy -}}
{{- include "aries.checkPeers" (list "networkPolicy.proxyFrom" $np.proxyFrom true) -}}
{{- include "aries.checkPeers" (list "networkPolicy.from" $np.from false) -}}
{{- include "aries.checkPeers" (list "networkPolicy.dns" $np.dns false) -}}
{{- include "aries.checkPeers" (list "networkPolicy.postgres.to" $np.postgres.to false) -}}
{{- include "aries.checkPeers" (list "collector.scrapers" .Values.collector.scrapers true) -}}
{{- range $i, $rule := $np.extraEgress -}}
{{- include "aries.checkPeers" (list (printf "networkPolicy.extraEgress[%d].to" $i) (get $rule "to" | default list) false) -}}
{{- end -}}
{{- range $k, $v := .Values.ingress.annotations -}}
{{- if not (kindIs "string" $v) -}}
{{- fail (printf "ingress.annotations.%s is %v, a %s, not a string, which an annotation's value must be: quote it (\"75\"), or give it with --set-string" $k $v (kindOf $v)) -}}
{{- end -}}
{{- end -}}
{{- /* The labels the Service and the NetworkPolicy select ariesd's pods by are the chart's: a podLabels that changed one would leave the policy selecting nothing, and the plain HTTP port open to the whole trusted CIDR. */ -}}
{{- range $k := list "app.kubernetes.io/name" "app.kubernetes.io/instance" "app.kubernetes.io/component" -}}
{{- if hasKey $.Values.podLabels $k -}}
{{- fail (printf "podLabels.%s is the chart's: the Service and the NetworkPolicy select ariesd's pods by it; use a label of your own" $k) -}}
{{- end -}}
{{- end -}}
{{- if and (eq $m "files") (not .Values.tls.secretName) -}}
{{- fail "tls.secretName is required with tls.mode files: a Secret of type kubernetes.io/tls with tls.crt and tls.key" -}}
{{- end -}}
{{- if eq $m "proxy" -}}
{{- if not .Values.tls.proxy.trusted -}}
{{- fail "tls.proxy.trusted is required with tls.mode proxy: the addresses or CIDRs the proxy's pods connect from, usually the pod network's, such as 10.244.0.0/16 (docs/deploy/kubernetes.md, Behind a proxy)" -}}
{{- end -}}
{{- if and .Values.networkPolicy.enforced (not .Values.networkPolicy.proxyFrom) -}}
{{- fail "networkPolicy.proxyFrom is required with tls.mode proxy: the NetworkPolicyPeers of the proxy's pods, since any pod in tls.proxy.trusted could otherwise claim to be the proxy; on a cluster that enforces no NetworkPolicy, set networkPolicy.enforced: false, and read the warning it prints (docs/deploy/kubernetes.md, Behind a proxy)" -}}
{{- end -}}
{{- if ne .Values.service.type "ClusterIP" -}}
{{- fail (printf "service.type %s with tls.mode proxy would publish ariesd's plain HTTP outside the cluster: use ClusterIP, and reach ariesd through the Ingress (ingress.enabled) or your proxy" .Values.service.type) -}}
{{- end -}}
{{- $c := .Values.collector -}}
{{- if and $c.enabled (eq (int .Values.tls.proxy.port) (int $c.prometheus.port)) -}}
{{- fail (printf "tls.proxy.port and collector.prometheus.port are both %d: give them two ports" (int $c.prometheus.port)) -}}
{{- end -}}
{{- if and $c.enabled $c.prometheus.enabled .Values.networkPolicy.enforced (not $c.scrapers) -}}
{{- fail "collector.scrapers is required with tls.mode proxy and the Collector's Prometheus port: the NetworkPolicyPeers of the Prometheus that scrapes it, since an empty list admits every pod" -}}
{{- end -}}
{{- end -}}
{{- if and .Values.ingress.enabled (ne $m "proxy") -}}
{{- fail "ingress.enabled is for tls.mode proxy: with files, forward TLS unopened to the Service (a passthrough load balancer, a Gateway TLSRoute, or the controller's passthrough)" -}}
{{- end -}}
{{- if and .Values.ingress.enabled (not .Values.ingress.tlsSecretName) -}}
{{- fail "ingress.tlsSecretName is required with ingress.enabled: the kubernetes.io/tls Secret the Ingress serves for host" -}}
{{- end -}}
{{- if and .Values.ingress.enabled (not .Values.host) -}}
{{- fail "host is required with ingress.enabled: the name the Ingress serves" -}}
{{- end -}}
{{- if eq (include "aries.networkPolicy" .) "true" -}}
{{- if not .Values.networkPolicy.postgres.to -}}
{{- fail "networkPolicy.postgres.to is required when the NetworkPolicy renders: the NetworkPolicyPeers of Postgres, a podSelector or an ipBlock, since ariesd may reach nothing else but DNS and networkPolicy.extraEgress" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* "true" when the NetworkPolicy renders: always with proxy unless networkPolicy.enforced is false, and with files when networkPolicy.enabled. */}}
{{- define "aries.networkPolicy" -}}
{{- if eq (include "aries.proxy" .) "true" -}}
{{- ternary "true" "false" (and .Values.networkPolicy.enforced true) -}}
{{- else -}}
{{- ternary "true" "false" (and .Values.networkPolicy.enabled true) -}}
{{- end -}}
{{- end -}}

{{/* The Collector sidecar's values (D2). */}}
{{- define "aries.checkCollector" -}}
{{- $c := .Values.collector -}}
{{- if $c.enabled -}}
{{- if not $c.image.digest -}}
{{- fail "collector.image.digest is required: the chart pins the Collector by digest" -}}
{{- end -}}
{{- if and (not $c.prometheus.enabled) (not $c.otlp.endpoint) -}}
{{- fail "collector.enabled needs somewhere to send: collector.prometheus.enabled for a Prometheus that scrapes, or collector.otlp.endpoint for a backend that takes OTLP, or both" -}}
{{- end -}}
{{- /* A credential in the URL would be in the ConfigMap: refused first, as agenttel.CheckEndpoint refuses one, and the URL is not printed. */ -}}
{{- if and $c.otlp.endpoint (regexMatch "^([A-Za-z][A-Za-z0-9+.-]*://)?[^/?#]*@" $c.otlp.endpoint) -}}
{{- fail "collector.otlp.endpoint carries a user or password before its host, which would be in the ConfigMap: remove it, and give the token in collector.otlp.tokenSecret" -}}
{{- end -}}
{{- if and $c.otlp.endpoint (not (hasPrefix "https://" $c.otlp.endpoint)) -}}
{{- fail "collector.otlp.endpoint is not an https:// URL: give https://HOST[:PORT], so that the telemetry is not sent in the clear" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The Collector image by tag and digest. */}}
{{- define "aries.collectorImage" -}}
{{- $i := .Values.collector.image -}}
{{- if $i.tag -}}
{{- printf "%s:%s@%s" $i.repository $i.tag $i.digest -}}
{{- else -}}
{{- printf "%s@%s" $i.repository $i.digest -}}
{{- end -}}
{{- end -}}

{{/* The Collector's configuration: deploy/observability/collector.yaml's receivers and processors (files/collector-base.yaml, held to it by scripts/kubernetes_test.go), with the exporters the values ask for in place of its debug exporter. Metrics come by the scrape of ariesd's loopback listener, under the names the alert rules use; traces and log records by OTLP on loopback, when they go anywhere. */}}
{{- define "aries.collectorConfig" -}}
{{- $c := .Values.collector -}}
{{- $cfg := .Files.Get "files/collector-base.yaml" | fromYaml -}}
{{- $exporters := dict -}}
{{- $metrics := list -}}
{{- if $c.prometheus.enabled -}}
{{- $_ := set $exporters "prometheus" (dict "endpoint" (printf "0.0.0.0:%d" (int $c.prometheus.port))) -}}
{{- $metrics = append $metrics "prometheus" -}}
{{- end -}}
{{- $pipelines := dict -}}
{{- if $c.otlp.endpoint -}}
{{- $backend := dict "endpoint" $c.otlp.endpoint -}}
{{- if $c.otlp.tokenSecret.name -}}
{{- $_ := set $backend "headers" (dict "Authorization" "Bearer ${env:BACKEND_TOKEN}") -}}
{{- end -}}
{{- $_ := set $exporters "otlphttp/backend" $backend -}}
{{- $metrics = append $metrics "otlphttp/backend" -}}
{{- $_ := set $pipelines "traces" (dict "receivers" (list "otlp") "processors" (list "memory_limiter") "exporters" (list "otlphttp/backend")) -}}
{{- $_ := set $pipelines "logs" (dict "receivers" (list "otlp") "processors" (list "memory_limiter") "exporters" (list "otlphttp/backend")) -}}
{{- else -}}
{{- $_ := unset $cfg.receivers "otlp" -}}
{{- end -}}
{{- $_ := set $pipelines "metrics" (dict "receivers" (list "prometheus/ariesd") "processors" (list "memory_limiter") "exporters" $metrics) -}}
{{- $_ := set $cfg "exporters" $exporters -}}
{{- $_ := set $cfg.service "pipelines" $pipelines -}}
{{- toYaml $cfg -}}
{{- end -}}

{{/* ariesd's OTEL_* variables with the Collector on: no metrics pushed, since the Collector scrapes them; traces and log records to its loopback receiver when it sends them on. */}}
{{- define "aries.collectorEnv" -}}
- name: OTEL_METRICS_EXPORTER
  value: none
{{- if .Values.collector.otlp.endpoint }}
- name: OTEL_EXPORTER_OTLP_ENDPOINT
  value: http://127.0.0.1:4318
- name: OTEL_EXPORTER_OTLP_PROTOCOL
  value: http/protobuf
- name: OTEL_LOGS_EXPORTER
  value: otlp
{{- end }}
{{- end -}}

{{/* Each NetworkPolicyPeer list's selector values are strings, as the API server takes them: --set reads true or 1 as a boolean or a number, which the server refuses at apply with an error that names no value. With NARROW, the list admits to a port that must not be open to all, and a peer that selects a whole namespace, the whole cluster or every address is refused: a selector with no matchLabels and no matchExpressions selects everything. (list NAME PEERS NARROW). */}}
{{- define "aries.checkPeers" -}}
{{- $name := index . 0 -}}
{{- $narrow := index . 2 -}}
{{- range $i, $peer := (index . 1) -}}
{{- if not (kindIs "map" $peer) -}}
{{- fail (printf "%s[%d] is %v, not a NetworkPolicyPeer: give podSelector, namespaceSelector or ipBlock" $name $i $peer) -}}
{{- end -}}
{{- $narrowed := false -}}
{{- range $sel := list "podSelector" "namespaceSelector" -}}
{{- $s := get $peer $sel -}}
{{- if kindIs "map" $s -}}
{{- $labels := get $s "matchLabels" | default dict -}}
{{- range $k, $v := $labels -}}
{{- if not (kindIs "string" $v) -}}
{{- fail (printf "%s[%d].%s.matchLabels.%s is %v, a %s, not a string, which a label's value must be: quote it in your values file, or give it with --set-string" $name $i $sel $k $v (kindOf $v)) -}}
{{- end -}}
{{- end -}}
{{- $exprs := get $s "matchExpressions" | default list -}}
{{- range $j, $e := $exprs -}}
{{- range $v := (get $e "values" | default list) -}}
{{- if not (kindIs "string" $v) -}}
{{- fail (printf "%s[%d].%s.matchExpressions[%d].values holds %v, a %s, not a string: quote it in your values file, or give it with --set-string" $name $i $sel $j $v (kindOf $v)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if or $labels $exprs -}}
{{- $narrowed = true -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $cidr := dig "ipBlock" "cidr" "" $peer | toString -}}
{{- if $cidr -}}
{{- /* A prefix shorter than /8 (IPv4) or /16 (IPv6) is, for a proxy or a scraper, as good as every address: 0.0.0.0/1 and 128.0.0.0/1 together are all of them. */ -}}
{{- $parts := splitList "/" $cidr -}}
{{- $min := ternary 16 8 (contains ":" $cidr) -}}
{{- $len := -1 -}}
{{- if and (eq (len $parts) 2) (regexMatch "^[0-9]{1,3}$" (index $parts 1)) -}}
{{- $len = atoi (index $parts 1) -}}
{{- end -}}
{{- if and $narrow (lt $len $min) -}}
{{- fail (printf "%s[%d].ipBlock.cidr %s is wider than /%d, as good as every address for the pods that may reach ariesd: name the proxy's or the scraper's pods by their labels, or a network of /%d or narrower" $name $i $cidr $min $min) -}}
{{- end -}}
{{- if ge $len $min -}}
{{- $narrowed = true -}}
{{- end -}}
{{- end -}}
{{- if and $narrow (not $narrowed) -}}
{{- fail (printf "%s[%d] selects a whole namespace, the whole cluster or every address, so any pod there could claim to be the proxy or read the figures: give its podSelector, or namespaceSelector, matchLabels or matchExpressions, or a narrower ipBlock (docs/deploy/kubernetes.md, Behind a proxy)" $name $i) -}}
{{- end -}}
{{- end -}}
{{- end -}}
