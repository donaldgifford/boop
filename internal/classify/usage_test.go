package classify

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
)

const lowAnswer = `{"breaking_risk":"low","confidence":0.9,"breaking_changes":[],"requires_action":[],"notes_quality":"full"}`

// Every provider returns the request body it sent and the raw response
// in Usage, and neither is in Usage's stored JSON.
func TestClassify_UsageContent(t *testing.T) {
	t.Parallel()
	jev := jevReply(t, map[string]float64{qRemoves: 0.99, qDrops: 0.98, qFewUsers: 0.1}, fullNotes,
		func(string, string) float64 { return 0.9 })
	tests := []struct {
		name  string
		reply func(*fakeRequest) (int, string)
		build func(t *testing.T, ep Endpoint) *Client
	}{
		{"openai", answers(validAnswer), func(t *testing.T, ep Endpoint) *Client { t.Helper(); return newOpenAI(t, ep) }},
		{
			"anthropic", func(*fakeRequest) (int, string) { return http.StatusOK, messagesReply("end_turn", lowAnswer) },
			func(t *testing.T, ep Endpoint) *Client { t.Helper(); return newAnthropic(t, ep) },
		},
		{"systemone", jev, func(t *testing.T, ep Endpoint) *Client { t.Helper(); return newJev(t, ep) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var sent string
			m := newFakeModel(t, func(r *fakeRequest) (int, string) {
				status, body := tt.reply(r)
				mu.Lock()
				sent = body
				mu.Unlock()
				return status, body
			})
			c := tt.build(t, Endpoint{Name: "ep", URL: m.URL, Model: "model-1", APIKey: "secret-key"})
			_, u, err := c.Classify(t.Context(), &testInput)
			if err != nil {
				t.Fatalf("Classify() = %v", err)
			}
			if got := m.calls()[0].Body; !bytes.Equal(u.Request, got) {
				t.Errorf("Usage.Request = %.200s, want the body sent %.200s", u.Request, got)
			}
			mu.Lock()
			defer mu.Unlock()
			if string(u.Response) != sent {
				t.Errorf("Usage.Response = %.200s, want %.200s", u.Response, sent)
			}
			if bytes.Contains(u.Request, []byte("secret-key")) {
				t.Error("Usage.Request holds the API key")
			}
			stored, err := json.Marshal(&u)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(stored, []byte("Drops Node 18")) || bytes.Contains(stored, []byte(`"request"`)) {
				t.Errorf("Usage's JSON = %s, holds content", stored)
			}
		})
	}
}

// With no endpoint answering, Usage keeps the last request and its
// error response.
func TestClassify_UsageContentUnavailable(t *testing.T) {
	t.Parallel()
	m := newFakeModel(t, status(http.StatusServiceUnavailable))
	c := newOpenAI(t, Endpoint{Name: "a", URL: m.URL, Model: "m"}, Endpoint{Name: "b", URL: m.URL, Model: "m"})
	_, u, err := c.Classify(t.Context(), &testInput)
	if err == nil {
		t.Fatal("Classify() = nil error, want unavailable")
	}
	if calls := m.calls(); len(calls) != 2 || !bytes.Equal(u.Request, calls[1].Body) {
		t.Errorf("Usage.Request = %.200s, want the last request", u.Request)
	}
	if string(u.Response) != `{"error":{"message":"no"}}` {
		t.Errorf("Usage.Response = %s", u.Response)
	}
}
