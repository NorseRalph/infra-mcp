package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NorseRalph/infra-mcp/internal/terraform"
)

func TestTerraformPlanSummaryOverMCP(t *testing.T) {
	ctx := context.Background()
	root, err := os.OpenRoot("../terraform/testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	RegisterTerraformPlanSummary(server, root)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "terraform_plan_summary",
		Arguments: map[string]any{"plan_file": "demo-plan.json"},
	})
	if err != nil || res.IsError {
		t.Fatalf("call failed: %v %+v", err, res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "demo-not-a-real-secret") {
		t.Fatal("sensitive value leaked through MCP result")
	}
	var out terraform.Summary
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Counts.Delete != 1 || out.Changes[0].Action != terraform.ActionDelete {
		t.Fatalf("unexpected summary: %s", b)
	}

	// A path outside the root is a tool error the model can see, not a crash.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "terraform_plan_summary",
		Arguments: map[string]any{"plan_file": "../../../go.mod"},
	})
	if err != nil || !res.IsError {
		t.Fatalf("escape should be a tool error, got err=%v res=%+v", err, res)
	}
}
