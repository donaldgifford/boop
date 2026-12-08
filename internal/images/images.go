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

// Package images names the two images of a Renovate image update
// (DESIGN-0012 § From an update to two digests). The purl is not used: it
// carries Renovate's version, which is not always the tag (debian:12-slim
// is stored as version 12, INV-0006). A side is named by its repository,
// registry host and path, and its reference: the digest the report gives,
// else the value as written. FromPurl goes the other way for a package
// page, from an image purl to its repository. The package is pure; the
// registry is reached by boopd-scan's ResolveImages, and the store joins
// what it resolved.
package images

import (
	"fmt"
	"net"
	"regexp"
	"strings"

	packageurl "github.com/package-url/packageurl-go"

	"github.com/donaldgifford/boop/internal/effects"
)

// DockerHub is Docker Hub's registry host, as boopd names it.
const DockerHub = "docker.io"

// Datasource is Renovate's datasource for every image reference, and for
// OCI Helm charts and devcontainer features too.
const Datasource = "docker"

// DepTypeHelmChart is the depType Renovate's kustomize extractor gives a
// helmCharts entry: an OCI chart, never an image, known without a
// registry request (DESIGN-0012 § From an update to two digests).
const DepTypeHelmChart = "HelmChart"

// The media types of an image's config. Anything else under a manifest,
// a Helm chart's above all, is not an image.
const (
	MediaTypeOCIConfig    = "application/vnd.oci.image.config.v1+json"
	MediaTypeDockerConfig = "application/vnd.docker.container.image.v1+json"
	MediaTypeHelmConfig   = "application/vnd.cncf.helm.config.v1+json"
)

// IsImageConfig reports whether a manifest's config media type is a
// container image's.
func IsImageConfig(mediaType string) bool {
	return mediaType == MediaTypeOCIConfig || mediaType == MediaTypeDockerConfig
}

// Repository is the registry host and path of a Renovate package name:
// golang is docker.io/library/golang, ghcr.io/x/y stays as it is. The
// host is lowercased and Docker Hub's aliases are folded into docker.io.
func Repository(packageName string) string {
	name := strings.ToLower(strings.TrimSpace(packageName))
	host, path := DockerHub, name
	if first, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, path = first, rest
	}
	switch host {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com":
		host = DockerHub
	default:
	}
	if host == DockerHub && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	return host + "/" + path
}

// FromPurl is the repository and digest an image package URL names
// (DESIGN-0004 § Package identity), for GET /images?purl=:
// pkg:docker/library/debian@12 is docker.io/library/debian, a
// repository_url qualifier naming the registry, and
// pkg:oci/debian@sha256:…?repository_url=docker.io/library/debian is that
// repository and the digest. A tag version gives no digest: Renovate's
// version is not always the tag (debian:12-slim is version 12, INV-0006),
// so the repository is all a tag names reliably. ok is false for any
// other type or an unparsable purl.
func FromPurl(s string) (repository, digest string, ok bool) {
	p, err := packageurl.FromString(s)
	if err != nil || p.Name == "" {
		return "", "", false
	}
	q := p.Qualifiers.Map()
	switch p.Type {
	case packageurl.TypeDocker:
		name := p.Name
		if p.Namespace != "" {
			name = p.Namespace + "/" + name
		}
		if reg := strings.Trim(q["repository_url"], "/"); reg != "" {
			name = reg + "/" + name
		}
		repository = Repository(name)
	case packageurl.TypeOCI:
		repository = Repository(p.Name)
		if repo := strings.Trim(q["repository_url"], "/"); repo != "" {
			repository = Repository(repo)
		}
	default:
		return "", "", false
	}
	if strings.HasPrefix(p.Version, "sha256:") {
		digest = p.Version
	}
	return repository, digest, true
}

// Host is a repository's registry host.
func Host(repository string) string {
	host, _, _ := strings.Cut(repository, "/")
	return host
}

// Path is a repository's path on its registry.
func Path(repository string) string {
	_, path, _ := strings.Cut(repository, "/")
	return path
}

