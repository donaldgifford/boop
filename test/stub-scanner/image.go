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
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
)

// The image e2e's labels (IMPL-0007 14.12), read from the image's
// config: which recording an image's SBOM is, and how long to keep its
// unpacked tree, standing in for cataloguing a large one.
const (
	labelFixture = "dev.boop.stub-fixture"
	labelHold    = "dev.boop.stub-hold"
)

// imageFixtures are the image recordings, from
// internal/scan/scanrun/testdata: the image e2e's two fixture images.
var imageFixtures = []string{"image-from", "image-to"}

// ociImage reads the one image of the OCI layout at dir as Syft does:
// it unpacks every layer under the temporary directory (TMPDIR), which
// the image Job limits, holds the tree for the image's
// dev.boop.stub-hold, and names the recording its dev.boop.stub-fixture
// label picks.
func ociImage(dir string) (string, error) {
	img, err := layoutImage(dir)
	if err != nil {
		return "", err
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "stub-syft-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			fmt.Fprintln(os.Stderr, "stub-scanner: remove the unpacked tree:", err)
		}
	}()
	if err := unpack(img, tmp); err != nil {
		return "", err
	}
	if v := cfg.Config.Labels[labelHold]; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return "", fmt.Errorf("%s %q: %w", labelHold, v, err)
		}
		time.Sleep(d)
	}
	name := cfg.Config.Labels[labelFixture]
	if !slices.Contains(imageFixtures, name) {
		return "", fmt.Errorf("image has no recording: %s = %q", labelFixture, name)
	}

	return name, nil
}

// layoutImage is the one image of the OCI layout at dir.
func layoutImage(dir string) (v1.Image, error) {
	p, err := layout.FromPath(dir)
	if err != nil {
		return nil, fmt.Errorf("oci layout %s: %w", dir, err)
	}
	idx, err := p.ImageIndex()
	if err != nil {
		return nil, err
	}
	im, err := idx.IndexManifest()
	if err != nil {
		return nil, err
	}
	if len(im.Manifests) != 1 {
		return nil, fmt.Errorf("oci layout %s has %d manifests, want 1", dir, len(im.Manifests))
	}
	return p.Image(im.Manifests[0].Digest)
}

// unpack writes every layer of img under dir.
func unpack(img v1.Image, dir string) error {
	layers, err := img.Layers()
	if err != nil {
		return err
	}
	for _, l := range layers {
		rc, err := l.Uncompressed()
		if err != nil {
			return err
		}
		err = untar(rc, dir)
		if cerr := rc.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("unpack: %w", err)
		}
	}
	return nil
}

// untar writes a layer's regular files under dir.
func untar(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.Join(dir, filepath.Clean("/"+h.Name))
		if !strings.HasPrefix(name, dir+string(filepath.Separator)) {
			return fmt.Errorf("entry %q escapes the tree", h.Name)
		}
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return err
		}
		f, err := os.Create(name)
		if err != nil {
			return err
		}
		// The whole layer, as Syft unpacks it: an archive that expands
		// past the Job's limits is the point (IMPL-0007 14.12).
		_, err = io.Copy(f, tr) //nolint:gosec // G110: decompression is unbounded on purpose.
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}
