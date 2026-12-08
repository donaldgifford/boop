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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/donaldgifford/boop/internal/config"
)

// imagesOn is scanning with effects and the given security.images body.
func imagesOn(body string) string {
	return effectsOn("  images {\n" + body + "  }\n")
}

func TestImages_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp)
	im := cfg.Security.Images
	if im.Enabled || im.Platform() != "linux/amd64" || im.MaxImageSize != 4<<30 || im.MaxConcurrent != 2 ||
		im.TagTTL != 24*time.Hour || im.Retention != 30*24*time.Hour || len(im.Registries) != 0 {
		t.Errorf("images = %+v, want the defaults", im)
	}
	if !slices.Equal(im.Allow, config.DefaultImagesAllow()) || !im.Allowed("Docker.io") || im.Allowed("registry.example.internal") {
		t.Errorf("allow = %v", im.Allow)
	}
	if cfg.Capabilities().Images {
		t.Error("the images capability is on without security.images")
	}
}

func TestImages_Settings(t *testing.T) {
	t.Parallel()
	src := minimalApp + securedStore + imagesOn(`    enabled        = true
    platforms      = ["linux/amd64", "linux/arm64"]
    max_image_size = "1Gi"
    max_concurrent = 3
    tag_ttl        = "6h"
    retention      = "240h"
    allow          = ["docker.io", "ghcr.io"]
    registry "registry.example.internal" {
      credentials_secret_ref {
        name = "boopd-image-pull"
        key  = "registry.example.internal"
      }
    }
    registry "docker.io" {
      mirror = "mirror.example.com/dockerhub"
    }
`) + storeApp
	cfg, diags := config.Parse("images.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Parse: %v", diags)
	}
	for _, d := range diags.Diagnostics {
		if d.Severity == hcl.DiagWarning {
			t.Errorf("warning with a docker.io mirror: %s", d.Summary)
		}
	}
	im := cfg.Security.Images
	if !im.Enabled || !slices.Equal(im.Platforms, []string{"linux/amd64", "linux/arm64"}) || im.MaxImageSize != 1<<30 ||
		im.MaxConcurrent != 3 || im.TagTTL != 6*time.Hour || im.Retention != 240*time.Hour {
		t.Errorf("images = %+v", im)
	}
	if !im.Allowed("registry.example.internal") || im.Allowed("quay.io") {
		t.Errorf("Allowed: a registry block's host is allowed, an unlisted one is not")
	}
	if r := im.Registry("docker.io"); r == nil || r.Mirror != "mirror.example.com/dockerhub" {
		t.Errorf("Registry(docker.io) = %+v", r)
	}
	if !cfg.Capabilities().Images {
		t.Error("the images capability is off")
	}

	// The credential is read from its mounted file by boopd-scan only.
	dir := t.TempDir()
	path := filepath.Join(dir, "boopd-image-pull", "registry.example.internal")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("reader:s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.SecretsDir = dir
	if err := cfg.ReadImageSecrets(); err != nil {
		t.Fatalf("ReadImageSecrets: %v", err)
	}
	if got := cfg.Security.Images.Registry("registry.example.internal").Credential.Reveal(); got != "reader:s3cret" {
		t.Errorf("credential = %q", got)
	}
}

