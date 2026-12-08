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

package images_test

import (
	"testing"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
)

func TestRepository(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"golang":                            "docker.io/library/golang",
		"rancher/k3s":                       "docker.io/rancher/k3s",
		"docker.io/library/debian":          "docker.io/library/debian",
		"index.docker.io/nginx":             "docker.io/library/nginx",
		"gcr.io/distroless/static-debian12": "gcr.io/distroless/static-debian12",
		"GHCR.io/Owner/App":                 "ghcr.io/owner/app",
		"localhost:5000/x":                  "localhost:5000/x",
		"registry.example.internal/team/a":  "registry.example.internal/team/a",
	} {
		if got := images.Repository(in); got != want {
			t.Errorf("Repository(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSides is INV-0006's cases: the value as written, not the version,
// and the reported digest where there is one.
func TestSides(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		u        images.Update
		from, to images.Side
	}{
		{
			name: "debian:12-slim rebuilt keeps -slim and its digests",
			u: images.Update{
				PackageName: "debian", CurrentValue: "12-slim", NewValue: "12-slim",
				CurrentDigest: "sha256:56ff", NewDigest: "sha256:e67e",
			},
			from: images.Side{Repository: "docker.io/library/debian", Reference: "sha256:56ff"},
			to:   images.Side{Repository: "docker.io/library/debian", Reference: "sha256:e67e"},
		},
		{
			name: "a plain tag resolves by its values",
			u:    images.Update{PackageName: "golang", CurrentValue: "1.27.2", NewValue: "1.27.4"},
			from: images.Side{Repository: "docker.io/library/golang", Reference: "1.27.2"},
			to:   images.Side{Repository: "docker.io/library/golang", Reference: "1.27.4"},
		},
		{
			name: "pinDigest: a tag on one side, the digest on the other",
			u:    images.Update{PackageName: "alpine", CurrentValue: "3.22", NewValue: "3.22", NewDigest: "sha256:4934"},
			from: images.Side{Repository: "docker.io/library/alpine", Reference: "3.22"},
			to:   images.Side{Repository: "docker.io/library/alpine", Reference: "sha256:4934"},
		},
		{
			name: "neither value nor digest is no-reference",
			u:    images.Update{PackageName: "gcr.io/distroless/static-debian12", NewDigest: "sha256:d75c"},
			from: images.Side{Repository: "gcr.io/distroless/static-debian12", Reason: effects.ReasonNoReference},
			to:   images.Side{Repository: "gcr.io/distroless/static-debian12", Reference: "sha256:d75c"},
		},
		{
			name: "a kustomize HelmChart is not an image",
			u:    images.Update{PackageName: "ghcr.io/x/charts/y", DepType: images.DepTypeHelmChart, CurrentValue: "1", NewValue: "2"},
			from: images.Side{Repository: "ghcr.io/x/charts/y", Reason: effects.ReasonNotAnImage},
			to:   images.Side{Repository: "ghcr.io/x/charts/y", Reason: effects.ReasonNotAnImage},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			from, to := images.Sides(&tt.u)
			if from != tt.from || to != tt.to {
				t.Errorf("Sides = %+v, %+v; want %+v, %+v", from, to, tt.from, tt.to)
			}
		})
	}
}

func TestCheckHost(t *testing.T) {
	t.Parallel()
	for host, ok := range map[string]bool{
		"docker.io": true, "registry.example.internal": true, "ghcr.io": true, "registry.local:5000": false,
		"10.0.0.5": false, "10.0.0.5:5000": false, "[::1]:5000": false, "localhost": false,
		"registry.boopd.svc": false, "registry.boopd.svc.cluster.local": false, "registry": false, "a b.io": false,
	} {
		if err := images.CheckHost(host); (err == nil) != ok {
			t.Errorf("CheckHost(%q) = %v, want ok %v", host, err, ok)
		}
	}
}

// TestCheckPrivateHost: a registry declared private may be a
// cluster-local name, never an IP address or a loopback name.
func TestCheckPrivateHost(t *testing.T) {
	t.Parallel()
	for host, ok := range map[string]bool{
		"harbor.lan": true, "registry.boopd.svc": true, "registry.boopd.svc.cluster.local:5000": true,
		"registry.local:5000": true, "docker.io": true,
		"192.168.1.10": false, "192.168.1.10:5000": false, "[fd00::1]:5000": false, "localhost": false,
		"registry.localhost": false, "registry": false, "a b.io": false,
	} {
		if err := images.CheckPrivateHost(host); (err == nil) != ok {
			t.Errorf("CheckPrivateHost(%q) = %v, want ok %v", host, err, ok)
		}
	}
}

func TestHostName(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]string{
		"Harbor.LAN": "harbor.lan", "registry.boopd.svc:5000": "registry.boopd.svc", "[fd00::1]:5000": "fd00::1",
	} {
		if got := images.HostName(host); got != want {
			t.Errorf("HostName(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestValidPlatform(t *testing.T) {
	t.Parallel()
	for p, ok := range map[string]bool{"linux/amd64": true, "linux/arm64/v8": true, "amd64": false, "linux/": false, "Linux/AMD64": false} {
		if images.ValidPlatform(p) != ok {
			t.Errorf("ValidPlatform(%q) = %v, want %v", p, !ok, ok)
		}
	}
}
