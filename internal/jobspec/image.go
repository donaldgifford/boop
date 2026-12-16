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
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// The image Job (DESIGN-0012 § The image Job). One pod per platform
// digest, in order:
//
//  1. fetch (init, boopd-scan fetch-image): reads the manifest, stops
//     with ExitTooLarge when the layers sum past the limit, else pulls
//     the image by digest into an OCI layout on the image volume. It
//     copies boopd-scan to /tools for the wrapper. It alone holds the
//     pull credential, from a Secret owned by the Job, and only when the
//     registry has one.
//  2. syft (init, the syft runner's image under "boopd-scan exec"):
//     catalogues oci-dir:/work/image with no credential and no
//     service-account token, unpacking layers in its own /tmp.
//  3. upload (boopd-scan upload --image): validates the SBOM and stores
//     it under sbom/image/<digest>/.
//
// Every volume has a size limit derived from max_image_size, and syft an
// ephemeral-storage limit, so an archive bomb evicts its own pod. The
// pod carries LabelScanEgress=images: the chart's policy for it allows
// 443 to public addresses, DNS and the object store.
const (
	ComponentImage = "image"
	// ScanEgressImages is LabelScanEgress's value on image pods.
	ScanEgressImages = "images"

	// ImageDir is the OCI layout the fetch writes and syft reads.
	ImageDir = "/work/image"
	// ImageCredentialDir is where the fetch container reads the pull
	// credential, the file ImageCredentialKey.
	ImageCredentialDir = "/etc/boopd-scan/pull" //nolint:gosec // G101: a mount path, not a credential
	ImageCredentialKey = "credential"

	// ExitRateLimited is fetch-image's exit code for a 429; its
	// termination message is the seconds to wait.
	ExitRateLimited = 4
	// ExitNotAnImage is fetch-image's exit code for a manifest whose
	// config is not an image's.
	ExitNotAnImage = 5

	imageJobPrefix = "image-"
	// DefaultImageActiveDeadline is the image Job's activeDeadlineSeconds.
	DefaultImageActiveDeadline = 30 * time.Minute

	// imageExpansion is how many times the compressed size syft may
	// unpack to.
	imageExpansion = 4
	// imageSlack is added to each limit for the layout's own files and
	// syft's output.
	imageSlack = 256 << 20
)

const (
	imageVolume      = "image"
	credentialVolume = "pull"
)

// ErrMissingImageDigest is an image Job with no digest or repository.
var ErrMissingImageDigest = errors.New("jobspec: an image Job needs a digest and a repository")

// ImageInput is the closed set of inputs for the image Job.
type ImageInput struct {
	Namespace string
	// Image is boopd-scan's image, pinned by digest.
	Image string
	// Digest is the platform manifest's digest; Repository is host/path
	// as resolved, and Mirror the mirror it is fetched from, if any.
	Digest, Repository, Mirror string
	// Private is the registry hosts the fetch may dial at a private
	// address (DESIGN-0012 § Which hosts boopd will fetch from, amended
	// 2026-12-08), set only when the fetch's target, the mirror or the
	// repository's host, is one of them.
	Private []string
	// MaxImageSize is security.images.max_image_size in bytes.
	MaxImageSize int64
	// CredentialSecret is the Job-owned Secret holding the pull
	// credential under ImageCredentialKey; empty for an anonymous pull.
	CredentialSecret string
	// Syft is the syft runner's container; its Args are set here.
	Syft      ScanRunner
	Artifacts ScanArtifacts
	Attempt   int

	WorkflowID, RunID string
	ActiveDeadline    time.Duration
	TTLAfterFinished  time.Duration
	// Tracing, when set, has each boopd-scan step export its span under
	// the activity's (IMPL-0009 4.4). nil traces nothing.
	Tracing *Tracing
}

// ImageJobName is "image-<first 40 hex of the digest>-<attempt>".
func ImageJobName(digest string, attempt int) string {
	hex := strings.TrimPrefix(digest, "sha256:")
	if len(hex) > 40 {
		hex = hex[:40]
	}
	return imageJobPrefix + hex + "-" + strconv.Itoa(attempt)
}

// ImageSyftArgs are syft's arguments over the layout, writing where
// upload reads the syft runner's output.
func ImageSyftArgs() []string {
	return []string{"scan", "oci-dir:" + ImageDir, "--quiet", "-o", "cyclonedx-json=" + ScanOutputDir + "/syft.json"}
}

// BuildImageJob materializes the image Job, suspended: the caller
// creates the credential Secret owned by it, when there is one, then
// unsuspends it.
func BuildImageJob(in *ImageInput) (*batchv1.Job, error) {
	switch {
	case in.Namespace == "":
		return nil, ErrMissingNamespace
	case in.Image == "":
		return nil, ErrMissingScanImage
	case in.Digest == "" || in.Repository == "":
		return nil, ErrMissingImageDigest
	case in.Attempt < 0:
		return nil, ErrInvalidAttempt
	case in.Syft.Image == "" || len(in.Syft.Command) == 0:
		return nil, ErrMissingRunnerExec
	}
	name := ImageJobName(in.Digest, in.Attempt)
	labels := map[string]string{
		LabelName: NameValue, LabelComponent: ComponentImage, LabelManagedBy: NameValue,
		LabelScanEgress: ScanEgressImages,
	}
	annotations := map[string]string{AnnotationImageDigest: in.Digest}
	if in.WorkflowID != "" {
		annotations[AnnotationWorkflowID] = in.WorkflowID
	}
	if in.RunID != "" {
		annotations[AnnotationRunID] = in.RunID
	}
	deadline := DefaultImageActiveDeadline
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
				Spec:       imagePod(in),
			},
		},
	}, nil
}

