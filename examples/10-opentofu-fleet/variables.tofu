variable "environment" {
  description = "dev or prod. Set TF_DATA_DIR too, to keep their states apart."
  type        = string

  validation {
    condition     = contains(["dev", "prod"], var.environment)
    error_message = "The environment must be dev or prod."
  }
}

variable "nodes" {
  description = "Nodes by name. To retire one, set active = false and apply before deleting it."
  type = map(object({
    address = string
    user    = optional(string, "root")
    active  = optional(bool, true)
  }))
  default = {
    gz1 = { address = "gz1.example.com" }
    gz2 = { address = "gz2.example.com" }
  }
}

variable "primary_node" {
  description = "Node for the database and monitoring."
  type        = string
  default     = "gz1"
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

variable "monitoring" {
  type    = bool
  default = false
}

variable "module_source" {
  type    = string
  default = "../modules/smartos-zone"
}

variable "ssh_public_key_file" {
  type    = string
  default = "~/.ssh/id_ed25519.pub"
}

# Set these with TF_VAR_state_passphrase and TF_VAR_db_password.
variable "state_passphrase" {
  type      = string
  sensitive = true
}

variable "db_password" {
  type      = string
  sensitive = true
}
