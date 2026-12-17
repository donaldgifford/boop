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

// Command stub-otlp is an OTLP/HTTP traces receiver for the tracing e2e
// (IMPL-0009 5.8, OQ6). It accepts export requests on any path, in
// protobuf or JSON, records each one's path, headers and decoded spans,
// and serves them for the test to read. It is an e2e image only and is
// never published.
//
// Environment:
//
//	STUB_OTLP_ADDR  listen address (default :4318)
//
// GET /records returns every request recorded, oldest first;
// DELETE /records forgets them.
//
// It also answers POST /v1/chat/completions as an OpenAI-compatible
// model with one fixed classification, so the Langfuse e2e (IMPL-0009
// 7.7) has a classifier to record; those requests are not recorded.
package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// maxBody bounds one export request.
const maxBody = 16 << 20

// Record is one export request as received.
type Record struct {
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Spans   []Span            `json:"spans"`
}

// Span is one span of a request, its IDs in hex and its attribute
// values as strings.
type Span struct {
	TraceID      string            `json:"traceId"`
	SpanID       string            `json:"spanId"`
	ParentSpanID string            `json:"parentSpanId,omitempty"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	Resource     map[string]string `json:"resource,omitempty"`
	Links        []string          `json:"links,omitempty"`
}

func main() {
	if err := run(); err != nil {
		slog.Error("stub-otlp", "error", err)
		os.Exit(1)
	}
}

func run() error {
	addr := os.Getenv("STUB_OTLP_ADDR")
	if addr == "" {
		addr = ":4318"
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: newHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			slog.Warn("stub-otlp shutdown", "error", err)
		}
	}()
	slog.Info("stub-otlp listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// handler records export requests.
type handler struct {
	mu      sync.Mutex
	records []Record
}

func newHandler() http.Handler {
	h := &handler{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /records", h.list)
	mux.HandleFunc("DELETE /records", h.reset)
	mux.HandleFunc("POST /v1/chat/completions", chat)
	mux.HandleFunc("POST /", h.export)
	return mux
}

// classification is the model's one answer, in DESIGN-0011's schema.
const classification = `{"breaking_risk":"low","confidence":0.9,"breaking_changes":[],"requires_action":[],"notes_quality":"full"}`

// chat answers a chat completions request with classification.
func chat(w http.ResponseWriter, r *http.Request) {
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody)); err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": classification},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 900, "completion_tokens": 40},
	}); err != nil {
		slog.Warn("stub-otlp chat", "error", err)
	}
}

func (h *handler) list(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(h.records); err != nil {
		slog.Warn("stub-otlp records", "error", err)
	}
}

func (h *handler) reset(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	h.records = nil
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) export(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	req := &coltracepb.ExportTraceServiceRequest{}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		ct = "" // protobuf, OTLP/HTTP's default
	}
	if ct == "application/json" {
		err = decodeJSON(body, req)
	} else {
		err = proto.Unmarshal(body, req)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rec := Record{Path: r.URL.Path, Headers: map[string]string{}, Spans: spans(req)}
	for k := range r.Header {
		rec.Headers[k] = r.Header.Get(k)
	}
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	out := []byte("{}")
	w.Header().Set("Content-Type", "application/json")
	if ct != "application/json" {
		// An empty ExportTraceServiceResponse marshals to no bytes.
		out = nil
		w.Header().Set("Content-Type", "application/x-protobuf")
	}
	if _, err := w.Write(out); err != nil {
		slog.Warn("stub-otlp export", "error", err)
	}
}

// decodeJSON decodes OTLP/JSON, whose trace and span IDs are hex where
// protojson expects base64.
func decodeJSON(body []byte, req *coltracepb.ExportTraceServiceRequest) error {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return err
	}
	if err := hexIDs(v); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(b, req)
}

// hexIDs rewrites every traceId, spanId and parentSpanId in v from hex
// to base64.
func hexIDs(v any) error {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			s, ok := x.(string)
			if ok && (k == "traceId" || k == "spanId" || k == "parentSpanId") {
				b, err := hex.DecodeString(s)
				if err != nil {
					return fmt.Errorf("%s %q: %w", k, s, err)
				}
				t[k] = base64.StdEncoding.EncodeToString(b)
				continue
			}
			if err := hexIDs(x); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range t {
			if err := hexIDs(x); err != nil {
				return err
			}
		}
	}
	return nil
}

func spans(req *coltracepb.ExportTraceServiceRequest) []Span {
	var out []Span
	for _, rs := range req.GetResourceSpans() {
		res := attrs(rs.GetResource().GetAttributes())
		for _, ss := range rs.GetScopeSpans() {
			for _, sp := range ss.GetSpans() {
				s := Span{
					TraceID: hex.EncodeToString(sp.GetTraceId()), SpanID: hex.EncodeToString(sp.GetSpanId()),
					Name: sp.GetName(), Kind: sp.GetKind().String(), Attributes: attrs(sp.GetAttributes()), Resource: res,
				}
				if p := sp.GetParentSpanId(); len(p) > 0 {
					s.ParentSpanID = hex.EncodeToString(p)
				}
				for _, l := range sp.GetLinks() {
					s.Links = append(s.Links, hex.EncodeToString(l.GetTraceId())+"-"+hex.EncodeToString(l.GetSpanId()))
				}
				out = append(out, s)
			}
		}
	}
	return out
}

func attrs(kvs []*commonpb.KeyValue) map[string]string {
	if len(kvs) == 0 {
		return nil
	}
	out := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		out[kv.GetKey()] = value(kv.GetValue())
	}
	return out
}

func value(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	default:
		return v.String()
	}
}
