{{/*
boopd.hcl, the worker's config file (ADR-0004, DESIGN-0001 § API /
Interface Changes), rendered from .Values.boopd. The values mirror the
blocks internal/config decodes; docs/config.md is the reference and
examples/boopd.hcl a complete file. `boopd config validate` checks the
rendered file in CI.
*/}}

{{/*
An HCL literal for any value. JSON is valid HCL expression syntax; the
only difference that matters is template interpolation, so "${" and
"%{" are escaped.
*/}}
{{- define "boopd.hclValue" -}}
{{- toRawJson . | replace "${" "$${" | replace "%{" "%%{" -}}
{{- end }}

{{/*
Optional attributes: (list <map> (list "valueKey:hcl_name" ...) <indent>).
A key that is absent, null, the empty string or an empty list is
omitted, so the config's own defaults apply; false and 0 are kept.
*/}}
{{- define "boopd.hclAttrs" -}}
{{- $m := index . 0 | default dict -}}
{{- $pad := repeat (int (index . 2)) " " -}}
{{- range $pair := index . 1 -}}
{{- $k := first (splitList ":" $pair) -}}
{{- if hasKey $m $k -}}
{{- $v := get $m $k -}}
{{- if not (or (kindIs "invalid" $v) (and (kindIs "string" $v) (eq $v "")) (and (kindIs "slice" $v) (empty $v))) }}
{{ $pad }}{{ last (splitList ":" $pair) }} = {{ include "boopd.hclValue" $v }}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
A free block of Renovate options: (list <map> <indent>), one attribute
per key.
*/}}
{{- define "boopd.hclFree" -}}
{{- $pad := repeat (int (index . 1)) " " -}}
{{- range $k, $v := index . 0 }}
{{ $pad }}{{ $k }} = {{ include "boopd.hclValue" $v }}
{{- end -}}
{{- end }}

{{/*
A secret_ref block: (list <block name> <map> <indent>).
*/}}
{{- define "boopd.hclSecretRef" -}}
{{- $pad := repeat (int (index . 2)) " " -}}
{{- $ref := index . 1 }}
{{ $pad }}{{ index . 0 }} {
{{ $pad }}  name = {{ include "boopd.hclValue" $ref.name }}
{{ $pad }}  key  = {{ include "boopd.hclValue" $ref.key }}
{{ $pad }}}
{{- end }}

{{/*
The Redis URL Secret the config names: the explicit
boopd.renovate.redisSecretRef, else the redis subchart's when enabled and
it owns the password. JSON; "{}" when there is none.
*/}}
{{- define "boopd.redisSecretRef" -}}
{{- $ref := .Values.boopd.renovate.redisSecretRef | default dict -}}
{{- if $ref.name -}}
{{- toJson $ref -}}
{{- else if and .Values.redis.enabled (not .Values.redis.auth.existingSecret) -}}
{{- toJson (dict "name" (printf "%s-redis-auth" .Release.Name) "key" "url") -}}
{{- else -}}
{}
{{- end -}}
{{- end }}

{{/*
The password-only Secret for the redis subchart's URL: with
redis.auth.existingSecret, boopd builds the URL from redis_url and this
ref. An explicit boopd.renovate.redisSecretRef wins. JSON; "{}" when
there is none.
*/}}
{{- define "boopd.redisPasswordRef" -}}
{{- $explicit := (.Values.boopd.renovate.redisSecretRef | default dict).name -}}
{{- if and .Values.redis.enabled .Values.redis.auth.existingSecret (not $explicit) -}}
{{- toJson (dict "name" .Values.redis.auth.existingSecret "key" .Values.redis.auth.existingSecretKey) -}}
{{- else -}}
{}
{{- end -}}
{{- end }}

{{/*
Renovate's global options: the configured ones plus, with the redis
subchart, the key prefix its ACL user is limited to.
*/}}
{{- define "boopd.renovateGlobal" -}}
{{- $g := deepCopy (.Values.boopd.renovate.global | default dict) -}}
{{- if and .Values.redis.enabled (not (hasKey $g "redisPrefix")) -}}
{{- $_ := set $g "redisPrefix" .Values.redis.keyPrefix -}}
{{- end -}}
{{- toJson $g -}}
{{- end }}

