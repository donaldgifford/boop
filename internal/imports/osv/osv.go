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

// Package osv is the osv pull source (DESIGN-0008 § The adapter
// interface, IMPL-0007 10.9): it asks api.osv.dev, or a mirror, which
// advisories affect the versioned purls boopd's components already
// hold, in batches, and writes one osv-scanner-shaped document per
// repository. A query answers only for the packages it asked about, so
// each document is partial: what OSV stops reporting drains through the
// source's stale_after, never by omission.
package osv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/store/db"
)

// Name is the adapter's name in boopd.hcl.
const Name = "osv"

// Defaults.
const (
	// DefaultEndpoint is OSV's public API.
	DefaultEndpoint = "https://api.osv.dev"
	// MaxBatch is the most queries /v1/querybatch takes in one request.
	MaxBatch = 1000
	// MaxPages caps the pages followed for one batch.
	MaxPages = 20
	// maxResponse caps one response body.
	maxResponse = 32 << 20
)

// PURLs lists the versioned purls the store's components hold, with the
// repositories that have each; *store.Store is one.
type PURLs interface {
	ComponentPURLs(ctx context.Context) ([]db.ComponentPURLsRow, error)
}

// Adapter is the osv source: Pull queries OSV, Decode is the osv format
// decoder.
type Adapter struct {
	endpoint string
	http     *http.Client
	purls    PURLs
	batch    int
	// Now is the cursor's clock; time.Now when nil.
	Now func() time.Time
}

// New is the osv adapter against endpoint (DefaultEndpoint when empty).
func New(endpoint string, hc *http.Client, purls PURLs) *Adapter {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	return &Adapter{endpoint: strings.TrimSuffix(endpoint, "/"), http: hc, purls: purls, batch: MaxBatch}
}

// WithBatch sets the batch size, at most MaxBatch (tests).
func (a *Adapter) WithBatch(n int) *Adapter {
	a.batch = min(max(n, 1), MaxBatch)
	return a
}

// Name is "osv".
func (*Adapter) Name() string { return Name }

