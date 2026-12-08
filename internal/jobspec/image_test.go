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

package jobspec_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/donaldgifford/boop/internal/jobspec"
)

const testImageDigest = "sha256:4e0ed1f4b0b5b2f8d0f6a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f6"

func imageInput() *jobspec.ImageInput {
	return &jobspec.ImageInput{
		Namespace: "boopd-scan", Image: "ghcr.io/donaldgifford/boopd-scan:1.0.0@sha256:00",
		Digest: testImageDigest, Repository: "docker.io/library/debian", Mirror: "registry.example.com/dockerhub",
		MaxImageSize: 4 << 30, CredentialSecret: jobspec.ImageJobName(testImageDigest, 1),
		Syft: jobspec.ScanRunner{
			Name: "syft", Image: "ghcr.io/anchore/syft:v1.38.0@sha256:00", Command: []string{"/syft"},
			Args: jobspec.ImageSyftArgs(),
		},
		Artifacts: scanInput().Artifacts, Attempt: 1, WorkflowID: "image/" + testImageDigest, RunID: "run-1",
	}
}

// TestBuildImageJob_Golden pins the image Job (IMPL-0007 14.5), and the
// one for a registry declared private, which hands fetch the private
// hosts (DESIGN-0012, amended 2026-12-08). go test ./internal/jobspec
// -update rewrites them.
func TestBuildImageJob_Golden(t *testing.T) {
	t.Parallel()
	private := imageInput()
	private.Repository, private.Mirror = "registry.boopd.svc:5000/team/app", ""
	private.CredentialSecret = ""
	private.Private = []string{"registry.boopd.svc:5000", "blobs.boopd.svc"}
	for file, in := range map[string]*jobspec.ImageInput{"image.yaml": imageInput(), "image-private.yaml": private} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			job, err := jobspec.BuildImageJob(in)
			if err != nil {
				t.Fatalf("BuildImageJob: %v", err)
			}
			got, err := yaml.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", file)
			if *update {
				if err := os.WriteFile(path, got, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("Job differs from %s (run with -update after checking):\n%s", path, got)
			}
		})
	}
}

// Only fetch mounts the pull credential; syft holds no credential, no
// token and no service-account token, reads the layout read-only and
// has an ephemeral-storage limit; every volume has a size limit.
func TestBuildImageJob_Posture(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildImageJob(imageInput())
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if *pod.AutomountServiceAccountToken || job.Spec.Template.Labels[jobspec.LabelScanEgress] != jobspec.ScanEgressImages {
		t.Errorf("pod posture: automount %v labels %v", *pod.AutomountServiceAccountToken, job.Spec.Template.Labels)
	}
	for _, c := range append(pod.InitContainers, pod.Containers...) {
		credential := false
		for _, m := range c.VolumeMounts {
			if m.MountPath == jobspec.ImageCredentialDir {
				credential = true
			}
		}
		if credential != (c.Name == jobspec.ScanFetchContainer) {
			t.Errorf("%s: pull credential mounted = %v", c.Name, credential)
		}
	}
	syft := pod.InitContainers[1]
	for _, e := range syft.Env {
		if e.ValueFrom != nil || strings.HasPrefix(e.Name, "AWS_") || strings.HasPrefix(e.Name, "BOOPD_") {
			t.Errorf("syft env %s", e.Name)
		}
	}
	for _, m := range syft.VolumeMounts {
		if m.MountPath == jobspec.ImageDir && !m.ReadOnly {
			t.Error("the layout is writable in syft")
		}
	}
	if _, ok := syft.Resources.Limits[corev1.ResourceEphemeralStorage]; !ok {
		t.Error("syft has no ephemeral-storage limit")
	}
	for _, v := range pod.Volumes {
		if v.EmptyDir != nil && v.EmptyDir.SizeLimit == nil {
			t.Errorf("volume %s has no size limit", v.Name)
		}
	}
	// An anonymous pull has no Secret at all.
	in := imageInput()
	in.CredentialSecret = ""
	anon, err := jobspec.BuildImageJob(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range anon.Spec.Template.Spec.Volumes {
		if v.Secret != nil {
			t.Errorf("anonymous pull mounts Secret %s", v.Secret.SecretName)
		}
	}
	if strings.Contains(strings.Join(anon.Spec.Template.Spec.InitContainers[0].Args, " "), "--credential-file") {
		t.Error("anonymous fetch is given a credential file")
	}
}

func TestBuildImageJob_Invalid(t *testing.T) {
	t.Parallel()
	for name, mod := range map[string]func(*jobspec.ImageInput){
		"no digest":    func(in *jobspec.ImageInput) { in.Digest = "" },
		"no namespace": func(in *jobspec.ImageInput) { in.Namespace = "" },
		"no syft":      func(in *jobspec.ImageInput) { in.Syft.Image = "" },
	} {
		in := imageInput()
		mod(in)
		if _, err := jobspec.BuildImageJob(in); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestBuildImageCredentialSecret(t *testing.T) {
	t.Parallel()
	if _, err := jobspec.BuildImageCredentialSecret(&batchv1.Job{}, []byte("u:p")); !errors.Is(err, jobspec.ErrJobNotCreated) {
		t.Errorf("uncreated Job: %v", err)
	}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "image-x-1", Namespace: "ns", UID: "uid-1"}}
	s, err := jobspec.BuildImageCredentialSecret(job, []byte("u:p"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != job.Name || string(s.Data[jobspec.ImageCredentialKey]) != "u:p" || len(s.StringData) != 0 ||
		len(s.OwnerReferences) != 1 || s.OwnerReferences[0].UID != "uid-1" {
		t.Errorf("Secret = %+v", s)
	}
}
