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
