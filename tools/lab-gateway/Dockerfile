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
# The kernel is the one of the computer that runs the lab, and so are its rules
# for programs. Ubuntu 26.04 has some for these four, by the path of the program:
# wg may read no key outside /etc/wireguard, and tcpdump may not write everywhere.
# They are the tools of the tests and not of the product, so they get another path.
RUN for p in wg dig nc tcpdump; do cp "$(readlink -f "$(command -v $p)")" /usr/local/bin/$p || exit 1; done
# Images for containers forbid packages to start services. A server does not.
RUN rm -f /usr/sbin/policy-rc.d
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
