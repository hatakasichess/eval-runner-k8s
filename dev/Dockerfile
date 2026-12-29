# All tools of the project in one image, so that a computer needs only Docker.
FROM hashicorp/terraform:1.17.3 AS terraform
FROM docker:29-cli AS docker
FROM registry.k8s.io/kubectl:v1.37.0 AS kubectl
FROM golangci/golangci-lint:v2.16.0-alpine AS lint

FROM golang:1.27.5-bookworm
RUN go install sigs.k8s.io/kind@v0.33.0 && rm -rf /root/.cache /go/pkg
COPY --from=terraform /bin/terraform /usr/local/bin/
COPY --from=docker /usr/local/bin/docker /usr/local/bin/
COPY --from=docker /usr/local/libexec/docker/cli-plugins/docker-buildx /usr/local/libexec/docker/cli-plugins/
COPY --from=kubectl /bin/kubectl /usr/local/bin/
COPY --from=lint /usr/bin/golangci-lint /usr/local/bin/
RUN apt-get update && apt-get install -y --no-install-recommends python3 jq && rm -rf /var/lib/apt/lists/*
RUN git config --system --add safe.directory /src
WORKDIR /src
