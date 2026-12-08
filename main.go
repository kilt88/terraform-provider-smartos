package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/kilt88/terraform-provider-smartos/internal/provider"
)

// Set by goreleaser.
var version = "dev"

func main() {
	var debug bool
	var address string
	flag.BoolVar(&debug, "debug", false, "run with support for debuggers such as delve")

	// The address is only used in debug mode, where it must match the
	// provider source the CLI resolves: OpenTofu expands "kilt88/smartos" to
	// registry.opentofu.org, Terraform to registry.terraform.io.
	flag.StringVar(&address, "address", "registry.terraform.io/kilt88/smartos", "provider address for debug mode")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: address,
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
