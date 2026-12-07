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

// Package api is the push API (DESIGN-0008 § The three ways in,
// IMPL-0007 Phase 11): POST /api/v1/imports on boopd-scan import-api, a
// role of its own with its own Service and route, separate from the read
// API. A pipeline pushes one document with an OIDC token; the handler
// maps the token to the source and the owners it may write for through
// the source's writer blocks, holds the push to the source's limits,
// stores the document unmodified, appends import.received as
// boopd_import and signals the source's ImportPushWorkflow. It parses
// nothing: the scan worker decodes and applies the document
// (importrun.ApplyImport), so this role can never write a finding.
//
// Tokens are verified as boopd api verifies them (internal/api's
// Authenticator), one per writer issuer and audience.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/client"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Path is the push endpoint.
const Path = "/api/v1/imports"

// DefaultDeadline bounds a push's store, object and Temporal calls.
const DefaultDeadline = 30 * time.Second

// Store is what the push API writes and reads as boopd_import;
// *store.Store is one.
type Store interface {
	imports.Appender
	RecentImports(ctx context.Context, source string, since time.Time) (int, error)
}

// Temporal is the part of client.Client the push API uses.
type Temporal interface {
	SignalWithStartWorkflow(ctx context.Context, workflowID, signalName string, signalArg any,
		options client.StartWorkflowOptions, workflow any, workflowArgs ...any) (client.WorkflowRun, error)
}

// Authenticator verifies a bearer token for one issuer and audience;
// *boopapi.Authenticator is one.
type Authenticator interface {
	Authenticate(r *http.Request) (*boopapi.Claims, error)
	Ready() bool
}

// Options configure the handler.
type Options struct {
	Config   *config.Config
	Store    Store
	Objects  imports.Objects
	Temporal Temporal
	// Authn returns the Authenticator of an issuer and audience, one per
	// pair the writer blocks name.
	Authn  func(issuer, audience string) Authenticator
	Logger *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Deadline bounds a push's calls; DefaultDeadline when zero.
	Deadline time.Duration
}

// Handler serves POST /api/v1/imports.
type Handler struct {
	o   Options
	log *slog.Logger
}

// NewHandler returns the push handler.
func NewHandler(o *Options) *Handler {
	h := &Handler{o: *o, log: o.Logger}
	if h.log == nil {
		h.log = slog.Default()
	}
	if h.o.Now == nil {
		h.o.Now = time.Now
	}
	if h.o.Deadline <= 0 {
		h.o.Deadline = DefaultDeadline
	}
	return h
}

