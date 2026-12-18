// Package tools wires read-only infrastructure queries into MCP tools.
package tools

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/client-go/kubernetes"

	"github.com/NorseRalph/infra-mcp/internal/k8s"
)

const (
	defaultLimit = 50
	maxLimit     = 200
)

// UnhealthyPodsInput is the tool's argument schema. The SDK derives the JSON
// Schema the model sees from these struct tags.
type UnhealthyPodsInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"namespace to inspect; empty means all namespaces"`
	Limit     int    `json:"limit,omitempty" jsonschema:"max pods to return (default 50, max 200)"`
}

// UnhealthyPodsOutput is returned as structured content (and as JSON text for
// clients that only read text).
type UnhealthyPodsOutput struct {
	Pods      []k8s.PodIssue `json:"pods"`
	Total     int            `json:"total" jsonschema:"number of unhealthy pods before truncation"`
	Truncated bool           `json:"truncated"`
}

// RegisterK8sUnhealthyPods adds the k8s_unhealthy_pods tool to server.
func RegisterK8sUnhealthyPods(server *mcp.Server, cs kubernetes.Interface) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "k8s_unhealthy_pods",
		Description: "List Kubernetes pods that are unhealthy (CrashLoopBackOff, ImagePullBackOff, " +
			"Unschedulable, Failed, NotReady, Flapping, stuck in ContainerCreating, non-zero exits) with the most specific reason. Read-only.",
		Annotations: &mcp.ToolAnnotations{
			Title:          "Unhealthy Kubernetes pods",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  ptr(false),
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in UnhealthyPodsInput) (*mcp.CallToolResult, UnhealthyPodsOutput, error) {
		limit := in.Limit
		if limit <= 0 {
			limit = defaultLimit
		}
		if limit > maxLimit {
			limit = maxLimit
		}

		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		pods, total, err := k8s.ListUnhealthyPods(ctx, cs, in.Namespace, limit, time.Now())
		if err != nil {
			// Returned errors become a tool result with isError=true, so the
			// model sees the failure and can react, instead of a protocol error.
			return nil, UnhealthyPodsOutput{}, err
		}
		if pods == nil {
			pods = []k8s.PodIssue{} // encode as [] not null
		}
		return nil, UnhealthyPodsOutput{Pods: pods, Total: total, Truncated: total > len(pods)}, nil
	})
}

func ptr[T any](v T) *T { return &v }