{{- define "boopd.configFile" -}}
{{- $c := .Values.boopd -}}
# Rendered by the boopd chart from .Values.boopd; see examples/boopd.hcl.
secrets_dir = {{ include "boopd.hclValue" $c.secretsDir }}

renovate {
{{- include "boopd.hclAttrs" (list $c.renovate (list "image:image" "configPaths:config_paths" "sharedPreset:shared_preset" "logLevel:log_level" "dryRun:dry_run" "gitAuthor:git_author") 2) }}
{{- with include "boopd.renovateGlobal" . | fromJson }}

  global {
{{- include "boopd.hclFree" (list . 4) }}
  }
{{- end }}
{{- with include "boopd.redisSecretRef" . | fromJson }}
{{ include "boopd.hclSecretRef" (list "redis_secret_ref" . 2) }}
{{- end }}
{{- with include "boopd.redisPasswordRef" . | fromJson }}
  redis_url = {{ include "boopd.hclValue" (printf "redis://renovate@%s-redis.%s.svc:6379" $.Release.Name $.Release.Namespace) }}
{{ include "boopd.hclSecretRef" (list "redis_password_secret_ref" . 2) }}
{{- end }}
}

runs {
  namespace = {{ include "boopd.hclValue" ($c.runs.namespace | default .Release.Namespace) }}
{{- include "boopd.hclAttrs" (list $c.runs (list "pendingTimeout:pending_timeout" "maxConcurrent:max_concurrent" "hostUsers:host_users") 2) }}
}
{{- with $c.ingest }}

ingest {
{{- include "boopd.hclAttrs" (list . (list "path:path" "settle:settle" "minInterval:min_interval" "auditEvery:audit_every") 2) }}
}
{{- end }}
{{- with .Values.store }}
{{- if .enabled }}
{{- $ref := dict "name" .existingSecret }}

store {
  enabled = true
{{- include "boopd.hclSecretRef" (list "owner_dsn_secret_ref" (merge (dict "key" .keys.owner) $ref) 2) }}
{{- include "boopd.hclSecretRef" (list "dsn_secret_ref" (merge (dict "key" .keys.worker) $ref) 2) }}
{{- include "boopd.hclSecretRef" (list "ingest_dsn_secret_ref" (merge (dict "key" .keys.ingest) $ref) 2) }}
{{- include "boopd.hclSecretRef" (list "ro_dsn_secret_ref" (merge (dict "key" .keys.ro) $ref) 2) }}
{{- if $.Values.security.enabled }}
{{- include "boopd.hclSecretRef" (list "scan_dsn_secret_ref" (merge (dict "key" .keys.scan) $ref) 2) }}
{{- include "boopd.hclSecretRef" (list "import_dsn_secret_ref" (merge (dict "key" .keys.import) $ref) 2) }}
{{- end }}
{{- with ($c.store | default dict).retention }}

  retention {
{{- include "boopd.hclAttrs" (list . (list "events:events" "deliveryPayloads:delivery_payloads" "offboarded:offboarded" "findingsResolved:findings_resolved" "scans:scans" "sbomObjects:sbom_objects" "scanObjects:scan_objects") 4) }}
  }
{{- end }}
{{- if $.Values.security.enabled }}
{{- with ($c.store | default dict).artifacts }}

  artifacts {
    bucket = {{ include "boopd.hclValue" (required "boopd.store.artifacts.bucket is required with security.enabled" .bucket) }}
{{- include "boopd.hclAttrs" (list . (list "endpoint:endpoint" "region:region" "pathStyle:path_style" "requestChecksum:request_checksum" "responseChecksum:response_checksum") 4) }}
{{- with (.credentialsSecretRef | default dict).name }}
    credentials_secret_ref {
      name = {{ include "boopd.hclValue" . }}
    }
{{- end }}
  }
{{- end }}
{{- end }}
}
{{- end }}
{{- end }}
{{- if .Values.api.enabled }}
{{- $a := $c.api | default dict }}

