package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// The stub records a protobuf and a JSON export with their paths,
// headers, IDs in hex, parents and attributes, and forgets them on
// DELETE.
func TestStub(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(newHandler())
	t.Cleanup(srv.Close)

	pb, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{
			Key: "boop.run_id", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "r:1"}},
		}}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{
			TraceId: bytes.Repeat([]byte{0xab}, 16), SpanId: bytes.Repeat([]byte{0x01}, 8),
			ParentSpanId: bytes.Repeat([]byte{0x02}, 8), Name: "run", Kind: tracepb.Span_SPAN_KIND_INTERNAL,
		}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	post(t, srv.URL+"/v1/traces", "application/x-protobuf", pb)
	post(t, srv.URL+"/api/public/otel/v1/traces", "application/json", []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[
		{"traceId":"0af7651916cd43dd8448eb211c80319c","spanId":"b7ad6b7169203331","name":"GET /api/v1/repos","kind":2,
		 "attributes":[{"key":"http.status_code","value":{"intValue":"200"}}]}]}]}]}`))

	recs := records(t, srv.URL)
	if len(recs) != 2 {
		t.Fatalf("records = %d, want 2", len(recs))
	}
	p := recs[0].Spans[0]
	if recs[0].Path != "/v1/traces" || p.TraceID != "abababababababababababababababab" || p.ParentSpanID != "0202020202020202" ||
		p.Resource["boop.run_id"] != "r:1" || recs[0].Headers["Content-Type"] != "application/x-protobuf" {
		t.Errorf("protobuf record = %+v", recs[0])
	}
	j := recs[1].Spans[0]
	if j.TraceID != "0af7651916cd43dd8448eb211c80319c" || j.SpanID != "b7ad6b7169203331" ||
		j.Kind != "SPAN_KIND_SERVER" || j.Attributes["http.status_code"] != "200" {
		t.Errorf("JSON record = %+v", recs[1])
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/records", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if n := len(records(t, srv.URL)); n != 0 {
		t.Errorf("records after DELETE = %d, want 0", n)
	}
}

func post(t *testing.T, url, ct string, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", ct)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d", url, resp.StatusCode)
	}
}

func records(t *testing.T, base string) []Record {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/records", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out []Record
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
