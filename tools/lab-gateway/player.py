#!/usr/bin/env python3
"""A made-up video and somebody who watches it.

    player.py serve   sends segments over TCP and over UDP, and echoes probes
    player.py play    fetches segments, keeps a buffer and notes every stall
    player.py probe   asks the far server and the near end for a sign of life
    player.py watch   notes what the VPN on this machine uses and loses

The programs run inside the lab and write JSON. The second half of this file
runs outside: it reads those files and says why the picture stood still.
"""
from __future__ import annotations

import argparse
import http.client
import http.server
import json
import os
import re
import select
import signal
import socket
import statistics
import struct
import subprocess
import threading
import time

SEGMENT = 4.0  # seconds of video in one segment
READY = 2 * SEGMENT  # so much has to be there before the picture moves
FULL = 6 * SEGMENT  # nobody fetches further ahead than this
RENEW = 5  # segments until the next lookup and connection, as with a real service that moves between its servers
CHUNK = 1200  # bytes in one datagram, as in QUIC
AT_ONCE = 16  # datagrams one request asks for
PATIENCE = 6.0  # seconds without a byte until a connection counts as broken

stop = threading.Event()


# ------------------------------------------------------------------ server


class Web(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    block = bytes(1 << 18)

    def do_GET(self) -> None:
        left = int(self.path.rsplit("/", 1)[1])
        self.send_response(200)
        self.send_header("Content-Length", str(left))
        self.send_header("X-Seen", self.client_address[0].replace("::ffff:", ""))
        self.end_headers()
        try:
            while left:
                left -= self.connection.send(memoryview(self.block)[:min(left, len(self.block))])
        except OSError:
            self.close_connection = True

    def log_message(self, *_: object) -> None:
        pass


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True
    request_queue_size = 64

    def __init__(self, address: str, port: int) -> None:
        self.address_family = family(address)
        super().__init__((address, port), Web)


def family(address: str) -> int:
    return socket.AF_INET6 if ":" in address else socket.AF_INET


def packed(address: str) -> bytes:
    return socket.inet_pton(family(address), address).rjust(16, b"\0")


def unpacked(raw: bytes) -> str:
    return socket.inet_ntop(socket.AF_INET, raw[12:]) if raw[:12] == bytes(12) else socket.inet_ntop(socket.AF_INET6, raw)


def datagrams(address: str, port: int) -> None:
    """P is a probe and comes back. G asks for pieces of a segment. The server
    remembers nothing, so whoever misses a piece asks for it again."""
    s = socket.socket(family(address), socket.SOCK_DGRAM)
    for option in (socket.SO_RCVBUF, socket.SO_SNDBUF):
        s.setsockopt(socket.SOL_SOCKET, option, 1 << 22)
    s.bind((address, port))
    filling = bytes(CHUNK)
    while True:
        data, who = s.recvfrom(2048)
        seen = packed(who[0])
        try:
            if data[:1] == b"P":
                s.sendto(data[:9] + seen, who)
            elif data[:1] == b"G":
                segment, = struct.unpack_from("!I", data, 1)
                for i in struct.unpack(f"!{(len(data) - 5) // 4}I", data[5:]):
                    s.sendto(struct.pack("!II", segment, i) + seen + filling, who)
        except (OSError, struct.error):
            continue


def serve(o: argparse.Namespace) -> None:
    for address in o.address:
        for port in o.port:
            threading.Thread(target=Server(address, port).serve_forever, daemon=True).start()
            threading.Thread(target=datagrams, args=(address, port), daemon=True).start()
    print("ready", flush=True)
    stop.wait()


# ------------------------------------------------------------------ player


class Buffer:
    """What a player has ready to show. The time comes from outside."""

    def __init__(self, now: float, segment: float = SEGMENT, ready: float = READY) -> None:
        self.segment, self.ready = segment, ready
        self.begin = self.at = now
        self.level, self.playing = 0.0, False
        self.startup: float | None = None
        self.dry: float | None = None  # since when the picture stands still
        self.stalls: list[tuple[float, float]] = []

    def pass_time(self, now: float) -> None:
        if self.playing:
            self.level -= now - self.at
            if self.level < 0:
                self.dry, self.level, self.playing = now + self.level, 0.0, False
        self.at = now

    def add(self, now: float) -> float:
        """One more segment is here. Says how much was left before it came."""
        self.pass_time(now)
        left = self.level
        self.level += self.segment
        if not self.playing and self.level >= self.ready:
            self.playing = True
            if self.startup is None:
                self.startup = now - self.begin
            elif self.dry is not None:
                self.stalls.append((self.dry, now))
            self.dry = None
        return left

    def end(self, now: float) -> None:
        self.pass_time(now)
        if self.dry is not None:
            self.stalls.append((self.dry, now))


class Lost(Exception):
    """An attempt failed. The step it failed in is its text."""


class Source:
    """Where segments come from. Each step has its own time."""

    def __init__(self, name: str, port: int, kind: int, families: list[int]) -> None:
        self.name, self.port, self.kind, self.families = name, port, kind, families
        self.s: socket.socket | None = None
        self.used = self.renewed = 0
        self.family = 0

    def open(self, step: dict) -> None:
        if self.s is not None and self.used < RENEW:
            return
        self.close()
        self.family = self.families[self.renewed % len(self.families)]
        self.renewed += 1
        t = time.monotonic()
        try:
            found = socket.getaddrinfo(self.name, self.port, socket.AF_INET6 if self.family == 6 else socket.AF_INET, self.kind)
        except OSError:
            raise Lost("lookup") from None
        finally:
            step["lookup"] += time.monotonic() - t
        t = time.monotonic()
        s = socket.socket(found[0][0], self.kind)
        try:
            if self.kind == socket.SOCK_DGRAM:
                s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 1 << 22)
            s.settimeout(PATIENCE)
            s.connect(found[0][4])
        except OSError:
            s.close()
            raise Lost("connect") from None
        finally:
            step["connect"] += time.monotonic() - t
        self.s, self.used = s, 0

    def close(self) -> None:
        if self.s is not None:
            self.s.close()
        self.s = None

    def fetch(self, number: int, size: int, step: dict) -> str:
        """One segment. Gives the address the server saw."""
        self.open(step)
        try:
            seen = (self.pieces if self.kind == socket.SOCK_DGRAM else self.stream)(number, size, step)
        except (OSError, http.client.HTTPException):
            self.close()
            raise Lost("first" if "first" not in step["done"] else "body") from None
        self.used += 1
        return seen

    def stream(self, number: int, size: int, step: dict) -> str:
        assert self.s
        t = time.monotonic()
        self.s.sendall(f"GET /{number}/{size} HTTP/1.1\r\nHost: {self.name}\r\n\r\n".encode())
        r = http.client.HTTPResponse(self.s)
        r.begin()
        seen, left = r.getheader("X-Seen") or "", size
        step["first"] += time.monotonic() - t
        step["done"].append("first")
        t = time.monotonic()
        while left:
            n = len(r.read(min(left, 1 << 16)))
            if not n:
                raise OSError("too short")
            left -= n
        step["body"] += time.monotonic() - t
        return seen

    def pieces(self, number: int, size: int, step: dict) -> str:
        assert self.s
        missing = set(range(-(-size // CHUNK)))
        waiting: dict[int, tuple[float, list[int]]] = {}  # first piece of a request, until when, which pieces
        fresh = sorted(missing, reverse=True)
        begin = heard = time.monotonic()
        round_trip, seen = 0.2, ""
        while missing:
            now = time.monotonic()
            if now - heard > PATIENCE:
                raise OSError("silence")
            for key in [k for k, (until, _) in waiting.items() if until < now]:
                again = [i for i in waiting.pop(key)[1] if i in missing]
                step["again"] += len(again)
                fresh += reversed(again)
            while fresh and len(waiting) < 8:
                ask = [fresh.pop() for _ in range(min(AT_ONCE, len(fresh)))]
                self.s.send(b"G" + struct.pack(f"!I{len(ask)}I", number, *ask))
                waiting[ask[0]] = now + max(0.15, 4 * round_trip), ask
            if not select.select([self.s], [], [], 0.01)[0]:
                continue
            raw = self.s.recv(2048)
            heard = time.monotonic()
            which, i = struct.unpack_from("!II", raw)
            if which != number or i not in missing:
                continue
            if not seen:
                seen, round_trip = unpacked(raw[8:24]), heard - begin
                step["first"] += round_trip
                step["done"].append("first")
            missing.discard(i)
            for key, (_, ask) in list(waiting.items()):
                if i in ask:
                    ask.remove(i)
                    # The others left the server at the same moment, so what
                    # does not follow at once got lost.
                    waiting[key] = heard + max(0.03, 2 * round_trip), ask
                    if not ask:
                        del waiting[key]
                    break
        step["body"] += time.monotonic() - begin - round_trip
        return seen


def play(o: argparse.Namespace) -> None:
    size = int(o.rate * 1e6 / 8 * o.segment)
    source = Source(o.to, o.port, socket.SOCK_DGRAM if o.kind == "udp" else socket.SOCK_STREAM, o.family)
    wait_until(o.begin)
    # Clocks of different machines meet in time.time, which must not jump here.
    shift = time.time() - time.monotonic()
    clock = lambda: time.monotonic() + shift  # noqa: E731
    buffer, end = Buffer(clock(), o.segment, 2 * o.segment), o.begin + o.seconds
    segments, lost = [], []
    while clock() < end and not stop.is_set():
        buffer.pass_time(clock())
        if (ahead := buffer.level - (o.full - o.segment)) > 0:
            stop.wait(min(ahead, max(0.0, end - clock())))
            continue
        step: dict = {"at": round(clock(), 3), "lookup": 0.0, "connect": 0.0, "first": 0.0, "body": 0.0, "failed": 0.0, "again": 0}
        while not stop.is_set() and clock() < end:
            t, step["done"] = clock(), []
            try:
                seen = source.fetch(len(segments), size, step)
                break
            except Lost as e:
                step["failed"] += clock() - t
                lost.append({"at": round(clock(), 3), "in": str(e)})
                stop.wait(0.2)
        else:
            break
        del step["done"]
        now = clock()
        segments.append({**{k: round(v, 4) if isinstance(v, float) else v for k, v in step.items()}, "took": round(now - step["at"], 4), "left": round(buffer.add(now), 3), "seen": seen, "family": source.family})
    buffer.end(min(clock(), end))
    write(o.out, {"kind": o.kind, "rate": o.rate, "segment": o.segment, "full": o.full, "begin": o.begin, "end": min(clock(), end), "startup": buffer.startup,
                  "stalls": [[round(a, 3), round(b, 3)] for a, b in buffer.stalls], "segments": segments, "lost": lost})


# ------------------------------------------------------------------ signs of life


def pinger(address: str) -> socket.socket | None:
    proto = socket.IPPROTO_ICMPV6 if ":" in address else socket.IPPROTO_ICMP
    for kind in (socket.SOCK_DGRAM, socket.SOCK_RAW):
        try:
            s = socket.socket(family(address), kind, proto)
            s.connect((address, 0))
            return s
        except OSError:
            continue
    return None


def checksum(raw: bytes) -> int:
    n = sum(struct.unpack(f"!{len(raw) // 2}H", raw))
    n = (n >> 16) + (n & 0xffff)
    return ~(n + (n >> 16)) & 0xffff


def probe(o: argparse.Namespace) -> None:
    """One socket for the whole time, so a connection that is cut would show."""
    far = socket.socket(family(o.far), socket.SOCK_DGRAM)
    far.connect((o.far, o.port))
    near = pinger(o.near) if o.near else None
    sent: dict[str, dict[int, tuple[float, float]]] = {"far": {}, "near": {}}
    back: dict[str, dict[int, float]] = {"far": {}, "near": {}}
    seen: dict[str, int] = {}
    wait_until(o.begin)
    end, n, turn = time.time() + o.seconds, 0, time.monotonic()
    mark = os.urandom(4)
    while time.time() < end and not stop.is_set():
        for name, s, due in (("far", far, True), ("near", near, n % 2 == 0)):
            if s is None or not due:
                continue
            body = struct.pack("!I", n) + mark
            if name == "far":
                raw = b"P" + body
            elif family(o.near) == socket.AF_INET6:
                raw = struct.pack("!BBHHH", 128, 0, 0, 7, n & 0xffff) + body
            else:
                raw = struct.pack("!BBHHH", 8, 0, 0, 7, n & 0xffff) + body
                raw = raw[:2] + struct.pack("!H", checksum(raw)) + raw[4:]
            sent[name][n] = time.time(), time.monotonic()
            try:
                s.send(raw)
            except OSError:
                pass  # no way at this moment, so it stays without an answer
        n, turn = n + 1, turn + o.every
        while (left := turn - time.monotonic()) > 0:
            for s in select.select([x for x in (far, near) if x], [], [], left)[0]:
                try:
                    raw = s.recv(2048)
                except OSError:
                    continue
                now, at = time.monotonic(), raw.find(mark)
                # A raw socket also shows our own question to ourselves.
                if at < 4 or s is near and raw[at - 12] not in (0, 129):
                    continue
                name, number = "far" if s is far else "near", struct.unpack_from("!I", raw, at - 4)[0]
                if number in sent[name] and number not in back[name]:
                    back[name][number] = now - sent[name][number][1]
                    if s is far:
                        who = unpacked(raw[9:25])
                        seen[who] = seen.get(who, 0) + 1
    write(o.out, {"every": o.every, "seen": seen, "near_possible": near is not None,
                  **{name: [[round(t, 3), round(back[name][i] * 1000, 3) if i in back[name] else None] for i, (t, _) in sorted(sent[name].items())] for name in sent}})


# ------------------------------------------------------------------ what the VPN uses


def said(*words: str) -> str:
    return subprocess.run(words, capture_output=True, text=True, check=False).stdout


def look(units: list[str]) -> dict:
    out: dict = {"at": round(time.time(), 3), "links": {}, "ages": {}, "cpu_s": 0.0, "memory": 0, "counters": {}}
    for inside in [[], *(["ip", "netns", "exec", n] for n in re.findall(r"^(cavevpn\S*)", said("ip", "netns"), re.M))]:
        for link in json.loads(said(*inside, "ip", "-j", "-s", "link", "show", "type", "wireguard") or "[]"):
            if not link.get("ifname"):
                continue
            s = link["stats64"]
            out["links"][link["ifname"]] = {"rx": s["rx"]["bytes"], "tx": s["tx"]["bytes"], **{f"{way}_{what}": s[way][what] for way in ("rx", "tx") for what in ("errors", "dropped")}}
        # Not "dump": that would print the private key.
        for line in said(*inside, "wg", "show", "all", "latest-handshakes").splitlines():
            link, peer, when = line.split("\t")
            if int(when):
                out["ages"][f"{link} {peer[:6]}"] = round(time.time() - int(when))
        for x in json.loads(said(*inside, "nft", "-j", "list", "counters") or '{"nftables": []}')["nftables"]:
            if c := x.get("counter"):
                name = f"{c['table']} {c['name']}"
                out["counters"][name] = out["counters"].get(name, 0) + c["packets"]
    for group in {g for g in said("systemctl", "show", "-p", "ControlGroup", "--value", *units).split() if g != "/"}:
        try:
            with open(f"/sys/fs/cgroup{group}/cpu.stat") as f:
                out["cpu_s"] += int(re.search(r"usage_usec (\d+)", f.read()).group(1)) / 1e6  # type: ignore[union-attr]
            with open(f"/sys/fs/cgroup{group}/memory.stat") as f:
                out["memory"] += int(re.search(r"^anon (\d+)", f.read(), re.M).group(1))  # type: ignore[union-attr]
        except OSError:
            continue
    return out


def watch(o: argparse.Namespace) -> None:
    seen, end = [], o.begin + o.seconds
    wait_until(o.begin)
    while not stop.is_set():
        seen.append(look(o.unit))
        if time.time() >= end:
            break
        stop.wait(min(o.every, max(0.0, end - time.time())))
    write(o.out, seen)


def wait_until(when: float) -> None:
    stop.wait(max(0.0, when - time.time()))


def write(path: str, value: object) -> None:
    with open(path + ".new", "w") as f:
        json.dump(value, f, separators=(",", ":"))
    os.replace(path + ".new", path)


# ------------------------------------------------------------------ outside the lab: what it means


def share(values: list[float], part: float) -> float | None:
    """The value that this part of all stays below."""
    v = sorted(values)
    return round(v[min(len(v) - 1, int(len(v) * part))], 2) if v else None


def unanswered(probes: list, since: float, until: float) -> float:
    """An answer that comes after a second helps nobody who watches."""
    asked = [ms for t, ms in probes if since <= t <= until]
    return sum(ms is None or ms > 1000 for ms in asked) / len(asked) if asked else 0.0


WORDS = {"lookup": "name lookup", "connect": "new connection", "first": "the server was slow to begin", "body": "slow segment", "failed": "a connection broke"}


def why(video: dict, probes: dict, since: float, until: float, near: str = "tunnel") -> tuple[str, dict]:
    """The reason for a slow moment, and the numbers it rests on. Whoever does
    not answer at the near end explains everything behind it."""
    inside = [s for s in video["segments"] if s["at"] <= until and s["at"] + s["took"] >= since]
    usual = {k: statistics.median(s[k] for s in video["segments"]) if video["segments"] else 0.0 for k in WORDS}
    extra = {k: round(sum(max(0.0, s[k] - usual[k]) for s in inside), 3) for k in WORDS}
    # A near end that never answers, such as an exit that ignores pings, says
    # nothing. Then the tunnel and the line cannot be told apart.
    silent = not any(ms is not None for _, ms in probes["near"])
    gone = {"near": None if silent else round(unanswered(probes["near"], since, until), 3), "far": round(unanswered(probes["far"], since, until), 3)}
    numbers = {"seconds_more_than_usual": extra, "probes_unanswered": gone}
    if (gone["near"] or 0) >= 0.1:
        return near, numbers
    if gone["far"] >= 0.1:
        return f"line or {near}" if silent else "line", numbers
    if not inside or max(extra.values()) <= 0:
        return "unknown", numbers
    return WORDS[max(extra, key=lambda k: extra[k])], numbers


def judge(video: dict, probes: dict, events: list[dict], near: str = "tunnel") -> dict:
    """One video in numbers: how it played, and each slow moment with its reason."""
    segments, stalls = video["segments"], []

    def moment(a: float, b: float) -> dict:
        # The buffer was drained by what came before it was empty.
        since = max([s["at"] for s in segments if s["at"] < a and s["left"] >= video["full"] - 3 * video["segment"]] or [video["begin"]])
        reason, numbers = why(video, probes, since, b, near)
        during = [e["name"] for e in events if e["from"] <= b and e["to"] + 30 >= since]
        return {"at_s": round(a - video["begin"], 1), "seconds": round(b - a, 2), "reason": reason, "during": during, **numbers}

    stalls = [moment(a, b) for a, b in video["stalls"]]
    slow = [s for s in segments if s["took"] > video["segment"]]
    reasons: dict[str, int] = {}
    for s in slow:
        reason = why(video, probes, s["at"], s["at"] + s["took"], near)[0]
        reasons[reason] = reasons.get(reason, 0) + 1
    seen: dict[str, dict[str, int]] = {}
    for s in segments:
        one = seen.setdefault(f"ipv{s['family']}", {})
        one[s["seen"]] = one.get(s["seen"], 0) + 1
    fresh = [s for s in segments if s["connect"] or s["lookup"]]
    wanted = (video["end"] - video["begin"]) / video["segment"]
    return {
        "segments": len(segments), "expected_at_least": int(wanted) - 1, "startup_s": round(video["startup"], 2) if video["startup"] is not None else None,
        "stalls": stalls, "stalled_s": round(sum(x["seconds"] for x in stalls), 2),
        "lowest_buffer_s": min((s["left"] for s in segments[2:]), default=None),
        "slow_segments": len(slow), "slow_because": reasons, "broken": video["lost"], "asked_again": sum(s["again"] for s in segments), "seen": seen,
        "segment_s": {"p50": share([s["took"] for s in segments], .5), "p95": share([s["took"] for s in segments], .95)},
        "lookup_ms": {"p50": share([s["lookup"] * 1000 for s in fresh], .5), "p95": share([s["lookup"] * 1000 for s in fresh], .95), "n": len(fresh)},
        "connect_ms": {"p50": share([s["connect"] * 1000 for s in fresh], .5), "p95": share([s["connect"] * 1000 for s in fresh], .95)},
    }


def delay(probes: list) -> dict:
    got = [ms for _, ms in probes if ms is not None]
    return {"n": len(got), "unanswered": len(probes) - len(got), "p50_ms": share(got, .5), "p95_ms": share(got, .95)}


def use(samples: list[dict], units: float) -> dict:
    """What a machine used from the first sample to the last one."""
    first, last = samples[0], samples[-1]
    third = max(1, len(samples) // 3)
    a, b = (statistics.median(s["memory"] for s in part) / 1e6 for part in (samples[:third], samples[-third:]))
    lost = lambda s: sum(v for x in s["links"].values() for k, v in x.items() if k.endswith(("errors", "dropped")))  # noqa: E731
    took = last["cpu_s"] - first["cpu_s"]
    ages: dict[str, list[int]] = {}
    for s in samples:
        for peer, age in s["ages"].items():
            ages.setdefault(peer, []).append(age)
    return {
        "samples": len(samples), "memory_mb": {"first": round(first["memory"] / 1e6, 1), "last": round(last["memory"] / 1e6, 1), "early": round(a, 1), "late": round(b, 1), "grows": b - a > max(5.0, a / 10)},
        "cpu_percent": round(100 * took / max(1e-9, last["at"] - first["at"]), 3), "cpu_s_per_gbit": round(took / units, 4) if units else None,
        # A key lives for 180 s. Whoever was gone before the start does not count.
        "oldest_handshake_s": max((max(v) for v in ages.values() if min(v) <= 180), default=None),
        "wireguard_lost_packets": lost(last) - lost(first),
        "counters": {k: v - first["counters"].get(k, 0) for k, v in last["counters"].items() if v - first["counters"].get(k, 0)},
    }


def table(r: dict) -> str:
    """The result for people."""
    n = lambda v, unit="": "-" if v is None else f"{v}{unit}"  # noqa: E731
    rows = [f"# A video of {r['minutes']:g} minutes on every path", "", f"**{r['warning']}**", "", r["conditions"]["text"], "",
            "| Path | Address | Video | Stalls | Lowest buffer | Start | Segment p95 | Slow segments | Packets outside |", "|---|---|---|---|---|---|---|---|---|"]
    for name, p in r["paths"].items():
        for kind, v in p["videos"].items():
            because = ", ".join(f"{k} {c}" for k, c in v["slow_because"].items())
            rows.append(f"| {name} | {', '.join(a for x in v['seen'].values() for a in x)} | {kind} | {len(v['stalls'])} ({v['stalled_s']} s) | {n(v['lowest_buffer_s'], ' s')} | {n(v['startup_s'], ' s')} | {n(v['segment_s']['p95'], ' s')} | {v['slow_segments']}{f' ({because})' if because else ''} | {n(p['outside_tunnel'])} |")
    rows += ["", "| Path | Speed on the line | Of the comparison | Speed without the line | Delay added, quiet p50 / p95 | Delay added, during the video p50 / p95 | CPU per Gbit more than the comparison, on the line / without it |", "|---|---|---|---|---|---|---|"]
    for name, p in r["paths"].items():
        s, d = p["speed"], p["delay_added"]
        rows.append(f"| {name} | {n(s['line']['mbit'])} Mbit/s | {n(s['line']['percent'], ' %')} | {n(s['open']['mbit'])} Mbit/s | {n(d['quiet']['p50_ms'])} / {n(d['quiet']['p95_ms'])} ms | {n(d['video']['p50_ms'])} / {n(d['video']['p95_ms'])} ms | {n(s['line']['cpu_s_per_gbit_more'])} / {n(s['open']['cpu_s_per_gbit_more'])} s |")
    rows += ["", "The delay is compared with a machine on the same line and outside every tunnel. The processor time covers the whole computer: the device, the gateway, the exit and the simulated provider together, and what other work made of it at that moment."]
    rows += ["", "| Machine | Memory early / late | Grows | CPU of the services, without WireGuard in the kernel | Oldest handshake | Packets lost by WireGuard |", "|---|---|---|---|---|---|"]
    for name, m in r["machines"].items():
        rows.append(f"| {name} | {m['memory_mb']['early']} / {m['memory_mb']['late']} MB | {'yes' if m['memory_mb']['grows'] else 'no'} | {m['cpu_percent']} % of one core | {n(m['oldest_handshake_s'], ' s')} | {m['wireguard_lost_packets']} |")
    rows += ["", "What happened on purpose:", ""] + [f"- after {e['at_s']} s: {e['name']}, {e['seconds']} s" for e in r["events"]]
    rows += ["", "Why the picture stood still:", ""]
    causes = [f"- {name}, {kind}, after {x['at_s']} s for {x['seconds']} s: {x['reason']}{' (during: ' + ', '.join(x['during']) + ')' if x['during'] else ''}" for name, p in r["paths"].items() for kind, v in p["videos"].items() for x in v["stalls"]]
    return "\n".join(rows + (causes or ["- It never did."]) + [""])


def main() -> None:
    a = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    s = a.add_subparsers(dest="what", required=True)
    x = s.add_parser("serve")
    x.add_argument("--address", action="append", required=True)
    x.add_argument("--port", action="append", type=int, required=True)
    for name in ("play", "probe", "watch"):
        x = s.add_parser(name)
        x.add_argument("--begin", type=float, default=0.0, help="seconds since 1970")
        x.add_argument("--seconds", type=float, required=True)
        x.add_argument("--out", required=True)
        if name == "play":
            x.add_argument("--kind", choices=("tcp", "udp"), default="tcp")
            x.add_argument("--rate", type=float, required=True, help="Mbit/s")
            x.add_argument("--to", required=True)
            x.add_argument("--port", type=int, required=True)
            x.add_argument("--family", type=int, action="append", choices=(4, 6), required=True)
            x.add_argument("--segment", type=float, default=SEGMENT)
            x.add_argument("--full", type=float, default=FULL)
        elif name == "probe":
            x.add_argument("--far", required=True)
            x.add_argument("--port", type=int, required=True)
            x.add_argument("--near")
            x.add_argument("--every", type=float, default=0.2)
        else:
            x.add_argument("--unit", action="append", required=True)
            x.add_argument("--every", type=float, default=15.0)
    o = a.parse_args()
    if getattr(o, "begin", None) == 0.0:
        o.begin = time.time()
    for sig in (signal.SIGTERM, signal.SIGINT):
        signal.signal(sig, lambda *_: stop.set())
    {"serve": serve, "play": play, "probe": probe, "watch": watch}[o.what](o)


if __name__ == "__main__":
    main()
