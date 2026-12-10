# A module used for zones on two nodes.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

variable "nodes" {
  description = "Global zones, keyed by node name."
  type        = map(string)
  default = {
    gz1 = "gz1.example.com"
    gz2 = "gz2.example.com"
  }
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

variable "ssh_public_key_file" {
  type    = string
  default = "~/.ssh/id_ed25519.pub"
}

# One provider configuration reaches every node; node_name picks one.
provider "smartos" {
  hosts = var.nodes
}

locals {
  prefix = split("/", var.network.cidr)[1]

  # One web zone per node, numbered from .107 in order of node name.
  web = {
    for i, node in sort(keys(var.nodes)) : "web-${node}" => {
      node = node
      host = 107 + i
    }
  }
}

module "web" {
  source   = "../modules/smartos-zone"
  for_each = local.web

  name           = each.key
  node_name      = each.value.node
  address        = "${cidrhost(var.network.cidr, each.value.host)}/${local.prefix}"
  network        = var.network
  ssh_public_key = trimspace(file(pathexpand(var.ssh_public_key_file)))

  metadata = { role = "web" } # `mdata-get role` in the zone
}

output "web_ips" {
  value = { for name, zone in module.web : name => zone.ip }
}
