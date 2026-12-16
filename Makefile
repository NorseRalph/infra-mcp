CLUSTER := infra-mcp
CONTEXT := kind-$(CLUSTER)
BIN     := bin/infra-mcp

.PHONY: build test vet kind-up demo-up kind-down

build:
	go build -o $(BIN) ./cmd/infra-mcp

# Unit tests plus the in-memory MCP client<->server tests.
test:
	go test ./...

vet:
	go vet ./...

# No-op if the cluster already exists.
kind-up:
	@if kind get clusters | grep -qx '$(CLUSTER)'; then \
		echo "kind cluster $(CLUSTER) already exists"; \
	else \
		kind create cluster --name $(CLUSTER) --config deploy/kind/cluster.yaml; \
	fi

# Deliberately broken workloads in namespace "demo". Apply deploy/kind/fixed-demo.yaml to fix them.
demo-up:
	kubectl --context $(CONTEXT) apply -f deploy/kind/broken-demo.yaml

kind-down:
	kind delete cluster --name $(CLUSTER)
