#!/usr/bin/env python3
"""Dual-stack IPv4 + IPv6 HTTPS & HTTP IP observer for the isolated lab (P08-01).

Returns JSON {"ip": "<observed client IP>", "family": "v4"|"v6", "tls": bool}
so tests can cryptographically verify the real source IP seen by simulated Internet
on both IPv4 (10.77.99.10) and IPv6 (fd77:99::10). Supports an optional override
file /tmp/verifier_override_ip for synthetic EXIT_MISMATCH (E09-09) testing.
"""
import ipaddress
import json
import os
import socket
import ssl
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer


def normalize_ip(raw: str):
    if raw.startswith("::ffff:"):
        raw = raw[7:]
    addr = ipaddress.ip_address(raw)
    fam = "v6" if addr.version == 6 else "v4"
    return str(addr), fam


class Handler(BaseHTTPRequestHandler):
    is_tls = False

    def do_GET(self):
        if self.path == "/health":
            body = b'{"ok":true}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return

        ip, fam = normalize_ip(self.client_address[0])
        if os.path.exists("/tmp/verifier_override_ip"):
            ip = open("/tmp/verifier_override_ip").read().strip() or ip
        body = json.dumps({"ip": ip, "family": fam, "tls": self.is_tls}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class HTTPServerV6(HTTPServer):
    address_family = socket.AF_INET6

    def server_bind(self):
        self.socket.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
        super().server_bind()


def serve_http(port):
    class H(Handler):
        is_tls = False

    srv = HTTPServerV6(("::", port), H)
    srv.serve_forever()


def serve_https(port, cert, key):
    class H(Handler):
        is_tls = True

    srv = HTTPServerV6(("::", port), H)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(certfile=cert, keyfile=key)
    srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    srv.serve_forever()


if __name__ == "__main__":
    cert = "/lab/shared/verifier.crt"
    key = "/lab/shared/verifier.key"
    t1 = threading.Thread(target=serve_http, args=(8080,), daemon=True)
    t1.start()
    serve_https(8443, cert, key)
