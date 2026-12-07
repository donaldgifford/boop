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

package artifacts

import (
	"fmt"
	"strings"
	"time"
)

// The key prefixes, one per kind of object; retention works by prefix.
const (
	PrefixSBOM   = "sbom/"
	PrefixScan   = "scan/"
	PrefixImport = "import/"
	// PrefixPurls is the effect pass's purl files, under scan/ so they
	// are kept as long as raw scanner output.
	PrefixPurls = PrefixScan + "purls/"
	// PrefixImageSBOM is the image SBOMs (DESIGN-0012), under sbom/ so
	// SBOM retention covers them.
	PrefixImageSBOM = PrefixSBOM + "image/"
)

// ImageSBOMKey is sbom/image/<digest>/<source>.<format>.json, the
// digest's colon written as an underscore.
func ImageSBOMKey(digest, source, format string) string {
	return fmt.Sprintf("%s%s/%s.%s.json", PrefixImageSBOM, ImageSegment(digest), seg(source), seg(format))
}

// ImageSegment is a digest as one key segment: sha256:ab is sha256_ab.
func ImageSegment(digest string) string { return seg(strings.ReplaceAll(digest, ":", "_")) }

// SBOMKey is sbom/<repo_id>/<commit_sha>/<source>.<format>.json.
func SBOMKey(repoID int64, commitSHA, source, format string) string {
	return fmt.Sprintf("%s%d/%s/%s.%s.json", PrefixSBOM, repoID, seg(commitSHA), seg(source), seg(format))
}

// ScanKey is scan/<repo_id>/<commit_sha>/<source>.json: raw scanner
// output, secrets stripped.
func ScanKey(repoID int64, commitSHA, source string) string {
	return fmt.Sprintf("%s%d/%s/%s.json", PrefixScan, repoID, seg(commitSHA), seg(source))
}

// FindingsKey is scan/<repo_id>/<scan_id>/<source>.findings.json: a
// findings set too large for its event (DESIGN-0006 OQ7). It sits under
// scan/, so it is kept as long as raw scanner output.
func FindingsKey(repoID int64, scanID, source string) string {
	return fmt.Sprintf("%s%d/%s/%s.findings.json", PrefixScan, repoID, seg(scanID), seg(source))
}

// PurlsKey is scan/purls/<pass>/<n>.purls: batch n of an effect pass's
// purls, one per line (DESIGN-0009 § Computing V).
func PurlsKey(pass string, n int) string {
	return fmt.Sprintf("%s%s/%d.purls", PrefixPurls, seg(pass), n)
}

// ImportKey is import/<source>/<yyyy>/<mm>/<dd>/<id>.json, dated in UTC.
func ImportKey(source string, at time.Time, id string) string {
	return fmt.Sprintf("%s%s/%s/%s.json", PrefixImport, seg(source), at.UTC().Format("2006/01/02"), seg(id))
}

// seg makes s one key segment: a slash would add a level, so it is
// replaced, and an empty, "." or ".." segment becomes "_".
func seg(s string) string {
	s = strings.ReplaceAll(s, "/", "_")
	switch s {
	case "", ".", "..":
		return "_"
	default:
		return s
	}
}