// Side is one side of an image update: the repository and the reference
// to resolve, or the reason there is nothing to resolve.
type Side struct {
	Repository string
	// Reference is a digest (sha256:…) or a tag.
	Reference string
	// Reason is set when the side cannot be resolved at all.
	Reason effects.Reason
}

// Digest reports whether the reference is a digest.
func (s *Side) Digest() bool { return strings.HasPrefix(s.Reference, "sha256:") }

// Update is the Renovate fields of one image update that name its two
// images.
type Update struct {
	PackageName string
	// DepType is the dependency's depType, where the report gives one.
	DepType                  string
	CurrentValue, NewValue   string
	CurrentDigest, NewDigest string
}

// Sides names the two images: each side by its reported digest, else its
// value as written. A side with neither is no-reference, and a HelmChart
// entry is not-an-image on both sides.
func Sides(u *Update) (from, to Side) {
	repo := Repository(u.PackageName)
	if u.DepType == DepTypeHelmChart {
		return Side{Repository: repo, Reason: effects.ReasonNotAnImage}, Side{Repository: repo, Reason: effects.ReasonNotAnImage}
	}
	return side(repo, u.CurrentDigest, u.CurrentValue), side(repo, u.NewDigest, u.NewValue)
}

func side(repo, digest, value string) Side {
	switch {
	case digest != "":
		return Side{Repository: repo, Reference: digest}
	case value != "":
		// A value can carry its own digest: name:tag@sha256:… is written
		// as the value 1.2@sha256:… by some managers.
		if _, d, ok := strings.Cut(value, "@"); ok && strings.HasPrefix(d, "sha256:") {
			return Side{Repository: repo, Reference: d}
		}
		return Side{Repository: repo, Reference: value}
	default:
		return Side{Repository: repo, Reason: effects.ReasonNoReference}
	}
}

// platformRe is os/arch with an optional variant: linux/amd64,
// linux/arm64/v8.
var platformRe = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9_]+(/[a-z0-9]+)?$`)

// ValidPlatform reports whether p is os/arch[/variant].
func ValidPlatform(p string) bool { return platformRe.MatchString(p) }

// hostRe is a registry host: DNS labels with an optional port.
var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?$`)

// clusterSuffixes are names that resolve inside a cluster.
var clusterSuffixes = []string{".local", ".svc", ".cluster.local", ".internal.cluster", ".localhost"}

// CheckHost reports why a registry host cannot be allowlisted: an IP
// address, a cluster-local name, or not a host name (DESIGN-0012 §
// boopd.hcl). A mirror's host is checked the same way.
func CheckHost(host string) error { return checkHost(host, false) }

// CheckPrivateHost is CheckHost for a registry declared private
// (DESIGN-0012 § Which hosts boopd will fetch from, amended
// 2026-12-08): a cluster-local name is allowed; an IP address, a
// .localhost name and anything that is not a host name still are not.
func CheckPrivateHost(host string) error { return checkHost(host, true) }

func checkHost(host string, private bool) error {
	h := strings.ToLower(host)
	name := HostName(h)
	switch {
	case net.ParseIP(strings.Trim(name, "[]")) != nil:
		return fmt.Errorf("%q is an IP address", host)
	case name == "localhost" || !strings.Contains(name, "."):
		return fmt.Errorf("%q is not a registry host name", host)
	case !hostRe.MatchString(h):
		return fmt.Errorf("%q is not a registry host name", host)
	case strings.HasSuffix(name, ".localhost"):
		return fmt.Errorf("%q is a loopback name", host)
	case private:
		return nil
	}
	for _, s := range clusterSuffixes {
		if strings.HasSuffix(name, s) {
			return fmt.Errorf("%q is a cluster-local name", host)
		}
	}
	return nil
}

// HostName is a registry host without its port, lower-cased: the name
// that is resolved and dialled.
func HostName(host string) string {
	h := strings.ToLower(host)
	if hp, _, err := net.SplitHostPort(h); err == nil {
		return hp
	}
	return h
}
