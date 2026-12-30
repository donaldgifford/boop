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

// Package config loads boopd's config file (ADR-0004): one HCL file,
// shipped with the chart, decoded with hclkit (IMPL-0001 OQ2) into a
// typed, validated Config.
//
// Load reads the file once, decodes it block for block (unknown
// attributes and blocks are errors), resolves profile inheritance,
// applies the defaults and runs every validation rule, returning every
// diagnostic rather than the first, each with its file, line and column.
// The telemetry settings alone take the environment over the file: the
// OTEL_*, LANGFUSE_* and BOOPD_LANGFUSE_* variables are applied after
// the build and before validation (DESIGN-0014 § Settings and
// precedence). Secret-backed values are not read by Load; ReadSecrets does that at
// worker start, so `boopd config validate` runs without secrets mounted.
//
// A Config is read-only once built. It never travels as a workflow
// input or result: it carries secrets.
//
// AnnotationRules turns a repository's proposed updates and their fixes
// into Renovate package rules for the global config (DESIGN-0009 §
// Surfaces on GitHub, INV-0007): one rule per update, matched by
// package, current version and new value (or current value and update
// type for a digest or pin), labelled and, with the full disclosure,
// noted. RuleOptions makes them RENOVATE_CONFIG entries.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/internal/profiles"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/hclkit/pkg/hclkit"
	"github.com/donaldgifford/hclkit/pkg/hclkit/ctytypes"
	"github.com/donaldgifford/hclkit/pkg/hclkit/funcs"
)

// Defaults (DESIGN-0001 § API / Interface Changes, OQ4, OQ10).
const (
	DefaultSecretsDir     = "/etc/boopd/secrets" //nolint:gosec // G101: a mount path, not a credential
	DefaultEndpoint       = "https://api.github.com"
	DefaultLogLevel       = "info"
	DefaultPendingTimeout = 10 * time.Minute
	DefaultCadence        = 24 * time.Hour
	// DefaultScheduleCadence is how often a repository runs while an
	// update of its waits on a Renovate schedule (IMPL-0010 OQ1).
	DefaultScheduleCadence = 2 * time.Hour
	DefaultDiscoveryEvery  = 6 * time.Hour
)

// Store retention defaults (DESIGN-0004 § Retention).
const (
	DefaultRetainEvents           = 400 * 24 * time.Hour
	DefaultRetainDeliveryPayloads = 30 * 24 * time.Hour
	DefaultRetainOffboarded       = 90 * 24 * time.Hour

	// The findings rules (DESIGN-0006 § Retention).
	DefaultRetainFindingsResolved = 400 * 24 * time.Hour
	DefaultRetainScans            = 400 * 24 * time.Hour
	DefaultRetainSBOMObjects      = 90 * 24 * time.Hour
	DefaultRetainScanObjects      = 90 * 24 * time.Hour
)

// store.artifacts defaults and the keys of its credentials Secret.
const (
	DefaultArtifactsRegion = "us-east-1"

	ArtifactsAccessKeyIDKey     = "access_key_id"
	ArtifactsSecretAccessKeyKey = "secret_access_key"
)

// API defaults (DESIGN-0004 § boopd.hcl).
const (
	DefaultAuthzFile   = "/etc/boopd/authz.yaml"
	DefaultNameClaim   = "preferred_username"
	DefaultGroupsClaim = "groups"
)

// Ingest defaults and bounds (DESIGN-0003 § boopd.hcl).
const (
	DefaultIngestPath  = "/webhooks/github"
	DefaultSettle      = 30 * time.Second
	DefaultMinInterval = 5 * time.Minute
	DefaultAuditEvery  = 15 * time.Minute
	// MinAuditEvery bounds audit_every: GitHub keeps deliveries 3 days,
	// and a faster audit only spends App-JWT calls.
	MinAuditEvery = time.Minute
)

// Probe modes for discovery.probe (DESIGN-0001 OQ3).
const (
	ProbeGraphQL = "graphql"
	ProbeREST    = "rest"
)

var (
	probeEnum    = ctytypes.Enum("discovery.probe", []string{ProbeGraphQL, ProbeREST})
	dryRunEnum   = ctytypes.Enum("renovate.dry_run", []string{"extract", "lookup", "full"})
	logLevelEnum = ctytypes.Enum("renovate.log_level", []string{"trace", "debug", "info", "warn", "error", "fatal"})
)

