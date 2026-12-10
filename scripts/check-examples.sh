#!/usr/bin/env bash
# Runs init and validate on the numbered examples with one CLI:
#   TF=tofu scripts/check-examples.sh
# The provider is built and served from a local mirror, so no network, registry
# or SmartOS node is needed.
set -euo pipefail

TF=${TF:-tofu}
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

platform=$(go env GOOS)_$(go env GOARCH)
go build -C "$root" -o "$work/provider" .
for host in registry.opentofu.org registry.terraform.io; do
  dir="$work/mirror/$host/kilt88/smartos/0.0.1/$platform"
  mkdir -p "$dir"
  cp "$work/provider" "$dir/terraform-provider-smartos_v0.0.1"
done
cat > "$work/cli.rc" <<RC
provider_installation {
  filesystem_mirror {
    path = "$work/mirror"
  }
}
RC
export TF_CLI_CONFIG_FILE="$work/cli.rc"
# For the variables that have no default.
export TF_VAR_environment=dev TF_VAR_state_passphrase=only-for-validation
export TF_VAR_db_password=x TF_VAR_api_token=x

# Work on a copy, to leave no .terraform directories behind.
cp -r "$root/examples" "$work/examples"

read -r product version < <("$TF" version | sed -nE '1s/^(OpenTofu|Terraform) v([0-9.]+).*/\1 \2/p')
newer() { [ "$(printf '%s\n' "$1" "$version" | sort -V | head -1)" = "$1" ]; }

cd "$root" # so that a mise shim finds mise.toml
for dir in "$work"/examples/[0-9]*/; do
  name=$(basename "$dir")
  # The highest version the example's files ask for.
  need=$(find "$dir" -maxdepth 1 -name "*.t*f*" | xargs cat | sed -nE 's/.*required_version *= *">= ([0-9.]+)".*/\1/p' | sort -V | tail -1)
  case "$name" in
    *-opentofu-*) [ "$product" = OpenTofu ] || { echo "skip  $name (OpenTofu only)"; continue; } ;;
    # Its .tofu file, which OpenTofu reads from 1.8, uses a 1.12 feature.
    07-*) [ "$product" = OpenTofu ] && newer 1.8 && need=1.12 ;;
  esac
  if [ -n "$need" ] && ! newer "$need"; then
    echo "skip  $name (needs $need)"
    continue
  fi
  if out=$("$TF" -chdir="$dir" init -input=false -no-color 2>&1 && "$TF" -chdir="$dir" validate -no-color 2>&1); then
    echo "ok    $name"
  else
    printf 'FAIL  %s\n%s\n' "$name" "$out"
    exit 1
  fi
done
