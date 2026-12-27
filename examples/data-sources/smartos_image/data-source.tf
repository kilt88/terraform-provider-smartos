# An exact version.
data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "25.4.0"
}

# The most recently published image with this name. debian-12 has both lx
# and bhyve images, so type picks one: zvol is the bhyve disk image.
data "smartos_image" "debian" {
  node_name   = "gz1"
  name        = "debian-12"
  type        = "zvol"
  most_recent = true
}
