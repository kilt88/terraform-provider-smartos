# Encrypted state and plan files. A VM's customer_metadata, VNC password and
# everything else in the state would otherwise be readable in plain text.
terraform {
  required_version = ">= 1.8"

  required_providers {
    smartos = { source = "kilt88/smartos" }
  }

  encryption {
    key_provider "pbkdf2" "passphrase" {
      passphrase = var.state_passphrase
    }

    method "aes_gcm" "default" {
      keys = key_provider.pbkdf2.passphrase
    }

    state {
      method   = method.aes_gcm.default
      enforced = true # refuse to write it unencrypted
    }

    plan {
      method   = method.aes_gcm.default
      enforced = true
    }
  }
}

# Set it with TF_VAR_state_passphrase rather than in a file. Without it the
# state cannot be read, so keep a copy somewhere safe.
variable "state_passphrase" {
  type      = string
  sensitive = true

  validation {
    condition     = length(var.state_passphrase) >= 16
    error_message = "The passphrase must be at least 16 characters long."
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
  default = "10.0.10.115/24"
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

# Hidden in the CLI's output, but stored in the state.
variable "api_token" {
  type      = string
  sensitive = true
}

data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

resource "smartos_machine" "app" {
  node_name           = "gz1"
  alias               = "app"
  brand               = "joyent"
  image_uuid          = data.smartos_image.base.id
  max_physical_memory = 512
  quota               = 10

  # `mdata-get api_token` in the zone.
  customer_metadata = { api_token = var.api_token }

  nics = [{
    interface = "net0"
    nic_tag   = var.nic_tag
    ips       = [var.address]
    gateways  = [var.gateway]
  }]
}
