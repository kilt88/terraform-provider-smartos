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