// Config is the decoded, validated config file.
type Config struct {
	// SecretsDir is where the chart mounts the Secrets named by refs:
	// <SecretsDir>/<name>/<key>.
	SecretsDir string
	Renovate   Renovate
	Runs       Runs
	// Profiles are keyed by name with inheritance already resolved.
	Profiles map[string]*Profile
	// Order lists every profile, ascending strictness.
	Order          []string
	DefaultProfile string
	UnknownProfile string
	ProfileRules   []ProfileRule
	// Sandbox is the sandbox block; nil when the file has none.
	Sandbox *Sandbox
	// Ingest is the ingest block, defaulted when absent.
	Ingest Ingest
	// Store is the store block, defaulted (and disabled) when absent.
	Store Store
	// API is the api block, defaulted when absent; API.Auth is nil then,
	// and `boopd api` refuses to start.
	API API
	// Security is the security block, defaulted (and off) when absent.
	Security Security
	// Scans is the scans block; nil when the file has none.
	Scans *Scans
	// Runners are the runner blocks, in file order.
	Runners []*Runner
	// Sources are the source blocks, in file order (DESIGN-0008).
	Sources []*Source
	Apps    []*App
	// Policies are the security_policy blocks, in file order, and
	// PolicyRules the policy_rule blocks (DESIGN-0010). DefaultPolicy
	// is default_security_policy; empty leaves unmatched repositories
	// without a policy.
	Policies      []*SecurityPolicy
	PolicyRules   []PolicyRule
	DefaultPolicy string
	// Assessment is the assessment block (DESIGN-0011): off by default.
	Assessment Assessment
	// Telemetry is the telemetry block (DESIGN-0014): off by default.
	Telemetry Telemetry
}

// Security is the security block (ADR-0010): off by default, behind the
// chart's security.enabled.
type Security struct {
	// Enabled turns on findings, SBOMs and the features built on them.
	// It needs the store and its artifacts bucket.
	Enabled bool
	// Effects is security.effects (DESIGN-0009): off by default.
	Effects Effects
	// Annotate is security.annotate: off for every repository when the
	// block is absent.
	Annotate Annotate
	// Images is security.images (DESIGN-0012): off by default.
	Images Images
}

// Capabilities is which optional features this deployment runs, as
// /api/v1/capabilities reports them (DESIGN-0013 § Capabilities). Each
// is on only when the configuration that runs it is present; the zero
// value is every feature off.
type Capabilities struct {
	// Findings is DESIGN-0006: findings, advisories, components and
	// SBOMs. On with security, the store and its artifacts bucket.
	Findings bool
	// Scans is DESIGN-0007, boopd's own scanners: on with findings, a
	// scan App, the scans block and a tree runner.
	Scans bool
	// Imports is DESIGN-0008, external finding sources.
	Imports bool
	// Effects is DESIGN-0009, which findings an update fixes: on with
	// security.effects, scans and a match runner, whose database the
	// purls are matched against.
	Effects bool
	// Images is DESIGN-0012, image update effects.
	Images bool
	// Policy is DESIGN-0010, security-prioritised pull requests.
	Policy bool
	// Assessment is DESIGN-0011, update assessment: on with scans and
	// assessment { enabled = true }. boopd-scan computes it from the
	// store, so it needs boopd-scan running with the store.
	Assessment bool
	// Classifier is on with assessment and a classifier in use_public or
	// use_private, whose answers are shown; shadow classifiers alone
	// leave it off (IMPL-0007 note of 2026-12-08).
	Classifier bool
}

// Capabilities computes the features this configuration runs. The
// features after findings turn on as their configuration lands.
func (c *Config) Capabilities() Capabilities {
	findings := c.Security.Enabled && c.Store.Enabled && c.Store.Artifacts != nil
	scans := findings && c.Scans != nil && len(c.ScanApps()) > 0 && c.hasTreeRunner()
	effects := scans && c.Security.Effects.Enabled && c.hasMatchRunner()
	assessment := scans && c.Assessment.Enabled
	return Capabilities{
		Findings:   findings,
		Scans:      scans,
		Imports:    findings && len(c.Sources) > 0,
		Effects:    effects,
		Images:     effects && c.Security.Images.Enabled,
		Policy:     effects && c.policiesAct(),
		Assessment: assessment,
		Classifier: assessment && len(c.Assessment.Shown()) > 0,
	}
}

