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
	"fmt"
	"time"

	"github.com/donaldgifford/boop/internal/effects"
)

// EffectsComputed is effects.computed (DESIGN-0009 § Data Model): one
// repository's update effects and the buckets of its open findings,
// computed against one database build. It replaces the repository's
// update_effects, effect_updates and finding buckets; an older one than
// already applied is ignored. The event carries the whole answer, so a
// rebuild reproduces it without the purl cache.
type EffectsComputed struct {
	V int `json:"v"`
	// DBVersion is the match runner's database build the effects were
	// computed against.
	DBVersion  string    `json:"db_version"`
	ComputedAt time.Time `json:"computed_at"`
	// Digest is effects.Result.Digest: a pass that computes the same
	// appends nothing.
	Digest  string                `json:"digest"`
	Updates []effects.UpdateState `json:"updates,omitempty"`
	Effects []effects.Effect      `json:"effects,omitempty"`
	Buckets []effects.Bucket      `json:"buckets,omitempty"`
	// Counts is the open issues per bucket, for the estate's series.
	Counts map[effects.BucketName]int `json:"counts,omitempty"`
}

// EffectsComputedKey is the key of effects.computed: one per repository
// and pass.
func EffectsComputedKey(repoID int64, digest string, at time.Time) string {
	if len(digest) > 16 {
		digest = digest[:16]
	}
	return fmt.Sprintf("effects:%d:%s:%d", repoID, digest, at.UnixNano())
}

// Version implements Data.
func (d *EffectsComputed) Version() int { return d.V }
