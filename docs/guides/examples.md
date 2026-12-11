---
page_title: "Examples"
description: |-
  Complete configurations for OpenTofu and Terraform, from one zone to a load-balanced web stack.
---

# Examples

Six complete configurations, each adding a few ideas to the one before. They work unchanged in OpenTofu 1.6 or later and Terraform 1.5 or later: use `tofu` or `terraform` as you like. The files, with the variable declarations left out here, are in [examples/](https://github.com/kilt88/terraform-provider-smartos/tree/trunk/examples). For encrypted state and other things only OpenTofu can do, continue with [OpenTofu-only features](opentofu.md).

To run one, change the node and network to yours, check that the addresses it uses are free, and add the node's host key with `ssh-keyscan gz1.example.com >> ~/.ssh/known_hosts`. Then:

```shell
tofu init
tofu plan
tofu apply
```

## 1. A first zone

The least you need: a provider, an image and a zone. `node_name` is a key of the provider's `hosts`. The image is imported onto the node if it is not installed. It also sets the zone's `hostname`, and `dns_domain`, the search domain in its `/etc/resolv.conf`.

```terraform
# One native zone, with nothing but the essentials.
terraform {
  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

# Logs in to the global zone as root, with the keys in your ssh-agent.
provider "smartos" {
  hosts = { gz1 = "gz1.example.com" }
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "hello" {
  node_name           = "gz1"
  alias               = "hello"
  hostname            = "hello"
  dns_domain          = "example.com" # search domain in /etc/resolv.conf
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = 512 # MiB
  quota               = 10  # GiB

  nics = [{
    interface = "net0"
    nic_tag   = "external"
    ips       = ["10.0.10.101/24"]
    gateways  = ["10.0.10.1"]
  }]
}

output "ip" {
  value = smartos_machine.hello.primary_ip
}
```

## 2. SSH and provisioning

A zone you can log in to, running nginx. Native images do not install SSH keys from metadata, so the `user-script` does it. Provisioners need a `connection` with a `host`; if your machine cannot reach the guests directly, set `bastion_host` to a machine that can, such as the global zone.

```terraform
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
```

## 3. A bhyve VM

A Debian VM with a second disk for data. To grow it, raise `data_disk_gib` and apply: the provider stops the VM, grows the disk and starts it, and the `user-script` grows the filesystem. `flexible_disk_size` leaves room for that. It also sets `hostname` and `dns_domain`, which cloud-init in the guest applies when it first boots. Images for cloud-init's NoCloud datasource do not support `dns_domain`. See [Hostname and domain](../resources/machine.md#hostname-and-domain), also for what happens when they change. See [Changing a VM](../resources/machine.md#changing-a-vm) for what is changed in place and what is replaced.

```terraform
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
```

## 4. Many zones from a map

One resource, as many zones as the map has entries, native and LX side by side. Adding an entry creates a zone; removing one destroys it and leaves the rest alone. The commented `import` block adopts a zone that already exists.

```terraform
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
```

## 5. A module, on two nodes

The zone becomes a module, so that each use is a few lines. One provider configuration reaches both nodes.

```terraform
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
```

The module, in `examples/modules/smartos-zone`. Its precondition catches a wrong gateway at plan time, before anything is created:

```terraform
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
```

## 6. A web stack

A load balancer and a pool of web zones, from the same module. Try it with `-var web_count=3`: the new zone is created, and `terraform_data.lb_config` pushes a new nginx configuration to the load balancer without rebuilding it. The new zone takes about a minute to install nginx; until then the load balancer skips it.

```terraform
# A load balancer in front of a pool of web zones. Changing web_count adds or
# removes zones and updates the load balancer without rebuilding it.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "web_count" {
  type    = number
  default = 2

  validation {
    condition     = var.web_count >= 1 && var.web_count <= 8
    error_message = "web_count must be between 1 and 8."
  }
}

locals {
  prefix     = split("/", var.network)[1]
  public_key = trimspace(file(pathexpand(var.ssh_public_key_file)))
  network    = { nic_tag = var.nic_tag, gateway = var.gateway }

  # Runs at every boot, so it installs nginx only when it is missing.
  install_nginx = <<-EOT
    [ -x /opt/local/sbin/nginx ] || /opt/local/bin/pkgin -y install nginx
    svcadm enable svc:/pkgsrc/nginx:default
  EOT

  nginx_conf = templatefile("${path.module}/templates/nginx.conf.tftpl", {
    backends = [for w in module.web : w.ip]
  })
}

module "web" {
  source = "../modules/smartos-zone"
  count  = var.web_count

  name           = "web${count.index}"
  node_name      = "gz1"
  address        = "${cidrhost(var.network, 111 + count.index)}/${local.prefix}"
  network        = local.network
  resolvers      = var.resolvers
  ssh_public_key = local.public_key

  setup_script = <<-EOT
    ${local.install_nginx}
    echo "served by web${count.index}" > /opt/local/share/examples/nginx/html/index.html
  EOT
}

module "lb" {
  source = "../modules/smartos-zone"

  name           = "lb"
  node_name      = "gz1"
  address        = "${cidrhost(var.network, 110)}/${local.prefix}"
  network        = local.network
  resolvers      = var.resolvers
  ssh_public_key = local.public_key
  setup_script   = local.install_nginx
}

# Pushes the configuration when the zone or the list of web zones changes.
resource "terraform_data" "lb_config" {
  triggers_replace = [module.lb.uuid, local.nginx_conf]

  connection {
    host         = module.lb.ip
    user         = "root"
    private_key  = file(pathexpand(var.ssh_private_key_file))
    bastion_host = var.bastion_host
    bastion_port = var.bastion_port
  }

  # The user-script may still be installing nginx.
  provisioner "remote-exec" {
    inline = [
      "n=0; until [ \"$(svcs -H -o state svc:/pkgsrc/nginx:default 2>/dev/null)\" = online ]; do n=$((n+1)); [ $n -gt 60 ] && exit 1; sleep 5; done",
    ]
  }

  provisioner "file" {
    content     = local.nginx_conf
    destination = "/opt/local/etc/nginx/nginx.conf"
  }

  provisioner "remote-exec" {
    inline = [
      "/opt/local/sbin/nginx -t && svcadm restart svc:/pkgsrc/nginx:default",
    ]
  }
}

output "url" {
  value = "http://${module.lb.ip}/"
}

output "web_ips" {
  value = module.web[*].ip
}
```

The template for nginx.conf:

```nginx
user              www www;
worker_processes  1;

events {
  worker_connections  1024;
}

http {
  upstream web {
%{ for ip in backends ~}
    server ${ip}:80;
%{ endfor ~}
  }

  server {
    listen 80;

    location / {
      proxy_pass http://web;
    }
  }
}
```
