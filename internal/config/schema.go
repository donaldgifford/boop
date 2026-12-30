/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package config

import "github.com/hashicorp/hcl/v2"

// The structs below mirror the file block for block; gohcl decodes into
// them and rejects unknown attributes and blocks. Values that need a
// positioned diagnostic after decode carry their range (attr_value_range,
// def_range), and durations, enums and lists checked per element stay
// expressions until build evaluates them.

type fileSchema struct {
	SecretsDir      *string            `hcl:"secrets_dir,optional"`
	SecretsDirRange hcl.Range          `hcl:"secrets_dir,attr_value_range"`
	Renovate        renovateBlock      `hcl:"renovate,block"`
	Runs            runsBlock          `hcl:"runs,block"`
	Profiles        []profileBlock     `hcl:"profile,block"`
	Order           hcl.Expression     `hcl:"order"`
	DefaultProfile  string             `hcl:"default_profile"`
	UnknownProfile  string             `hcl:"unknown_profile"`
	ProfileRules    []profileRuleBlock `hcl:"profile_rule,block"`
	Sandbox         *sandboxBlock      `hcl:"sandbox,block"`
	Ingest          *ingestBlock       `hcl:"ingest,block"`
	Store           *storeBlock        `hcl:"store,block"`
	API             *apiBlock          `hcl:"api,block"`
	Security        *securityBlock     `hcl:"security,block"`
	Scans           *scansBlock        `hcl:"scans,block"`
	Runners         []runnerBlock      `hcl:"runner,block"`
	Sources         []sourceBlock      `hcl:"source,block"`
	Apps            []appBlock         `hcl:"app,block"`

	Assessment            *assessmentBlock      `hcl:"assessment,block"`
	Telemetry             *telemetryBlock       `hcl:"telemetry,block"`
	SecurityPolicies      []securityPolicyBlock `hcl:"security_policy,block"`
	PolicyRules           []policyRuleBlock     `hcl:"policy_rule,block"`
	DefaultSecurityPolicy *string               `hcl:"default_security_policy,optional"`
	DefaultPolicyRange    hcl.Range             `hcl:"default_security_policy,attr_value_range"`
}

// assessmentBlock is update assessment (DESIGN-0011 § boopd.hcl).
type assessmentBlock struct {
	Enabled            *bool             `hcl:"enabled,optional"`
	Classifiers        []classifierBlock `hcl:"classifier,block"`
	UsePublic          *string           `hcl:"use_public,optional"`
	UsePublicRange     hcl.Range         `hcl:"use_public,attr_value_range"`
	UsePrivate         *string           `hcl:"use_private,optional"`
	UsePrivateRange    hcl.Range         `hcl:"use_private,attr_value_range"`
	Shadow             []string          `hcl:"shadow,optional"`
	ShadowRange        hcl.Range         `hcl:"shadow,attr_value_range"`
	PublicRegistries   hcl.Expression    `hcl:"public_registries,optional"`
	MaxPerDay          *int              `hcl:"max_per_day,optional"`
	MaxPerDayRange     hcl.Range         `hcl:"max_per_day,attr_value_range"`
	MaxInputBytes      *int              `hcl:"max_input_bytes,optional"`
	MaxInputBytesRange hcl.Range         `hcl:"max_input_bytes,attr_value_range"`
	Langfuse           *langfuseBlock    `hcl:"langfuse,block"`
	DefRange           hcl.Range         `hcl:",def_range"`
}

// langfuseBlock records classifier calls in Langfuse (DESIGN-0014
// § boopd.hcl).
type langfuseBlock struct {
	Enabled            *bool           `hcl:"enabled,optional"`
	URL                *string         `hcl:"url,optional"`
	URLRange           hcl.Range       `hcl:"url,attr_value_range"`
	ProjectID          *string         `hcl:"project_id,optional"`
	PublicKey          *string         `hcl:"public_key,optional"`
	CaptureContent     *bool           `hcl:"capture_content,optional"`
	Environment        *string         `hcl:"environment,optional"`
	Scores             *bool           `hcl:"scores,optional"`
	SecretKeySecretRef *secretRefBlock `hcl:"secret_key_secret_ref,block"`
	DefRange           hcl.Range       `hcl:",def_range"`
}

