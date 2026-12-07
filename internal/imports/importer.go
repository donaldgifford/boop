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

package imports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
)

// Source is a configured source as the importer applies it. Its name is
// the source on every record it writes: it comes from the configuration
// and the credential, never from the document (DESIGN-0008 § Trust).
type Source struct {
	Name    string
	Adapter string
	Mode    string
	Limits  Limits
}

// Appender appends events in one transaction; the boopd_scan store is
// one.
type Appender interface {
	Append(ctx context.Context, events ...store.Event) error
}

// Objects writes the object store; *artifacts.Client is one.
type Objects interface {
	Put(ctx context.Context, key string, data []byte) (artifacts.Object, error)
}

// Importer applies documents to the store (DESIGN-0008 § The three ways
// in): the CLI, the pull sources and, from Phase 11, the push API all
// end here.
type Importer struct {
	Store   Appender
	Repos   Repos
	Objects Objects
	// Now is the clock for a Raw with no ReceivedAt; time.Now when nil.
	Now func() time.Time
}

// Outcome is what one Import did.
type Outcome struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	// Outcome is applied or rejected; Reason says why a document was
	// rejected.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	// RepoID is the resolved subject, 0 for none; Subject is how the
	// document named it, Unmatched set when boopd does not know it.
	RepoID     int64  `json:"repo_id,omitempty"`
	Subject    string `json:"subject,omitempty"`
	Unmatched  bool   `json:"unmatched,omitempty"`
	Components int    `json:"components"`
	Findings   int    `json:"findings"`
	Advisories int    `json:"advisories"`
	Full       bool   `json:"full"`
	ObjectKey  string `json:"object_key,omitempty"`
	SHA256     string `json:"sha256"`
}

// MaxReason caps a rejection's recorded reason.
const MaxReason = 500

// ScanID is the scan_id an import's findings carry.
func ScanID(importID string) string { return "import-" + importID }

// NewID names an import: a hash of the source, the document and when it
// arrived, so the same delivery retried is the same import and its
// events are recorded once.
func NewID(source, sha string, at time.Time) string {
	h := sha256.New()
	h.Write([]byte(source))
	h.Write([]byte{0})
	h.Write([]byte(sha))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatInt(at.UTC().UnixNano(), 10)))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

// Import stores raw unmodified, then decodes it with a, checks and
// sanitizes it, resolves its subject and appends its events in one
// transaction. A document that fails any check is recorded as rejected
// and nothing of it is applied; the error is for the store, the object
// store or a lookup failing, after which nothing was recorded.
func (im *Importer) Import(ctx context.Context, src *Source, a Adapter, raw *Raw) (*Outcome, error) {
	at := raw.ReceivedAt.UTC()
	if raw.ReceivedAt.IsZero() {
		at = im.now().UTC()
	}
	sum := sha256.Sum256(raw.Body)
	sha := hex.EncodeToString(sum[:])
	id := NewID(src.Name, sha, at)
	out := &Outcome{ID: id, Source: src.Name, SHA256: sha}
	lim := src.Limits
	if lim == (Limits{}) {
		lim = DefaultLimits()
	}

	received := store.Event{
		Key: store.ImportReceivedKey(id), OccurredAt: at, Kind: store.KindImportReceived, Source: store.SourceImport,
		Summary: fmt.Sprintf("%s: %s document received", src.Name, a.Name()),
	}
	rd := &store.ImportReceived{
		V: 1, ID: id, Source: src.Name, Mode: src.Mode, Format: a.Name(), SHA256: sha,
		Size: int64(len(raw.Body)), ReceivedAt: at,
	}
	received.Data = rd

	// An oversized document is refused before it is stored.
	if lim.MaxDocument <= 0 || int64(len(raw.Body)) <= lim.MaxDocument {
		key := artifacts.ImportKey(src.Name, at, id)
		if _, err := im.Objects.Put(ctx, key, raw.Body); err != nil {
			return nil, fmt.Errorf("store import %s: %w", id, err)
		}
		rd.ObjectKey, out.ObjectKey = key, key
	}

	return im.finish(ctx, src, a, raw, out, &received, at, nil)
}

