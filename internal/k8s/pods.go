// Package k8s holds read-only Kubernetes queries used by infra-mcp tools.
// Nothing in this package may create, update, patch or delete objects.
package k8s

import (
	"context"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Flapping detection: a container that has restarted at least
// flapRestarts times, most recently within flapWindow, is unhealthy even if
// it happens to be Running and Ready at the moment we look.
const (
	flapRestarts = 3
	flapWindow   = 10 * time.Minute
)

// Grace periods for states that are normal briefly but a problem if they last.
// A pod waiting on a missing ConfigMap, Secret or volume sits in
// ContainerCreating forever; a container that just started may not have
// passed its readiness probe yet.
const (
	stuckStartupAfter = 5 * time.Minute
	notReadyGrace     = time.Minute
)

// maxMessageLen caps free-text fields from the API server so one noisy pod
// cannot flood the model's context window.
const maxMessageLen = 300

// listPageSize bounds each List call so large clusters are read in pages
// instead of one huge response.
const listPageSize = 500

// PodIssue is one unhealthy pod, flattened to what an operator needs first.
type PodIssue struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Reason    string `json:"reason" jsonschema:"most specific reason, e.g. CrashLoopBackOff, ImagePullBackOff, Unschedulable"`
	Message   string `json:"message,omitempty"`
	Restarts  int32  `json:"restarts"`
	Node      string `json:"node,omitempty"`
	Age       string `json:"age"`
}

// ListUnhealthyPods lists pods in namespace ("" = all namespaces) and returns
// the unhealthy ones, sorted by namespace/name, plus the total count before
// truncation to limit.
func ListUnhealthyPods(ctx context.Context, cs kubernetes.Interface, namespace string, limit int, now time.Time) ([]PodIssue, int, error) {
	var issues []PodIssue
	opts := metav1.ListOptions{Limit: listPageSize}
	for {
		list, err := cs.CoreV1().Pods(namespace).List(ctx, opts)
		if err != nil {
			return nil, 0, fmt.Errorf("list pods: %w", err)
		}
		for i := range list.Items {
			p := &list.Items[i]
			reason, msg, bad := Classify(p, now)
			if !bad {
				continue
			}
			issues = append(issues, PodIssue{
				Namespace: p.Namespace,
				Name:      p.Name,
				Phase:     string(p.Status.Phase),
				Reason:    reason,
				Message:   truncate(msg, maxMessageLen),
				Restarts:  restarts(p),
				Node:      p.Spec.NodeName,
				Age:       now.Sub(p.CreationTimestamp.Time).Round(time.Second).String(),
			})
		}
		if list.Continue == "" {
			break
		}
		opts.Continue = list.Continue
	}

	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Namespace != issues[j].Namespace {
			return issues[i].Namespace < issues[j].Namespace
		}
		return issues[i].Name < issues[j].Name
	})

	total := len(issues)
	if limit > 0 && total > limit {
		issues = issues[:limit]
	}
	return issues, total, nil
}

// Classify decides whether a pod is unhealthy and why. It is a pure function
// (now is passed in, not read from the clock) so it can be unit-tested
// without a cluster.
func Classify(p *corev1.Pod, now time.Time) (reason, message string, unhealthy bool) {
	switch p.Status.Phase {
	case corev1.PodSucceeded:
		return "", "", false // finished Job pods are fine
	case corev1.PodFailed:
		return orDefault(p.Status.Reason, "Failed"), p.Status.Message, true
	case corev1.PodUnknown:
		return "Unknown", "node lost contact with the control plane", true
	}

	// Scheduling problems: the pod never landed on a node.
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return orDefault(c.Reason, "Unschedulable"), c.Message, true
		}
	}

	// Container-level problems. Init containers first: if they fail the
	// app containers never start.
	statuses := append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	for _, cs := range statuses {
		if w := cs.State.Waiting; w != nil && isNormalStartup(w.Reason) {
			if age := now.Sub(p.CreationTimestamp.Time); age >= stuckStartupAfter {
				return "Stuck" + w.Reason, fmt.Sprintf("container %q has been in %s for %s; often a missing ConfigMap, Secret or volume",
					cs.Name, w.Reason, age.Round(time.Second)), true
			}
			continue
		}
		if w := cs.State.Waiting; w != nil {
			msg := w.Message
			if t := cs.LastTerminationState.Terminated; t != nil {
				msg = fmt.Sprintf("container %q last exit code %d (%s). %s", cs.Name, t.ExitCode, t.Reason, msg)
			}
			return w.Reason, msg, true
		}
		if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
			return orDefault(t.Reason, "Error"), fmt.Sprintf("container %q exited with code %d", cs.Name, t.ExitCode), true
		}
	}

	// Running but failing its readiness probe, past the startup grace period.
	if p.Status.Phase == corev1.PodRunning {
		for _, cs := range p.Status.ContainerStatuses {
			if !cs.Ready && cs.State.Running != nil && now.Sub(cs.State.Running.StartedAt.Time) >= notReadyGrace {
				return "NotReady", fmt.Sprintf("container %q is running but not ready", cs.Name), true
			}
		}
	}

	// Flapping: looks healthy right now, but keeps dying. Without this check
	// a CrashLoopBackOff pod is reported healthy during the seconds it runs.
	for _, cs := range p.Status.ContainerStatuses {
		t := cs.LastTerminationState.Terminated
		if cs.RestartCount >= flapRestarts && t != nil && now.Sub(t.FinishedAt.Time) < flapWindow {
			return "Flapping", fmt.Sprintf("container %q restarted %d times, last exit code %d (%s) %s ago",
				cs.Name, cs.RestartCount, t.ExitCode, t.Reason, now.Sub(t.FinishedAt.Time).Round(time.Second)), true
		}
	}
	return "", "", false
}

// isNormalStartup reports waiting reasons that are expected while a healthy
// pod starts. Classify reports them only after stuckStartupAfter.
func isNormalStartup(reason string) bool {
	return reason == "ContainerCreating" || reason == "PodInitializing"
}

func restarts(p *corev1.Pod) int32 {
	var n int32
	for _, cs := range p.Status.ContainerStatuses {
		n += cs.RestartCount
	}
	return n
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
