#!/usr/bin/env python3
"""The player of the lab against a server on this computer. It needs no lab,
no privileges and about 25 seconds.

    python3 tools/lab-gateway/player_test.py
"""
from __future__ import annotations

import json
import os
import pathlib
import random
import select
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest

import player

PROGRAM = str(pathlib.Path(__file__).with_name("player.py"))


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def segment(at: float, took: float = 0.5, left: float = 16.0, **more: float) -> dict:
    return {"at": at, "lookup": 0.0, "connect": 0.0, "first": 0.01, "body": took - 0.01, "failed": 0.0, "again": 0, "took": took, "left": left, "seen": "203.0.113.9", "family": 4, **more}


def made_up(slow: dict, near: bool = True, far: bool = True) -> tuple[dict, dict]:
    """Forty good segments, one bad one, and probes that fail during it."""
    good = [segment(4.0 * i) for i in range(40)]
    bad = segment(160.0, 30.0, 0.0, **slow)
    video = {"segment": 4.0, "full": 24.0, "begin": 0.0, "end": 200.0, "startup": 1.0, "stalls": [[180.0, 190.0]], "segments": [*good, bad], "lost": []}
    probes = {"near": [[t, 1.0 if near or not 160 < t < 190 else None] for t in range(200)], "far": [[t, 20.0 if far or not 160 < t < 190 else None] for t in range(200)]}
    return video, probes


class Numbers(unittest.TestCase):
    def test_a_buffer_counts_the_time_without_a_picture(self) -> None:
        b = player.Buffer(0.0, 4.0, 8.0)
        b.add(1.0)
        self.assertIsNone(b.startup)
        b.add(2.0)
        self.assertEqual(b.startup, 2.0)
        self.assertEqual(b.add(6.0), 4.0)  # 8 came, 4 were shown
        b.add(20.0)  # the 8 seconds were over at 14
        self.assertFalse(b.playing)
        b.add(21.0)
        self.assertEqual(b.stalls, [(14.0, 21.0)])
        b.end(40.0)  # 8 more seconds, then nothing until the end
        self.assertEqual(b.stalls[1:], [(29.0, 40.0)])

    def test_each_stall_gets_its_real_reason(self) -> None:
        for slow, near, far, reason in (
            ({"lookup": 20.0, "body": 9.0}, True, True, "name lookup"),
            ({"connect": 20.0, "body": 9.0}, True, True, "new connection"),
            ({"first": 20.0, "body": 9.0}, True, True, "the server was slow to begin"),
            ({"failed": 20.0, "body": 9.0}, True, True, "a connection broke"),
            ({}, True, True, "slow segment"),
            ({}, True, False, "line"),
            ({"lookup": 20.0}, False, False, "tunnel"),
        ):
            video, probes = made_up(slow, near, far)
            r = player.judge(video, probes, [{"name": "loss", "from": 158.0, "to": 160.0}, {"name": "early", "from": 10.0, "to": 12.0}])
            self.assertEqual([(x["reason"], x["seconds"], x["during"]) for x in r["stalls"]], [(reason, 10.0, ["loss"])])
            self.assertEqual(r["slow_because"], {reason: 1})
        self.assertEqual(player.judge(*made_up({}, False), [], "home network")["stalls"][0]["reason"], "home network")
        # An exit that ignores pings is not to blame for everything.
        for far, reason in ((True, "slow segment"), (False, "line or tunnel")):
            video, probes = made_up({}, True, far)
            probes["near"] = [[t, None] for t, _ in probes["near"]]
            self.assertEqual(player.judge(video, probes, [])["stalls"][0]["reason"], reason)

    def test_growing_memory_is_seen(self) -> None:
        def samples(step: float) -> list[dict]:
            return [{"at": 60.0 * i, "cpu_s": 0.6 * i, "memory": 100e6 + step * i, "ages": {"w abc": i, "w gone": 500 + i}, "links": {"w": {"rx": 0, "rx_dropped": i}}, "counters": {"t drop": i}} for i in range(30)]
        self.assertFalse(player.use(samples(0), 1)["memory_mb"]["grows"])
        r = player.use(samples(2e6), 10)
        self.assertTrue(r["memory_mb"]["grows"])
        self.assertEqual((r["cpu_percent"], r["cpu_s_per_gbit"], r["oldest_handshake_s"], r["wireguard_lost_packets"], r["counters"]), (1.0, 1.74, 29, 29, {"t drop": 29}))


