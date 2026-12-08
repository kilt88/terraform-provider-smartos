terraform {
  required_providers {
    smartos = {
      source = "kilt88/smartos"
    }
  }
}

# Authenticates with an ssh-agent when SSH_AUTH_SOCK is set, or with
# private_key / password. Host keys are checked against ~/.ssh/known_hosts:
# add them first with `ssh-keyscan gz1.example.com >> ~/.ssh/known_hosts`.
provider "smartos" {
  hosts = {
    gz1 = "gz1.example.com"
    gz2 = "10.0.0.12:2222"
  }
  user = "root"
}
