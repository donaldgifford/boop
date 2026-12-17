{{/*
Expand the name of the chart.
*/}}
{{- define "boopd.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this
(by the DNS naming spec). If release name contains chart name it will be used
as a full name.
*/}}
{{- define "boopd.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "boopd.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
The chart's appVersion as the published image tag: the image is pushed
without a leading v, so a chart packaged with one still pulls an image
that exists (issue #9).
*/}}
{{- define "boopd.appVersion" -}}
{{- .Chart.AppVersion | trimPrefix "v" -}}
{{- end }}

{{/*
Common labels. The version label is the published image tag.
*/}}
{{- define "boopd.labels" -}}
helm.sh/chart: {{ include "boopd.chart" . }}
{{ include "boopd.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ include "boopd.appVersion" . | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels.
*/}}
{{- define "boopd.selectorLabels" -}}
app.kubernetes.io/name: {{ include "boopd.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use.
*/}}
{{- define "boopd.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "boopd.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Create the name of the secret the deployment consumes via envFrom.
*/}}
{{- define "boopd.secretName" -}}
{{- if .Values.secrets.create }}
{{- include "boopd.fullname" . }}
{{- else }}
{{- required "secrets.existingSecret is required when secrets.create is false" .Values.secrets.existingSecret }}
{{- end }}
{{- end }}

{{/*
Create the name of the ConfigMap the deployment consumes via envFrom.
*/}}
{{- define "boopd.configMapName" -}}
{{- .Values.configMap.existingConfigMap | default (include "boopd.fullname" .) -}}
{{- end }}

{{/*
Reserved env-var names — keys that the chart already manages on the
Deployment container env list. `extraEnv`, `configMap.data`, and
`secrets.stringData` may not redeclare any of these: the chart-emitted
entry would shadow the operator's attempt (explicit `env` beats
`envFrom`) and produce confusing behavior at runtime.

Returns a space-separated string for has-element style checks.
*/}}
{{- define "boopd.reservedEnvVars" -}}
LISTEN_ADDR METRICS_ADDR LOG_LEVEL POD_NAME BOOPD_SCAN_IMAGE TEMPORAL_ADDRESS TEMPORAL_NAMESPACE TEMPORAL_TASK_QUEUE TEMPORAL_BUILD_ID TEMPORAL_TLS_CERT_PATH TEMPORAL_TLS_KEY_PATH TEMPORAL_TLS_CA_PATH TEMPORAL_TLS_SERVER_NAME TEMPORAL_TLS_DISABLED TEMPORAL_OIDC_TOKEN_URL TEMPORAL_OIDC_CLIENT_ID TEMPORAL_OIDC_CLIENT_SECRET_PATH TEMPORAL_OIDC_SCOPES TEMPORAL_OIDC_AUDIENCE
{{- end }}

{{/*
Validates that no operator-supplied env source collides with the
chart-managed env vars. Calls `fail` with a clear list of offenders so
the helm-render step exits with a useful error instead of silently
shadowing the chart's own env entries.

Renders empty on success; failure aborts the entire template render.
*/}}
{{- define "boopd.validateEnvCollisions" -}}
{{- $reserved := splitList " " (trim (include "boopd.reservedEnvVars" .)) -}}
{{- $offenders := list -}}
{{- range .Values.extraEnv -}}
{{- if has .name $reserved -}}
{{- $offenders = append $offenders (printf "extraEnv[%s]" .name) -}}
{{- end -}}
{{- end -}}
{{- range $k, $_ := .Values.configMap.data -}}
{{- if has $k $reserved -}}
{{- $offenders = append $offenders (printf "configMap.data[%s]" $k) -}}
{{- end -}}
{{- end -}}
{{- range $k, $_ := .Values.secrets.stringData -}}
{{- if has $k $reserved -}}
{{- $offenders = append $offenders (printf "secrets.stringData[%s]" $k) -}}
{{- end -}}
{{- end -}}
{{- if $offenders -}}
{{- fail (printf "chart-managed env vars are shadowed: %s (reserved: %s)" (join ", " $offenders) (join " " $reserved)) -}}
{{- end -}}
{{- end }}

{{/*
Fail render when a values file still sets a knob removed in a chart
upgrade. JSON Schema accepts unknown keys (there is no
additionalProperties: false on this chart), so without a guard a stale
values file renders happily and the operator silently loses the
behaviour they think they configured.

No knobs have been removed yet at chart 0.1.0 — this helper is the
documented pattern. When you remove a value in a future release, add a
`hasKey`/`fail` entry here (and a matching unit test), and delete the
entry once operators have had a release or two to notice:

  {{- if hasKey .Values.someSection "removedKnob" -}}
  {{- fail "someSection.removedKnob was removed in <ref>: <why>. Delete the value." -}}
  {{- end -}}

Renders empty on success; failure aborts the entire template render.
*/}}
{{- define "boopd.validateRemovedValues" -}}
{{- if hasKey .Values.boopd.renovate "configPath" -}}
{{- fail "boopd.renovate.configPath was removed after v0.1.0: discovery now probes every Renovate config file name (DESIGN-0001 OQ3). Delete the value, or list paths in boopd.renovate.configPaths." -}}
{{- end -}}
{{- if hasKey (.Values.resourceQuota | default dict) "enabled" -}}
{{- fail "resourceQuota.enabled was removed after v0.2.1: the quota renders whenever boopd.runs.maxConcurrent > 0 (IMPL-0002 OQ7). Delete the value; set boopd.runs.maxConcurrent: 0 for no cap and no quota." -}}
{{- end -}}
{{- end }}

{{/*
redis.auth.existingSecret only means something with the subchart on, and
needs the key that holds the password.
*/}}
{{- define "boopd.validateRedisAuth" -}}
{{- with .Values.redis.auth.existingSecret -}}
{{- if not $.Values.redis.enabled -}}
{{- fail "redis.auth.existingSecret needs redis.enabled: it is the subchart's password. For an external Redis set boopd.renovate.redisSecretRef." -}}
{{- end -}}
{{- if not $.Values.redis.auth.existingSecretKey -}}
{{- fail "redis.auth.existingSecretKey must name the key in redis.auth.existingSecret that holds the password." -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
Temporal connection env (TEMPORAL_*) and the mounted credential paths.
Copied from repo-guardian's chart with /etc/boopd paths.
*/}}
{{- define "boopd.temporalEnv" -}}
- name: TEMPORAL_ADDRESS
  value: {{ .Values.temporal.address | quote }}
- name: TEMPORAL_NAMESPACE
  value: {{ .Values.temporal.namespace | quote }}
- name: TEMPORAL_TASK_QUEUE
  value: {{ .Values.temporal.taskQueue | quote }}
- name: TEMPORAL_BUILD_ID
  value: {{ .Values.worker.buildId | default .Values.image.tag | default (include "boopd.appVersion" .) | quote }}
{{- $tls := .Values.temporal.tls }}
{{- $oidc := .Values.temporal.auth.oidc }}
{{- if $tls.existingSecret }}
- name: TEMPORAL_TLS_CERT_PATH
  value: /etc/boopd/temporal-tls/tls.crt
- name: TEMPORAL_TLS_KEY_PATH
  value: /etc/boopd/temporal-tls/tls.key
- name: TEMPORAL_TLS_CA_PATH
  value: /etc/boopd/temporal-tls/ca.crt
{{- else if $tls.caSecret }}
- name: TEMPORAL_TLS_CA_PATH
  value: /etc/boopd/temporal-ca/ca.crt
{{- end }}
{{- if and $tls.serverName (or $tls.existingSecret $oidc.tokenUrl) }}
- name: TEMPORAL_TLS_SERVER_NAME
  value: {{ $tls.serverName | quote }}
{{- end }}
{{- if $tls.disabled }}
- name: TEMPORAL_TLS_DISABLED
  value: "true"
{{- end }}
{{- if $oidc.tokenUrl }}
- name: TEMPORAL_OIDC_TOKEN_URL
  value: {{ $oidc.tokenUrl | quote }}
- name: TEMPORAL_OIDC_CLIENT_ID
  value: {{ $oidc.clientId | quote }}
- name: TEMPORAL_OIDC_CLIENT_SECRET_PATH
  value: /etc/boopd/temporal-oidc/client-secret
{{- with $oidc.scopes }}
- name: TEMPORAL_OIDC_SCOPES
  value: {{ join " " . | quote }}
{{- end }}
{{- with $oidc.audience }}
- name: TEMPORAL_OIDC_AUDIENCE
  value: {{ . | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Render guards for Temporal auth and TLS: each combination the binary
would refuse at startup (or silently misapply) fails here instead.
*/}}
{{- define "boopd.validateTemporalAuth" -}}
{{- $tls := .Values.temporal.tls -}}
{{- $oidc := .Values.temporal.auth.oidc -}}
{{- if and (not $oidc.tokenUrl) (or $oidc.clientId $oidc.existingSecret $oidc.scopes $oidc.audience) -}}
{{- fail "temporal.auth.oidc.tokenUrl is required when any other temporal.auth.oidc value is set" -}}
{{- end -}}
{{- if and $oidc.tokenUrl (not (and $oidc.clientId $oidc.existingSecret)) -}}
{{- fail "temporal.auth.oidc needs clientId and existingSecret (with key client-secret) alongside tokenUrl" -}}
{{- end -}}
{{- if and $tls.disabled (or $tls.existingSecret $tls.caSecret $tls.serverName) -}}
{{- fail "temporal.tls.disabled contradicts temporal.tls.existingSecret, caSecret and serverName" -}}
{{- end -}}
{{- if and $tls.caSecret $tls.existingSecret -}}
{{- fail "temporal.tls.caSecret and temporal.tls.existingSecret are exclusive: put ca.crt in existingSecret for mTLS" -}}
{{- end -}}
{{- if and $tls.caSecret (not $oidc.tokenUrl) -}}
{{- fail "temporal.tls.caSecret is for temporal.auth.oidc (server-verified TLS without a client certificate); for mTLS use temporal.tls.existingSecret" -}}
{{- end -}}
{{- end }}

{{/*
The Secrets the Renovate worker reads (each renovate App's private key,
the Redis URL or password; never a scan App's key),
as a dict of Secret name -> list of keys. Each is mounted at
<secretsDir>/<name>/<key>, the path internal/config reads.
*/}}
{{- define "boopd.configSecrets" -}}
{{- $out := dict -}}
{{- range $name, $a := .Values.boopd.apps -}}
{{- if ne ($a.role | default "renovate") "scan" -}}
{{- with $a.privateKeySecretRef -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- with include "boopd.redisSecretRef" . | fromJson -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- with include "boopd.redisPasswordRef" . | fromJson -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- include "boopd.withTracingSecrets" (list . (toJson $out)) -}}
{{- end }}

{{/*
The tracing headers Secret (boopd.telemetry.tracing.headersSecretRef)
while tracing is on, as configSecrets: every role that traces mounts it
(the worker, ingest, the API, the scan worker and import-api).
*/}}
{{- define "boopd.tracingSecrets" -}}
{{- $out := dict -}}
{{- $t := ((.Values.boopd.telemetry | default dict).tracing | default dict) -}}
{{- if $t.enabled -}}
{{- with ($t.headersSecretRef | default dict) -}}
{{- if .name -}}
{{- $_ := set $out .name (list .key) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
The UI's tracing environment (DESIGN-0014 § The UI's BFF): the BFF is
configured by environment, so boopd.telemetry.tracing reaches it as
OTEL_* variables while tracing is on. A name ui.extraEnv sets is left to
it. The BFF exports http/protobuf only and stays off with grpc.
*/}}
{{- define "boopd.ui.tracingEnv" -}}
{{- $t := ((.Values.boopd.telemetry | default dict).tracing | default dict) -}}
{{- if $t.enabled -}}
{{- $extra := dict -}}
{{- range .Values.ui.extraEnv -}}
{{- $_ := set $extra .name true -}}
{{- end -}}
{{- $attrs := list (printf "service.version=%s" (.Values.ui.image.tag | default (include "boopd.appVersion" .))) -}}
{{- range $k, $v := ($t.resourceAttributes | default dict) -}}
{{- $attrs = append $attrs (printf "%s=%s" $k $v) -}}
{{- end -}}
{{- $env := list
  (dict "name" "OTEL_EXPORTER_OTLP_ENDPOINT" "value" (required "boopd.telemetry.tracing.endpoint is required while tracing is on" $t.endpoint))
  (dict "name" "OTEL_EXPORTER_OTLP_PROTOCOL" "value" ($t.protocol | default "http/protobuf"))
  (dict "name" "OTEL_TRACES_SAMPLER" "value" ($t.sampler | default "parentbased_traceidratio"))
  (dict "name" "OTEL_TRACES_SAMPLER_ARG" "value" (toString ($t.samplerArg | default "0.1" | float64)))
  (dict "name" "OTEL_SERVICE_NAME" "value" "boopd-ui")
  (dict "name" "OTEL_RESOURCE_ATTRIBUTES" "value" (join "," $attrs))
-}}
{{- with ($t.headersSecretRef | default dict) -}}
{{- if .name -}}
{{- $env = append $env (dict "name" "OTEL_EXPORTER_OTLP_HEADERS" "valueFrom" (dict "secretKeyRef" (dict "name" .name "key" .key))) -}}
{{- end -}}
{{- end -}}
{{- $out := list -}}
{{- range $env -}}
{{- if not (hasKey $extra .name) -}}
{{- $out = append $out . -}}
{{- end -}}
{{- end -}}
{{- with $out -}}
{{- toYaml . -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
A role's Secrets with the tracing headers Secret added: (list <root>
<json dict>), as configSecrets.
*/}}
{{- define "boopd.withTracingSecrets" -}}
{{- $out := index . 1 | fromJson -}}
{{- range $name, $keys := include "boopd.tracingSecrets" (index . 0) | fromJson -}}
{{- $_ := set $out $name (concat (get $out $name | default list) $keys | uniq) -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
A volume name for a Secret: Secret names are DNS subdomains (dots
allowed), volume names are DNS labels.
*/}}
{{- define "boopd.secretVolumeName" -}}
{{- printf "secret-%s" (sha256sum . | trunc 10) -}}
{{- end }}

