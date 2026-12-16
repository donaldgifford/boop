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
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
)

// The scan Job (DESIGN-0007 § The scan Job). One pod, in order:
//
//  1. fetch (init, boopd-scan): the commit tarball with the
//     repository-scoped token, unpacked to /src; it also copies the
//     boopd-scan binary to /tools for the runners' wrapper.
//  2. one init container per tree runner, in order: the runner's image
//     under "boopd-scan exec", which records the runner's exit code in
//     /out/<runner>.exit and always exits 0, so a failed runner loses
//     only its own output. No token, no credential, /src read-only.
//  3. upload (boopd-scan): validates and stores each output that exited
//     0, and reports every runner's exit in its termination message.
//
// The pod carries LabelScanEgress: Kubernetes has no per-container
// network, so the chart's policy for it allows only GitHub and the object
// store, and the runners hold no credential for either.
const (
	ComponentScan = "scan"
	// LabelScanEgress selects scan pods for the chart's egress policy.
	LabelScanEgress = "boopd.dev/scan-egress"
	// ScanEgressRestricted is LabelScanEgress's value.
	ScanEgressRestricted = "restricted"

	// ScanUID is the distroless nonroot user every scan container runs as.
	ScanUID int64 = 65532

	// Paths inside the scan pod.
	ScanSourceDir = "/src"
	ScanOutputDir = "/out"
	ScanToolsDir  = "/tools"
	scanTmpDir    = "/tmp"

	// ScanBinary is boopd-scan in its own image.
	ScanBinary = "/usr/local/bin/boopd-scan"

	// Container names: fetch and upload, and each runner by its name.
	ScanFetchContainer  = "fetch"
	ScanUploadContainer = "upload"

	scanJobPrefix = "scan-"

	// DefaultScanActiveDeadline is the scan Job's activeDeadlineSeconds.
	DefaultScanActiveDeadline = 30 * time.Minute
)

// Scan volume names.
const (
	scanSrcVolume   = "src"
	scanOutVolume   = "out"
	scanToolsVolume = "tools"
)

// Scan build errors.
var (
	ErrMissingScanImage  = errors.New("jobspec: the boopd-scan image is required")
	ErrMissingCommit     = errors.New("jobspec: repository id, slug and commit are required")
	ErrNoTreeRunner      = errors.New("jobspec: a scan needs at least one tree runner")
	ErrReservedRunner    = errors.New("jobspec: runner name is a scan container's name or not a DNS label")
	ErrMissingRunnerExec = errors.New("jobspec: a runner needs an image and a command")
)

// ScanRunner is one tree runner's container.
type ScanRunner struct {
	Name  string
	Image string
	// Command is the runner image's entrypoint, run under boopd-scan exec.
	Command []string
	// Args are the runner's arguments (scan.Runner.Args).
	Args []string
}

// ScanArtifacts is the object store the upload container writes to.
type ScanArtifacts struct {
	Endpoint, Bucket, Region          string
	PathStyle                         bool
	RequestChecksum, ResponseChecksum string
	// CredentialsSecret names a Secret in the scan namespace holding the
	// upload credential under AccessKeyIDKey and SecretAccessKeyKey;
	// empty leaves the SDK's default chain (a workload identity).
	CredentialsSecret                  string
	AccessKeyIDKey, SecretAccessKeyKey string
}

// ScanInput is the closed set of inputs for the scan Job.
type ScanInput struct {
	Namespace string
	// Image is boopd-scan's image, pinned by digest.
	Image string
	// APIURL is the GitHub API base URL the fetch reads the tarball from.
	APIURL         string
	RepoID         int64
	Slug           string
	CommitSHA      string
	InstallationID int64
	// MaxTarball is scans.max_tarball in bytes.
	MaxTarball int64
	// TokenSecret is the per-scan Secret holding the token under
	// TokenKey; BuildTokenSecret makes it once the Job exists.
	TokenSecret string
	Runners     []ScanRunner
	Artifacts   ScanArtifacts
	Attempt     int

	WorkflowID, RunID string
	ActiveDeadline    time.Duration
	TTLAfterFinished  time.Duration
	// Tracing, when set, has each boopd-scan step export its span under
	// the activity's (IMPL-0009 4.4). nil traces nothing.
	Tracing *Tracing
}

