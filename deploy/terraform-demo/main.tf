# Demo Terraform config that produces a plan with every kind of change, using
# only local providers (no cloud account, no real credentials).
#
#   stage = 1  -> initial state
#   stage = 2  -> the change we want to review
#
# hack/demo-plan.sh applies stage 1, plans stage 2 and writes the plan as
# JSON to internal/terraform/testdata/demo-plan.json.

terraform {
  required_version = ">= 1.5"
  required_providers {
    random = { source = "hashicorp/random", version = "~> 3.6" }
    null   = { source = "hashicorp/null", version = "~> 3.2" }
    local  = { source = "hashicorp/local", version = "~> 2.5" }
  }
}

variable "stage" {
  type    = number
  default = 1
}

# Marked sensitive, so Terraform hides it in its own output. The JSON plan
# still contains it in plain text, which is why infra-mcp never returns values.
variable "db_password" {
  type      = string
  sensitive = true
  default   = "demo-not-a-real-secret"
}

# UPDATE in place: only `input` changes.
resource "terraform_data" "app_config" {
  input = { replicas = var.stage == 1 ? 2 : 3, image = "nginx:1.27-alpine" }
}

# REPLACE: changing `prefix` forces a new resource.
resource "random_pet" "app_name" {
  prefix = var.stage == 1 ? "demo" : "prod"
}

# DELETE in stage 2. Holds a sensitive value.
resource "local_sensitive_file" "db_creds" {
  count    = var.stage == 1 ? 1 : 0
  filename = "${path.module}/.out/db-creds.txt"
  content  = var.db_password
}

# CREATE in stage 2.
resource "null_resource" "cache_warmer" {
  count    = var.stage == 2 ? 1 : 0
  triggers = { app = random_pet.app_name.id }
}

# NO-OP: unchanged between stages.
resource "local_file" "readme" {
  filename = "${path.module}/.out/README.txt"
  content  = "managed by terraform"
}
