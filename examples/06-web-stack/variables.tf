variable "node_address" {
  description = "The global zone, as host or host:port."
  type        = string
  default     = "gz1.example.com"
}

variable "nic_tag" {
  description = "NIC tag of the network the guests join."
  type        = string
  default     = "external"
}

variable "network" {
  description = "The guests' network. The example uses addresses from .100 up."
  type        = string
  default     = "10.0.10.0/24"

  validation {
    condition     = can(cidrhost(var.network, 120))
    error_message = "The network must be in CIDR form with room for 120 hosts, e.g. 10.0.10.0/24."
  }
}

variable "gateway" {
  type    = string
  default = "10.0.10.1"
}

variable "resolvers" {
  type    = list(string)
  default = ["1.1.1.1", "1.0.0.1"]
}

variable "ssh_public_key_file" {
  description = "Public key to install in the guests."
  type        = string
  default     = "~/.ssh/id_ed25519.pub"
}

variable "ssh_private_key_file" {
  description = "Private key provisioners log in with."
  type        = string
  default     = "~/.ssh/id_ed25519"
}

variable "bastion_host" {
  description = "Jump host for provisioners, such as the global zone, if the guests cannot be reached directly."
  type        = string
  default     = null
}

variable "bastion_port" {
  type    = number
  default = 22
}
