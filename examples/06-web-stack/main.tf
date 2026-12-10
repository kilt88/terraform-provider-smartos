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