// ApplyReceived decodes and applies a document whose import.received is
// already recorded with its object: the push API's (IMPL-0007 11.1),
// which stores and records a document and parses nothing. It runs in the
// scan worker as boopd_scan. The subject must belong to one of the
// owners the pushing token may write for, rec.Owners; a document whose
// subject does not, or that names none, is rejected whole.
func (im *Importer) ApplyReceived(ctx context.Context, src *Source, a Adapter, rec *store.ImportReceived, body []byte) (*Outcome, error) {
	at := rec.ReceivedAt.UTC()
	out := &Outcome{ID: rec.ID, Source: src.Name, SHA256: rec.SHA256, ObjectKey: rec.ObjectKey}
	raw := &Raw{Body: body, Repo: rec.Repo, ReceivedAt: at}
	owners := rec.Owners
	if owners == nil {
		owners = []string{}
	}
	return im.finish(ctx, src, a, raw, out, nil, at, owners)
}

// finish decodes, checks and resolves the document, holds its subject to
// owners when they are not nil, and appends its outcome, after received
// when that is not yet recorded.
func (im *Importer) finish(ctx context.Context, src *Source, a Adapter, raw *Raw, out *Outcome, received *store.Event,
	at time.Time, owners []string,
) (*Outcome, error) {
	lim := src.Limits
	if lim == (Limits{}) {
		lim = DefaultLimits()
	}
	doc, err := decodeChecked(a, raw.Body, &lim)
	if err != nil {
		return im.reject(ctx, src, a, out, received, at, err)
	}

	sub, err := Resolve(ctx, im.Repos, raw, doc)
	if err != nil {
		return nil, fmt.Errorf("resolve the subject of import %s: %w", out.ID, err)
	}
	if owners != nil {
		if err := CheckOwner(sub, owners); err != nil {
			return im.reject(ctx, src, a, out, received, at, err)
		}
	}
	events, err := im.applied(ctx, src, a, raw, doc, sub, out, at)
	if err != nil {
		return nil, err
	}
	if received != nil {
		events = append([]store.Event{*received}, events...)
	}
	if err := im.Store.Append(ctx, events...); err != nil {
		return nil, fmt.Errorf("record import %s: %w", out.ID, err)
	}
	return out, nil
}

// CheckOwner holds a pushed document's subject to the owners its token
// may write for (DESIGN-0008 § Authentication for push): the subject
// must name a repository, known or not, of one of them.
func CheckOwner(sub Subject, owners []string) error {
	owner := sub.Owner()
	switch {
	case owner == "":
		return rejectf("the document names no repository; a pushed document must be about a repository of %s",
			strings.Join(owners, ", "))
	case !slices.Contains(owners, owner):
		return rejectf("%s is not a repository of the owners the token writes for (%s)", sub.Slug, strings.Join(owners, ", "))
	}
	return nil
}

// decodeChecked is the document decoded, checked and sanitized; every
// error is a reason to reject it.
func decodeChecked(a Adapter, body []byte, lim *Limits) (*Document, error) {
	if err := CheckShape(body, lim); err != nil {
		return nil, err
	}
	doc, err := a.Decode(body)
	if err != nil {
		return nil, err
	}
	if err := Sanitize(doc, lim); err != nil {
		return nil, err
	}
	return doc, nil
}

func (im *Importer) reject(ctx context.Context, src *Source, a Adapter, out *Outcome, received *store.Event, at time.Time,
	cause error,
) (*Outcome, error) {
	out.Outcome, out.Reason = store.ImportRejectedOutcome, Text(cause.Error(), MaxReason)
	rejected := store.Event{
		Key: store.ImportRejectedKey(out.ID), OccurredAt: at, Kind: store.KindImportRejected, Source: store.SourceImport,
		CauseKey: store.ImportReceivedKey(out.ID), Summary: fmt.Sprintf("%s: document rejected", src.Name),
		Data: &store.ImportRejected{
			V: 1, ID: out.ID, Source: src.Name, Adapter: a.Name(), Mode: src.Mode, Reason: out.Reason, RejectedAt: at,
		},
	}
	events := []store.Event{rejected}
	if received != nil {
		events = []store.Event{*received, rejected}
	}
	if err := im.Store.Append(ctx, events...); err != nil {
		return nil, fmt.Errorf("record import %s: %w", out.ID, err)
	}
	return out, nil
}

