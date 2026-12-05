//go:build integration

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

package artifacts_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/artifacts/artifactstest"
)

// stores are the two test object stores; the same suite runs on each
// (IMPL-0007 OQ4).
var stores = map[string]func(testing.TB) *artifacts.Config{
	"floci":  artifactstest.Floci,
	"garage": artifactstest.Garage,
}

func TestClient(t *testing.T) {
	t.Parallel()

	for name, start := range stores {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := start(t)
			c, err := artifacts.New(t.Context(), cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			ctx := t.Context()
			key := artifacts.SBOMKey(7, "abc", "syft", "cyclonedx")
			data := []byte(`{"bomFormat":"CycloneDX"}`)

			put, err := c.Put(ctx, key, data)
			if err != nil {
				t.Fatalf("Put: %v", err)
			}

			t.Run("get checks the recorded sha256", func(t *testing.T) {
				got, err := c.Get(ctx, key, "")
				if err != nil || !bytes.Equal(got, data) {
					t.Errorf("Get = %q, %v; want %q", got, err, data)
				}
				if _, err := c.Get(ctx, key, put.SHA256); err != nil {
					t.Errorf("Get(want) = %v", err)
				}
				if _, err := c.Get(ctx, key, strings.Repeat("0", 64)); !errors.Is(err, artifacts.ErrChecksum) {
					t.Errorf("Get(wrong want) = %v, want ErrChecksum", err)
				}
			})

			t.Run("stat", func(t *testing.T) {
				o, err := c.Stat(ctx, key)
				if err != nil || o.SHA256 != put.SHA256 || o.Size != int64(len(data)) {
					t.Errorf("Stat = %+v, %v; want sha %s size %d", o, err, put.SHA256, len(data))
				}
			})

			t.Run("list", func(t *testing.T) {
				other := artifacts.ScanKey(7, "abc", "trivy")
				if _, err := c.Put(ctx, other, []byte(`{}`)); err != nil {
					t.Fatal(err)
				}
				var keys []string
				for o, err := range c.List(ctx, artifacts.PrefixSBOM) {
					if err != nil {
						t.Fatalf("List: %v", err)
					}
					keys = append(keys, o.Key)
				}
				if len(keys) != 1 || keys[0] != key {
					t.Errorf("List(sbom/) = %q, want [%s]", keys, key)
				}
			})

			t.Run("a tampered object fails its checksum", func(t *testing.T) {
				tampered := artifacts.ScanKey(8, "abc", "grype")
				p, err := c.Put(ctx, tampered, []byte(`{"matches":[1]}`))
				if err != nil {
					t.Fatal(err)
				}
				// Rewritten behind the client, keeping the recorded sum.
				if _, err := artifactstest.S3(cfg).PutObject(ctx, &s3.PutObjectInput{
					Bucket:   aws.String(cfg.Bucket),
					Key:      aws.String(tampered),
					Body:     strings.NewReader(`{"matches":[]}`),
					Metadata: map[string]string{"sha256": p.SHA256},
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Get(ctx, tampered, p.SHA256); !errors.Is(err, artifacts.ErrChecksum) {
					t.Errorf("Get(tampered) = %v, want ErrChecksum", err)
				}
			})

			t.Run("delete and not found", func(t *testing.T) {
				if err := c.Delete(ctx, key); err != nil {
					t.Fatalf("Delete: %v", err)
				}
				if _, err := c.Get(ctx, key, ""); !errors.Is(err, artifacts.ErrNotFound) {
					t.Errorf("Get(deleted) = %v, want ErrNotFound", err)
				}
				if _, err := c.Stat(ctx, key); !errors.Is(err, artifacts.ErrNotFound) {
					t.Errorf("Stat(deleted) = %v, want ErrNotFound", err)
				}
				if err := c.Delete(ctx, key); err != nil {
					t.Errorf("Delete(missing) = %v", err)
				}
			})
		})
	}
}

// TestGarage_NeedsItsSettings keeps docs/config.md's Garage row true:
// at the SDK's defaults a write to Garage fails.
func TestGarage_NeedsItsSettings(t *testing.T) {
	t.Parallel()

	cfg := *artifactstest.Garage(t)
	cfg.PathStyle, cfg.RequestChecksum, cfg.ResponseChecksum = false, "", ""
	c, err := artifacts.New(t.Context(), &cfg)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := c.Put(ctx, artifacts.ScanKey(1, "abc", "syft"), []byte(`{}`)); err == nil {
		t.Error("Put to Garage at the SDK's defaults succeeded; update the documented Garage settings")
	}
}
