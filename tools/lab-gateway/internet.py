#!/usr/bin/env python3
"""The Internet of the lab: a web server that says which address it sees, a
steady stream, an echo service, and a signed root zone behind DNS over TLS.
Certificates and DNSSEC keys are made when the lab starts."""
import http.server
import os
import pathlib
import socket
import socketserver
import ssl
import subprocess
import threading
import time

LAB = pathlib.Path("/lab")
WEB4, WEB6, DNS4, DNS6 = "198.51.100.10", "2001:db8:100::10", "198.51.100.53", "2001:db8:100::53"
NAMES = ["web.example", "check.example", "doubleclick.net", "sub.doubleclick.net", "mouseflow.com", "news.example"]


def sh(cmd: str) -> None:
    subprocess.run(cmd, shell=True, check=True, cwd=LAB)


def prepare() -> None:
    ca = LAB / "ca.pem"
    if ca.exists():
        return
    sh("openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj '/CN=Lab CA' -keyout ca.key -out ca.pem 2>/dev/null")
    for name, addresses in (("dns.lab.example", (DNS4, DNS6)), ("check.example", (WEB4, WEB6)), ("wrong.lab.example", (DNS4, DNS6))):
        san = f"subjectAltName=DNS:{name}"
        sh(f"openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj '/CN={name}' -keyout {name}.key -out {name}.csr 2>/dev/null")
        sh(f"printf '{san}' > ext && openssl x509 -req -in {name}.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -extfile ext -out {name}.pem 2>/dev/null")
    zone = [". 300 IN SOA ns.example. admin.example. 1 3600 600 86400 300", ". 300 IN NS ns.example.", f"ns.example. 300 IN A {DNS4}"]
    for n in NAMES:
        zone += [f"{n}. 60 IN A {WEB4}", f"{n}. 60 IN AAAA {WEB6}"]
    # A public name that points into somebody's home has to be refused.
    zone.append("rebind.example. 60 IN A 192.168.1.1")
    (LAB / "root.zone").write_text("\n".join(zone) + "\n")
    sh("ldns-keygen -a ECDSAP256SHA256 . > zsk && ldns-keygen -a ECDSAP256SHA256 -k . > ksk")
    sh("ldns-signzone -f root.signed root.zone $(cat zsk) $(cat ksk) && cat $(cat ksk).key > root.key")
    sh("sed 's/web.example.\\t60\\tIN\\tA\\t.*/web.example.\\t60\\tIN\\tA\\t198.51.100.99/' root.signed > root.forged")
    sh("sed '/\\tIN\\tSOA\\t/s/ 1 3600 / 2 3600 /' root.signed > root.false && ! cmp -s root.signed root.false")


def resolver(kind: str) -> None:
    zone, name = {"forged": "root.forged", "false-root": "root.false"}.get(kind, "root.signed"), "wrong.lab.example" if kind == "wrong-name" else "dns.lab.example"
    (LAB / "dns.conf").write_text(f"""server:
  directory: "/lab"
  username: ""
  chroot: ""
  pidfile: "/lab/dns.pid"
  use-syslog: no
  interface: {DNS4}@853
  interface: {DNS6}@853
  interface: {DNS4}@53
  access-control: 0.0.0.0/0 allow
  access-control: ::/0 allow
  tls-service-key: "/lab/{name}.key"
  tls-service-pem: "/lab/{name}.pem"
  tls-port: 853
  module-config: "iterator"
  local-zone: "example." nodefault
auth-zone:
  name: "."
  zonefile: "/lab/{zone}"
  for-downstream: yes
  for-upstream: no
""")
    subprocess.run(["sh", "-c", "[ -f /lab/dns.pid ] && kill $(cat /lab/dns.pid); sleep 0.3; unbound -c /lab/dns.conf"], check=True)


