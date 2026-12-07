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

package classify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeModel is an OpenAI-compatible or Anthropic server that records
// each request and answers with reply.
type fakeModel struct {
	*httptest.Server

	mu       sync.Mutex
	requests []fakeRequest
	reply    func(r *fakeRequest) (int, string)
}

type fakeRequest struct {
	Path   string
	Header http.Header
	Body   []byte
}

func newFakeModel(t *testing.T, reply func(r *fakeRequest) (int, string)) *fakeModel {
	t.Helper()
	f := &fakeModel{reply: reply}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := fakeRequest{Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
		f.mu.Lock()
		f.requests = append(f.requests, req)
		f.mu.Unlock()
		status, out := f.reply(&req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeModel) calls() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// chatReply wraps an answer in a chat completions response.
func chatReply(answer string) string {
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 900, "completion_tokens": 40},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// status answers every request with one status and no body.
func status(code int) func(*fakeRequest) (int, string) {
	return func(*fakeRequest) (int, string) { return code, `{"error":{"message":"no"}}` }
}

func answers(answer string) func(*fakeRequest) (int, string) {
	return func(*fakeRequest) (int, string) { return http.StatusOK, chatReply(answer) }
}

var testInput = Input{
	Package: "pkg:npm/left-pad", From: "1.0.0", To: "2.0.0", UpdateType: "major",
	Notes: "## 2.0.0\n- Drops Node 18.",
}

func newOpenAI(t *testing.T, eps ...Endpoint) *Client {
	t.Helper()
	c, err := New(&Options{Name: "jev", Provider: ProviderOpenAI, Endpoints: eps, MaxInputBytes: 16384, Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The request is chat completions with the model, the two messages, a
// strict schema and the key as a bearer token.
func TestOpenAI_Request(t *testing.T) {
	t.Parallel()
	m := newFakeModel(t, answers(validAnswer))
	c := newOpenAI(t, Endpoint{Name: "jev", URL: m.URL + "/v1/", Model: "jev-1", APIKey: "sk-test"})
	out, u, err := c.Classify(t.Context(), &testInput)
	if err != nil || out.BreakingRisk != RiskHigh {
		t.Fatalf("Classify = %+v, %v", out, err)
	}
	if u.Endpoint != "jev" || u.Model != "jev-1" || u.InputTokens != 900 || u.OutputTokens != 40 || u.InputSHA256 == "" || u.InputBytes == 0 {
		t.Errorf("usage = %+v", u)
	}
	r := m.calls()[0]
	if r.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-test" {
		t.Errorf("request %s %v", r.Path, r.Header)
	}
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role, Content string
		} `json:"messages"`
		ResponseFormat struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Strict bool `json:"strict"`
			} `json:"json_schema"`
		} `json:"response_format"`
		Tools any `json:"tools"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != "jev-1" || len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[1].Role != "user" ||
		body.ResponseFormat.Type != "json_schema" || !body.ResponseFormat.JSONSchema.Strict || body.Tools != nil {
		t.Errorf("body = %s", r.Body)
	}
	var user userMessage
	if err := json.Unmarshal([]byte(body.Messages[1].Content), &user); err != nil || user.Package != testInput.Package ||
		user.ReleaseNotes != testInput.Notes || user.UpdateType != "major" {
		t.Errorf("user message = %s, %v", body.Messages[1].Content, err)
	}
}

// The next endpoint is tried after a timeout, a 429, a 5xx and a
// connection failure, in use order (IMPL-0007 17.2).
func TestClassify_NextEndpointAfterFailure(t *testing.T) {
	t.Parallel()
	slow := newFakeModel(t, func(*fakeRequest) (int, string) {
		time.Sleep(2 * time.Second)
		return http.StatusOK, chatReply(validAnswer)
	})
	limited := newFakeModel(t, status(http.StatusTooManyRequests))
	broken := newFakeModel(t, status(http.StatusBadGateway))
	down := deadEndpoint(t)
	good := newFakeModel(t, answers(validAnswer))
	c := newOpenAI(t,
		Endpoint{Name: "slow", URL: slow.URL},
		Endpoint{Name: "limited", URL: limited.URL},
		Endpoint{Name: "broken", URL: broken.URL},
		Endpoint{Name: "down", URL: down},
		Endpoint{Name: "good", URL: good.URL},
	)
	out, u, err := c.Classify(t.Context(), &testInput)
	if err != nil || out.BreakingRisk != RiskHigh || u.Endpoint != "good" {
		t.Fatalf("Classify = %+v, %+v, %v", out, u, err)
	}
	skipped := make([]string, 0, len(u.Skipped))
	for _, s := range u.Skipped {
		skipped = append(skipped, s.Endpoint)
	}
	if !slices.Equal(skipped, []string{"slow", "limited", "broken", "down"}) {
		t.Errorf("skipped = %+v", u.Skipped)
	}
	for _, m := range []*fakeModel{limited, broken, good} {
		if n := len(m.calls()); n != 1 {
			t.Errorf("%s called %d times", m.URL, n)
		}
	}
}

// Every endpoint failing that way is ErrUnavailable.
func TestClassify_Unavailable(t *testing.T) {
	t.Parallel()
	a, b := newFakeModel(t, status(http.StatusServiceUnavailable)), newFakeModel(t, status(http.StatusTooManyRequests))
	c := newOpenAI(t, Endpoint{Name: "a", URL: a.URL}, Endpoint{Name: "b", URL: b.URL})
	_, u, err := c.Classify(t.Context(), &testInput)
	if !errors.Is(err, ErrUnavailable) || len(u.Skipped) != 2 || u.Endpoint != "" {
		t.Errorf("err = %v, usage %+v", err, u)
	}
}

// An answer outside the schema is a failed classification and is never
// asked of the next endpoint; nor is a 4xx other than 429.
func TestClassify_NoNextEndpointAfterBadAnswer(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		reply func(*fakeRequest) (int, string)
		want  error
	}{
		"off schema": {answers(`{"breaking_risk":"none"}`), ErrOffSchema},
		"prose":      {answers("Looks safe to me!"), ErrOffSchema},
		"not json":   {func(*fakeRequest) (int, string) { return http.StatusOK, "<html>" }, ErrOffSchema},
		"length": {func(*fakeRequest) (int, string) {
			return http.StatusOK, strings.Replace(chatReply("{"), `"stop"`, `"length"`, 1)
		}, ErrOffSchema},
		"refusal": {func(*fakeRequest) (int, string) {
			return http.StatusOK, `{"choices":[{"message":{"refusal":"no"},"finish_reason":"stop"}]}`
		}, ErrOffSchema},
		"oversized":    {func(*fakeRequest) (int, string) { return http.StatusOK, strings.Repeat(" ", maxResponseBytes+10) }, ErrOffSchema},
		"unauthorized": {status(http.StatusUnauthorized), &StatusError{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first, second := newFakeModel(t, tt.reply), newFakeModel(t, answers(validAnswer))
			c := newOpenAI(t, Endpoint{Name: "first", URL: first.URL}, Endpoint{Name: "second", URL: second.URL})
			_, u, err := c.Classify(t.Context(), &testInput)
			var se *StatusError
			isStatus := errors.As(tt.want, new(*StatusError))
			if isStatus && !errors.As(err, &se) || !isStatus && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if u.Endpoint != "first" || len(second.calls()) != 0 {
				t.Errorf("usage %+v; second called %d times", u, len(second.calls()))
			}
		})
	}
}

// A private package skips every endpoint that is not local; with none
// it is not sent anywhere (IMPL-0007 17.7).
func TestClassify_PrivateOnlyLocal(t *testing.T) {
	t.Parallel()
	hosted, local := newFakeModel(t, answers(validAnswer)), newFakeModel(t, answers(validAnswer))
	c := newOpenAI(t, Endpoint{Name: "hosted", URL: hosted.URL}, Endpoint{Name: "local", URL: local.URL, Local: true})
	in := testInput
	in.Private = true
	if _, u, err := c.Classify(t.Context(), &in); err != nil || u.Endpoint != "local" {
		t.Errorf("Classify = %+v, %v", u, err)
	}
	if len(hosted.calls()) != 0 {
		t.Error("a private package reached a hosted endpoint")
	}
	onlyHosted := newOpenAI(t, Endpoint{Name: "hosted", URL: hosted.URL})
	if _, _, err := onlyHosted.Classify(t.Context(), &in); !errors.Is(err, ErrNoEndpoint) {
		t.Errorf("err = %v, want ErrNoEndpoint", err)
	}
	if len(hosted.calls()) != 0 || onlyHosted.CanPrivate() || onlyHosted.Local() || !c.CanPrivate() || c.Local() {
		t.Error("a private package reached a hosted endpoint, or Local/CanPrivate is wrong")
	}
}

// A redirect is not followed, so a key goes nowhere the configuration
// did not name.
func TestClassify_NoRedirect(t *testing.T) {
	t.Parallel()
	elsewhere := newFakeModel(t, answers(validAnswer))
	redirect := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusTemporaryRedirect, "" })
	redirect.Config.Handler = http.RedirectHandler(elsewhere.URL+"/v1/chat/completions", http.StatusTemporaryRedirect)
	c := newOpenAI(t, Endpoint{Name: "r", URL: redirect.URL, APIKey: "sk-test"})
	var se *StatusError
	if _, _, err := c.Classify(t.Context(), &testInput); !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
		t.Errorf("err = %v", err)
	}
	if len(elsewhere.calls()) != 0 {
		t.Error("the redirect was followed")
	}
}

// The caller's cancellation ends the call; it is not an endpoint
// failure to move past.
func TestClassify_Cancelled(t *testing.T) {
	t.Parallel()
	slow := newFakeModel(t, func(*fakeRequest) (int, string) {
		time.Sleep(time.Second)
		return http.StatusOK, chatReply(validAnswer)
	})
	second := newFakeModel(t, answers(validAnswer))
	c := newOpenAI(t, Endpoint{Name: "slow", URL: slow.URL}, Endpoint{Name: "second", URL: second.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := c.Classify(ctx, &testInput); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if len(second.calls()) != 0 {
		t.Error("a cancelled call moved to the next endpoint")
	}
}

// The request never carries a repository: the input has no field for
// one, and the body holds only the prompt's fields (IMPL-0007 17.7).
func TestClassify_RequestHasNoRepository(t *testing.T) {
	t.Parallel()
	m := newFakeModel(t, answers(validAnswer))
	c := newOpenAI(t, Endpoint{Name: "jev", URL: m.URL})
	if _, _, err := c.Classify(t.Context(), &testInput); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	if err := json.Unmarshal(m.calls()[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	var user map[string]any
	if err := json.Unmarshal([]byte(body.Messages[1].Content), &user); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(user))
	for k := range user {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"from", "package", "release_notes", "to", "update_type"}) {
		t.Errorf("user message keys = %v", keys)
	}
}

func newAnthropic(t *testing.T, eps ...Endpoint) *Client {
	t.Helper()
	c, err := New(&Options{Name: "haiku", Provider: ProviderAnthropic, Endpoints: eps, MaxInputBytes: 16384, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// messagesReply is a Messages API response with a thinking block, then
// the answer split over two text blocks.
func messagesReply(stop, answer string) string {
	half := len(answer) / 2
	b, err := json.Marshal(map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-haiku-5-5",
		"content": []any{
			map[string]any{"type": "thinking", "thinking": "", "signature": "x"},
			map[string]any{"type": "text", "text": answer[:half]},
			map[string]any{"type": "text", "text": answer[half:]},
		},
		"stop_reason": stop,
		"usage":       map[string]any{"input_tokens": 1200, "output_tokens": 55},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// The Messages request carries the version and key headers, the system
// prompt, one user turn and a JSON schema output format, and no sampling
// parameter; only text blocks are read (IMPL-0007 17.3).
func TestAnthropic_Request(t *testing.T) {
	t.Parallel()
	m := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusOK, messagesReply("end_turn", validAnswer) })
	c := newAnthropic(t, Endpoint{Name: "haiku", URL: m.URL, Model: "claude-haiku-5-5", APIKey: "sk-ant-test"})
	out, u, err := c.Classify(t.Context(), &testInput)
	if err != nil || out.BreakingRisk != RiskHigh || u.InputTokens != 1200 || u.OutputTokens != 55 || u.Model != "claude-haiku-5-5" {
		t.Fatalf("Classify = %+v, %+v, %v", out, u, err)
	}
	r := m.calls()[0]
	if r.Path != "/v1/messages" || r.Header.Get("x-api-key") != "sk-ant-test" || r.Header.Get("anthropic-version") != AnthropicVersion ||
		r.Header.Get("Authorization") != "" {
		t.Errorf("request %s %v", r.Path, r.Header)
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	oc, _ := body["output_config"].(map[string]any)
	format, _ := oc["format"].(map[string]any)
	msgs, _ := body["messages"].([]any)
	if body["model"] != "claude-haiku-5-5" || body["system"] == "" || len(msgs) != 1 || format["type"] != "json_schema" {
		t.Errorf("body = %s", r.Body)
	}
	for _, k := range []string{"temperature", "top_p", "top_k", "tools", "tool_choice"} {
		if _, ok := body[k]; ok {
			t.Errorf("body sends %s", k)
		}
	}
}

// A cut-short or refused message is a failed classification; a 529 moves
// to the next endpoint.
func TestAnthropic_StopReasonsAndOverload(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"max_tokens", "refusal", "tool_use"} {
		m := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusOK, messagesReply(stop, validAnswer) })
		c := newAnthropic(t, Endpoint{Name: "a", URL: m.URL, Model: "m"})
		if _, _, err := c.Classify(t.Context(), &testInput); !errors.Is(err, ErrOffSchema) {
			t.Errorf("%s: err = %v", stop, err)
		}
	}
	overloaded := newFakeModel(t, func(*fakeRequest) (int, string) {
		return 529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
	})
	good := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusOK, messagesReply("end_turn", validAnswer) })
	c := newAnthropic(t, Endpoint{Name: "a", URL: overloaded.URL, Model: "m"}, Endpoint{Name: "b", URL: good.URL, Model: "m"})
	if _, u, err := c.Classify(t.Context(), &testInput); err != nil || u.Endpoint != "b" {
		t.Errorf("Classify = %+v, %v", u, err)
	}
}

func TestNew_Errors(t *testing.T) {
	t.Parallel()
	for name, o := range map[string]Options{
		"provider":  {Name: "x", Provider: "bard", Endpoints: []Endpoint{{Name: "e"}}, MaxInputBytes: 1},
		"endpoints": {Name: "x", Provider: ProviderOpenAI, MaxInputBytes: 1},
		"cap":       {Name: "x", Provider: ProviderOpenAI, Endpoints: []Endpoint{{Name: "e"}}},
	} {
		if _, err := New(&o); err == nil {
			t.Errorf("%s: New succeeded", name)
		}
	}
}

// deadEndpoint is a URL whose connections are dropped before any HTTP
// answer: a connection failure. The listener stays bound for the test,
// so no other server can take its port, as a closed server's can.
func deadEndpoint(t *testing.T) string {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}
