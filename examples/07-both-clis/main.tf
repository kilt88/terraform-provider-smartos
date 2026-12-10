# One directory for both CLIs. OpenTofu reads database.tofu in place of
# database.tf; Terraform does not read .tofu files at all.
terraform {
  required_version = ">= 1.5"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }
}

provider "smartos" {
  hosts = { gz1 = var.node_address }
}

variable "node_address" {
  type    = string
  default = "gz1.example.com"
}

variable "nic_tag" {
  type    = string
  default = "external"
}

variable "address" {
  type    = string
  default = "10.0.10.114/24"
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

locals {
  database = {
    node_name           = "gz1"
    alias               = "database"
    brand               = "joyent"
    image_uuid          = data.smartos_image.base.id
    max_physical_memory = 1024
    quota               = 20
    nics = [{
      interface = "net0"
      nic_tag   = var.nic_tag
      ips       = [var.address]
      gateways  = [var.gateway]
    }]
  }
}

output "ip" {
  value = smartos_machine.database.primary_ip
}