{{/*
Credential volumes and mounts: the config's Secrets plus Temporal's.
Mounted into the worker only; files are 0440 under the pod's fsGroup.
*/}}
{{- define "boopd.credentialVolumes" -}}
{{- range $name, $keys := include "boopd.configSecrets" . | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  secret:
    secretName: {{ $name }}
    defaultMode: 0440
    items:
      {{- range $keys }}
      - key: {{ . }}
        path: {{ . }}
      {{- end }}
{{- end }}
{{- include "boopd.temporalVolumes" . }}
{{- end }}

{{/*
Temporal's credential volumes and mounts, shared by the worker and
ingest.
*/}}
{{- define "boopd.temporalVolumes" -}}
{{- with .Values.temporal.tls.existingSecret }}
- name: temporal-tls
  secret:
    secretName: {{ . }}
    defaultMode: 0440
{{- end }}
{{- with .Values.temporal.tls.caSecret }}
- name: temporal-ca
  secret:
    secretName: {{ . }}
    defaultMode: 0440
{{- end }}
{{- with .Values.temporal.auth.oidc.existingSecret }}
- name: temporal-oidc
  secret:
    secretName: {{ . }}
    defaultMode: 0440
    items:
      - key: client-secret
        path: client-secret
{{- end }}
{{- end }}

{{- define "boopd.credentialMounts" -}}
{{- $dir := .Values.boopd.secretsDir -}}
{{- range $name, $_ := include "boopd.configSecrets" . | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  mountPath: {{ printf "%s/%s" $dir $name }}
  readOnly: true
{{- end }}
{{- include "boopd.temporalMounts" . }}
{{- end }}

{{- define "boopd.temporalMounts" -}}
{{- if .Values.temporal.tls.existingSecret }}
- name: temporal-tls
  mountPath: /etc/boopd/temporal-tls
  readOnly: true
{{- end }}
{{- if .Values.temporal.tls.caSecret }}
- name: temporal-ca
  mountPath: /etc/boopd/temporal-ca
  readOnly: true
{{- end }}
{{- if .Values.temporal.auth.oidc.existingSecret }}
- name: temporal-oidc
  mountPath: /etc/boopd/temporal-oidc
  readOnly: true
{{- end }}
{{- end }}

{{/*
PodSecurity admission labels for the runs namespace.
*/}}
{{- define "boopd.podSecurityLabels" -}}
pod-security.kubernetes.io/enforce: restricted
pod-security.kubernetes.io/enforce-version: latest
pod-security.kubernetes.io/audit: restricted
pod-security.kubernetes.io/warn: restricted
{{- end }}

{{/*
The ingest role's name, labels and selector (DESIGN-0003). Its pods
carry their own app.kubernetes.io/name so the worker's Deployment and
Service never select them.
*/}}
{{- define "boopd.ingest.fullname" -}}
{{- printf "%s-ingest" (include "boopd.fullname" . | trunc 56 | trimSuffix "-") -}}
{{- end }}

{{- define "boopd.ingest.selectorLabels" -}}
app.kubernetes.io/name: {{ include "boopd.name" . }}-ingest
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "boopd.ingest.labels" -}}
helm.sh/chart: {{ include "boopd.chart" . }}
{{ include "boopd.ingest.selectorLabels" . }}
app.kubernetes.io/component: ingest
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ include "boopd.appVersion" . | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
The path ingest serves and the routes expose: boopd.ingest.path, else
the config's default.
*/}}
{{- define "boopd.ingest.path" -}}
{{- (.Values.boopd.ingest | default dict).path | default "/webhooks/github" -}}
{{- end }}

