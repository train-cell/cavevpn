FROM alpine:3.20

RUN apk add --no-cache \
    wireguard-tools \
    nftables \
    iproute2 \
    iputils \
    bind-tools \
    unbound \
    curl \
    python3 \
    openssl \
    openssh-server \
    dnsmasq \
    tcpdump \
    ca-certificates \
    bash \
    jq

RUN mkdir -p /lab /etc/unbound/rpz /run/sshd /var/run/unbound

COPY scripts/ /lab/scripts/
COPY unbound-exit.conf /lab/unbound-exit.conf
COPY unbound-gateway.conf /lab/unbound-gateway.conf
COPY verifier.py /lab/verifier.py
COPY dns_upstream.py /lab/dns_upstream.py
COPY test.rpz /lab/test.rpz
COPY run_lab_tests.py /lab/run_lab_tests.py

RUN chmod +x /lab/scripts/*.sh /lab/verifier.py /lab/dns_upstream.py