def quad9() -> None:
    """The provider of the desktop's own filters, with the addresses and the
    name it has in the world, here inside the lab."""
    addresses = ("9.9.9.9", "149.112.112.112", "2620:fe::fe", "2620:fe::9")
    for a in addresses:
        sh(f"ip addr replace {a}/{128 if ':' in a else 32} dev core0" + (" nodad" if ":" in a else ""))
    sh("openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj '/CN=dns.quad9.net' -keyout quad9.key -out quad9.csr 2>/dev/null")
    sh("printf 'subjectAltName=DNS:dns.quad9.net' > ext && openssl x509 -req -in quad9.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -extfile ext -out quad9.pem 2>/dev/null")
    listen = "".join(f"  interface: {a}@853\n" for a in addresses)
    (LAB / "quad9.conf").write_text(f"""server:
  directory: "/lab"
  username: ""
  chroot: ""
  pidfile: "/lab/quad9.pid"
  use-syslog: no
{listen}  access-control: 0.0.0.0/0 allow
  access-control: ::/0 allow
  tls-service-key: "/lab/quad9.key"
  tls-service-pem: "/lab/quad9.pem"
  tls-port: 853
  module-config: "iterator"
  local-zone: "example." nodefault
remote-control:
  control-enable: no
auth-zone:
  name: "."
  zonefile: "/lab/root.signed"
  for-downstream: yes
  for-upstream: no
""")
    sh("unbound -c /lab/quad9.conf")


class Web(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self) -> None:
        if self.path == "/stream":
            self.send_response(200)
            self.end_headers()
            try:
                while True:
                    self.wfile.write(b"x" * 1000)
                    time.sleep(0.02)
            except OSError:
                return
        if self.path.startswith("/bytes/"):
            n = int(self.path[7:])
            self.send_response(200)
            self.send_header("Content-Length", str(n))
            self.end_headers()
            self.wfile.write(b"\0" * n)
            return
        lie = LAB / "lie"
        body = (lie.read_text().strip() if self.server.tls and lie.exists() else self.client_address[0].removeprefix("::ffff:")).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self) -> None:
        n = left = int(self.headers["Content-Length"])
        while left:
            left -= len(self.rfile.read(min(left, 65536)))
        self.send_response(200)
        self.send_header("Content-Length", str(len(str(n))))
        self.end_headers()
        self.wfile.write(str(n).encode())

    def log_message(self, *_: object) -> None:
        pass


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True
    tls = False

    def server_bind(self) -> None:
        # The library also asks a name server what its own address is called. Here
        # nobody answers, and six servers wait ten seconds each.
        socketserver.TCPServer.server_bind(self)
        self.server_name, self.server_port = self.server_address[:2]


class Server6(Server):
    address_family = socket.AF_INET6


def echo(family: int, address: str, port: int) -> None:
    s = socket.socket(family, socket.SOCK_DGRAM)
    s.bind((address, port))
    while True:
        data, who = s.recvfrom(2048)
        s.sendto(who[0].encode() + b" " + data[:64], who)


def main() -> None:
    prepare()
    resolver("signed")
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(LAB / "check.example.pem", LAB / "check.example.key")
    for cls, address in ((Server, WEB4), (Server6, WEB6)):
        plain, tls = cls((address, 80), Web), cls((address, 443), Web)
        tls.socket, tls.tls = ctx.wrap_socket(tls.socket, server_side=True, do_handshake_on_connect=False), True
        for s in (plain, tls, cls((address, 8081), Web)):
            threading.Thread(target=s.serve_forever, daemon=True).start()
    for family, address in ((socket.AF_INET, WEB4), (socket.AF_INET6, WEB6)):
        for port in (443, 7000):
            threading.Thread(target=echo, args=(family, address, port), daemon=True).start()
    (LAB / "ready").touch()
    threading.Event().wait()


if __name__ == "__main__":
    import sys
    if len(sys.argv) > 2 and sys.argv[1] == "resolver":
        resolver(sys.argv[2])
    elif sys.argv[1:] == ["quad9"]:
        quad9()
    else:
        main()
