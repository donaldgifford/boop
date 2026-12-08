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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
)

// writeLayout writes a one-image OCI layout with labels.
func writeLayout(t *testing.T, labels map[string]string) string {
	t.Helper()
	img, err := random.Image(256, 2)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	cfg = cfg.DeepCopy()
	cfg.Config.Labels = labels
	if img, err = mutate.ConfigFile(img, cfg); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := layout.Write(dir, empty.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.AppendImage(img); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestSyft_OCIDir: Syft over an image's layout unpacks it and replays
// the recording its label names; an image with none is an error.
func TestSyft_OCIDir(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	fixtures := filepath.Join("..", "..", "internal", "scan", "scanrun", "testdata")
	stage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stage, "syft"), 0o700); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(fixtures, "image-to.cdx.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "syft", "image-to.cdx.json"), want, 0o600); err != nil {
		t.Fatal(err)
	}

	dir := writeLayout(t, map[string]string{labelFixture: "image-to", labelHold: "1ms"})
	out := filepath.Join(t.TempDir(), "syft.json")
	if err := run([]string{"scan", "oci-dir:" + dir, "--quiet", "-o", "cyclonedx-json=" + out}, stage, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("the image's SBOM is not the image-to recording")
	}
	left, err := os.ReadDir(os.Getenv("TMPDIR"))
	if err != nil || len(left) != 0 {
		t.Errorf("the unpacked tree was left behind: %v, %v", left, err)
	}

	err = run([]string{"scan", "oci-dir:" + writeLayout(t, nil), "-o", "cyclonedx-json=" + out}, stage, nil)
	if err == nil || !strings.Contains(err.Error(), "no recording") {
		t.Errorf("an unlabelled image = %v, want no recording", err)
	}
}
