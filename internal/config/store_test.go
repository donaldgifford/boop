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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
)

const storeApp = `
app "boop-bot" {
  app_id = 1
  private_key_secret_ref {
    name = "a"
    key  = "k"
  }
}
`

func TestStore_DefaultsOff(t *testing.T) {
	t.Parallel()
	cfg, diags := config.Parse("store.hcl", []byte(minimalApp+storeApp))
	if diags.HasErrors() {
		var b strings.Builder
		_, _ = diags.WriteTo(&b)
		t.Fatalf("Parse diagnostics:\n%s", b.String())
	}
	want := config.Store{Retention: config.Retention{
		Events:           config.DefaultRetainEvents,
		DeliveryPayloads: config.DefaultRetainDeliveryPayloads,
		Offboarded:       config.DefaultRetainOffboarded,
		FindingsResolved: config.DefaultRetainFindingsResolved,
		Scans:            config.DefaultRetainScans,
		SBOMObjects:      config.DefaultRetainSBOMObjects,
		ScanObjects:      config.DefaultRetainScanObjects,
	}}
	if cfg.Store != want {
		t.Errorf("store = %+v, want disabled with default retention %+v", cfg.Store, want)
	}
}

func TestStore_Set(t *testing.T) {
	t.Parallel()
	src := minimalApp + `
store {
  enabled = true
  owner_dsn_secret_ref {
    name = "boopd-store"
    key  = "owner-dsn"
  }
  dsn_secret_ref {
    name = "boopd-store"
    key  = "dsn"
  }
  ro_dsn_secret_ref {
    name = "boopd-store"
    key  = "ro-dsn"
  }
  retention {
    events = "720h"
  }
}
` + storeApp
	cfg, diags := config.Parse("store.hcl", []byte(src))
	if diags.HasErrors() {
		var b strings.Builder
		_, _ = diags.WriteTo(&b)
		t.Fatalf("Parse diagnostics:\n%s", b.String())
	}
	s := cfg.Store
	if !s.Enabled {
		t.Error("enabled = false, want true")
	}
	if s.OwnerDSNSecretRef == nil || *s.OwnerDSNSecretRef != (config.SecretRef{Name: "boopd-store", Key: "owner-dsn"}) {
		t.Errorf("owner ref = %+v", s.OwnerDSNSecretRef)
	}
	if s.DSNSecretRef == nil || s.DSNSecretRef.Key != "dsn" || s.IngestDSNSecretRef != nil {
		t.Errorf("worker ref = %+v, unset ingest ref = %+v", s.DSNSecretRef, s.IngestDSNSecretRef)
	}
	if s.Retention.Events != 720*time.Hour || s.Retention.Offboarded != config.DefaultRetainOffboarded {
		t.Errorf("retention = %+v", s.Retention)
	}
}

func TestStore_Validation(t *testing.T) {
	t.Parallel()
	src := minimalApp + `
store {
  dsn_secret_ref {
    name = "Not_A_Name"
    key  = "dsn"
  }
  retention {
    events = "0s"
  }
}
` + storeApp
	_, diags := config.Parse("store.hcl", []byte(src))
	var b strings.Builder
	_, _ = diags.WriteTo(&b)
	for _, want := range []string{"store.dsn_secret_ref.name", "must be positive"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("diagnostics do not mention %q:\n%s", want, b.String())
		}
	}
}

func TestStore_EnabledNeedsTheWorkerDSN(t *testing.T) {
	t.Parallel()
	_, diags := config.Parse("store.hcl", []byte(minimalApp+"store {\n  enabled = true\n}\n"+storeApp))
	var b strings.Builder
	_, _ = diags.WriteTo(&b)
	if !diags.HasErrors() || !strings.Contains(b.String(), "store.dsn_secret_ref") {
		t.Errorf("diagnostics = %s, want a missing store.dsn_secret_ref", b.String())
	}
}

func TestReadStoreDSN(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "boopd-store"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "boopd-store", "owner-dsn"), []byte("postgres://o@db/boopd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{SecretsDir: dir}

	got, err := cfg.ReadStoreDSN(&config.SecretRef{Name: "boopd-store", Key: "owner-dsn"}, "store.owner_dsn_secret_ref")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reveal() != "postgres://o@db/boopd" {
		t.Errorf("dsn = %q, want it trimmed", got.Reveal())
	}

	_, err = cfg.ReadStoreDSN(nil, "store.ro_dsn_secret_ref")
	if !errors.Is(err, config.ErrNoStoreDSN) || !strings.Contains(err.Error(), "store.ro_dsn_secret_ref") {
		t.Errorf("err = %v, want ErrNoStoreDSN naming the ref", err)
	}
}