// telemetryBlock is the process telemetry beside metrics (DESIGN-0014).
type telemetryBlock struct {
	Tracing  *tracingBlock `hcl:"tracing,block"`
	DefRange hcl.Range     `hcl:",def_range"`
}

// tracingBlock is pipeline 1: OpenTelemetry traces to an OTLP endpoint.
type tracingBlock struct {
	Enabled            *bool             `hcl:"enabled,optional"`
	Endpoint           *string           `hcl:"endpoint,optional"`
	EndpointRange      hcl.Range         `hcl:"endpoint,attr_value_range"`
	Protocol           *string           `hcl:"protocol,optional"`
	ProtocolRange      hcl.Range         `hcl:"protocol,attr_value_range"`
	Sampler            *string           `hcl:"sampler,optional"`
	SamplerRange       hcl.Range         `hcl:"sampler,attr_value_range"`
	SamplerArg         *float64          `hcl:"sampler_arg,optional"`
	SamplerArgRange    hcl.Range         `hcl:"sampler_arg,attr_value_range"`
	ResourceAttributes map[string]string `hcl:"resource_attributes,optional"`
	Jobs               *bool             `hcl:"jobs,optional"`
	HeadersSecretRef   *secretRefBlock   `hcl:"headers_secret_ref,block"`
	DefRange           hcl.Range         `hcl:",def_range"`
}

// classifierBlock is one classifier: a model and where it is served.
// url, local and api_key_secret_ref are shorthand for one endpoint.
type classifierBlock struct {
	Name            string          `hcl:"name,label"`
	Provider        string          `hcl:"provider"`
	ProviderRange   hcl.Range       `hcl:"provider,attr_value_range"`
	Model           string          `hcl:"model"`
	ModelRange      hcl.Range       `hcl:"model,attr_value_range"`
	URL             *string         `hcl:"url,optional"`
	URLRange        hcl.Range       `hcl:"url,attr_value_range"`
	Local           *bool           `hcl:"local,optional"`
	APIKeySecretRef *secretRefBlock `hcl:"api_key_secret_ref,block"`
	Endpoints       []endpointBlock `hcl:"endpoint,block"`
	Use             []string        `hcl:"use,optional"`
	UseRange        hcl.Range       `hcl:"use,attr_value_range"`
	AllowPrivate    *bool           `hcl:"allow_private,optional"`
	MaxSpendPerDay  *float64        `hcl:"max_spend_per_day,optional"`
	MaxSpendRange   hcl.Range       `hcl:"max_spend_per_day,attr_value_range"`
	InputPrice      *float64        `hcl:"input_price_per_mtok,optional"`
	InputPriceRange hcl.Range       `hcl:"input_price_per_mtok,attr_value_range"`
	OutputPrice     *float64        `hcl:"output_price_per_mtok,optional"`
	OutPriceRange   hcl.Range       `hcl:"output_price_per_mtok,attr_value_range"`
	DefRange        hcl.Range       `hcl:",def_range"`
}

// endpointBlock is one place a classifier's model is served.
type endpointBlock struct {
	Name            string          `hcl:"name,label"`
	URL             string          `hcl:"url"`
	URLRange        hcl.Range       `hcl:"url,attr_value_range"`
	Model           *string         `hcl:"model,optional"`
	Local           *bool           `hcl:"local,optional"`
	APIKeySecretRef *secretRefBlock `hcl:"api_key_secret_ref,block"`
	DefRange        hcl.Range       `hcl:",def_range"`
}

