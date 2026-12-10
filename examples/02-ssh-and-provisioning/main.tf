# A zone you can log in to, with nginx installed by a provisioner.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

locals {
  prefix = split("/", var.network)[1]
  ip     = cidrhost(var.network, 102)
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "web" {
  node_name           = "gz1"
  alias               = "web"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = 512
  quota               = 10
  resolvers           = var.resolvers

  customer_metadata = {
    "root_authorized_keys" = trimspace(file(pathexpand(var.ssh_public_key_file)))

    # Native images do not install root_authorized_keys by themselves. The
    # user-script runs at every boot, so it must be safe to repeat.
    "user-script" = <<-EOT
      #!/bin/bash
      mkdir -p /root/.ssh
      mdata-get root_authorized_keys > /root/.ssh/authorized_keys
      chmod 700 /root/.ssh
      chmod 600 /root/.ssh/authorized_keys
    EOT
  }

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = ["${local.ip}/${local.prefix}"]
    gateways  = [var.gateway]
  }]

  # Provisioners need to be told the host: the provider cannot set a default.
  connection {
    host         = self.primary_ip
    user         = "root"
    private_key  = file(pathexpand(var.ssh_private_key_file))
    bastion_host = var.bastion_host
    bastion_port = var.bastion_port
  }

  # Runs once, when the zone is created.
  provisioner "remote-exec" {
    inline = [
      "/opt/local/bin/pkgin -y install nginx",
      "svcadm enable -rs svc:/pkgsrc/nginx:default",
    ]
  }
}

output "url" {
  value = "http://${smartos_machine.web.primary_ip}/"
}

output "ssh" {
  value = "ssh root@${smartos_machine.web.primary_ip}"
}
