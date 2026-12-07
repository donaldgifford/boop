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

package imports_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/store"
)

// fakeRepos knows acme/api (id 1), renamed from acme/old-api, and a
// repository known only by a scan (id 3).
type fakeRepos struct{}

func (fakeRepos) RepoByID(_ context.Context, id int64) (imports.Repo, bool, error) {
	switch id {
	case 1:
		return imports.Repo{ID: 1, Slug: "acme/api"}, true, nil
	case 3:
		return imports.Repo{ID: 3}, true, nil
	}
	return imports.Repo{}, false, nil
}

func (fakeRepos) RepoBySlug(_ context.Context, slug string) (imports.Repo, bool, error) {
	if slug == "acme/api" {
		return imports.Repo{ID: 1, Slug: slug}, true, nil
	}
	return imports.Repo{}, false, nil
}

// TestResolve covers each step of DESIGN-0008 § Resolving the subject,
// a renamed repository and an unknown one.
func TestResolve(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		raw       imports.Raw
		doc       imports.Document
		repo      int64
		step      int
		unmatched bool
	}{
		{name: "1: the caller's owner/name", raw: imports.Raw{Repo: "Acme/API"}, repo: 1, step: 1},
		{name: "1: the caller's id as text", raw: imports.Raw{Repo: "3"}, repo: 3, step: 1},
		{name: "1: the caller's id", raw: imports.Raw{RepoID: 1}, repo: 1, step: 1},
		{
			name: "1 wins over the document", raw: imports.Raw{Repo: "acme/api"},
			doc: imports.Document{SubjectURL: "https://github.com/other/repo"}, repo: 1, step: 1,
		},
		{name: "1: unknown, never created", raw: imports.Raw{Repo: "acme/nope"}, step: 1, unmatched: true},
		{name: "2: a vcs URL", doc: imports.Document{SubjectURL: "git+https://github.com/acme/api.git"}, repo: 1, step: 2},
		{name: "2: scp-like", doc: imports.Document{SubjectURL: "git@github.com:ACME/api.git"}, repo: 1, step: 2},
		{name: "2: owner/name", doc: imports.Document{SubjectRepo: "acme/api"}, repo: 1, step: 2},
		{
			name: "2: renamed, found by its numeric id",
			doc:  imports.Document{SubjectRepoID: 1, SubjectURL: "https://github.com/acme/old-api"}, repo: 1, step: 2,
		},
		{
			name: "2: renamed, named only by its old name",
			doc:  imports.Document{SubjectURL: "https://github.com/acme/old-api"}, step: 2, unmatched: true,
		},
		{name: "2: not GitHub", doc: imports.Document{SubjectURL: "https://gitlab.com/acme/api"}, step: 2, unmatched: true},
		{
			name: "3: an image's source label", raw: imports.Raw{Image: "ghcr.io/acme/api:1", ImageSource: "https://github.com/acme/api"},
			repo: 1, step: 3,
		},
		{name: "3: an image with no label", raw: imports.Raw{Image: "ghcr.io/acme/api:1"}, step: 3, unmatched: true},
		{name: "4: nothing", step: 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := imports.Resolve(t.Context(), fakeRepos{}, &c.raw, &c.doc)
			if err != nil {
				t.Fatal(err)
			}
			if got.RepoID != c.repo || got.Step != c.step || got.Unmatched() != c.unmatched {
				t.Errorf("Resolve = %+v (unmatched %v), want repo %d step %d unmatched %v", got, got.Unmatched(), c.repo, c.step, c.unmatched)
			}
		})
	}
}

// recorder is a store that keeps what was appended, or fails.
type recorder struct {
	events []store.Event
	fail   error
}

func (r *recorder) Append(_ context.Context, events ...store.Event) error {
	if r.fail != nil {
		return r.fail
	}
	r.events = append(r.events, events...)
	return nil
}

func (r *recorder) kinds() []store.Kind {
	out := make([]store.Kind, 0, len(r.events))
	for i := range r.events {
		out = append(out, r.events[i].Kind)
	}
	return out
}

type objects map[string][]byte

func (o objects) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	o[key] = data
	return artifacts.Object{Key: key, SHA256: "x", Size: int64(len(data))}, nil
}

// boopdAdapter decodes the native format as JSON, enough for the
// importer's tests; internal/imports/decode has the real one.
type boopdAdapter struct{}

func (boopdAdapter) Name() string { return imports.FormatBoopd }

func (boopdAdapter) Pull(context.Context, string) ([]imports.Raw, string, error) {
	return nil, "", imports.ErrNotSupported
}

