---
page_title: "OpenTofu-only features"
description: |-
  State encryption, a provider per node, optional resources and other features of OpenTofu that Terraform does not have, used with SmartOS.
---

# OpenTofu-only features

The provider works the same in OpenTofu and Terraform, but the OpenTofu language has features Terraform lacks. These are the ones useful with SmartOS, with the version each needs. Checked against OpenTofu 1.13 and Terraform 1.17.

| Feature | OpenTofu | Use here | Example |
|---|---|---|---|
| State and plan encryption | 1.7 (1.8 with variables) | VNC passwords and metadata are in the state in plain text | 8, 10 |
| `.tofu` files | 1.8 | Use OpenTofu features without breaking Terraform | 7 |
| Variables in `backend` and module `source` | 1.8 | A state file per environment; try out a module version | 10 |
| `for_each` in `provider` blocks | 1.9 | Nodes with their own user, port or key | 9, 10 |
| `-exclude` | 1.9 | Keep working while a node is down | 9 |
| `enabled` in `lifecycle` | 1.11 | An optional zone, without `[0]` everywhere | 10 |
| Variables in `prevent_destroy` | 1.12 | Protect production but not development | 7, 10 |

Examples 1 to 6, for both CLIs, are in the [Examples](examples.md) guide. All the files are in [examples/](https://github.com/kilt88/terraform-provider-smartos/tree/trunk/examples).

## 7. One directory for both CLIs

OpenTofu reads `database.tofu` in place of `database.tf`, and Terraform ignores `.tofu` files. The rest of the configuration is shared. Here Terraform has to hard-code the protection against destroying the zone, while OpenTofu makes it a variable: `tofu destroy -var protect=false`.

`database.tf`:

```terraform
# Read by Terraform, and by OpenTofu before 1.8.
resource "smartos_machine" "database" {
  node_name           = local.database.node_name
  alias               = local.database.alias
  brand               = local.database.brand
  image_uuid          = local.database.image_uuid
  max_physical_memory = local.database.max_physical_memory
  quota               = local.database.quota
  nics                = local.database.nics

  lifecycle {
    # Terraform accepts only true or false here. To destroy the zone, edit it.
    prevent_destroy = true
  }
}
```

`database.tofu`:

```terraform
# Read by OpenTofu, in place of database.tf.
variable "protect" {
  description = "Refuse to destroy the database."
  type        = bool
  default     = true
}

resource "smartos_machine" "database" {
  node_name           = local.database.node_name
  alias               = local.database.alias
  brand               = local.database.brand
  image_uuid          = local.database.image_uuid
  max_physical_memory = local.database.max_physical_memory
  quota               = local.database.quota
  nics                = local.database.nics

  lifecycle {
    # OpenTofu 1.12: to destroy the zone, pass -var protect=false.
    prevent_destroy = var.protect
  }
}
```

`main.tf`, for both:

```terraform
# One directory for both CLIs. OpenTofu reads database.tofu in place of
# database.tf; Terraform does not read .tofu files at all.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "node_address" {
  type    = string
  default = "gz1.example.com"
}

variable "nic_tag" {
  type    = string
  default = "external"
}

variable "address" {
  type    = string
  default = "10.0.10.114/24"
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

locals {
  database = {
    node_name           = "gz1"
    alias               = "database"
    brand               = "joyent"
    image_uuid          = data.smartos_image.base.id
    max_physical_memory = 1024
    quota               = 20
    nics = [{
      interface = "net0"
      nic_tag   = var.nic_tag
      ips       = [var.address]
      gateways  = [var.gateway]
    }]
  }
}

output "ip" {
  value = smartos_machine.database.primary_ip
}
```

The examples below have only `.tofu` files, so Terraform reports "No configuration files" instead of running half of one.

## 8. Encrypted state

`sensitive` only hides a value in the CLI's output. In the state file it is plain text, as are `vnc_password` and `customer_metadata`. With encryption, neither the state nor saved plans can be read without the passphrase:

```shell
export TF_VAR_state_passphrase='a long passphrase'
tofu init
tofu apply
```

```terraform
# Encrypted state and plan files. A VM's customer_metadata, VNC password and
# everything else in the state would otherwise be readable in plain text.
terraform {
  required_version = ">= 1.8"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }

  encryption {
    key_provider "pbkdf2" "passphrase" {
      passphrase = var.state_passphrase
    }

    method "aes_gcm" "default" {
      keys = key_provider.pbkdf2.passphrase
    }

    state {
      method   = method.aes_gcm.default
      enforced = true # refuse to write it unencrypted
    }

    plan {
      method   = method.aes_gcm.default
      enforced = true
    }
  }
}

# Set it with TF_VAR_state_passphrase rather than in a file. Without it the
# state cannot be read, so keep a copy somewhere safe.
variable "state_passphrase" {
  type      = string
  sensitive = true

  validation {
    condition     = length(var.state_passphrase) >= 16
    error_message = "The passphrase must be at least 16 characters long."
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "node_address" {
  type    = string
  default = "gz1.example.com"
}

variable "nic_tag" {
  type    = string
  default = "external"
}

variable "address" {
  type    = string
  default = "10.0.10.115/24"
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

# Hidden in the CLI's output, but stored in the state.
variable "api_token" {
  type      = string
  sensitive = true
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "app" {
  node_name           = "gz1"
  alias               = "app"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = 512
  quota               = 10

  # `mdata-get api_token` in the zone.
  customer_metadata = { api_token = var.api_token }

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = [var.address]
    gateways  = [var.gateway]
  }]
}
```

~> **Losing the passphrase loses the state.** The zones keep running, but have to be imported again.

A wrong passphrase is reported, confusingly, as `Error acquiring the state lock`, with `decryption failed` further down. Nothing is locked: check the passphrase.

This protects the state, not the zone: anyone with root in the global zone can still read its metadata. To encrypt a state that already exists, see [Encrypting existing state](https://opentofu.org/docs/language/state/encryption/).

## 9. A provider for each node

A single `provider` block uses the same user and key for all its hosts. With `for_each` there is one per node, each with its own:

```terraform
# A provider configuration for each node, so that nodes can have their own
# user, port and key. With a single `provider` block, all nodes share them.
terraform {
  required_version = ">= 1.9"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

variable "nodes" {
  description = "Nodes by name. To retire one, set active = false and apply, then delete it: OpenTofu needs its provider configuration to destroy its zones."
  type = map(object({
    address          = string
    host             = number # last part of the zone's address
    user             = optional(string, "root")
    private_key_file = optional(string) # e.g. "~/.ssh/gz2_ed25519"; default: ssh-agent
    active           = optional(bool, true)
  }))

  default = {
    gz1 = { address = "gz1.example.com", host = 116 }
    gz2 = { address = "gz2.example.com:2222", host = 117 }
  }
}

variable "network" {
  type    = string
  default = "10.0.10.0/24"
}

variable "nic_tag" {
  type    = string
  default = "external"
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

provider "smartos" {
  alias    = "node"
  for_each = var.nodes

  hosts       = { (each.key) = each.value.address }
  user        = each.value.user
  private_key = each.value.private_key_file == null ? null : file(pathexpand(each.value.private_key_file))
}

locals {
  active = { for name, node in var.nodes : name => node if node.active }
}

data "smartos_image" "base" {
  for_each = local.active
  provider = smartos.node[each.key]

  node_name = each.key
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "web" {
  for_each = local.active
  provider = smartos.node[each.key]

  node_name           = each.key
  alias               = "web-${each.key}"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base[each.key].id
  max_physical_memory = 512
  quota               = 10

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = ["${cidrhost(var.network, each.value.host)}/${split("/", var.network)[1]}"]
    gateways  = [var.gateway]
  }]
}

output "ips" {
  value = { for name, zone in smartos_machine.web : name => zone.primary_ip }
}
```

**While a node is down**, plans fail because its zones cannot be read. Leave it out with `-exclude`. Name the image lookup, which also contacts the node: whatever depends on it, here the zone, is left out too.

```shell
tofu apply -exclude='data.smartos_image.base["gz2"]'
```

**To retire a node**, set `active = false` and apply, which destroys its zones, then delete its entry. Deleting the entry first would also delete the provider configuration OpenTofu needs to destroy them.

## 10. A fleet

Everything together: dev and prod from one configuration, with the state of each encrypted in its own file. Production zones are larger, and its database cannot be destroyed by mistake.

```shell
export TF_VAR_state_passphrase='a long passphrase' TF_VAR_db_password='...'

export TF_VAR_environment=dev TF_DATA_DIR=.terraform-dev
tofu init
tofu apply -var monitoring=true

export TF_VAR_environment=prod TF_DATA_DIR=.terraform-prod
tofu init
tofu apply
```

Set `TF_VAR_environment` and `TF_DATA_DIR` together. The data directory remembers which state file is in use, so sharing one between environments makes OpenTofu report that the backend configuration changed. Answer that by fixing the variables, not by migrating the state.

```terraform
# Two environments on several nodes, from one configuration: encrypted state
# per environment, a provider per node, optional and protected zones.
terraform {
  required_version = ">= 1.12"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }

  # Variables in a backend: each environment has its own state. The same works
  # for remote backends, such as s3.
  backend "local" {
    path = "${var.environment}.tfstate"
  }

  encryption {
    key_provider "pbkdf2" "passphrase" {
      passphrase = var.state_passphrase
    }

    method "aes_gcm" "default" {
      keys = key_provider.pbkdf2.passphrase
    }

    state {
      method   = method.aes_gcm.default
      enforced = true
    }

    plan {
      method   = method.aes_gcm.default
      enforced = true
    }
  }
}

provider "smartos" {
  alias    = "node"
  for_each = var.nodes

  hosts = { (each.key) = each.value.address }
  user  = each.value.user
}

locals {
  prod       = var.environment == "prod"
  prefix     = split("/", var.network.cidr)[1]
  public_key = trimspace(file(pathexpand(var.ssh_public_key_file)))
  active     = { for name, node in var.nodes : name => node if node.active }

  # dev uses hosts .118 up, prod .124 up: the first for the database, the
  # second for monitoring, the rest for the web zones.
  base = local.prod ? 124 : 118
  web  = { for i, name in sort(keys(local.active)) : name => local.base + 2 + i }
}

# One web zone per active node.
module "web" {
  # A variable in a module source, for example to try a branch of the module:
  # -var module_source="git::https://example.com/zone.git?ref=new"
  source    = var.module_source
  for_each  = local.web
  providers = { smartos = smartos.node[each.key] }

  name           = "${var.environment}-web-${each.key}"
  node_name      = each.key
  address        = "${cidrhost(var.network.cidr, each.value)}/${local.prefix}"
  network        = var.network
  ssh_public_key = local.public_key
  memory         = local.prod ? 1024 : 512
}

# Only where monitoring is wanted. Unlike count, `enabled` adds no index: it
# is module.monitor, not module.monitor[0].
module "monitor" {
  source    = var.module_source
  providers = { smartos = smartos.node[var.primary_node] }

  name           = "${var.environment}-monitor"
  node_name      = var.primary_node
  address        = "${cidrhost(var.network.cidr, local.base + 1)}/${local.prefix}"
  network        = var.network
  ssh_public_key = local.public_key
  metadata       = { targets = join(" ", [for w in module.web : w.ip]) }

  lifecycle {
    enabled = var.monitoring
  }
}

data "smartos_image" "base" {
  provider = smartos.node[var.primary_node]

  node_name = var.primary_node
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "database" {
  provider = smartos.node[var.primary_node]

  node_name           = var.primary_node
  alias               = "${var.environment}-database"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = local.prod ? 2048 : 512
  quota               = local.prod ? 100 : 10

  # `mdata-get db_password` in the zone.
  customer_metadata = { db_password = var.db_password }

  nics = [{
    interface = "net0"
    nic_tag   = var.network.nic_tag
    vlan_id   = var.network.vlan_id
    ips       = ["${cidrhost(var.network.cidr, local.base)}/${local.prefix}"]
    gateways  = [var.network.gateway]
  }]

  lifecycle {
    # Changing the image would replace the zone and lose its data.
    ignore_changes  = [image_uuid]
    prevent_destroy = local.prod
  }
}

output "zones" {
  value = merge(
    { database = smartos_machine.database.primary_ip },
    { for name, w in module.web : "web-${name}" => w.ip },
    var.monitoring ? { monitor = module.monitor.ip } : {},
  )
}
```

Its variables:

```terraform
variable "environment" {
  description = "dev or prod. Set TF_DATA_DIR too, to keep their states apart."
  type        = string

  validation {
    condition     = contains(["dev", "prod"], var.environment)
    error_message = "The environment must be dev or prod."
  }
}

variable "nodes" {
  description = "Nodes by name. To retire one, set active = false and apply before deleting it."
  type = map(object({
    address = string
    user    = optional(string, "root")
    active  = optional(bool, true)
  }))
  default = {
    gz1 = { address = "gz1.example.com" }
    gz2 = { address = "gz2.example.com" }
  }
}

variable "primary_node" {
  description = "Node for the database and monitoring."
  type        = string
  default     = "gz1"
}

variable "network" {
  type = object({
    cidr    = string
    nic_tag = string
    gateway = string
    vlan_id = optional(number)
  })
  default = {
    cidr    = "10.0.10.0/24"
    nic_tag = "external"
    gateway = "10.0.10.1"
  }
}

variable "monitoring" {
  type    = bool
  default = false
}

variable "module_source" {
  type    = string
  default = "../modules/smartos-zone"
}

variable "ssh_public_key_file" {
  type    = string
  default = "~/.ssh/id_ed25519.pub"
}

# Set these with TF_VAR_state_passphrase and TF_VAR_db_password.
variable "state_passphrase" {
  type      = string
  sensitive = true
}

variable "db_password" {
  type      = string
  sensitive = true
}
```
