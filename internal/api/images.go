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

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/store"
)

// The image reads (DESIGN-0012 § API / Interface Changes): one image by
// digest and its SBOM, the known images of an image purl, and a pull
// request's image updates with their
// matches by component. With image effects off, /images is 404 and no
// image_effects is attached.

// imageScope is who may see an image: an operator every one, else the
// caller's owners.
func imageScope(ctx context.Context) (store.Scope, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.Scope{}, err
	}
	if p.Operator {
		return store.Scope{All: true, Owners: []string{}}, nil
	}
	return p.Visible.Store(), nil
}

func (s *server) image(ctx context.Context, digest string) (*store.ImageDetail, error) {
	if !s.opts.Capabilities.Images {
		return nil, errNotFound
	}
	sc, err := imageScope(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.opts.Reader.ImageDetail(ctx, sc, digest)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	return d, err
}

// ListImages lists the known images of an image package URL's
// repository that the caller may see (IMPL-0007 note of 2026-12-08), so
// the package page's Image card works for an image no pull request
// updates.
func (s *server) ListImages(ctx context.Context, req gen.ListImagesRequestObject) (gen.ListImagesResponseObject, error) {
	if !s.opts.Capabilities.Images {
		return nil, errNotFound
	}
	repo, digest, ok := images.FromPurl(req.Params.Purl)
	if !ok {
		return nil, statusError(http.StatusBadRequest, "purl must be a pkg:docker or pkg:oci package URL")
	}
	sc, err := imageScope(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.opts.Reader.ImagesOfRepository(ctx, sc, repo, digest)
	if err != nil {
		return nil, err
	}
	items := make([]gen.ImageSummary, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		refs := r.Refs
		if refs == nil {
			refs = []string{}
		}
		items = append(items, gen.ImageSummary{
			Digest: r.Digest, Platform: r.Platform, State: r.State, ScannedAt: r.ScannedAt,
			LastReferredAt: r.LastReferredAt, References: refs,
		})
	}
	return gen.ListImages200JSONResponse{Repository: repo, Items: items}, nil
}

// GetImage reads one image the caller may see.
func (s *server) GetImage(ctx context.Context, req gen.GetImageRequestObject) (gen.GetImageResponseObject, error) {
	d, err := s.image(ctx, req.Digest)
	if err != nil {
		return nil, err
	}
	img := &d.Image
	out := gen.GetImage200JSONResponse{
		Digest: img.Digest, Repository: img.Repository, Platform: img.Platform, State: img.State, SizeBytes: img.SizeBytes,
		ComponentCount: int(img.ComponentCount), Distro: img.Distro, ScannedAt: img.ScannedAt, RetryAt: img.RetryAt,
		References: make([]gen.ImageReference, 0, len(d.References)),
	}
	for _, r := range d.References {
		out.References = append(out.References, gen.ImageReference{Repository: r.Repository, Reference: r.Reference, Platform: r.Platform})
	}
	if m := d.Match; m != nil {
		var c store.ImageMatchCounts
		if err := json.Unmarshal(m.Counts, &c); err != nil {
			return nil, fmt.Errorf("image %s counts: %w", img.Digest, err)
		}
		v, sev, base := m.DbVersion, effectCounts(&c.Severity), effectCounts(&c.Base)
		out.DbVersion, out.Counts, out.BaseCounts = &v, &sev, &base
	}
	return out, nil
}

// GetImageSBOM streams an image's SBOM, checked against its recorded
// SHA-256.
func (s *server) GetImageSBOM(ctx context.Context, req gen.GetImageSBOMRequestObject) (gen.GetImageSBOMResponseObject, error) {
	d, err := s.image(ctx, req.Digest)
	if err != nil {
		return nil, err
	}
	img := &d.Image
	if img.SbomKey == nil || s.opts.Objects == nil {
		return nil, errNotFound
	}
	sum := ""
	if img.Sha256 != nil {
		sum = *img.Sha256
	}
	data, err := s.opts.Objects.Get(ctx, *img.SbomKey, sum)
	if errors.Is(err, artifacts.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read image sbom %s: %w", *img.SbomKey, err)
	}
	disposition := fmt.Sprintf("attachment; filename=%q", artifacts.ImageSegment(img.Digest)+".cyclonedx.json")
	return gen.GetImageSBOM200ApplicationoctetStreamResponse{
		Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetImageSBOM200ResponseHeaders{ContentDisposition: &disposition},
	}, nil
}

// imageEffects is a branch's image updates with their digests and
// matches by component at the database each was computed at; nil with
// none.
func (s *server) imageEffects(ctx context.Context, fx *branchEffects, b branchRef) (*[]gen.ImageEffect, error) {
	ups := fx.images[b]
	if len(ups) == 0 || !s.opts.Capabilities.Images {
		return nil, nil //nolint:nilnil // nil is "attach nothing"
	}
	byDB := map[string][]string{}
	for _, u := range ups {
		if u.state.DigestFrom != "" && u.state.DigestTo != "" {
			byDB[u.state.DbVersion] = append(byDB[u.state.DbVersion], u.state.DigestFrom, u.state.DigestTo)
		}
	}
	matches := map[string]map[string][]effects.ImageMatch{}
	for v, digests := range byDB {
		m, err := s.opts.Reader.ImageMatchesFor(ctx, v, digests)
		if err != nil {
			return nil, err
		}
		matches[v] = m
	}
	out := make([]gen.ImageEffect, 0, len(ups))
	for _, u := range ups {
		out = append(out, imageEffect(u, matches[u.state.DbVersion]))
	}
	return &out, nil
}

// imageEffect is one image update as a pull request's detail shows it.
func imageEffect(u *imageUpdate, matches map[string][]effects.ImageMatch) gen.ImageEffect {
	st, t := &u.state, &u.tally.img
	out := gen.ImageEffect{
		PackageFile: st.PackageFile, PackageName: st.PackageName, State: st.State,
		Fixes: effectCounts(&t.Fixes), Introduces: effectCounts(&t.Introduces), Remains: effectCounts(&t.Remains),
		FixesBase: t.FixesBase, Summary: effects.ImageSummary(t.Fixes.Total(), t.FixesBase),
		Matches: []gen.ImageMatchEffect{},
	}
	for _, p := range []struct {
		dst **string
		v   string
	}{{&out.UnknownReason, st.UnknownReason}, {&out.DigestFrom, st.DigestFrom}, {&out.DigestTo, st.DigestTo}, {&out.DbVersion, st.DbVersion}} {
		if p.v != "" {
			v := p.v
			*p.dst = &v
		}
	}
	from, okf := matches[st.DigestFrom]
	to, okt := matches[st.DigestTo]
	if !okf || !okt {
		return out
	}
	fixes, introduces, remains := effects.ImageDiff(from, to)
	for _, g := range []struct {
		kind effects.Kind
		ms   []effects.ImageMatch
	}{{effects.Fixes, fixes}, {effects.Introduces, introduces}, {effects.Remains, remains}} {
		for i := range g.ms {
			m := &g.ms[i]
			e := gen.ImageMatchEffect{
				Effect: string(g.kind), AdvisoryId: m.AdvisoryID, Component: m.PurlBase, Severity: string(m.Severity), Base: m.Base(),
			}
			if m.Version != "" {
				v := m.Version
				e.Version = &v
			}
			if m.FixState != "" {
				fs := m.FixState
				e.FixState = &fs
			}
			out.Matches = append(out.Matches, e)
		}
	}
	// By component, then advisory, whatever the effect.
	sortImageMatches(out.Matches)
	return out
}

func sortImageMatches(ms []gen.ImageMatchEffect) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && lessMatch(&ms[j], &ms[j-1]); j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}

func lessMatch(a, b *gen.ImageMatchEffect) bool {
	if c := strings.Compare(a.Component, b.Component); c != 0 {
		return c < 0
	}
	return a.AdvisoryId < b.AdvisoryId
}