// Accepted is the 202 answer: the import, recorded as received, which
// GET /api/v1/imports/{id} on the read API follows.
type Accepted struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Format  string `json:"format"`
	Outcome string `json:"outcome"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

// grant is what a token may do on a source: the owners it writes for
// and, per owner, the formats.
type grant struct {
	owners  []string
	formats map[string][]string
	writer  string
}

// ServeHTTP takes one document: ?source= names the push source,
// ?format= its format (the source's adapter by default) and ?repo= its
// repository (owner/name or the GitHub ID), which wins over anything the
// document says.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src := h.o.Config.Source(q.Get("source"))
	if q.Get("source") == "" {
		boopapi.WriteProblem(w, r, http.StatusBadRequest, "source is required")
		return
	}
	if src == nil || src.Mode != config.SourcePush || len(src.Writers) == 0 {
		boopapi.WriteProblem(w, r, http.StatusNotFound, fmt.Sprintf("no push source %q takes pushes", q.Get("source")))
		return
	}
	g, err := h.authorize(r, src)
	if err != nil {
		h.refuse(w, r, src, err)
		return
	}
	format := q.Get("format")
	if format == "" {
		format = src.Adapter
	}
	repo := strings.TrimSpace(q.Get("repo"))
	// What the log records carry; the client chose each of them.
	logged := []any{"source", observability.LogSafe(src.Name), "writer", observability.LogSafe(g.writer)}
	if status, msg := g.check(format, repo); status != 0 {
		h.log.Info("push refused", append(logged, "format", observability.LogSafe(format), "repo", observability.LogSafe(repo),
			"reason", observability.LogSafe(msg))...)
		boopapi.WriteProblem(w, r, status, msg)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.o.Deadline)
	defer cancel()
	at := h.o.Now().UTC().Truncate(time.Microsecond)
	if status, msg := h.limit(ctx, src, at); status != 0 {
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", strconv.Itoa(int(time.Hour.Seconds())))
		}
		h.log.Info("push refused", append(logged, "reason", observability.LogSafe(msg))...)
		boopapi.WriteProblem(w, r, status, msg)
		return
	}
	body, status, msg := readBody(w, r, src.MaxDocument)
	if status != 0 {
		h.log.Info("push refused", append(logged, "reason", observability.LogSafe(msg))...)
		boopapi.WriteProblem(w, r, status, msg)
		return
	}

	acc, err := h.receive(ctx, src, format, repo, g, body, at)
	if err != nil {
		h.log.Error("push not recorded", append(logged, "error", observability.LogSafe(err.Error()))...)
		boopapi.WriteProblem(w, r, http.StatusServiceUnavailable, "the document could not be recorded; retry")
		return
	}
	h.signal(ctx, src.Name, acc.ID)
	h.log.Info("push received", append(logged, "import", acc.ID, "format", observability.LogSafe(format),
		"repo", observability.LogSafe(repo), "size", acc.Size)...)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", boopapi.BaseURL+"/imports/"+acc.ID)
	w.WriteHeader(http.StatusAccepted)
	if err := json.NewEncoder(w).Encode(acc); err != nil {
		h.log.Warn("write the answer", "error", err)
	}
}

// errNoWriter is a verified token no writer of the source maps.
var errNoWriter = errors.New("no writer of the source takes the token")

// authorize verifies the token with the Authenticator of each writer of
// src whose issuer is the token's, and collects the owners the verified
// token may write for: the value of each matching writer's claim, when
// it is one of that writer's owners (DESIGN-0008 § Authentication for
// push). A token no writer maps is errNoWriter.
func (h *Handler) authorize(r *http.Request, src *config.Source) (*grant, error) {
	iss := boopapi.TokenIssuer(r)
	var claims *boopapi.Claims
	var authErr error
	g := &grant{formats: map[string][]string{}}
	for _, wr := range src.Writers {
		if wr.Issuer != iss {
			continue
		}
		c, err := h.o.Authn(wr.Issuer, wr.Audience).Authenticate(r)
		if err != nil {
			authErr = err
			continue
		}
		claims = c
		owner, ok := c.All[wr.Claim].(string)
		owner = strings.ToLower(strings.TrimSpace(owner))
		if !ok || owner == "" || !slices.Contains(wr.Owners, owner) {
			continue
		}
		if !slices.Contains(g.owners, owner) {
			g.owners = append(g.owners, owner)
		}
		g.formats[owner] = append(g.formats[owner], wr.Formats...)
	}
	switch {
	case claims == nil && authErr != nil:
		return nil, authErr
	case claims == nil:
		return nil, boopapi.Refuse(boopapi.ReasonIssuer)
	case len(g.owners) == 0:
		return nil, fmt.Errorf("%w: %s %s", errNoWriter, claims.Issuer, claims.Subject)
	}
	slices.Sort(g.owners)
	g.writer = claims.Issuer + " " + claims.Subject
	return g, nil
}

func (h *Handler) refuse(w http.ResponseWriter, r *http.Request, src *config.Source, err error) {
	if errors.Is(err, errNoWriter) {
		h.log.Info("push refused", "source", observability.LogSafe(src.Name), "reason", observability.LogSafe(err.Error()))
		boopapi.WriteProblem(w, r, http.StatusForbidden, fmt.Sprintf("the token may not write to source %q", src.Name))
		return
	}
	h.log.Info("push refused", "source", observability.LogSafe(src.Name), "reason", observability.LogSafe(boopapi.RefusalReason(err)))
	boopapi.WriteAuthError(w, r, err)
}

// check holds the push's format and repository to the grant: a format a
// writer of the owner allows, and a repository named owner/name of one
// of the owners. A repository named by ID is held to the owners when the
// scan worker resolves it.
func (g *grant) check(format, repo string) (int, string) {
	allowed := false
	for _, o := range g.owners {
		if slices.Contains(g.formats[o], format) {
			allowed = true
		}
	}
	if !allowed {
		return http.StatusForbidden, fmt.Sprintf("format %q is not one the token may push", format)
	}
	if repo == "" {
		return 0, ""
	}
	if id, err := strconv.ParseInt(repo, 10, 64); err == nil {
		if id <= 0 {
			return http.StatusBadRequest, "repo must be owner/name or a repository ID"
		}
		return 0, ""
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(name, "/ ") {
		return http.StatusBadRequest, "repo must be owner/name or a repository ID"
	}
	if f := g.formats[strings.ToLower(owner)]; !slices.Contains(f, format) {
		return http.StatusForbidden, fmt.Sprintf("the token may not write for %s", owner)
	}
	return 0, ""
}

// limit holds the push to the source's per_hour cap: the documents it
// received in the hour before at.
func (h *Handler) limit(ctx context.Context, src *config.Source, at time.Time) (int, string) {
	if src.PerHour <= 0 {
		return 0, ""
	}
	n, err := h.o.Store.RecentImports(ctx, src.Name, at.Add(-time.Hour))
	if err != nil {
		h.log.Error("count recent imports", "source", src.Name, "error", err)
		return http.StatusServiceUnavailable, "the source's rate could not be read; retry"
	}
	if n >= src.PerHour {
		return http.StatusTooManyRequests, fmt.Sprintf("source %q took %d documents in the last hour, its cap", src.Name, n)
	}
	return 0, ""
}

// readBody reads the document, refusing one over maxBytes before it is
// stored (DESIGN-0008 § Trust) and an empty one.
func readBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, int, string) {
	if maxBytes > 0 && r.ContentLength > maxBytes {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("the document is %d bytes, over the source's cap of %d",
			r.ContentLength, maxBytes)
	}
	rd := io.Reader(r.Body)
	if maxBytes > 0 {
		rd = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	body, err := io.ReadAll(rd)
	if mb := new(http.MaxBytesError); errors.As(err, &mb) {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("the document is over the source's cap of %d bytes", maxBytes)
	}
	if err != nil {
		return nil, http.StatusBadRequest, "the document could not be read"
	}
	if len(body) == 0 {
		return nil, http.StatusBadRequest, "the document is empty"
	}
	return body, 0, ""
}

// receive stores the document unmodified and appends its
// import.received, with the repository the caller named and the owners
// its token writes for, which the apply holds the subject to.
func (h *Handler) receive(ctx context.Context, src *config.Source, format, repo string, g *grant, body []byte,
	at time.Time,
) (*Accepted, error) {
	sum := sha256.Sum256(body)
	sha := hex.EncodeToString(sum[:])
	id := imports.NewID(src.Name, sha, at)
	key := artifacts.ImportKey(src.Name, at, id)
	if _, err := h.o.Objects.Put(ctx, key, body); err != nil {
		return nil, fmt.Errorf("store import %s: %w", id, err)
	}
	ev := store.Event{
		Key: store.ImportReceivedKey(id), OccurredAt: at, Kind: store.KindImportReceived, Source: store.SourceImport,
		Summary: fmt.Sprintf("%s: %s document pushed", src.Name, format),
		Data: &store.ImportReceived{
			V: 1, ID: id, Source: src.Name, Mode: config.SourcePush, Format: format, ObjectKey: key, SHA256: sha,
			Size: int64(len(body)), ReceivedAt: at, Repo: repo, Owners: g.owners, Writer: imports.Text(g.writer, imports.MaxPath),
		},
	}
	if err := h.o.Store.Append(ctx, ev); err != nil {
		return nil, fmt.Errorf("record import %s: %w", id, err)
	}
	return &Accepted{
		ID: id, Source: src.Name, Format: format, Outcome: store.ImportReceivedOutcome, SHA256: sha, Size: int64(len(body)),
	}, nil
}

// signal hands the import to the source's ImportPushWorkflow, starting
// it if it is not running. A failure leaves the import received; the
// source's Schedule applies it after workflows.PendingImportAge.
func (h *Handler) signal(ctx context.Context, source, id string) {
	wid := workflows.ImportPushWorkflowID(source)
	opts := client.StartWorkflowOptions{ID: wid, TaskQueue: workflows.ScanTaskQueue}
	if _, err := h.o.Temporal.SignalWithStartWorkflow(ctx, wid, workflows.ImportReceivedSignal, id, opts,
		workflows.ImportPushWorkflowName, &workflows.ImportPushInput{Source: source}); err != nil {
		h.log.Warn("signal the push workflow; the source's Schedule applies it later", "source", source, "import", id,
			"error", err)
	}
}
