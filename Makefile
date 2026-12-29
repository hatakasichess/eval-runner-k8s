# Without Go, Terraform and kind on the computer: dev/run.sh make <target>

VERSION     := $(shell git describe --always --dirty 2> /dev/null || echo dev)
CLUSTER     ?= eval-runner
SHIM_IMAGE  ?= eval-runner-shim:dev
KUBECONFIG  ?= $(CURDIR)/infra/kubeconfig
RUNNER_USER := system:serviceaccount:evals:eval-runner
export KUBECONFIG
export TF_VAR_kubeconfig_path := $(KUBECONFIG)
export TF_VAR_cluster_name    := $(CLUSTER)

.PHONY: build test lint tf-check up down shim load e2e

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/eval-runner ./cmd/eval-runner

test:
	go test ./...

lint:
	golangci-lint run ./...

tf-check:
	terraform -chdir=infra fmt -check
	terraform -chdir=infra init -backend=false -input=false
	terraform -chdir=infra validate

# The cluster, from nothing to ready. "down" removes all of it.
up:
	terraform -chdir=infra init -input=false
	terraform -chdir=infra apply -input=false -auto-approve

down:
	terraform -chdir=infra destroy -input=false -auto-approve

shim:
	docker build --provenance=false -t $(SHIM_IMAGE) -f dev/shim.Dockerfile .

load: shim
	kind load docker-image $(SHIM_IMAGE) --name $(CLUSTER)

e2e:
	go test -tags e2e -count=1 -timeout 15m -v $(if $(E2E_RUN),-run '$(E2E_RUN)') ./e2e