// Store is the store block: the Postgres product store (DESIGN-0004).
// Each ref is nil when the file does not name it; a role that needs a
// DSN fails at start without its own.
type Store struct {
	// Enabled turns on recording in the worker and ingest.
	Enabled bool
	// OwnerDSNSecretRef is for migrate and rebuild only.
	OwnerDSNSecretRef *SecretRef
	// DSNSecretRef is the worker's.
	DSNSecretRef *SecretRef
	// IngestDSNSecretRef is ingest's.
	IngestDSNSecretRef *SecretRef
	// RODSNSecretRef is the API's read-only DSN.
	RODSNSecretRef *SecretRef
	// ScanDSNSecretRef is boopd-scan's, as boopd_scan.
	ScanDSNSecretRef *SecretRef
	// ImportDSNSecretRef is the push API's (boopd-scan import-api), as
	// boopd_import.
	ImportDSNSecretRef *SecretRef
	Retention          Retention
	// Artifacts is store.artifacts; nil when the file has none.
	Artifacts *Artifacts
}

// Artifacts is store.artifacts: the S3-compatible bucket for raw
// artifacts. The client settings are empty, meaning the SDK's default,
// unless the file sets them (IMPL-0007 OQ3).
type Artifacts struct {
	// Endpoint is the store's URL; empty is AWS S3.
	Endpoint string
	Bucket   string
	Region   string
	// CredentialsSecretRef names the Secret holding the access key pair
	// under ArtifactsAccessKeyIDKey and ArtifactsSecretAccessKeyKey; nil
	// uses the SDK's default credential chain.
	CredentialsSecretRef *SecretRef
	PathStyle            bool
	// RequestChecksum and ResponseChecksum are when_supported or
	// when_required; empty is the SDK's default, when_supported.
	RequestChecksum  string
	ResponseChecksum string
}

// API is the api block: the API role (DESIGN-0004 § The API).
type API struct {
	// Auth is api.auth; nil when the file has none.
	Auth *APIAuth
	// AuthzFile is the YAML mapping groups to owners and operators.
	AuthzFile string
	// StatusPublic serves /status without a token.
	StatusPublic bool
}

// APIAuth is api.auth: the OIDC issuer and the access-token audience.
type APIAuth struct {
	Issuer      string
	Audience    string
	NameClaim   string
	GroupsClaim string
}

// Retention is store.retention.
type Retention struct {
	// Events is how long events and runs are kept.
	Events time.Duration
	// DeliveryPayloads is how long a delivery's payload subset is kept.
	DeliveryPayloads time.Duration
	// Offboarded is how long an offboarded repository's projections stay.
	Offboarded time.Duration
	// FindingsResolved is how long a resolved finding stays.
	FindingsResolved time.Duration
	// Scans is how long scans rows stay.
	Scans time.Duration
	// SBOMObjects is how long an SBOM object that is no longer current
	// stays.
	SBOMObjects time.Duration
	// ScanObjects is how long raw scanner output stays.
	ScanObjects time.Duration
}

// Ingest is the ingest block: webhook ingest's path and the timings
// RepoWorkflow applies to webhook events (DESIGN-0003).
type Ingest struct {
	// Path is where ingest serves GitHub's deliveries.
	Path string
	// Settle gathers a burst of events into one run.
	Settle time.Duration
	// MinInterval is the least time between run starts for normal-priority
	// events.
	MinInterval time.Duration
	// AuditEvery is the delivery audit Schedule's interval.
	AuditEvery time.Duration
}

// Webhook is an App's webhook block.
type Webhook struct {
	// Bot is the App's bot login; events it sends are never routed.
	Bot       string
	SecretRef SecretRef
	// Secret is the signing secret, read from SecretRef by
	// ReadWebhookSecrets.
	Secret Secret
}

// Renovate is the renovate block: what every run shares.
type Renovate struct {
	// Image is the Renovate image, pinned by digest.
	Image string
	// ConfigPaths are the config files discovery probes, in precedence
	// order; a repository with any of them is onboarded.
	ConfigPaths  []string
	SharedPreset string
	LogLevel     string
	// DryRun is "", "extract", "lookup" or "full".
	DryRun    string
	GitAuthor string
	// Global is merged into RENOVATE_CONFIG; an explicit false survives.
	Global map[string]any
	// RedisSecretRef names the Redis URL Secret, if any.
	RedisSecretRef *SecretRef
	// RedisEndpoint is redis_url: a Redis URL without a password, the
	// alternative to RedisSecretRef.
	RedisEndpoint string
	// RedisPasswordSecretRef names the Secret holding RedisEndpoint's
	// password, if any.
	RedisPasswordSecretRef *SecretRef
	// RedisURL is the URL the Job gets: read from RedisSecretRef, or
	// RedisEndpoint with the password from RedisPasswordSecretRef, by
	// ReadSecrets.
	RedisURL Secret
}

