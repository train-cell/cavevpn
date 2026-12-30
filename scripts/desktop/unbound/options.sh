# Read by windows.sh and macos.sh: what stays out of the resolver, the same for both.
# Everything that the agent does not configure is left away.
#
# OpenSSL reads no settings of its own. On Windows its default folder could be one
# that anybody may create, and a file there could name a library to load.
OPENSSL_OPTIONS=(no-shared no-module no-dso no-engine no-legacy no-apps no-docs no-tests no-autoload-config
  no-comp no-dtls no-srp no-psk no-ssl3 no-tls1 no-tls1_1 no-weak-ssl-ciphers no-uplink)
UNBOUND_OPTIONS=(--disable-shared --enable-static --disable-rpath
  --without-pythonmodule --without-pyunbound --without-dynlibmodule --without-libevent
  --disable-dnstap --disable-dnscrypt --disable-cachedb --disable-ipsecmod --disable-ipset
  --disable-subnet --disable-systemd --disable-gost --with-username= --with-pidfile=)
