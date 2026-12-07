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

package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/donaldgifford/boop/internal/artifacts"
)

// MatchItem is one SBOM in a match batch (DESIGN-0007 § Matching): the
// object the match Job reads and the commit its result is keyed by.
type MatchItem struct {
	RepoID    int64  `json:"repo_id"`
	CommitSHA string `json:"commit_sha"`
	// Key and SHA256 are the SBOM object and its checksum.
	Key    string `json:"key"`
	SHA256 string `json:"sha256"`
}

// MaxMatchBatch caps the SBOMs one match Job reads.
const MaxMatchBatch = 200

// The placeholders a match runner's arguments carry, which the match
// wrapper replaces for each item: its SBOM and its output file.
const (
	InPlaceholder  = "{in}"
	OutPlaceholder = "{out}"
)

// The match inputs' file extensions: an SBOM, or a file of purls, one
// per line (an effect pass, DESIGN-0009 § Computing V).
const (
	SBOMExt  = ".cdx.json"
	PurlsExt = ".purls"
)

// MatchInput is item i's SBOM in the match Job's input directory.
func MatchInput(dir string, i int) string { return MatchInputExt(dir, i, SBOMExt) }

// MatchInputExt is item i's input with extension ext.
func MatchInputExt(dir string, i int, ext string) string {
	return filepath.Join(dir, strconv.Itoa(i)+ext)
}

// PurlMatcher is a match runner that also matches a file of purls; the
// effect pass needs one.
type PurlMatcher interface {
	DBRunner
	// PurlArgs matches the purl file at t.SBOMPath and writes JSON to
	// t.OutputPath.
	PurlArgs(t *Target) []string
}

// MatchOutput is item i's runner output in the output directory.
func MatchOutput(dir string, i int) string { return filepath.Join(dir, strconv.Itoa(i)+".json") }

// MatchExit is item i's recorded exit code in the output directory.
func MatchExit(dir string, i int) string { return filepath.Join(dir, strconv.Itoa(i)+".exit") }

// ExpandArgs replaces the placeholders in a match runner's arguments.
func ExpandArgs(args []string, in, out string) []string {
	r := strings.NewReplacer(InPlaceholder, in, OutPlaceholder, out)
	expanded := make([]string, len(args))
	for i, a := range args {
		expanded[i] = r.Replace(a)
	}
	return expanded
}

// Getter reads one object, checked against its SHA-256; *artifacts.Client
// is one.
type Getter interface {
	Get(ctx context.Context, key, want string) ([]byte, error)
}

// ErrNotSBOM is a match item whose key is neither under sbom/ nor a
// purl file under scan/purls/.
var ErrNotSBOM = errors.New("match item is not an SBOM or purl object")

// FetchSBOMs writes each item's SBOM to MatchInput(dest, i), or its purl
// file to MatchInputExt(dest, i, PurlsExt). A key outside those
// prefixes or a checksum mismatch fails the batch.
func FetchSBOMs(ctx context.Context, g Getter, items []MatchItem, dest string) error {
	for i, it := range items {
		ext := SBOMExt
		switch {
		case strings.HasPrefix(it.Key, artifacts.PrefixSBOM):
		case strings.HasPrefix(it.Key, artifacts.PrefixPurls) && strings.HasSuffix(it.Key, PurlsExt):
			ext = PurlsExt
		default:
			return fmt.Errorf("%w: %s", ErrNotSBOM, it.Key)
		}
		data, err := g.Get(ctx, it.Key, it.SHA256)
		if err != nil {
			return fmt.Errorf("read %s: %w", it.Key, err)
		}
		if err := os.WriteFile(MatchInputExt(dest, i, ext), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// MatchReport is the match upload's termination message: each item's
// exit code, in order. Each item's object key follows from it
// (artifacts.ScanKey of its repository, commit and the runner), so the
// report stays small for a large batch.
type MatchReport struct {
	Exits []int `json:"exits"`
}

// UploadMatch stores each item's output under artifacts.ScanKey for its
// commit and runner, skipping items whose runner exited non-zero or left
// nothing (recorded as ExitMissing). An output that is not JSON or over
// maxBytes fails that item only: its exit becomes ExitMissing.
func UploadMatch(ctx context.Context, p Putter, dir, runner string, items []MatchItem, maxBytes int64) (*MatchReport, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutput
	}
	rep := &MatchReport{Exits: make([]int, len(items))}
	var errs []error
	for i, it := range items {
		code := readExitFile(MatchExit(dir, i))
		rep.Exits[i] = code
		if code != 0 {
			continue
		}
		data, err := readOutput(MatchOutput(dir, i), maxBytes)
		if err != nil {
			rep.Exits[i] = ExitMissing
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("item %d: %w", i, err))
			}
			continue
		}
		if _, err := p.Put(ctx, artifacts.ScanKey(it.RepoID, it.CommitSHA, runner), data); err != nil {
			return rep, fmt.Errorf("item %d: %w", i, err)
		}
	}
	return rep, errors.Join(errs...)
}

// readExitFile is a recorded exit code, or ExitMissing.
func readExitFile(path string) int {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return ExitMissing
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return ExitMissing
	}
	return code
}

// readOutput reads one JSON output under the cap.
func readOutput(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrOutputTooLarge, info.Size())
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, ErrInvalidOutput
	}
	return data, nil
}
