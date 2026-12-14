# A Debian VM under bhyve with a separate data disk.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "data_disk_gib" {
  description = "Size of the data disk. It can be raised later, but lowering it replaces the VM."
  type        = number
  default     = 20
}

locals {
  prefix   = split("/", var.network)[1]
  boot_mib = 10240
  data_mib = var.data_disk_gib * 1024
}

# HVM images go on a disk, so this is a bhyve image: debian-12 also names LX
# images, with other versions.
data "smartos_image" "debian" {
  node_name = "gz1"
  name      = "debian-12"
  version   = "20260430"
}

resource "smartos_machine" "db" {
  node_name = "gz1"
  alias     = "db"
  brand     = "bhyve"
  ram       = 1024 # MiB; changing ram or vcpus reboots the VM
  vcpus     = 2
  resolvers = var.resolvers

  # cloud-init applies these at first boot, from SmartOS metadata. NoCloud
  # images (alpine-*-nocloud and the like) do not support dns_domain.
  hostname   = var.hostname
  dns_domain = var.dns_domain

  # Space for the disks, plus 4 GiB for snapshots. vmadm cannot add or grow a
  # disk without it.
  flexible_disk_size = local.boot_mib + local.data_mib + 4096

  # Disks are matched by position: add new ones at the end.
  disks = [
    { boot = true, image_uuid = data.smartos_image.debian.id, size = local.boot_mib },
    { size = local.data_mib, compression = "lz4" },
  ]

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = ["${cidrhost(var.network, 103)}/${local.prefix}"]
    gateways  = [var.gateway]
  }]

  customer_metadata = {
    # This image installs the key by itself.
    "root_authorized_keys" = trimspace(file(pathexpand(var.ssh_public_key_file)))

    # Runs at every boot: formats the data disk only if it is blank, and
    # grows the filesystem if the disk has grown.
    "user-script" = <<-EOT
      #!/bin/bash
      set -e
      blkid /dev/vdb || mkfs.ext4 -L data /dev/vdb
      mkdir -p /data
      grep -q LABEL=data /etc/fstab || echo 'LABEL=data /data ext4 defaults,nofail 0 2' >> /etc/fstab
      mountpoint -q /data || mount /data
      resize2fs /dev/vdb
    EOT
  }
}

output "ip" {
  value = smartos_machine.db.primary_ip
}
