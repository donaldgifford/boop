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

package config_test

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
)

// scanning is the security, scans, runner and scan App blocks over
// securedStore and storeApp.
const scanning = `
security {
  enabled = true
}
scans {
  namespace = "boopd-scan"
  exclude {
    owners = ["Archive"]
    repos  = ["Acme/Large-Fixtures"]
  }
}
runner "syft" {
  image = "ghcr.io/anchore/syft:v1@sha256:00"
}
runner "grype" {
  image = "ghcr.io/anchore/grype:v0@sha256:00"
}
app "boop-scan" {
  role   = "scan"
  app_id = 2
  private_key_secret_ref {
    name = "boop-scan"
    key  = "key"
  }
}
`

func parseOK(t *testing.T, src string) *config.Config {
	t.Helper()
	cfg, diags := config.Parse("scans.hcl", []byte(src))
	if diags.HasErrors() {
		var b strings.Builder
		_, _ = diags.WriteTo(&b)
		t.Fatalf("Parse diagnostics:\n%s", b.String())
	}
	return cfg
}

func TestScans_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp)

	s := cfg.Scans
	if s == nil || s.Namespace != "boopd-scan" || s.MaxConcurrent != config.DefaultScansMaxConcurrent ||
		s.Cadence != 7*24*time.Hour || s.PendingTimeout != 5*time.Minute || s.Settle != time.Minute ||
		s.MinInterval != 15*time.Minute || s.MaxTarball != 2<<30 || s.IncludeForks {
		t.Errorf("scans = %+v", s)
	}
	if len(cfg.Runners) != 2 {
		t.Fatalf("runners = %+v", cfg.Runners)
	}
	if syft := cfg.Runners[0]; syft.Phase != config.PhaseTree || syft.Format != "cyclonedx-json" || syft.DB != nil {
		t.Errorf("syft = %+v", syft)
	}
	if grype := cfg.Runners[1]; grype.Phase != config.PhaseMatch || grype.DB == nil ||
		*grype.DB != (config.RunnerDB{CheckEvery: time.Hour, MaxAge: 48 * time.Hour, VolumeSize: "15Gi"}) {
		t.Errorf("grype = %+v", grype)
	}

	bot, scan := cfg.App("boop-bot"), cfg.App("boop-scan")
	if bot.Role != config.RoleRenovate || bot.Permissions != nil {
		t.Errorf("boop-bot = role %q permissions %v, want renovate and none", bot.Role, bot.Permissions)
	}
	if scan.Role != config.RoleScan || !maps.Equal(scan.Permissions, config.DefaultScanPermissions()) {
		t.Errorf("boop-scan = role %q permissions %v", scan.Role, scan.Permissions)
	}
	// Effects are off until security.effects turns them on (IMPL-0007
	// 13.1).
	if caps := cfg.Capabilities(); !caps.Findings || !caps.Scans || caps.Effects {
		t.Errorf("capabilities = %+v, want findings and scans, and effects off by default", caps)
	}
	withEffects := strings.Replace(
		scanning,
		"security {\n  enabled = true\n",
		"security {\n  enabled = true\n  effects {\n    enabled = true\n  }\n",
		1,
	)
	if caps := parseOK(t, minimalApp+securedStore+withEffects+storeApp).Capabilities(); !caps.Findings || !caps.Scans || !caps.Effects {
		t.Errorf("capabilities with security.effects = %+v, want findings, scans and effects", caps)
	}
	// Without a match runner there is no database to match purls against.
	treeOnly := strings.Replace(scanning, "runner \"grype\" {\n  image = \"ghcr.io/anchore/grype:v0@sha256:00\"\n}\n", "", 1)
	if caps := parseOK(t, minimalApp+securedStore+treeOnly+storeApp).Capabilities(); !caps.Scans || caps.Effects {
		t.Errorf("capabilities without a match runner = %+v, want scans and no effects", caps)
	}
}

func TestScans_ForRole(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp)
	for role, want := range map[string]string{config.RoleRenovate: "boop-bot", config.RoleScan: "boop-scan"} {
		got := cfg.ForRole(role)
		if len(got.Apps) != 1 || got.Apps[0].Name != want {
			t.Errorf("ForRole(%s) apps = %+v, want %s only", role, got.Apps, want)
		}
	}
	if len(cfg.Apps) != 2 {
		t.Errorf("ForRole changed the original: %d apps", len(cfg.Apps))
	}
	if n := len(cfg.RenovateApps()) + len(cfg.ScanApps()); n != 2 {
		t.Errorf("RenovateApps + ScanApps = %d, want 2", n)
	}
}

