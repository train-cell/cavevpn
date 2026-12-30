# Computers as somebody has them before Cave VPN: systemd, a network manager
# and a resolver. Nothing is masked, nothing of ours is prepared, and what the
# package needs waits in the cache of the package manager, because the lab has
# no Internet.
FROM ubuntu:24.04 AS ubuntu
ENV DEBIAN_FRONTEND=noninteractive
# Images for containers forbid packages to start services. A computer does not.
RUN rm -f /usr/sbin/policy-rc.d && userdel -r ubuntu
RUN apt-get update && apt-get install -y --no-install-recommends \
      systemd systemd-sysv systemd-resolved dbus network-manager iproute2 iputils-ping curl procps \
      xvfb openbox xdotool x11-utils imagemagick dbus-daemon python3-dbus python3-gi fonts-dejavu-core
COPY client/ /
RUN rm -r /etc/systemd/network && systemctl enable cvlab-reset.service NetworkManager systemd-resolved \
    && useradd --create-home --uid 1000 ada && useradd --create-home --uid 1001 bob
COPY deb/ /packages/
ARG VERSION
RUN apt-get install -y --no-install-recommends --download-only /packages/*_${VERSION}*.deb
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]

# The same with the libraries that the package asks for, which take longer to
# install than everything else in a test.
FROM ubuntu AS ubuntu-ready
ARG VERSION
RUN dpkg-deb -f /packages/*_${VERSION}*.deb Depends | sed 's/([^)]*)//g; s/,/ /g' \
    | xargs apt-get install -y --no-install-recommends --no-upgrade
# Every desktop has it. The tests read the window with it, like a screen reader.
RUN apt-get install -y --no-install-recommends at-spi2-core

FROM fedora:44 AS fedora
RUN dnf install -y --setopt=install_weak_deps=False systemd systemd-resolved dbus-broker NetworkManager firewalld iproute \
      iputils curl procps-ng \
      xorg-x11-server-Xvfb openbox xdotool ImageMagick dbus-daemon python3-dbus python3-gobject-base dejavu-sans-fonts
COPY client/ /
RUN rm -r /etc/systemd/network && systemctl enable cvlab-reset.service NetworkManager systemd-resolved firewalld \
    && useradd --create-home --uid 1000 ada && useradd --create-home --uid 1001 bob
COPY rpm/ /packages/
ARG VERSION
RUN dnf install -y --setopt=install_weak_deps=False --setopt=keepcache=True --downloadonly /packages/*-${VERSION}*.rpm
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]

FROM fedora AS fedora-ready
ARG VERSION
RUN rpm -qp --requires /packages/*-${VERSION}*.rpm | grep -v '^rpmlib' | sed 's/ [<>=].*//' | sort -u \
    | xargs -d '\n' dnf install -y --setopt=install_weak_deps=False
