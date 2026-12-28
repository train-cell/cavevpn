# The oldest system the packages have to run on. What is built here runs on
# every newer one, and the other way round it would not.
FROM rust:1.100.1-bookworm AS rust
FROM golang:1.27.2-bookworm AS go
FROM ubuntu:22.04
ENV DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8 RUSTUP_HOME=/usr/local/rustup \
    PATH=/usr/local/cargo/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential pkg-config ca-certificates file git python3 \
      libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev \
      dpkg-dev rpm desktop-file-utils appstream \
    && rm -rf /var/lib/apt/lists/*
COPY --from=rust /usr/local/rustup /usr/local/rustup
COPY --from=rust /usr/local/cargo /usr/local/cargo
COPY --from=go /usr/local/go /usr/local/go
