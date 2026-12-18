package k8s

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func waiting(reason string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
}

func TestClassify(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	runningReady := func(restarts int32, lastExit time.Time) corev1.Pod {
		cs := corev1.ContainerStatus{
			Name: "app", Ready: true, RestartCount: restarts,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}
		if !lastExit.IsZero() {
			cs.LastTerminationState.Terminated = &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error", FinishedAt: metav1.NewTime(lastExit)}
		}
		return corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{cs}}}
	}
	creating := func(age time.Duration) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-age))},
			Status:     corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{waiting("ContainerCreating")}},
		}
	}
	notReady := func(startedAgo time.Duration) corev1.Pod {
		return corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", Ready: false, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(now.Add(-startedAgo))}}},
		}}}
	}
	tests := []struct {
		name       string
		pod        corev1.Pod
		wantBad    bool
		wantReason string
	}{
		{
			name: "healthy running",
			pod: corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			}}},
		},
		{name: "succeeded job", pod: corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}},
		{
			name:    "starting up is not unhealthy",
			pod:     creating(30 * time.Second),
			wantBad: false,
		},
		{
			name:       "stuck in ContainerCreating, e.g. missing ConfigMap volume",
			pod:        creating(10 * time.Minute),
			wantBad:    true,
			wantReason: "StuckContainerCreating",
		},
		{
			name:       "crashloop",
			pod:        corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{waiting("CrashLoopBackOff")}}},
			wantBad:    true,
			wantReason: "CrashLoopBackOff",
		},
		{
			name:       "image pull",
			pod:        corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{waiting("ImagePullBackOff")}}},
			wantBad:    true,
			wantReason: "ImagePullBackOff",
		},
		{
			name: "unschedulable",
			pod: corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{
				{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes are available: 1 Insufficient memory."},
			}}},
			wantBad:    true,
			wantReason: "Unschedulable",
		},
		{
			name:       "failed",
			pod:        corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted"}},
			wantBad:    true,
			wantReason: "Evicted",
		},
		{
			name:       "running not ready",
			pod:        notReady(5 * time.Minute),
			wantBad:    true,
			wantReason: "NotReady",
		},
		{
			name: "just started, readiness probe not passed yet",
			pod:  notReady(20 * time.Second),
		},
		{
			name:       "flapping: running and ready right now, but 6 restarts, last one 30s ago",
			pod:        runningReady(6, now.Add(-30*time.Second)),
			wantBad:    true,
			wantReason: "Flapping",
		},
		{
			name: "recovered: 6 restarts but the last was an hour ago",
			pod:  runningReady(6, now.Add(-time.Hour)),
		},
		{
			name: "one-off restart is not flapping",
			pod:  runningReady(1, now.Add(-30*time.Second)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, _, bad := Classify(&tt.pod, now)
			if bad != tt.wantBad || reason != tt.wantReason {
				t.Errorf("Classify() = (%q, %v), want (%q, %v)", reason, bad, tt.wantReason, tt.wantBad)
			}
		})
	}
}

func TestListUnhealthyPods(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	mk := func(ns, name string, st corev1.ContainerStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute))},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{st}},
		}
	}
	ok := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	cs := fake.NewClientset(
		mk("demo", "b-crash", waiting("CrashLoopBackOff")),
		mk("demo", "a-pull", waiting("ErrImagePull")),
		mk("demo", "healthy", ok),
		mk("other", "c-crash", waiting("CrashLoopBackOff")),
	)

	t.Run("one namespace, sorted", func(t *testing.T) {
		got, total, err := ListUnhealthyPods(context.Background(), cs, "demo", 0, now)
		if err != nil {
			t.Fatal(err)
		}
		if total != 2 || len(got) != 2 || got[0].Name != "a-pull" || got[1].Name != "b-crash" {
			t.Fatalf("got %+v (total %d)", got, total)
		}
		if got[0].Age != "5m0s" {
			t.Errorf("age = %q, want 5m0s", got[0].Age)
		}
	})

	t.Run("all namespaces, truncated", func(t *testing.T) {
		got, total, err := ListUnhealthyPods(context.Background(), cs, "", 1, now)
		if err != nil {
			t.Fatal(err)
		}
		if total != 3 || len(got) != 1 {
			t.Fatalf("len=%d total=%d, want 1 and 3", len(got), total)
		}
	})
}

func TestListUnhealthyPodsPaginates(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	page := func(name, cont string) *corev1.PodList {
		return &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: cont},
			Items: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: name},
				Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{waiting("CrashLoopBackOff")}},
			}},
		}
	}
	cs := fake.NewClientset()
	var calls []metav1.ListOptions
	cs.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		opts := action.(k8stesting.ListActionImpl).ListOptions
		calls = append(calls, opts)
		if opts.Continue == "" {
			return true, page("a", "next"), nil
		}
		return true, page("b", ""), nil
	})

	got, total, err := ListUnhealthyPods(context.Background(), cs, "demo", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Fatalf("got %+v (total %d), want pods from both pages", got, total)
	}
	if len(calls) != 2 || calls[0].Limit != listPageSize || calls[1].Continue != "next" {
		t.Errorf("List calls = %+v, want 2 pages of %d with the continue token", calls, listPageSize)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("héllo", 2); got != "hé…" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("ok", 5); got != "ok" {
		t.Errorf("truncate = %q", got)
	}
}
