package tools

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NorseRalph/infra-mcp/internal/github"
)

func TestCIFailedRunsAllowlist(t *testing.T) {
	ctx := context.Background()
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	// Unreachable base URL: an allowed repo would fail on the network, so a
	// rejected repo must be rejected before any request is made.
	RegisterCIFailedRuns(server, github.NewClient("http://127.0.0.1:1", ""), []string{"NorseRalph/infra-mcp"})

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

	for _, repo := range []string{"someone/else", "norseralph", "a/b/c", "../x"} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "ci_failed_runs", Arguments: map[string]any{"repo": repo}})
		if err != nil || !res.IsError {
			t.Errorf("repo %q: want tool error, got err=%v res=%+v", repo, err, res)
		}
	}
}
