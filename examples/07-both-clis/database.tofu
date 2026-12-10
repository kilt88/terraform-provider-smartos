# Read by OpenTofu, in place of database.tf.
variable "protect" {
  description = "Refuse to destroy the database."
  type        = bool
  default     = true
}

resource "smartos_machine" "database" {
  node_name           = local.database.node_name
  alias               = local.database.alias
  brand               = local.database.brand
  image_uuid          = local.database.image_uuid
  max_physical_memory = local.database.max_physical_memory
  quota               = local.database.quota
  nics                = local.database.nics

  lifecycle {
    # OpenTofu 1.12: to destroy the zone, pass -var protect=false.
    prevent_destroy = var.protect
  }
}