// securityPolicyBlock is one named policy (DESIGN-0010 § boopd.hcl):
// which updates become pull requests, and how many.
type securityPolicyBlock struct {
	Name                 string         `hcl:"name,label"`
	Mode                 hcl.Expression `hcl:"mode,optional"`
	Slots                *int           `hcl:"slots,optional"`
	SlotsRange           hcl.Range      `hcl:"slots,attr_value_range"`
	ReservedRoutine      *int           `hcl:"reserved_routine,optional"`
	ReservedRoutineRange hcl.Range      `hcl:"reserved_routine,attr_value_range"`
	Overflow             *int           `hcl:"overflow,optional"`
	OverflowRange        hcl.Range      `hcl:"overflow,attr_value_range"`
	MinTier              hcl.Expression `hcl:"min_tier,optional"`
	EPSSPromote          *float64       `hcl:"epss_promote,optional"`
	EPSSPromoteRange     hcl.Range      `hcl:"epss_promote,attr_value_range"`
	IntroducesDemote     *bool          `hcl:"introduces_demote,optional"`
	RenovateAlerts       hcl.Expression `hcl:"renovate_alerts,optional"`
	MaxFindingsAge       hcl.Expression `hcl:"max_findings_age,optional"`
	MaxDBAge             hcl.Expression `hcl:"max_db_age,optional"`
	DefRange             hcl.Range      `hcl:",def_range"`
}

// policyRuleBlock selects a policy by owner and repository.
type policyRuleBlock struct {
	Owners      []string  `hcl:"owners,optional"`
	Repos       []string  `hcl:"repos,optional"`
	ReposRange  hcl.Range `hcl:"repos,attr_value_range"`
	Policy      string    `hcl:"policy"`
	PolicyRange hcl.Range `hcl:"policy,attr_value_range"`
	DefRange    hcl.Range `hcl:",def_range"`
}

// storeBlock is the Postgres product store (DESIGN-0004 § boopd.hcl).
// Each role reads only its own DSN.
type storeBlock struct {
	Enabled            *bool           `hcl:"enabled,optional"`
	OwnerDSNSecretRef  *secretRefBlock `hcl:"owner_dsn_secret_ref,block"`
	DSNSecretRef       *secretRefBlock `hcl:"dsn_secret_ref,block"`
	IngestDSNSecretRef *secretRefBlock `hcl:"ingest_dsn_secret_ref,block"`
	RODSNSecretRef     *secretRefBlock `hcl:"ro_dsn_secret_ref,block"`
	ScanDSNSecretRef   *secretRefBlock `hcl:"scan_dsn_secret_ref,block"`
	ImportDSNSecretRef *secretRefBlock `hcl:"import_dsn_secret_ref,block"`
	Retention          *retentionBlock `hcl:"retention,block"`
	Artifacts          *artifactsBlock `hcl:"artifacts,block"`
	DefRange           hcl.Range       `hcl:",def_range"`
}

// artifactsBlock is store.artifacts: the object store for SBOMs, raw
// scanner output and imported documents (DESIGN-0006 § Object storage).
type artifactsBlock struct {
	Endpoint              *string                 `hcl:"endpoint,optional"`
	EndpointRange         hcl.Range               `hcl:"endpoint,attr_value_range"`
	Bucket                string                  `hcl:"bucket"`
	BucketRange           hcl.Range               `hcl:"bucket,attr_value_range"`
	Region                *string                 `hcl:"region,optional"`
	CredentialsSecretRef  *credentialsSecretBlock `hcl:"credentials_secret_ref,block"`
	PathStyle             *bool                   `hcl:"path_style,optional"`
	RequestChecksum       *string                 `hcl:"request_checksum,optional"`
	RequestChecksumRange  hcl.Range               `hcl:"request_checksum,attr_value_range"`
	ResponseChecksum      *string                 `hcl:"response_checksum,optional"`
	ResponseChecksumRange hcl.Range               `hcl:"response_checksum,attr_value_range"`
	DefRange              hcl.Range               `hcl:",def_range"`
}

// credentialsSecretBlock names a Secret holding an access key pair under
// fixed keys (ArtifactsAccessKeyIDKey, ArtifactsSecretAccessKeyKey).
type credentialsSecretBlock struct {
	Name      string    `hcl:"name"`
	NameRange hcl.Range `hcl:"name,attr_value_range"`
	DefRange  hcl.Range `hcl:",def_range"`
}