// SecretRef names one key of a Kubernetes Secret the chart mounts.
type SecretRef struct {
	Name string
	Key  string
}

// Runs is the runs block.
type Runs struct {
	// Namespace is where Jobs are created: the worker's own namespace.
	Namespace string
	// PendingTimeout bounds how long a run's pod may take to start.
	PendingTimeout time.Duration
	// MaxConcurrent caps runs across all installations (OQ12); 0 is no cap.
	MaxConcurrent int
	// HostUsers is false to give ordinary runs a user namespace
	// (IMPL-0006 OQ8). runc only: a sandboxed run never gets one.
	HostUsers bool
}

// Profile is one ecosystem profile with inheritance resolved.
type Profile struct {
	Name     string
	Pod      jobspec.PodOverlay
	Renovate map[string]any
	// Sandboxed runs the profile's repositories in the sandbox.
	Sandboxed bool
	// UnsafeExecutions are the allowedUnsafeExecutions values a
	// sandboxed profile grants.
	UnsafeExecutions []string
	// EgressAllow are host names the profile's sandboxed runs may reach,
	// in addition to the sandbox's.
	EgressAllow []string
}

// ProfileRule maps presets and managers to a profile; every matching rule
// contributes and the strictest wins.
type ProfileRule struct {
	Extends  []string
	Managers []string
	Profile  string
}

// App is one configured GitHub App.
type App struct {
	Name string
	// Role is RoleRenovate or RoleScan.
	Role string
	// Permissions is what a scan App's installation tokens ask for, all
	// read; nil for a renovate App, whose tokens ask for what it was
	// granted.
	Permissions map[string]string
	// Endpoint is the API base URL; https://api.github.com by default.
	Endpoint            string
	AppID               int64
	PrivateKeySecretRef SecretRef
	// Installations is the optional allowlist; empty means every
	// installation.
	Installations []int64
	// Cadence is how often each repository runs.
	Cadence time.Duration
	// ScheduleCadence is how often a repository runs while its last run
	// reported an update held by a Renovate schedule, so a schedule
	// window is met; never above Cadence, and zero turns it off
	// (IMPL-0010).
	ScheduleCadence time.Duration
	Discovery       Discovery
	Budget          Budget
	// Webhook is set when the App delivers webhooks to ingest.
	Webhook *Webhook
	// PrivateKey is the App's PEM key, read from PrivateKeySecretRef by
	// ReadSecrets.
	PrivateKey Secret
}

// WebhookApps returns the Apps with a webhook block.
func (c *Config) WebhookApps() []*App {
	var out []*App
	for _, a := range c.Apps {
		if a.Webhook != nil {
			out = append(out, a)
		}
	}
	return out
}

// Discovery is an app's discovery block.
type Discovery struct {
	// Every is the Schedule interval and the RepoWorkflow absence base.
	Every        time.Duration
	Probe        string
	SkipForks    bool
	SkipArchived bool
}

// Budget is an app's budget block. Limits are discovered, never
// configured (ADR-0008).
type Budget struct {
	ReserveFraction   float64
	MaxConcurrentRuns int
	// DefaultEstimate is keyed by resource ("core", "graphql").
	DefaultEstimate map[string]int
}

// Resolver builds the profile resolver from the file's order, rules and
// fallbacks. With a sandbox block or a sandboxed profile it carries the
// floor (Config.Floor); without either, profiles resolve as before the
// sandbox existed.
func (c *Config) Resolver() (*profiles.Resolver, error) {
	rules := make([]profiles.Rule, 0, len(c.ProfileRules))
	for _, r := range c.ProfileRules {
		rules = append(rules, profiles.Rule{Profile: r.Profile, Extends: r.Extends, Managers: r.Managers})
	}
	var floor *profiles.Floor
	if sandboxed := c.SandboxedProfiles(); c.Sandbox != nil || len(sandboxed) > 0 {
		floor = &profiles.Floor{Managers: c.Floor(), Sandboxed: sandboxed, Configured: c.Sandbox != nil}
	}
	return profiles.New(c.Order, rules, c.DefaultProfile, c.UnknownProfile, floor)
}

