# Compile ONCE on the builder's native arch (BUILDPLATFORM). The app is pure Go
# (CGO_ENABLED=0), so it cross-compiles to every target arch with no emulation;
# this stage is identical for all targets, so buildx runs it a single time. The
# per-arch image stages below then only COPY the matching binary in.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /out/amd64/supermemory-mcp ./cmd/server \
 && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /out/arm64/supermemory-mcp ./cmd/server

# base-debian12 ships the public CA bundle (ca-certificates). The self-hosted
# supermemory-server is typically reached over plain HTTP in-cluster; if you
# front it with a private-CA TLS endpoint, mount that CA and point SSL_CERT_DIR
# at it (use SSL_CERT_DIR, never SSL_CERT_FILE, so the public roots stay trusted).
FROM gcr.io/distroless/base-debian12:nonroot
ARG TARGETARCH
WORKDIR /
# Only a copy — buildx resolves the right per-arch base image and picks the
# matching pre-built binary via TARGETARCH. No target-arch code runs at build.
COPY --from=build /out/$TARGETARCH/supermemory-mcp /supermemory-mcp
USER nonroot:nonroot
EXPOSE 6768
# The image is a deployment artifact, so it opts out of the dev-only convenience
# defaults: under ENV=dev an unset SUPERMEMORY_BASE_URL silently falls back to
# http://localhost:6767, which inside a container is the container itself. Setting
# it here means a deployment that forgets the upstream URL fails at startup with a
# clear message instead of failing every tool call. Override with -e ENV=dev to
# run the image against a supermemory-server on the host network.
ENV ENV=container
ENTRYPOINT ["/supermemory-mcp"]
