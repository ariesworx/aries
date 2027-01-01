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
{{- $args = concat $args (list "/run/secrets/aries/tls/tls.crt" "/run/secrets/aries/tls/tls.key" "/run/secrets/aries/stand-in/principals.key") -}}
{{- toJson $args -}}
{{- end -}}

{{/* The copy's mounts: the memory emptyDir, and the Secret volumes read-only. */}}
{{- define "aries.secretsMounts" -}}
- name: run
  mountPath: /run/pod
- name: tls
  mountPath: /run/secrets/aries/tls
  readOnly: true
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
- name: tls
  secret:
    secretName: {{ .Values.tls.secretName }}
    defaultMode: 0440
    items:
      - {key: tls.crt, path: tls.crt}
      - {key: tls.key, path: tls.key}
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
{{- if eq (int .Values.service.port) 443 -}}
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
{{- fail (printf "config.https.tls.%s is the chart's: set tls.mode and tls.secretName instead" $k) -}}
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
{{- if ne .Values.tls.mode "files" -}}
{{- fail "tls.mode: only files is offered; proxy waits for its NetworkPolicy, and ACME is not offered (docs/deploy/kubernetes.md)" -}}
{{- end -}}
{{- if not .Values.tls.secretName -}}
{{- fail "tls.secretName is required: a Secret of type kubernetes.io/tls with tls.crt and tls.key" -}}
{{- end -}}
{{- $dir := include "aries.secretsDir" . -}}
{{- $owned := dict
  "transports" (list "https")
  "socket" (include "aries.socket" .)
  "control_schema" .Values.controlSchema
  "https" (dict
    "listen" ":8443"
    "public_urls" (include "aries.publicUrls" . | fromJsonArray)
    "tls" (dict "mode" "files" "files" (dict "cert" (printf "%s/tls.crt" $dir) "key" (printf "%s/tls.key" $dir))))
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