api {
  auth {
{{- include "boopd.hclAttrs" (list $a.auth (list "issuer:issuer" "audience:audience" "nameClaim:name_claim" "groupsClaim:groups_claim") 4) }}
  }
  authz_file = "/etc/boopd/authz.yaml"
{{- include "boopd.hclAttrs" (list $a (list "statusPublic:status_public") 2) }}
}
{{- end }}
{{- if .Values.security.enabled }}

security {
  enabled = true
{{- $sec := $c.security | default dict }}
{{- with $sec.effects }}

  effects {
{{- include "boopd.hclAttrs" (list . (list "enabled:enabled" "maxRules:max_rules") 4) }}
  }
{{- end }}
{{- with $sec.annotate }}

  annotate {
{{- include "boopd.hclAttrs" (list . (list "private:private" "public:public" "label:label") 4) }}
  }
{{- end }}
{{- with $sec.images }}

  images {
{{- include "boopd.hclAttrs" (list . (list "enabled:enabled" "platforms:platforms" "maxImageSize:max_image_size" "maxConcurrent:max_concurrent" "tagTTL:tag_ttl" "retention:retention" "allow:allow") 4) }}
{{- range $host, $r := .registries }}
{{- if $r }}

    registry {{ include "boopd.hclValue" $host }} {
{{- include "boopd.hclAttrs" (list $r (list "mirror:mirror" "private:private") 6) }}
{{- with $r.credentialsSecretRef }}
{{- include "boopd.hclSecretRef" (list "credentials_secret_ref" (dict "name" (required (printf "boopd.security.images.registries.%s.credentialsSecretRef.name is required" $host) .name) "key" (required (printf "boopd.security.images.registries.%s.credentialsSecretRef.key is required" $host) .key)) 6) }}
{{- end }}
    }
{{- end }}
{{- end }}
  }
{{- end }}
}
{{- $sc := $c.scans | default dict }}

scans {
  namespace = {{ include "boopd.hclValue" (include "boopd.scan.namespace" .) }}
{{- include "boopd.hclAttrs" (list $sc (list "maxConcurrent:max_concurrent" "cadence:cadence" "pendingTimeout:pending_timeout" "settle:settle" "minInterval:min_interval" "maxTarball:max_tarball" "includeForks:include_forks") 2) }}
{{- with $sc.exclude }}

  exclude {
{{- include "boopd.hclAttrs" (list . (list "owners:owners" "repos:repos") 4) }}
  }
{{- end }}
}
{{- range $name, $r := $c.runners }}
{{- if $r }}

runner {{ include "boopd.hclValue" $name }} {
  image = {{ include "boopd.hclValue" (include "boopd.scan.runnerImage" (list $ $name $r)) }}
{{- include "boopd.hclAttrs" (list $r (list "phase:phase" "format:format" "scanners:scanners") 2) }}
{{- with $r.db }}

  db {
{{- include "boopd.hclAttrs" (list . (list "checkEvery:check_every" "maxAge:max_age" "volumeSize:volume_size") 4) }}
  }
{{- end }}
}
{{- end }}
{{- end }}
{{- range $name, $s := $c.sources }}
{{- if $s }}

source {{ include "boopd.hclValue" $name }} {
{{- include "boopd.hclAttrs" (list $s (list "adapter:adapter" "mode:mode" "every:every" "staleAfter:stale_after" "endpoint:endpoint" "app:app") 2) }}
{{- range $s.writers }}

  writer {
{{- include "boopd.hclAttrs" (list . (list "issuer:issuer" "audience:audience" "claim:claim" "owners:owners" "formats:formats") 4) }}
  }
{{- end }}
{{- with $s.limits }}

  limits {
{{- include "boopd.hclAttrs" (list . (list "maxDocument:max_document" "maxComponents:max_components" "maxFindings:max_findings" "perHour:per_hour") 4) }}
  }
{{- end }}
}
{{- end }}
{{- end }}
{{- range $name, $p := $c.securityPolicies }}
{{- if $p }}

