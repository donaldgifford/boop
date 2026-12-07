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
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Kind is an event kind: a dotted open enum (DESIGN-0004 § Event
// catalogue). Readers must tolerate kinds they do not know.
type Kind string

// The v1 catalogue.
const (
	KindDeliveryReceived    Kind = "delivery.received"
	KindDeliveryFailed      Kind = "delivery.failed"
	KindDeliveryMissed      Kind = "delivery.missed"
	KindDeliveryRedelivered Kind = "delivery.redelivered"

	KindPROpened       Kind = "pr.opened"
	KindPREdited       Kind = "pr.edited"
	KindPRClosed       Kind = "pr.closed"
	KindPRMerged       Kind = "pr.merged"
	KindPRReopened     Kind = "pr.reopened"
	KindPRSynchronized Kind = "pr.synchronized"
	KindPRSynced       Kind = "pr.synced"
	KindPRCheckbox     Kind = "pr.checkbox"

	KindDashboardUpdated Kind = "dashboard.updated"
	KindDashboardTicked  Kind = "dashboard.ticked"

	KindRepoOnboarded    Kind = "repo.onboarded"
	KindRepoOffboarded   Kind = "repo.offboarded"
	KindRepoRefreshed    Kind = "repo.refreshed"
	KindRepoRunScheduled Kind = "repo.run-scheduled"

	KindRunStarted         Kind = "run.started"
	KindRunFinished        Kind = "run.finished"
	KindRunStalled         Kind = "run.stalled"
	KindRunCapacityDenied  Kind = "run.capacity-denied"
	KindRunBudgetWait      Kind = "run.budget-wait"
	KindInstallationAdded  Kind = "installation.added"
	KindInstallationSusp   Kind = "installation.suspended"
	KindInstallationUnsusp Kind = "installation.unsuspended"
	KindInstallationRemove Kind = "installation.removed"

	KindDiscoveryFinished Kind = "discovery.finished"
	KindActionRecheck     Kind = "action.recheck"

	// The findings kinds (DESIGN-0006 § Events).
	KindScanStarted     Kind = "scan.started"
	KindScanFinished    Kind = "scan.finished"
	KindSBOMStored      Kind = "sbom.stored"
	KindFindingsSynced  Kind = "findings.synced"
	KindAdvisoryUpdated Kind = "advisory.updated"

	// The imports kinds (DESIGN-0008 § Data Model).
	KindImportReceived Kind = "import.received"
	KindImportApplied  Kind = "import.applied"
	KindImportRejected Kind = "import.rejected"
	KindSourceStale    Kind = "source.stale"

	// KindEffectsComputed is DESIGN-0009's: a repository's update
	// effects and finding buckets.
	KindEffectsComputed Kind = "effects.computed"
	// KindEffectsCapped is a run plan whose generated package rules hit
	// security.effects.max_rules (DESIGN-0009 § Surfaces on GitHub). It is
	// timeline-only.
	KindEffectsCapped Kind = "effects.capped"

	// The image kinds (DESIGN-0012 § Data Model): references resolved
	// to platform digests, an image's SBOM, and its match at one
	// database build. Fleet-wide, with no repository.
	KindImageResolved Kind = "image.resolved"
	KindImageScanned  Kind = "image.scanned"
	KindImageMatched  Kind = "image.matched"

	// KindPolicyPlanned is DESIGN-0010's: what a run's plan released
	// and held under the repository's security policy.
	KindPolicyPlanned Kind = "policy.planned"

	// The assessment kinds (DESIGN-0011 § Data Model): a pull request's
	// signals, and what became of it.
	KindUpdateAssessed Kind = "update.assessed"
	KindUpdateOutcome  Kind = "update.outcome"
)

// Source is who wrote an event.
type Source string

// The event sources.
const (
	SourceWebhook Source = "webhook"
	SourceWorker  Source = "worker"
	SourceAudit   Source = "audit"
	SourceAPI     Source = "api"
	// SourceImport is the importer of DESIGN-0008.
	SourceImport Source = "import"
)

// Actor types.
const (
	ActorUser   = "user"
	ActorBot    = "bot"
	ActorBoopd  = "boopd"
	ActorOIDC   = "oidc"
	ActorGitHub = "github"
)

// Actor is who caused an event: a GitHub user or bot, a boopd role, or an
// OIDC subject for an API action. The zero Actor is none.
type Actor struct {
	Login string
	Type  string
}

// Event is one entry of the log. Subject IDs are zero when they do not
// apply; GitHub never uses zero for an installation or repository.
type Event struct {
	// Key is the idempotency key (OQ7): a second Append of the same key is
	// a no-op, apply included.
	Key string
	// OccurredAt is when it happened at the source.
	OccurredAt     time.Time
	Kind           Kind
	Source         Source
	InstallationID int64
	RepoID         int64
	PRNumber       int
	Actor          Actor
	// CauseKey is the Key of the event that caused this one, if any.
	CauseKey string
	// Summary is one human line, as shown in timelines.
	Summary string
	// Data is the kind's typed payload; its Kind must be the event's.
	Data Data
}

// Data is a kind's typed payload. Each carries V, its own version, so a
// payload can change shape without a new kind.
type Data interface {
	// Version is the payload's V.
	Version() int
}

// ErrUnknownKind is returned for a kind with no entry in the catalogue.
var ErrUnknownKind = errors.New("unknown event kind")

// kinds is the catalogue (OQ5): each kind's payload type. Applies are in
// applies, keyed the same way.
var kinds = map[Kind]func() Data{
	KindDeliveryReceived:    func() Data { return &DeliveryReceived{} },
	KindDeliveryFailed:      func() Data { return &DeliveryAudited{} },
	KindDeliveryMissed:      func() Data { return &DeliveryAudited{} },
	KindDeliveryRedelivered: func() Data { return &DeliveryAudited{} },

	KindPROpened:       func() Data { return &PullRequest{} },
	KindPREdited:       func() Data { return &PullRequest{} },
	KindPRClosed:       func() Data { return &PullRequest{} },
	KindPRMerged:       func() Data { return &PullRequest{} },
	KindPRReopened:     func() Data { return &PullRequest{} },
	KindPRSynchronized: func() Data { return &PullRequest{} },
	KindPRSynced:       func() Data { return &PullRequest{} },
	KindPRCheckbox:     func() Data { return &PRCheckbox{} },

	KindDashboardUpdated: func() Data { return &DashboardUpdated{} },
	KindDashboardTicked:  func() Data { return &DashboardTicked{} },

	KindRepoOnboarded:    func() Data { return &Repository{} },
	KindRepoOffboarded:   func() Data { return &Repository{} },
	KindRepoRefreshed:    func() Data { return &Repository{} },
	KindRepoRunScheduled: func() Data { return &RunScheduled{} },

	KindRunStarted:        func() Data { return &RunStarted{} },
	KindRunFinished:       func() Data { return &RunFinished{} },
	KindRunStalled:        func() Data { return &RepoState{} },
	KindRunCapacityDenied: func() Data { return &RepoState{} },
	KindRunBudgetWait:     func() Data { return &RepoState{} },

	KindInstallationAdded:  func() Data { return &Installation{} },
	KindInstallationSusp:   func() Data { return &Installation{} },
	KindInstallationUnsusp: func() Data { return &Installation{} },
	KindInstallationRemove: func() Data { return &Installation{} },

	KindDiscoveryFinished: func() Data { return &DiscoveryFinished{} },
	KindActionRecheck:     func() Data { return &Recheck{} },

	KindScanStarted:     func() Data { return &Scan{} },
	KindScanFinished:    func() Data { return &Scan{} },
	KindSBOMStored:      func() Data { return &SBOMStored{} },
	KindFindingsSynced:  func() Data { return &FindingsSynced{} },
	KindAdvisoryUpdated: func() Data { return &AdvisoryUpdated{} },

	KindImportReceived: func() Data { return &ImportReceived{} },
	KindImportApplied:  func() Data { return &ImportApplied{} },
	KindImportRejected: func() Data { return &ImportRejected{} },
	KindSourceStale:    func() Data { return &SourceStale{} },

	KindEffectsComputed: func() Data { return &EffectsComputed{} },
	KindEffectsCapped:   func() Data { return &EffectsCapped{} },

	KindImageResolved: func() Data { return &ImageResolved{} },
	KindImageScanned:  func() Data { return &ImageScanned{} },
	KindImageMatched:  func() Data { return &ImageMatched{} },

	KindPolicyPlanned: func() Data { return &PolicyPlanned{} },

	KindUpdateAssessed: func() Data { return &UpdateAssessed{} },
	KindUpdateOutcome:  func() Data { return &UpdateOutcome{} },
}

// Kinds returns every catalogue kind, for tests and documentation.
func Kinds() []Kind {
	out := make([]Kind, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	return out
}

// DecodeData decodes a stored payload into the kind's type.
func DecodeData(kind Kind, raw []byte) (Data, error) {
	newData, ok := kinds[kind]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	d := newData()
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, fmt.Errorf("decode %s payload: %w", kind, err)
	}
	return d, nil
}