// securityBlock turns on the security data (ADR-0010, DESIGN-0006):
// findings, SBOMs and the features built on them.
type securityBlock struct {
	Enabled  *bool          `hcl:"enabled,optional"`
	Effects  *effectsBlock  `hcl:"effects,block"`
	Annotate *annotateBlock `hcl:"annotate,block"`
	Images   *imagesBlock   `hcl:"images,block"`
	DefRange hcl.Range      `hcl:",def_range"`
}

// effectsBlock is security.effects (DESIGN-0009 § boopd.hcl): which
// findings each proposed update fixes, and the cap on the package rules
// generated from them per run.
type effectsBlock struct {
	Enabled       *bool     `hcl:"enabled,optional"`
	MaxRules      *int      `hcl:"max_rules,optional"`
	MaxRulesRange hcl.Range `hcl:"max_rules,attr_value_range"`
	DefRange      hcl.Range `hcl:",def_range"`
}

// annotateBlock is security.annotate (DESIGN-0009 § What is disclosed):
// what the generated rules put on a pull request, by the repository's
// visibility.
type annotateBlock struct {
	Private    hcl.Expression `hcl:"private,optional"`
	Public     hcl.Expression `hcl:"public,optional"`
	Label      *string        `hcl:"label,optional"`
	LabelRange hcl.Range      `hcl:"label,attr_value_range"`
	DefRange   hcl.Range      `hcl:",def_range"`
}

// apiBlock configures the API role (DESIGN-0004 § boopd.hcl).
type apiBlock struct {
	Auth           *apiAuthBlock `hcl:"auth,block"`
	AuthzFile      *string       `hcl:"authz_file,optional"`
	AuthzFileRange hcl.Range     `hcl:"authz_file,attr_value_range"`
	StatusPublic   *bool         `hcl:"status_public,optional"`
	DefRange       hcl.Range     `hcl:",def_range"`
}

// apiAuthBlock is api.auth: OIDC access-token verification.
type apiAuthBlock struct {
	Issuer        string    `hcl:"issuer"`
	IssuerRange   hcl.Range `hcl:"issuer,attr_value_range"`
	Audience      string    `hcl:"audience"`
	AudienceRange hcl.Range `hcl:"audience,attr_value_range"`
	NameClaim     *string   `hcl:"name_claim,optional"`
	GroupsClaim   *string   `hcl:"groups_claim,optional"`
}

// retentionBlock is store.retention (DESIGN-0004 § Retention, OQ6).
type retentionBlock struct {
	Events           hcl.Expression `hcl:"events,optional"`
	DeliveryPayloads hcl.Expression `hcl:"delivery_payloads,optional"`
	Offboarded       hcl.Expression `hcl:"offboarded,optional"`
	// The findings rules (DESIGN-0006 § Retention).
	FindingsResolved hcl.Expression `hcl:"findings_resolved,optional"`
	Scans            hcl.Expression `hcl:"scans,optional"`
	SBOMObjects      hcl.Expression `hcl:"sbom_objects,optional"`
	ScanObjects      hcl.Expression `hcl:"scan_objects,optional"`
}

// sandboxBlock is the sandboxed tier (DESIGN-0005 § boopd.hcl).
type sandboxBlock struct {
	RuntimeClass          string            `hcl:"runtime_class"`
	RuntimeClassRange     hcl.Range         `hcl:"runtime_class,attr_value_range"`
	ServiceAccount        *string           `hcl:"service_account,optional"`
	ServiceAccountRange   hcl.Range         `hcl:"service_account,attr_value_range"`
	NodeSelector          map[string]string `hcl:"node_selector,optional"`
	Tolerations           []tolerationBlock `hcl:"toleration,block"`
	EgressAllow           hcl.Expression    `hcl:"egress_allow,optional"`
	FloorMode             hcl.Expression    `hcl:"floor_mode,optional"`
	FloorAdd              hcl.Expression    `hcl:"floor_add,optional"`
	TokenPermissions      map[string]string `hcl:"token_permissions,optional"`
	TokenPermissionsRange hcl.Range         `hcl:"token_permissions,attr_value_range"`
	PendingTimeout        hcl.Expression    `hcl:"pending_timeout,optional"`
	CheckRuntimeClass     *bool             `hcl:"check_runtime_class,optional"`
	DefRange              hcl.Range         `hcl:",def_range"`
}

