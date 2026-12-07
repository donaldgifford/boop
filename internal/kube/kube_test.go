package kube_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/donaldgifford/boop/internal/kube"
)

const ns = "boopd"

func job(name string) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       batchv1.JobSpec{Suspend: ptr.To(false)},
	}
}

func pod(jobName string, phase corev1.PodPhase, terminated *corev1.ContainerStateTerminated) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: jobName + "-abcde", Namespace: ns, Labels: map[string]string{kube.JobNameLabel: jobName}},
		Status:     corev1.PodStatus{Phase: phase},
	}
	if terminated != nil {
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "renovate", State: corev1.ContainerState{Terminated: terminated}}}
	}
	return p
}

func TestRunner_CreateSuspendedForcesSuspend(t *testing.T) {
	t.Parallel()
	cs := fake.NewClientset()
	r := kube.NewRunner(cs, ns)
	got, err := r.CreateSuspended(context.Background(), job("run-1-0"))
	if err != nil {
		t.Fatalf("CreateSuspended() = %v", err)
	}
	if got.Namespace != ns || got.Spec.Suspend == nil || !*got.Spec.Suspend {
		t.Errorf("CreateSuspended() job = ns %q suspend %v, want %q true", got.Namespace, got.Spec.Suspend, ns)
	}
	if err := r.Unsuspend(context.Background(), "run-1-0"); err != nil {
		t.Fatalf("Unsuspend() = %v", err)
	}
	after, err := cs.BatchV1().Jobs(ns).Get(context.Background(), "run-1-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if *after.Spec.Suspend {
		t.Error("Unsuspend() left spec.suspend true")
	}
}

func TestRunner_WaitRunning(t *testing.T) {
	t.Parallel()
	t.Run("already running", func(t *testing.T) {
		t.Parallel()
		cs := fake.NewClientset(pod("run-1-0", corev1.PodRunning, nil))
		p, err := kube.NewRunner(cs, ns).WaitRunning(context.Background(), "run-1-0", time.Second)
		if err != nil || p.Status.Phase != corev1.PodRunning {
			t.Errorf("WaitRunning() = %v, %v; want the running pod", p, err)
		}
	})
	t.Run("becomes running", func(t *testing.T) {
		t.Parallel()
		cs := fake.NewClientset(pod("run-2-0", corev1.PodPending, nil))
		go func() {
			time.Sleep(100 * time.Millisecond)
			p := pod("run-2-0", corev1.PodRunning, nil)
			_, _ = cs.CoreV1().Pods(ns).UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
		}()
		p, err := kube.NewRunner(cs, ns).WaitRunning(context.Background(), "run-2-0", 5*time.Second)
		if err != nil || p.Status.Phase != corev1.PodRunning {
			t.Errorf("WaitRunning() = %v, %v; want the running pod", p, err)
		}
	})
	t.Run("pending timeout", func(t *testing.T) {
		t.Parallel()
		cs := fake.NewClientset(pod("run-3-0", corev1.PodPending, nil))
		_, err := kube.NewRunner(cs, ns).WaitRunning(context.Background(), "run-3-0", 200*time.Millisecond)
		if !errors.Is(err, kube.ErrPending) {
			t.Errorf("WaitRunning() err = %v, want ErrPending", err)
		}
	})
}

