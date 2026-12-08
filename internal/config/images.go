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
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/donaldgifford/boop/internal/images"
)

// The image settings (DESIGN-0012 § boopd.hcl): security.images turns
// image update effects on, and says which registries boopd-scan may
// fetch from and with which credential or mirror.

// Image defaults.
const (
	DefaultImagesMaxImageSize  = "4Gi"
	DefaultImagesMaxConcurrent = 2
	DefaultImagesTagTTL        = 24 * time.Hour
	DefaultImagesRetention     = 30 * 24 * time.Hour
	// DefaultImagesPlatform is the one platform scanned by default.
	DefaultImagesPlatform = "linux/amd64"
)

// DefaultImagesAllow is the common public registries (DESIGN-0012 §
// Which hosts boopd will fetch from).
func DefaultImagesAllow() []string {
	return []string{
		images.DockerHub, "ghcr.io", "quay.io", "gcr.io", "registry.k8s.io", "mcr.microsoft.com", "public.ecr.aws",
	}
}

// imagesBlock is security.images.
type imagesBlock struct {
	Enabled            *bool           `hcl:"enabled,optional"`
	Platforms          []string        `hcl:"platforms,optional"`
	PlatformsRange     hcl.Range       `hcl:"platforms,attr_value_range"`
	MaxImageSize       *string         `hcl:"max_image_size,optional"`
	MaxImageSizeRange  hcl.Range       `hcl:"max_image_size,attr_value_range"`
	MaxConcurrent      *int            `hcl:"max_concurrent,optional"`
	MaxConcurrentRange hcl.Range       `hcl:"max_concurrent,attr_value_range"`
	TagTTL             hcl.Expression  `hcl:"tag_ttl,optional"`
	Retention          hcl.Expression  `hcl:"retention,optional"`
	Allow              []string        `hcl:"allow,optional"`
	AllowRange         hcl.Range       `hcl:"allow,attr_value_range"`
	Registries         []registryBlock `hcl:"registry,block"`
	DefRange           hcl.Range       `hcl:",def_range"`
}

// registryBlock is a registry block, labelled with its host.
type registryBlock struct {
	Host                 string          `hcl:"host,label"`
	Mirror               *string         `hcl:"mirror,optional"`
	Private              *bool           `hcl:"private,optional"`
	MirrorRange          hcl.Range       `hcl:"mirror,attr_value_range"`
	CredentialsSecretRef *secretRefBlock `hcl:"credentials_secret_ref,block"`
	DefRange             hcl.Range       `hcl:",def_range"`
}

// Images is security.images.
type Images struct {
	// Enabled turns image effects on. It needs security.effects.
	Enabled bool
	// Platforms are os/arch; an image's effect is the first one's.
	Platforms []string
	// MaxImageSize is the compressed size cap, in bytes.
	MaxImageSize int64
	// MaxConcurrent caps image Jobs, each also a capacity/scans lease.
	MaxConcurrent int
	// TagTTL is how long a tag's resolution is kept.
	TagTTL time.Duration
	// Retention is how long an image no update refers to is kept.
	Retention time.Duration
	// Allow is the registry hosts boopd-scan may fetch from; a registry
	// block's host is allowed too.
	Allow      []string
	Registries []*Registry
}

// Registry is a registry block: a host's pull credential, a mirror
// fetched from in its place, or both.
type Registry struct {
	Host string
	// Mirror is host[/path] of a pull-through cache.
	Mirror               string
	CredentialsSecretRef *SecretRef
	// Private lets this host, and only this host, be resolved to and
	// dialled at a private address (DESIGN-0012 § Which hosts boopd will
	// fetch from, amended 2026-12-08). A mirror is dialled privately only
	// when its own host has a registry block that says so.
	Private bool
	// Credential is the pull credential, read by ReadImageSecrets:
	// "username:password", or a Docker config JSON whose auths name the
	// host.
	Credential Secret
}