func (boopdAdapter) Decode(body []byte) (*imports.Document, error) {
	var d struct {
		Repo       string               `json:"repo"`
		Full       bool                 `json:"full"`
		Components []findings.Component `json:"components"`
		Findings   []findings.Finding   `json:"findings"`
		Advisories []findings.Advisory  `json:"advisories"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	return &imports.Document{
		Format: imports.FormatBoopd, SubjectRepo: d.Repo, Full: d.Full,
		Components: d.Components, Findings: d.Findings, Advisories: d.Advisories,
	}, nil
}

var at = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

func importer(rec *recorder) (*imports.Importer, objects) {
	objs := objects{}
	return &imports.Importer{Store: rec, Repos: fakeRepos{}, Objects: objs}, objs
}

func source(lim imports.Limits) *imports.Source {
	return &imports.Source{Name: "ci", Adapter: imports.FormatBoopd, Mode: "push", Limits: lim}
}

func TestImport_Applied(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	im, objs := importer(rec)
	body := `{"repo":"acme/api","full":true,
	  "components":[{"purl":"pkg:npm/a@1"}],
	  "findings":[{"kind":"vulnerability","advisory_id":"CVE-2026-1","purl":"pkg:npm/a@1","severity":"high"}],
	  "advisories":[{"id":"CVE-2026-1","severity":"high","epss":0.9,"kev":true}]}`
	out, err := im.Import(t.Context(), source(imports.DefaultLimits()), boopdAdapter{}, &imports.Raw{Body: []byte(body), ReceivedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if out.Outcome != store.ImportAppliedOutcome || out.RepoID != 1 || !out.Full || out.Components != 1 || out.Findings != 1 {
		t.Fatalf("outcome %+v", out)
	}
	want := []store.Kind{store.KindImportReceived, store.KindSBOMStored, store.KindFindingsSynced, store.KindAdvisoryUpdated, store.KindImportApplied}
	if got := rec.kinds(); !equalKinds(got, want) {
		t.Fatalf("kinds %v, want %v", got, want)
	}
	if string(objs[out.ObjectKey]) != body {
		t.Errorf("the object is not the document as received")
	}
	for i := range rec.events[1:4] {
		if e := rec.events[1+i]; e.CauseKey != store.ImportAppliedKey(out.ID) || e.RepoID != 1 {
			t.Errorf("%s: cause %q repo %d", e.Kind, e.CauseKey, e.RepoID)
		}
	}
	adv := rec.events[3].Data.(*store.AdvisoryUpdated)
	if !adv.FillOnly || adv.Advisories[0].EPSS != nil || adv.Advisories[0].KEV {
		t.Errorf("an import sets EPSS or KEV: %+v", adv)
	}
	set := rec.events[2].Data.(*store.FindingsSynced)
	if set.Source != "ci" || !set.Full {
		t.Errorf("findings set %+v", set)
	}

	// The same delivery again is the same import.
	again, err := im.Import(t.Context(), source(imports.DefaultLimits()), boopdAdapter{}, &imports.Raw{Body: []byte(body), ReceivedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != out.ID || rec.events[5].Key != rec.events[0].Key {
		t.Errorf("a retried delivery is a new import: %s, %s", again.ID, out.ID)
	}
}

func TestImport_UnattachedIsPartialWithoutComponents(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	im, _ := importer(rec)
	body := `{"repo":"acme/unknown","full":true,"components":[{"purl":"pkg:npm/a@1"}],
	  "findings":[{"kind":"misconfig","rule_id":"r1","location":{"file":"x"}}]}`
	out, err := im.Import(t.Context(), source(imports.DefaultLimits()), boopdAdapter{}, &imports.Raw{Body: []byte(body), ReceivedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if out.RepoID != 0 || !out.Unmatched || out.Subject != "acme/unknown" || out.Full || out.Components != 0 {
		t.Fatalf("outcome %+v", out)
	}
	want := []store.Kind{store.KindImportReceived, store.KindFindingsSynced, store.KindImportApplied}
	if got := rec.kinds(); !equalKinds(got, want) {
		t.Errorf("kinds %v, want %v", got, want)
	}
}

// TestImport_Hostile: every hostile document is rejected whole, or
// stored inert; none is partly applied (IMPL-0007 10.3).
func TestImport_Hostile(t *testing.T) {
	t.Parallel()
	small := imports.Limits{MaxDocument: 4096, MaxComponents: 2, MaxFindings: 2, MaxAdvisories: 2}
	rejected := []struct {
		name, body string
		stored     bool
	}{
		{"oversized", `{"repo":"acme/api","findings":[]}` + strings.Repeat(" ", 5000), false},
		{"deeply nested", strings.Repeat("[", imports.MaxDepth+1) + strings.Repeat("]", imports.MaxDepth+1), true},
		{"not JSON", `{"repo":`, true},
		{"two values", `{} {}`, true},
		{"wrong type", `{"repo":"acme/api","findings":"many"}`, true},
		{"too many findings", `{"repo":"acme/api","findings":[
			{"kind":"misconfig","rule_id":"a"},{"kind":"misconfig","rule_id":"b"},{"kind":"misconfig","rule_id":"c"}]}`, true},
		{"too many components", `{"repo":"acme/api","components":[{"purl":"pkg:npm/a@1"},{"purl":"pkg:npm/b@1"},{"purl":"pkg:npm/c@1"}]}`, true},
		{"an unknown kind", `{"repo":"acme/api","findings":[{"kind":"<script>","rule_id":"a"}]}`, true},
		{"a vulnerability with no advisory", `{"repo":"acme/api","findings":[{"kind":"vulnerability","advisory_id":"<img src=x>"}]}`, true},
	}
	for _, c := range rejected {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rec := &recorder{}
			im, objs := importer(rec)
			out, err := im.Import(t.Context(), source(small), boopdAdapter{}, &imports.Raw{Body: []byte(c.body), ReceivedAt: at})
			if err != nil {
				t.Fatal(err)
			}
			want := []store.Kind{store.KindImportReceived, store.KindImportRejected}
			if out.Outcome != store.ImportRejectedOutcome || out.Reason == "" || !equalKinds(rec.kinds(), want) {
				t.Errorf("outcome %+v, kinds %v", out, rec.kinds())
			}
			if (len(objs) == 1) != c.stored {
				t.Errorf("stored %d objects, want stored %v", len(objs), c.stored)
			}
		})
	}

	t.Run("inert: script, javascript: URL, a non-purl", func(t *testing.T) {
		t.Parallel()
		rec := &recorder{}
		im, _ := importer(rec)
		body := `{"repo":"acme/api",
		  "components":[{"purl":"javascript:alert(1)"},{"purl":"pkg:npm/ok@1","locations":["a\u0000b"]}],
		  "findings":[{"kind":"vulnerability","advisory_id":"CVE-2026-2","purl":"not a purl","version":"1",
		    "title":"<script>alert(1)</script>\u0007` + strings.Repeat("x", 400) + `"}],
		  "advisories":[{"id":"CVE-2026-2","summary":"<b>hi</b>","urls":["javascript:alert(1)","http://x.example","https://ok.example/a","HTTPS://user:pw@x.example/"]}]}`
		out, err := im.Import(t.Context(), source(imports.DefaultLimits()), boopdAdapter{}, &imports.Raw{Body: []byte(body), ReceivedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if out.Outcome != store.ImportAppliedOutcome {
			t.Fatalf("outcome %+v", out)
		}
		sbom := rec.events[1].Data.(*store.SBOMStored)
		if len(sbom.Components) != 1 || sbom.Components[0].PURL != "pkg:npm/ok@1" || sbom.Components[0].Locations[0] != "ab" {
			t.Errorf("components %+v", sbom.Components)
		}
		f := rec.events[2].Data.(*store.FindingsSynced).Findings[0]
		if f.PURL != "" || f.PURLBase != "" || f.Version != "" {
			t.Errorf("a non-purl reached the package columns: %+v", f)
		}
		if !strings.HasPrefix(f.Title, "<script>alert(1)</script>") || len([]rune(f.Title)) > imports.MaxTitle || strings.ContainsRune(f.Title, 7) {
			t.Errorf("title %q is not plain, capped text", f.Title)
		}
		a := rec.events[3].Data.(*store.AdvisoryUpdated).Advisories[0]
		if len(a.URLs) != 1 || a.URLs[0] != "https://ok.example/a" {
			t.Errorf("urls %q, want the https one only", a.URLs)
		}
	})

	t.Run("a store failure records nothing", func(t *testing.T) {
		t.Parallel()
		rec := &recorder{fail: errors.New("down")}
		im, _ := importer(rec)
		if _, err := im.Import(t.Context(), source(imports.DefaultLimits()), boopdAdapter{},
			&imports.Raw{Body: []byte(`{"repo":"acme/api"}`), ReceivedAt: at}); err == nil {
			t.Error("Import succeeded with the store down")
		}
	})
}

func equalKinds(a, b []store.Kind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRepoSlugFromURL(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://github.com/Acme/API":            "acme/api",
		"https://github.com/acme/api.git":        "acme/api",
		"https://www.github.com/acme/api/tree/x": "acme/api",
		"git+ssh://git@github.com/acme/api.git":  "acme/api",
		"git@github.com:acme/api.git":            "acme/api",
		"github.com/acme/api":                    "acme/api",
		"https://github.com/acme":                "",
		"https://evil.com/github.com/acme/api":   "",
		"NOASSERTION":                            "",
	} {
		if got := imports.RepoSlugFromURL(in); got != want {
			t.Errorf("RepoSlugFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}
