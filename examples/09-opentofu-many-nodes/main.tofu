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