// SandboxedProfiles returns the sandboxed profiles' names in order.
func (c *Config) SandboxedProfiles() []string {
	var out []string
	for _, name := range c.Order {
		if p := c.Profiles[name]; p != nil && p.Sandboxed {
			out = append(out, name)
		}
	}
	return out
}

// Option tunes Load and Parse.
type Option func(*options)

type options struct {
	getenv func(string) string
}

// WithGetenv sets the lookup behind the env() function and the
// environment applied over the telemetry settings; os.Getenv by default.
func WithGetenv(getenv func(string) string) Option {
	return func(o *options) { o.getenv = getenv }
}

// Load reads and parses the config file at path.
func Load(path string, opts ...Option) (*Config, hclkit.Diagnostics) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, hclkit.NewDiagnostics(hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Cannot read config file",
			Detail:   err.Error(),
		}}, nil)
	}
	return Parse(path, src, opts...)
}

// Parse decodes src as the config file named filename. Every diagnostic
// is returned; the Config is nil when any is an error.
func Parse(filename string, src []byte, opts ...Option) (*Config, hclkit.Diagnostics) {
	o := options{getenv: os.Getenv}
	for _, opt := range opts {
		opt(&o)
	}
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{"env": funcs.Env(o.getenv)}}

	var raw fileSchema
	diags := hclkit.New(hclkit.WithEvalContext(ctx), hclkit.WithValidators(validators()...)).
		LoadBytes(filename, src, &raw)
	if diags.HasErrors() {
		return nil, diags
	}

	// A second parse of the same bytes under the same name gives the
	// file map that renders snippets for the diagnostics build adds.
	parser := hclparse.NewParser()
	if _, parseDiags := parser.ParseHCL(src, filename); parseDiags.HasErrors() {
		return nil, hclkit.NewDiagnostics(parseDiags, parser.Files())
	}

	b := &builder{ctx: ctx, filename: filename}
	cfg := b.build(&raw)
	b.applyTelemetryEnv(cfg, o.getenv)
	b.validate(cfg, &raw)
	all := append(slices.Clone(diags.Diagnostics), b.diags...)
	if all.HasErrors() {
		return nil, hclkit.NewDiagnostics(all, parser.Files())
	}
	return cfg, hclkit.NewDiagnostics(all, parser.Files())
}

// builder turns the raw decode into a Config, collecting diagnostics.
type builder struct {
	ctx      *hcl.EvalContext
	filename string
	diags    hcl.Diagnostics
}

func (b *builder) errorf(subject hcl.Range, summary, format string, args ...any) {
	b.diags = append(b.diags, &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  summary,
		Detail:   fmt.Sprintf(format, args...),
		Subject:  subject.Ptr(),
	})
}

func (b *builder) warnf(subject hcl.Range, summary, format string, args ...any) {
	b.diags = append(b.diags, &hcl.Diagnostic{
		Severity: hcl.DiagWarning,
		Summary:  summary,
		Detail:   fmt.Sprintf(format, args...),
		Subject:  subject.Ptr(),
	})
}

func (b *builder) build(raw *fileSchema) *Config {
	cfg := &Config{
		Renovate:       b.renovate(&raw.Renovate),
		Runs:           b.runs(&raw.Runs),
		Order:          b.stringList(raw.Order),
		DefaultProfile: raw.DefaultProfile,
		UnknownProfile: raw.UnknownProfile,
	}
	cfg.SecretsDir = derefOr(raw.SecretsDir, DefaultSecretsDir)
	cfg.Ingest = b.ingest(raw.Ingest)
	cfg.Store = b.store(raw.Store)
	cfg.API = buildAPI(raw.API)
	cfg.Security = b.security(raw.Security)
	cfg.Scans = b.scans(raw.Scans)
	cfg.Runners = b.runners(raw.Runners)
	cfg.Sources = b.sources(raw.Sources)
	cfg.Sandbox = b.sandbox(raw.Sandbox, &cfg.Runs)
	cfg.Profiles = b.profiles(raw.Profiles)
	for i := range raw.ProfileRules {
		r := &raw.ProfileRules[i]
		cfg.ProfileRules = append(cfg.ProfileRules, ProfileRule{
			Extends:  slices.Clone(r.Extends),
			Managers: slices.Clone(r.Managers),
			Profile:  r.Profile,
		})
	}
	for i := range raw.Apps {
		cfg.Apps = append(cfg.Apps, b.app(&raw.Apps[i]))
	}
	b.policies(cfg, raw)
	cfg.Assessment = b.buildAssessment(raw.Assessment)
	cfg.Telemetry = buildTelemetry(raw.Telemetry)
	return cfg
}