// Decode is the osv format decoder.
func (*Adapter) Decode(body []byte) (*imports.Document, error) {
	d, err := decode.DecodeOSV(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return d.Document(), nil
}

// Pull queries OSV for every versioned purl the store holds and returns
// one document per repository that has an affected package, with
// Raw.RepoID set. OSV has no cursor to page by, so every pass asks
// again; the cursor is the time of the pass.
func (a *Adapter) Pull(ctx context.Context, _ string) ([]imports.Raw, string, error) {
	rows, err := a.purls.ComponentPURLs(ctx)
	if err != nil {
		return nil, "", err
	}
	purls, repos := canonical(rows)
	ids := map[string][]string{}
	for chunk := range slices.Chunk(purls, a.batch) {
		if err := a.queryBatch(ctx, chunk, ids); err != nil {
			return nil, "", err
		}
	}
	records, err := a.records(ctx, purls, ids)
	if err != nil {
		return nil, "", err
	}
	next := a.now().UTC().Format(time.RFC3339)
	out, err := documents(purls, repos, ids, records, next)
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// canonical is the rows' canonical purls, in order and once each, with
// the repositories that have each; a purl that does not parse is not
// asked about.
func canonical(rows []db.ComponentPURLsRow) (purls []string, repos map[string][]int64) {
	repos = map[string][]int64{}
	for _, r := range rows {
		c, err := purl.Canonical(r.Purl)
		if err != nil {
			continue
		}
		if _, seen := repos[c]; !seen {
			purls = append(purls, c)
		}
		repos[c] = append(repos[c], r.RepoIds...)
	}
	return purls, repos
}

// records fetches each record the queries named, once; a record OSV no
// longer serves is nil.
func (a *Adapter) records(ctx context.Context, purls []string, ids map[string][]string) (map[string]json.RawMessage, error) {
	records := map[string]json.RawMessage{}
	for _, p := range purls {
		for _, id := range ids[p] {
			if _, ok := records[id]; ok {
				continue
			}
			rec, err := a.vuln(ctx, id)
			if err != nil {
				return nil, err
			}
			records[id] = rec
		}
	}
	return records, nil
}

// documents is one osv-scanner-shaped document per repository with an
// affected package, in repository order.
func documents(
	purls []string, repos map[string][]int64, ids map[string][]string, records map[string]json.RawMessage, next string,
) ([]imports.Raw, error) {
	perRepo := map[int64][]result{}
	var order []int64
	for _, p := range purls {
		if len(ids[p]) == 0 {
			continue
		}
		res := result{Package: pkg{PURL: p}}
		_, res.Package.Version, _ = purl.Base(p)
		for _, id := range ids[p] {
			if records[id] != nil {
				res.Vulnerabilities = append(res.Vulnerabilities, records[id])
			}
		}
		if len(res.Vulnerabilities) == 0 {
			continue
		}
		for _, repo := range repos[p] {
			if _, ok := perRepo[repo]; !ok {
				order = append(order, repo)
			}
			perRepo[repo] = append(perRepo[repo], res)
		}
	}
	slices.Sort(order)
	order = slices.Compact(order)

	out := make([]imports.Raw, 0, len(order))
	for _, repo := range order {
		body, err := json.Marshal(document{Results: []results{{Packages: perRepo[repo]}}})
		if err != nil {
			return nil, fmt.Errorf("encode the osv document of repository %d: %w", repo, err)
		}
		out = append(out, imports.Raw{Body: body, RepoID: repo, Cursor: next})
	}
	return out, nil
}

func (a *Adapter) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// document is the osv-scanner results shape the osv decoder reads, with
// the purl boopd adds.
type document struct {
	Results []results `json:"results"`
}

type results struct {
	Packages []result `json:"packages"`
}

type result struct {
	Package         pkg               `json:"package"`
	Vulnerabilities []json.RawMessage `json:"vulnerabilities"`
}

type pkg struct {
	Version string `json:"version,omitempty"`
	PURL    string `json:"purl"`
}

// The /v1/querybatch request and answer: ids only, so each record is
// fetched once from /v1/vulns/{id}.
type batchQuery struct {
	Package   *batchPackage `json:"package"`
	PageToken string        `json:"page_token,omitempty"`
}

type batchPackage struct {
	PURL string `json:"purl"`
}

type batchAnswer struct {
	Results []struct {
		Vulns []struct {
			ID string `json:"id"`
		} `json:"vulns"`
		NextPageToken string `json:"next_page_token"`
	} `json:"results"`
}

// queryBatch asks which records affect each purl of one batch, following
// page tokens, and adds their ids to ids.
func (a *Adapter) queryBatch(ctx context.Context, purls []string, ids map[string][]string) error {
	pending := make([]batchQuery, len(purls))
	for i, p := range purls {
		pending[i] = batchQuery{Package: &batchPackage{PURL: p}}
	}
	asked := slices.Clone(purls)
	for page := 0; len(pending) > 0; page++ {
		if page == MaxPages {
			return fmt.Errorf("osv querybatch: more than %d pages", MaxPages)
		}
		var ans batchAnswer
		if err := a.do(ctx, http.MethodPost, "/v1/querybatch", map[string]any{"queries": pending}, &ans); err != nil {
			return err
		}
		if len(ans.Results) != len(pending) {
			return fmt.Errorf("osv querybatch: %d results for %d queries", len(ans.Results), len(pending))
		}
		var more []batchQuery
		var moreAsked []string
		for i, r := range ans.Results {
			p := asked[i]
			for _, v := range r.Vulns {
				if v.ID != "" && !slices.Contains(ids[p], v.ID) {
					ids[p] = append(ids[p], v.ID)
				}
			}
			if r.NextPageToken != "" {
				more = append(more, batchQuery{Package: pending[i].Package, PageToken: r.NextPageToken})
				moreAsked = append(moreAsked, p)
			}
		}
		pending, asked = more, moreAsked
	}
	return nil
}

// vuln is one record, as OSV serves it, or nil for one it answers 404
// for: a record withdrawn between the query and the fetch.
func (a *Adapter) vuln(ctx context.Context, id string) (json.RawMessage, error) {
	var rec json.RawMessage
	err := a.do(ctx, http.MethodGet, "/v1/vulns/"+url.PathEscape(id), nil, &rec)
	if se, ok := errors.AsType[*StatusError](err); ok && se.Code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rec, nil
}

// StatusError is an answer other than 200.
type StatusError struct {
	Method, Path string
	Code         int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("osv: %s %s: %d %s", e.Method, e.Path, e.Code, http.StatusText(e.Code))
}

func (a *Adapter) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("osv %s: %w", path, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.endpoint+path, body)
	if err != nil {
		return fmt.Errorf("osv %s: %w", path, err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("osv %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &StatusError{Method: method, Path: path, Code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("osv %s: %w", path, err)
	}
	if len(data) > maxResponse {
		return fmt.Errorf("osv %s: the answer is over %d bytes", path, maxResponse)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("osv %s: %w", path, err)
	}
	return nil
}
