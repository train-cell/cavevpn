# One image for every machine of the disposable lab. It holds an ordinary
# Ubuntu server with the packages the product depends on, plus measuring tools.
# Nothing of the product is in here: the tests install it the way a person would.
FROM ubuntu:24.04
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      systemd systemd-sysv dbus udev kmod procps \
      nftables unbound unbound-anchor dns-root-data ca-certificates iproute2 openssl \
      openssh-server openssh-client sudo \
      wireguard-tools tcpdump curl dnsutils iputils-ping netcat-openbsd conntrack python3 ldnsutils sqlite3 \
  && rm -rf /var/lib/apt/lists/* \
  && systemctl mask getty.target console-getty.service systemd-logind.service systemd-resolved.service \
       systemd-networkd.service systemd-timesyncd.service apt-daily.timer apt-daily-upgrade.timer e2scrub_all.timer \
       fstrim.timer motd-news.timer dpkg-db-backup.timer systemd-udevd.service unbound.service unbound-resolvconf.service \
  && systemctl disable ssh.service ssh.socket \
  && rm -f /etc/ssh/ssh_host_* /etc/machine-id && touch /etc/machine-id \
  && mkdir -p /etc/systemd/journald.conf.d && printf '[Journal]\nStorage=volatile\n' > /etc/systemd/journald.conf.d/lab.conf
# Images for containers forbid packages to start services. A server does not.
RUN rm -f /usr/sbin/policy-rc.d
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
