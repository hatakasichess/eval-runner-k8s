#!/bin/sh
# Runs a command in the image with all tools: dev/run.sh make test
# On Windows use Git Bash or dev/run.ps1.
set -eu
cd "$(dirname "$0")/.."
image=eval-runner-k8s-dev
docker image inspect "$image" > /dev/null 2>&1 || docker build -t "$image" dev
root=$(pwd -W 2> /dev/null || pwd)
# The Docker socket lets the tools make the cluster. The volume keeps downloads and caches out of the project.
MSYS_NO_PATHCONV=1 exec docker run --rm --init --network host \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$root:/src" -v eval-runner-k8s-cache:/cache \
  -e GOPATH=/cache/go -e GOCACHE=/cache/go-build -e GOLANGCI_LINT_CACHE=/cache/lint \
  -e TF_DATA_DIR=/cache/terraform -e KUBECONFIG=/cache/kubeconfig -e GOFLAGS -e BUILD=/cache/build -e E2E_RUN -e DEMO_PARALLEL -e DEMO_OUT \
  "$image" "$@"
