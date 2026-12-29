/*
 * What lets one Unbound run on every Linux system we support.
 *
 * Debian's static libraries are compiled for its own C library and name a few
 * functions that older systems do not have. Here they are. arc4random comes
 * with Unbound.
 */
#include <openssl/crypto.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

long __isoc23_strtol(const char *s, char **end, int base) { return strtol(s, end, base); }
unsigned long __isoc23_strtoul(const char *s, char **end, int base) { return strtoul(s, end, base); }
long long __isoc23_strtoll(const char *s, char **end, int base) { return strtoll(s, end, base); }
unsigned long long __isoc23_strtoull(const char *s, char **end, int base) { return strtoull(s, end, base); }

int __isoc23_sscanf(const char *s, const char *format, ...)
{
	va_list args;
	int n;

	va_start(args, format);
	n = vsscanf(s, format, args);
	va_end(args);
	return n;
}

size_t strlcpy(char *to, const char *from, size_t room)
{
	size_t length = strlen(from);

	if (room > 0) {
		size_t n = length < room ? length : room - 1;

		memcpy(to, from, n);
		to[n] = '\0';
	}
	return length;
}

__attribute__((constructor)) static void same_everywhere(void)
{
	/* Where the systems keep the certificates they trust. Debian's path is
	 * compiled into its OpenSSL and does not exist on Fedora. */
	static const char *const bundles[] = {
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
		"/etc/ssl/ca-bundle.pem",
	};
	size_t i;

	for (i = 0; i < sizeof bundles / sizeof *bundles; i++) {
		if (access(bundles[i], R_OK) == 0) {
			setenv("SSL_CERT_FILE", bundles[i], 0);
			break;
		}
	}
	/* The system's openssl.cnf is written for the OpenSSL of the system. It
	 * can load modules that do not fit into this one. */
	OPENSSL_init_crypto(OPENSSL_INIT_NO_LOAD_CONFIG, NULL);
}
