# Read by Terraform, and by OpenTofu before 1.8.
resource "smartos_machine" "database" {
  node_name           = local.database.node_name
  alias               = local.database.alias
  brand               = local.database.brand
  image_uuid          = local.database.image_uuid
  max_physical_memory = local.database.max_physical_memory
  quota               = local.database.quota
  nics                = local.database.nics

  lifecycle {
    # Terraform accepts only true or false here. To destroy the zone, edit it.
    prevent_destroy = true
  }
}
