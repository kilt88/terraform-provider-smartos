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
