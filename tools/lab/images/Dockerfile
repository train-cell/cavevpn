FROM alpine:3.20 AS infra
RUN apk add --no-cache bash iproute2 nftables wireguard-tools unbound dnsmasq tcpdump iperf3
ENTRYPOINT ["/bin/bash"]

FROM ubuntu:24.04 AS ubuntu-base
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      systemd systemd-sysv systemd-resolved dbus iproute2 nftables wireguard-tools \
      network-manager iputils-ping iperf3 curl bind9-dnsutils unbound procps \
    && rm -rf /var/lib/apt/lists/* \
    && systemctl mask NetworkManager.service systemd-networkd.service systemd-networkd.socket \
         systemd-networkd-wait-online.service NetworkManager-wait-online.service unbound.service \
         systemd-timesyncd.service getty.target console-getty.service
COPY client/ /
COPY --from=native cavevpn.sysusers /usr/lib/sysusers.d/cavevpn.conf
RUN systemd-sysusers cavevpn.conf \
    && ln -s /opt/cvlab/cavevpn-guard.service /etc/systemd/system/cavevpn-guard.service \
    && mkdir -p /usr/libexec/cavevpn /etc/systemd/system/sysinit.target.wants \
    && ln -s /opt/cvlab/cavevpn-guard /usr/libexec/cavevpn/cavevpn-guard \
    && ln -s ../cavevpn-guard.service /etc/systemd/system/sysinit.target.wants/cavevpn-guard.service \
    && systemctl enable cvlab-reset.service
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]

FROM ubuntu-base AS ubuntu
RUN apt-get update && apt-get install -y --no-install-recommends strace && rm -rf /var/lib/apt/lists/*
RUN systemctl unmask systemd-networkd.service systemd-networkd.socket && systemctl enable systemd-networkd systemd-resolved

FROM ubuntu-base AS ubuntu-nm
RUN systemctl unmask NetworkManager.service && systemctl enable NetworkManager systemd-resolved

FROM ubuntu-base AS ubuntu-bare
RUN systemctl unmask systemd-networkd.service systemd-networkd.socket && systemctl enable systemd-networkd \
    && systemctl disable systemd-resolved && systemctl mask systemd-resolved

FROM fedora:44 AS fedora
RUN dnf install -y --setopt=install_weak_deps=False systemd systemd-resolved dbus-broker iproute nftables \
      wireguard-tools NetworkManager firewalld iputils iperf3 curl bind-utils unbound procps-ng \
    && dnf clean all \
    && systemctl mask NetworkManager-wait-online.service systemd-networkd.service unbound.service \
         unbound-anchor.timer getty.target console-getty.service dnf-makecache.timer
COPY client/ /
COPY --from=native cavevpn.sysusers /usr/lib/sysusers.d/cavevpn.conf
RUN systemd-sysusers cavevpn.conf \
    && ln -s /opt/cvlab/cavevpn-guard.service /etc/systemd/system/cavevpn-guard.service \
    && mkdir -p /usr/libexec/cavevpn /etc/systemd/system/sysinit.target.wants \
    && ln -s /opt/cvlab/cavevpn-guard /usr/libexec/cavevpn/cavevpn-guard \
    && ln -s ../cavevpn-guard.service /etc/systemd/system/sysinit.target.wants/cavevpn-guard.service \
    && systemctl enable cvlab-reset.service NetworkManager systemd-resolved firewalld
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
