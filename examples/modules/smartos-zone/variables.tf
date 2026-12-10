variable "name" {
  description = "Alias of the zone."
  type        = string
}

variable "node_name" {
  description = "Node to create it on."
  type        = string
}

variable "address" {
  description = "Address with prefix length, e.g. 10.0.10.107/24."
  type        = string

  validation {
    condition     = can(cidrhost(var.address, 0))
    error_message = "The address needs a prefix length, e.g. 10.0.10.107/24."
  }
}

variable "network" {
  type = object({
    nic_tag = string
    gateway = string
    vlan_id = optional(number)
  })
}

variable "ssh_public_key" {
  type = string
}

variable "image" {
  type    = object({ name = string, version = string })
  default = { name = "base-64-lts", version = "25.4.0" }
}

variable "memory" {
  description = "Memory in MiB."
  type        = number
  default     = 512
}

variable "quota" {
  description = "Disk quota in GiB."
  type        = number
  default     = 10
}

variable "resolvers" {
  type    = list(string)
  default = ["1.1.1.1", "1.0.0.1"]
}

variable "metadata" {
  description = "More customer_metadata."
  type        = map(string)
  default     = {}
}

variable "setup_script" {
  description = "Shell commands run as root at every boot."
  type        = string
  default     = ""
}
