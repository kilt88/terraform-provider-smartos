# Several zones of different brands from one map.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "zones" {
  description = "Zones to create, keyed by alias. host is the last part of the address."
  type = map(object({
    host   = number
    brand  = optional(string, "joyent")
    image  = optional(string, "base-64-lts@25.4.0")
    memory = optional(number, 512)
    quota  = optional(number, 10)
  }))

  default = {
    dns = { host = 104 }
    git = { host = 105, memory = 1024, quota = 20 }
    ci  = { host = 106, brand = "lx", image = "debian-12@20250407" }
  }

  validation {
    condition     = alltrue([for z in values(var.zones) : contains(["joyent", "lx"], z.brand)])
    error_message = "Each zone's brand must be joyent or lx."
  }

  validation {
    condition     = length(distinct([for z in values(var.zones) : z.host])) == length(var.zones)
    error_message = "Two zones have the same host number."
  }
}

locals {
  prefix     = split("/", var.network)[1]
  public_key = trimspace(file(pathexpand(var.ssh_public_key_file)))

  # LX images install root_authorized_keys; native ones need a user-script.
  native_metadata = {
    "user-script" = <<-EOT
      #!/bin/bash
      mkdir -p /root/.ssh
      mdata-get root_authorized_keys > /root/.ssh/authorized_keys
      chmod 600 /root/.ssh/authorized_keys
    EOT
  }
}

# One lookup per image, however many zones use it.
data "smartos_image" "this" {
  for_each = toset([for z in values(var.zones) : z.image])

  node_name = "gz1"
  name      = split("@", each.key)[0]
  version   = split("@", each.key)[1]
}

resource "smartos_machine" "zone" {
  for_each = var.zones

  node_name           = "gz1"
  alias               = each.key
  brand               = each.value.brand
  image_uuid          = data.smartos_image.this[each.value.image].id
  max_physical_memory = each.value.memory
  quota               = each.value.quota
  resolvers           = var.resolvers

  customer_metadata = merge(
    { "root_authorized_keys" = local.public_key },
    each.value.brand == "joyent" ? local.native_metadata : {},
  )

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = ["${cidrhost(var.network, each.value.host)}/${local.prefix}"]
    gateways  = [var.gateway]
  }]
}

# To adopt a zone that already exists, add it to var.zones and uncomment this.
# Check that the plan does not replace it before applying.
#
# import {
#   to = smartos_machine.zone["legacy"]
#   id = "gz1/0f4c7e2a-1b3d-4c5e-8f9a-0b1c2d3e4f5a"
# }

output "ips" {
  value = { for name, z in smartos_machine.zone : name => z.primary_ip }
}
