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

package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/effects"
)

// The image kinds (DESIGN-0012 § Data Model), all from the scan worker.
// Images are fleet-wide: the events carry no repository.

// Image states, as images.state holds them.
const (
	ImageStateScanned     = "scanned"
	ImageStateEmpty       = "empty"
	ImageStateTooLarge    = "too-large"
	ImageStateFailed      = "failed"
	ImageStateRateLimited = "rate-limited"
)

// ImageRef is one reference resolved: (repository, reference, platform)
// to the platform manifest's digest, or the reason it could not be.
type ImageRef struct {
	Repository  string `json:"repository"`
	Reference   string `json:"reference"`
	Platform    string `json:"platform"`
	IndexDigest string `json:"index_digest,omitempty"`
	Digest      string `json:"digest,omitempty"`
	// SizeBytes is the platform image's compressed size, its layers'
	// sum.
	SizeBytes     int64      `json:"size_bytes,omitempty"`
	UnknownReason string     `json:"unknown_reason,omitempty"`
	RetryAt       *time.Time `json:"retry_at,omitempty"`
}

// ImageResolved is image.resolved: the references one resolution pass
// asked a registry about.
type ImageResolved struct {
	V          int        `json:"v"`
	ResolvedAt time.Time  `json:"resolved_at"`
	Refs       []ImageRef `json:"refs"`
}

// Version implements Data.
func (d *ImageResolved) Version() int { return d.V }

// ImageResolvedKey is image.resolved's key: one per pass and set of
// answers.
func ImageResolvedKey(refs []ImageRef, at time.Time) string {
	var b strings.Builder
	for i := range refs {
		r := &refs[i]
		fmt.Fprintf(&b, "%s\x00%s\x00%s\x00%s\x00%s\n", r.Repository, r.Reference, r.Platform, r.Digest, r.UnknownReason)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("image-resolved:%s:%d", hex.EncodeToString(sum[:])[:16], at.UnixNano())
}

// ImageScanned is image.scanned: one platform image's SBOM, or why it
// has none.
type ImageScanned struct {
	V          int    `json:"v"`
	Digest     string `json:"digest"`
	Repository string `json:"repository"`
	Platform   string `json:"platform"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	// State is scanned, empty, too-large, failed or rate-limited.
	State          string     `json:"state"`
	SBOMKey        string     `json:"sbom_key,omitempty"`
	SHA256         string     `json:"sha256,omitempty"`
	ComponentCount int        `json:"component_count,omitempty"`
	Distro         string     `json:"distro,omitempty"`
	Attempts       int        `json:"attempts,omitempty"`
	RetryAt        *time.Time `json:"retry_at,omitempty"`
	ScannedAt      time.Time  `json:"scanned_at"`
}

// Version implements Data.
func (d *ImageScanned) Version() int { return d.V }

// ImageScannedKey is image:<digest>:scanned, with the attempt so a scan
// retried after a failure records again.
func ImageScannedKey(digest string, attempt int) string {
	if attempt <= 1 {
		return "image:" + digest + ":scanned"
	}
	return fmt.Sprintf("image:%s:scanned:%d", digest, attempt)
}

// ImageMatchCounts is an image's matches by severity, and of those the
// ones in OS packages.
type ImageMatchCounts struct {
	Severity effects.SeverityCounts `json:"severity"`
	Base     effects.SeverityCounts `json:"base"`
}

// CountMatches counts ms.
func CountMatches(ms []effects.ImageMatch) ImageMatchCounts {
	var c ImageMatchCounts
	for i := range ms {
		c.Severity.Add(ms[i].Severity)
		if ms[i].Base() {
			c.Base.Add(ms[i].Severity)
		}
	}
	return c
}

// ImageMatched is image.matched: one image's matches at one database
// build.
type ImageMatched struct {
	V         int                  `json:"v"`
	Digest    string               `json:"digest"`
	DBVersion string               `json:"db_version"`
	MatchedAt time.Time            `json:"matched_at"`
	Matches   []effects.ImageMatch `json:"matches,omitempty"`
	Counts    ImageMatchCounts     `json:"counts"`
}

// Version implements Data.
func (d *ImageMatched) Version() int { return d.V }

// ImageMatchedKey is image:<digest>:<db_version>:matched.
func ImageMatchedKey(digest, dbVersion string) string {
	return "image:" + digest + ":" + dbVersion + ":matched"
}