// Platform is the platform an image effect is computed for.
func (i *Images) Platform() string {
	if len(i.Platforms) == 0 {
		return DefaultImagesPlatform
	}
	return i.Platforms[0]
}

// Allowed reports whether boopd-scan may fetch from host.
func (i *Images) Allowed(host string) bool {
	h := strings.ToLower(host)
	return slices.Contains(i.Allow, h) || i.Registry(h) != nil
}

// Registry is host's registry block, nil for none.
func (i *Images) Registry(host string) *Registry {
	h := strings.ToLower(host)
	for _, r := range i.Registries {
		if r.Host == h {
			return r
		}
	}
	return nil
}

// PrivateHosts are the registry blocks' hosts that say private = true,
// in the order they are written.
func (i *Images) PrivateHosts() []string {
	var out []string
	for _, r := range i.Registries {
		if r.Private {
			out = append(out, r.Host)
		}
	}
	return out
}

// IsPrivate reports whether host has a registry block that says
// private = true.
func (i *Images) IsPrivate(host string) bool {
	r := i.Registry(host)
	return r != nil && r.Private
}

func (b *builder) images(in *imagesBlock) Images {
	out := Images{
		Platforms: []string{DefaultImagesPlatform}, MaxConcurrent: DefaultImagesMaxConcurrent,
		TagTTL: DefaultImagesTagTTL, Retention: DefaultImagesRetention, Allow: DefaultImagesAllow(),
	}
	if q, err := resource.ParseQuantity(DefaultImagesMaxImageSize); err == nil {
		out.MaxImageSize = q.Value()
	}
	if in == nil {
		return out
	}
	out.Enabled = derefOr(in.Enabled, false)
	if in.Platforms != nil {
		out.Platforms = slices.Clone(in.Platforms)
	}
	out.MaxConcurrent = derefOr(in.MaxConcurrent, DefaultImagesMaxConcurrent)
	out.TagTTL = b.duration(in.TagTTL, DefaultImagesTagTTL)
	out.Retention = b.duration(in.Retention, DefaultImagesRetention)
	if in.MaxImageSize != nil {
		if q, err := resource.ParseQuantity(*in.MaxImageSize); err != nil || q.Sign() <= 0 {
			b.errorf(in.MaxImageSizeRange, "Invalid max_image_size",
				"security.images.max_image_size %q must be a positive quantity, such as 4Gi.", *in.MaxImageSize)
		} else {
			out.MaxImageSize = q.Value()
		}
	}
	if in.Allow != nil {
		out.Allow = make([]string, 0, len(in.Allow))
		for _, h := range in.Allow {
			out.Allow = append(out.Allow, strings.ToLower(h))
		}
	}
	for i := range in.Registries {
		r := &in.Registries[i]
		out.Registries = append(out.Registries, &Registry{
			Host: strings.ToLower(r.Host), Mirror: deref(r.Mirror), Private: derefOr(r.Private, false),
			CredentialsSecretRef: secretRef(r.CredentialsSecretRef),
		})
	}
	return out
}

// validateImages checks security.images: it needs effects; platforms
// are os/arch; hosts, allowed or with a registry block, and mirrors are
// registry host names, never an IP address, and a cluster-local name
// only for a host whose registry block says private = true; and
// docker.io allowed with neither a credential nor a mirror is warned
// about, as one pass can run out of anonymous pulls (INV-0006).
func (b *builder) validateImages(cfg *Config, in *imagesBlock) {
	if in == nil {
		return
	}
	im := &cfg.Security.Images
	if im.Enabled && !cfg.Security.Effects.Enabled {
		b.errorf(in.DefRange, "Images without effects", "security.images needs security.effects { enabled = true }.")
	}
	if len(im.Platforms) == 0 {
		b.errorf(in.PlatformsRange, "Invalid platforms", "security.images.platforms must name at least one platform.")
	}
	for _, p := range im.Platforms {
		if !images.ValidPlatform(p) {
			b.errorf(in.PlatformsRange, "Invalid platform", "security.images.platforms %q must be os/arch, such as linux/amd64.", p)
		}
	}
	if in.MaxConcurrent != nil && *in.MaxConcurrent < 1 {
		b.errorf(in.MaxConcurrentRange, "Invalid max_concurrent", "security.images.max_concurrent must be at least 1.")
	}
	b.validateRegistries(in, im)
	if slices.Contains(im.Allow, images.DockerHub) {
		if r := im.Registry(images.DockerHub); r == nil || (r.Mirror == "" && r.CredentialsSecretRef == nil) {
			b.warnf(in.DefRange, "Docker Hub without a credential or mirror",
				"security.images allows docker.io with neither a credential nor a mirror; anonymous pulls run out within one pass "+
					"over a small estate. Add registry \"docker.io\" with credentials_secret_ref, a mirror or both.")
		}
	}
}

