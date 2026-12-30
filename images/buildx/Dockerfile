# Compile natively for each target architecture instead of running Go under QEMU.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build

WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/buildx ./cmd/buildx
COPY internal/buildx ./internal/buildx
COPY internal/candidate ./internal/candidate

ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN ["go", "build", "-trimpath", "-o", "/out/buildx", "./cmd/buildx"]

# Keep the official builder and daemon startup; add metadata handling.
FROM woodpeckerci/plugin-docker-buildx:6.1.2@sha256:d26b69cbe748b8a219c707e7889d5ffb3f9214bc3c480c30fe857ff85954267c AS runtime

COPY --from=build /out/buildx /bin/plugin-docker-buildx
ENTRYPOINT ["/usr/local/bin/dockerd-entrypoint.sh", "plugin-docker-buildx"]

# Check the installed entrypoint on the selected test platform.
FROM runtime AS artifact-test
RUN ["/bin/plugin-docker-buildx", "--help"]

FROM runtime AS release
