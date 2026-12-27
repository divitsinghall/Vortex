# Builds any version of Vortex the same way. The build context is a worktree of that version,
# and the extra context "bench" is this folder.
FROM rust:1.88.0-bookworm@sha256:af306cfa71d987911a781c37b59d7d67d934f49684058f96cf72079c3626bfe0 AS rust-builder

RUN apt-get update && apt-get install -y \
    build-essential \
    cmake \
    clang \
    libclang-dev \
    pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
COPY vortex-runtime/Cargo.toml vortex-runtime/Cargo.lock vortex-runtime/build.rs ./
COPY vortex-runtime/src ./src
# Only downloads are shared between versions, not compiled code
RUN --mount=type=cache,target=/usr/local/cargo/registry cargo build --release --locked


FROM rust:1.88.0-bookworm@sha256:af306cfa71d987911a781c37b59d7d67d934f49684058f96cf72079c3626bfe0 AS timer-builder

WORKDIR /timer
COPY --from=bench timer.rs ./
RUN rustc --edition 2021 -O timer.rs


FROM golang:1.22-bookworm@sha256:3d699e4d15d0f8f13c9195c0632a16702b8cbdece2955af1c23b37ae5d55a253 AS go-builder

WORKDIR /build
COPY vortex-api/go.mod vortex-api/go.sum ./
RUN go mod download
COPY vortex-api/ ./
RUN go build -ldflags="-s -w" -o vortex-api ./cmd/server


FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

RUN apt-get update && apt-get install -y \
    ca-certificates \
    curl \
    libstdc++6 \
    && rm -rf /var/lib/apt/lists/*

RUN groupadd -r vortex && useradd -r -g vortex vortex

COPY --from=bench scripts /scripts
COPY --from=timer-builder /timer/timer /usr/local/bin/timer
COPY --from=rust-builder /build/target/release/vortex-runtime /usr/local/bin/vortex-runtime
COPY --from=go-builder /build/vortex-api /usr/local/bin/vortex-api

ENV VORTEX_RUNTIME_PATH=/usr/local/bin/vortex-runtime
# Only newer versions read this. The original always listens on every address.
ENV VORTEX_LISTEN_ADDR=0.0.0.0:8080

USER vortex
CMD ["/usr/local/bin/vortex-api"]
