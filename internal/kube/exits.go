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

package kube

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ContainerExit is how one container of a multi-container Job ended.
type ContainerExit struct {
	Name string
	// Init marks an init container.
	Init bool
	// Terminated is false for a container that never ran, after an init
	// container failed; Code is then -1.
	Terminated bool
	Code       int
	Reason     string
	// Message is the container's termination message (a scan Job's
	// upload report).
	Message string
}

// JobExits is how every container of a finished pod ended, init
// containers first, in pod order (IMPL-0007 6.5).
type JobExits struct {
	// Deadline is true when the Job hit activeDeadlineSeconds; the
	// containers are as far as they got.
	Deadline   bool
	Containers []ContainerExit
}

// Container is the named container's exit.
func (e *JobExits) Container(name string) (ContainerExit, bool) {
	for _, c := range e.Containers {
		if c.Name == name {
			return c, true
		}
	}
	return ContainerExit{}, false
}

// Exits waits until the Job's pod has finished, or the Job hit its
// deadline, and reports every container's exit. A scan Job's init
// containers run in order, so a failed one leaves those after it never
// run.
func (r *Runner) Exits(ctx context.Context, name string) (*JobExits, error) {
	t := time.NewTicker(r.poll)
	defer t.Stop()
	for {
		exits, done, err := r.readExits(ctx, name)
		if err != nil || done {
			return exits, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("kube: exits of job %s: %w", name, ctx.Err())
		case <-t.C:
		}
	}
}

// readExits is the Job's exits and true once its pod is done.
func (r *Runner) readExits(ctx context.Context, name string) (*JobExits, bool, error) {
	job, err := r.cs.BatchV1().Jobs(r.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, false, fmt.Errorf("kube: get job %s: %w", name, err)
	}
	deadline := deadlineExceeded(job)
	pod, err := r.Pod(ctx, name)
	switch {
	case errors.Is(err, ErrNoPod) && deadline:
		return &JobExits{Deadline: true}, true, nil
	case errors.Is(err, ErrNoPod):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	}
	if !deadline && pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
		return nil, false, nil
	}
	out := &JobExits{Deadline: deadline}
	for _, list := range []struct {
		init     bool
		statuses []corev1.ContainerStatus
	}{{true, pod.Status.InitContainerStatuses}, {false, pod.Status.ContainerStatuses}} {
		for i := range list.statuses {
			out.Containers = append(out.Containers, containerExit(&list.statuses[i], list.init))
		}
	}
	return out, true, nil
}

func containerExit(cs *corev1.ContainerStatus, init bool) ContainerExit {
	e := ContainerExit{Name: cs.Name, Init: init, Code: -1}
	if t := cs.State.Terminated; t != nil {
		e.Terminated, e.Code, e.Reason, e.Message = true, int(t.ExitCode), t.Reason, t.Message
	}
	return e
}
