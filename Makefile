# Tools (go, tofu, terraform) are pinned in mise.toml: run `mise install`.
TOFU      ?= $(shell command -v tofu)
TERRAFORM ?= $(shell command -v terraform)

.PHONY: build test test-unit test-tofu test-terraform lint docs fmt validate-examples

build:
	go build -o terraform-provider-smartos

## test: unit tests, then the provider tests under OpenTofu and Terraform.
test: test-unit test-tofu test-terraform

test-unit:
	go test -race -count=1 ./internal/smartos/...

# The provider tests run a real CLI against an in-memory SmartOS, so they
# need no SmartOS host.
test-tofu:
	TF_ACC_TERRAFORM_PATH=$(TOFU) TF_ACC_PROVIDER_HOST=registry.opentofu.org \
		go test -count=1 ./internal/provider/...

test-terraform:
	TF_ACC_TERRAFORM_PATH=$(TERRAFORM) TF_ACC_PROVIDER_HOST=registry.terraform.io \
		go test -count=1 ./internal/provider/...

lint:
	go vet ./...
	test -z "$$(gofmt -l .)" || (gofmt -l . && false)
	$(TOFU) fmt -check -recursive examples

fmt:
	gofmt -w .
	$(TOFU) fmt -recursive examples

docs:
	TF=$(TOFU) ./scripts/gen-docs.sh
