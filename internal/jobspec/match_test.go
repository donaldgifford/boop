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

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/donaldgifford/boop/internal/jobspec"
)

func matchInput() *jobspec.MatchInput {
	return &jobspec.MatchInput{
		Namespace: "boopd-scan", Image: "ghcr.io/donaldgifford/boopd-scan:1.0.0@sha256:00",
		Runner: jobspec.ScanRunner{
			Name: "grype", Image: "ghcr.io/anchore/grype:v0.122.1@sha256:00", Command: []string{"/grype"},
			Args: []string{"sbom:{in}", "--quiet", "-o", "json", "--file", "{out}"},
		},
		Items: []jobspec.MatchItem{
			{RepoID: 42, CommitSHA: "aaa", Key: "sbom/42/aaa/syft.cyclonedx-json.json", SHA256: "11"},
			{RepoID: 43, CommitSHA: "bbb", Key: "sbom/43/bbb/syft.cyclonedx-json.json", SHA256: "22"},
		},
		DBClaim: "boopd-grype-db",
		DBEnv: []corev1.EnvVar{
			{Name: "GRYPE_DB_CACHE_DIR", Value: "/db"}, {Name: "GRYPE_DB_AUTO_UPDATE", Value: "false"},
		},
		Artifacts: scanInput().Artifacts,
		Batch:     "20261205t1200-0", WorkflowID: "match", RunID: "run-1",
	}
}

// TestBuildMatchJob_Golden pins the match Job (IMPL-0007 7.2). go test
// ./internal/jobspec -update rewrites it.
func TestBuildMatchJob_Golden(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildMatchJob(matchInput())
	if err != nil {
		t.Fatalf("BuildMatchJob: %v", err)
	}
	got, err := yaml.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "match.yaml")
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

// The runner holds no credential and reads the database read-only; only
// fetch and upload have the store's credential; no container has a
// token, and the pod has no service-account token.
func TestBuildMatchJob_Posture(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildMatchJob(matchInput())
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if *pod.AutomountServiceAccountToken || job.Spec.Template.Labels[jobspec.LabelScanEgress] != jobspec.ScanEgressRestricted {
		t.Errorf("pod posture: automount %v labels %v", *pod.AutomountServiceAccountToken, job.Spec.Template.Labels)
	}
	runner := pod.InitContainers[1]
	for _, e := range runner.Env {
		if e.ValueFrom != nil || strings.HasPrefix(e.Name, "AWS_") || strings.HasPrefix(e.Name, "BOOPD_") {
			t.Errorf("runner env %s", e.Name)
		}
	}
	for _, m := range runner.VolumeMounts {
		if m.MountPath == jobspec.MatchDBDir && !m.ReadOnly {
			t.Error("the database is writable in the match runner")
		}
	}
	for _, c := range append(pod.InitContainers, pod.Containers...) {
		for _, e := range c.Env {
			if e.Name == jobspec.EnvScanToken {
				t.Errorf("%s holds a GitHub token", c.Name)
			}
		}
	}
	if job.Spec.Suspend != nil && *job.Spec.Suspend {
		t.Error("the match Job is suspended; it has no token Secret to wait for")
	}
}

// A purl batch tells the wrapper its inputs' extension, ahead of "--".
func TestBuildMatchJob_PurlInputs(t *testing.T) {
	t.Parallel()
	in := matchInput()
	in.InputExt = ".purls"
	job, err := jobspec.BuildMatchJob(in)
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(job.Spec.Template.Spec.InitContainers[1].Command, " ")
	if !strings.Contains(cmd, " --ext .purls -- ") {
		t.Errorf("runner command = %q, want --ext .purls before --", cmd)
	}
}

func TestBuildMatchJob_Invalid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(*jobspec.MatchInput)
		want   error
	}{
		"no items":       {func(in *jobspec.MatchInput) { in.Items = nil }, jobspec.ErrNoMatchItems},
		"no database":    {func(in *jobspec.MatchInput) { in.DBClaim = "" }, jobspec.ErrMissingDB},
		"no batch":       {func(in *jobspec.MatchInput) { in.Batch = "" }, jobspec.ErrMissingBatch},
		"no placeholder": {func(in *jobspec.MatchInput) { in.Runner.Args = []string{"sbom:/in/0.cdx.json"} }, jobspec.ErrMatchRunnerIn},
		"reserved name":  {func(in *jobspec.MatchInput) { in.Runner.Name = jobspec.MatchUploadContainer }, jobspec.ErrReservedRunner},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := matchInput()
			tc.mutate(in)
			if _, err := jobspec.BuildMatchJob(in); !errors.Is(err, tc.want) {
				t.Errorf("BuildMatchJob = %v, want %v", err, tc.want)
			}
		})
	}
}

func vulnDBInput() *jobspec.VulnDBInput {
	return &jobspec.VulnDBInput{
		Namespace: "boopd-scan", Image: "ghcr.io/donaldgifford/boopd-scan:1.0.0@sha256:00",
		Runner: jobspec.ScanRunner{Name: "grype", Image: "ghcr.io/anchore/grype:v0.122.1@sha256:00", Command: []string{"/grype"}},
		Update: []string{"db", "update"}, Status: []string{"db", "status", "-o", "json"},
		Env:  jobspec.EnvList(map[string]string{"GRYPE_DB_CACHE_DIR": "/db", "GRYPE_CHECK_FOR_APP_UPDATE": "false"}),
		Pass: "20261205t1200", WorkflowID: "match", RunID: "run-1",
	}
}

// TestBuildVulnDBJob_Golden pins the database Job (IMPL-0007 7.3).
func TestBuildVulnDBJob_Golden(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildVulnDBJob(vulnDBInput())
	if err != nil {
		t.Fatalf("BuildVulnDBJob: %v", err)
	}
	got, err := yaml.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "vulndb.yaml")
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

// Only the update container writes the database; no container has a
// credential; the pod's egress label is the database's own.
func TestBuildVulnDBJob_Posture(t *testing.T) {
	t.Parallel()
	job, err := jobspec.BuildVulnDBJob(vulnDBInput())
	if err != nil {
		t.Fatal(err)
	}
	if job.Spec.Template.Labels[jobspec.LabelScanEgress] != jobspec.ScanEgressVulnDB {
		t.Errorf("labels = %v", job.Spec.Template.Labels)
	}
	pod := job.Spec.Template.Spec
	for _, c := range append(pod.InitContainers, pod.Containers...) {
		for _, e := range c.Env {
			if e.ValueFrom != nil {
				t.Errorf("%s env %s from a Secret", c.Name, e.Name)
			}
		}
		for _, m := range c.VolumeMounts {
			if m.MountPath == jobspec.MatchDBDir && !m.ReadOnly && c.Name != jobspec.VulnDBUpdateContainer {
				t.Errorf("%s writes the database", c.Name)
			}
		}
	}
	if pod.Volumes[2].PersistentVolumeClaim.ClaimName != jobspec.VulnDBClaim("grype") {
		t.Errorf("volumes = %+v", pod.Volumes)
	}
}