func (b *builder) renovate(r *renovateBlock) Renovate {
	out := Renovate{
		Image:     r.Image,
		LogLevel:  b.enum(logLevelEnum, r.LogLevel, DefaultLogLevel),
		DryRun:    b.enum(dryRunEnum, r.DryRun, ""),
		GitAuthor: deref(r.GitAuthor),
	}
	out.ConfigPaths = slices.Clone(r.ConfigPaths)
	if len(out.ConfigPaths) == 0 {
		out.ConfigPaths = slices.Clone(platform.DefaultConfigPaths)
	}
	out.SharedPreset = deref(r.SharedPreset)
	if r.Global != nil {
		out.Global = b.options(r.Global, "global")
	}
	if r.RedisSecretRef != nil {
		out.RedisSecretRef = &SecretRef{Name: r.RedisSecretRef.Name, Key: r.RedisSecretRef.Key}
	}
	out.RedisEndpoint = deref(r.RedisURL)
	if r.RedisPasswordSecretRef != nil {
		out.RedisPasswordSecretRef = &SecretRef{Name: r.RedisPasswordSecretRef.Name, Key: r.RedisPasswordSecretRef.Key}
	}
	return out
}

func (b *builder) runs(r *runsBlock) Runs {
	out := Runs{
		Namespace:      r.Namespace,
		PendingTimeout: b.duration(r.PendingTimeout, DefaultPendingTimeout),
		HostUsers:      derefOr(r.HostUsers, true),
	}
	if r.MaxConcurrent != nil {
		out.MaxConcurrent = *r.MaxConcurrent
	}
	return out
}

func (b *builder) app(a *appBlock) *App {
	out := &App{
		Name:     a.Name,
		Endpoint: derefOr(a.Endpoint, DefaultEndpoint),
		AppID:    a.AppID,
		PrivateKeySecretRef: SecretRef{
			Name: a.PrivateKeySecretRef.Name,
			Key:  a.PrivateKeySecretRef.Key,
		},
		Installations: b.intList(a.Installations),
		Cadence:       b.duration(a.Cadence, DefaultCadence),
	}
	out.ScheduleCadence = b.scheduleCadence(a.ScheduleCadence, out.Cadence)
	b.appRole(a, out)
	d := a.Discovery
	if d == nil {
		d = &discoveryBlock{}
	}
	out.Discovery = Discovery{
		Every:        b.duration(d.Every, DefaultDiscoveryEvery),
		Probe:        b.enum(probeEnum, d.Probe, ProbeGraphQL),
		SkipForks:    derefOr(d.SkipForks, true),
		SkipArchived: derefOr(d.SkipArchived, true),
	}
	bg := a.Budget
	if bg == nil {
		bg = &budgetBlock{}
	}
	out.Budget = Budget{
		ReserveFraction:   derefOr(bg.ReserveFraction, workflows.DefaultReserveFraction),
		MaxConcurrentRuns: derefOr(bg.MaxConcurrentRuns, workflows.DefaultMaxConcurrentRuns),
		DefaultEstimate: mergeMap(map[string]int{
			workflows.ResourceCore:    workflows.DefaultEstimateCore,
			workflows.ResourceGraphQL: workflows.DefaultEstimateGraphQL,
		}, bg.DefaultEstimate),
	}
	if w := a.Webhook; w != nil {
		out.Webhook = &Webhook{
			Bot:       derefOr(w.Bot, a.Name+"[bot]"),
			SecretRef: SecretRef{Name: w.SecretRef.Name, Key: w.SecretRef.Key},
		}
	}
	return out
}