class Watching(unittest.TestCase):
    def setUp(self) -> None:
        self.dir = tempfile.TemporaryDirectory()
        self.port, self.started = free_port(), []
        self.server = subprocess.Popen([sys.executable, PROGRAM, "serve", "--address", "127.0.0.1", "--port", str(self.port)], stdout=subprocess.PIPE)
        assert self.server.stdout
        self.server.stdout.readline()

    def tearDown(self) -> None:
        self.server.send_signal(signal.SIGCONT)
        self.server.terminate()
        self.server.wait()
        assert self.server.stdout
        self.server.stdout.close()
        self.dir.cleanup()
        for p in self.started:
            p.kill()
            p.wait()

    def start(self, what: str, *more: str, seconds: float = 8, port: int = 0) -> tuple[subprocess.Popen, str]:
        out = f"{self.dir.name}/{what}{len(os.listdir(self.dir.name))}{time.monotonic_ns()}.json"
        self.started.append(subprocess.Popen([sys.executable, PROGRAM, what, "--seconds", str(seconds), "--out", out, "--port", str(port or self.port), *more]))
        return self.started[-1], out

    def result(self, started: tuple[subprocess.Popen, str]) -> dict:
        self.assertEqual(started[0].wait(timeout=30), 0)
        return json.loads(pathlib.Path(started[1]).read_text())

    def test_a_server_that_stops_is_a_stall_and_the_reason_is_the_line(self) -> None:
        small = ("--to", "localhost", "--family", "4", "--segment", "0.5", "--full", "2")
        videos = [self.start("play", "--kind", kind, "--rate", rate, *small) for kind, rate in (("tcp", "25"), ("udp", "8"))]
        probes = self.start("probe", "--far", "127.0.0.1", "--near", "127.0.0.1", "--every", "0.1")
        time.sleep(2.5)
        self.server.send_signal(signal.SIGSTOP)
        time.sleep(3.5)
        self.server.send_signal(signal.SIGCONT)
        signs = self.result(probes)
        self.assertTrue(signs["near_possible"])
        self.assertEqual(list(signs["seen"]), ["127.0.0.1"])
        for v in map(self.result, videos):
            r = player.judge(v, signs, [])
            self.assertEqual(len(r["stalls"]), 1, r)
            self.assertTrue(1 < r["stalls"][0]["seconds"] < 3.5, r["stalls"])
            self.assertEqual(r["stalls"][0]["reason"], "line")
            self.assertEqual((r["broken"], r["seen"]), ([], {"ipv4": {"127.0.0.1": r["segments"]}}))
            self.assertGreaterEqual(r["segments"], 11)
            self.assertLess(r["startup_s"], 1)

    def test_nothing_happens_on_a_good_day_and_lost_datagrams_are_asked_for_again(self) -> None:
        middle = free_port()
        loss = threading.Thread(target=self.lossy, args=(middle,), daemon=True)
        loss.start()
        good = self.start("play", "--kind", "tcp", "--rate", "25", "--to", "localhost", "--family", "4", "--segment", "0.5", "--full", "2", seconds=5)
        bad = self.start("play", "--kind", "udp", "--rate", "8", "--to", "localhost", "--family", "4", "--segment", "0.5", "--full", "2", seconds=5, port=middle)
        for v, again in ((self.result(good), False), (self.result(bad), True)):
            r = player.judge(v, {"near": [], "far": []}, [])
            self.assertEqual((r["stalls"], r["broken"]), ([], []))
            self.assertGreaterEqual(r["segments"], r["expected_at_least"])
            self.assertEqual(r["asked_again"] > 0, again)
        self.over = True

    over = False

    def lossy(self, port: int) -> None:
        """Every tenth datagram gets lost on the way back."""
        front, dice = socket.socket(socket.AF_INET, socket.SOCK_DGRAM), random.Random(1)
        front.bind(("127.0.0.1", port))
        ways: dict = {}
        while not self.over:
            for s in select.select([front, *ways.values()], [], [], 0.2)[0]:
                raw, who = s.recvfrom(2048)
                if s is front:
                    if who not in ways:
                        ways[who] = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                        ways[who].connect(("127.0.0.1", self.port))
                    ways[who].send(raw)
                elif dice.random() > 0.1:
                    front.sendto(raw, next(k for k, v in ways.items() if v is s))


if __name__ == "__main__":
    unittest.main()
