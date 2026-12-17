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

package jobspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// The match Job (DESIGN-0007 § Matching). One pod, in order:
//
//  1. match-fetch (init, boopd-scan): each SBOM of the batch from the
//     object store into /in, checked against its SHA-256; it also
//     copies boopd-scan to /tools.
//  2. the match runner (init, e.g. grype) under "boopd-scan match",
//     which runs it once per SBOM with the vulnerability database
//     mounted read-only, and records each exit code. No credential.
//  3. match-upload (boopd-scan): stores each result under scan/ and
//     reports every item's exit in its termination message.
//
// Matching costs no GitHub request: the pod holds no token. It carries
// LabelScanEgress, so the chart's policy allows only the object store.
const (
	ComponentMatch = "match"

	// Paths inside the match pod.
	MatchInputDir = "/in"
	MatchDBDir    = "/db"

	// Container names.
	MatchFetchContainer  = "match-fetch"
	MatchUploadContainer = "match-upload"

	matchJobPrefix = "match-"
	matchInVolume  = "in"
	matchDBVolume  = "db"

	// DefaultMatchActiveDeadline is the match Job's activeDeadlineSeconds.
	DefaultMatchActiveDeadline = 30 * time.Minute
)

// Match build errors.
var (
	ErrNoMatchItems  = errors.New("jobspec: a match batch needs at least one SBOM")
	ErrMissingDB     = errors.New("jobspec: a match needs the database volume's claim")
	ErrMissingBatch  = errors.New("jobspec: a match needs a batch id")
	ErrMatchRunnerIn = errors.New("jobspec: the match runner's arguments must carry {in} and {out}")
)

// MatchItem is one SBOM of a match batch; scan.MatchItem has the same
// JSON shape. jobspec does not import internal/scan, which boopd never
// links.
type MatchItem struct {
	RepoID    int64  `json:"repo_id"`
	CommitSHA string `json:"commit_sha"`
	Key       string `json:"key"`
	SHA256    string `json:"sha256"`
}

// MatchInput is the closed set of inputs for one match Job.
type MatchInput struct {
	Namespace string
	// Image is boopd-scan's image, pinned by digest.
	Image string
	// Runner is the match runner: its Args carry {in} and {out}.
	Runner ScanRunner
	Items  []MatchItem
	// InputExt is the inputs' extension when they are not SBOMs: ".purls"
	// for an effect pass's purl files (DESIGN-0009 § Computing V).
	InputExt string
	// DBClaim is the PersistentVolumeClaim holding the runner's
	// vulnerability database.
	DBClaim string
	// DBEnv is the runner's database settings (GRYPE_DB_CACHE_DIR and
	// the like), pointing under MatchDBDir.
	DBEnv     []corev1.EnvVar
	Artifacts ScanArtifacts
	// Batch names the Job, "match-<batch>", unique per pass and batch.
	Batch string

	WorkflowID, RunID string
	ActiveDeadline    time.Duration
	TTLAfterFinished  time.Duration
	// Tracing, when set, has each boopd-scan step export its span under
	// the activity's (IMPL-0009 4.4). nil traces nothing.
	Tracing *Tracing
}

// MatchJobName is the match Job's name.
func MatchJobName(batch string) string { return matchJobPrefix + batch }

// BuildMatchJob materializes one match Job. It holds no token, so it is
// created unsuspended.
func BuildMatchJob(in *MatchInput) (*batchv1.Job, error) {
	if err := validateMatchInput(in); err != nil {
		return nil, err
	}
	items, err := json.Marshal(in.Items)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{
		LabelName: NameValue, LabelComponent: ComponentMatch, LabelManagedBy: NameValue,
		LabelScanEgress: ScanEgressRestricted,
	}
	annotations := map[string]string{}
	if in.WorkflowID != "" {
		annotations[AnnotationWorkflowID] = in.WorkflowID
	}
	if in.RunID != "" {
		annotations[AnnotationRunID] = in.RunID
	}
	deadline := DefaultMatchActiveDeadline
	if in.ActiveDeadline > 0 {
		deadline = in.ActiveDeadline
	}
	ttl := DefaultTTLAfterFinished
	if in.TTLAfterFinished > 0 {
		ttl = in.TTLAfterFinished
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: MatchJobName(in.Batch), Namespace: in.Namespace, Labels: labels, Annotations: annotations},
		Spec: batchv1.JobSpec{
			BackoffLimit:            ptr.To[int32](0),
			ActiveDeadlineSeconds:   ptr.To(int64(deadline.Seconds())),
			TTLSecondsAfterFinished: ptr.To(int32(ttl.Seconds())),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations},
				Spec:       matchPod(in, string(items)),
			},
		},
	}, nil
}