func (b *builder) ingest(in *ingestBlock) Ingest {
	if in == nil {
		in = &ingestBlock{}
	}
	return Ingest{
		Path:        derefOr(in.Path, DefaultIngestPath),
		Settle:      b.durationAtLeast(in.Settle, DefaultSettle, 0, "settle"),
		MinInterval: b.durationAtLeast(in.MinInterval, DefaultMinInterval, 0, "min_interval"),
		AuditEvery:  b.durationAtLeast(in.AuditEvery, DefaultAuditEvery, MinAuditEvery, "audit_every"),
	}
}

func (b *builder) store(in *storeBlock) Store {
	if in == nil {
		in = &storeBlock{}
	}
	r := in.Retention
	if r == nil {
		r = &retentionBlock{}
	}
	return Store{
		Enabled:            derefOr(in.Enabled, false),
		OwnerDSNSecretRef:  secretRef(in.OwnerDSNSecretRef),
		DSNSecretRef:       secretRef(in.DSNSecretRef),
		IngestDSNSecretRef: secretRef(in.IngestDSNSecretRef),
		RODSNSecretRef:     secretRef(in.RODSNSecretRef),
		ScanDSNSecretRef:   secretRef(in.ScanDSNSecretRef),
		ImportDSNSecretRef: secretRef(in.ImportDSNSecretRef),
		Retention: Retention{
			Events:           b.duration(r.Events, DefaultRetainEvents),
			DeliveryPayloads: b.duration(r.DeliveryPayloads, DefaultRetainDeliveryPayloads),
			Offboarded:       b.duration(r.Offboarded, DefaultRetainOffboarded),
			FindingsResolved: b.duration(r.FindingsResolved, DefaultRetainFindingsResolved),
			Scans:            b.duration(r.Scans, DefaultRetainScans),
			SBOMObjects:      b.duration(r.SBOMObjects, DefaultRetainSBOMObjects),
			ScanObjects:      b.duration(r.ScanObjects, DefaultRetainScanObjects),
		},
		Artifacts: buildArtifacts(in.Artifacts),
	}
}

func buildArtifacts(in *artifactsBlock) *Artifacts {
	if in == nil {
		return nil
	}
	out := &Artifacts{
		Endpoint:         derefOr(in.Endpoint, ""),
		Bucket:           in.Bucket,
		Region:           derefOr(in.Region, DefaultArtifactsRegion),
		PathStyle:        derefOr(in.PathStyle, false),
		RequestChecksum:  derefOr(in.RequestChecksum, ""),
		ResponseChecksum: derefOr(in.ResponseChecksum, ""),
	}
	if in.CredentialsSecretRef != nil {
		out.CredentialsSecretRef = &SecretRef{Name: in.CredentialsSecretRef.Name}
	}
	return out
}

func buildAPI(in *apiBlock) API {
	if in == nil {
		in = &apiBlock{}
	}
	out := API{
		AuthzFile:    derefOr(in.AuthzFile, DefaultAuthzFile),
		StatusPublic: derefOr(in.StatusPublic, true),
	}
	if a := in.Auth; a != nil {
		out.Auth = &APIAuth{
			Issuer:      a.Issuer,
			Audience:    a.Audience,
			NameClaim:   derefOr(a.NameClaim, DefaultNameClaim),
			GroupsClaim: derefOr(a.GroupsClaim, DefaultGroupsClaim),
		}
	}
	return out
}

// secretRef converts an optional ref block; nil stays nil.
func secretRef(r *secretRefBlock) *SecretRef {
	if r == nil {
		return nil
	}
	return &SecretRef{Name: r.Name, Key: r.Key}
}

// duration evaluates an optional duration attribute: def when absent.
// A set value must be positive; "0s" is not a way to ask for the default.
func (b *builder) duration(expr hcl.Expression, def time.Duration) time.Duration {
	if isNull(expr, b.ctx) {
		return def
	}
	d, diags := ctytypes.DecodeDuration(expr, b.ctx)
	b.diags = append(b.diags, diags...)
	if !diags.HasErrors() && d <= 0 {
		b.errorf(expr.Range(), "Invalid duration", "The duration must be positive; omit the attribute for the default.")
	}
	return d
}

