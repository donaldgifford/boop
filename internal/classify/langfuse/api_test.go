package langfuse

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type apiCall struct {
	path string
	body map[string]any
}

// fakeAPI answers status to every call and keeps each path and body,
// refusing one without the keys.
func fakeAPI(t *testing.T, status int) (*Client, func() []apiCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []apiCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "pk-lf" || p != "sk-lf" || r.Method != http.MethodPost {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		calls = append(calls, apiCall{r.URL.Path, body})
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"message":"answer"}`)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL+"/", "pk-lf", "sk-lf", nil), func() []apiCall {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

// Each call posts its JSON to its path with basic auth.
func TestClient_Calls(t *testing.T) {
	t.Parallel()
	c, calls := fakeAPI(t, http.StatusOK)
	ctx := t.Context()
	tid := TraceID(&testKey)
	steps := []func() error{
		func() error { return c.UpsertDataset(ctx, &Dataset{Name: "boopd-golden"}) },
		func() error {
			return c.UpsertDatasetItem(ctx, &DatasetItem{DatasetName: "boopd-golden", ID: "case-1", Input: map[string]string{"a": "b"}})
		},
		func() error {
			return c.CreateDatasetRunItem(ctx, &DatasetRunItem{RunName: "run", DatasetItemID: "case-1", TraceID: tid.String()})
		},
		func() error {
			return c.CreateScore(ctx, &Score{
				ID: ScoreID(tid, "on_schema"), TraceID: tid.String(), Name: "on_schema", Value: BoolValue(true), DataType: ScoreBoolean,
			})
		},
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	got := calls()
	want := []string{pathDatasets, pathDatasetItems, pathDatasetRunItems, pathScores}
	if len(got) != len(want) {
		t.Fatalf("%d calls, want %d", len(got), len(want))
	}
	for i, p := range want {
		if got[i].path != p {
			t.Errorf("call %d path %s, want %s", i, got[i].path, p)
		}
	}
	if got[1].body["datasetName"] != "boopd-golden" || got[1].body["id"] != "case-1" {
		t.Errorf("item body %v", got[1].body)
	}
	if got[3].body["value"] != float64(1) || got[3].body["dataType"] != "BOOLEAN" {
		t.Errorf("score body %v", got[3].body)
	}
}

// A status other than 2xx is an APIError quoting the answer.
func TestClient_Error(t *testing.T) {
	t.Parallel()
	c, _ := fakeAPI(t, http.StatusBadRequest)
	err := c.UpsertDataset(t.Context(), &Dataset{Name: "x"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Path != pathDatasets {
		t.Fatalf("UpsertDataset() = %v, want a 400 APIError", err)
	}
}

// A score's ID is fixed by its trace and name.
func TestScoreID(t *testing.T) {
	t.Parallel()
	a := TraceID(&testKey)
	first, again := ScoreID(a, "outcome"), ScoreID(TraceID(&testKey), "outcome")
	if first != again || first == ScoreID(a, "on_schema") {
		t.Errorf("ScoreID = %s, %s; want the same for one trace and name, another for another", first, again)
	}
}
