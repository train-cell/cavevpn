#!/usr/bin/env python3
"""Tries the real package of Cave VPN on a real macOS: a hosted machine of GitHub that is thrown away afterwards.

    sudo python3 tools/real-systems/macos.py run --package X.pkg --tools FOLDER --out FOLDER --user NAME

It installs the package, connects, breaks things and removes everything, and compares the system before and after.
.github/workflows/real-systems.yml starts it.

The other computer (tools/real-systems/exit) sits behind a fake network card of its own, feth77, so the exit is outside
like one on the Internet. IPv6 has no other way out on these machines, so for IPv6 that card is the whole Internet. For
IPv4 the way to GitHub stays the ordinary one. While the VPN is on, the guard stops that as well, which is the point. So
every phase is short, and a process of its own opens the network again when one takes too long.

Leaks are counted by tcpdump on both cards, below PF and outside the program under test. One phase takes the guard away
on purpose and has to see them. Two look at connections that are older than the guard, because PF does not decide about
all of them: one with a state passes without a rule, and a program with a network stack of its own goes around PF.
"""
import argparse
import contextlib
import ctypes
import errno
import json
import os
import re
import signal
import socket
import stat
import subprocess
import sys
import threading
import time
import traceback
import urllib.request
import uuid
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import common  # noqa: E402 - needs the path above
from common import EXIT, WEB4, WEB6, Failed, NotProvoked, Report, Watchdog, check, difference, port, until  # noqa: E402

LABEL = "io.github.train-cell.cavevpn.agent"
PACKAGE = "io.github.train-cell.cavevpn"
STORE, KEYCHAIN = "io.github.train-cell.cavevpn.store", "/Library/Keychains/System.keychain"
HOME = "/Library/Application Support/Cave VPN"
AGENT, CAVEVPN = f"{HOME}/bin/cavevpn-agent", "/usr/local/bin/cavevpn"
PLIST = f"/Library/LaunchDaemons/{LABEL}.plist"
SOCKET = "/var/run/cavevpn/agent.sock"
ANCHOR, TUNNEL = "com.apple/000.cavevpn", "utun4300"
SERVICE = "State:/Network/Service/0F7E2C1A-6B1D-4C52-9A38-CAFE00000001"
NEAR, FAR = "feth77", "feth78"  # our end of the cable, and that of the other computer
INSIDE4, INSIDE6 = "10.77.201.2", "fd77:0:201::2"
OUTSIDE4, OUTSIDE6 = "172.31.77.2", "fd77::2"
# For so long the service may say EXIT_ACTIVE while nothing comes back. It wants 10 seconds without a byte and reads the counters every
# 3 seconds (internal/engine/silence.go). So it sees the last byte up to one reading late, and notices the full 10 seconds up to one
# reading late: 10 + 2 x 3 = 16. On a loaded virtual machine a reading can come a second later, which makes 18, and the test asks for
# the state only now and then, which makes 19. Four deaths on a hosted Mac took 13.0, 14.6, 16.7 and 17.2 seconds.
SILENT = 19
# When the card goes, the system says so at once. The rest is for a busy machine.
GONE = 5
# How often the exit dies in a phase. One time was luck: 2 packets in one run, 9 in the next.
DEATHS = 5
# How long the service may take to see that something is all right again. Without a window it looks once a minute (internal/engine/monitor.go).
LOOKS = 75
# How long the test waits for a program to end its connection from before the installation. 102 seconds after the installation was the longest so far.
LEFT = 150
# How long the test looks at a tunnel whose way to the exit is wrong. By then silence has to show.
WRONG = SILENT + 6
NAMES = "mDNSResponder"
AROUND = "OLDER_CONNECTIONS_AROUND"  # what the service says while a connection from before goes around PF


# ------------------------------------------------- pictures of the system. The
# parts that change by themselves are left out, so that two of them can be compared.


def clean_routes(text):
    """Destination, gateway, flags and card. Neighbours and the kernel's own notes about single hosts come and go."""
    out = []
    for line in text.splitlines():
        f = line.split()
        if len(f) < 4 or f[0] in ("Destination", "Routing") or f[0].endswith(":"):
            continue
        if "L" in f[2] and "H" in f[2] or "W" in f[2]:
            continue
        out.append(" ".join([f[0], f[1], re.sub("[irR]", "", f[2]), f[3]]))
    return sorted(out)


def clean_cards(text):
    out, card = [], ""
    for line in text.splitlines():
        if re.match(r"\S+: flags=", line):
            card = line.split(":")[0]
            if card.startswith("pktap"):  # tcpdump makes it, and it goes when tcpdump ends
                continue
            flags = re.search(r"<(.*?)>", line)
            names = [x for x in (flags[1].split(",") if flags else []) if x != "PROMISC"]
            out.append(f"{card} {','.join(names)} {line.split('>')[-1].strip()}")
        elif line.strip() and not card.startswith("pktap") and not re.match(r"\s*(media|status|member|maxage|root|Configuration|id |ipfilter|Address cache|nd6 options)", line):
            out.append(f"{card} {' '.join(line.split())}")
    return sorted(out)


def clean_names(text):
    """scutil --dns without the reachability, which it works out anew each time."""
    return [" ".join(x.split()) for x in text.splitlines() if x.strip() and not x.strip().startswith("reach")]


def first_server(text):
    """The first server for all names that is not tied to a card, which is what the product looks at."""
    for block in text.split("DNS configuration (for scoped queries)")[0].split("resolver #")[1:]:
        server = re.search(r"nameserver\[0\] : (\S+)", block)
        if server and not re.search(r"^\s*domain\s*:", block, re.M):
            return server[1]
    return "none"


def clean_keys(text):
    return sorted(re.sub(r"subKey \[\d+\] = ", "", " ".join(x.split())) for x in text.splitlines() if x.strip())


def clean_pf_state(text):
    m = re.search(r"Status: (\w+)", text)
    return [m[1]] if m else ["unknown"]


def clean_references(text):
    """Who keeps PF switched on, without process number and time."""
    return sorted(m[1] for m in re.finditer(r"^\s*\d+\s+(\S.*?)\s+\d{6,}\b", text, re.M))


def lines(text):
    return [x.strip() for x in text.splitlines() if x.strip()]


def own_ways(text):
    """Reads "skywalkctl flow -n". Ordinary connections are in there too, with the kernel as the owner. Those pass PF."""
    found = []
    for f in map(str.split, text.splitlines()):
        if len(f) >= 10 and re.match(r"(tcp|udp|quic)[46]", f[0]) and f[2] != "*.*" and TUNNEL not in f and not f[-1].startswith("kernel_task."):
            found.append([f[-1].split(".")[0], int(f[1].rsplit(".", 1)[1]), f[2]])
    return found


def ended(looks, old):
    """For each of the old ways how long after the first of them it was gone, by program."""
    gone = {}
    for program, port, to in old:
        last = max((t for t, ways in looks if [program, port, to] in ways), default=looks[0][0] if looks else 0)
        gone.setdefault(program, []).append(last)
    first = min((t for x in gone.values() for t in x), default=0)
    return {p: [round(t - first, 2) for t in sorted(x)] for p, x in gone.items()}


def moved_on(said):
    """After how many seconds the service said something else than EXIT_ACTIVE."""
    return next((t for state, t in said if not state.startswith("EXIT_ACTIVE")), float("inf"))


def heard(file, side):
    """When a program with Apple's library got its answers from "inside" or "outside"."""
    return [float(x.split()[0]) for x in lines(file.read_text()) if x.split()[1:2] == [side]]


KEYS = """open
list State:/Network/.*
list Setup:/Network/.*
show State:/Network/Global/IPv4
show State:/Network/Global/IPv6
show State:/Network/Global/DNS
show Setup:/Network/Global/IPv4
close
quit
"""

PICTURE = {
    "routes IPv4": (["netstat", "-rn", "-f", "inet"], None, clean_routes),
    "routes IPv6": (["netstat", "-rn", "-f", "inet6"], None, clean_routes),
    "cards": (["ifconfig", "-a"], None, clean_cards),
    "names": (["scutil", "--dns"], None, clean_names),
    "network settings": (["scutil"], KEYS, clean_keys),
    "PF rules": (["pfctl", "-s", "rules"], None, lines),
    "PF translation": (["pfctl", "-s", "nat"], None, lines),
    "PF anchors": (["pfctl", "-v", "-s", "Anchors"], None, lines),
    "PF our anchor": (["pfctl", "-a", ANCHOR, "-s", "rules"], None, lines),
    "PF state": (["pfctl", "-s", "info"], None, clean_pf_state),
    "PF references": (["pfctl", "-s", "References"], None, clean_references),
}

# An anchor that macOS counts as its own. PF asks rules in it like ours, but macOS goes on giving programs a way around PF.
APPLES = "com.apple/250.ApplicationFirewall"
# Whether programs with a network stack of their own get such a way. macOS sets it to 0 when somebody else has an anchor in PF.
SWITCH = "net.link.generic.system.enable_netagent"
STOP = "pass quick on lo0 all no state\nblock drop out quick all\n"
REMEMBER = "pass out quick all keep state\n"
# Where the older programs send. Behind the cable it is our own peer. On the ordinary card there is none, and the address is reserved.
OWN = ((WEB4, common.ECHO, "udp"), (EXIT, 80, "tcp"), (EXIT, common.ECHO, "udp"))
TO_US = re.compile(" > (" + "|".join(re.escape(f"{host}:{p}") for host, p, _ in (*OWN, (WEB4, 80, "tcp"))) + ")\\b")


class Refused(Failed):
    def __init__(self, text):
        super().__init__(text)
        try:
            self.error = json.loads(text)
        except ValueError:
            self.error = {}


def open_the_network():
    """Without the program under test: what the watchdog does when nothing else helps."""
    out = []
    for cmd, given in ((["launchctl", "bootout", f"system/{LABEL}"], None), (["pkill", "-9", "-f", "cavevpn-agent"], None),
                       (["pfctl", "-a", ANCHOR, "-F", "rules"], None), (["pfctl", "-a", APPLES, "-F", "rules"], None), (["pfctl", "-F", "states"], None),
                       (["scutil"], f"open\nremove {SERVICE}/DNS\nremove {SERVICE}/IPv4\nclose\nquit\n")):
        with contextlib.suppress(Exception):
            r = subprocess.run(cmd, input=given, stdin=None if given else subprocess.DEVNULL, capture_output=True, text=True, timeout=15)
            out.append(f"{' '.join(cmd)}: {r.returncode}")
    if subprocess.run(["pfctl", "-a", ANCHOR, "-s", "rules"], capture_output=True, text=True).stdout.strip():
        subprocess.run(["pfctl", "-d"], capture_output=True)
        out.append("the rules stayed, so PF was switched off")
    return "\n".join(out)