// AnnotationImageDigest names the digest an image Job scans.
const AnnotationImageDigest = "boopd.dev/image-digest"

func imagePod(in *ImageInput) corev1.PodSpec {
	tmp := corev1.VolumeMount{Name: tmpVolumeName, MountPath: scanTmpDir}
	traced := in.Tracing.Env(ScanServiceName)
	fetchArgs := []string{
		"fetch-image", "--repository", in.Repository, "--digest", in.Digest, flagDest, ImageDir,
		flagTools, ScanToolsDir, "--max-bytes", strconv.FormatInt(in.MaxImageSize, 10),
		"--termination-log", corev1.TerminationMessagePathDefault,
	}
	if in.Mirror != "" {
		fetchArgs = append(fetchArgs, "--mirror", in.Mirror)
	}
	for _, h := range in.Private {
		fetchArgs = append(fetchArgs, "--private", h)
	}
	fetchMounts := []corev1.VolumeMount{
		{Name: imageVolume, MountPath: ImageDir},
		{Name: scanToolsVolume, MountPath: ScanToolsDir},
		tmp,
	}
	if in.CredentialSecret != "" {
		fetchArgs = append(fetchArgs, "--credential-file", ImageCredentialDir+"/"+ImageCredentialKey)
		fetchMounts = append(fetchMounts, corev1.VolumeMount{Name: credentialVolume, MountPath: ImageCredentialDir, ReadOnly: true})
	}
	fetch := corev1.Container{
		Name: ScanFetchContainer, Image: in.Image, Args: fetchArgs, Env: traced,
		SecurityContext:          restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		VolumeMounts:             fetchMounts,
	}
	unpacked := resource.NewQuantity(imageExpansion*in.MaxImageSize+imageSlack, resource.BinarySI)
	syftCmd := append([]string{ScanToolsDir + "/boopd-scan", subExec, flagExitFile, ExitFile(in.Syft.Name), "--"}, in.Syft.Command...)
	syft := corev1.Container{
		Name: in.Syft.Name, Image: in.Syft.Image, Command: syftCmd, Args: in.Syft.Args,
		Env: append([]corev1.EnvVar{
			{Name: envHome, Value: scanTmpDir},
			{Name: "TMPDIR", Value: scanTmpDir},
			{Name: "SYFT_CHECK_FOR_APP_UPDATE", Value: "false"},
		}, traced...),
		SecurityContext: restricted(),
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceEphemeralStorage: *unpacked},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: imageVolume, MountPath: ImageDir, ReadOnly: true},
			{Name: scanOutVolume, MountPath: ScanOutputDir},
			{Name: scanToolsVolume, MountPath: ScanToolsDir, ReadOnly: true},
			tmp,
		},
	}
	upload := corev1.Container{
		Name: ScanUploadContainer, Image: in.Image,
		Args: []string{"upload", flagDir, ScanOutputDir, "--image", in.Digest, "--runners", in.Syft.Name},
		Env:  append(artifactsEnv(&in.Artifacts), traced...), SecurityContext: restricted(),
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		VolumeMounts: []corev1.VolumeMount{
			{Name: scanOutVolume, MountPath: ScanOutputDir, ReadOnly: true},
			tmp,
		},
	}
	limited := func(n int64) corev1.VolumeSource {
		return corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: resource.NewQuantity(n, resource.BinarySI)}}
	}
	pod := scanPodBase()
	pod.InitContainers = []corev1.Container{fetch, syft}
	pod.Containers = []corev1.Container{upload}
	pod.Volumes = []corev1.Volume{
		{Name: imageVolume, VolumeSource: limited(in.MaxImageSize + imageSlack)},
		{Name: scanOutVolume, VolumeSource: limited(imageSlack)},
		{Name: scanToolsVolume, VolumeSource: limited(imageSlack)},
		{Name: tmpVolumeName, VolumeSource: limited(imageExpansion*in.MaxImageSize + imageSlack)},
	}
	if in.CredentialSecret != "" {
		pod.Volumes = append(pod.Volumes, corev1.Volume{Name: credentialVolume, VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: in.CredentialSecret, DefaultMode: ptr.To[int32](0o400),
				Items: []corev1.KeyToPath{{Key: ImageCredentialKey, Path: ImageCredentialKey}},
			},
		}})
	}
	return pod
}

// BuildImageCredentialSecret is the pull credential's Secret, named as
// the Job and owned by it, so it goes with the Job.
func BuildImageCredentialSecret(job *batchv1.Job, credential []byte) (*corev1.Secret, error) {
	s, err := BuildTokenSecret(job, "")
	if err != nil {
		return nil, err
	}
	s.StringData = nil
	s.Data = map[string][]byte{ImageCredentialKey: credential}
	return s, nil
}
