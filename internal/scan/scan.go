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

// Package scan is boopd-scan's runner layer (DESIGN-0007 § Runner
// interface): a Runner turns one scanner's output into the records of
// DESIGN-0006, and the registry finds a runner by the name a runner
// block in boopd.hcl gives. Each scanner is a subpackage that registers
// itself (internal/scan/syft, grype and trivy). A Sanitizer runner
// (trivy) has its output stripped by the upload step before storage.
// A PurlMatcher (grype) also matches a file of purls, one per line: the
// effect pass's match Job (DESIGN-0009 § Computing V) fetches such files
// from scan/purls/ and runs the wrapper with --ext .purls. The image
// Job's upload (--image) stores syft's SBOM of one image under
// sbom/image/<digest>/.
// boopd never imports this package (cmd/boopd's imports test).
package scan

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
)

// Phase is where a runner runs.
type Phase string

const (
	// PhaseTree runs in the scan Job over the repository's source tree.
	PhaseTree Phase = "tree"
	// PhaseMatch runs in the match Job over stored SBOMs.
	PhaseMatch Phase = "match"
)

// Target is what one runner invocation reads and writes. The paths are
// inside the runner's container.
type Target struct {
	// RepoID, Slug and CommitSHA name the scanned commit.
	RepoID    int64
	Slug      string
	CommitSHA string
	// SourceDir is the unpacked tree, mounted read-only (PhaseTree).
	SourceDir string
	// SBOMPath is the SBOM a match runner reads (PhaseMatch).
	SBOMPath string
	// OutputPath is the file the runner writes its output to.
	OutputPath string
	// Scanners are the runner block's scanners, for a runner that has
	// several; empty for its default set.
	Scanners []string
}

// Runner turns a scanner's output into the records of DESIGN-0006.
type Runner interface {
	Name() string
	// Phase is PhaseTree (runs in the scan Job) or PhaseMatch (runs over
	// SBOMs).
	Phase() Phase
	// Command is the runner image's entrypoint. The scan Job runs it
	// under boopd-scan's exec wrapper, which replaces the image's own.
	Command() []string
	// Args returns the container arguments for one target.
	Args(t *Target) []string
	// Parse reads one output object. It must tolerate fields it does not
	// know and must fail on a document it cannot identify.
	Parse(r io.Reader, t *Target) (*findings.Result, error)
}

// Sanitizer is a runner whose output holds text that must never be
// stored (DESIGN-0006 § Secrets). The upload step runs Sanitize on the
// output before anything is written, and stores only what it returns.
type Sanitizer interface {
	Sanitize(data []byte) ([]byte, error)
}

// ErrUnknownRunner is Lookup's error for a name nothing registered.
var ErrUnknownRunner = errors.New("unknown runner")

var (
	mu       sync.RWMutex
	registry = map[string]Runner{}
)

// Register adds r under its name. A second runner of the same name
// panics: it is a programming error, caught at init.
func Register(r Runner) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[r.Name()]; dup {
		panic(fmt.Sprintf("scan: runner %q registered twice", r.Name()))
	}
	registry[r.Name()] = r
}

// Lookup is the runner registered under name.
func Lookup(name string) (Runner, error) {
	mu.RLock()
	defer mu.RUnlock()
	r, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownRunner, name)
	}
	return r, nil
}

// Names are the registered runners' names, sorted.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(registry))
	for name := range registry {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// DBRunner is a match runner with a vulnerability database of its own
// (DESIGN-0007 § Data the scanners need): CheckVulnDB updates it on its
// volume and reads its build time, which is each match's db_version.
type DBRunner interface {
	Runner
	// DBEnv is the runner's environment for a database under dir; update
	// is set for the update Job, unset for the match, which must not
	// update or refuse a database by its age (CheckVulnDB judges that).
	DBEnv(dir string, update bool) map[string]string
	// DBUpdate and DBStatus are the arguments that update the database
	// and print its status.
	DBUpdate() []string
	DBStatus() []string
	// ParseDBStatus reads DBStatus's output.
	ParseDBStatus(r io.Reader) (*DBStatus, error)
}

// DBStatus is a vulnerability database's state.
type DBStatus struct {
	// Built is when the database was built: its version.
	Built time.Time
	// Schema is its schema version.
	Schema string
	// Valid is the runner's own check of it.
	Valid bool
}
