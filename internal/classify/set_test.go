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
	"slices"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

func testSet(t *testing.T, plan *Plan) *Set {
	t.Helper()
	hosted := func(name string) Classifier {
		c, err := New(&Options{Name: name, Provider: ProviderOpenAI, MaxInputBytes: 16384, Endpoints: []Endpoint{
			{Name: name, URL: "https://" + name + ".example/v1"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	mixed, _ := New(&Options{Name: "jev", Provider: ProviderOpenAI, MaxInputBytes: 16384, Endpoints: []Endpoint{
		{Name: "hosted", URL: "https://jev.example/v1"}, {Name: "cluster", URL: "http://models.svc/v1", Local: true},
	}})
	local, _ := New(&Options{Name: "local", Provider: ProviderOpenAI, MaxInputBytes: 16384, Endpoints: []Endpoint{
		{Name: "cluster", URL: "http://models.svc/v1", Local: true},
	}})
	return NewSet(plan, mixed, local, hosted("haiku"), hosted("other"))
}

// A package is public only by the allowlist, with no other registry and
// no namespace of the fleet's own (IMPL-0007 17.7).
func TestSet_Public(t *testing.T) {
	t.Parallel()
	s := testSet(t, &Plan{PublicRegistries: config.DefaultPublicRegistries})
	owners := []string{"Acme", "boop-bot"}
	for purl, want := range map[string]bool{
		"pkg:npm/left-pad":                                                   true,
		"pkg:npm/%40types/node":                                              true,
		"pkg:npm/%40acme/internal-ui":                                        false,
		"pkg:golang/github.com/spf13/cobra":                                  true,
		"pkg:golang/github.com/acme/billing":                                 false,
		"pkg:golang/github.com/acme/billing/sub/pkg":                         false,
		"pkg:golang/golang.org/x/net":                                        true,
		"pkg:pypi/requests":                                                  true,
		"pkg:maven/org.apache/commons":                                       true,
		"pkg:docker/library/golang":                                          false,
		"pkg:github/acme/action":                                             false,
		"pkg:npm/left-pad?repository_url=npm.acme.corp":                      false,
		"pkg:pypi/requests?repository_url=https://pypi.acme.internal/simple": false,
		"not a purl": false,
		"":           false,
	} {
		if got := s.Public(purl, owners); got != want {
			t.Errorf("Public(%q) = %v, want %v", purl, got, want)
		}
	}
	none := testSet(t, &Plan{})
	if none.Public("pkg:npm/left-pad", nil) {
		t.Error("an empty allowlist made a package public")
	}
}

// The shown classifier runs first, then each shadow that can take the
// package; a private package only reaches classifiers with a local
// endpoint (IMPL-0007 17.7, 17.9).
func TestSet_Targets(t *testing.T) {
	t.Parallel()
	s := testSet(t, &Plan{UsePublic: "haiku", UsePrivate: "local", Shadow: []string{"jev", "other"}})
	if got := s.Targets(true); !slices.Equal(got, []string{"haiku", "jev", "other"}) {
		t.Errorf("public targets = %v", got)
	}
	if got := s.Targets(false); !slices.Equal(got, []string{"local", "jev"}) {
		t.Errorf("private targets = %v", got)
	}
	if s.Shown(true) != "haiku" || s.Shown(false) != "local" || !s.Shadow("jev") || s.Shadow("haiku") {
		t.Error("shown or shadow is wrong")
	}
	// A hosted-only classifier is never shown for a private package.
	hostedPrivate := testSet(t, &Plan{UsePrivate: "haiku"})
	if hostedPrivate.Shown(false) != "" || len(hostedPrivate.Targets(false)) != 0 {
		t.Error("a hosted classifier was chosen for a private package")
	}
	if off := testSet(t, &Plan{}); len(off.Targets(true)) != 0 || off.Shown(true) != "" {
		t.Error("an empty plan runs a classifier")
	}
}

func TestFromConfig(t *testing.T) {
	t.Parallel()
	if s, err := FromConfig(&config.Assessment{Enabled: true}, nil); s != nil || err != nil {
		t.Errorf("no classifiers = %v, %v", s, err)
	}
	a := &config.Assessment{
		Enabled: true, UsePublic: "jev", MaxPerDay: 5, MaxInputBytes: 16384, PublicRegistries: []string{"npm"},
		Classifiers: []*config.Classifier{{Name: "jev", Provider: ProviderOpenAI, Model: "jev", Endpoints: []*config.ClassifierEndpoint{
			{Name: "e", URL: "https://jev.example/v1", Model: "jev", APIKey: config.NewSecret([]byte("k"))},
		}}},
	}
	s, err := FromConfig(a, nil)
	if err != nil || s.Classifier("jev") == nil || s.MaxPerDay() != 5 || !s.Public("pkg:npm/x", nil) {
		t.Fatalf("FromConfig = %v, %v", s, err)
	}
	a.Shadow = []string{"missing"}
	if _, err := FromConfig(a, nil); err == nil {
		t.Error("an unknown shadow built a set")
	}
}
