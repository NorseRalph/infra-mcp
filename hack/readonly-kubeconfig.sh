#!/usr/bin/env bash
# Writes a kubeconfig that authenticates as the infra-mcp-reader
# ServiceAccount, using a short-lived token (default 8h).
#
# Usage: hack/readonly-kubeconfig.sh [admin-context] [output-file] [duration]
# Example: hack/readonly-kubeconfig.sh kind-infra-mcp ~/.kube/infra-mcp-readonly 8h
#
# The token is a secret: the output file is created with mode 600 and must
# never be committed. When it expires, run this script again.
set -euo pipefail

ADMIN_CONTEXT="${1:-kind-infra-mcp}"
OUT="${2:-$HOME/.kube/infra-mcp-readonly}"
DURATION="${3:-8h}"
NS=infra-mcp
SA=infra-mcp-reader

k() { kubectl --context "$ADMIN_CONTEXT" "$@"; }

# Cluster details come from the admin context, so the new kubeconfig points
# at the same API server and trusts the same CA.
CLUSTER=$(k config view --minify -o jsonpath='{.contexts[0].context.cluster}')
SERVER=$(k config view --minify -o jsonpath='{.clusters[0].cluster.server}')
CA_DATA=$(k config view --minify --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')

# TokenRequest API: a bound, expiring token. No long-lived Secret is created.
TOKEN=$(k -n "$NS" create token "$SA" --duration "$DURATION")

mkdir -p "$(dirname "$OUT")"
umask 077
cat > "$OUT" <<KUBECONFIG
apiVersion: v1
kind: Config
clusters:
  - name: ${CLUSTER}
    cluster:
      server: ${SERVER}
      certificate-authority-data: ${CA_DATA}
users:
  - name: ${SA}
    user:
      token: ${TOKEN}
contexts:
  - name: infra-mcp-readonly
    context:
      cluster: ${CLUSTER}
      user: ${SA}
current-context: infra-mcp-readonly
KUBECONFIG

echo "Wrote $OUT (context infra-mcp-readonly, token valid for $DURATION)" >&2
