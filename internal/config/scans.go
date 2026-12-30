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

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/donaldgifford/hclkit/pkg/hclkit/ctytypes"
)

// The scanning settings (DESIGN-0007 § boopd.hcl): Apps of role scan,
// the scans block and the runner blocks. All of it needs security
// enabled, and boopd-scan is the only binary that reads it.

// App roles (DESIGN-0007 § The scan App).
const (
	// RoleRenovate is an App boopd's worker runs Renovate with; the
	// default.
	RoleRenovate = "renovate"
	// RoleScan is a read-only App boopd-scan scans with.
	RoleScan = "scan"
)

// Runner phases: tree runners read the repository in the scan Job,
// match runners read stored SBOMs.
const (
	PhaseTree  = "tree"
	PhaseMatch = "match"
)

// The runners boopd-scan knows, each with its phase (DESIGN-0007 § What
// each tool is for).
var knownRunners = map[string]string{"syft": PhaseTree, "trivy": PhaseTree, "grype": PhaseMatch}

// Scans defaults (DESIGN-0007 § boopd.hcl, § Triggers).
const (
	DefaultScansMaxConcurrent  = 10
	DefaultScansCadence        = 7 * 24 * time.Hour
	DefaultScansPendingTimeout = 5 * time.Minute
	DefaultScansMaxTarball     = "2Gi"
	DefaultScansSettle         = time.Minute
	DefaultScansMinInterval    = 15 * time.Minute

	DefaultRunnerFormat       = "cyclonedx-json"
	DefaultRunnerDBCheckEvery = time.Hour
	DefaultRunnerDBMaxAge     = 48 * time.Hour
	DefaultRunnerDBVolumeSize = "15Gi"
)

// DefaultScanPermissions is what a scan App's token asks for when the
// app block names none.
func DefaultScanPermissions() map[string]string {
	return map[string]string{"contents": PermissionRead, "metadata": PermissionRead}
}

var (
	roleEnum        = ctytypes.Enum("app.role", []string{RoleRenovate, RoleScan})
	runnerPhaseEnum = ctytypes.Enum("runner.phase", []string{PhaseTree, PhaseMatch})
)

// scansBlock is the scans block.
type scansBlock struct {
	Namespace          string         `hcl:"namespace"`
	NamespaceRange     hcl.Range      `hcl:"namespace,attr_value_range"`
	MaxConcurrent      *int           `hcl:"max_concurrent,optional"`
	MaxConcurrentRange hcl.Range      `hcl:"max_concurrent,attr_value_range"`
	Cadence            hcl.Expression `hcl:"cadence,optional"`
	PendingTimeout     hcl.Expression `hcl:"pending_timeout,optional"`
	Settle             hcl.Expression `hcl:"settle,optional"`
	MinInterval        hcl.Expression `hcl:"min_interval,optional"`
	MaxTarball         *string        `hcl:"max_tarball,optional"`
	MaxTarballRange    hcl.Range      `hcl:"max_tarball,attr_value_range"`
	IncludeForks       *bool          `hcl:"include_forks,optional"`
	Exclude            *excludeBlock  `hcl:"exclude,block"`
	DefRange           hcl.Range      `hcl:",def_range"`
}

// excludeBlock lists owners and repositories never scanned.
type excludeBlock struct {
	Owners     []string  `hcl:"owners,optional"`
	Repos      []string  `hcl:"repos,optional"`
	ReposRange hcl.Range `hcl:"repos,attr_value_range"`
}

// runnerBlock is a runner block, labelled with the runner's name.
type runnerBlock struct {
	Name       string         `hcl:"name,label"`
	Image      string         `hcl:"image"`
	ImageRange hcl.Range      `hcl:"image,attr_value_range"`
	Phase      hcl.Expression `hcl:"phase,optional"`
	Format     *string        `hcl:"format,optional"`
	Scanners   []string       `hcl:"scanners,optional"`
	DB         *runnerDBBlock `hcl:"db,block"`
	DefRange   hcl.Range      `hcl:",def_range"`
}

// runnerDBBlock is a match runner's vulnerability database.
type runnerDBBlock struct {
	CheckEvery      hcl.Expression `hcl:"check_every,optional"`
	MaxAge          hcl.Expression `hcl:"max_age,optional"`
	VolumeSize      *string        `hcl:"volume_size,optional"`
	VolumeSizeRange hcl.Range      `hcl:"volume_size,attr_value_range"`
	DefRange        hcl.Range      `hcl:",def_range"`
}

// Scans is the scans block: where scan Jobs run and which repositories
// are scanned.
type Scans struct {
	Namespace string
	// MaxConcurrent caps scan Jobs across installations, a second cap in
	// CapacityWorkflow beside runs.max_concurrent.
	MaxConcurrent int
	// Cadence is how long a repository goes unscanned without a push.
	Cadence        time.Duration
	PendingTimeout time.Duration
	// Settle and MinInterval debounce push events (DESIGN-0003).
	Settle      time.Duration
	MinInterval time.Duration
	// MaxTarball is the repository tarball's size cap, in bytes.
	MaxTarball   int64
	IncludeForks bool
	// ExcludeOwners and ExcludeRepos are never scanned; owners
	// lowercased, repos as owner/name lowercased.
	ExcludeOwners []string
	ExcludeRepos  []string
}