// ingestBlock tunes webhook ingest and the delivery audit (DESIGN-0003).
type ingestBlock struct {
	Path        *string        `hcl:"path,optional"`
	PathRange   hcl.Range      `hcl:"path,attr_value_range"`
	Settle      hcl.Expression `hcl:"settle,optional"`
	MinInterval hcl.Expression `hcl:"min_interval,optional"`
	AuditEvery  hcl.Expression `hcl:"audit_every,optional"`
	DefRange    hcl.Range      `hcl:",def_range"`
}

type renovateBlock struct {
	Image             string          `hcl:"image"`
	ImageRange        hcl.Range       `hcl:"image,attr_value_range"`
	ConfigPaths       []string        `hcl:"config_paths,optional"`
	ConfigPathsRange  hcl.Range       `hcl:"config_paths,attr_value_range"`
	SharedPreset      *string         `hcl:"shared_preset,optional"`
	SharedPresetRange hcl.Range       `hcl:"shared_preset,attr_value_range"`
	LogLevel          hcl.Expression  `hcl:"log_level,optional"`
	DryRun            hcl.Expression  `hcl:"dry_run,optional"`
	GitAuthor         *string         `hcl:"git_author,optional"`
	Global            *freeBlock      `hcl:"global,block"`
	RedisSecretRef    *secretRefBlock `hcl:"redis_secret_ref,block"`
	RedisURL          *string         `hcl:"redis_url,optional"`
	RedisURLRange     hcl.Range       `hcl:"redis_url,attr_value_range"`
	// RedisPasswordSecretRef is the password for RedisURL.
	RedisPasswordSecretRef *secretRefBlock `hcl:"redis_password_secret_ref,block"`
	DefRange               hcl.Range       `hcl:",def_range"`
}

// freeBlock is a block of Renovate options: any attribute names, values
// converted to JSON. Nested Renovate config is written as object or
// tuple expressions, not blocks.
type freeBlock struct {
	Body     hcl.Body  `hcl:",remain"`
	DefRange hcl.Range `hcl:",def_range"`
}

type secretRefBlock struct {
	Name      string    `hcl:"name"`
	NameRange hcl.Range `hcl:"name,attr_value_range"`
	Key       string    `hcl:"key"`
	KeyRange  hcl.Range `hcl:"key,attr_value_range"`
	DefRange  hcl.Range `hcl:",def_range"`
}

type runsBlock struct {
	Namespace          string         `hcl:"namespace"`
	NamespaceRange     hcl.Range      `hcl:"namespace,attr_value_range"`
	PendingTimeout     hcl.Expression `hcl:"pending_timeout,optional"`
	MaxConcurrent      *int           `hcl:"max_concurrent,optional"`
	MaxConcurrentRange hcl.Range      `hcl:"max_concurrent,attr_value_range"`
	HostUsers          *bool          `hcl:"host_users,optional"`
	DefRange           hcl.Range      `hcl:",def_range"`
}

type profileBlock struct {
	Name             string         `hcl:"name,label"`
	Inherit          *string        `hcl:"inherit,optional"`
	InheritRange     hcl.Range      `hcl:"inherit,attr_value_range"`
	Sandboxed        *bool          `hcl:"sandboxed,optional"`
	SandboxedRange   hcl.Range      `hcl:"sandboxed,attr_value_range"`
	UnsafeExecutions hcl.Expression `hcl:"unsafe_executions,optional"`
	EgressAllow      hcl.Expression `hcl:"egress_allow,optional"`
	Pod              *podBlock      `hcl:"pod,block"`
	Renovate         *freeBlock     `hcl:"renovate,block"`
	DefRange         hcl.Range      `hcl:",def_range"`
}

