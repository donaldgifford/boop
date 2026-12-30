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
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// The vulnerability database Job (DESIGN-0007 § Matching, CheckVulnDB).
// One pod:
//
//  1. tools (init, boopd-scan): copies boopd-scan to /tools.
//  2. update (init, the match runner's image under "boopd-scan exec
//     --report"): updates the database on its volume, read-write. The
//     wrapper exits 0 and leaves the update's exit code and the end of
//     its standard error in the termination message, so a failed
//     update keeps its reason and status still runs.
//  3. status (the runner's image under "boopd-scan exec --stdout"):
//     prints the database's status into the termination message, the
//     one already on the volume when the update failed.
//
// It holds no credential. It is the only scan-side pod with egress
// beyond the object store: LabelScanEgress ScanEgressVulnDB, which the
// chart's policy lets reach the database host alone.
const (
	ComponentVulnDB = "vulndb"
	// ScanEgressVulnDB is LabelScanEgress's value for the database Job.
	ScanEgressVulnDB = "vulndb"

	VulnDBToolsContainer  = "tools"
	VulnDBUpdateContainer = "update"
	VulnDBStatusContainer = "status"

	vulnDBJobPrefix = "vulndb-"

	// DefaultVulnDBActiveDeadline is the database Job's
	// activeDeadlineSeconds: a download of a few hundred MB.
	DefaultVulnDBActiveDeadline = 15 * time.Minute
)

// flagDest is boopd-scan's destination flag.
// boopd-scan's flags the Jobs share.
const (
	flagDest     = "--dest"
	flagTools    = "--tools"
	flagExitFile = "--exit-file"
	flagReport   = "--report"
	flagDir      = "--dir"
	// subExec is the runners' wrapper subcommand.
	subExec = "exec"
)

// VulnDBClaim is the PersistentVolumeClaim of runner's database, which
// the chart creates.
func VulnDBClaim(runner string) string { return "boopd-scan-" + runner + "-db" }

// VulnDBInput is the closed set of inputs for one database Job.
type VulnDBInput struct {
	Namespace string
	// Image is boopd-scan's image, for the tools container.
	Image string
	// Runner is the match runner: its image and command; Args unused.
	Runner ScanRunner
	// Update and Status are the runner's arguments (scan.DBRunner).
	Update, Status []string
	// Env is the runner's database environment for an update.
	Env []corev1.EnvVar
	// Pass names the Job, "vulndb-<runner>-<pass>".
	Pass string

	WorkflowID, RunID string
	TTLAfterFinished  time.Duration
}

// VulnDBJobName is the database Job's name.
func VulnDBJobName(runner, pass string) string { return vulnDBJobPrefix + runner + "-" + pass }

// BuildVulnDBJob materializes one database Job.
func BuildVulnDBJob(in *VulnDBInput) (*batchv1.Job, error) {
	switch {
	case in.Namespace == "":
		return nil, ErrMissingNamespace
	case in.Image == "":
		return nil, ErrMissingScanImage
	case in.Runner.Name == "" || in.Runner.Image == "" || len(in.Runner.Command) == 0 || len(in.Update) == 0 || len(in.Status) == 0:
		return nil, ErrMissingRunnerExec
	case in.Pass == "" || len(VulnDBJobName(in.Runner.Name, in.Pass)) > 63:
		return nil, ErrMissingBatch
	}
	labels := map[string]string{
		LabelName: NameValue, LabelComponent: ComponentVulnDB, LabelManagedBy: NameValue,
		LabelScanEgress: ScanEgressVulnDB,
	}
	annotations := map[string]string{}
	if in.WorkflowID != "" {
		annotations[AnnotationWorkflowID] = in.WorkflowID
	}
	if in.RunID != "" {
		annotations[AnnotationRunID] = in.RunID
	}
	ttl := DefaultTTLAfterFinished
	if in.TTLAfterFinished > 0 {
		ttl = in.TTLAfterFinished
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: VulnDBJobName(in.Runner.Name, in.Pass), Namespace: in.Namespace, Labels: labels, Annotations: annotations,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            ptr.To[int32](0),
			ActiveDeadlineSeconds:   ptr.To(int64(DefaultVulnDBActiveDeadline.Seconds())),
			TTLSecondsAfterFinished: ptr.To(int32(ttl.Seconds())),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations},
				Spec:       vulnDBPod(in),
			},
		},
	}, nil
}

func vulnDBPod(in *VulnDBInput) corev1.PodSpec {
	tmp := corev1.VolumeMount{Name: tmpVolumeName, MountPath: scanTmpDir}
	db := corev1.VolumeMount{Name: matchDBVolume, MountPath: MatchDBDir}
	tools := corev1.VolumeMount{Name: scanToolsVolume, MountPath: ScanToolsDir}
	env := append([]corev1.EnvVar{{Name: envHome, Value: scanTmpDir}}, in.Env...)
	status := append([]string{
		ScanToolsDir + "/boopd-scan", subExec, flagExitFile, scanTmpDir + "/status.exit",
		"--stdout", corev1.TerminationMessagePathDefault, "--",
	}, in.Runner.Command...)
	update := append([]string{
		ScanToolsDir + "/boopd-scan", subExec, flagExitFile, scanTmpDir + "/update.exit",
		flagReport, corev1.TerminationMessagePathDefault, "--",
	}, in.Runner.Command...)
	pod := scanPodBase()
	pod.InitContainers = []corev1.Container{{
		Name: VulnDBToolsContainer, Image: in.Image, Args: []string{"tools", flagDest, ScanToolsDir},
		SecurityContext: restricted(), VolumeMounts: []corev1.VolumeMount{tools, tmp},
	}}
	tools.ReadOnly = true
	pod.InitContainers = append(pod.InitContainers, corev1.Container{
		Name: VulnDBUpdateContainer, Image: in.Runner.Image, Command: update, Args: in.Update,
		Env: env, SecurityContext: restricted(), TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		VolumeMounts: []corev1.VolumeMount{db, tools, tmp},
	})
	pod.Containers = []corev1.Container{{
		Name: VulnDBStatusContainer, Image: in.Runner.Image, Command: status, Args: in.Status,
		Env: env, SecurityContext: restricted(), TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		VolumeMounts: []corev1.VolumeMount{{Name: matchDBVolume, MountPath: MatchDBDir, ReadOnly: true}, tools, tmp},
	}}
	empty := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	pod.Volumes = []corev1.Volume{
		{Name: scanToolsVolume, VolumeSource: empty},
		{Name: tmpVolumeName, VolumeSource: empty},
		{Name: matchDBVolume, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: VulnDBClaim(in.Runner.Name),
		}}},
	}
	return pod
}

// EnvList is a map of variables as a sorted env list.
func EnvList(m map[string]string) []corev1.EnvVar {
	out := make([]corev1.EnvVar, 0, len(m))
	for k, v := range m {
		out = append(out, corev1.EnvVar{Name: k, Value: v})
	}
	sortEnv(out)
	return out
}

func sortEnv(env []corev1.EnvVar) {
	slices.SortFunc(env, func(x, y corev1.EnvVar) int { return strings.Compare(x.Name, y.Name) })
}
