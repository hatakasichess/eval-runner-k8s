# Runs a command in the image with all tools, from PowerShell: dev\run.ps1 make test
# The options are those of dev/run.sh.
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$image = 'eval-runner-k8s-dev'
if (-not (docker images -q $image)) { docker build -t $image "$root/dev" }
docker run --rm --init --network host `
  -v /var/run/docker.sock:/var/run/docker.sock `
  -v "${root}:/src" -v eval-runner-k8s-cache:/cache `
  -e GOPATH=/cache/go -e GOCACHE=/cache/go-build -e GOLANGCI_LINT_CACHE=/cache/lint `
  -e TF_DATA_DIR=/cache/terraform -e KUBECONFIG=/cache/kubeconfig -e GOFLAGS -e BUILD=/cache/build `
  -e E2E_RUN -e DEMO_PARALLEL -e DEMO_OUT $image @args
exit $LASTEXITCODE