type podBlock struct {
	RuntimeClassName   *string           `hcl:"runtime_class_name,optional"`
	Labels             map[string]string `hcl:"labels,optional"`
	Annotations        map[string]string `hcl:"annotations,optional"`
	NodeSelector       map[string]string `hcl:"node_selector,optional"`
	TerminationGrace   *int64            `hcl:"termination_grace_period_seconds,optional"`
	TerminationRange   hcl.Range         `hcl:"termination_grace_period_seconds,attr_value_range"`
	WorkSizeLimit      *string           `hcl:"work_size_limit,optional"`
	WorkSizeLimitRange hcl.Range         `hcl:"work_size_limit,attr_value_range"`
	Resources          *resourcesBlock   `hcl:"resources,block"`
	Tolerations        []tolerationBlock `hcl:"toleration,block"`
}

type resourcesBlock struct {
	Requests      map[string]string `hcl:"requests,optional"`
	RequestsRange hcl.Range         `hcl:"requests,attr_value_range"`
	Limits        map[string]string `hcl:"limits,optional"`
	LimitsRange   hcl.Range         `hcl:"limits,attr_value_range"`
}

type tolerationBlock struct {
	Key               *string `hcl:"key,optional"`
	Operator          *string `hcl:"operator,optional"`
	Value             *string `hcl:"value,optional"`
	Effect            *string `hcl:"effect,optional"`
	TolerationSeconds *int64  `hcl:"toleration_seconds,optional"`
}

type profileRuleBlock struct {
	Extends  []string  `hcl:"extends,optional"`
	Managers []string  `hcl:"managers,optional"`
	Profile  string    `hcl:"profile"`
	DefRange hcl.Range `hcl:",def_range"`
}

type appBlock struct {
	Name                string            `hcl:"name,label"`
	Endpoint            *string           `hcl:"endpoint,optional"`
	EndpointRange       hcl.Range         `hcl:"endpoint,attr_value_range"`
	AppID               int64             `hcl:"app_id"`
	AppIDRange          hcl.Range         `hcl:"app_id,attr_value_range"`
	PrivateKeySecretRef secretRefBlock    `hcl:"private_key_secret_ref,block"`
	Installations       hcl.Expression    `hcl:"installations,optional"`
	Cadence             hcl.Expression    `hcl:"cadence,optional"`
	ScheduleCadence     hcl.Expression    `hcl:"schedule_cadence,optional"`
	Discovery           *discoveryBlock   `hcl:"discovery,block"`
	Budget              *budgetBlock      `hcl:"budget,block"`
	Webhook             *webhookBlock     `hcl:"webhook,block"`
	Role                hcl.Expression    `hcl:"role,optional"`
	Permissions         map[string]string `hcl:"permissions,optional"`
	PermissionsRange    hcl.Range         `hcl:"permissions,attr_value_range"`
	DefRange            hcl.Range         `hcl:",def_range"`
}

// webhookBlock is an App's webhook: its bot login and signing secret.
type webhookBlock struct {
	Bot       *string        `hcl:"bot,optional"`
	BotRange  hcl.Range      `hcl:"bot,attr_value_range"`
	SecretRef secretRefBlock `hcl:"secret_ref,block"`
	DefRange  hcl.Range      `hcl:",def_range"`
}

type discoveryBlock struct {
	Every        hcl.Expression `hcl:"every,optional"`
	Probe        hcl.Expression `hcl:"probe,optional"`
	SkipForks    *bool          `hcl:"skip_forks,optional"`
	SkipArchived *bool          `hcl:"skip_archived,optional"`
}

type budgetBlock struct {
	ReserveFraction        *float64       `hcl:"reserve_fraction,optional"`
	ReserveFractionRange   hcl.Range      `hcl:"reserve_fraction,attr_value_range"`
	MaxConcurrentRuns      *int           `hcl:"max_concurrent_runs,optional"`
	MaxConcurrentRunsRange hcl.Range      `hcl:"max_concurrent_runs,attr_value_range"`
	DefaultEstimate        map[string]int `hcl:"default_estimate,optional"`
	DefaultEstimateRange   hcl.Range      `hcl:"default_estimate,attr_value_range"`
	DefRange               hcl.Range      `hcl:",def_range"`
}
