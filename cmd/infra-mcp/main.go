// Command infra-mcp is a read-only MCP server for infrastructure. It speaks
// MCP over stdio, so stdout is reserved for JSON-RPC: all logs go to stderr.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/NorseRalph/infra-mcp/internal/github"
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
	enableK8s := flag.Bool("k8s", true, "enable Kubernetes tools (needs a kubeconfig)")
	planDir := flag.String("plan-dir", "", "directory of Terraform JSON plans that terraform_plan_summary may read (tool disabled if empty)")
	githubRepos := flag.String("github-repos", "", "comma-separated owner/name repos that ci_failed_runs may read (tool disabled if empty); token from $GITHUB_TOKEN")
	githubAPI := flag.String("github-api", "https://api.github.com", "GitHub API base URL (change for GitHub Enterprise)")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	server := mcp.NewServer(&mcp.Implementation{Name: "infra-mcp", Version: version}, nil)

	if *enableK8s {
		cs, err := newClientset(*kubeconfig, *kubeContext)
		if err != nil {
			return fmt.Errorf("%w (use -k8s=false to run without Kubernetes tools)", err)
		}
		tools.RegisterK8sUnhealthyPods(server, cs)
	}

	// Opt-in: without --plan-dir the Terraform tool is not even registered,
	// so the server cannot read any file by default.
	if *planDir != "" {
		root, err := os.OpenRoot(*planDir)
		if err != nil {
			return fmt.Errorf("open --plan-dir: %w", err)
		}
		defer func() { _ = root.Close() }()
		tools.RegisterTerraformPlanSummary(server, root)
		slog.Info("terraform_plan_summary enabled", "plan_dir", *planDir)
	}

	// The token comes from the environment, never a flag: flags show up in
	// `ps` output and shell history.
	if *githubRepos != "" {
		token := os.Getenv("GITHUB_TOKEN")
		if token == "" {
			slog.Warn("GITHUB_TOKEN not set: public repo run lists work, job logs will not")
		}
		tools.RegisterCIFailedRuns(server, github.NewClient(*githubAPI, token), strings.Split(*githubRepos, ","))
		slog.Info("ci_failed_runs enabled", "repos", *githubRepos)
	}

	if !*enableK8s && *planDir == "" && *githubRepos == "" {
		return errors.New("no tools enabled: drop -k8s=false, or set --plan-dir or --github-repos")
	}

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
