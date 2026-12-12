variable "ssh_public_key" {
  type = string
}

variable "vnc_password" {
  type      = string
  sensitive = true
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

# A native zone.
resource "smartos_machine" "web" {
  node_name           = "gz1"
  alias               = "web"
  hostname            = "web"
  dns_domain          = "example.com"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = 1024
  quota               = 20
  resolvers           = ["1.1.1.1", "1.0.0.1"]

  customer_metadata = {
    "root_authorized_keys" = var.ssh_public_key
    "user-script"          = "/usr/sbin/mdata-get root_authorized_keys > ~root/.ssh/authorized_keys"
  }

  nics = [{
    interface = "net0"
    nic_tag   = "external"
    ips       = ["10.0.222.222/16"]
    gateways  = ["10.0.0.1"]
  }]

  # The framework has no default connection for provisioners: set the host.
  connection {
    type = "ssh"
    host = self.primary_ip
  }

  provisioner "remote-exec" {
    inline = ["pkgin -y install htop"]
  }
}

data "smartos_image" "ubuntu" {
  node_name = "gz1"
  name      = "ubuntu-24.04"
  version   = "20260430"
}

# A bhyve VM: the image goes on the boot disk. Changing ram, vcpus, bootrom,
# bhyve_extra_opts or the VNC settings reboots it; flexible_disk_size
# changes live.
resource "smartos_machine" "ubuntu" {
  node_name          = "gz1"
  alias              = "ubuntu"
  hostname           = "ubuntu"
  dns_domain         = "example.com"
  brand              = "bhyve"
  ram                = 2048
  vcpus              = 2
  flexible_disk_size = 40960 # room for snapshots
  vnc_port           = 5901
  vnc_password       = var.vnc_password

  disks = [
    { boot = true, image_uuid = data.smartos_image.ubuntu.id, compression = "lz4" },
    { size = 20480 },
  ]

  nics = [{
    interface = "net0"
    nic_tag   = "external"
    ips       = ["dhcp"]
    model     = "virtio"
  }]
}
