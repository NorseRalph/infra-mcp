package k8s

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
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
			pod:     corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{waiting("ContainerCreating")}}},
			wantBad: false,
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
			name: "running not ready",
			pod: corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", Ready: false, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			}}},
			wantBad:    true,
			wantReason: "NotReady",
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

func TestTruncate(t *testing.T) {
	if got := truncate("héllo", 2); got != "hé…" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("ok", 5); got != "ok" {
		t.Errorf("truncate = %q", got)
	}
}
