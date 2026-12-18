# infra-mcp

[![CI](https://github.com/NorseRalph/infra-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/NorseRalph/infra-mcp/actions/workflows/ci.yml)

![Demo: kubectl shows the broken demo pods, then Claude Code explains why each is unhealthy](docs/demo.gif)

The demo passes `--allowedTools mcp__infra-mcp__k8s_unhealthy_pods` because `claude -p` cannot show permission prompts; it pre-approves only that one read-only tool.

A read-only [Model Context Protocol](https://modelcontextprotocol.io) server in Go that lets an AI assistant inspect infrastructure. Milestone 1 ships one tool, `k8s_unhealthy_pods`, over stdio.

## Tools

| Tool | What it does | Writes? |
|---|---|---|
| `k8s_unhealthy_pods` | Lists pods that are CrashLoopBackOff, ImagePullBackOff, Unschedulable, Failed, NotReady (after a 1-minute startup grace), Flapping (Running now but restarted 3+ times in the last 10 minutes), stuck in ContainerCreating/PodInitializing for 5+ minutes (usually a missing ConfigMap, Secret or volume) or exited non-zero, with the most specific reason. Args: `namespace` (empty = all), `limit` (default 50, max 200). | No |

## Architecture

```mermaid
flowchart LR
  CC["Claude Code"] -->|"stdio, JSON-RPC"| MCP["infra-mcp"]
  MCP -->|"read-only ServiceAccount token"| API["Kubernetes API server"]
  RBAC["RBAC ClusterRole infra-mcp-reader<br/>get, list pods only"] -.->|"authorizes"| API
```

## Layout

```
infra-mcp/
├── cmd/infra-mcp/main.go          # flags, kubeconfig loading, stdio server
├── internal/k8s/pods.go           # pure read-only k8s logic + Classify()
├── internal/k8s/pods_test.go      # table tests with the fake clientset
├── internal/tools/k8s_unhealthy_pods.go       # MCP tool: schema, limits, timeout
├── internal/tools/k8s_unhealthy_pods_test.go  # MCP client<->server test in memory
├── deploy/kind/cluster.yaml       # local kind cluster
├── deploy/kind/broken-demo.yaml   # 1 healthy + 4 deliberately broken deployments
├── deploy/rbac/readonly.yaml      # ServiceAccount + ClusterRole: get/list pods only
├── hack/readonly-kubeconfig.sh    # short-lived kubeconfig for that ServiceAccount
├── deploy/kind/fixed-demo.yaml    # same deployments with the failures fixed
├── Makefile
└── go.mod
```

## Prerequisites

Go 1.26+ (required by client-go v0.37), Docker, [kind](https://kind.sigs.k8s.io), kubectl, Claude Code.

## Run it

```bash
make test                      # unit + MCP protocol tests
make build                     # -> bin/infra-mcp
make kind-up                   # kind cluster "infra-mcp", context kind-infra-mcp
make demo-up                   # broken workloads in namespace "demo"
kubectl --context kind-infra-mcp -n demo get pods -w   # wait ~1 min for failures to show
```

Connect it to Claude Code (options go before the name; everything after `--` is the server command):

```bash
claude mcp add --scope local infra-mcp -- "$(pwd)/bin/infra-mcp" --context kind-infra-mcp
claude mcp list                # should show: infra-mcp ... ✔ Connected
claude                         # then ask: "Which pods are unhealthy in the demo namespace, and why?"
```

Expected: 4 pods (`api-crashloop` CrashLoopBackOff, `worker-badimage` ImagePullBackOff/ErrImagePull, `cache-toobig` Unschedulable, `frontend-notready` NotReady). `web-ok` must not appear.

To see the fixes, apply the fixed manifest and ask again; the tool should report no unhealthy pods. Apply the broken manifest to break them again:

```bash
kubectl --context kind-infra-mcp apply -f deploy/kind/fixed-demo.yaml    # fix
kubectl --context kind-infra-mcp apply -f deploy/kind/broken-demo.yaml   # break again
```

Smoke test without Claude (raw JSON-RPC over stdio):

```bash
printf '%s\n' \
 '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' \
 '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
 '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"k8s_unhealthy_pods","arguments":{"namespace":"demo"}}}' \
 | (cat; sleep 2) | ./bin/infra-mcp --context kind-infra-mcp
```

Tear down: `make kind-down`, then `claude mcp remove infra-mcp`.

## Run it read-only (recommended)

By default the server uses your current kubeconfig, which on kind is cluster-admin. To make "read-only" enforced by Kubernetes rather than promised by the code, run it as a ServiceAccount that can only `get` and `list` pods:

```bash
kubectl --context kind-infra-mcp apply -f deploy/rbac/readonly.yaml
hack/readonly-kubeconfig.sh kind-infra-mcp ~/.kube/infra-mcp-readonly 8h

# Prove it: reads work, writes are refused with 403 Forbidden
KUBECONFIG=~/.kube/infra-mcp-readonly kubectl get pods -A
KUBECONFIG=~/.kube/infra-mcp-readonly kubectl -n demo delete pod --all

claude mcp remove infra-mcp
claude mcp add --scope local infra-mcp -- "$(pwd)/bin/infra-mcp" --kubeconfig "$HOME/.kube/infra-mcp-readonly"
```

The token expires (8h by default) and lives only in `~/.kube/infra-mcp-readonly` (mode 600), never in the repo. Re-run the script when it expires.

## Safety

- Enforcement is RBAC, not code: `deploy/rbac/readonly.yaml` grants `get`/`list` on pods only. `readOnlyHint: true` on the tool is just a hint to the client.
- Tokens are short-lived (TokenRequest API), not long-lived ServiceAccount secrets.
- An agent that also has a shell (for example Claude Code in auto mode) can still use *your* admin kubeconfig directly. RBAC protects the MCP path; keep auto mode away from clusters that matter.
- Free-text messages are truncated to 300 characters and results are capped at 200 pods.
- stdout carries the protocol, so all logs go to stderr.