security_policy {{ include "boopd.hclValue" $name }} {
{{- include "boopd.hclAttrs" (list $p (list "mode:mode" "slots:slots" "reservedRoutine:reserved_routine" "overflow:overflow" "minTier:min_tier" "epssPromote:epss_promote" "introducesDemote:introduces_demote" "renovateAlerts:renovate_alerts" "maxFindingsAge:max_findings_age" "maxDBAge:max_db_age") 2) }}
}
{{- end }}
{{- end }}
{{- range $c.policyRules }}

policy_rule {
{{- include "boopd.hclAttrs" (list . (list "owners:owners" "repos:repos" "policy:policy") 2) }}
}
{{- end }}
{{- with $c.defaultSecurityPolicy }}

default_security_policy = {{ include "boopd.hclValue" . }}
{{- end }}
{{- with $c.assessment }}
{{- if .enabled }}

assessment {
  enabled = true
{{- include "boopd.hclAttrs" (list . (list "usePublic:use_public" "usePrivate:use_private" "shadow:shadow" "maxPerDay:max_per_day" "maxInputBytes:max_input_bytes") 2) }}
{{- if kindIs "slice" .publicRegistries }}
  public_registries = {{ include "boopd.hclValue" .publicRegistries }}
{{- end }}
{{- range $name, $cl := .classifiers }}

  classifier {{ include "boopd.hclValue" $name }} {
    provider = {{ include "boopd.hclValue" (required (printf "boopd.assessment.classifiers.%s.provider is required" $name) $cl.provider) }}
    model    = {{ include "boopd.hclValue" (required (printf "boopd.assessment.classifiers.%s.model is required" $name) $cl.model) }}
{{- include "boopd.hclAttrs" (list $cl (list "url:url" "local:local" "use:use" "allowPrivate:allow_private" "maxSpendPerDay:max_spend_per_day" "inputPricePerMtok:input_price_per_mtok" "outputPricePerMtok:output_price_per_mtok") 4) }}
{{- with $cl.apiKeySecretRef }}
{{- include "boopd.hclSecretRef" (list "api_key_secret_ref" . 4) }}
{{- end }}
{{- range $e := $cl.endpoints }}

    endpoint {{ include "boopd.hclValue" (required (printf "boopd.assessment.classifiers.%s.endpoints[].name is required" $name) $e.name) }} {
      url = {{ include "boopd.hclValue" (required (printf "boopd.assessment.classifiers.%s.endpoints[].url is required" $name) $e.url) }}
{{- include "boopd.hclAttrs" (list $e (list "model:model" "local:local") 6) }}
{{- with $e.apiKeySecretRef }}
{{- include "boopd.hclSecretRef" (list "api_key_secret_ref" . 6) }}
{{- end }}
    }
{{- end }}
  }
{{- end }}
{{- with .langfuse }}
{{- if .enabled }}

  langfuse {
    enabled = true
    url     = {{ include "boopd.hclValue" (required "boopd.assessment.langfuse.url is required with langfuse.enabled" .url) }}
{{- include "boopd.hclAttrs" (list . (list "projectId:project_id" "publicKey:public_key" "captureContent:capture_content" "environment:environment") 4) }}
{{- with .secretKeySecretRef }}
{{- if .name }}
{{- include "boopd.hclSecretRef" (list "secret_key_secret_ref" . 4) }}
{{- end }}
{{- end }}
  }
{{- end }}
{{- end }}
}
{{- end }}
{{- end }}
{{- end }}
{{- with ((.Values.boopd.telemetry | default dict).tracing) }}
{{- if .enabled }}

telemetry {
  tracing {
    enabled  = true
    endpoint = {{ include "boopd.hclValue" (required "boopd.telemetry.tracing.endpoint is required with tracing.enabled" .endpoint) }}
{{- include "boopd.hclAttrs" (list . (list "protocol:protocol" "sampler:sampler" "jobs:jobs") 4) }}
{{- if not (or (kindIs "invalid" .samplerArg) (eq (toString .samplerArg) "")) }}
    sampler_arg = {{ .samplerArg | float64 }}
{{- end }}
{{- with .resourceAttributes }}
    resource_attributes = {{ include "boopd.hclValue" . }}
{{- end }}
{{- with .headersSecretRef }}
{{- if .name }}
{{- include "boopd.hclSecretRef" (list "headers_secret_ref" . 4) }}
{{- end }}
{{- end }}
  }
}
{{- end }}
{{- end }}
{{- with .Values.sandbox }}
{{- if .enabled }}

