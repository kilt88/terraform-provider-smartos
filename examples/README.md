# Examples

Complete configurations, from one zone to a fleet. Each adds a few ideas to the
one before. 01 to 06 are the same for OpenTofu and Terraform (`tofu` and
`terraform` are interchangeable); the rest use features only OpenTofu has.

| Example | What it adds | OpenTofu | Terraform |
|---|---|---|---|
| [01-first-zone](01-first-zone) | Provider, image lookup, one native zone | ≥ 1.6 | ≥ 1.5 |
| [02-ssh-and-provisioning](02-ssh-and-provisioning) | Variables, SSH key and `user-script`, `remote-exec`, a jump host | ≥ 1.6 | ≥ 1.5 |
| [03-bhyve-vm](03-bhyve-vm) | A bhyve VM with a data disk that can grow | ≥ 1.6 | ≥ 1.5 |
| [04-many-zones](04-many-zones) | `for_each`, native and LX zones from one map, validation, `import` | ≥ 1.6 | ≥ 1.5 |
| [05-module](05-module) | A [reusable module](modules/smartos-zone), several nodes, preconditions | ≥ 1.6 | ≥ 1.5 |
| [06-web-stack](06-web-stack) | Load balancer and web zones, templates, updating one zone when others change | ≥ 1.6 | ≥ 1.5 |
| [07-both-clis](07-both-clis) | `.tofu` files: OpenTofu features in a directory Terraform can use too | ≥ 1.12 | ≥ 1.5 |
| [08-opentofu-state-encryption](08-opentofu-state-encryption) | Encrypted state and plans | ≥ 1.8 | no |
| [09-opentofu-many-nodes](09-opentofu-many-nodes) | A provider per node with `for_each`, `-exclude` | ≥ 1.9 | no |
| [10-opentofu-fleet](10-opentofu-fleet) | All of it: dev and prod, variables in the backend and module source, `enabled` | ≥ 1.12 | no |

The guides walk through them:
[Examples](../docs/guides/examples.md) and
[OpenTofu-only features](../docs/guides/opentofu.md).

`provider/`, `resources/` and `data-sources/` hold the snippets in the
reference documentation.

## Running one

1. Add the node's host key: `ssh-keyscan gz1.example.com >> ~/.ssh/known_hosts`.
   The provider logs in to the global zone as root with the keys in your
   ssh-agent, or the key in `$SMARTOS_PRIVATE_KEY`.
2. Set the node and network: edit `main.tf` in 01; in the others, put the
   variables in a `terraform.tfvars` file. For 02, 03, 04 and 06, for example:

   ```hcl
   node_address = "192.168.1.10"
   nic_tag      = "external"
   network      = "192.168.1.0/24" # check that the addresses used are free
   gateway      = "192.168.1.1"
   ```
3. Run it:

   ```sh
   cd 01-first-zone
   tofu init
   tofu plan
   tofu apply
   tofu destroy
   ```

The provider has no published release yet, so `init` cannot download it. Until
then, build it and install it where both CLIs look for local providers:

```sh
version=0.0.1 platform=$(go env GOOS)_$(go env GOARCH)
for host in registry.opentofu.org registry.terraform.io; do
  dir=~/.terraform.d/plugins/$host/kilt88/smartos/$version/$platform
  mkdir -p "$dir"
  go build -o "$dir/terraform-provider-smartos_v$version" ..
done
```

`make test-examples` checks them all without a SmartOS node.