// Excluded reports whether the scans block excludes the repository
// slug (owner/name), case-insensitively.
func (s *Scans) Excluded(slug string) bool {
	slug = strings.ToLower(slug)
	owner, _, _ := strings.Cut(slug, "/")
	return slices.Contains(s.ExcludeOwners, owner) || slices.Contains(s.ExcludeRepos, slug)
}

// Runner is a runner block.
type Runner struct {
	Name  string
	Image string
	Phase string
	// Format is the SBOM format a tree runner writes.
	Format string
	// Scanners are the scanners a runner that has several turns on.
	Scanners []string
	// DB is a match runner's database settings; nil for a tree runner.
	DB *RunnerDB
}

// RunnerDB is a match runner's vulnerability database.
type RunnerDB struct {
	CheckEvery time.Duration
	MaxAge     time.Duration
	VolumeSize string
}

// RenovateApps returns the Apps of role renovate.
func (c *Config) RenovateApps() []*App { return c.appsOf(RoleRenovate) }

// ScanApps returns the Apps of role scan.
func (c *Config) ScanApps() []*App { return c.appsOf(RoleScan) }

func (c *Config) appsOf(role string) []*App {
	var out []*App
	for _, a := range c.Apps {
		if a.Role == role {
			out = append(out, a)
		}
	}
	return out
}

// ForRole returns a copy of c whose Apps are the ones of role, so a
// binary reads, discovers and mints only with its own Apps: boopd's
// worker with role renovate, boopd-scan's with role scan. Call it before
// ReadSecrets; the other role's keys are then never read. boopd-scan
// runs no Renovate, so its copy names no Redis credential either: the
// chart mounts that in the Renovate worker only.
func (c *Config) ForRole(role string) *Config {
	out := *c
	out.Apps = c.appsOf(role)
	if role == RoleScan {
		out.Renovate.RedisSecretRef = nil
		out.Renovate.RedisEndpoint = ""
		out.Renovate.RedisPasswordSecretRef = nil
	}
	return &out
}

func (b *builder) scans(in *scansBlock) *Scans {
	if in == nil {
		return nil
	}
	out := &Scans{
		Namespace:      in.Namespace,
		MaxConcurrent:  derefOr(in.MaxConcurrent, DefaultScansMaxConcurrent),
		Cadence:        b.duration(in.Cadence, DefaultScansCadence),
		PendingTimeout: b.duration(in.PendingTimeout, DefaultScansPendingTimeout),
		Settle:         b.durationAtLeast(in.Settle, DefaultScansSettle, 0, "scans.settle"),
		MinInterval:    b.durationAtLeast(in.MinInterval, DefaultScansMinInterval, 0, "scans.min_interval"),
		IncludeForks:   derefOr(in.IncludeForks, false),
	}
	size := derefOr(in.MaxTarball, DefaultScansMaxTarball)
	if q, err := resource.ParseQuantity(size); err != nil || q.Sign() <= 0 {
		b.errorf(in.MaxTarballRange, "Invalid max_tarball", "scans.max_tarball %q must be a positive quantity, such as 2Gi.", size)
	} else {
		out.MaxTarball = q.Value()
	}
	if ex := in.Exclude; ex != nil {
		for _, o := range ex.Owners {
			out.ExcludeOwners = append(out.ExcludeOwners, strings.ToLower(o))
		}
		for _, r := range ex.Repos {
			out.ExcludeRepos = append(out.ExcludeRepos, strings.ToLower(r))
		}
	}
	return out
}

func (b *builder) runners(in []runnerBlock) []*Runner {
	out := make([]*Runner, 0, len(in))
	for i := range in {
		r := &in[i]
		phase := b.enum(runnerPhaseEnum, r.Phase, knownRunners[r.Name])
		run := &Runner{Name: r.Name, Image: r.Image, Phase: phase, Scanners: slices.Clone(r.Scanners)}
		if phase == PhaseTree && r.Name == "syft" {
			run.Format = derefOr(r.Format, DefaultRunnerFormat)
		} else {
			run.Format = deref(r.Format)
		}
		if phase == PhaseMatch {
			db := r.DB
			if db == nil {
				db = &runnerDBBlock{}
			}
			run.DB = &RunnerDB{
				CheckEvery: b.duration(db.CheckEvery, DefaultRunnerDBCheckEvery),
				MaxAge:     b.duration(db.MaxAge, DefaultRunnerDBMaxAge),
				VolumeSize: derefOr(db.VolumeSize, DefaultRunnerDBVolumeSize),
			}
		}
		out = append(out, run)
	}
	return out
}

// appRole decodes an app's role and the permissions its token asks for.
func (b *builder) appRole(a *appBlock, out *App) {
	out.Role = b.enum(roleEnum, a.Role, RoleRenovate)
	if out.Role == RoleScan {
		out.Permissions = DefaultScanPermissions()
		if len(a.Permissions) > 0 {
			out.Permissions = maps.Clone(a.Permissions)
		}
	}
}

