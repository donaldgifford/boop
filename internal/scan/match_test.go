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

package scan_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/scan"
)

type memGetter map[string][]byte

func (m memGetter) Get(_ context.Context, key, want string) ([]byte, error) {
	if want != "sum-"+key {
		return nil, artifacts.ErrChecksum
	}
	return m[key], nil
}

var matchItems = []scan.MatchItem{
	{RepoID: 7, CommitSHA: "aaa", Key: "sbom/7/aaa/syft.cyclonedx-json.json", SHA256: "sum-sbom/7/aaa/syft.cyclonedx-json.json"},
	{RepoID: 8, CommitSHA: "bbb", Key: "sbom/8/bbb/syft.cyclonedx-json.json", SHA256: "sum-sbom/8/bbb/syft.cyclonedx-json.json"},
	{RepoID: 9, CommitSHA: "ccc", Key: "sbom/9/ccc/syft.cyclonedx-json.json", SHA256: "sum-sbom/9/ccc/syft.cyclonedx-json.json"},
}

// FetchSBOMs writes each SBOM by index, checked; a key outside sbom/ or
// a checksum mismatch fails the batch.
func TestFetchSBOMs(t *testing.T) {
	t.Parallel()
	g := memGetter{}
	for _, it := range matchItems {
		g[it.Key] = []byte(`{"bom":"` + it.CommitSHA + `"}`)
	}
	dir := t.TempDir()
	if err := scan.FetchSBOMs(t.Context(), g, matchItems, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(scan.MatchInput(dir, 1)); err != nil || string(b) != `{"bom":"bbb"}` {
		t.Errorf("item 1 = %q, %v", b, err)
	}
	bad := slices.Clone(matchItems)
	bad[0].Key = "scan/7/aaa/grype.json"
	if err := scan.FetchSBOMs(t.Context(), g, bad, t.TempDir()); !errors.Is(err, scan.ErrNotSBOM) {
		t.Errorf("a scan/ key = %v, want ErrNotSBOM", err)
	}
	bad = slices.Clone(matchItems)
	bad[1].SHA256 = "wrong"
	if err := scan.FetchSBOMs(t.Context(), g, bad, t.TempDir()); !errors.Is(err, artifacts.ErrChecksum) {
		t.Errorf("a checksum mismatch = %v, want ErrChecksum", err)
	}
}

// An effect pass's purl file is fetched as <i>.purls; a .purls key
// outside scan/purls/ is refused.
func TestFetchSBOMs_Purls(t *testing.T) {
	t.Parallel()
	key := artifacts.PurlsKey("effects-p", 0)
	g := memGetter{key: []byte("pkg:golang/a@v1\n")}
	items := []scan.MatchItem{{Key: key, SHA256: "sum-" + key}}
	dir := t.TempDir()
	if err := scan.FetchSBOMs(t.Context(), g, items, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(scan.MatchInputExt(dir, 0, scan.PurlsExt)); err != nil || string(b) != "pkg:golang/a@v1\n" {
		t.Errorf("item 0 = %q, %v", b, err)
	}
	items[0].Key = "scan/7/aaa/x.purls"
	if err := scan.FetchSBOMs(t.Context(), g, items, t.TempDir()); !errors.Is(err, scan.ErrNotSBOM) {
		t.Errorf("a .purls key outside scan/purls/ = %v, want ErrNotSBOM", err)
	}
}

// UploadMatch stores each item that exited 0 under its scan/ key; a
// failed item, a missing one and an unparseable one lose only their own
// result.
func TestUploadMatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0.exit", "0\n")
	write("0.json", `{"matches":[]}`)
	write("1.exit", "1\n")
	write("2.exit", "0\n")
	write("2.json", "not json")
	p := memPutter{}
	rep, err := scan.UploadMatch(t.Context(), p, dir, "grype", matchItems, 0)
	if !errors.Is(err, scan.ErrInvalidOutput) {
		t.Errorf("err = %v, want the invalid output reported", err)
	}
	if want := []int{0, 1, scan.ExitMissing}; !slices.Equal(rep.Exits, want) {
		t.Errorf("exits = %v, want %v", rep.Exits, want)
	}
	if _, ok := p["scan/7/aaa/grype.json"]; !ok || len(p) != 1 {
		t.Errorf("stored %v, want only item 0", p)
	}
}

func TestExpandArgs(t *testing.T) {
	t.Parallel()
	got := scan.ExpandArgs([]string{"sbom:{in}", "--file", "{out}"}, "/in/3.cdx.json", "/out/3.json")
	if want := []string{"sbom:/in/3.cdx.json", "--file", "/out/3.json"}; !slices.Equal(got, want) {
		t.Errorf("ExpandArgs = %v", got)
	}
}
