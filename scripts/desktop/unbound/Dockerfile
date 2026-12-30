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

# The same sources for the other two systems, with Debian's patches in them. zlib,
# zstd and libevent stay out there: nothing that the agent configures needs them.
FROM sources AS trees
RUN dpkg-source -x openssl_*.dsc openssl; \
    export SOURCE_DATE_EPOCH="$(cd unbound; dpkg-parsechangelog -STimestamp)"; \
    printf 'UNBOUND=%s\nOPENSSL=%s\nSOURCE_DATE_EPOCH=%s\n' "$UNBOUND" "$OPENSSL" "$SOURCE_DATE_EPOCH" > versions; \
    (cd unbound; ./configure > /dev/null; make util/configlexer.c util/configparser.c > /dev/null; make distclean > /dev/null 2>&1 || true); \
    test -s unbound/util/configparser.c; test -s unbound/util/configlexer.c; \
    find unbound openssl versions -exec touch -h -d "@$SOURCE_DATE_EPOCH" {} +; \
    mkdir /out; tar --sort=name --owner=0 --group=0 --numeric-owner -cf - versions unbound openssl | gzip -9n > /out/unbound-sources.tar.gz

# Built on Linux for Windows, as the project itself does it.
FROM trees AS build-windows
ARG MINGW
RUN apt-get -o Acquire::Retries=5 install -y --no-install-recommends gcc-mingw-w64-x86-64-win32 "mingw-w64-x86-64-dev=$MINGW" perl; \
    apt-get -o Acquire::Retries=5 -o APT::Sandbox::User=root source --download-only "mingw-w64=$MINGW"
# What the authors of mingw-w64 want to see beside every program with their library.
# Its archive comes with a signature next to it.
RUN mkdir -p /out/licences/mingw-w64; \
    tar -xOf "$(find . -maxdepth 1 -name 'mingw-w64_*.orig.tar.*' ! -name '*.asc')" \
      --wildcards '*/COPYING.MinGW-w64-runtime/COPYING.MinGW-w64-runtime.txt' > /out/licences/mingw-w64/COPYING.MinGW-w64-runtime.txt; \
    test -s /out/licences/mingw-w64/COPYING.MinGW-w64-runtime.txt
COPY options.sh windows.sh check-windows.sh /build/
RUN /build/windows.sh /build /out/unbound.exe; /build/check-windows.sh /out/unbound.exe | tee /out/result.txt

FROM scratch AS source
COPY --from=trees /out/ /

FROM scratch AS windows
COPY --from=build-windows /out/ /

FROM scratch AS linux
COPY --from=build /out/ /
