# The image of the setup step: one static program and nothing else.
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/shim cmd/shim
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /shim ./cmd/shim

FROM scratch
COPY --from=build /shim /shim
USER 65534:65534
ENTRYPOINT ["/shim"]
