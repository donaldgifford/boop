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
	"slices"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/donaldgifford/boop/internal/jobspec"
)

func scanInput() *jobspec.ScanInput {
	return &jobspec.ScanInput{
		Namespace: "boopd-scan", Image: "ghcr.io/donaldgifford/boopd-scan:1.0.0@sha256:00",
		APIURL: "https://api.github.com/", RepoID: 42, Slug: "acme/api", CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		InstallationID: 7, MaxTarball: 2 << 30, TokenSecret: "scan-42-0",
		Runners: []jobspec.ScanRunner{
			{
				Name: "syft", Image: "ghcr.io/anchore/syft:v1.57.2@sha256:00", Command: []string{"/syft"},
				Args: []string{"scan", "dir:/src", "--quiet", "-o", "cyclonedx-json=/out/syft.json"},
			},
			{
				Name: "trivy", Image: "ghcr.io/donaldgifford/boop-trivy:0.77.0@sha256:00", Command: []string{"trivy"},
				Args: []string{"fs", "--offline-scan", "/src"},
			},
		},
		Artifacts: jobspec.ScanArtifacts{
			Endpoint: "https://s3.example", Bucket: "boopd-artifacts", Region: "garage", PathStyle: true,
			RequestChecksum: "when_required", ResponseChecksum: "when_required",
			CredentialsSecret: "boopd-scan-upload", AccessKeyIDKey: "access_key_id", SecretAccessKeyKey: "secret_access_key",
		},
		WorkflowID: "scan/github/42", RunID: "run-1",
	}
}

// TestBuildScanJob_Golden pins the scan Job (IMPL-0007 6.4). go test
// ./internal/jobspec -update rewrites it.
func TestBuildScanJob_Golden(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildScanJob(scanInput())
	if err != nil {
		t.Fatalf("BuildScanJob: %v", err)
	}
	got, err := yaml.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "scan.yaml")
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
}

// No runner container holds a credential: no Secret reference, no env
// but HOME, the source read-only; only fetch has the token and only
// upload the store's credential. The pod has no service-account token
// and carries the egress label.
func TestBuildScanJob_NoCredentialInRunners(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildScanJob(scanInput())
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("the pod mounts a service-account token")
	}
	if job.Spec.Template.Labels[jobspec.LabelScanEgress] != jobspec.ScanEgressRestricted || !*job.Spec.Suspend {
		t.Errorf("labels = %v suspend = %v", job.Spec.Template.Labels, *job.Spec.Suspend)
	}
	secretsOf := func(name string) []string {
		var out []string
		for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
			if c.Name != name {
				continue
			}
			for _, e := range c.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					out = append(out, e.ValueFrom.SecretKeyRef.Name)
				}
			}
		}
		return out
	}
	if got := secretsOf(jobspec.ScanFetchContainer); !slices.Equal(got, []string{"scan-42-0"}) {
		t.Errorf("fetch secrets = %v, want the token only", got)
	}
	if got := secretsOf(jobspec.ScanUploadContainer); len(got) != 2 || got[0] != "boopd-scan-upload" {
		t.Errorf("upload secrets = %v, want the store credential", got)
	}
	for _, c := range pod.InitContainers[1:] {
		if len(c.Env) != 1 || c.Env[0].Name != "HOME" || len(c.EnvFrom) != 0 {
			t.Errorf("%s env = %v %v, want HOME only", c.Name, c.Env, c.EnvFrom)
		}
		for _, m := range c.VolumeMounts {
			if m.MountPath == jobspec.ScanSourceDir && !m.ReadOnly {
				t.Errorf("%s mounts the source writable", c.Name)
			}
		}
		sc := c.SecurityContext
		if !*sc.ReadOnlyRootFilesystem || *sc.AllowPrivilegeEscalation || sc.Capabilities.Drop[0] != "ALL" {
			t.Errorf("%s security context = %+v", c.Name, sc)
		}
		if c.Command[0] != jobspec.ScanToolsDir+"/boopd-scan" || c.Command[1] != "exec" {
			t.Errorf("%s command = %v, want the exec wrapper", c.Name, c.Command)
		}
	}
	names := []string{pod.InitContainers[0].Name, pod.InitContainers[1].Name, pod.InitContainers[2].Name, pod.Containers[0].Name}
	if !slices.Equal(names, []string{"fetch", "syft", "trivy", "upload"}) {
		t.Errorf("containers = %v, want fetch, the runners in order, upload", names)
	}
}

func TestBuildScanJob_Invalid(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		mutate func(*jobspec.ScanInput)
		want   error
	}{
		"no image":        {func(in *jobspec.ScanInput) { in.Image = "" }, jobspec.ErrMissingScanImage},
		"no commit":       {func(in *jobspec.ScanInput) { in.CommitSHA = "" }, jobspec.ErrMissingCommit},
		"no runner":       {func(in *jobspec.ScanInput) { in.Runners = nil }, jobspec.ErrNoTreeRunner},
		"runner is fetch": {func(in *jobspec.ScanInput) { in.Runners[0].Name = "fetch" }, jobspec.ErrReservedRunner},
		"no command":      {func(in *jobspec.ScanInput) { in.Runners[0].Command = nil }, jobspec.ErrMissingRunnerExec},
		"no token":        {func(in *jobspec.ScanInput) { in.TokenSecret = "" }, jobspec.ErrMissingTokenSecret},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := scanInput()
			tt.mutate(in)
			if _, err := jobspec.BuildScanJob(in); !errors.Is(err, tt.want) {
				t.Errorf("BuildScanJob = %v, want %v", err, tt.want)
			}
		})
	}
}
