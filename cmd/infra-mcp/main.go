// Command infra-mcp is a read-only MCP server for infrastructure. It speaks
// MCP over stdio, so stdout is reserved for JSON-RPC: all logs go to stderr.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/NorseRalph/infra-mcp/internal/tools"
)

// version is overridden at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("infra-mcp exited", "err", err)
		os.Exit(1)
	}
}

func run() error {
	kubeconfig := flag.String("kubeconfig", "", "path to kubeconfig (default: $KUBECONFIG or ~/.kube/config)")
	kubeContext := flag.String("context", "", "kubeconfig context to use (default: current-context)")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	cs, err := newClientset(*kubeconfig, *kubeContext)
	if err != nil {
		return err
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "infra-mcp", Version: version}, nil)
	tools.RegisterK8sUnhealthyPods(server, cs)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	slog.Info("infra-mcp starting on stdio", "version", version)
	return server.Run(ctx, &mcp.StdioTransport{})
}

// newClientset uses the standard kubeconfig loading rules, the same ones
// kubectl uses, so the server sees exactly what `kubectl` sees.
func newClientset(path, kubeContext string) (*kubernetes.Clientset, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path != "" {
		rules.ExplicitPath = path
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: kubeContext}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	cfg.UserAgent = "infra-mcp/" + version
	return kubernetes.NewForConfig(cfg)
}
