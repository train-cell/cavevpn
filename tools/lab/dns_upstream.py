#!/usr/bin/env python3
"""Minimal isolated lab DNS-over-TLS (DoT, RFC 7858) upstream responder.

Listens on port 853 (valid lab TLS cert for `dot.lab.test`) and port 854
(wrong-hostname cert `wrong.lab.test` for E06-02 negative TLS verification).
Answers synthetic test records without touching public DNS:
  ok.test          -> A 10.77.99.10 / AAAA fd77:99::10
  verifier.test    -> A 10.77.99.10 / AAAA fd77:99::10
  ipv6only.test    -> AAAA fd77:99::10
  blocked.test     -> A 10.77.99.200 (blocked by Unbound RPZ before reaching upstream!)
  malware.test     -> A 10.77.99.201 (blocked by Unbound RPZ!)
  ads-malware.test -> A 10.77.99.202 (blocked by Unbound RPZ!)
"""
import socket
import ssl
import struct
import threading

RECORDS_A = {
    "ok.test": socket.inet_aton("10.77.99.10"),
    "verifier.test": socket.inet_aton("10.77.99.10"),
    "blocked.test": socket.inet_aton("10.77.99.200"),
    "malware.test": socket.inet_aton("10.77.99.201"),
    "ads-malware.test": socket.inet_aton("10.77.99.202"),
}
RECORDS_AAAA = {
    "ok.test": socket.inet_pton(socket.AF_INET6, "fd77:99::10"),
    "verifier.test": socket.inet_pton(socket.AF_INET6, "fd77:99::10"),
    "ipv6only.test": socket.inet_pton(socket.AF_INET6, "fd77:99::10"),
}


def parse_qname(msg, offset=12):
    labels = []
    while offset < len(msg):
        ln = msg[offset]
        offset += 1
        if ln == 0:
            break
        labels.append(msg[offset:offset + ln].decode("ascii", errors="ignore").lower())
        offset += ln
    qtype, qclass = struct.unpack("!HH", msg[offset:offset + 4])
    return ".".join(labels), qtype, qclass, offset + 4


def build_response(query):
    tid = query[:2]
    qname, qtype, qclass, end = parse_qname(query)
    question = query[12:end]

    rdata = None
    if qtype == 1 and qname in RECORDS_A:
        rdata = RECORDS_A[qname]
    elif qtype == 28 and qname in RECORDS_AAAA:
        rdata = RECORDS_AAAA[qname]

    if rdata is not None:
        # QR=1, AA=1, RD=1, RA=1, RCODE=0
        header = tid + struct.pack("!HHHHH", 0x8580, 1, 1, 0, 0)
        answer = struct.pack("!HHHLH", 0xC00C, qtype, 1, 60, len(rdata)) + rdata
        return header + question + answer

    # NOERROR empty or NXDOMAIN
    if qname in RECORDS_A or qname in RECORDS_AAAA:
        header = tid + struct.pack("!HHHHH", 0x8580, 1, 0, 0, 0)
    else:
        header = tid + struct.pack("!HHHHH", 0x8583, 1, 0, 0, 0)
    return header + question


def handle_tls_client(conn):
    try:
        conn.settimeout(5)
        while True:
            hdr = conn.recv(2)
            if len(hdr) < 2:
                break
            length = struct.unpack("!H", hdr)[0]
            data = b""
            while len(data) < length:
                chunk = conn.recv(length - len(data))
                if not chunk:
                    break
                data += chunk
            if len(data) < 12:
                break
            resp = build_response(data)
            conn.sendall(struct.pack("!H", len(resp)) + resp)
    except Exception:
        pass
    finally:
        try:
            conn.close()
        except Exception:
            pass


def serve_dot(port, cert, key):
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(certfile=cert, keyfile=key)
    sock = socket.socket(socket.AF_INET6, socket.SOCK_STREAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
    sock.bind(("::", port))
    sock.listen(64)
    while True:
        c, _ = sock.accept()
        def wrap_and_run(raw):
            try:
                tls_conn = ctx.wrap_socket(raw, server_side=True)
                handle_tls_client(tls_conn)
            except Exception:
                try:
                    raw.close()
                except Exception:
                    pass
        threading.Thread(target=wrap_and_run, args=(c,), daemon=True).start()


if __name__ == "__main__":
    t_bad = threading.Thread(
        target=serve_dot,
        args=(854, "/lab/shared/wrong-dot.crt", "/lab/shared/wrong-dot.key"),
        daemon=True,
    )
    t_bad.start()
    serve_dot(853, "/lab/shared/dot.crt", "/lab/shared/dot.key")
