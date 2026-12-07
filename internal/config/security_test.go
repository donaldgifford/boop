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

package config_test

import (
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

// securedStore is an enabled store with an artifacts bucket: what an
// enabled security block needs.
const securedStore = `
store {
  enabled = true
  dsn_secret_ref {
    name = "boopd-store"
    key  = "worker"
  }
  artifacts {
    bucket = "boopd-artifacts"
  }
}
`

func TestCapabilities(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		src  string
		want config.Capabilities
	}{
		"no security block": {securedStore, config.Capabilities{}},
		"security off":      {securedStore + "security {\n  enabled = false\n}\n", config.Capabilities{}},
		"security on":       {securedStore + "security {\n  enabled = true\n}\n", config.Capabilities{Findings: true}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, diags := config.Parse("security.hcl", []byte(minimalApp+tt.src+storeApp))
			if diags.HasErrors() {
				var b strings.Builder
				_, _ = diags.WriteTo(&b)
				t.Fatalf("Parse diagnostics:\n%s", b.String())
			}
			if got := cfg.Capabilities(); got != tt.want {
				t.Errorf("Capabilities() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSecurity_NeedsTheStoreAndArtifacts(t *testing.T) {
	t.Parallel()
	for name, store := range map[string]string{
		"no store":       "",
		"store disabled": "store {\n  artifacts {\n    bucket = \"b\"\n  }\n}\n",
		"no artifacts":   "store {\n  enabled = true\n  dsn_secret_ref {\n    name = \"s\"\n    key = \"k\"\n  }\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("security.hcl", []byte(minimalApp+store+"security {\n  enabled = true\n}\n"+storeApp))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), "needs an enabled store with an artifacts block") {
				t.Errorf("diagnostics = %q, want the store requirement", b.String())
			}
		})
	}
}