func TestRunner_ExitCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		objects []runtime.Object
		want    kube.Exit
	}{
		{
			name:    "exit 0",
			objects: []runtime.Object{job("j"), pod("j", corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"})},
			want:    kube.Exit{Code: 0, Reason: "Completed"},
		},
		{
			name:    "exit 3",
			objects: []runtime.Object{job("j"), pod("j", corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 3, Reason: "Error"})},
			want:    kube.Exit{Code: 3, Reason: "Error"},
		},
		{
			name:    "oom",
			objects: []runtime.Object{job("j"), pod("j", corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"})},
			want:    kube.Exit{Code: 137, Reason: "OOMKilled"},
		},
		{
			name: "deadline exceeded",
			objects: []runtime.Object{func() *batchv1.Job {
				j := job("j")
				j.Namespace = ns
				j.Status.Conditions = []batchv1.JobCondition{
					{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonDeadlineExceeded},
				}
				return j
			}()},
			want: kube.Exit{Code: -1, Reason: "DeadlineExceeded"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, o := range tt.objects {
				if j, ok := o.(*batchv1.Job); ok {
					j.Namespace = ns
				}
			}
			cs := fake.NewClientset(tt.objects...)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			got, err := kube.NewRunner(cs, ns, kube.WithPollInterval(10*time.Millisecond)).ExitCode(ctx, "j")
			if err != nil || got != tt.want {
				t.Errorf("ExitCode() = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestRunner_DeleteForeground(t *testing.T) {
	t.Parallel()
	j := job("run-1-0")
	j.Namespace = ns
	cs := fake.NewClientset(j)
	var policy *metav1.DeletionPropagation
	cs.PrependReactor("delete", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		policy = a.(k8stesting.DeleteActionImpl).DeleteOptions.PropagationPolicy
		return false, nil, nil
	})
	r := kube.NewRunner(cs, ns, kube.WithPollInterval(10*time.Millisecond))
	if err := r.Delete(context.Background(), "run-1-0"); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if policy == nil || *policy != metav1.DeletePropagationForeground {
		t.Errorf("Delete() propagation = %v, want Foreground", policy)
	}
	if err := r.Delete(context.Background(), "run-1-0"); err != nil {
		t.Errorf("Delete() of a gone job = %v, want nil", err)
	}
}

func TestRunner_ExitCode_FailureTargetBeatsTheKill(t *testing.T) {
	t.Parallel()
	j := job("j")
	j.Namespace = ns
	j.Status.Conditions = []batchv1.JobCondition{
		{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonDeadlineExceeded},
	}
	killed := pod("j", corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 143, Reason: "Error"})
	cs := fake.NewClientset(j, killed)
	got, err := kube.NewRunner(cs, ns).ExitCode(context.Background(), "j")
	if err != nil || got != (kube.Exit{Code: -1, Reason: "DeadlineExceeded"}) {
		t.Errorf("ExitCode() = %+v, %v; want DeadlineExceeded over the SIGTERM exit", got, err)
	}
}

// TestRunner_Order checks the requests the lifecycle's first three steps
// send, in order: the Job created suspended, then its Secret, then the
// patch that unsuspends it.
func TestRunner_Order(t *testing.T) {
	t.Parallel()
	cs := fake.NewClientset()
	r := kube.NewRunner(cs, ns)
	ctx := context.Background()
	created, err := r.CreateSuspended(ctx, job("run-7-0"))
	if err != nil {
		t.Fatal(err)
	}
	created.UID = "uid-7"
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "run-7-0"}}
	if _, err := r.CreateSecret(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if err := r.Unsuspend(ctx, "run-7-0"); err != nil {
		t.Fatal(err)
	}

	actions := cs.Actions()
	got := make([]string, 0, len(actions))
	for _, a := range actions {
		got = append(got, a.GetVerb()+" "+a.GetResource().Resource)
		switch act := a.(type) {
		case k8stesting.CreateActionImpl:
			if j, ok := act.GetObject().(*batchv1.Job); ok && (j.Spec.Suspend == nil || !*j.Spec.Suspend) {
				t.Error("job created without spec.suspend: true")
			}
		case k8stesting.PatchActionImpl:
			if string(act.GetPatch()) != `{"spec":{"suspend":false}}` {
				t.Errorf("unsuspend patch = %s", act.GetPatch())
			}
		}
	}
	want := []string{"create jobs", "create secrets", "patch jobs"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("actions = %q, want %q", got, want)
	}
}

func TestContainerStarted(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	status := func(st corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "renovate", State: st}}}}
	}
	tests := []struct {
		name string
		pod  *corev1.Pod
		want time.Time
	}{
		{name: "running", pod: status(corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(at)}}), want: at},
		{
			name: "already terminated",
			pod: status(corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				StartedAt: metav1.NewTime(at), FinishedAt: metav1.NewTime(at.Add(time.Minute)),
			}}),
			want: at,
		},
		{name: "waiting", pod: status(corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}})},
		{name: "no statuses", pod: &corev1.Pod{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := kube.ContainerStarted(tt.pod); !got.Equal(tt.want) {
				t.Errorf("ContainerStarted() = %v, want %v", got, tt.want)
			}
		})
	}
}