// ScanJobName is the scan Job's name: "scan-<repo id>-<attempt>".
func ScanJobName(repoID int64, attempt int) string {
	return scanJobPrefix + strconv.FormatInt(repoID, 10) + "-" + strconv.Itoa(attempt)
}

// ExitFile is where a runner's wrapper records its exit code.
func ExitFile(runner string) string { return ScanOutputDir + "/" + runner + ".exit" }

// BuildScanJob materializes the scan Job, suspended, as BuildJob does:
// the caller creates the token Secret owned by it, then unsuspends it.
func BuildScanJob(in *ScanInput) (*batchv1.Job, error) {
	if err := validateScanInput(in); err != nil {
		return nil, err
	}
	name := ScanJobName(in.RepoID, in.Attempt)
	labels := map[string]string{
		LabelName: NameValue, LabelComponent: ComponentScan, LabelManagedBy: NameValue,
		LabelRepoID:         strconv.FormatInt(in.RepoID, 10),
		LabelInstallationID: strconv.FormatInt(in.InstallationID, 10),
		LabelScanEgress:     ScanEgressRestricted,
	}
	annotations := map[string]string{}
	if in.WorkflowID != "" {
		annotations[AnnotationWorkflowID] = in.WorkflowID
	}
	if in.RunID != "" {
		annotations[AnnotationRunID] = in.RunID
	}
	deadline := DefaultScanActiveDeadline
	if in.ActiveDeadline > 0 {
		deadline = in.ActiveDeadline
	}
	ttl := DefaultTTLAfterFinished
	if in.TTLAfterFinished > 0 {
		ttl = in.TTLAfterFinished
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: in.Namespace, Labels: labels, Annotations: annotations},
		Spec: batchv1.JobSpec{
			Suspend:                 ptr.To(true),
			BackoffLimit:            ptr.To[int32](0),
			ActiveDeadlineSeconds:   ptr.To(int64(deadline.Seconds())),
			TTLSecondsAfterFinished: ptr.To(int32(ttl.Seconds())),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations},
				Spec:       scanPod(in),
			},
		},
	}, nil
}

func validateScanInput(in *ScanInput) error {
	switch {
	case in.Namespace == "":
		return ErrMissingNamespace
	case in.Image == "":
		return ErrMissingScanImage
	case in.RepoID <= 0 || in.Slug == "" || in.CommitSHA == "":
		return ErrMissingCommit
	case in.TokenSecret == "":
		return ErrMissingTokenSecret
	case in.Attempt < 0:
		return ErrInvalidAttempt
	case len(in.Runners) == 0:
		return ErrNoTreeRunner
	}
	for _, r := range in.Runners {
		if r.Name == ScanFetchContainer || r.Name == ScanUploadContainer || len(validation.IsDNS1123Label(r.Name)) > 0 {
			return fmt.Errorf("%w: %q", ErrReservedRunner, r.Name)
		}
		if r.Image == "" || len(r.Command) == 0 {
			return fmt.Errorf("%w: %q", ErrMissingRunnerExec, r.Name)
		}
	}
	return nil
}

