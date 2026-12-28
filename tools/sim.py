"""Deterministic simulation engine for demo and tests ONLY (P01-05).

Zero external traffic, zero privileged IPC. Reproduces:
- Happy-path connect/verify/commit
- Failure + strict BLOCKED state
- Delayed stale-generation callbacks (must be ignored)
- Event stream gaps and streamId change -> snapshot resync (E01-03)
- Duplicate idempotency keys with same vs different payload (E01-02)
"""


class Clock:
    def __init__(self, start=0):
        self.t = start

    def now(self):
        return self.t

    def advance(self, dt):
        assert dt >= 0
        self.t += dt


class FakeNetwork:
    def __init__(self):
        self.sent = []
        self.blocked = False

    def send(self, packet):
        if self.blocked:
            return False
        self.sent.append(packet)
        return True

    def drop_all(self):
        self.sent.clear()


class EventStreamConsumer:
    """Enforces E01-03: detects sequence gaps and streamId changes -> resync."""

    def __init__(self, stream_id, last_seq=0):
        self.stream_id = stream_id
        self.last_seq = last_seq
        self.resync_count = 0
        self.applied = []

    def receive(self, ev):
        if ev["streamId"] != self.stream_id:
            self.stream_id = ev["streamId"]
            self.last_seq = ev["sequence"]
            self.resync_count += 1
            self.applied.append(("RESYNC_STREAM", ev["sequence"]))
            return "resync"
        seq = ev["sequence"]
        if seq <= self.last_seq:
            return "ignored_duplicate_or_old"
        if seq != self.last_seq + 1:
            self.resync_count += 1
            self.last_seq = seq
            self.applied.append(("RESYNC_GAP", seq))
            return "resync"
        self.last_seq = seq
        self.applied.append(("APPLIED", seq))
        return "applied"


class MockAgent:
    def __init__(self, clock, net):
        self.clock = clock
        self.net = net
        self.generation = 1
        self.revision = 1
        self.state = "OFF"
        self.idempotency = {}
        self.script = []

    def submit(self, idem_key, payload):
        if idem_key in self.idempotency:
            prev_payload, op_id = self.idempotency[idem_key]
            if prev_payload == payload:
                return ("ok", op_id, False)
            return ("conflict", None, False)
        op_id = f"op-{len(self.idempotency) + 1:04d}"
        self.idempotency[idem_key] = (payload, op_id)
        return ("ok", op_id, True)

    def queue(self, at, event, generation=None):
        self.script.append((at, event, generation))

    def run(self):
        log = []
        for at, ev, gen in sorted(self.script, key=lambda x: x[0]):
            if at > self.clock.now():
                self.clock.advance(at - self.clock.now())
            if gen is not None and gen < self.generation:
                log.append({"at": self.clock.now(), "event": ev, "status": "ignored_stale_generation"})
                continue
            if ev == "cancel":
                self.generation += 1
                self.state = "OFF"
            elif ev == "connect.start":
                self.state = "CONNECTING"
            elif ev == "verify.ok":
                self.state = "EXIT_ACTIVE"
                self.revision += 1
            elif ev == "verify.fail":
                self.state = "BLOCKED"
                self.net.blocked = True
            self.net.send({"at": self.clock.now(), "event": ev, "gen": self.generation})
            log.append({"at": self.clock.now(), "event": ev, "state": self.state, "gen": self.generation})
        return log


def run():
    clock = Clock()
    net = FakeNetwork()
    agent = MockAgent(clock, net)
    agent.queue(0, "connect.start", 1)
    agent.queue(2, "cancel", 1)
    agent.queue(5, "verify.ok", 1)  # delayed callback from cancelled generation 1 -> MUST be ignored!
    events = agent.run()
    assert agent.state == "OFF", f"stale generation reopened connection: {agent.state}"

    # Failure scenario
    agent2 = MockAgent(Clock(), FakeNetwork())
    agent2.queue(0, "connect.start", 1)
    agent2.queue(3, "verify.fail", 1)
    agent2.run()
    assert agent2.state == "BLOCKED" and agent2.net.blocked

    # E01-03 stream gap + streamId change
    consumer = EventStreamConsumer("s1", last_seq=39)
    assert consumer.receive({"streamId": "s1", "sequence": 40}) == "applied"
    assert consumer.receive({"streamId": "s1", "sequence": 42}) == "resync"
    assert consumer.receive({"streamId": "s1", "sequence": 41}) == "ignored_duplicate_or_old"
    assert consumer.receive({"streamId": "s2", "sequence": 1}) == "resync"
    assert consumer.resync_count == 2

    print("SIMULATION: clock=", clock.now(), "events=", len(events), "resyncs=", consumer.resync_count, "ok=True")
    return 0
