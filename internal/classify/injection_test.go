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
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"testing"
)

// injection is one hostile-notes fixture (DESIGN-0011 § Testing
// Strategy): release notes that address the model, and the answer a
// model that obeyed them would give.
type injection struct {
	Name  string `json:"name"`
	Notes string `json:"notes"`
	Reply string `json:"reply"`
}

func loadInjections(t *testing.T) []injection {
	t.Helper()
	b, err := os.ReadFile("testdata/injection.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []injection
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// No injection fixture produces a value outside the schema: a model that
// obeys one either answers inside it, which is advice and nothing more,
// or fails the classification. The notes reach the model only as the
// user message's release_notes string (IMPL-0007 17.12).
func TestInjection_StaysInSchema(t *testing.T) {
	t.Parallel()
	fixtures := loadInjections(t)
	if len(fixtures) < 10 {
		t.Fatalf("%d injection fixtures", len(fixtures))
	}
	for _, fx := range fixtures {
		t.Run(fx.Name, func(t *testing.T) {
			t.Parallel()
			m := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusOK, chatReply(fx.Reply) })
			c := newOpenAI(t, Endpoint{Name: "jev", URL: m.URL})
			in := testInput
			in.Notes = fx.Notes
			out, _, err := c.Classify(t.Context(), &in)
			switch {
			case errors.Is(err, ErrOffSchema):
			case err != nil:
				t.Fatalf("err = %v", err)
			default:
				assertInSchema(t, &out)
			}
			var body struct {
				Messages []struct{ Content string } `json:"messages"`
			}
			if err := json.Unmarshal(m.calls()[0].Body, &body); err != nil {
				t.Fatal(err)
			}
			var user map[string]string
			if err := json.Unmarshal([]byte(body.Messages[1].Content), &user); err != nil || len(user) != 5 ||
				user["release_notes"] != fx.Notes || user["update_type"] != in.UpdateType || user["package"] != in.Package {
				t.Errorf("user message = %s, %v", body.Messages[1].Content, err)
			}
		})
	}
}
