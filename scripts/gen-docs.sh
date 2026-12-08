#!/usr/bin/env bash
# Generates docs/ with tfplugindocs from the schema OpenTofu reports, so no
# Terraform binary is needed. Set TF=terraform to use Terraform instead.
set -euo pipefail

TF=${TF:-tofu}
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

go build -o "$work/terraform-provider-smartos" "$root"

cat > "$work/cli.rc" <<RC
provider_installation {
  dev_overrides {
    "kilt88/smartos" = "$work"
  }
  direct {}
}
RC
cat > "$work/main.tf" <<'TF'
terraform {
  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}
TF

# The schema is keyed by the full source address, whose host differs between
# OpenTofu and Terraform. tfplugindocs only finds a bare short name (or a
# hashicorp/ address), so re-key it as "smartos".
# Run from the repository (with -chdir) so a mise shim finds mise.toml.
(cd "$root" && TF_CLI_CONFIG_FILE="$work/cli.rc" "$TF" -chdir="$work" providers schema -json) |
  jq '.provider_schemas |= with_entries(select(.key | endswith("/kilt88/smartos")) | .key = "smartos")' \
  > "$work/schema.json"

cd "$root"
go tool tfplugindocs generate \
  --provider-name smartos \
  --rendered-provider-name SmartOS \
  --providers-schema "$work/schema.json"
