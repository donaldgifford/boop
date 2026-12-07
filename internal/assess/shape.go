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

package assess

// The diff shapes (DESIGN-0011 § Signals: diff_shape).
const (
	// ShapeUnknown is a pull request whose file count or updates boopd
	// does not have.
	ShapeUnknown = "unknown"
	// ShapeLockfile touches lockfiles only: lock file maintenance, or
	// updates whose manifest value does not change.
	ShapeLockfile = "lockfile-only"
	// ShapeManifest touches the manifests and nothing else.
	ShapeManifest = "manifest-only"
	// ShapeManifestLockfile touches each manifest and its lockfile.
	ShapeManifestLockfile = "manifest-and-lockfile"
	// ShapeOther touches more files than the updates account for:
	// vendored code, generated files, post-upgrade tasks.
	ShapeOther = "other"
)

// lockManagers are the Renovate managers whose updates usually rewrite a
// lockfile beside the manifest.
var lockManagers = map[string]bool{
	"bundler": true, "cargo": true, "cocoapods": true, "composer": true, "gomod": true, "gradle": true,
	"helmv3": true, "mix": true, "npm": true, "nuget": true, "pep621": true, "pip-compile": true,
	"pipenv": true, "poetry": true, "pub": true, "swift": true, "terraform": true,
}

// ShapeUpdate is what DiffShape reads of one update on the branch.
type ShapeUpdate struct {
	Manager      string
	PackageFile  string
	UpdateType   string
	CurrentValue string
	NewValue     string
}

// lockfileMaintenance is Renovate's update type for a lockfile refresh.
const lockfileMaintenance = "lockFileMaintenance"

// DiffShape says which files a pull request touches, from the count
// GitHub gives (changed) and the updates on its branch. GitHub's
// webhook names no files, so it is a count against what the updates
// explain: one file per manifest, one more per manifest whose manager
// keeps a lockfile. Unknown without a count or without updates.
func DiffShape(updates []ShapeUpdate, changed *int) string {
	if changed == nil || *changed <= 0 || len(updates) == 0 {
		return ShapeUnknown
	}
	n := *changed
	k := kindOf(updates)
	m := k.manifests
	switch {
	case (k.maintenance || (k.locks && k.valuesKept)) && n <= m:
		return ShapeLockfile
	case k.maintenance:
		return ShapeOther
	case n <= m:
		return ShapeManifest
	case k.locks && n <= 2*m:
		return ShapeManifestLockfile
	}
	return ShapeOther
}

// updatesKind is what DiffShape reads of a branch's updates.
type updatesKind struct {
	// manifests is how many package files they change.
	manifests int
	// locks: a manager keeps a lockfile; valuesKept: every update keeps
	// its manifest value (a range the new version satisfies);
	// maintenance: every one is lockfile maintenance.
	locks, valuesKept, maintenance bool
}

func kindOf(updates []ShapeUpdate) updatesKind {
	files := map[string]bool{}
	k := updatesKind{valuesKept: true, maintenance: true}
	for _, u := range updates {
		files[u.PackageFile] = true
		k.locks = k.locks || lockManagers[u.Manager]
		k.valuesKept = k.valuesKept && u.CurrentValue != "" && u.CurrentValue == u.NewValue
		k.maintenance = k.maintenance && u.UpdateType == lockfileMaintenance
	}
	k.manifests = len(files)
	return k
}
