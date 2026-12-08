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

package registry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
)

// Fetch errors, each an exit code of boopd-scan fetch-image.
var (
	// ErrTooLarge is an image whose layers sum past the limit; nothing
	// was pulled.
	ErrTooLarge = errors.New("image is larger than max_image_size")
	// ErrNotAnImage is a manifest whose config is not an image's.
	ErrNotAnImage = errors.New("manifest is not a container image")
	// ErrDenied is a host outside the allowlist.
	ErrDenied = errors.New("registry is not allowed")
)

// RegistryError is a registry's refusal while fetching: the reason, and
// for a 429 how long to wait.
type RegistryError struct {
	Reason     effects.Reason
	RetryAfter time.Duration
	Err        error
}

func (e *RegistryError) Error() string { return fmt.Sprintf("registry: %s: %v", e.Reason, e.Err) }

func (e *RegistryError) Unwrap() error { return e.Err }

// Fetch pulls repository@digest, a platform manifest, into an OCI layout
// at dir. It reads the manifest first and stops with ErrTooLarge, before
// any layer is pulled, when the layers sum past maxSize, and with
// ErrNotAnImage for a manifest whose config is not an image's. Each blob
// is verified against its digest and size as it is written. It returns
// the compressed size.
func (c *Client) Fetch(ctx context.Context, repository, digest string, maxSize int64, dir string) (int64, error) {
	host := images.Host(repository)
	if !c.Allowed(host) {
		return 0, fmt.Errorf("%w: %s", ErrDenied, host)
	}
	repo, err := c.repo(repository)
	if err != nil {
		return 0, err
	}
	rt := &retryAfter{base: c.transport(repository)}
	opts, err := c.options(ctx, host, rt)
	if err != nil {
		return 0, err
	}
	if _, err := v1.NewHash(digest); err != nil {
		return 0, fmt.Errorf("digest %q: %w", digest, err)
	}
	n, err := fetch(repo.Digest(digest), opts, maxSize, dir)
	if reason, ok := Reason(err); ok {
		e := &RegistryError{Reason: reason, Err: err}
		if reason == effects.ReasonRateLimited {
			e.RetryAfter = rt.after()
		}
		return n, e
	}
	return n, err
}

func fetch(d name.Digest, opts []remote.Option, maxSize int64, dir string) (int64, error) {
	img, err := remote.Image(d, opts...)
	if err != nil {
		return 0, err
	}
	m, err := img.Manifest()
	if err != nil {
		return 0, err
	}
	if !images.IsImageConfig(string(m.Config.MediaType)) {
		return 0, fmt.Errorf("%w: config %s", ErrNotAnImage, m.Config.MediaType)
	}
	size := layerSize(m)
	if maxSize > 0 && size > maxSize {
		return size, fmt.Errorf("%w: %d bytes, limit %d", ErrTooLarge, size, maxSize)
	}
	p, err := layout.Write(dir, empty.Index)
	if err != nil {
		return size, err
	}
	if err := p.AppendImage(img); err != nil {
		return size, fmt.Errorf("write layout: %w", err)
	}
	return size, nil
}
