# syntax=docker/dockerfile:1

# The build stage runs on the builder's own architecture and cross-compiles,
# which is much faster than emulating the target.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src

# Dependencies change less often than code, so they get their own layer.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/silk-relay ./cmd/silk-relay

# Only the static binary and CA certificates, running as a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/silk-relay /silk-relay
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --start-interval=1s CMD ["/silk-relay", "healthcheck"]
ENTRYPOINT ["/silk-relay"]
