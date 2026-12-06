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
	"strings"

	"github.com/donaldgifford/boop/internal/artifacts"
)

// DefaultMaxOutput caps one runner's output object.
const DefaultMaxOutput = 512 << 20

var (
	// ErrInvalidOutput is an output that is not one JSON document.
	ErrInvalidOutput = errors.New("runner output is not JSON")
	// ErrOutputTooLarge is an output over the size cap.
	ErrOutputTooLarge = errors.New("runner output over the size cap")
)

// SBOMWriter is a runner whose output is the SBOM, stored under the
// sbom/ prefix in its format; any other runner's output is raw scanner
// output under scan/.
type SBOMWriter interface {
	SBOMFormat() string
}

// OutputFile is where runner writes in the output directory dir.
func OutputFile(dir, runner string) string { return filepath.Join(dir, runner+".json") }

// ObjectKey is the key runner's output for one commit is stored at:
// artifacts.SBOMKey for an SBOMWriter, else artifacts.ScanKey.
func ObjectKey(runner string, repoID int64, sha string) string {
	if r, err := Lookup(runner); err == nil {
		if w, ok := r.(SBOMWriter); ok {
			return artifacts.SBOMKey(repoID, sha, runner, w.SBOMFormat())
		}
	}
	return artifacts.ScanKey(repoID, sha, runner)
}

// imageObjectKey is an image SBOM's key; a runner that writes no SBOM
// has none, and is refused by Upload's prefix check.
func imageObjectKey(runner, digest string) string {
	if r, err := Lookup(runner); err == nil {
		if w, ok := r.(SBOMWriter); ok {
			return artifacts.ImageSBOMKey(digest, runner, w.SBOMFormat())
		}
	}
	return ""
}

// Putter writes one object; *artifacts.Client is one.
type Putter interface {
	Put(ctx context.Context, key string, data []byte) (artifacts.Object, error)
}

// UploadOptions are one scan's upload.
type UploadOptions struct {
	// Dir holds each runner's output as <runner>.json.
	Dir string
	// RepoID and SHA name the scanned commit; every key is under its
	// sbom/<repo>/<sha>/ or scan/<repo>/<sha>/ prefix.
	RepoID int64
	SHA    string
	// Image is the platform digest of an image Job's upload, in place of
	// RepoID and SHA: every key is under sbom/image/<digest>/, and only
	// an SBOMWriter's output is stored.
	Image string
	// Runners are the tree runners that ran, in order.
	Runners []string
	// MaxBytes caps each output; DefaultMaxOutput when zero.
	MaxBytes int64
}

// ExitMissing is a runner's exit in a Report when it left no exit file:
// it never ran.
const ExitMissing = -1

// Report is what the upload container reports in its termination
// message: each runner's exit code and the objects written.
type Report struct {
	Exits   map[string]int `json:"exits"`
	Objects []ReportObject `json:"objects,omitempty"`
}

// ReportObject is one stored output.
type ReportObject struct {
	Runner string `json:"runner"`
	Key    string `json:"key"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ExitFile is where a runner's wrapper records its exit code in dir
// (jobspec.ExitFile in the pod).
func ExitFile(dir, runner string) string { return filepath.Join(dir, runner+".exit") }

// readExit is the runner's recorded exit code, or ExitMissing.
func readExit(dir, runner string) int { return readExitFile(ExitFile(dir, runner)) }

// sanitize runs runner's Sanitizer, if it has one, on its output; an
// error writes nothing.
func sanitize(runner string, data []byte) ([]byte, error) {
	r, err := Lookup(runner)
	if err != nil {
		return data, nil //nolint:nilerr // an unregistered runner has nothing to strip
	}
	s, ok := r.(Sanitizer)
	if !ok {
		return data, nil
	}
	out, err := s.Sanitize(data)
	if err != nil {
		return nil, fmt.Errorf("%s: sanitize: %w", runner, err)
	}
	return out, nil
}

// Upload validates each runner's output and writes it to its key. A
// Sanitizer's output is stripped first. A runner that exited non-zero, or left no output, is skipped: its result
// is missing and the others are kept (DESIGN-0007 § Failure handling).
// An output that is not one JSON document or is over the cap is an
// error, and nothing after it is written. The report holds every
// runner's exit and what was written, even on error.
func Upload(ctx context.Context, p Putter, o *UploadOptions) (*Report, error) {
	limit := o.MaxBytes
	if limit <= 0 {
		limit = DefaultMaxOutput
	}
	prefixes := []string{
		fmt.Sprintf("%s%d/%s/", artifacts.PrefixSBOM, o.RepoID, o.SHA),
		fmt.Sprintf("%s%d/%s/", artifacts.PrefixScan, o.RepoID, o.SHA),
	}
	keyOf := func(runner string) string { return ObjectKey(runner, o.RepoID, o.SHA) }
	if o.Image != "" {
		prefix := artifacts.PrefixImageSBOM + artifacts.ImageSegment(o.Image) + "/"
		prefixes = []string{prefix, prefix}
		keyOf = func(runner string) string { return imageObjectKey(runner, o.Image) }
	}
	rep := &Report{Exits: make(map[string]int, len(o.Runners))}
	for _, runner := range o.Runners {
		rep.Exits[runner] = readExit(o.Dir, runner)
	}
	for _, runner := range o.Runners {
		if rep.Exits[runner] != 0 {
			continue
		}
		file := OutputFile(o.Dir, runner)
		info, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return rep, err
		}
		if info.Size() > limit {
			return rep, fmt.Errorf("%s: %w: %d bytes", runner, ErrOutputTooLarge, info.Size())
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return rep, err
		}
		if !json.Valid(data) {
			return rep, fmt.Errorf("%s: %w", runner, ErrInvalidOutput)
		}
		if data, err = sanitize(runner, data); err != nil {
			return rep, err
		}
		key := keyOf(runner)
		if !strings.HasPrefix(key, prefixes[0]) && !strings.HasPrefix(key, prefixes[1]) {
			return rep, fmt.Errorf("%s: key %s is outside this scan's prefixes", runner, key)
		}
		obj, err := p.Put(ctx, key, data)
		if err != nil {
			return rep, fmt.Errorf("%s: %w", runner, err)
		}
		rep.Objects = append(rep.Objects, ReportObject{Runner: runner, Key: obj.Key, SHA256: obj.SHA256, Size: obj.Size})
	}
	return rep, nil
}