func validateMatchInput(in *MatchInput) error {
	switch {
	case in.Namespace == "":
		return ErrMissingNamespace
	case in.Image == "":
		return ErrMissingScanImage
	case len(in.Items) == 0:
		return ErrNoMatchItems
	case in.DBClaim == "":
		return ErrMissingDB
	case in.Batch == "" || len(MatchJobName(in.Batch)) > 63:
		return ErrMissingBatch
	case in.Runner.Image == "" || len(in.Runner.Command) == 0:
		return fmt.Errorf("%w: %q", ErrMissingRunnerExec, in.Runner.Name)
	case in.Runner.Name == MatchFetchContainer || in.Runner.Name == MatchUploadContainer || in.Runner.Name == "":
		return fmt.Errorf("%w: %q", ErrReservedRunner, in.Runner.Name)
	case !placeholders(in.Runner.Args):
		return ErrMatchRunnerIn
	}
	return nil
}

// placeholders reports whether the runner's arguments carry both the
// {in} and {out} placeholders the match wrapper fills.
func placeholders(args []string) bool {
	joined := strings.Join(args, " ")
	return strings.Contains(joined, "{in}") && strings.Contains(joined, "{out}")
}

func matchPod(in *MatchInput, items string) corev1.PodSpec {
	tmp := corev1.VolumeMount{Name: tmpVolumeName, MountPath: scanTmpDir}
	itemsEnv := corev1.EnvVar{Name: EnvMatchItems, Value: items}
	traced := in.Tracing.Env(ScanServiceName)
	fetch := corev1.Container{
		Name:                     MatchFetchContainer,
		Image:                    in.Image,
		Args:                     []string{"match-fetch", flagDest, MatchInputDir, flagTools, ScanToolsDir},
		Env:                      append(append(artifactsEnv(&in.Artifacts), itemsEnv), traced...),
		SecurityContext:          restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		VolumeMounts: []corev1.VolumeMount{
			{Name: matchInVolume, MountPath: MatchInputDir},
			{Name: scanToolsVolume, MountPath: ScanToolsDir},
			tmp,
		},
	}
	cmd := []string{
		ScanToolsDir + "/boopd-scan", "match", "--in", MatchInputDir, "--out", ScanOutputDir,
		"--count", strconv.Itoa(len(in.Items)),
	}
	if in.InputExt != "" {
		cmd = append(cmd, "--ext", in.InputExt)
	}
	cmd = append(append(cmd, "--"), in.Runner.Command...)
	runner := corev1.Container{
		Name:            in.Runner.Name,
		Image:           in.Runner.Image,
		Command:         cmd,
		Args:            in.Runner.Args,
		Env:             append(append([]corev1.EnvVar{{Name: envHome, Value: scanTmpDir}}, in.DBEnv...), traced...),
		SecurityContext: restricted(),
		VolumeMounts: []corev1.VolumeMount{
			{Name: matchInVolume, MountPath: MatchInputDir, ReadOnly: true},
			{Name: scanOutVolume, MountPath: ScanOutputDir},
			{Name: scanToolsVolume, MountPath: ScanToolsDir, ReadOnly: true},
			{Name: matchDBVolume, MountPath: MatchDBDir, ReadOnly: true},
			tmp,
		},
	}
	upload := corev1.Container{
		Name:                     MatchUploadContainer,
		Image:                    in.Image,
		Args:                     []string{"match-upload", flagDir, ScanOutputDir, "--runner", in.Runner.Name},
		Env:                      append(append(artifactsEnv(&in.Artifacts), itemsEnv), traced...),
		SecurityContext:          restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		VolumeMounts: []corev1.VolumeMount{
			{Name: scanOutVolume, MountPath: ScanOutputDir, ReadOnly: true},
			tmp,
		},
	}
	pod := scanPodBase()
	pod.InitContainers = []corev1.Container{fetch, runner}
	pod.Containers = []corev1.Container{upload}
	empty := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	pod.Volumes = []corev1.Volume{
		{Name: matchInVolume, VolumeSource: empty},
		{Name: scanOutVolume, VolumeSource: empty},
		{Name: scanToolsVolume, VolumeSource: empty},
		{Name: tmpVolumeName, VolumeSource: empty},
		{Name: matchDBVolume, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: in.DBClaim, ReadOnly: true,
		}}},
	}
	return pod
}