{{/*
The webhook Secrets the config names, as configSecrets: mounted in the
ingest pods only.
*/}}
{{- define "boopd.webhookSecrets" -}}
{{- $out := dict -}}
{{- range $name, $a := .Values.boopd.apps -}}
{{- with ($a.webhook | default dict).secretRef -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
A root context for ingest's Temporal env and credentials: the worker's,
with ingest.temporalOidc's client when set.
*/}}
{{- define "boopd.ingest.temporalValues" -}}
{{- $v := deepCopy .Values -}}
{{- with .Values.ingest.temporalOidc.clientId -}}
{{- $_ := set $v.temporal.auth.oidc "clientId" . -}}
{{- end -}}
{{- with .Values.ingest.temporalOidc.existingSecret -}}
{{- $_ := set $v.temporal.auth.oidc "existingSecret" . -}}
{{- end -}}
{{- toJson $v -}}
{{- end }}

{{/*
Ingest's credential volumes and mounts: the webhook Secrets and
Temporal's, never an App key. Takes the root context.
*/}}
{{- define "boopd.ingest.credentialVolumes" -}}
{{- range $name, $keys := include "boopd.withTracingSecrets" (list . (include "boopd.webhookSecrets" .)) | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  secret:
    secretName: {{ $name }}
    defaultMode: 0440
    items:
      {{- range $keys }}
      - key: {{ . }}
        path: {{ . }}
      {{- end }}
{{- end }}
{{- include "boopd.temporalVolumes" (dict "Values" (include "boopd.ingest.temporalValues" . | fromJson)) }}
{{- end }}

{{- define "boopd.ingest.credentialMounts" -}}
{{- $dir := .Values.boopd.secretsDir -}}
{{- range $name, $_ := include "boopd.withTracingSecrets" (list . (include "boopd.webhookSecrets" .)) | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  mountPath: {{ printf "%s/%s" $dir $name }}
  readOnly: true
{{- end }}
{{- include "boopd.temporalMounts" (dict "Values" (include "boopd.ingest.temporalValues" . | fromJson)) }}
{{- end }}

{{/*
Ingest render guards: an App with a webhook block, and the Ingress and
HTTPRoute never claiming the same host.
*/}}
{{- define "boopd.ingest.validate" -}}
{{- if .Values.ingest.enabled -}}
{{- if eq (include "boopd.webhookSecrets" . | fromJson | len) 0 -}}
{{- fail "ingest.enabled needs an App with a webhook block: set boopd.apps.<name>.webhook.secretRef" -}}
{{- end -}}
{{- $path := include "boopd.ingest.path" . -}}
{{- range .Values.ingest.ingress.hosts -}}
{{- range .paths -}}
{{- if ne . $path -}}
{{- fail (printf "ingest.ingress.hosts[].paths may only list the ingest path %s, not %s" $path .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if and .Values.ingest.ingress.enabled .Values.ingest.httpRoute.enabled -}}
{{- range .Values.ingest.ingress.hosts -}}
{{- if has .host $.Values.ingest.httpRoute.hostnames -}}
{{- fail (printf "ingest.ingress and ingest.httpRoute both route host %s: pick one per host" .host) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
A profile's value through its inherit chain: (list <profiles> <name>
<key>). The child's value, if set, replaces the parent's
(docs/config.md § Inheritance). JSON {"v": <value>}; v is null when no
profile in the chain sets it.
*/}}
{{- define "boopd.profileValue" -}}
{{- $profiles := index . 0 -}}
{{- $name := index . 1 -}}
{{- $key := index . 2 -}}
{{- $out := dict "v" nil -}}
{{- $done := false -}}
{{- range $_ := until (add (len $profiles) 1 | int) -}}
{{- if and (not $done) $name -}}
{{- $p := get $profiles $name | default dict -}}
{{- if hasKey $p $key -}}
{{- $_ := set $out "v" (get $p $key) -}}
{{- $done = true -}}
{{- else -}}
{{- $name = $p.inherit | default "" -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
The names of the sandboxed profiles, sorted. JSON list.
*/}}
{{- define "boopd.sandboxedProfiles" -}}
{{- $profiles := .Values.boopd.profiles | default dict -}}
{{- $out := list -}}
{{- range $name := keys $profiles | sortAlpha -}}
{{- if (include "boopd.profileValue" (list $profiles $name "sandboxed") | fromJson).v -}}
{{- $out = append $out $name -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
A CPU quantity in millicores: "250m", "2", "0.5", 2.
*/}}
{{- define "boopd.milliCPU" -}}
{{- $s := toString . -}}
{{- if hasSuffix "m" $s -}}
{{- trimSuffix "m" $s | int -}}
{{- else -}}
{{- mulf (float64 $s) 1000 | ceil | int -}}
{{- end -}}
{{- end }}

{{/*
A memory quantity in KiB, rounded up: binary (Ki, Mi, Gi, Ti), decimal
(k, M, G, T) or bytes.
*/}}
{{- define "boopd.kibMemory" -}}
{{- $s := toString . -}}
{{- $units := dict "Ki" 1.0 "Mi" 1024.0 "Gi" 1048576.0 "Ti" 1073741824.0 "k" (divf 1000 1024) "M" (divf 1000000 1024) "G" (divf 1000000000 1024) "T" (divf 1000000000000 1024) -}}
{{- $kib := divf (float64 $s | default 0) 1024 -}}
{{- range $u := list "Ki" "Mi" "Gi" "Ti" "k" "M" "G" "T" -}}
{{- if hasSuffix $u $s -}}
{{- $kib = mulf (float64 (trimSuffix $u $s)) (get $units $u) -}}
{{- end -}}
{{- end -}}
{{- ceil $kib | int64 -}}
{{- end }}

{{/*
The runs quota's spec.hard entries the sandbox raises: the cpu and
memory ones resourceQuota.hard sets, each plus the sandbox's pod
overhead (sandbox.overhead) once per run slot
(boopd.runs.maxConcurrent). Any slot may be sandboxed, and a pod's
overhead counts against quota. JSON of only the raised entries, as
strings, so the others keep their YAML form.
*/}}
{{- define "boopd.runsQuotaRaised" -}}
{{- $hard := .Values.resourceQuota.hard | default dict -}}
{{- $out := dict -}}
{{- if .Values.sandbox.enabled -}}
{{- $n := int .Values.boopd.runs.maxConcurrent -}}
{{- $o := .Values.sandbox.overhead | default dict -}}
{{- if $o.cpu -}}
{{- $add := mul $n (include "boopd.milliCPU" $o.cpu | int) -}}
{{- range $k := list "requests.cpu" "limits.cpu" "cpu" -}}
{{- if hasKey $hard $k -}}
{{- $_ := set $out $k (printf "%dm" (add (include "boopd.milliCPU" (get $hard $k) | int) $add)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $o.memory -}}
{{- $add := mul $n (include "boopd.kibMemory" $o.memory | int64) -}}
{{- range $k := list "requests.memory" "limits.memory" "memory" -}}
{{- if hasKey $hard $k -}}
{{- $_ := set $out $k (printf "%dKi" (add (include "boopd.kibMemory" (get $hard $k) | int64) $add)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
A store role's DSN volume and mount: (list <root> <key>). Only the
role's own key is projected, at <secretsDir>/<existingSecret>/<key>,
the path the config's *_dsn_secret_ref names. Empty without
store.enabled.
*/}}
{{- define "boopd.storeDSNVolume" -}}
{{- $ := index . 0 -}}
{{- if $.Values.store.enabled -}}
- name: store-dsn
  secret:
    secretName: {{ $.Values.store.existingSecret }}
    defaultMode: 0440
    items:
      - key: {{ index . 1 }}
        path: {{ index . 1 }}
{{- end }}
{{- end }}

{{- define "boopd.storeDSNMount" -}}
{{- $ := index . 0 -}}
{{- if $.Values.store.enabled -}}
- name: store-dsn
  mountPath: {{ printf "%s/%s" $.Values.boopd.secretsDir $.Values.store.existingSecret }}
  readOnly: true
{{- end }}
{{- end }}

{{/*
The store, API and UI roles' names, labels and selectors: (list <root>
<role>). Like ingest's, each carries its own app.kubernetes.io/name so
no other Deployment or Service selects its pods.
*/}}
{{- define "boopd.role.fullname" -}}
{{- printf "%s-%s" (include "boopd.fullname" (index . 0) | trunc 50 | trimSuffix "-") (index . 1) -}}
{{- end }}

{{- define "boopd.role.selectorLabels" -}}
app.kubernetes.io/name: {{ include "boopd.name" (index . 0) }}-{{ index . 1 }}
app.kubernetes.io/instance: {{ (index . 0).Release.Name }}
{{- end }}

{{- define "boopd.role.labels" -}}
{{- $ := index . 0 -}}
helm.sh/chart: {{ include "boopd.chart" $ }}
{{ include "boopd.role.selectorLabels" . }}
app.kubernetes.io/component: {{ index . 1 }}
{{- if $.Chart.AppVersion }}
app.kubernetes.io/version: {{ include "boopd.appVersion" $ | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ $.Release.Service }}
{{- end }}

{{/*
The migrate hook's annotations: (list <root> <weight>). helm runs it
pre-install and pre-upgrade; argocd as a PreSync hook; argocd-sync as a
Sync hook at store.migrate.syncWave, its ConfigMap (the negative
weight) one wave earlier, so the store setup Job, a plain resource in a
lower wave, runs first (IMPL-0008). Either way the roles roll only
after it succeeds, and the last run is kept until the next for its
logs.
*/}}
{{- define "boopd.migrate.hook" -}}
{{- $ := index . 0 -}}
{{- if eq $.Values.store.migrate.hook "argocd-sync" -}}
{{- $wave := int $.Values.store.migrate.syncWave -}}
{{- if ge $wave 0 -}}
{{- fail (printf "store.migrate.syncWave (%d) must be negative: the workloads sync at wave 0, and the migration must finish first" $wave) -}}
{{- end -}}
{{- if lt (int (index . 1)) 0 -}}
{{- $wave = sub $wave 1 -}}
{{- end -}}
argocd.argoproj.io/hook: Sync
argocd.argoproj.io/hook-delete-policy: BeforeHookCreation
argocd.argoproj.io/sync-wave: {{ $wave | quote }}
{{- else if eq $.Values.store.migrate.hook "argocd" -}}
argocd.argoproj.io/hook: PreSync
argocd.argoproj.io/hook-delete-policy: BeforeHookCreation
argocd.argoproj.io/sync-wave: {{ index . 1 | quote }}
{{- else -}}
helm.sh/hook: pre-install,pre-upgrade
helm.sh/hook-weight: {{ index . 1 | quote }}
helm.sh/hook-delete-policy: before-hook-creation
{{- end -}}
{{- end }}

{{/*
A root context for the API's Temporal env and credentials: the
worker's, with api.temporalOidc's client when set.
*/}}
{{- define "boopd.api.temporalValues" -}}
{{- $v := deepCopy .Values -}}
{{- with .Values.api.temporalOidc.clientId -}}
{{- $_ := set $v.temporal.auth.oidc "clientId" . -}}
{{- end -}}
{{- with .Values.api.temporalOidc.existingSecret -}}
{{- $_ := set $v.temporal.auth.oidc "existingSecret" . -}}
{{- end -}}
{{- toJson $v -}}
{{- end }}

{{/*
Render guards for the store, API and UI roles (IMPL-0005 13.5): each
combination that would start a role the binary refuses, or expose the
UI without sign-in, fails here instead.
*/}}
{{- define "boopd.roles.validate" -}}
{{- $ui := .Values.ui -}}
{{- $auth := (.Values.boopd.api | default dict).auth | default dict -}}
{{- if and .Values.store.enabled (not .Values.store.existingSecret) -}}
{{- fail "store.enabled needs store.existingSecret: the Secret with the owner, worker, ingest and ro DSNs" -}}
{{- end -}}
{{- if or $ui.ingress.enabled $ui.httpRoute.enabled -}}
{{- if not (and $ui.enabled $ui.oidc.issuer $ui.existingSecret) -}}
{{- fail "ui.ingress and ui.httpRoute need the UI with sign-in: ui.enabled, ui.oidc.issuer and ui.existingSecret" -}}
{{- end -}}
{{- end -}}
{{- if $ui.enabled -}}
{{- if not .Values.api.enabled -}}
{{- fail "ui.enabled needs api.enabled: the UI is a client of the API" -}}
{{- end -}}
{{- if not (and $ui.oidc.issuer $ui.oidc.clientId $ui.existingSecret $ui.publicURL) -}}
{{- fail "ui.enabled needs ui.oidc.issuer, ui.oidc.clientId, ui.existingSecret (client-secret, session-keys) and ui.publicURL" -}}
{{- end -}}
{{- end -}}
{{- if .Values.api.enabled -}}
{{- if not .Values.store.enabled -}}
{{- fail "api.enabled needs store.enabled: the API reads the store" -}}
{{- end -}}
{{- if not (and $auth.issuer $auth.audience) -}}
{{- fail "api.enabled needs boopd.api.auth.issuer and boopd.api.auth.audience: the API never serves unauthenticated" -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
The store setup Job (IMPL-0008). Its mode follows store.migrate.hook:
`helm` makes it a pre-install/pre-upgrade hook ahead of migrate, and
`argocd-sync` a plain resource at store.setup.syncWave.
*/}}
{{- define "boopd.storeSetup.image" -}}
{{- $i := .Values.store.setup.image -}}
{{- printf "%s:%s" $i.repository $i.tag -}}
{{- with $i.digest }}@{{ . }}{{ end -}}
{{- end }}

{{/*
The setup Job's `spec`: (list <root> <name of its ConfigMap>). Rendered
with an empty name it is the input of the name's hash, so everything
that can change in the Job is in it: the two files (a checksum), the
image, the env and Secret names, resources, security contexts,
placement and store.setup.rotation. A Job's pod template is immutable,
so each of those must give a new name. The pod's labels leave out the
chart and app versions, which change every release and would re-run it.
*/}}
{{- define "boopd.storeSetup.spec" -}}
{{- $ := index . 0 -}}
{{- $s := $.Values.store.setup -}}
backoffLimit: {{ $s.backoffLimit }}
activeDeadlineSeconds: {{ $s.activeDeadlineSeconds }}
template:
  metadata:
    annotations:
      checksum/setup: {{ printf "%s%s" ($.Files.Get "files/store-setup.sh") ($.Files.Get "files/store-setup.sql") | sha256sum }}
      boopd.dev/rotation: {{ $s.rotation | quote }}
    labels:
      {{- include "boopd.role.selectorLabels" (list $ "store-setup") | nindent 6 }}
      app.kubernetes.io/component: store-setup
  spec:
    restartPolicy: Never
    automountServiceAccountToken: false
    {{- with $.Values.imagePullSecrets }}
    imagePullSecrets:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    {{- with $.Values.podSecurityContext }}
    securityContext:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    containers:
      - name: setup
        image: {{ include "boopd.storeSetup.image" $ | quote }}
        imagePullPolicy: {{ $s.image.pullPolicy }}
        command: [sh, /setup/store-setup.sh]
        env:
          - name: HOME
            value: /tmp
          - name: PGHOST
            value: {{ $s.host | quote }}
          - name: PGPORT
            value: {{ $s.port | quote }}
          - name: PGDATABASE
            value: {{ $s.adminDatabase | quote }}
          - name: PGSSLMODE
            value: {{ $s.sslmode | quote }}
          - name: PGUSER
            valueFrom:
              secretKeyRef:
                name: {{ $s.admin.existingSecret | quote }}
                key: {{ $s.admin.usernameKey | quote }}
          - name: PGPASSWORD
            valueFrom:
              secretKeyRef:
                name: {{ $s.admin.existingSecret | quote }}
                key: {{ $s.admin.passwordKey | quote }}
          - name: SETUP_DATABASE
            value: {{ $s.database | quote }}
          - name: SETUP_WAIT_TIMEOUT_SECONDS
            value: {{ $s.waitTimeoutSeconds | quote }}
          {{- range $role := list "owner" "worker" "ingest" "ro" }}
          {{- $r := index $s.roles $role }}
          - name: SETUP_{{ upper $role }}_USERNAME
            valueFrom:
              secretKeyRef:
                name: {{ $r.existingSecret | quote }}
                key: {{ $r.usernameKey | quote }}
          - name: SETUP_{{ upper $role }}_PASSWORD
            valueFrom:
              secretKeyRef:
                name: {{ $r.existingSecret | quote }}
                key: {{ $r.passwordKey | quote }}
          {{- end }}
          {{- if $.Values.security.enabled }}
          - name: SETUP_SECURITY
            value: "true"
          {{- range $role := list "scan" "import" }}
          {{- $r := index $s.roles $role }}
          - name: SETUP_{{ upper $role }}_USERNAME
            valueFrom:
              secretKeyRef:
                name: {{ $r.existingSecret | quote }}
                key: {{ $r.usernameKey | quote }}
          - name: SETUP_{{ upper $role }}_PASSWORD
            valueFrom:
              secretKeyRef:
                name: {{ $r.existingSecret | quote }}
                key: {{ $r.passwordKey | quote }}
          {{- end }}
          {{- end }}
          {{- range $role := list "worker" "ingest" "ro" }}
          - name: SETUP_{{ upper $role }}_STATEMENT_TIMEOUT
            value: {{ index $s.statementTimeout $role | quote }}
          {{- end }}
        volumeMounts:
          - name: setup
            mountPath: /setup
            readOnly: true
          - name: tmp
            mountPath: /tmp
        {{- with $.Values.securityContext }}
        securityContext:
          {{- toYaml . | nindent 10 }}
        {{- end }}
        {{- with $s.resources }}
        resources:
          {{- toYaml . | nindent 10 }}
        {{- end }}
    volumes:
      - name: setup
        configMap:
          name: {{ index . 1 }}
          defaultMode: 0444
      - name: tmp
        emptyDir: {}
    {{- with $.Values.nodeSelector }}
    nodeSelector:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    {{- with $.Values.tolerations }}
    tolerations:
      {{- toYaml . | nindent 6 }}
    {{- end }}
{{- end }}

{{/*
The first 8 hex characters of the setup Job spec's sha256.
*/}}
{{- define "boopd.storeSetup.hash" -}}
{{- include "boopd.storeSetup.spec" (list . "") | sha256sum | trunc 8 -}}
{{- end }}

{{/*
The setup Job's and its ConfigMap's name. A Helm hook is deleted before
each run, so it keeps one name; a plain resource under Argo CD carries
the hash, so a change renders a new Job and an unchanged sync does not.
The base is cut so the hashed name fits in 63 characters.
*/}}
{{- define "boopd.storeSetup.name" -}}
{{- $base := printf "%s-store-setup" (include "boopd.fullname" . | trunc 42 | trimSuffix "-") -}}
{{- if eq .Values.store.migrate.hook "argocd-sync" -}}
{{- printf "%s-%s" $base (include "boopd.storeSetup.hash" .) -}}
{{- else -}}
{{- $base -}}
{{- end -}}
{{- end }}

{{/*
The setup objects' annotations: (list <root> <helm hook weight>).
*/}}
{{- define "boopd.storeSetup.annotations" -}}
{{- $ := index . 0 -}}
{{- if eq $.Values.store.migrate.hook "argocd-sync" -}}
argocd.argoproj.io/sync-wave: {{ $.Values.store.setup.syncWave | quote }}
{{- else -}}
helm.sh/hook: pre-install,pre-upgrade
helm.sh/hook-weight: {{ index . 1 | quote }}
helm.sh/hook-delete-policy: before-hook-creation
{{- end -}}
{{- end }}

{{/*
Render guards for the setup Job: every input it cannot run without, and
the orderings that would run migrate before the roles exist.
*/}}
{{- define "boopd.storeSetup.validate" -}}
{{- $s := .Values.store.setup -}}
{{- if $s.enabled -}}
{{- if not .Values.store.enabled -}}
{{- fail "store.setup.enabled needs store.enabled: the setup Job prepares the store's database" -}}
{{- end -}}
{{- if eq .Values.store.migrate.hook "argocd" -}}
{{- fail "store.setup.enabled needs store.migrate.hook argocd-sync (or helm): a PreSync migrate runs before the setup Job, so before the roles exist" -}}
{{- end -}}
{{- if not $s.host -}}
{{- fail "store.setup.enabled needs store.setup.host: the instance endpoint" -}}
{{- end -}}
{{- if not $s.admin.existingSecret -}}
{{- fail "store.setup.enabled needs store.setup.admin.existingSecret: the Secret with the admin's username and password" -}}
{{- end -}}
{{- $roles := list "owner" "worker" "ingest" "ro" -}}
{{- if .Values.security.enabled -}}
{{- $roles = concat $roles (list "scan" "import") -}}
{{- end -}}
{{- range $role := $roles -}}
{{- if not (index $s.roles $role).existingSecret -}}
{{- fail (printf "store.setup.enabled needs store.setup.roles.%s.existingSecret: the Secret with boopd_%s's username and password" $role $role) -}}
{{- end -}}
{{- end -}}
{{- $migrateConfigWave := sub (int .Values.store.migrate.syncWave) 1 -}}
{{- if and (eq .Values.store.migrate.hook "argocd-sync") (ge (int $s.syncWave) (int $migrateConfigWave)) -}}
{{- fail (printf "store.setup.syncWave (%d) must be below the migrate ConfigMap's wave (%d): store.migrate.syncWave minus one" (int $s.syncWave) $migrateConfigWave) -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
boopd-scan (IMPL-0007 Phase 9): its namespace for scan Jobs, its image,
a runner's image, and the Secrets it reads.
*/}}
{{- define "boopd.scan.namespace" -}}
{{- (.Values.boopd.scans | default dict).namespace | default .Release.Namespace -}}
{{- end }}

{{/*
The pods boopd-scan's Jobs can hold at once in a namespace:
(list <root> <namespace>). 0 without security or when scans run
elsewhere. scans.maxConcurrent caps scan and image Jobs together
(capacity/scans; the config's default is 10). Each runner with a
database runs its database Job and then its match Job, one pass at a
time; the effects pass runs one match Job at a time; each bind Job is
one pod.
*/}}
{{- define "boopd.scan.quotaPods" -}}
{{- $ := index . 0 -}}
{{- $pods := 0 -}}
{{- if and $.Values.security.enabled (eq (include "boopd.scan.namespace" $) (index . 1)) -}}
{{- $pods = int (($.Values.boopd.scans | default dict).maxConcurrent | default 10) -}}
{{- $dbs := len (include "boopd.scan.dbRunners" $ | fromJsonArray) -}}
{{- $pods = add $pods $dbs -}}
{{- if include "boopd.scan.bindJobs" $ -}}
{{- $pods = add $pods $dbs -}}
{{- end -}}
{{- if ((($.Values.boopd.security | default dict).effects) | default dict).enabled -}}
{{- $pods = add $pods 1 -}}
{{- end -}}
{{- end -}}
{{- $pods -}}
{{- end }}

{{/*
The runners with a vulnerability database, a sorted JSON list of names.
*/}}
{{- define "boopd.scan.dbRunners" -}}
{{- $out := list -}}
{{- range $name, $r := .Values.boopd.runners -}}
{{- if and $r $r.db -}}
{{- $out = append $out $name -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
"true" when the chart renders a bind Job per vulnerability database
volume (security.vulnDB.bindJob.enabled), else empty.
*/}}
{{- define "boopd.scan.bindJobs" -}}
{{- if and .Values.security.enabled ((.Values.security.vulnDB.bindJob | default dict).enabled) -}}
true
{{- end -}}
{{- end }}

{{/*
A vulnerability database volume's bind Job spec: (list <root> <runner>).
Its one pod mounts the claim read-only, prints boopd-scan's version and
exits: no network, no ServiceAccount token, the chart's restricted
contexts.
*/}}
{{- define "boopd.scan.bindJobSpec" -}}
{{- $ := index . 0 -}}
{{- $b := $.Values.security.vulnDB.bindJob -}}
backoffLimit: 2
template:
  metadata:
    labels:
      {{- include "boopd.role.selectorLabels" (list $ "scan-db-bind") | nindent 6 }}
      app.kubernetes.io/component: scan-db-bind
  spec:
    restartPolicy: Never
    automountServiceAccountToken: false
    {{- with $.Values.imagePullSecrets }}
    imagePullSecrets:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    {{- with $.Values.podSecurityContext }}
    securityContext:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    containers:
      - name: bind
        image: {{ include "boopd.scan.image" $ | quote }}
        imagePullPolicy: {{ $.Values.security.image.pullPolicy }}
        args: [version]
        volumeMounts:
          - name: db
            mountPath: /db
            readOnly: true
        {{- with $.Values.securityContext }}
        securityContext:
          {{- toYaml . | nindent 10 }}
        {{- end }}
        {{- with $b.resources }}
        resources:
          {{- toYaml . | nindent 10 }}
        {{- end }}
    volumes:
      - name: db
        persistentVolumeClaim:
          claimName: boopd-scan-{{ index . 1 }}-db
          readOnly: true
{{- end }}

{{/*
The bind Job's name: (list <root> <runner>), with a hash of its spec. A
Job's template is immutable, so a changed spec (a new image) renders a
new Job, and Helm deletes the old one.
*/}}
{{- define "boopd.scan.bindJobName" -}}
{{- $base := printf "boopd-scan-%s-db-bind" (index . 1) | trunc 54 | trimSuffix "-" -}}
{{- printf "%s-%s" $base (include "boopd.scan.bindJobSpec" . | sha256sum | trunc 8) -}}
{{- end }}

{{- define "boopd.scan.image" -}}
{{- printf "%s:%s" .Values.security.image.repository (.Values.security.image.tag | default (include "boopd.appVersion" .)) -}}
{{- end }}

{{/*
A runner's image: (list <root> <name> <runner>). trivy's defaults to
boop-trivy at the chart's version.
*/}}
{{- define "boopd.scan.runnerImage" -}}
{{- $ := index . 0 -}}
{{- $r := index . 2 -}}
{{- if $r.image -}}
{{- $r.image -}}
{{- else if eq (index . 1) "trivy" -}}
{{- printf "%s:%s" $.Values.security.trivyImage (include "boopd.appVersion" $) -}}
{{- else -}}
{{- fail (printf "boopd.runners.%s.image is required" (index . 1)) -}}
{{- end -}}
{{- end }}

{{/*
The artifacts credential Secret, as a dict of name -> keys; empty
without security or a credentialsSecretRef. The scan worker and the API
mount it.
*/}}
{{- define "boopd.artifactsSecrets" -}}
{{- $out := dict -}}
{{- if .Values.security.enabled -}}
{{- with (((.Values.boopd.store | default dict).artifacts | default dict).credentialsSecretRef | default dict).name -}}
{{- $_ := set $out . (list "access_key_id" "secret_access_key") -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
The Secrets the scan worker reads: each scan App's private key, the
artifacts credential and, with image effects on, each registry's pull
credential (the worker resolves tags with it and copies it into the
image Job's own Secret). Never a renovate App's key.
*/}}
{{- define "boopd.scan.configSecrets" -}}
{{- $out := include "boopd.artifactsSecrets" . | fromJson -}}
{{- range $name, $a := .Values.boopd.apps -}}
{{- if eq ($a.role | default "renovate") "scan" -}}
{{- with $a.privateKeySecretRef -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if include "boopd.scan.imagesEnabled" . -}}
{{- range $host, $r := .Values.boopd.security.images.registries -}}
{{- with ($r | default dict).credentialsSecretRef -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range $ref := include "boopd.scan.classifierKeys" . | fromJsonArray -}}
{{- $_ := set $out $ref.name (append (get $out $ref.name | default list) $ref.key | uniq) -}}
{{- end -}}
{{- with include "boopd.scan.langfuseKey" . | fromJson -}}
{{- $_ := set $out .name (append (get $out .name | default list) .key | uniq) -}}
{{- end -}}
{{- include "boopd.withTracingSecrets" (list . (toJson $out)) -}}
{{- end }}

{{/*
The Langfuse secret key's ref while Langfuse is on (security.enabled,
boopd.assessment.enabled and its langfuse.enabled), as JSON {name, key},
else {}; only the scan worker mounts it (DESIGN-0014 § Pipeline 2).
*/}}
{{- define "boopd.scan.langfuseKey" -}}
{{- $a := .Values.boopd.assessment | default dict -}}
{{- $l := $a.langfuse | default dict -}}
{{- $ref := $l.secretKeySecretRef | default dict -}}
{{- if and .Values.security.enabled $a.enabled $l.enabled $ref.name -}}
{{- toJson (dict "name" $ref.name "key" $ref.key) -}}
{{- else -}}
{}
{{- end -}}
{{- end }}

{{/*
The classifiers' api_key_secret_refs, with assessment on (security.enabled
and boopd.assessment.enabled), as a JSON list of {name, key}; only the
scan worker mounts them (IMPL-0007 17.11).
*/}}
{{- define "boopd.scan.classifierKeys" -}}
{{- $out := list -}}
{{- $a := .Values.boopd.assessment | default dict -}}
{{- if and .Values.security.enabled $a.enabled -}}
{{- range $name, $cl := $a.classifiers -}}
{{- with ($cl | default dict).apiKeySecretRef -}}
{{- $out = append $out . -}}
{{- end -}}
{{- range $e := ($cl | default dict).endpoints -}}
{{- with $e.apiKeySecretRef -}}
{{- $out = append $out . -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
The classifiers' endpoint URLs, with assessment on, as a JSON list of
{url, local}: the scan worker's egress policy allows each one's host.
*/}}
{{- define "boopd.scan.classifierEndpoints" -}}
{{- $out := list -}}
{{- $a := .Values.boopd.assessment | default dict -}}
{{- if and .Values.security.enabled $a.enabled -}}
{{- range $name, $cl := $a.classifiers -}}
{{- $cl = $cl | default dict -}}
{{- if $cl.endpoints -}}
{{- range $e := $cl.endpoints -}}
{{- $out = append $out (dict "url" $e.url "local" ($e.local | default false)) -}}
{{- end -}}
{{- else if $cl.url -}}
{{- $out = append $out (dict "url" $cl.url "local" ($cl.local | default false)) -}}
{{- else if eq $cl.provider "anthropic" -}}
{{- $out = append $out (dict "url" "https://api.anthropic.com" "local" false) -}}
{{- else if eq $cl.provider "systemone" -}}
{{- $out = append $out (dict "url" "https://api.typesafe.ai" "local" false) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/*
The NetworkPolicy egress rule to one URL, as JSON: a
`<service>.<namespace>.svc` host by its namespace, an IP address by
itself, any other host at the public addresses only; the URL's port, or
the scheme's (80 for http, else 443).
*/}}
{{- define "boopd.egressForURL" -}}
{{- $u := urlParse . -}}
{{- $host := $u.hostname | default (first (splitList ":" $u.host)) -}}
{{- $port := 443 -}}
{{- if eq $u.scheme "http" }}{{ $port = 80 }}{{ end -}}
{{- $parts := splitList ":" $u.host -}}
{{- if gt (len $parts) 1 }}{{ $port = last $parts | int }}{{ end -}}
{{- $labels := splitList "." $host -}}
{{- $to := list -}}
{{- if and (ge (len $labels) 3) (eq (index $labels 2) "svc") -}}
{{- $to = list (dict "namespaceSelector" (dict "matchLabels" (dict "kubernetes.io/metadata.name" (index $labels 1)))) -}}
{{- else if regexMatch "^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+$" $host -}}
{{- $to = list (dict "ipBlock" (dict "cidr" (printf "%s/32" $host))) -}}
{{- else -}}
{{- $to = list (dict "ipBlock" (dict "cidr" "0.0.0.0/0" "except" (list "10.0.0.0/8" "100.64.0.0/10" "127.0.0.0/8" "169.254.0.0/16" "172.16.0.0/12" "192.168.0.0/16"))) -}}
{{- end -}}
{{- toJson (dict "to" $to "ports" (list (dict "port" $port "protocol" "TCP"))) -}}
{{- end }}

{{/*
The egress rule to the tracing endpoint while tracing is on, as a JSON
list of NetworkPolicy egress rules (boopd.egressForURL); empty when off.
Every role that traces, and the UI, gets it.
*/}}
{{- define "boopd.tracingEgress" -}}
{{- $t := ((.Values.boopd.telemetry | default dict).tracing | default dict) -}}
{{- if and $t.enabled $t.endpoint -}}
{{- toJson (list (include "boopd.egressForURL" $t.endpoint | fromJson)) -}}
{{- else -}}
[]
{{- end -}}
{{- end }}

{{/*
The Jobs' egress rule to the tracing endpoint: boopd.tracingEgress while
tracing.jobs is on and no headersSecretRef is set, since a Job is
handed no headers (DESIGN-0014 OQ14); empty otherwise.
*/}}
{{- define "boopd.jobTracingEgress" -}}
{{- $t := ((.Values.boopd.telemetry | default dict).tracing | default dict) -}}
{{- $jobs := ternary true $t.jobs (kindIs "invalid" $t.jobs) -}}
{{- if and $jobs (not (($t.headersSecretRef | default dict).name)) -}}
{{- include "boopd.tracingEgress" . -}}
{{- else -}}
[]
{{- end -}}
{{- end }}

{{/*
The scan worker's egress rule to Langfuse while it is on, as a JSON
list (boopd.egressForURL); empty otherwise.
*/}}
{{- define "boopd.scan.langfuseEgress" -}}
{{- $a := .Values.boopd.assessment | default dict -}}
{{- $l := $a.langfuse | default dict -}}
{{- if and .Values.security.enabled $a.enabled $l.enabled $l.url -}}
{{- toJson (list (include "boopd.egressForURL" $l.url | fromJson)) -}}
{{- else -}}
[]
{{- end -}}
{{- end }}

{{/*
The scan worker's egress rules to the classifier endpoints, a JSON list
of NetworkPolicy egress rules (boopd.egressForURL), one per distinct
host and port.
*/}}
{{- define "boopd.scan.classifierEgress" -}}
{{- $out := list -}}
{{- range $e := include "boopd.scan.classifierEndpoints" . | fromJsonArray -}}
{{- $out = append $out (include "boopd.egressForURL" $e.url | fromJson) -}}
{{- end -}}
{{- toJson ($out | uniq) -}}
{{- end }}

{{/*
"true" when image effects are on (security.enabled and
boopd.security.images.enabled), else empty.
*/}}
{{- define "boopd.scan.imagesEnabled" -}}
{{- if and .Values.security.enabled ((((.Values.boopd.security | default dict).images) | default dict).enabled) -}}
true
{{- end -}}
{{- end }}

{{/*
Secret volumes and mounts for a dict of name -> keys:
(list <root> <json dict>).
*/}}
{{- define "boopd.secretVolumes" -}}
{{- range $name, $keys := index . 1 | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  secret:
    secretName: {{ $name }}
    defaultMode: 0440
    items:
      {{- range $keys }}
      - key: {{ . }}
        path: {{ . }}
      {{- end }}
{{- end }}
{{- end }}

{{- define "boopd.secretMounts" -}}
{{- $dir := (index . 0).Values.boopd.secretsDir -}}
{{- range $name, $_ := index . 1 | fromJson }}
- name: {{ include "boopd.secretVolumeName" $name }}
  mountPath: {{ printf "%s/%s" $dir $name }}
  readOnly: true
{{- end }}
{{- end }}

{{/*
Render guards for security.enabled: the store and its object store.
*/}}
{{- define "boopd.scan.validate" -}}
{{- if .Values.security.enabled -}}
{{- if not .Values.store.enabled -}}
{{- fail "security.enabled needs store.enabled: findings are recorded in the store" -}}
{{- end -}}
{{- if not ((.Values.boopd.store | default dict).artifacts | default dict).bucket -}}
{{- fail "security.enabled needs boopd.store.artifacts.bucket: SBOMs and scanner output are kept in the object store" -}}
{{- end -}}
{{- $as := .Values.security.artifactsSecret -}}
{{- if $as.create -}}
{{- if not (((.Values.boopd.store.artifacts | default dict).credentialsSecretRef | default dict).name) -}}
{{- fail "security.artifactsSecret.create needs boopd.store.artifacts.credentialsSecretRef.name: the Secret's name" -}}
{{- end -}}
{{- if not (and $as.accessKeyId $as.secretAccessKey) -}}
{{- fail "security.artifactsSecret.create needs security.artifactsSecret.accessKeyId and secretAccessKey" -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
The push API (IMPL-0007 11.6): a root context for its Temporal env and
credentials, the worker's with importApi.temporalOidc's client when set,
and its render guard. The binary refuses to start without a push source
that names a writer, so the chart fails first.
*/}}
{{- define "boopd.importApi.temporalValues" -}}
{{- $v := deepCopy .Values -}}
{{- with .Values.importApi.temporalOidc.clientId -}}
{{- $_ := set $v.temporal.auth.oidc "clientId" . -}}
{{- end -}}
{{- with .Values.importApi.temporalOidc.existingSecret -}}
{{- $_ := set $v.temporal.auth.oidc "existingSecret" . -}}
{{- end -}}
{{- toJson $v -}}
{{- end }}

{{- define "boopd.importApi.validate" -}}
{{- if .Values.importApi.enabled -}}
{{- if not .Values.security.enabled -}}
{{- fail "importApi.enabled needs security.enabled: imported findings are security data" -}}
{{- end -}}
{{- $writers := false -}}
{{- range $_, $s := .Values.boopd.sources -}}
{{- if and $s (eq ($s.mode | default "") "push") $s.writers -}}
{{- $writers = true -}}
{{- end -}}
{{- end -}}
{{- if not $writers -}}
{{- fail "importApi.enabled needs a source in boopd.sources with mode push and a writer" -}}
{{- end -}}
{{- end -}}
{{- if and (or .Values.importApi.ingress.enabled .Values.importApi.httpRoute.enabled) (not .Values.importApi.enabled) -}}
{{- fail "importApi.ingress and importApi.httpRoute need importApi.enabled" -}}
{{- end -}}
{{- end }}
