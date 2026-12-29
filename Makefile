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

DEMO_PARALLEL ?= 4
DEMO_OUT      ?= out/demo
BUILD         ?= build

# Benchmarks with known verdicts, see demo/README.md.
.PHONY: demo demo-prepare demo-verifier-gym demo-water-meter
demo: demo-water-meter demo-verifier-gym

demo-prepare: build
	python3 demo/verifier-gym/prepare.py $(BUILD)/verifier-gym
	python3 demo/water-meter/prepare.py $(BUILD)/water-meter

demo-verifier-gym: demo-prepare
	bin/eval-runner run $(BUILD)/verifier-gym/suite.yaml --as $(RUNNER_USER) --parallel $(DEMO_PARALLEL) --out $(DEMO_OUT)/verifier-gym
	python3 demo/compare.py $(DEMO_OUT)/verifier-gym/results.json

demo-water-meter: demo-prepare
	docker build --provenance=false -t eval-runner-demo-water-meter:dev demo/water-meter/upstream/examples/water-meter/environment
	kind load docker-image eval-runner-demo-water-meter:dev --name $(CLUSTER)
	bin/eval-runner run $(BUILD)/water-meter/suite.yaml --as $(RUNNER_USER) --parallel $(DEMO_PARALLEL) --out $(DEMO_OUT)/water-meter

# What the runner itself costs. Only useful on a computer with nothing else to do.
.PHONY: bench
bench: build
	for n in 1 2 4; do \
	  bin/eval-runner run bench/overhead.yaml --as $(RUNNER_USER) --attempts 12 --parallel $$n --out out/bench/parallel-$$n || exit 1; \
	done