// scanJob is a Job in ns.
func scanJob(name string) *batchv1.Job {
	j := job(name)
	j.Namespace = ns
	return j
}

// scanPod is a scan Job's pod: fetch, two runners, upload.
func scanPod(jobName string, phase corev1.PodPhase, inits []corev1.ContainerStatus, main ...corev1.ContainerStatus) *corev1.Pod {
	p := pod(jobName, phase, nil)
	p.Status.InitContainerStatuses = inits
	p.Status.ContainerStatuses = main
	return p
}

func terminated(name string, code int32, msg string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: code, Reason: "Completed", Message: msg,
	}}}
}

func waiting(name string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}
}

// Exits reports every container of a multi-container Job: a finished
// scan, and one whose fetch refused the tarball (IMPL-0007 6.5).
func TestRunner_Exits(t *testing.T) {
	t.Parallel()
	t.Run("finished", func(t *testing.T) {
		t.Parallel()
		p := scanPod("scan-1-0", corev1.PodSucceeded,
			[]corev1.ContainerStatus{terminated("fetch", 0, ""), terminated("syft", 0, ""), terminated("trivy", 0, "")},
			terminated("upload", 0, `{"exits":{"syft":0,"trivy":1}}`))
		exits, err := kube.NewRunner(fake.NewClientset(scanJob("scan-1-0"), p), ns).Exits(t.Context(), "scan-1-0")
		if err != nil {
			t.Fatal(err)
		}
		if len(exits.Containers) != 4 || !exits.Containers[0].Init || exits.Containers[3].Init {
			t.Fatalf("exits = %+v", exits)
		}
		if up, ok := exits.Container("upload"); !ok || up.Code != 0 || up.Message != `{"exits":{"syft":0,"trivy":1}}` {
			t.Errorf("upload = %+v", up)
		}
	})
	t.Run("fetch refused", func(t *testing.T) {
		t.Parallel()
		p := scanPod("scan-2-0", corev1.PodFailed,
			[]corev1.ContainerStatus{terminated("fetch", 3, "tarball over the size cap"), waiting("syft")},
			waiting("upload"))
		exits, err := kube.NewRunner(fake.NewClientset(scanJob("scan-2-0"), p), ns).Exits(t.Context(), "scan-2-0")
		if err != nil {
			t.Fatal(err)
		}
		if f, _ := exits.Container("fetch"); f.Code != 3 || !f.Terminated {
			t.Errorf("fetch = %+v", f)
		}
		if s, _ := exits.Container("syft"); s.Terminated || s.Code != -1 {
			t.Errorf("syft = %+v, want never run", s)
		}
	})
	t.Run("init running counts as started", func(t *testing.T) {
		t.Parallel()
		p := scanPod("scan-3-0", corev1.PodPending, []corev1.ContainerStatus{{
			Name: "fetch", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}})
		if _, err := kube.NewRunner(fake.NewClientset(p), ns).WaitRunning(t.Context(), "scan-3-0", time.Second); err != nil {
			t.Errorf("WaitRunning = %v, want the pod with its fetch running", err)
		}
	})
	t.Run("waits while running", func(t *testing.T) {
		t.Parallel()
		p := scanPod("scan-4-0", corev1.PodRunning, nil, corev1.ContainerStatus{Name: "upload"})
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		r := kube.NewRunner(fake.NewClientset(scanJob("scan-4-0"), p), ns, kube.WithPollInterval(50*time.Millisecond))
		if _, err := r.Exits(ctx, "scan-4-0"); err == nil {
			t.Error("Exits returned before the pod finished")
		}
	})
}
