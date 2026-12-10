# A native zone that accepts the given SSH key. Used by examples 05, 06 and 10.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

locals {
  # Runs at every boot.
  user_script = <<-EOT
    #!/bin/bash
    mkdir -p /root/.ssh
    mdata-get root_authorized_keys > /root/.ssh/authorized_keys
    chmod 600 /root/.ssh/authorized_keys
    ${var.setup_script}
  EOT
}

data "smartos_image" "this" {
  node_name = var.node_name
  name      = var.image.name
  version   = var.image.version
}

resource "smartos_machine" "this" {
  node_name           = var.node_name
  alias               = var.name
  brand               = "joyent"
  image_uuid          = data.smartos_image.this.id
  max_physical_memory = var.memory
  quota               = var.quota
  resolvers           = var.resolvers

  customer_metadata = merge(var.metadata, {
    "root_authorized_keys" = var.ssh_public_key
    "user-script"          = local.user_script
  })

  nics = [{
    interface = "net0"
    nic_tag   = var.network.nic_tag
    vlan_id   = var.network.vlan_id
    ips       = [var.address]
    gateways  = [var.network.gateway]
  }]

  lifecycle {
    precondition {
      condition     = cidrhost(var.address, 0) == cidrhost("${var.network.gateway}/${split("/", var.address)[1]}", 0)
      error_message = "The gateway ${var.network.gateway} is not on the network of ${var.address}."
    }
  }
}