func TestImages_Validation(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		src  string
		want string
	}{
		"images without effects": {
			strings.Replace(scanning, "security {\n  enabled = true\n", "security {\n  enabled = true\n  images {\n    enabled = true\n  }\n", 1),
			"needs security.effects",
		},
		"a platform that is not os/arch": {imagesOn("    platforms = [\"amd64\"]\n"), "must be os/arch"},
		"no platform":                    {imagesOn("    platforms = []\n"), "at least one platform"},
		"max_image_size":                 {imagesOn("    max_image_size = \"big\"\n"), "Invalid max_image_size"},
		"max_concurrent":                 {imagesOn("    max_concurrent = 0\n"), "Invalid max_concurrent"},
		"an IP address allowed":          {imagesOn("    allow = [\"10.0.0.5\"]\n"), "is an IP address"},
		"an IP address registry":         {imagesOn("    registry \"10.0.0.5:5000\" {}\n"), "is an IP address"},
		"a cluster-local registry": {
			imagesOn("    registry \"registry.boopd.svc.cluster.local\" {}\n"), "cluster-local name",
		},
		"a cluster-local mirror": {
			imagesOn("    registry \"docker.io\" {\n      mirror = \"cache.boopd.svc/hub\"\n    }\n"), "cluster-local name",
		},
		"a cluster-local registry names private = true": {
			imagesOn("    registry \"registry.boopd.svc:5000\" {}\n"), `needs registry "registry.boopd.svc:5000" { private = true }`,
		},
		"a private IP address registry": {
			imagesOn("    registry \"192.168.1.10:5000\" {\n      private = true\n    }\n"), "is an IP address",
		},
		"a private loopback name": {
			imagesOn("    registry \"registry.localhost\" {\n      private = true\n    }\n"), "loopback name",
		},
		"a cluster-local allow entry": {
			imagesOn("    allow = [\"registry.boopd.svc\"]\n    registry \"registry.boopd.svc\" {\n      private = true\n    }\n"),
			"cluster-local name",
		},
		// The docker.io block's private allows nothing for its mirror.
		"a cluster-local mirror of a private block": {
			imagesOn("    registry \"docker.io\" {\n      private = true\n      mirror = \"cache.boopd.svc/hub\"\n    }\n"),
			`needs registry "cache.boopd.svc" { private = true }`,
		},
		"a duplicate registry": {
			imagesOn("    registry \"ghcr.io\" {}\n    registry \"ghcr.io\" {}\n"), "Duplicate registry",
		},
		"a bad secret ref": {
			imagesOn(
				"    registry \"ghcr.io\" {\n      credentials_secret_ref {\n        name = \"Bad_Name\"\n        key = \"k\"\n      }\n    }\n",
			),
			"credentials_secret_ref.name",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("images.hcl", []byte(minimalApp+securedStore+tt.src+storeApp))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
}

// TestImages_Private: a registry block with private = true may name a
// cluster-local host, and a mirror at one when the mirror's own block
// is private; only those hosts are private.
func TestImages_Private(t *testing.T) {
	t.Parallel()
	src := minimalApp + securedStore + imagesOn(`    enabled = true
    allow   = ["ghcr.io"]
    registry "registry.boopd.svc.cluster.local:5000" {
      private = true
    }
    registry "harbor.lan" {
      private = true
    }
    registry "docker.io" {
      mirror = "harbor.lan/dockerhub"
    }
    registry "quay.io" {}
`) + storeApp
	cfg, diags := config.Parse("images.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Parse: %v", diags)
	}
	im := cfg.Security.Images
	if got, want := im.PrivateHosts(), []string{"registry.boopd.svc.cluster.local:5000", "harbor.lan"}; !slices.Equal(got, want) {
		t.Errorf("PrivateHosts = %v, want %v", got, want)
	}
	if !im.IsPrivate("Harbor.LAN") || im.IsPrivate("docker.io") || im.IsPrivate("quay.io") || im.IsPrivate("ghcr.io") {
		t.Error("IsPrivate: only the blocks that say private are private")
	}
	if !im.Allowed("registry.boopd.svc.cluster.local:5000") {
		t.Error("a private registry block's host is not allowed")
	}
}

// TestImages_DockerHubWarning: docker.io allowed with neither a
// credential nor a mirror is a warning, not an error (DESIGN-0012 §
// boopd.hcl).
func TestImages_DockerHubWarning(t *testing.T) {
	t.Parallel()
	_, diags := config.Parse("images.hcl", []byte(minimalApp+securedStore+imagesOn("    enabled = true\n")+storeApp))
	if diags.HasErrors() {
		t.Fatalf("Parse: %v", diags)
	}
	var warned bool
	for _, d := range diags.Diagnostics {
		warned = warned || (d.Severity == hcl.DiagWarning && strings.Contains(d.Summary, "Docker Hub"))
	}
	if !warned {
		t.Errorf("no Docker Hub warning in %v", diags)
	}
	_, diags = config.Parse("images.hcl", []byte(minimalApp+securedStore+
		imagesOn("    enabled = true\n    allow = [\"ghcr.io\"]\n")+storeApp))
	for _, d := range diags.Diagnostics {
		if d.Severity == hcl.DiagWarning && strings.Contains(d.Summary, "Docker Hub") {
			t.Errorf("Docker Hub warning without docker.io allowed")
		}
	}
}