// validateScanning checks the scanning settings: a scan App asks for
// read access only and a renovate App names no permissions; scanning
// needs security enabled, a scans block for its Apps, and runners boopd
// knows in their own phase.
func (b *builder) validateScanning(cfg *Config, raw *fileSchema) {
	security := cfg.Security.Enabled
	for i := range raw.Apps {
		b.validateAppRole(&raw.Apps[i], cfg.Apps[i], security, raw.Scans != nil)
	}

	b.validateScans(raw.Scans, security)

	names := make(map[string]hcl.Range, len(raw.Runners))
	for i := range raw.Runners {
		r := &raw.Runners[i]
		if first, dup := names[r.Name]; dup {
			b.errorf(r.DefRange, "Duplicate runner", "Runner %q is already defined at %s.", r.Name, first)
		}
		names[r.Name] = r.DefRange
		b.validateRunner(r, cfg.Runners[i], security)
	}
}

// validateAppRole checks an app's role: a renovate App names no
// permissions; a scan App asks for read access only and needs security
// and a scans block.
func (b *builder) validateAppRole(a *appBlock, app *App, security, scans bool) {
	if app.Role != RoleScan {
		if len(a.Permissions) > 0 {
			b.errorf(a.PermissionsRange, "Permissions on a renovate app",
				"app %q: permissions are for apps of role %q; a Renovate App's token asks for what the App was granted.", a.Name, RoleScan)
		}
		return
	}
	for _, k := range slices.Sorted(maps.Keys(app.Permissions)) {
		if v := app.Permissions[k]; v != PermissionRead {
			b.errorf(a.PermissionsRange, "Write permission on a scan app",
				"app %q asks for %s: %q; a scan App asks for %q access only.", a.Name, k, v, PermissionRead)
		}
	}
	if !security {
		b.errorf(a.DefRange, "Scan app without security", "app %q has role %q, which needs security { enabled = true }.", a.Name, RoleScan)
	}
	if !scans {
		b.errorf(a.DefRange, "Scan app without scans", "app %q has role %q, which needs a scans block.", a.Name, RoleScan)
	}
}

func (b *builder) validateScans(s *scansBlock, security bool) {
	if s == nil {
		return
	}
	if !security {
		b.errorf(s.DefRange, "Scans without security", "The scans block needs security { enabled = true }.")
	}
	if errs := validation.IsDNS1123Label(s.Namespace); len(errs) > 0 {
		b.errorf(s.NamespaceRange, "Invalid namespace", "scans.namespace %q: %s.", s.Namespace, strings.Join(errs, "; "))
	}
	if s.MaxConcurrent != nil && *s.MaxConcurrent < 1 {
		b.errorf(s.MaxConcurrentRange, "Invalid max_concurrent", "scans.max_concurrent must be at least 1.")
	}
	if s.Exclude == nil {
		return
	}
	for _, r := range s.Exclude.Repos {
		if owner, name, ok := strings.Cut(r, "/"); !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			b.errorf(s.Exclude.ReposRange, "Invalid exclude repo", "scans.exclude.repos %q must be owner/name.", r)
		}
	}
}

func (b *builder) validateRunner(r *runnerBlock, run *Runner, security bool) {
	if !security {
		b.errorf(r.DefRange, "Runner without security", "runner %q needs security { enabled = true }.", r.Name)
	}
	phase, known := knownRunners[r.Name]
	if !known {
		b.errorf(r.DefRange, "Unknown runner", "runner %q: boopd-scan knows %s.", r.Name,
			strings.Join(slices.Sorted(maps.Keys(knownRunners)), ", "))
		return
	}
	if run.Phase != phase {
		b.errorf(r.Phase.Range(), "Invalid runner phase", "runner %q runs in phase %q.", r.Name, phase)
	}
	if strings.TrimSpace(r.Image) == "" {
		b.errorf(r.ImageRange, "Invalid runner image", "runner %q needs an image.", r.Name)
	}
	if r.DB != nil {
		if phase != PhaseMatch {
			b.errorf(r.DB.DefRange, "Database on a tree runner", "runner %q reads no vulnerability database; db is for %q runners.",
				r.Name, PhaseMatch)
		} else if q, err := resource.ParseQuantity(run.DB.VolumeSize); err != nil || q.Sign() <= 0 {
			b.errorf(r.DB.VolumeSizeRange, "Invalid volume_size", "runner %q db.volume_size %q must be a positive quantity.",
				r.Name, run.DB.VolumeSize)
		}
	}
}

// hasTreeRunner reports whether a runner reads repositories.
func (c *Config) hasTreeRunner() bool {
	return slices.ContainsFunc(c.Runners, func(r *Runner) bool { return r.Phase == PhaseTree })
}

func (c *Config) hasMatchRunner() bool {
	return slices.ContainsFunc(c.Runners, func(r *Runner) bool { return r.Phase == PhaseMatch })
}
