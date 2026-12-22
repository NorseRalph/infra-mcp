#!/usr/bin/env bash
# Regenerates internal/terraform/testdata/demo-plan.json from
# deploy/terraform-demo. Needs terraform >= 1.5; no cloud credentials.
set -euo pipefail
cd "$(dirname "$0")/../deploy/terraform-demo"
export CHECKPOINT_DISABLE=1

rm -rf .terraform terraform.tfstate* .out plan.tfplan
terraform init -input=false >/dev/null
terraform apply -auto-approve -input=false -var stage=1 >/dev/null
terraform plan -input=false -var stage=2 -out=plan.tfplan >/dev/null
terraform show -json plan.tfplan | python3 -m json.tool > ../../internal/terraform/testdata/demo-plan.json
rm -rf .terraform terraform.tfstate* .out plan.tfplan
echo "wrote internal/terraform/testdata/demo-plan.json" >&2