// validateRegistries checks the allowed hosts and the registry blocks.
func (b *builder) validateRegistries(in *imagesBlock, im *Images) {
	for _, h := range im.Allow {
		if err := images.CheckHost(h); err != nil {
			b.errorf(in.AllowRange, "Invalid allowed registry", "security.images.allow: %v.", err)
		}
	}
	seen := map[string]hcl.Range{}
	for i := range in.Registries {
		b.validateRegistry(&in.Registries[i], im.Registries[i], im, seen)
	}
}

// validateRegistry checks one registry block. A host, or a mirror's
// host, may be a cluster-local name only when that host's own block
// says private = true; an IP address never.
func (b *builder) validateRegistry(r *registryBlock, reg *Registry, im *Images, seen map[string]hcl.Range) {
	if first, dup := seen[reg.Host]; dup {
		b.errorf(r.DefRange, "Duplicate registry", "Registry %q is already defined at %s.", r.Host, first)
	}
	seen[reg.Host] = r.DefRange
	if err := checkRegistryHost(reg.Host, reg.Private); err != nil {
		b.errorf(r.DefRange, "Invalid registry", "registry: %v%s.", err, privateHint(err, reg.Host, reg.Private))
	}
	if reg.Mirror != "" {
		host := images.Host(reg.Mirror)
		private := im.IsPrivate(host)
		if err := checkRegistryHost(host, private); err != nil {
			b.errorf(r.MirrorRange, "Invalid mirror", "registry %q mirror: %v%s.", r.Host, err, privateHint(err, host, private))
		}
	}
	if r.CredentialsSecretRef != nil {
		b.validateSecretRef(r.CredentialsSecretRef, fmt.Sprintf("registry %q credentials_secret_ref", r.Host))
	}
}

// checkRegistryHost is images.CheckPrivateHost for a host declared
// private, else images.CheckHost.
func checkRegistryHost(host string, private bool) error {
	if private {
		return images.CheckPrivateHost(host)
	}
	return images.CheckHost(host)
}

// privateHint points an undeclared cluster-local host at private = true.
func privateHint(err error, host string, private bool) string {
	if private || images.CheckPrivateHost(host) != nil || err == nil {
		return ""
	}
	return fmt.Sprintf("; a registry at a private address needs registry %q { private = true }", host)
}

// ReadImageSecrets reads each registry block's pull credential from the
// file its ref names under SecretsDir. boopd-scan's worker calls it with
// security.images on; boopd never does. A missing or empty file is an
// error naming its path; every failure is reported.
func (c *Config) ReadImageSecrets() error {
	var errs []error
	for _, r := range c.Security.Images.Registries {
		if r.CredentialsSecretRef == nil {
			continue
		}
		v, err := readSecret(r.CredentialsSecretRef.Path(c.SecretsDir))
		if err != nil {
			errs = append(errs, fmt.Errorf("registry %q credential: %w", r.Host, err))
			continue
		}
		r.Credential = Secret{value: bytes.TrimSpace(v.value)}
	}
	return errors.Join(errs...)
}