sandbox {
  runtime_class   = {{ include "boopd.hclValue" (required "sandbox.runtimeClass is required with sandbox.enabled" .runtimeClass) }}
  service_account = {{ include "boopd.hclValue" .serviceAccount.name }}
{{- include "boopd.hclAttrs" (list . (list "nodeSelector:node_selector" "egressAllow:egress_allow" "floorMode:floor_mode" "floorAdd:floor_add" "pendingTimeout:pending_timeout" "checkRuntimeClass:check_runtime_class") 2) }}
{{- with .tokenPermissions }}
  token_permissions = {{ include "boopd.hclValue" . }}
{{- end }}
{{- range .tolerations }}
  toleration {
{{- include "boopd.hclAttrs" (list . (list "key:key" "operator:operator" "value:value" "effect:effect" "tolerationSeconds:toleration_seconds") 4) }}
  }
{{- end }}
}
{{- end }}
{{- end }}
{{- range $name, $p := $c.profiles }}
{{- $p = $p | default dict }}

profile {{ include "boopd.hclValue" $name }} {
{{- include "boopd.hclAttrs" (list $p (list "inherit:inherit" "sandboxed:sandboxed" "unsafeExecutions:unsafe_executions" "egressAllow:egress_allow") 2) }}
{{- with $p.pod }}
  pod {
{{- include "boopd.hclAttrs" (list . (list "runtimeClassName:runtime_class_name" "labels:labels" "annotations:annotations" "nodeSelector:node_selector" "terminationGracePeriodSeconds:termination_grace_period_seconds" "workSizeLimit:work_size_limit") 4) }}
{{- with .resources }}
    resources {
{{- include "boopd.hclAttrs" (list . (list "requests:requests" "limits:limits") 6) }}
    }
{{- end }}
{{- range .tolerations }}
    toleration {
{{- include "boopd.hclAttrs" (list . (list "key:key" "operator:operator" "value:value" "effect:effect" "tolerationSeconds:toleration_seconds") 6) }}
    }
{{- end }}
  }
{{- end }}
{{- with $p.renovate }}
  renovate {
{{- include "boopd.hclFree" (list . 4) }}
  }
{{- end }}
}
{{- end }}

order           = {{ include "boopd.hclValue" $c.order }}
default_profile = {{ include "boopd.hclValue" $c.defaultProfile }}
unknown_profile = {{ include "boopd.hclValue" $c.unknownProfile }}
{{- range $c.profileRules }}

profile_rule {
{{- include "boopd.hclAttrs" (list . (list "extends:extends" "managers:managers" "profile:profile") 2) }}
}
{{- end }}
{{- range $name, $a := $c.apps }}

app {{ include "boopd.hclValue" $name }} {
{{- include "boopd.hclAttrs" (list $a (list "role:role" "endpoint:endpoint" "appId:app_id" "installations:installations" "cadence:cadence" "scheduleCadence:schedule_cadence" "permissions:permissions") 2) }}
{{ include "boopd.hclSecretRef" (list "private_key_secret_ref" (required (printf "boopd.apps.%s.privateKeySecretRef is required" $name) $a.privateKeySecretRef) 2) }}
{{- with $a.discovery }}

  discovery {
{{- include "boopd.hclAttrs" (list . (list "every:every" "probe:probe" "skipForks:skip_forks" "skipArchived:skip_archived") 4) }}
  }
{{- end }}
{{- with $a.budget }}

  budget {
{{- include "boopd.hclAttrs" (list . (list "reserveFraction:reserve_fraction" "maxConcurrentRuns:max_concurrent_runs" "defaultEstimate:default_estimate") 4) }}
  }
{{- end }}
{{- with $a.webhook }}

  webhook {
{{- include "boopd.hclAttrs" (list . (list "bot:bot") 4) }}
{{- include "boopd.hclSecretRef" (list "secret_ref" (required (printf "boopd.apps.%s.webhook.secretRef is required" $name) .secretRef) 4) }}
  }
{{- end }}
}
{{- end }}
{{ end }}