// applied builds the events of an applied document: the SBOM and its
// components, the findings set and the advisories, each caused by the
// import.applied that closes the list.
func (im *Importer) applied(ctx context.Context, src *Source, a Adapter, raw *Raw, doc *Document, sub Subject,
	out *Outcome, at time.Time,
) ([]store.Event, error) {
	repoID := sub.RepoID
	full := doc.Full && repoID != 0
	appliedKey := store.ImportAppliedKey(out.ID)
	scanID := ScanID(out.ID)
	observed := at
	if !doc.GeneratedAt.IsZero() && doc.GeneratedAt.Before(at) {
		observed = doc.GeneratedAt.UTC()
	}
	base := store.Event{OccurredAt: at, Source: store.SourceImport, RepoID: repoID, CauseKey: appliedKey}
	var events []store.Event

	// Components belong to a repository; an unattached document keeps
	// only its findings.
	if repoID != 0 && (doc.SBOMFormat != "" || len(doc.Components) > 0) {
		e := base
		e.Key, e.Kind = store.SBOMStoredKey(repoID, src.Name, out.SHA256), store.KindSBOMStored
		e.Summary = fmt.Sprintf("%s SBOM, %d components", src.Name, len(doc.Components))
		e.Data = &store.SBOMStored{V: 1, Components: doc.Components, SBOM: findings.SBOM{
			RepoID: repoID, Source: src.Name, Format: orString(doc.SBOMFormat, a.Name()), ObjectKey: out.ObjectKey,
			SHA256: out.SHA256, ComponentCount: len(doc.Components), GeneratedAt: observed,
		}}
		events = append(events, e)
		out.Components = len(doc.Components)
	}
	if len(doc.Findings) > 0 || full {
		e := base
		e.Key, e.Kind = store.FindingsSyncedKey(repoID, src.Name, scanID), store.KindFindingsSynced
		e.Summary = fmt.Sprintf("%s: %d findings", src.Name, len(doc.Findings))
		d := &store.FindingsSynced{V: 1, ScanID: scanID, Source: src.Name, ObservedAt: observed, Full: full, Count: len(doc.Findings)}
		if err := im.findingSet(ctx, d, doc.Findings, repoID); err != nil {
			return nil, err
		}
		e.Data = d
		events = append(events, e)
		out.Findings = len(doc.Findings)
	}
	if len(doc.Advisories) > 0 {
		e := base
		e.Key, e.Kind = store.AdvisoryUpdatedKey(src.Name, scanID), store.KindAdvisoryUpdated
		e.Summary = fmt.Sprintf("%s: %d advisories", src.Name, len(doc.Advisories))
		e.Data = &store.AdvisoryUpdated{V: 1, Source: src.Name, ObservedAt: observed, Advisories: doc.Advisories, FillOnly: true}
		events = append(events, e)
		out.Advisories = len(doc.Advisories)
	}

	out.Outcome, out.Full = store.ImportAppliedOutcome, full
	out.RepoID, out.Subject, out.Unmatched = repoID, Text(sub.Name, MaxPath), sub.Unmatched()
	applied := base
	applied.Key, applied.Kind, applied.CauseKey = appliedKey, store.KindImportApplied, store.ImportReceivedKey(out.ID)
	applied.Summary = fmt.Sprintf("%s: %d components, %d findings", src.Name, out.Components, out.Findings)
	applied.Data = &store.ImportApplied{
		V: 1, ID: out.ID, Source: src.Name, Adapter: a.Name(), Mode: src.Mode, RepoID: repoID,
		Subject: out.Subject, Unmatched: out.Unmatched, Components: out.Components, Findings: out.Findings,
		Advisories: out.Advisories, Full: full, Cursor: raw.Cursor, AppliedAt: at,
	}
	return append(events, applied), nil
}

// findingSet puts the set in the event, or in an object when it is over
// the inline cap (DESIGN-0006 OQ7).
func (im *Importer) findingSet(ctx context.Context, d *store.FindingsSynced, set []findings.Finding, repoID int64) error {
	if len(set) <= store.MaxInlineFindings {
		d.Findings = set
		return nil
	}
	data, err := json.Marshal(set)
	if err != nil {
		return fmt.Errorf("encode the findings of %s: %w", d.ScanID, err)
	}
	obj, err := im.Objects.Put(ctx, artifacts.FindingsKey(repoID, d.ScanID, d.Source), data)
	if err != nil {
		return fmt.Errorf("store the findings of %s: %w", d.ScanID, err)
	}
	d.ObjectKey, d.SHA256 = obj.Key, obj.SHA256
	return nil
}

func (im *Importer) now() time.Time {
	if im.Now != nil {
		return im.Now()
	}
	return time.Now()
}

func orString(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
