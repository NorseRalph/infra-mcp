package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NorseRalph/infra-mcp/internal/github"
)

const (
	defaultRuns     = 3
	maxRuns         = 10
	defaultLogLines = 40
	maxLogLines     = 200
)

// CIFailedRunsInput is the argument schema for ci_failed_runs.
type CIFailedRunsInput struct {
	Repo     string `json:"repo" jsonschema:"owner/name; must be one of the repos the server was started with"`
	Branch   string `json:"branch,omitempty" jsonschema:"only runs on this branch"`
	Limit    int    `json:"limit,omitempty" jsonschema:"max failed runs (default 3, max 10)"`
	LogLines int    `json:"log_lines,omitempty" jsonschema:"log lines per failed job (default 40, max 200; 0 means default)"`
}

// CIFailedRunsOutput is the tool result.
type CIFailedRunsOutput struct {
	Repo string             `json:"repo"`
	Runs []github.FailedRun `json:"runs"`
}

// RegisterCIFailedRuns adds the ci_failed_runs tool, limited to allowedRepos.
func RegisterCIFailedRuns(server *mcp.Server, c *github.Client, allowedRepos []string) {
	allowed := map[string]bool{}
	for _, r := range allowedRepos {
		allowed[strings.ToLower(strings.TrimSpace(r))] = true
	}
	mcp.AddTool(server, &mcp.Tool{
		Name: "ci_failed_runs",
		Description: "List the most recent failed GitHub Actions runs for a repository: workflow, branch, commit, " +
			"failed jobs and steps, and the end of each failed job's log with credentials redacted. Read-only. " +
			"Allowed repos: " + strings.Join(allowedRepos, ", "),
		Annotations: &mcp.ToolAnnotations{
			Title:          "Failed CI runs (GitHub Actions)",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  ptr(true), // talks to an external service
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in CIFailedRunsInput) (*mcp.CallToolResult, CIFailedRunsOutput, error) {
		repo := strings.ToLower(strings.TrimSpace(in.Repo))
		owner, name, ok := strings.Cut(repo, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return nil, CIFailedRunsOutput{}, fmt.Errorf("repo must look like owner/name, got %q", in.Repo)
		}
		if !allowed[repo] {
			return nil, CIFailedRunsOutput{}, fmt.Errorf("repo %q is not in the allowlist (%s)", in.Repo, strings.Join(allowedRepos, ", "))
		}
		limit := clamp(in.Limit, defaultRuns, maxRuns)
		lines := clamp(in.LogLines, defaultLogLines, maxLogLines)

		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		runs, err := c.FailedRuns(ctx, owner, name, in.Branch, limit, lines)
		if err != nil {
			return nil, CIFailedRunsOutput{}, err
		}
		return nil, CIFailedRunsOutput{Repo: repo, Runs: runs}, nil
	})
}

func clamp(v, def, hi int) int {
	if v <= 0 {
		return def
	}
	if v > hi {
		return hi
	}
	return v
}