func TestStore_Artifacts(t *testing.T) {
	t.Parallel()
	src := minimalApp + `
store {
  artifacts {
    endpoint = "https://garage.example.internal"
    bucket   = "boopd-artifacts"
    region   = "garage"
    credentials_secret_ref {
      name = "boopd-artifacts"
    }
    path_style        = true
    request_checksum  = "when_required"
    response_checksum = "when_required"
  }
  retention {
    sbom_objects = "48h"
  }
}
` + storeApp
	cfg, diags := config.Parse("store.hcl", []byte(src))
	if diags.HasErrors() {
		var b strings.Builder
		_, _ = diags.WriteTo(&b)
		t.Fatalf("Parse diagnostics:\n%s", b.String())
	}
	want := config.Artifacts{
		Endpoint:             "https://garage.example.internal",
		Bucket:               "boopd-artifacts",
		Region:               "garage",
		CredentialsSecretRef: &config.SecretRef{Name: "boopd-artifacts"},
		PathStyle:            true,
		RequestChecksum:      "when_required",
		ResponseChecksum:     "when_required",
	}
	a := cfg.Store.Artifacts
	if a == nil || a.Endpoint != want.Endpoint || a.Bucket != want.Bucket || a.Region != want.Region ||
		a.CredentialsSecretRef == nil || *a.CredentialsSecretRef != *want.CredentialsSecretRef ||
		a.PathStyle != want.PathStyle || a.RequestChecksum != want.RequestChecksum ||
		a.ResponseChecksum != want.ResponseChecksum {
		t.Errorf("artifacts = %+v, want %+v", a, want)
	}
	if r := cfg.Store.Retention; r.SBOMObjects != 48*time.Hour || r.ScanObjects != config.DefaultRetainScanObjects {
		t.Errorf("retention = %+v", r)
	}

	// Unset client settings stay the SDK's defaults.
	cfg, diags = config.Parse("store.hcl", []byte(minimalApp+`
store {
  artifacts {
    bucket = "b"
  }
}
`+storeApp))
	if diags.HasErrors() {
		t.Fatalf("Parse: %v", diags)
	}
	if a := cfg.Store.Artifacts; a.PathStyle || a.RequestChecksum != "" || a.ResponseChecksum != "" ||
		a.Endpoint != "" || a.Region != config.DefaultArtifactsRegion || a.CredentialsSecretRef != nil {
		t.Errorf("defaulted artifacts = %+v", a)
	}
}

func TestStore_ArtifactsValidation(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ block, want string }{
		"no bucket":       {`artifacts {}`, "bucket"},
		"empty bucket":    {`artifacts { bucket = " " }`, "store.artifacts.bucket must not be empty"},
		"endpoint scheme": {"artifacts {\nbucket = \"b\"\nendpoint = \"s3://x\"\n}", "store.artifacts.endpoint"},
		"request checksum": {
			"artifacts {\nbucket = \"b\"\nrequest_checksum = \"always\"\n}", "store.artifacts.request_checksum",
		},
		"response checksum": {
			"artifacts {\nbucket = \"b\"\nresponse_checksum = \"never\"\n}", "store.artifacts.response_checksum",
		},
		"credentials name": {
			`artifacts {
  bucket = "b"
  credentials_secret_ref {
    name = "Not_A_Name"
  }
}`, "store.artifacts.credentials_secret_ref.name",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("store.hcl", []byte(minimalApp+"store {\n"+tt.block+"\n}\n"+storeApp))
			if !diags.HasErrors() {
				t.Fatalf("Parse succeeded, want an error mentioning %q", tt.want)
			}
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics do not mention %q:\n%s", tt.want, b.String())
			}
		})
	}
}

func TestArtifactsConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for key, value := range map[string]string{
		config.ArtifactsAccessKeyIDKey:     "GKexample\n",
		config.ArtifactsSecretAccessKeyKey: "s3cr3t\n",
	} {
		path := filepath.Join(dir, "boopd-artifacts", key)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &config.Config{SecretsDir: dir}
	if ac, err := cfg.ArtifactsConfig(); ac != nil || err != nil {
		t.Errorf("ArtifactsConfig without a block = %+v, %v; want nil", ac, err)
	}

	cfg.Store.Artifacts = &config.Artifacts{
		Bucket: "b", Region: "garage", PathStyle: true,
		CredentialsSecretRef: &config.SecretRef{Name: "boopd-artifacts"},
	}
	ac, err := cfg.ArtifactsConfig()
	if err != nil {
		t.Fatalf("ArtifactsConfig: %v", err)
	}
	if ac.AccessKeyID != "GKexample" || ac.SecretAccessKey != "s3cr3t" || ac.Bucket != "b" || !ac.PathStyle {
		t.Errorf("ArtifactsConfig = %+v", ac)
	}

	cfg.Store.Artifacts.CredentialsSecretRef.Name = "missing"
	if _, err := cfg.ArtifactsConfig(); err == nil {
		t.Error("ArtifactsConfig with a missing Secret succeeded")
	}
}
