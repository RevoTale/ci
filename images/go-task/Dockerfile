# Compile the module's tools natively for the target architecture without QEMU.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build

WORKDIR /opt/tools
COPY images/go-task/go.mod images/go-task/go.sum ./
RUN ["go", "mod", "download"]

ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN ["go", "build", "-trimpath", "-o", "/out/", "tool"]

# Ship the promotion client with the toolchain for downstream workflows.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS controller
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/uci ./cmd/uci
COPY internal/release ./internal/release
COPY internal/candidate ./internal/candidate
ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN ["go", "build", "-trimpath", "-o", "/out/uci", "./cmd/uci"]

# Go projects use this image to run Task commands without installing tools in CI.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS runtime

COPY --from=build /out/ /usr/local/bin/
COPY --from=controller /out/uci /usr/local/bin/uci
WORKDIR /workspace

# Test the installed tools without adding test layers to the release image.
FROM runtime AS artifact-test
RUN ["go", "version"]
RUN ["task", "--version"]
RUN ["uci", "help"]

FROM runtime AS release