// TestScans_ForRoleRedis: boopd-scan's copy names no Redis credential,
// so its worker starts without the Secret the chart mounts in the
// Renovate worker only; the Renovate worker's keeps it.
func TestScans_ForRoleRedis(t *testing.T) {
	t.Parallel()
	redis := strings.Replace(minimalApp, "renovate {\n",
		"renovate {\n  redis_secret_ref {\n    name = \"boopd-redis-auth\"\n    key  = \"url\"\n  }\n", 1)
	cfg := parseOK(t, redis+securedStore+scanning+storeApp)
	if ref := cfg.ForRole(config.RoleScan).Renovate.RedisSecretRef; ref != nil {
		t.Errorf("ForRole(scan) Redis ref = %+v, want none", ref)
	}
	if ref := cfg.ForRole(config.RoleRenovate).Renovate.RedisSecretRef; ref == nil || ref.Name != "boopd-redis-auth" {
		t.Errorf("ForRole(renovate) Redis ref = %+v, want boopd-redis-auth", ref)
	}
	if cfg.Renovate.RedisSecretRef == nil {
		t.Error("ForRole changed the original's Redis ref")
	}

	endpoint := strings.Replace(minimalApp, "renovate {\n",
		"renovate {\n  redis_url = \"redis://renovate@redis:6379\"\n  redis_password_secret_ref {\n    name = \"r\"\n    key  = \"p\"\n  }\n", 1)
	scan := parseOK(t, endpoint+securedStore+scanning+storeApp).ForRole(config.RoleScan)
	if scan.Renovate.RedisEndpoint != "" || scan.Renovate.RedisPasswordSecretRef != nil {
		t.Errorf("ForRole(scan) Redis endpoint %q, password ref %+v; want neither", scan.Renovate.RedisEndpoint, scan.Renovate.RedisPasswordSecretRef)
	}
}

func TestScans_Excluded(t *testing.T) {
	t.Parallel()
	s := parseOK(t, minimalApp+securedStore+scanning+storeApp).Scans
	for slug, want := range map[string]bool{
		"archive/anything": true, "acme/large-fixtures": true, "ACME/Large-Fixtures": true, "acme/api": false,
	} {
		if got := s.Excluded(slug); got != want {
			t.Errorf("Excluded(%s) = %v, want %v", slug, got, want)
		}
	}
}

func TestScans_Validation(t *testing.T) {
	t.Parallel()
	scanApp := func(extra string) string {
		return "app \"boop-scan\" {\n  role = \"scan\"\n  app_id = 2\n" + extra +
			"  private_key_secret_ref {\n    name = \"s\"\n    key = \"k\"\n  }\n}\n"
	}
	sec := "security {\n  enabled = true\n}\n"
	scans := "scans {\n  namespace = \"boopd\"\n}\n"
	tests := map[string]struct{ src, want string }{
		"write permission": {
			sec + scans + scanApp("  permissions = { contents = \"write\" }\n"), "a scan App asks for \"read\" access only",
		},
		"permissions on a renovate app": {
			sec + scans + strings.Replace(scanApp("  permissions = { contents = \"read\" }\n"), "\"scan\"", "\"renovate\"", 1),
			"permissions are for apps of role",
		},
		"unknown role":              {sec + scans + strings.Replace(scanApp(""), "\"scan\"", "\"audit\"", 1), "app.role"},
		"scan app without security": {scans + scanApp(""), "which needs security"},
		"scan app without scans":    {sec + scanApp(""), "which needs a scans block"},
		"scans without security":    {scans, "The scans block needs security"},
		"bad namespace":             {sec + "scans {\n  namespace = \"Not_A_Label\"\n}\n", "scans.namespace"},
		"bad max_concurrent":        {sec + "scans {\n  namespace = \"b\"\n  max_concurrent = 0\n}\n", "at least 1"},
		"bad max_tarball":           {sec + "scans {\n  namespace = \"b\"\n  max_tarball = \"lots\"\n}\n", "scans.max_tarball"},
		"bad exclude repo": {
			sec + "scans {\n  namespace = \"b\"\n  exclude {\n    repos = [\"no-slash\"]\n  }\n}\n", "must be owner/name",
		},
		"unknown runner":          {sec + "runner \"semgrep\" {\n  image = \"x\"\n}\n", "boopd-scan knows grype, syft, trivy"},
		"wrong phase":             {sec + "runner \"syft\" {\n  image = \"x\"\n  phase = \"match\"\n}\n", "runs in phase \"tree\""},
		"db on a tree runner":     {sec + "runner \"trivy\" {\n  image = \"x\"\n  db {}\n}\n", "db is for \"match\" runners"},
		"runner without security": {"runner \"syft\" {\n  image = \"x\"\n}\n", "needs security"},
		"duplicate runner": {
			sec + "runner \"syft\" {\n  image = \"x\"\n}\nrunner \"syft\" {\n  image = \"y\"\n}\n", "Duplicate runner",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("scans.hcl", []byte(minimalApp+securedStore+tt.src+storeApp))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics do not mention %q:\n%s", tt.want, b.String())
			}
		})
	}
}