// restricted is the container security context every scan container
// gets.
func restricted() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: ptr.To(false),
		ReadOnlyRootFilesystem:   ptr.To(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

func scanPod(in *ScanInput) corev1.PodSpec {
	tmp := corev1.VolumeMount{Name: tmpVolumeName, MountPath: scanTmpDir}
	traced := in.Tracing.Env(ScanServiceName)
	fetch := corev1.Container{
		Name:  ScanFetchContainer,
		Image: in.Image,
		Args: []string{
			"fetch", "--api", in.APIURL, "--repo", in.Slug, "--sha", in.CommitSHA,
			flagDest, ScanSourceDir, flagTools, ScanToolsDir, "--max-bytes", strconv.FormatInt(in.MaxTarball, 10),
			"--termination-log", corev1.TerminationMessagePathDefault,
		},
		Env: append([]corev1.EnvVar{{
			Name: EnvScanToken,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: in.TokenSecret}, Key: TokenKey,
			}},
		}}, traced...),
		SecurityContext:          restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		VolumeMounts: []corev1.VolumeMount{
			{Name: scanSrcVolume, MountPath: ScanSourceDir},
			{Name: scanToolsVolume, MountPath: ScanToolsDir},
			tmp,
		},
	}
	inits := make([]corev1.Container, 0, 1+len(in.Runners))
	inits = append(inits, fetch)
	names := make([]string, 0, len(in.Runners))
	for _, r := range in.Runners {
		names = append(names, r.Name)
		cmd := append([]string{ScanToolsDir + "/boopd-scan", subExec, flagExitFile, ExitFile(r.Name), "--"}, r.Command...)
		inits = append(inits, corev1.Container{
			Name:            r.Name,
			Image:           r.Image,
			Command:         cmd,
			Args:            r.Args,
			Env:             append([]corev1.EnvVar{{Name: envHome, Value: scanTmpDir}}, traced...),
			SecurityContext: restricted(),
			VolumeMounts: []corev1.VolumeMount{
				{Name: scanSrcVolume, MountPath: ScanSourceDir, ReadOnly: true},
				{Name: scanOutVolume, MountPath: ScanOutputDir},
				{Name: scanToolsVolume, MountPath: ScanToolsDir, ReadOnly: true},
				tmp,
			},
		})
	}
	upload := corev1.Container{
		Name:  ScanUploadContainer,
		Image: in.Image,
		Args: []string{
			"upload", flagDir, ScanOutputDir, "--repo-id", strconv.FormatInt(in.RepoID, 10),
			"--sha", in.CommitSHA, "--runners", strings.Join(names, ","),
		},
		Env:                      append(artifactsEnv(&in.Artifacts), traced...),
		SecurityContext:          restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		VolumeMounts: []corev1.VolumeMount{
			{Name: scanOutVolume, MountPath: ScanOutputDir, ReadOnly: true},
			tmp,
		},
	}
	empty := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	pod := scanPodBase()
	pod.InitContainers = inits
	pod.Containers = []corev1.Container{upload}
	pod.Volumes = []corev1.Volume{
		{Name: scanSrcVolume, VolumeSource: empty},
		{Name: scanOutVolume, VolumeSource: empty},
		{Name: scanToolsVolume, VolumeSource: empty},
		{Name: tmpVolumeName, VolumeSource: empty},
	}
	return pod
}

// scanPodBase is the pod every scan-side Job runs in: non-root as
// ScanUID, no service-account token, no service links, never restarted.
func scanPodBase() corev1.PodSpec {
	grace := int64(DefaultTerminationGracePeriod.Seconds())
	return corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyNever,
		AutomountServiceAccountToken:  ptr.To(false),
		EnableServiceLinks:            ptr.To(false),
		TerminationGracePeriodSeconds: &grace,
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(ScanUID),
			RunAsGroup:     ptr.To(ScanUID),
			FSGroup:        ptr.To(ScanUID),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
	}
}

// artifactsEnv is the upload container's object store environment, the
// credential from its Secret when one is named.
func artifactsEnv(a *ScanArtifacts) []corev1.EnvVar {
	env := []corev1.EnvVar{{Name: EnvArtifactsBucket, Value: a.Bucket}}
	for name, v := range map[string]string{
		EnvArtifactsEndpoint: a.Endpoint, EnvArtifactsRegion: a.Region,
		EnvArtifactsRequestChecksum: a.RequestChecksum, EnvArtifactsResponseChecksum: a.ResponseChecksum,
	} {
		if v != "" {
			env = append(env, corev1.EnvVar{Name: name, Value: v})
		}
	}
	if a.PathStyle {
		env = append(env, corev1.EnvVar{Name: EnvArtifactsPathStyle, Value: valueTrue})
	}
	if a.CredentialsSecret != "" {
		for name, key := range map[string]string{"AWS_ACCESS_KEY_ID": a.AccessKeyIDKey, "AWS_SECRET_ACCESS_KEY": a.SecretAccessKeyKey} {
			env = append(env, corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: a.CredentialsSecret}, Key: key,
			}}})
		}
	}
	slices.SortFunc(env, func(x, y corev1.EnvVar) int { return strings.Compare(x.Name, y.Name) })
	return env
}
