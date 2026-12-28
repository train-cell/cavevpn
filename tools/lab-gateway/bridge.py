#!/usr/bin/env python3
"""Runs on the gateway of the lab and does what a browser there does. It reads
one JSON request per line and answers with one line. It keeps the cookie and
the request token like a browser would."""
from __future__ import annotations

import http.client
import json
import sys
import time
import uuid


class Browser:
    def __init__(self) -> None:
        self.cookie = self.csrf = ""
        self.conn: http.client.HTTPConnection | None = None

    def ask(self, method: str, path: str, body: object = None, head: dict[str, str] | None = None) -> dict:
        h = {"Host": "localhost:7879", "Origin": "http://localhost:7879", "Content-Type": "application/json", "X-CSRF-Token": self.csrf}
        if self.cookie:
            h["Cookie"] = self.cookie
        if method != "GET":
            h["Idempotency-Key"] = uuid.uuid4().hex
        h.update(head or {})
        raw = body if isinstance(body, str) else json.dumps(body) if body is not None else None
        for last in (False, True):
            try:
                if self.conn is None:
                    self.conn = http.client.HTTPConnection("127.0.0.1", 7879, timeout=100)
                begin = time.perf_counter()
                self.conn.request(method, path, raw, h)
                r = self.conn.getresponse()
                data = r.read()
                break
            except (OSError, http.client.HTTPException):
                self.conn = None
                if last:
                    raise
        ms = (time.perf_counter() - begin) * 1000
        if r.getheader("Connection") == "close":
            self.conn = None
        if c := r.getheader("Set-Cookie"):
            self.cookie = c.split(";")[0]
        try:
            value = json.loads(data)
        except ValueError:
            value = data.decode(errors="replace")
        if isinstance(value, dict) and value.get("csrfToken"):
            self.csrf = value["csrfToken"]
        return {"status": r.status, "body": value, "ms": ms}


tabs: dict[str, Browser] = {}
for line in sys.stdin:
    q = json.loads(line)
    try:
        tab = tabs.setdefault(q.get("tab", "main"), Browser())
        if n := q.get("repeat"):
            times = []
            for _ in range(n):
                out = tab.ask(q["method"], q["path"], q.get("body"), q.get("head"))
                if out["status"] != 200:
                    break  # a refusal is fast and says nothing about speed
                times.append(out["ms"])
                time.sleep(0.015)  # below the number of requests a second that the gateway answers
            else:
                out = {"status": 200, "body": sorted(times), "ms": 0}
        else:
            out = tab.ask(q["method"], q["path"], q.get("body"), q.get("head"))
    except Exception as e:  # noqa: BLE001 - the test wants to see it
        out = {"status": 0, "body": repr(e), "ms": 0}
    print(json.dumps(out), flush=True)
