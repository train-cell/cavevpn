# Test image for the agent: the Go toolchain, a real Unbound and unprivileged
# users, so sockets can be handed to a child without root rights.
FROM golang:1.27.2-trixie
RUN apt-get update \
 && apt-get install -y --no-install-recommends unbound openssl ca-certificates procps iproute2 ldnsutils \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --no-create-home --shell /usr/sbin/nologin cavevpn-dns \
 && useradd --create-home --uid 1501 alice \
 && useradd --create-home --uid 1502 mallory
ENV GOTOOLCHAIN=local
WORKDIR /src