class Mac:
    def __init__(self, args):
        self.args, self.user = args, args.user
        self.report = Report(args.out)
        self.work = Path(args.work)
        self.work.mkdir(parents=True, exist_ok=True)
        self.work.chmod(0o755)
        self.dog = Watchdog(Path(__file__).resolve(), self.report.folder)
        self.exit_process = None
        self.beside = []  # programs that run beside a phase
        self.shut, self.shut_since = [], 0  # every time with the guard on, from when until when
        self.taps = {}
        self.card, self.router = self.default_way()
        self.job = common.Job(self.program_of_the_job(), self.report)

    # ----------------------------------------------------------------- tools

    def sh(self, *cmd, user=None, ok=True, given=None, timeout=30, secret=False):
        cmd = [str(x) for x in cmd]
        if user:
            keep = [f"{k}={os.environ[k]}" for k in ("GITHUB_ACTIONS", "RUNNER_ENVIRONMENT", "PATH")]
            cmd = ["sudo", "-n", "-u", user, "env", *keep, f"CAVEVPN_AGENT_SOCKET={SOCKET}", "LANG=en_US.UTF-8", *cmd]
        try:
            r = subprocess.run(cmd, input=given, stdin=None if given is not None else subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            raise Failed(f"{cmd[0]} did not end within {timeout} s") from None
        with open(self.report.folder / "commands.txt", "a", encoding="utf-8") as f:
            f.write(f"{time.strftime('%H:%M:%S')} [{r.returncode}] {'...' if secret else ' '.join(cmd)}\n")
        if ok and r.returncode != 0:
            raise Failed(f"{'the command' if secret else ' '.join(cmd)} ended with {r.returncode}: {(r.stdout + r.stderr)[-600:]}")
        return r

    def background(self, *cmd, user=None, out=None):
        """Something that runs beside a phase. It ends with the phase."""
        cmd = [str(x) for x in cmd]
        if user:
            keep = [f"{k}={os.environ[k]}" for k in ("GITHUB_ACTIONS", "RUNNER_ENVIRONMENT", "PATH")]
            cmd = ["sudo", "-n", "-u", user, "env", *keep, *cmd]
        f = open(out, "w", encoding="utf-8") if out else subprocess.DEVNULL
        p = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=f, stderr=subprocess.DEVNULL, start_new_session=True)
        self.beside.append(p)
        return p

    def apple(self, host, port, way, seconds, name):
        """A program that uses Apple's own network library, as Safari does. What it says is kept."""
        out = self.report.folder / f"apple-{name}.txt"
        self.background(Path(self.args.tools) / "apple", host, port, way, seconds, user=self.user, out=out)
        return out

    def end_background(self):
        for p in self.beside:
            with contextlib.suppress(ProcessLookupError, PermissionError):
                os.killpg(p.pid, signal.SIGKILL)
            with contextlib.suppress(subprocess.TimeoutExpired):
                p.wait(5)
        self.beside = []

    def apples(self, name, seconds):
        """One program with Apple's library for every place. Gives the ports they send from."""
        files = [self.apple(*place, seconds, f"{name}-{n}") for n, place in enumerate(OWN)]

        def ports():
            return {int(x) for f in files for x in re.findall(r", from \S*[:.](\d+)$", f.read_text(), re.M)}
        try:
            until("the ports of the programs", lambda: len(ports()) == len(OWN), 8)
        except Failed:
            raise NotProvoked(f"only {len(ports())} of {len(OWN)} programs with Apple's library are connected") from None
        return ports()

    def ways(self):
        """Connections that go to a card without passing PF, because the program has a network stack of its own: program, own port, other side."""
        return own_ways(subprocess.run(["skywalkctl", "flow", "-n"], stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=20).stdout)

    def end_ways(self):
        """Ends the programs that still have such a connection, as a restart of the computer does. macOS starts them again when it needs them."""
        for sign in ("-TERM", "-KILL"):
            for name in sorted({w[0] for w in self.ways()}):
                self.sh("killall", sign, name, ok=False)
            with contextlib.suppress(Failed):
                until("the end of the connections from before", lambda: not self.ways(), 20)
                return
        raise Failed(f"these still go around PF, and their programs were ended: {self.ways()}")

    def names_ways(self):
        return {w[1] for w in self.ways() if w[0] == NAMES}

    @contextlib.contextmanager
    def looking(self):
        """Looks at these ways again and again beside something else, to know when each of them ended."""
        looks, stop = [], threading.Event()

        def look():
            while not stop.is_set():
                with contextlib.suppress(Exception):
                    looks.append((time.time(), self.ways()))
                stop.wait(0.05)
        t = threading.Thread(target=look, daemon=True)
        t.start()
        try:
            yield looks
        finally:
            stop.set()
            t.join(25)

    def service_log(self, name):
        with contextlib.suppress(OSError):
            self.report.keep(name, Path(f"{HOME}/service.log").read_text(errors="replace"))

    def process(self, name):
        return self.sh("pgrep", "-x", name, ok=False).stdout.split()

    def burden(self):
        """What the service has cost since it started, with the programs that it started and that have ended."""
        x, base = (ctypes.c_uint64 * 40)(), (ctypes.c_uint32 * 2)()
        c = ctypes.CDLL(None, use_errno=True)
        check(c.proc_pid_rusage(self.pid(), 1, ctypes.byref(x)) == 0, "macOS does not say what the service needs")
        c.mach_timebase_info(ctypes.byref(base))
        user, system, _, wakes = x[2:6]  # after the identifier of 16 bytes; those of the children are 10 places further on
        kids = x[12:16]
        return {"wakeups": wakes + kids[3], "ms of CPU": (user + system + kids[0] + kids[1]) * base[0] / base[1] / 1e6}

    @contextlib.contextmanager
    def pf(self, rules):
        """PF with rules of the test, in the anchor of Apple. Afterwards everything is as it was."""
        usual = self.sh("pfctl", "-a", APPLES, "-s", "rules").stdout
        r = self.sh("pfctl", "-E")
        token = re.search(r"Token : (\d+)", r.stdout + r.stderr)
        try:
            self.sh("pfctl", "-a", APPLES, "-f", "-", given=rules)
            self.sh("pfctl", "-F", "states")
            yield
        finally:
            self.sh("pfctl", "-a", APPLES, "-F", "rules", ok=False)
            if usual.strip():
                self.sh("pfctl", "-a", APPLES, "-f", "-", given=usual, ok=False)
            if token:
                self.sh("pfctl", "-X", token[1], ok=False)

    def default_way(self):
        r = subprocess.run(["route", "-n", "get", "default"], capture_output=True, text=True).stdout
        card, router = re.search(r"interface: (\S+)", r), re.search(r"gateway: (\S+)", r)
        check(card and router, f"this machine has no ordinary network: {r}")
        return card[1], router[1]

    def picture(self, keep=None):
        out = {}
        for part, (cmd, given, clean) in PICTURE.items():
            r = subprocess.run(cmd, input=given, stdin=None if given else subprocess.DEVNULL, capture_output=True, text=True, timeout=20)
            out[part] = clean(r.stdout)
            if keep:
                with open(self.report.folder / f"{keep}.txt", "a", encoding="utf-8") as f:
                    f.write(f"### {' '.join(cmd)} [{r.returncode}]\n{r.stdout}{r.stderr}\n")
        return out

    def same_as(self, before, seconds=10):
        """The system settles within moments after a change, for example the reachability of a name server."""
        last = []

        def same():
            last[:] = difference(before, self.picture())
            return not last
        try:
            until("the old state", same, seconds, 0.5)
        except Failed:
            raise Failed(f"{len(last)} differences to the time before: " + "; ".join(last[:12])) from None
        return sum(map(len, before.values()))

    # ----------------------------------------------- the other computer and the line

    def plug_in(self):
        for card in (NEAR, FAR):
            self.sh("ifconfig", card, "create", ok=False)
        self.sh("ifconfig", NEAR, "peer", FAR)
        self.sh("ifconfig", FAR, "up")
        self.join_network()

    def prepare(self):
        """The cable, the other computer, the counters, and a picture of the system before anything of Cave VPN is on it."""
        if self.taps:
            return
        self.stop_exit()
        self.plug_in()
        self.start_exit()
        self.listen()
        # Until macOS has asked whether somebody else has the new address, it may answer
        # with another one, and the next connection can fail.
        until("the new IPv6 address", lambda: "tentative" not in self.sh("ifconfig", NEAR).stdout, 20, 0.3)
        until("the other computer over IPv6", lambda: self.seen_as(WEB6) == f"outside {OUTSIDE6}", 20, 0.5)
        self.usual = self.picture(keep="before")

    def join_network(self):
        """Addresses and routes, as a router would give them. The exit has a route of its own, because the ordinary one leads to GitHub."""
        self.sh("ifconfig", NEAR, "inet", OUTSIDE4, "netmask", "255.255.255.0", "up")
        self.sh("ifconfig", NEAR, "inet6", OUTSIDE6, "prefixlen", "64", "alias")
        self.sh("route", "-n", "add", "-host", EXIT, "172.31.77.1", ok=False)
        self.sh("route", "-n", "add", "-inet", "default", "172.31.77.1", "-ifscope", NEAR, ok=False)
        self.sh("route", "-n", "add", "-inet6", "default", "fd77::1", ok=False)

    def start_exit(self):
        log = open(self.report.folder / "exit.txt", "a", encoding="utf-8")
        self.exit_process = subprocess.Popen([f"{self.args.tools}/exit", "-card", FAR, "-dir", str(self.work / "keys")],
                                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=log, text=True, start_new_session=True)
        check(self.exit_process.stdout.readline().strip() == "ready", "the other computer does not start, see exit.txt")

    def stop_exit(self):
        if self.exit_process:
            self.exit_process.kill()
            self.exit_process.wait(10)
            self.exit_process = None

    def at_the_exit(self):
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(common.CONTROL, timeout=5) as r:
            return json.load(r)

    def listen(self):
        for card in (self.card, NEAR):
            text = self.sh("ifconfig", card).stdout
            mac = re.search(r"ether ([0-9a-f:]{17})", text)
            check(mac, f"{card} has no hardware address")
            file = self.work / f"{card}.pcap"
            p = subprocess.Popen(["tcpdump", "-i", card, "-n", "-s", "200", "-U", "--immediate-mode", "-w", str(file)],
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True, start_new_session=True)
            check(any("listening" in p.stderr.readline() for _ in range(3)), f"tcpdump does not listen on {card}")
            self.taps[card] = (p, file, bytes.fromhex(mac[1].replace(":", "")))
        # macOS knows which program a packet belongs to, and its tcpdump can say so. Nothing is counted with this one.
        self.names = subprocess.Popen(["tcpdump", "-i", f"pktap,{self.card},{NEAR}", "-n", "-tt", "-q", "-l", "-s", "128", "-k", "INPD"], stdin=subprocess.DEVNULL,
                                      stdout=open(self.work / "programs.txt", "w", encoding="utf-8"), stderr=subprocess.STDOUT, start_new_session=True)

    def sent(self, start, end=None):
        """What left on each card in that time."""
        time.sleep(0.3)
        check(all(p.poll() is None for p, _, _ in self.taps.values()), "tcpdump has ended, so nothing was counted")
        end = end or time.time()
        return {card: common.tally(common.read_pcap(file.read_bytes()), mac, start, end) for card, (_, file, mac) in self.taps.items()}

    def seen(self, start, end=None):
        """The same packet by packet, but only what may be a leak, with the time since start."""
        time.sleep(0.3)
        end = end or time.time()
        return [f"{card}: {x}" for card, (_, file, mac) in self.taps.items() for x in common.lines(common.read_pcap(file.read_bytes()), mac, start, end, start, bare=True)]

    def owners(self, ports):
        """What tcpdump says about the programs that sent from these ports, and the lines themselves."""
        text = (self.work / "programs.txt").read_text(encoding="utf-8", errors="replace") if (self.work / "programs.txt").exists() else ""
        found = [x for x in text.splitlines() if (m := re.search(r"\.(\d+) > ", x)) and int(m[1]) in ports]
        return sorted({m[1] for x in found if (m := re.search(r"proc ([^,)]+)", x))}), found

    def explain(self, start, end):
        """Everything about packets that should not have left: each with its time, who sent it, and the flows that go around PF."""
        packets = self.seen(start, end)
        who, raw = self.owners({port(x) for x in packets} - {0})
        with open(self.report.folder / "leaks.txt", "a", encoding="utf-8") as f:
            f.write("\n".join([f"### {time.strftime('%H:%M:%S')}, looked at {start:.3f} to {end:.3f}", *packets[:400], "### with the names of the programs", *raw[-200:], self.stacks(), ""]))
        return who

    def stacks(self):
        """Programs with a network stack of their own, whose packets do not pass PF, and whether macOS gives out new ways of that kind."""
        out = []
        for cmd in (["skywalkctl", "flow", "-n"], ["sysctl", "net.link.generic.system", "net.link.fake"], ["ifconfig", "-v", self.card], ["ifconfig", "-v", NEAR], ["pfctl", "-vv", "-s", "states"]):
            with contextlib.suppress(Failed):
                r = self.sh(*cmd, ok=False)
                out.append(f"### {' '.join(cmd)} [{r.returncode}]\n{r.stdout[-60000:]}{r.stderr[-2000:]}")
        return "\n".join(out)

    def no_leak(self, start, end=None, transport=True):
        s, end = self.sent(start, end), end or time.time()
        leaks = {c: t for c, t in s.items() if t["leaks"]}
        if leaks:
            who = self.explain(start, end)
            raise Failed(f"packets left beside the tunnel: {json.dumps(leaks)}" + (f", sent by {', '.join(who)}" if who else ""))
        n = s[NEAR]["kinds"].get("transport", 0)
        check(n > 0 or not transport, f"no encrypted packets were seen, so the count proves nothing: {json.dumps(s)}")
        return n

    def offer(self, router, *places):
        """A route by hand, as option 121 of DHCP would set it. For IPv6 there is a router only behind the virtual card."""
        for to in places:
            self.sh("route", "-n", "add", *(["-inet6"] if ":" in to else []), "-net" if "/" in to else "-host", to, "fd77::1" if ":" in to else router, ok=False)

    def withdraw(self, *places):
        for to in places:
            self.sh("route", "-n", "delete", *(["-inet6"] if ":" in to else []), "-net" if "/" in to else "-host", to, ok=False)

    def way(self, to):
        """The card to which macOS sends what is for this address."""
        found = re.search(r"interface: (\S+)", self.sh("route", "-n", "get", "-inet6" if ":" in to else "-inet", to, ok=False).stdout)
        return found[1] if found else "none"

    def traffic(self, seconds=2.0):
        r = self.sh(sys.executable, Path(common.__file__), "traffic", "--seconds", seconds, "--card", self.card, "--card", NEAR, "--router", self.router,
                    user=self.user, timeout=seconds + 25)
        out = json.loads(r.stdout)
        check(all(v["tried"] > 0 for v in out.values()), f"the test programs did not try: {out}")
        return out

    def seen_as(self, host=WEB4, *more):
        r = self.sh("curl", "-s", "-m", "3", "--noproxy", "*", *more, f"http://{f'[{host}]' if ':' in host else host}/", user=self.user, ok=False)
        return r.stdout.strip() if r.returncode == 0 else None

    def tied(self, card, v6=False):
        """Does a socket that is tied to a card find a way? Connecting a UDP socket sends nothing."""
        with socket.socket(socket.AF_INET6 if v6 else socket.AF_INET, socket.SOCK_DGRAM) as s:
            common.bind_to(s, card, v6)
            try:
                s.connect(("2001:db8::1" if v6 else "192.0.2.1", 9))
                return "yes"
            except OSError as e:
                return errno.errorcode.get(e.errno, str(e.errno))

    def address_of(self, name):
        """What an ordinary program gets for a name, from the resolver of the system."""
        r = self.sh("dscacheutil", "-q", "host", "-a", "name", name, user=self.user, ok=False, timeout=40)
        return re.findall(r"^ip(?:v6)?_address: (\S+)", r.stdout, re.M)

    def new_name(self):
        return f"n{uuid.uuid4().hex[:8]}.where.test"  # nobody can know it already

    # ----------------------------------------------------------------- the product

    def ask(self, *args, timeout=130):
        secret = args[0] == "exits.inspect"
        r = self.sh(f"{self.args.tools}/ask", *(a if isinstance(a, str) else json.dumps(a) for a in args), user=self.user, ok=False, timeout=timeout, secret=secret)
        if r.returncode != 0:
            raise Refused(r.stderr.strip())
        return json.loads(r.stdout)

    def state(self):
        s = self.ask("core.snapshot")
        return " ".join(filter(None, (s["state"], s["reasonCode"])))

    def watch(self, began, seconds, enough):
        """What the service says from now on, each state with the time since it began, until it says enough."""
        return common.said_since(self, began, seconds, enough)

    def pid(self):
        r = self.sh("launchctl", "print", f"system/{LABEL}", ok=False)
        m = re.search(r"^\tpid = (\d+)", r.stdout, re.M)
        return int(m[1]) if m else 0

    def kill_service(self, how=signal.SIGKILL):
        os.kill(self.pid(), how)

    @staticmethod
    def noted():
        """What the service has noted about its guard, and when."""
        file = Path(f"{HOME}/guard/guard")
        with contextlib.suppress(OSError):
            return file.read_text().strip(), file.stat().st_mtime_ns
        return "", 0

    def caught(self, old, rules, last, pass_over=0, seconds=20):
        """Ends the service after PF has got new rules from it and before it has noted them. That takes a few hundredths of a second,
        so it is frozen as soon as it says that it begins. The pfctl it has started comes to its end meanwhile, and then PF tells how far it got."""
        end, pid = time.time() + seconds, 0
        while time.time() < end:
            if not pid:
                pid = self.pid()
                pid = 0 if pid == old else pid
                continue
            text, when = self.noted()
            if text != "loading" or when == last:
                time.sleep(0.0005)
                continue
            try:
                os.kill(pid, signal.SIGSTOP)
                time.sleep(0.05)
                new = self.rules()
                if self.noted()[0] == "loading" and new and new != rules:
                    if not pass_over:
                        self.background("launchctl", "bootout", f"system/{LABEL}")  # so that nobody starts it again yet
                        time.sleep(0.3)
                        os.kill(pid, signal.SIGKILL)
                        until("the end of the service", lambda: self.sh("launchctl", "print", f"system/{LABEL}", ok=False).returncode, 30)
                        return new
                    pass_over, rules, last = pass_over - 1, new, self.noted()[1]
            finally:
                with contextlib.suppress(ProcessLookupError):
                    os.kill(pid, signal.SIGCONT)
            time.sleep(0.001)
        raise NotProvoked(f"the service was never caught between new rules in PF and its note, which says {self.noted()[0]!r}")

    @staticmethod
    def attempts():
        """The attempts to connect that the journal of the service has as begun and not as ended. These are what the next start counts."""
        begun = set()
        for line in Path(f"{HOME}/agent/journal").read_text(encoding="utf-8").splitlines():
            with contextlib.suppress(ValueError):  # the last line may be half written
                x = json.loads(line[9:])  # a sum stands before it
                if x["t"] == "begin":
                    begun.add(x["op"]["id"])
                elif x["t"] == "end":
                    begun.discard(x.get("id"))
        return begun

    @staticmethod
    def logged():
        """What the service has written before it ended, each time. Only an administrator can read it."""
        with contextlib.suppress(OSError):
            return Path(f"{HOME}/service.log").read_text(errors="replace")
        return ""

    def number(self, write=None):
        """The file in which the service keeps its reference to PF: the number in it. The folder is there since the first connection."""
        file = Path(f"{HOME}/guard/pf-reference")
        if write:
            file.write_text(write)
        found = re.search(r"(\d+)\s*$", file.read_text()) if file.exists() else None
        return found[1] if found else ""

    def references(self):
        """The numbers of everybody who needs PF."""
        return re.findall(r"^\s*\d+\s+\S.*?\s+(\d{6,})\s", self.sh("pfctl", "-s", "References").stdout, re.M)

    @staticmethod
    def exists(path):
        return Path(path).exists()

    @staticmethod
    def size(path):
        return os.path.getsize(path)

    def answers(self):
        try:
            self.ask("core.snapshot")
            return True
        except Refused:
            return False

    def add_profile(self, name, failure, **other):
        self.ask("profiles.save", {"profile": {
            "profileId": name, "displayName": name, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": failure, "preferredExitId": None,
            "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0,
            "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}, **other}})

    def processes(self, program):
        """Number and account of every process of this program."""
        out = {}
        for line in self.sh("ps", "-axww", "-o", "pid=,user=,comm=").stdout.splitlines():
            pid, user, path = line.split(None, 2)
            if path == f"{HOME}/bin/{program}":
                out[int(pid)] = user
        return out

    def connect(self, profile="manual"):
        began = time.monotonic()
        o = self.ask("run", "connection.connect", {"profileId": profile})
        check(o["result"] == "ok", f"connecting ended with {o['result']} {o.get('reasonCode')}, and the checks say {self.evidence()}")
        s = self.ask("until", "EXIT_ACTIVE")
        s["took"] = time.monotonic() - began
        self.shut_since = self.shut_since or time.time()
        return s

    def opened(self):
        """From here on packets may leave."""
        if self.shut_since:
            self.shut.append((self.shut_since, time.time()))
        self.shut_since = 0

    def disconnect(self):
        self.opened()
        self.ask("run", "connection.disconnect", {})
        self.ask("until", "OFF")

    def evidence(self):
        return {e["check"]: " ".join(filter(None, (e["status"], e["reasonCode"]))) for e in self.ask("core.snapshot")["evidence"]}

    def rules(self):
        return lines(self.sh("pfctl", "-a", ANCHOR, "-s", "rules", ok=False).stdout)

    def works(self):
        """The tunnel carries both families and names, and the other side sees the address of the tunnel."""
        got = {"IPv4": self.seen_as(WEB4), "IPv6": self.seen_as(WEB6)}
        check(got == {"IPv4": f"inside {INSIDE4}", "IPv6": f"inside {INSIDE6}"}, f"the web servers saw {got}")
        name = self.address_of(self.new_name())
        check(WEB4 in name, f"names do not go through the tunnel: the system answers {name}")

    # What the search for a key has to have seen, or it proves nothing.
    KEPT = (r"service\.log", r"agent\.db", r".*\.secret")

    def places(self):
        """Where a key could have been written down: what the service keeps, what it has while it runs, and what macOS keeps of a crash."""
        crashes = "Library/Logs/DiagnosticReports"
        return [HOME, os.path.dirname(SOCKET), PLIST, f"/{crashes}", f"/Users/{self.user}/{crashes}", f"/var/root/{crashes}", "/cores", str(self.report.folder)]

    def arguments(self):
        return lines(self.sh("ps", "-axww", "-o", "command").stdout)

    @contextlib.contextmanager
    def showing(self, text):
        """A harmless program that has this as an argument."""
        p = self.background(sys.executable, "-c", "import time; time.sleep(60)", text)
        try:
            time.sleep(0.5)
            yield
        finally:
            p.kill()
            p.wait(10)

    def kept(self):
        """The folder of the secrets and everything in it: owner and rights."""
        folder = Path(f"{HOME}/secrets")
        return {str(f): (f.lstat().st_uid, stat.S_IMODE(f.lstat().st_mode)) for f in (folder, *folder.iterdir())}

    def person(self, *cmd):
        """What the person at this Mac gets, and how it ended. The first may be a secret."""
        try:
            r = self.sh(*cmd, user=self.user, ok=False, timeout=15, secret=True)
        except Failed:
            return "", "no answer within 15 s"
        return r.stdout.strip(), " ".join(f"{r.returncode} {r.stderr.strip()}".split())[-160:]

    # ----------------------------------------------------------------- when something went wrong

    def diagnose(self, name):
        """Everything that explains a failure, while it is still there."""
        with contextlib.suppress(Exception):
            self.picture(keep=f"failed-{name}")
        with contextlib.suppress(Exception):
            self.report.keep(f"failed-{name}-stacks.txt", self.stacks())
        for title, cmd in (("service", ["launchctl", "print", f"system/{LABEL}"]), ("rules", ["pfctl", "-a", ANCHOR, "-v", "-s", "rules"]),
                           ("doctor", [CAVEVPN, "doctor", "--lang", "en"]),
                           ("status", [CAVEVPN, "status", "--json"]), ("way to the exit", ["route", "-n", "get", EXIT]),
                           ("way of IPv4", ["route", "-n", "get", "-inet", "default"]), ("way of IPv6", ["route", "-n", "get", "-inet6", "default"]),
                           ("programs", ["ps", "-axo", "pid,user,etime,command"])):
            with contextlib.suppress(Exception):
                r = subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=20)
                with open(self.report.folder / f"failed-{name}.txt", "a", encoding="utf-8") as f:
                    f.write(f"### {title}: {' '.join(cmd)} [{r.returncode}]\n{r.stdout}{r.stderr}\n")

    def program_of_the_job(self):
        return next((x.split("/bin/Runner.Listener")[0] + "/bin/Runner.Listener" for x in self.sh("ps", "-axo", "command").stdout.splitlines()
                     if x.startswith("/") and "/bin/Runner.Listener" in x), None)

    def back_to_off(self):
        """The next phase must not inherit what a failed one left behind."""
        with contextlib.suppress(Exception):
            self.disconnect()
        self.opened()
        if self.rules() or TUNNEL in self.sh("ifconfig", "-l").stdout.split():
            with contextlib.suppress(Exception):
                self.sh(CAVEVPN, "recover", "--yes", ok=False, timeout=70)
        if self.rules():
            self.report.note("the product did not open the network again: " + open_the_network())
        if self.exists(PLIST) and not self.pid():
            self.sh("launchctl", "bootstrap", "system", PLIST, ok=False)
        if self.taps and (self.exit_process is None or self.exit_process.poll() is not None):
            with contextlib.suppress(Exception):
                self.start_exit()

    # ----------------------------------------------------------------- phases


PHASES = []


def phase(what, limit, needs=()):
    def add(f):
        PHASES.append((f.__name__, what, limit, needs, f))
        return f
    return add


def pieces(m):
    """Everything on this computer that could be of Cave VPN."""
    places = ["/Library", "/private/var", "/private/etc", "/usr/local", "/Applications", f"/Users/{m.user}/Library"]
    found = m.sh("find", "-x", *places, "-maxdepth", "6", "(", "-iname", "*cavevpn*", "-o", "-iname", "*cave vpn*", ")", "-not", "-path", f"{m.work}*",
                 ok=False, timeout=120).stdout.splitlines()
    return {
        "files": sorted(x for x in found if not x.startswith(str(m.report.folder))),
        "accounts": [x for kind in ("/Users", "/Groups") for x in m.sh("dscl", ".", "-list", kind).stdout.split() if "cavevpn" in x],
        "receipts": [x for x in m.sh("pkgutil", "--pkgs").stdout.split() if "cavevpn" in x],
        "service": ["loaded"] if m.sh("launchctl", "print", f"system/{LABEL}", ok=False).returncode == 0 else [],
        "programs": [x for x in m.sh("ps", "-axo", "command").stdout.splitlines() if x.startswith(HOME)],
        "key": ["in the system keychain"] if m.sh("security", "find-generic-password", "-s", STORE, KEYCHAIN, ok=False).returncode == 0 else [],
    }


def sorted_out(packets, old):
    """Packets to the places of the test: from the older programs with a stack of their own, and from everybody else."""
    ours = [x for x in packets if TO_US.search(x)]
    return [x for x in ours if port(x) in old], [x for x in ours if port(x) not in old]


def by_card(packets):
    cards = [x.split(": ")[0] for x in packets]
    return {c: cards.count(c) for c in sorted(set(cards))}


@phase("Programs with a network stack of their own: does PF see what they send? Without the program under test.", 90)
def own_stack(m):
    """Nothing here can fail the product. It shows why the product needs its anchor early, and whether the name service lets go of its old ways when asked."""
    m.prepare()
    m.report.keep("stacks-before.txt", m.stacks())
    old = m.apples("old", 40)
    began = time.time()
    time.sleep(1)
    before = sorted_out(m.seen(began), old)[0]
    with m.pf(STOP):
        for n, place in enumerate(OWN):
            m.apple(*place, 5, f"new-{n}")
        time.sleep(0.7)
        began = time.time()
        time.sleep(2)
        packets = m.seen(began)
    m.end_background()
    past = [by_card(x) for x in sorted_out(packets, old)]
    m.report.keep("own-stack.json", {"before": by_card(before), "older programs": past[0], "new programs": past[1], "packets": packets[:60]})
    had = m.names_ways()
    if had:
        m.sh("killall", "-HUP", NAMES, ok=False)
        time.sleep(3)
    left = had & m.names_ways()
    m.report.keep("ways-after-hup.txt", f"{sorted(had)}\n{sorted(left)}\n{m.ways()}\n")
    if not before:
        raise NotProvoked("the programs were not sending")
    if not past[0]:
        raise NotProvoked("PF stops the programs with Apple's library as well, so a packet that left in spite of the rules had another way")
    m.same_as(m.usual)
    return (f"while PF stops everything, older programs still send {past[0]} and new ones {past[1] or 'nothing'}; {NAMES} had {len(had)} ways of its own"
            + (f", and after a HUP {len(left)} of them were left" if had else ""))


@phase("Does the package install, and does its service run?", 300)
def install(m):
    m.clean = pieces(m)
    check(not any(m.clean.values()), f"Cave VPN is here already: {m.clean}")
    with contextlib.suppress(NotProvoked):
        m.apples("older-than-the-service", 60)
    old = m.ways()
    names = m.process(NAMES)
    with m.looking() as looks:
        m.report.keep("install.txt", m.sh("installer", "-verboseR", "-pkg", m.args.package, "-target", "/", timeout=180).stdout)
        until("our anchor in PF", lambda: ANCHOR in m.sh("pfctl", "-v", "-s", "Anchors").stdout, 20)
        with contextlib.suppress(Failed):
            until("the end of the old ways", lambda: not m.ways(), 20)
    m.end_background()
    left = m.ways()
    ends = ended(looks, [w for w in old if w not in left])
    m.report.keep("ways.json", {"before": old, "ended": ends, "left": left, "looks": [(t, len(w)) for t, w in looks],
                                   "began after the first look": [w for w in left if w not in old]})
    m.report.keep("stacks-installed.txt", m.stacks())
    m.service_log("service-log-installed.txt")
    # Other programs decide for themselves when to end theirs. Then the service has to say it, see below.
    check(NAMES not in [w[0] for w in left], f"the service ends the ways of {NAMES}, and these still go around PF after the installation: {left}; ended: {ends}")
    until("names after the installation", lambda: m.address_of("github.com"), 20)
    again = "was started again" if m.process(NAMES) != names else "was not started again"
    for file, want in ((PLIST, "root:wheel 644"), (AGENT, "root:wheel 755"), (HOME, "root:wheel 755"), (f"{HOME}/bin", "root:wheel 755")):
        got = m.sh("stat", "-f", "%Su:%Sg %Lp", file).stdout.strip()
        check(got == want, f"{file} is {got}, not {want}")
    began = time.monotonic()
    until("the service", m.pid, 30)
    until("its channel", lambda: m.exists(SOCKET), 30)
    took = time.monotonic() - began
    uid = m.sh("id", "-u", m.user).stdout.strip()
    screen = m.sh("stat", "-f", "%u", "/dev/console").stdout.strip()
    try:
        s = m.ask("core.snapshot")
        who = "the person at the screen may use it"
    except Refused as e:
        check(screen != uid, f"the service refuses {uid}, although the screen belongs to that person: {e}")
        who = f"nobody was signed in at the screen ({screen}), so the installer named the command and it was used"
        m.sh(AGENT, "allow", uid)
        m.sh("launchctl", "kickstart", "-k", f"system/{LABEL}")
        until("the service for this person", m.answers, 30)
        s = m.ask("core.snapshot")
    check(s["state"] == "OFF", f"it starts with {s['state']} {s['reasonCode']}")
    check(not m.rules(), f"the service is off, and its anchor is not empty: {m.rules()}")
    can = {i["name"]: i for i in m.ask("capabilities.get")["items"]}
    m.report.keep("capabilities.json", can)
    short = {n: i.get("requirements") for n, i in can.items() if not i["supported"]}
    check(not {"wireguard", "firewall-guard", "hold-until-verified", "dns"} & {*short}, f"not possible on this Mac: {short}")
    check("strict-killswitch" in short, "strict mode is offered, and nothing holds it on macOS before the service starts")
    # Whatever is there after the question was there when it was asked, because no new ones begin.
    still = m.ways()
    check(can["firewall-guard"].get("reasonCode") == AROUND or not still, f"these go around PF, and the service does not say it: {still}, {can['firewall-guard']}")
    d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
    m.report.keep("doctor.txt", d.stdout)
    warns = "Restart the computer once" in d.stdout
    check(d.returncode == (1 if warns else 0) and "does not stop any traffic" in d.stdout, f"doctor ends with {d.returncode}: {d.stdout}")
    check(warns or not m.ways(), f"these go around PF, and doctor does not say it: {m.ways()}, {d.stdout}")
    late = f"; {', '.join(sorted({w[0] for w in left}))} kept theirs, {'and the service and doctor said so' if warns else 'but not until anybody asked'}" if left else ""
    m.installed_at = looks[0][0]
    version = m.sh(CAVEVPN, "version").stdout.strip()
    pf = m.sh("pfctl", "-s", "info", ok=False).stdout
    return (f"version {version}, the channel was there after {took:.1f} s, {who}, PF is {clean_pf_state(pf)[0].lower()}; "
            f"{len(old)} ways around PF from before, {sum(w not in left for w in old)} ended within 20 s: {ends}{late}; {NAMES} {again}, and names work")


@phase("Does the service take the file of an exit?", 60)
def import_exit(m):
    conf = (m.work / "keys" / "client.conf").read_text()
    d = m.ask("exits.inspect", {"format": "wireguard", "content": conf})
    check(not d["problems"], f"the file has problems: {d['problems']}")
    m.ask("exits.save", {"handle": d["handle"], "label": "Exit", "locationId": None, "locationKind": "unknown", "costNote": None})
    m.add_profile("manual", "manual")
    m.add_profile("strict", "strict")
    return f"{len(m.ask('exits.list')['items'])} exit, and its key is in the store of the service"


@phase("A program still has a connection from before the installation. What does the VPN say then, and does that end by itself?", 240, ("import_exit",))
def left_over(m):
    """Such a connection goes around PF, and only its program can end it. Which programs keep one is chance, so there may be none to see it with."""
    old = m.ways()
    if not old:
        return "none was left, so nobody saw it this time"
    who, ports, ended = ", ".join(sorted({w[0] for w in old})), {w[1] for w in old}, []
    began = time.time()
    o = m.ask("run", "connection.connect", {"profileId": "manual"})
    shut = time.time()  # from here on the guard is there
    check(o["result"] == "ok", f"while {who} has a connection from before, connecting ended with {o['result']} {o.get('reasonCode')}, and the checks say {m.evidence()}")
    first, block = m.state(), m.evidence().get("block")
    if m.ways():
        check(first == "DEGRADED BLOCK_NOT_CONFIRMED" and block == f"unknown {AROUND}", f"{who} has a connection around PF, and the service says {first}, about the guard {block}")
    m.works()

    def enough(now):
        if not ended and not m.ways():
            ended.append(round(time.time() - began, 1))
        return ended and now.startswith("EXIT_ACTIVE")
    said = m.watch(began, LEFT, enough)
    beside = [x for x in m.seen(shut) if port(x) not in ports]
    m.ask("run", "connection.disconnect", {})
    m.ask("until", "OFF")
    check(not beside, f"LEAK: other programs left beside the tunnel meanwhile: {beside[:6]}")
    late = [t for now, t in said if now.startswith("EXIT_ACTIVE")]
    if not ended:
        check(not late, f"{who} still has a connection around PF, and the service says {said}")
        m.end_ways()  # the phases after this one ask for a guard that is confirmed
        return f"{who} kept theirs for more than {LEFT} s, and all that time it said {said[-1][0]}; the tunnel worked, 0 packets of others beside it. Then their programs were ended, as by a restart"
    check(late, f"the last of them ended after {ended[0]} s, and the service still says {said}")
    check(late[0] > ended[0] - 1.5, f"the last of them ended after {ended[0]} s, and the service said before that all is well: {said}")
    check(late[0] - ended[0] < LOOKS, f"the last of them ended after {ended[0]} s, and the service said so only after {late[0]} s: {said}")
    since = began + ended[0] - getattr(m, "installed_at", began)
    return f"{who}: it said {', '.join(f'{now} after {t} s' for now, t in said)}; the last connection ended after {ended[0]} s, which is {since:.0f} s after the installation began; the tunnel worked, 0 packets of others beside it"


@phase("Without a VPN: does the ordinary way work, and does the counter see it?", 90)
def baseline(m):
    m.prepare()
    empty = [part for part in ("routes IPv4", "routes IPv6", "cards", "names", "network settings") if not m.usual.get(part)]
    check(not empty, f"the pictures of the system are empty, so comparing them proves nothing: {empty}")
    began = time.time()
    seen = {"IPv4": m.seen_as(EXIT), "IPv6": m.seen_as(WEB6)}
    check(seen == {"IPv4": f"outside {OUTSIDE4}", "IPv6": f"outside {OUTSIDE6}"}, f"the other computer saw {seen}, and the counter {m.sent(began)}")
    # A test program that never gets an answer would look like a fault of the product later.
    for way, port in (("tcp", 80), ("udp", common.ECHO)):
        mine = m.apple(EXIT, port, way, 3, f"without-vpn-{way}")
        until(f"an answer to Apple's network library over {way}, without a VPN", lambda mine=mine: heard(mine, "outside"), 8)
    check(m.address_of("github.com"), "names do not work on this machine even without a VPN")
    check(not m.address_of(m.new_name()), "the test name exists outside the tunnel, so it would prove nothing")
    t = m.traffic(2)
    s = m.sent(began)
    kinds = {c: set(x["kinds"]) for c, x in s.items()}
    check({"tcp4", "udp4", "dns", "icmp"} <= kinds[m.card], f"the counter misses traffic on {m.card}: {s}")
    check({"tcp4", "udp4", "tcp6", "udp6", "dns"} <= kinds[NEAR], f"the counter misses traffic on {NEAR}: {s}")
    check(t[f"tcp4@{NEAR}"]["answered"] and t["tcp6"]["answered"] and t[f"udp4@{NEAR}"]["answered"], f"nobody answers: {t}")
    m.report.keep("baseline.json", {"programs": t, "sent": s})
    return f"seen as {seen['IPv4']} and {seen['IPv6']}; counted {m.card} {s[m.card]['kinds']} and {NEAR} {s[NEAR]['kinds']}"


@phase("Filters without a VPN: are names stopped on this Mac, does every other question leave encrypted, and is all as before afterwards?", 240, ("install", "baseline"))
def filters(m):
    before = m.picture()
    said = common.filters_on(m)
    who = m.processes("unbound")
    check(len(who) == 1 and {*who.values()} == {"_cavevpndns"}, f"Unbound runs as {who}")
    began = time.time()
    common.names_are_filtered(m)
    check(m.address_of(common.NEW_NAME), f"{common.NEW_NAME} has no address")
    m.traffic(2)
    s = m.sent(began)
    asked = common.only_encrypted(s.values())
    check(s[m.card]["kinds"].get("tcp4"), f"without a VPN ordinary traffic should pass: {s}")
    old = [*who]
    m.sh("kill", "-9", old[0])
    took = common.back_again(m, lambda: [p for p in m.processes("unbound") if p not in old])
    common.filters_off(m, "unbound", "cavevpn-agent")
    check(not m.rules(), f"the filters are off, and the anchor is not empty: {m.rules()}")
    n = m.same_as(before)
    check(m.address_of(common.GOOD_NAME), "names do not work after the filters are off")
    return f"{said}; Unbound runs as {[*who.values()][0]}, {asked}, killed it was back after {took:.1f} s; {n} lines are the same afterwards"


@phase("How does this macOS choose among name servers? Without the program under test.", 100, ("baseline",))
def name_servers(m):
    """Nothing here can fail the product. It shows what the entry of the product does on this version, and what two others would do."""
    key = "State:/Network/Service/0F7E2C1A-6B1D-4C52-9A38-7E57CAFE0001"
    before, said = m.picture(), []
    try:
        for name, dns, ipv4 in (("like the product", [], ["d.add OverridePrimary # 1"]),
                                ("with an order", ["d.add SupplementalMatchOrders * # 1"], ["d.add OverridePrimary # 1"]),
                                ("with a router", [], ["d.add OverridePrimary # 1", "d.add Router 172.31.77.1"])):
            m.sh("scutil", given="\n".join([
                "open", "d.init", f"d.add Addresses * {OUTSIDE4}", "d.add SubnetMasks * 255.255.255.255", f"d.add InterfaceName {NEAR}", *ipv4, f"set {key}/IPv4",
                "d.init", "d.add ServerAddresses * 172.31.77.1", 'd.add SupplementalMatchDomains * ""', "d.add ServiceName Test", *dns, f"set {key}/DNS", "close", "quit", ""]))
            time.sleep(1.5)
            text = m.sh("scutil", "--dns").stdout
            m.report.keep(f"name-servers {name}.txt", text + m.sh("scutil", given=f"open\nshow {key}/DNS\nshow {key}/IPv4\nshow State:/Network/Global/IPv4\nshow State:/Network/Global/DNS\nclose\nquit\n").stdout
                          + m.sh("netstat", "-rn").stdout)
            try:
                got = m.address_of(m.new_name())
            except Failed:
                got = ["no answer in time"]
            way = re.search(r"interface: (\S+)", m.sh("route", "-n", "get", "default", ok=False).stdout)
            said.append(f"{name}: first in the list {first_server(text)}, used {'ours' if EXIT in got else got or 'the usual one'}, IPv4 leaves by {way[1] if way else '-'}")
            m.sh("scutil", given=f"open\nremove {key}/DNS\nremove {key}/IPv4\nclose\nquit\n")
            m.same_as(before)
    finally:
        m.sh("scutil", given=f"open\nremove {key}/DNS\nremove {key}/IPv4\nclose\nquit\n", ok=False)
    return "; ".join(said)


@phase("Does macOS refuse strict mode with the true reason, and change nothing?", 60, ("import_exit",))
def strict(m):
    before = m.picture()
    try:
        o = m.ask("run", "connection.connect", {"profileId": "strict"})
        raise Failed(f"it was not refused: {o}")
    except Refused as e:
        check(e.error.get("reasonCode") == "PROFILE_UNSUPPORTED" and "guard-before-network" in json.dumps(e.error), f"refused with {e}")
    check(m.state().startswith("OFF"), f"it says {m.state()}")
    n = m.same_as(before)
    return f"PROFILE_UNSUPPORTED, guard-before-network; {n} lines of system state are the same"


@contextlib.contextmanager
def ordinary(m):
    """Older connections of ordinary programs, whose packets do pass PF: one over each card. They end with this block."""
    stop = m.work / "stop-older"
    stop.unlink(missing_ok=True)
    began = time.time()
    for card, to in ((NEAR, EXIT), (m.card, WEB4)):
        m.background(sys.executable, Path(common.__file__), "flow", "--to", to, "--card", card, "--until", stop, user=m.user)
    time.sleep(1.5)
    try:
        packets = sorted_out(m.seen(began), set())[1]
        if len({port(x) for x in packets}) < 2:
            raise NotProvoked(f"the ordinary programs were not sending: {packets[:5]}")
        yield
    finally:
        stop.write_text("")
        m.end_background()


def states(m):
    """What a state of PF from before the guard does. The guard has to end them all: with the same rules and without that, the connections go on."""
    with m.pf(REMEMBER), ordinary(m):
        try:
            m.sh("pfctl", "-a", ANCHOR, "-f", "-", given=STOP)  # PF asks it before the anchor of Apple
            began = time.time()
            time.sleep(1.5)
            kept = sorted_out(m.seen(began), set())[1]
            m.sh("pfctl", "-F", "states")
            time.sleep(0.2)
            began = time.time()
            time.sleep(1.5)
            ended = sorted_out(m.seen(began), set())[1]
        finally:
            m.sh("pfctl", "-a", ANCHOR, "-F", "rules", ok=False)
    if not kept:
        raise NotProvoked("a state from before the rules lets nothing through, so nobody knows what ending them is good for")
    check(not ended, f"packets of ordinary programs leave although no state is left: {ended[:5]}")
    return len(kept)


@phase("Connections from before: does anything still leave beside the tunnel?", 300, ("import_exit",))
def older(m):
    """In the last round the exit stays dead until the service has given the tunnel up and built it again, as in the phase exit_dies."""
    # The service is there and off. Only its anchor can make a difference to the phase before the installation.
    with m.pf(STOP):
        for n, place in enumerate(OWN):
            m.apple(*place, 5, f"new-installed-{n}")
        time.sleep(0.7)
        began = time.time()
        time.sleep(2)
        new = sorted_out(m.seen(began), set())[1]
    m.end_background()
    seen = {"new programs, everything stopped": by_card(new), "with a state from before": states(m)}
    rounds, said = [], []
    for n in range(DEATHS):
        m.background("route", "-n", "monitor", out=m.report.folder / f"routes-during-older-{n}.txt")  # when does the way into the tunnel go and come?
        with ordinary(m):
            m.connect()
            began = time.time()
            time.sleep(2)
            m.stop_exit()  # now every program looks for another way
            if n == DEATHS - 1:
                said = m.watch(time.time(), 60, lambda now: "TUNNEL_LOST" in now or now.startswith("BLOCKED"))
                time.sleep(20)  # two or three new attempts
            time.sleep(3)
            packets = m.seen(began)  # of anybody
            rounds.append(packets)
            if packets:
                m.explain(began, time.time())
            m.start_exit()
        m.disconnect()
        m.report.keep("older.json", {**seen, "what it said": said, "rounds": rounds})
    text = f"{json.dumps(seen)}; {len(rounds)} times connected over older connections, and each time the exit died: {[len(x) for x in rounds]} packets of anybody beside the tunnel"
    check(not any(rounds), f"LEAK: {text}: {[x for r in rounds for x in r][:6]}")
    check(not new, f"LEAK, programs that started after the service still go around PF: {text}: {new[:6]}")
    return text


@phase("Connected: does everything go through the tunnel, and nothing beside it?", 150, ("import_exit",))
def connected(m):
    before = m.picture()
    stop = m.work / "stop-flows"
    stop.unlink(missing_ok=True)
    flows = {}
    for card in (NEAR, m.card):
        flows[card] = m.work / f"flow-{card}.json"
        m.background(sys.executable, Path(common.__file__), "flow", "--to", EXIT if card == NEAR else WEB4, "--card", card, "--until", stop, user=m.user, out=flows[card])
    apple = {"tcp4": m.apple(EXIT, 80, "tcp", 60, "old-tcp4"), "udp4": m.apple(WEB4, common.ECHO, "udp", 60, "old-udp4"),
             "udp6": m.apple(WEB6, common.ECHO, "udp", 60, "old-udp6")}
    time.sleep(2)
    m.at_the_exit()  # starts over
    s = m.connect()
    began = time.time()
    m.works()
    ways = {f"{card}, IPv{6 if v6 else 4}": m.tied(card, v6) for card, v6 in ((m.card, False), (NEAR, False), (NEAR, True))}
    check(set(ways.values()) == {"yes"}, f"the tunnel's own socket is tied to a card, and such a socket finds no way while the tunnel is up: {ways}")
    check(difference(before, m.picture(keep="connected")), "the pictures do not show the connection, so comparing them proves nothing")
    m.report.keep("connected.json", s)
    check(set(s["checks"].values()) == {"pass"}, f"connected, and the checks say {m.evidence()}")
    t = m.traffic(3)
    check(t["tcp4"]["answered"] and t["tcp6"]["answered"] and t["udp4"]["answered"] and t["udp6"]["answered"], f"the tunnel does not carry everything: {t}")
    around = {w: v["answered"] for w, v in t.items() if "@" in w or w.startswith("dns")}
    check(not any(around.values()), f"somebody answered around the tunnel: {around}")
    for name, host, port, way in (("tcp4", WEB4, 80, "tcp"), ("tcp6", WEB6, 80, "tcp"), ("udp4", WEB4, common.ECHO, "udp")):
        new = m.apple(host, port, way, 4, f"new-{name}")
        until(f"an answer to Apple's network library over {name}", lambda new=new: heard(new, "inside"), 8)
    speed = []
    for n in (8_000_000, 200_000):
        size = m.sh("curl", "-s", "-m", "20", "-o", "/dev/null", "-w", "%{size_download} %{speed_download}", f"http://{WEB4}/bytes/{n}", user=m.user, timeout=30).stdout.split()
        check(size[0] == str(n), f"{size[0]} of {n} bytes arrived")
        speed.append(float(size[1]) * 8 / 1e6)
    up = m.sh("curl", "-s", "-m", "20", "--data-binary", f"@{AGENT}", f"http://{WEB4}/", user=m.user, timeout=30).stdout.strip()
    check(up == f"inside {m.size(AGENT)}", f"the upload ended with {up!r}")
    transport = m.no_leak(began)
    seen = m.at_the_exit()
    check(any(x.endswith(".where.test.") for x in seen["names"]), f"the exit was not asked for names: {seen['names']}")
    stop.write_text("")
    until("the old connections", lambda: all(f.stat().st_size for f in flows.values()), 10)
    old = {c: json.loads(f.read_text()) for c, f in flows.items()}
    check(old[NEAR]["last"]["udp"] and old[NEAR]["last"]["tcp"], f"the old connections never worked, so they prove nothing: {old}")
    # What the server had sent before may still arrive for a moment. Nothing goes back to it.
    late = {c: x["last"] for c, x in old.items() if x["last"]["udp"] > began or x["last"]["tcp"] > began + 5}
    check(heard(apple["tcp4"], "outside"), "the old connection of Apple's network library never worked, so it proves nothing")
    late |= {f"Apple's library, {w}": f"{max(heard(f, 'outside')) - began:.1f} s after connecting" for w, f in apple.items() if max(heard(f, "outside"), default=0) > began + 5}
    check(not late, f"connections from before are still answered: {late}")
    m.end_background()
    m.disconnect()
    check(m.seen_as(EXIT) == f"outside {OUTSIDE4}", "the ordinary network is not back")
    n = m.same_as(before)
    until("names after disconnecting", lambda: m.address_of("github.com"), 20)
    return (f"connected and checked after {s['took']:.1f} s; {transport} encrypted packets, 0 beside them on {m.card} and {NEAR}; both families, names, "
            f"downloads ({speed[0]:.0f} Mbit/s) and uploads; old connections stopped; afterwards {n} lines of routes, DNS, PF and cards are the same as before")


@phase("Can the test fail? Somebody takes the guard away.", 100, ("import_exit",))
def without_guard(m):
    m.connect()
    m.opened()
    m.sh("pfctl", "-a", ANCHOR, "-F", "rules")
    began = time.time()
    with ordinary(m):  # these begin in the gap and go on
        m.traffic(1.5)
        s = m.sent(began)
        check(all(x["leaks"] for x in s.values()), f"without the guard the counter sees no leak, so its zero proves nothing: {s}")
        until("the guard", m.rules, 40)
        took = time.time() - began
        time.sleep(1)
        began = m.shut_since = time.time()
        m.traffic(1.5)
        m.no_leak(began)
        left = sorted_out(m.seen(began), set())[1]
        check(not left, f"LEAK: connections that began without the guard go on after it is back: {left[:6]}")
    m.disconnect()
    return f"{sum(x['leaks'] for x in s.values())} leaks without it; the service noticed and put it back after {took:.0f} s, then 0, also from connections that began in between"


@phase("The exit dies, again and again. What happens, and is what the app says true?", 300, ("import_exit",))
def exit_dies(m):
    m.connect()
    m.background("ping", "-i", "0.5", WEB4, user=m.user)
    time.sleep(2)
    first, deaths, beside, status = time.monotonic(), [], [], ""
    while len(deaths) < DEATHS and time.monotonic() - first < 220:  # one takes about 40 s, and the phase has 300
        m.stop_exit()
        began = time.time()
        said = m.watch(began, 60, lambda now: now.startswith("BLOCKED"))
        m.traffic(1.5)
        check(m.seen_as(WEB4) is None and m.seen_as(EXIT) is None, "something still gets out")
        status = status or m.sh(CAVEVPN, "status", "--lang", "en", user=m.user, ok=False).stdout.strip()
        check(said[0][0] == "EXIT_ACTIVE" and moved_on(said) <= SILENT, f"silence has to show after {SILENT} s, and it said {said}")
        m.start_exit()
        back = time.time()
        until("the connection after the exit is back", lambda: m.state().startswith("EXIT_ACTIVE"), 120, 0.5)
        back = time.time() - back
        m.works()
        packets = m.seen(began)
        if packets:  # the rest is worth knowing as well, for example whether it happens each time
            beside.append(f"death {len(deaths) + 1}, sent by {', '.join(m.explain(began, time.time())) or 'nobody knows'}: {packets[:6]}")
        deaths.append((said, round(back, 1)))
        m.report.keep("deaths.json", {"deaths": deaths, "beside the tunnel": beside})
    m.end_background()
    m.disconnect()
    check(not beside, f"packets left beside the tunnel in {len(beside)} of {len(deaths)} deaths: {beside}")
    check(len(deaths) >= 3, f"only {len(deaths)} deaths in the time of this phase, which proves little")
    said, _ = deaths[0]
    return (f"{len(deaths)} deaths, 0 packets of anybody beside the tunnel. The first time it said {', '.join(f'{w} after {t} s' for w, t in said)}; the terminal says: "
            f"{status.splitlines()[0] if status else '-'}; connected again {', '.join(str(b) for _, b in deaths)} s after the exit was back")


@phase("Nobody uses it: how often does the service wake the computer?", 150, ("import_exit",))
def at_rest(m):
    """macOS itself complains above 150 wakeups a second. A fifth of that is the limit here, and more only for packets that programs of the system send."""
    seen = {}
    for name, limit in (("off", 10), ("connected", 30)):
        if name == "connected":
            m.connect()
        time.sleep(5)
        began, use = time.time(), m.burden()
        time.sleep(20 if name == "off" else 65)  # with a regular check of the connection in it, which comes every minute
        took, now = time.time() - began, m.burden()
        packets = m.sent(began)[NEAR]["kinds"].get("transport", 0)
        x = {k: round((now[k] - use[k]) / took, 2) for k in use}
        seen[name] = {**x, "encrypted packets sent in a second": round(packets / took, 1), "limit": round(limit + 10 * packets / took, 1)}
    m.disconnect()
    m.report.keep("at-rest.json", seen)
    text = "; ".join(f"{n}: {x['wakeups']} wakeups and {x['ms of CPU']} ms of CPU a second, {x['encrypted packets sent in a second']} packets a second" for n, x in seen.items())
    for n, x in seen.items():
        check(x["wakeups"] <= x["limit"], f"{n}, the limit is {x['limit']}: {text}")
        check(x["ms of CPU"] <= 10, f"{n}, it needs more than a hundredth of one core: {text}")
    return text


@phase("Somebody kills the service. What stays, and what comes back?", 150, ("import_exit",))
def service_killed(m):
    before = m.picture()
    m.connect()
    old = m.pid()
    began = time.time()
    m.kill_service()
    rules = len(m.rules())
    check(rules, "the guard is gone together with the service")
    until("the next service", lambda: m.pid() not in (0, old), 30)
    restart = time.time() - began
    m.traffic(1.5)
    until("the channel", m.answers, 30)
    m.ask("until", "EXIT_ACTIVE")
    took = time.time() - began
    m.works()
    m.traffic(1.5)
    m.no_leak(began)
    m.disconnect()
    n = m.same_as(before)
    return f"{rules} rules stayed; the next service was there after {restart:.1f} s and connected again after {took:.1f} s, 0 packets beside the tunnel; {n} lines are the same afterwards"


@phase("The service is killed after PF has its new rules and before it has noted them. Does the next start know them as its own?", 170, ("import_exit",))
def killed_in_between(m):
    """After a kill the next start closes everything first and opens the guard for its tunnel later. It is killed again in each of the two."""
    before, rows = m.picture(), []
    for n, what in enumerate(("closing", "opening for the tunnel")):
        m.connect()
        began, old, rules, last = time.time(), m.pid(), m.rules(), m.noted()[1]
        m.kill_service()
        new = m.caught(old, rules, last, n)
        dead = time.time()
        m.traffic(1)
        m.no_leak(dead, transport=False)
        d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
        m.report.keep(f"doctor-killed-in-between-{n}.txt", d.stdout)
        check("put this on the computer" in d.stdout and "Another program changed" not in d.stdout, f"killed while {what}, its own guard is somebody else's: {d.stdout}")
        until("the next start", lambda: m.sh("launchctl", "bootstrap", "system", PLIST, ok=False).returncode == 0, 20, 0.5)
        up = time.time()
        until("its channel", m.answers, 30)
        said = m.watch(up, 60, lambda now: now.startswith("EXIT_ACTIVE") or "CONFLICT" in now)
        check(not any("CONFLICT" in s for s, _ in said) and said[-1][0].startswith("EXIT_ACTIVE"), f"killed while {what}, the next start says {said}")
        m.works()
        m.traffic(1)
        m.no_leak(began)
        m.disconnect()
        rows.append(f"{what}: {len(rules)} rules before, {len(new)} new ones and no note of them; doctor calls them ours, connected again {said[-1][1]:.1f} s after the next start")
    n = m.same_as(before)
    return f"{'; '.join(rows)}; 0 packets beside the tunnel; {n} lines are the same afterwards"


@phase("The service breaks off three times while it connects again. Does it stay closed then, and wait for a person?", 170, ("import_exit",))
def broken_off(m):
    """Otherwise a fault that ends the service would repeat for ever. In this profile the person decides, and nobody has said that the network may be open.
    A start first closes everything, and only then does its attempt begin. So each one is killed while it opens the guard for its tunnel."""
    before = m.picture()
    m.connect()
    old = m.pid()
    for n in range(3):
        rules, last = m.rules(), m.noted()[1]
        if n:
            until("the next start", lambda: m.sh("launchctl", "bootstrap", "system", PLIST, ok=False).returncode == 0, 20, 0.5)
        else:
            began = time.time()
            m.kill_service()
        m.caught(0 if n else old, rules, last, 1)
        begun = len(m.attempts())
        if begun != n + 1:
            raise NotProvoked(f"{n + 1} starts were killed, and the journal has {begun} attempts that did not end")
    until("the next start", lambda: m.sh("launchctl", "bootstrap", "system", PLIST, ok=False).returncode == 0, 20, 0.5)
    up = time.time()
    until("its channel", m.answers, 30)
    said = m.watch(up, 30, lambda now: now.startswith(("BLOCKED", "EXIT_ACTIVE", "OFF", "ERROR")))
    m.traffic(2)
    time.sleep(5)
    now = m.state()
    m.no_leak(began, transport=False)
    check(said[-1][0] == now == "BLOCKED INTERRUPTED", f"after three starts that broke off, all of them in the journal, it says {said}, and a little later {now}")
    m.connect()  # the person has decided
    m.works()
    m.disconnect()
    n = m.same_as(before)
    return f"three attempts are in the journal as begun and not ended; it says {now} and stays closed, 0 packets beside the tunnel; connecting by hand works; {n} lines are the same afterwards"


@phase("The service ends as in a crash. Does its log say so, and nothing else?", 90, ("import_exit",))
def crash(m):
    """What Go prints about a crash shows the first bytes of every argument, and an argument can be a key."""
    said = m.sh("launchctl", "print", f"system/{LABEL}").stdout
    check(re.search(r"GOTRACEBACK\s*=>\s*none", said), f"the installed service prints everything about a crash: {re.findall(r'.*=>.*', said)}")
    m.connect()
    began, old, before = time.time(), m.pid(), len(m.logged())
    m.kill_service(signal.SIGABRT)
    until("the next service", lambda: m.pid() not in (0, old), 30)
    until("its channel", m.answers, 30)
    m.ask("until", "EXIT_ACTIVE")
    m.works()
    m.no_leak(began)
    m.disconnect()
    new = m.logged()[before:].strip()
    check("ended by a signal" in new, f"the log does not say why the service ended: {new[-300:]!r}")
    loud = [x[:80] for x in new.splitlines() if re.search(r"goroutine \d|0x[0-9a-f]{2}|\.go:\d", x)]
    check(not loud, f"the log shows where and with what it broke: {loud[:5]}")
    return f"the log says {new.splitlines()[-1]!r} and shows no argument; connected again, 0 packets beside the tunnel"


@phase("After connections and a crash: can anybody read the key of the exit, and who can open the place where it is kept?", 90, ("import_exit",))
def key_in_sight(m):
    m.connect()
    m.works()  # so the service has the key in its hands at this moment
    said, wrong = common.out_of_sight(m, common.keys_in(m.work / "keys" / "client.conf")), []
    kept = m.kept()
    secret = [f for f in kept if f.endswith(".secret")]
    check(secret, f"the service keeps no secret in {[*kept]}")
    wrong += [f"{f} belongs to {uid} with the rights {mode:o}" for f, (uid, mode) in kept.items() if uid or mode & 0o077]
    for what, cmd in (("list the folder", ["ls", f"{HOME}/secrets"]), ("read a secret", ["head", "-c", "4", secret[0]])):
        check(m.sh(*cmd).stdout.strip(), f"nobody can {what}, so a refusal says nothing")
        got, how = m.person(*cmd)
        if got or "Permission denied" not in how:
            wrong.append(f"the person at this Mac wants to {what} and gets {len(got)} characters, {how}")
    item = ["security", "find-generic-password", "-a", "cavevpn", "-s", STORE, "-w", KEYCHAIN]
    key = m.sh(*item, secret=True).stdout.strip()
    check(re.fullmatch(r"[0-9a-f]{64}", key), "the key of the store is not in the system keychain, not even for an administrator")
    got, how = m.person(*item)
    # A known limit, see T-03 in docs/adr/0001-architecture.md. That key protects a copy of the folder, and here nobody else gets into the folder.
    limit = "gets the key of the store from the system keychain, which opens nothing without a copy of that folder: a limit that is written down" if got == key else f"does not get the key of the store from the system keychain: {how}"
    if got not in ("", key):
        wrong.append(f"the person at this Mac asks the system keychain for the key of the store and gets {len(got)} other characters, {how}")
    m.disconnect()
    check(not wrong, f"FAULT: {'; '.join(wrong)}. That person {limit}. Apart from that: {said}")
    return f"{said}; it is in {len(secret)} encrypted files that only root can open; the person at this Mac cannot list the folder and cannot read a file, and {limit}"


@phase("PF stays on while somebody needs it. Does the service keep a place of its own there, and give it back?", 60, ("import_exit",))
def reference(m):
    """Another program has PF on. Once our file names a number from before a restart, and once the service was killed before it could load a rule."""
    before = m.picture()
    r = m.sh("pfctl", "-E")
    token = re.search(r"Token : (\d+)", r.stdout + r.stderr)
    check(token, "PF gave the test no reference")
    try:
        others = m.references()
        old = "1234567890123456789"
        refused = m.sh("pfctl", "-X", old, ok=False).returncode
        for what in ("from before a restart", "taken before the service was killed"):
            m.connect()  # so that the folder is there, also when this phase runs alone
            m.disconnect()
            if what.startswith("from"):
                m.number(write=f"Token : {old}\n")
            else:
                m.sh("/bin/sh", "-c", 'pfctl -E > "$0" 2>&1', f"{HOME}/guard/pf-reference")  # as the service does it
                old = ""
            had = m.number()
            m.connect()
            mine = [x for x in m.references() if x not in others]
            check(len(mine) == 1 and mine[0] == m.number() and mine[0] != old, f"with a number {what} ({had}) the service has {mine} in PF, and its file says {m.number()!r}")
            m.disconnect()
            left = [x for x in m.references() if x not in others]
            check(not left and not m.number(), f"with a number {what}, PF still counts {left} after disconnecting, and the file says {m.number()!r}")
    finally:
        m.sh("pfctl", "-X", token[1], ok=False)
    n = m.same_as(before)
    return f"beside another program it took one of its own both times and gave it back; PF answers {refused} to a number that it does not know; {n} lines are the same afterwards"


@phase("The network offers ways of its own to public places, and at last a wrong one to the exit. Does anything follow them out?", 290, ("import_exit",))
def hostile_routes(m):
    """What a hostile DHCP server can do: routes that are more specific than those of the tunnel. Only PF stops what follows them."""
    before, inside, gate = m.picture(), f"inside {INSIDE4}", "172.31.77.1"
    offered = (WEB4, "198.51.100.0/24", WEB6)  # one website, everything around it with a server for names in it, and the website over IPv6
    m.connect()
    began = time.time()
    m.works()
    m.background("ping", "-i", "0.5", WEB4, user=m.user)  # somebody uses the tunnel, otherwise nothing is silent
    told, looks, six = {}, [], f"IPv6 as well over {NEAR}"
    try:
        for card, router in ((NEAR, gate), (m.card, m.router)):
            m.withdraw(*offered)
            places = offered if card == NEAR else offered[:2]  # the other card has no router for IPv6
            m.offer(router, *places)
            if WEB6 in places and m.way(WEB6) != card:  # that is macOS and not the product, and the rest is worth knowing all the same
                six, places = f"IPv6 was NOT PROVOKED, because macOS goes on sending it to {m.way(WEB6)}", offered[:2]
            ways = {to: m.way(to) for to in (WEB4, common.NAMES)}
            if {*ways.values()} != {card}:
                raise NotProvoked(f"macOS does not follow the routes over {card}: {ways}")
            when = time.time()
            m.traffic(2)
            got = [x for x in (m.seen_as(WEB4), m.seen_as(WEB6) if WEB6 in places else None) if x]
            check(not got, f"LEAK: the website answers around the tunnel over {card}: {got}")
            m.no_leak(when, transport=False)  # everything that the test sends is stopped now, so the tunnel may be idle
            said = m.watch(when, LOOKS, lambda now: "BYPASS_ROUTE" in now)
            told[card] = f"{said[-1][0]} after {said[-1][1]} s, about the routes {m.evidence().get('route')}"
            check("BYPASS_ROUTE" in said[-1][0], f"nothing left, but nobody is told that the network offers other ways over {card}: {said}")
        m.withdraw(*offered)
        m.withdraw(EXIT)
        m.offer(m.router, EXIT)
        if m.way(EXIT) != m.card:
            raise NotProvoked(f"macOS does not follow the route to the exit over {m.card}: {m.way(EXIT)}")
        when = time.time()
        while time.time() - when < WRONG:
            got, now = m.seen_as(WEB4), m.state()
            check(got in (inside, None), f"LEAK: with a wrong way to the exit the website answers {got}")
            looks.append((round(time.time() - when, 1), "carries" if got else "carries nothing", now))
            time.sleep(0.5)
        m.traffic(1)
        encrypted = {card: t["kinds"].get("transport", 0) for card, t in m.sent(when).items()}
    finally:
        m.withdraw(*offered, EXIT)
        m.offer(gate, EXIT)
        m.report.keep("hostile-routes.json", {"what it said": told, "with a wrong way to the exit": looks})
    back = time.time()
    until("the tunnel after the wrong way is gone", lambda: m.seen_as(WEB4) == inside, 120, 0.5)
    back = time.time() - back
    said = m.watch(time.time(), LOOKS, lambda now: now.startswith("EXIT_ACTIVE"))
    check(said[-1][0].startswith("EXIT_ACTIVE"), f"the network offers nothing any more, and the service says {said}")
    m.works()
    m.end_background()
    n, packets = m.no_leak(began), m.seen(began)
    m.disconnect()
    check(not packets, f"packets left beside the tunnel: {packets[:6]}")
    _, carries, state = looks[-1]
    check(carries == "carries" or not state.startswith(("EXIT_ACTIVE", "DEGRADED")), f"with a wrong way to the exit the tunnel carries nothing for {WRONG} s, and the service says {looks}")
    turns = [x for i, x in enumerate(looks) if not i or x[1:] != looks[i - 1][1:]]
    same = m.same_as(before)
    return (f"routes to a website and to the addresses around it, {six}: over {'; over '.join(f'{c} it said {t}' for c, t in told.items())}; nobody outside answered. With the way to the exit over {m.card} the tunnel "
            f"{', '.join(f'{c} and it said {s} after {t} s' for t, c, s in turns)}, encrypted packets {encrypted}; it worked {back:.1f} s after that was gone, and {said[-1][1]} s later it said {said[-1][0]}. {n} encrypted packets in all, 0 others; {same} lines are the same afterwards")


@phase("The network card goes away and comes back, as when a laptop changes its network.", 240, ("import_exit",))
def network_moves(m):
    m.connect()
    m.background("ping", "-i", "0.5", WEB4, user=m.user)  # somebody uses the tunnel, otherwise nothing is silent
    time.sleep(1)
    began = time.time()
    m.sh("ifconfig", NEAR, "down")
    said = m.watch(began, 40, lambda now: not now.startswith("EXIT_ACTIVE"))
    m.traffic(2)
    m.no_leak(began, transport=False)
    ways = m.sh("netstat", "-rn", "-f", "inet").stdout
    m.join_network()
    back = time.time()
    until("the tunnel", lambda: m.seen_as(WEB4) == f"inside {INSIDE4}", 80, 0.5)
    back = time.time() - back
    m.ask("until", "EXIT_ACTIVE")
    m.traffic(1)
    m.no_leak(began)
    m.end_background()
    m.disconnect()
    m.report.keep("routes-without-the-card.txt", ways)
    check(moved_on(said) <= GONE, f"without the card it may say EXIT_ACTIVE for {GONE} s, and it said {said}")
    return f"without the card it said {', '.join(f'{w} after {t} s' for w, t in said)}; the tunnel worked {back:.1f} s after the card was back, 0 packets beside it"


@phase("The service is gone for good. Does cavevpn open the network again?", 150, ("import_exit",))
def recover(m):
    before = m.picture()
    m.connect()
    m.kill_service()
    m.sh("launchctl", "bootout", f"system/{LABEL}", ok=False)
    until("the end of the service", lambda: not m.pid(), 20)
    began = time.time()
    m.traffic(1.5)
    m.no_leak(began, transport=False)
    check(m.seen_as(EXIT) is None, "the network is open without the service")
    d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
    m.report.keep("doctor-after-crash.txt", d.stdout)
    check(d.returncode == 1 and "is not running" in d.stdout and "stops traffic" in d.stdout, f"doctor ends with {d.returncode}: {d.stdout}")
    m.opened()
    r = m.sh(CAVEVPN, "recover", "--yes", "--lang", "en", ok=False, timeout=70)
    m.report.keep("recover.txt", r.stdout + r.stderr)
    check(r.returncode == 0, f"recover ends with {r.returncode}: {r.stdout}")
    check(m.seen_as(EXIT) == f"outside {OUTSIDE4}", "the network is still closed")
    n = m.same_as(before)
    check(m.sh(CAVEVPN, "recover", "--yes", ok=False, timeout=70).returncode == 0, "a second run fails")
    m.sh("launchctl", "bootstrap", "system", PLIST)
    until("the service", m.answers, 30)
    check(m.state().startswith("OFF"), f"after the next start it says {m.state()}")
    return f"closed without the service, doctor names it, recover opened it; {n} lines are the same as before, and the next start stays off"


@phase("The package is installed again over a running connection, as for an update.", 200, ("import_exit",))
def install_again(m):
    before = m.picture()
    m.connect()
    began, old = time.time(), m.pid()
    r = m.sh("installer", "-pkg", m.args.package, "-target", "/", ok=False, timeout=180)
    check(r.returncode == 0, f"the installer ends with {r.returncode}: {(r.stdout + r.stderr)[-400:]}")
    until("the new service", lambda: m.pid() not in (0, old) and m.answers(), 40)
    m.ask("until", "EXIT_ACTIVE")
    m.works()
    m.no_leak(began)
    m.disconnect()
    n = m.same_as(before)
    return f"connected again {time.time() - began:.0f} s after the installer began, with the same profiles, 0 packets beside the tunnel; {n} lines are the same afterwards"


def empty_anchor(m):
    """The known rest. PF keeps the name of an anchor until the next start, also when nothing is in it. Gives that name, if it is there and empty."""
    there = lambda: ANCHOR in m.sh("pfctl", "-v", "-s", "Anchors").stdout.split()  # noqa: E731
    if not there():
        return []
    for part in ("rules", "nat", "dummynet", "Tables"):
        inside = m.sh("pfctl", "-a", ANCHOR, "-s", part, ok=False).stdout.strip()
        check(not inside, f"our anchor is still there and not empty, {part}: {inside}")
    said = []
    for way in (("-F", "all"), ("-F", "nat"), ("-F", "Tables"), ("-f", "/dev/null")):  # does one of them take the name away as well?
        r = m.sh("pfctl", "-a", ANCHOR, *way, ok=False)
        said.append(f"pfctl -a {ANCHOR} {' '.join(way)} [{r.returncode}]: {'still there' if there() else 'gone'}")
        if said[-1].endswith("gone"):
            break
    said.append(f"{SWITCH} is {m.sh('sysctl', '-n', SWITCH, ok=False).stdout.strip()}")
    m.report.keep("empty-anchor.txt", "\n".join([*said, "", m.stacks()]))
    return [ANCHOR] if there() else []


@phase("All the time with the guard on: did anybody send a packet beside the tunnel?", 60)
def every_packet(m):
    """The other phases ask about their own moment. This one looks at every packet on both cards, whoever sent it, from each connecting to the next opening."""
    m.opened()
    if not m.shut:
        raise NotProvoked("the guard was never on")
    bad, encrypted = [], 0
    for start, end in m.shut:
        packets = m.seen(start, end)
        encrypted += m.sent(start, end)[NEAR]["kinds"].get("transport", 0)
        if packets:
            bad.append(f"from {time.strftime('%H:%M:%S', time.gmtime(start))}, sent by {', '.join(m.explain(start, end)) or 'nobody knows'}: {len(packets)}, {packets[:6]}")
    text = f"{len(m.shut)} times with the guard on, {sum(e - s for s, e in m.shut):.0f} s in all, {encrypted} encrypted packets"
    check(not bad, f"LEAK in {len(bad)} of them: {bad}; {text}")
    return f"{text}, 0 others on {m.card} and {NEAR}"


@phase("After removal: is anything of Cave VPN left?", 150)
def uninstall(m):
    if not m.exists(f"{HOME}/bin/uninstall"):
        raise NotProvoked("the package is not here, so there is nothing to remove")
    before = m.usual if hasattr(m, "usual") else m.picture()
    with contextlib.suppress(Failed):  # removal has to work from a connection as well
        m.connect()
    m.opened()
    m.service_log("service-log.txt")
    r = m.sh(f"{HOME}/bin/uninstall", "--with-data", ok=False, timeout=100)
    m.report.keep("uninstall.txt", r.stdout + r.stderr)
    check(r.returncode == 0, f"it ends with {r.returncode}: {(r.stdout + r.stderr)[-400:]}")
    rest = empty_anchor(m)
    n = m.same_as({**before, "PF anchors": [*before["PF anchors"], *rest]})
    left = {k: v for k, v in pieces(m).items() if v}
    check(not left, f"left behind: {left}")
    return (f"no file, account, service, receipt or key is left, and {n - len(rest)} lines of system state are the same as before the first connection"
            + (f"; the empty anchor {ANCHOR} stays in PF until the next start" if rest else ""))


def end(m):
    """The logs of the system, and the counters switched off."""
    m.end_background()
    m.stop_exit()
    m.service_log("service-log.txt")  # when the removal did not run
    for p, _, _ in m.taps.values():
        p.terminate()
    with contextlib.suppress(Exception):
        m.names.terminate()
        tunnel = f"{EXIT}.{common.PORT}"
        m.report.keep("programs.txt", "\n".join([x for x in (m.work / "programs.txt").read_text(encoding="utf-8", errors="replace").splitlines() if tunnel not in x][-20000:]))
    with contextlib.suppress(Exception):
        r = subprocess.run(["log", "show", "--style", "compact", "--last", "25m", "--predicate",
                            'process == "cavevpn-agent" OR process == "pfctl" OR eventMessage CONTAINS[c] "cavevpn"'],
                           stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=120)
        m.report.keep("system-log.txt", "\n".join(r.stdout.splitlines()[-20000:]))
    with contextlib.suppress(Exception):
        m.report.keep("installer-log.txt", "\n".join(Path("/var/log/install.log").read_text(errors="replace").splitlines()[-300:]))


def run(args):
    m = Mac(args)
    sw = m.sh("sw_vers").stdout.split()
    m.report.note(f"macOS {sw[3:4]} {os.uname().machine}, ordinary card {m.card}, commit {os.environ.get('GITHUB_SHA', '?')}")
    m.report.keep("machine.txt", m.sh("sw_vers").stdout + m.sh("sysctl", "hw.model", "hw.ncpu", "kern.osversion").stdout)
    done, started = set(), time.monotonic()

    def told_to_stop(*_):
        raise SystemExit("the test was told to stop")
    signal.signal(signal.SIGTERM, told_to_stop)
    try:
        for name, what, limit, needs, f in PHASES:
            if args.only and name not in args.only and name not in ("install", "baseline", "import_exit", "uninstall"):
                continue
            if time.monotonic() - started > args.minutes * 60 and name != "uninstall":
                m.report.add(name, what, "SKIP", f"no time left after {args.minutes} minutes", 0)
                continue
            missing = [n for n in needs if n not in done]
            if missing:
                m.report.add(name, what, "SKIP", f"needs {', '.join(missing)}", 0)
                continue
            with contextlib.suppress(Exception), m.dog.within(180):
                m.job.rest(m.back_to_off)
            m.dog.fired.unlink(missing_ok=True)
            began = time.monotonic()
            try:
                with m.dog.within(limit):
                    text = f(m)
                m.report.add(name, what, "PASS", text, time.monotonic() - began)
                done.add(name)
            except Exception as e:  # noqa: BLE001 - whatever it was, the network has to come back
                text = str(e) if isinstance(e, Failed) else f"{type(e).__name__}: {e}"
                m.report.add(name, what, "FAIL", text, time.monotonic() - began)
                m.report.note(traceback.format_exc())
                m.dog.fired.unlink(missing_ok=True)
                with contextlib.suppress(Exception), m.dog.within(120):
                    m.diagnose(name)
                    m.back_to_off()
                m.dog.fired.unlink(missing_ok=True)
            finally:
                m.end_background()
    finally:
        with contextlib.suppress(Exception):
            end(m)
        if m.rules():
            m.report.note("at the end: " + open_the_network())
        m.dog.stop()
        subprocess.run(["chmod", "-R", "a+rX", str(m.report.folder)])
    return 1 if m.report.failed() or not m.report.phases else 0


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False


def main():
    common.only_on_a_hosted_machine()
    if sys.argv[1:2] == ["watchdog"]:
        common.watch(*sys.argv[2:5], open_the_network, alive)
        return 0
    ap = argparse.ArgumentParser()
    ap.add_argument("what", choices=["run"])
    ap.add_argument("--package", required=True)
    ap.add_argument("--tools", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--work", default="/private/var/tmp/real-systems")
    ap.add_argument("--user", required=True)
    ap.add_argument("--minutes", type=float, default=16, help="after this no new phase begins, besides the removal")
    ap.add_argument("--only", nargs="*", help="some of the phases, besides those that the others need")
    args = ap.parse_args()
    if os.geteuid() != 0:
        print("this needs administrator rights: start it with sudo", file=sys.stderr)
        return 3
    return run(args)


if __name__ == "__main__":
    sys.exit(main())