// scheduleCadence evaluates an App's schedule_cadence: the default, or
// the cadence when that is shorter, when absent; "0s" turns it off; a
// value above the cadence is an error, since it would run a repository
// with held updates less often than one with none.
func (b *builder) scheduleCadence(expr hcl.Expression, cadence time.Duration) time.Duration {
	if isNull(expr, b.ctx) {
		return min(DefaultScheduleCadence, cadence)
	}
	d := b.durationAtLeast(expr, 0, 0, "schedule_cadence")
	if d > cadence && cadence > 0 {
		b.errorf(expr.Range(), "Invalid schedule_cadence",
			"schedule_cadence %v is above cadence %v; it must be at most the cadence, or \"0s\" to turn it off.", d, cadence)
	}
	return d
}

// durationAtLeast evaluates an optional duration attribute that may be
// as low as lowest, zero included when lowest is: def when absent.
func (b *builder) durationAtLeast(expr hcl.Expression, def, lowest time.Duration, name string) time.Duration {
	if isNull(expr, b.ctx) {
		return def
	}
	d, diags := ctytypes.DecodeDuration(expr, b.ctx)
	b.diags = append(b.diags, diags...)
	if !diags.HasErrors() && d < lowest {
		b.errorf(expr.Range(), "Invalid duration", "%s must be at least %v.", name, lowest)
	}
	return d
}

// enum evaluates an optional closed-set attribute: def when absent.
func (b *builder) enum(e ctytypes.EnumType, expr hcl.Expression, def string) string {
	if isNull(expr, b.ctx) {
		return def
	}
	s, diags := e.DecodeExpr(expr, b.ctx)
	b.diags = append(b.diags, diags...)
	return s
}

// stringList evaluates a list of strings element by element.
func (b *builder) stringList(expr hcl.Expression) []string {
	vals := b.listValues(expr, cty.String)
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, v.val.AsString())
	}
	return out
}

// intList evaluates a list of positive whole numbers (installation ids)
// element by element.
func (b *builder) intList(expr hcl.Expression) []int64 {
	elems := b.listValues(expr, cty.Number)
	out := make([]int64, 0, len(elems))
	for _, e := range elems {
		bf := e.val.AsBigFloat()
		n, acc := bf.Int64()
		if !bf.IsInt() || acc != 0 || n <= 0 {
			b.errorf(e.rng, "Invalid installation id", "Installation ids are positive whole numbers.")
			continue
		}
		out = append(out, n)
	}
	return out
}

type listElem struct {
	val cty.Value
	rng hcl.Range
}

func (b *builder) listValues(expr hcl.Expression, want cty.Type) []listElem {
	if isNull(expr, b.ctx) {
		return nil
	}
	elems, diags := hcl.ExprList(expr)
	if diags.HasErrors() {
		b.diags = append(b.diags, diags...)
		return nil
	}
	out := make([]listElem, 0, len(elems))
	for _, e := range elems {
		v, vd := e.Value(b.ctx)
		b.diags = append(b.diags, vd...)
		if vd.HasErrors() {
			continue
		}
		if v.IsNull() || !v.Type().Equals(want) {
			b.errorf(e.Range(), "Invalid list element", "Each element must be a %s.", want.FriendlyName())
			continue
		}
		out = append(out, listElem{val: v, rng: e.Range()})
	}
	return out
}

// options converts a block of Renovate options to JSON-shaped values.
func (b *builder) options(fb *freeBlock, where string) map[string]any {
	attrs, diags := fb.Body.JustAttributes()
	b.diags = append(b.diags, diags...)
	out := make(map[string]any, len(attrs))
	for name, attr := range attrs {
		v, vd := attr.Expr.Value(b.ctx)
		b.diags = append(b.diags, vd...)
		if vd.HasErrors() {
			continue
		}
		if v.IsNull() {
			b.errorf(attr.Expr.Range(), "Invalid Renovate option", "%s.%s must not be null.", where, name)
			continue
		}
		val, err := ctyToAny(v)
		if err != nil {
			b.errorf(attr.Expr.Range(), "Invalid Renovate option", "%s.%s: %v.", where, name, err)
			continue
		}
		if err := jobspec.ValidateOptions(where, map[string]any{name: val}); err != nil {
			b.errorf(attr.NameRange, "Forbidden Renovate option", "%v.", err)
			continue
		}
		out[name] = val
	}
	return out
}

func ctyToAny(v cty.Value) (any, error) {
	raw, err := ctyjson.Marshal(v, v.Type())
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func isNull(expr hcl.Expression, ctx *hcl.EvalContext) bool {
	if expr == nil {
		return true
	}
	v, diags := expr.Value(ctx)
	return !diags.HasErrors() && v.IsNull()
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func derefOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}
