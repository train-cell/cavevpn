# Builds the resolver that comes with the desktop app. See build.sh.
ARG IMAGE=debian:13
FROM ${IMAGE} AS sources
ARG SUITE SNAPSHOT UNBOUND OPENSSL LIBEVENT ZLIB ZSTD GLIBC
ENV DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# A dated copy of Debian, so the same versions come back every time. apt checks
# the signature of the lists, and through them the sum of every file. Only the
# expiry of these old lists is ignored.
RUN rm -f /etc/apt/sources.list.d/*; \
    for kind in deb deb-src; do \
      echo "$kind [check-valid-until=no signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] http://snapshot.debian.org/archive/debian/$SNAPSHOT $SUITE main"; \
      echo "$kind [check-valid-until=no signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] http://snapshot.debian.org/archive/debian-security/$SNAPSHOT $SUITE-security main"; \
    done > /etc/apt/sources.list; \
    apt-get -o Acquire::Retries=5 update; \
    apt-get -o Acquire::Retries=5 install -y --no-install-recommends --allow-downgrades \
      dpkg-dev gcc make bison flex binutils libexpat1-dev \
      "libssl-dev=$OPENSSL" "libssl3t64=$OPENSSL" "libevent-dev=$LIBEVENT" \
      "zlib1g-dev=$ZLIB" "libzstd-dev=$ZSTD"

WORKDIR /build
RUN apt-get -o Acquire::Retries=5 -o APT::Sandbox::User=root source "unbound=$UNBOUND"; mv unbound-*/ unbound; \
    apt-get -o Acquire::Retries=5 -o APT::Sandbox::User=root source --download-only \
      "openssl=$OPENSSL" "libevent=$LIBEVENT" "zlib=$ZLIB" "libzstd=$ZSTD"

FROM sources AS build
COPY portable.c /build/

# Everything that the agent does not configure stays out. expat is only used by
# another program of the same source, configure just insists on seeing it.
RUN cd unbound; lib="/usr/lib/$(dpkg-architecture -qDEB_HOST_MULTIARCH)"; \
    export SOURCE_DATE_EPOCH="$(dpkg-parsechangelog -STimestamp)"; \
    export CFLAGS="-O2 -g0 -fPIE -fstack-protector-strong -fstack-clash-protection -Wformat -Werror=format-security -ffile-prefix-map=/build=."; \
    export CPPFLAGS="-D_FORTIFY_SOURCE=3" LDFLAGS="-pie -Wl,-z,relro,-z,now,-z,noexecstack -Wl,--as-needed -Wl,--build-id=none"; \
    ac_cv_func_arc4random=no ac_cv_func_arc4random_uniform=no ac_cv_func_strlcpy=no ac_cv_func_strlcat=no \
    ./configure --disable-shared --enable-static --disable-rpath \
      --with-libevent=/usr --with-ssl=/usr \
      --without-pythonmodule --without-pyunbound --without-dynlibmodule \
      --disable-dnstap --disable-dnscrypt --disable-cachedb --disable-ipsecmod --disable-ipset \
      --disable-subnet --disable-systemd \
      --with-conf-file=/nonexistent/unbound.conf --with-username= --with-pidfile= \
      > /tmp/configure.log || { tail -30 /tmp/configure.log; exit 1; }; \
    gcc $CFLAGS $CPPFLAGS -std=gnu99 -Wall -c ../portable.c -o portable.o; \
    make -j"$(nproc)" unbound \
      SSLLIB="$lib/libssl.a" LIBS="$PWD/portable.o $lib/libevent.a $lib/libcrypto.a $lib/libz.a $lib/libzstd.a" \
      > /tmp/make.log 2>&1 || { tail -30 /tmp/make.log; exit 1; }; \
    mkdir /out; install -m 755 unbound /out/unbound; strip --strip-all /out/unbound

COPY check.sh licences.sh /build/
RUN /build/check.sh /out/unbound | tee /out/result.txt; /build/licences.sh /build /out/licences

FROM scratch
COPY --from=build /out/ /
