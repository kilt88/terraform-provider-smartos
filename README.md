# SmartOS provider for OpenTofu and Terraform

Manages zones and HVMs on standalone [SmartOS](https://smartos.org) nodes by
running `vmadm` and `imgadm` over SSH in each node's global zone. No Triton
head node is needed.

It works with **OpenTofu ≥ 1.6** and **Terraform ≥ 1.5**: it uses plugin
protocol 6 and only features both CLIs share, and CI runs the full test
suite under each.

This is a fork of
[CoolpeopleNetworks/terraform-provider-smartos](https://github.com/CoolpeopleNetworks/terraform-provider-smartos)
(itself the successor of john-terrell/terraform-provider-smartos), ported to
the Terraform plugin framework.

## Installing

Releases are published on
[GitHub](https://github.com/kilt88/terraform-provider-smartos/releases)
only, not in the Terraform or OpenTofu registry. Download the zip for your
platform and put it, still zipped, in a local mirror folder. Terraform and
OpenTofu each look up `kilt88/smartos` under their own registry's name, so use
the folder for the CLI you run (or both):

```sh
v=0.1.0 platform=linux_amd64   # darwin_arm64, freebsd_amd64, solaris_amd64 (SmartOS), ...
zip=terraform-provider-smartos_${v}_${platform}.zip
curl -LO https://github.com/kilt88/terraform-provider-smartos/releases/download/v$v/$zip
for r in registry.terraform.io registry.opentofu.org; do
  mkdir -p ~/.terraform.d/plugins/$r/kilt88/smartos
  cp $zip ~/.terraform.d/plugins/$r/kilt88/smartos/
done
```

On Windows the folder is `%APPDATA%\terraform.d\plugins`. Then
`tofu init` or `terraform init` installs it from there. It reports the
provider as "unauthenticated" because releases are not GPG-signed: check the
download against the release's `SHA256SUMS` file instead. If your CLI
configuration has a `provider_installation` block, add a `filesystem_mirror`
for that folder to it, because the default search then no longer applies.

The lock file records the hash only for the platform you installed. If the
same configuration is used on other platforms, put those zips in the mirror
too and run `tofu providers lock -fs-mirror=$HOME/.terraform.d/plugins
-platform=linux_amd64 -platform=darwin_arm64` (and so on).

OpenTofu and Terraform write the provider into the lock file under different
names (`registry.opentofu.org/kilt88/smartos` and
`registry.terraform.io/kilt88/smartos`). If both run `init` in the same
folder, each replaces the other's entry, and the other CLI then stops with
"no version is selected" until it runs `init -upgrade`. Use one CLI per
folder, or run `init -upgrade` after switching.

## Usage

```hcl
terraform {
  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = "gz1.example.com" }
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "web" {
  node_name  = "gz1"
  alias      = "web"
  brand      = "joyent"
  image_uuid = data.smartos_image.base.id
  quota      = 20

  nics = [{
    interface = "net0"
    nic_tag   = "external"
    ips       = ["10.0.222.222/16"]
    gateways  = ["10.0.0.1"]
  }]
}
```

Host keys are verified against `~/.ssh/known_hosts`. Add each node first:
`ssh-keyscan gz1.example.com >> ~/.ssh/known_hosts`. Authentication uses an
ssh-agent when `SSH_AUTH_SOCK` is set, and `private_key` or `password` when
given. Every provider argument also has a `SMARTOS_*` environment variable.

### HVMs on a nested SmartOS node

If the SmartOS node is itself a VM (under QEMU/KVM, VMware, VirtualBox,
Hyper-V and so on), most current `bhyve` and `kvm` guests fail to boot:
Ubuntu 24.04, Debian 13, Rocky Linux 10 and Oracle Linux 10 hang before the
network comes up, and images that boot with UEFI (such as the NoCloud
images for Alpine and Talos) stop in firmware.
Provisioners then time out. Only Debian 12 has been seen to boot nested.
Bare-metal nodes and zones (including `lx`) are not affected. The provider
warns at plan time when it is about to create an HVM on a node whose SMBIOS
names a hypervisor. See
[Nested virtualization](docs/resources/machine.md#nested-virtualization) and
[Tested images](docs/resources/machine.md#tested-images).

See [docs/](docs/) for every argument. [examples/](examples/) has ten complete
configurations, from one zone to a multi-node fleet, explained in two guides:
[Examples](docs/guides/examples.md) for both CLIs, and
[OpenTofu-only features](docs/guides/opentofu.md), such as encrypted state and
a provider per node. Attribute names follow the PROPERTIES section of
[vmadm(8)](https://smartos.org/man/8/vmadm).

Each release also has `terraform-provider-smartos_<version>_docs.zip`, with
this README, `docs/` and `examples/`, to read offline.

## Upgrading from the CoolpeopleNetworks provider

- Source address: `kilt88/smartos`. Move existing state with
  `tofu state replace-provider <old source> kilt88/smartos`.
- `nics` and `disks` are attributes: write `nics = [{ ... }]`, not `nics { ... }`.
- Host keys are now checked. Add your nodes to `known_hosts`, or set
  `insecure_ignore_host_key = true` for throwaway hosts.
- `user` defaults to `root`, and an ssh-agent is no longer required.
- Provisioners get no default connection: add
  `connection { host = self.primary_ip }`.
- Refresh now reads the VM back, so changes made outside Terraform appear in
  plans, and VMs deleted outside Terraform are planned for re-creation.
- Existing VMs can be imported: `tofu import smartos_machine.web gz1/<uuid>`.

## Development

Tools are pinned in `mise.toml` (`mise install`).

```sh
make test        # unit tests, then provider tests under OpenTofu and Terraform
make test-tofu   # provider tests under OpenTofu only
make test-examples   # init and validate examples/ under both
make lint
make docs        # regenerate docs/ from the schema OpenTofu reports
```

The provider tests run real `tofu`/`terraform` plans and applies against an
in-memory SmartOS (`internal/smartos/smartostest`), so they need no SmartOS
host.

Acceptance tests create real zones, lx zones and bhyve VMs on a SmartOS node
and check create, update, import, drift and destroy:

```sh
export SMARTOS_ACC_HOST=127.0.0.1:2222
export SMARTOS_ACC_PRIVATE_KEY_FILE=~/.ssh/smartos_test
export SMARTOS_ACC_KNOWN_HOSTS_FILE=~/.ssh/known_hosts
make testacc             # under OpenTofu; make testacc-terraform for Terraform
```

They need a test network with free addresses (`SMARTOS_ACC_NETWORK`,
`SMARTOS_ACC_GATEWAY`, `SMARTOS_ACC_FIRST_IP`, `SMARTOS_ACC_LAST_IP`, and
`SMARTOS_ACC_NIC_TAG` and `SMARTOS_ACC_VLAN_ID` if it is not untagged on
admin) and, for bhyve, hardware virtualization. The tests only change VMs they
create themselves (aliased `tf-acc-*`), so a node running other VMs can be
used. Every setting is listed in `internal/provider/acc_test.go`.
A SmartOS VM under QEMU/KVM works as the node. Its HVMs then run nested,
so the VMs the bhyve tests create may never finish booting (see above). The
tests still pass, because they only check what vmadm reports and never log
into the guest.

To try a local build, point the CLI at it with `dev_overrides` in
`~/.tofurc` (or `~/.terraformrc`):

```hcl
provider_installation {
  dev_overrides {
    "kilt88/smartos" = "/path/to/terraform-provider-smartos"
  }
  direct {}
}
```

## License

MPL-2.0, as upstream.
