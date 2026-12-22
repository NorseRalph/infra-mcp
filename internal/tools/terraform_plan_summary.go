package tools

import (
	"context"
	"errors"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NorseRalph/infra-mcp/internal/terraform"
)

// PlanSummaryInput is the argument schema for terraform_plan_summary.
type PlanSummaryInput struct {
	PlanFile string `json:"plan_file" jsonschema:"path of a JSON plan (from terraform show -json), relative to the server's --plan-dir"`
	Limit    int    `json:"limit,omitempty" jsonschema:"max changes to return (default 50, max 200)"`
}

// RegisterTerraformPlanSummary adds the terraform_plan_summary tool. It can
// only read files inside root.
func RegisterTerraformPlanSummary(server *mcp.Server, root *os.Root) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "terraform_plan_summary",
		Description: "Summarise a Terraform plan JSON file: counts, and each resource to be created, updated, " +
			"replaced or deleted, destructive changes first, with the attributes that change and what forces " +
			"replacement. Returns attribute names only, never values. Read-only: never runs terraform.",
		Annotations: &mcp.ToolAnnotations{
			Title:          "Terraform plan summary",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  ptr(false),
		},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in PlanSummaryInput) (*mcp.CallToolResult, terraform.Summary, error) {
		if in.PlanFile == "" {
			return nil, terraform.Summary{}, errors.New("plan_file is required")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultLimit
		}
		if limit > maxLimit {
			limit = maxLimit
		}
		plan, err := terraform.ReadPlanFile(root, in.PlanFile)
		if err != nil {
			return nil, terraform.Summary{}, err
		}
		return nil, terraform.Summarize(plan, limit), nil
	})
}
