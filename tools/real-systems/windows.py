#!/usr/bin/env python3
"""Tries the real package of Cave VPN on a real Windows: a hosted machine of GitHub that is thrown away afterwards.

    python tools/real-systems/windows.py run --package FOLDER --tools FOLDER --out FOLDER

The signed WireGuard driver is not in the package, so the service cannot connect. It has to say so and change nothing. The
guard does not need the driver. The code of the product puts it into the real filtering platform of Windows here, and pktmon
counts on the network card what still gets out. A process that is ended by force leaves the network closed, and the real
"cavevpn recover" has to open it.

With wireguard.dll beside the package (see .github/workflows/real-systems.yml, off by default) it also connects. The exit then
runs in a container, which is a computer of its own behind a virtual switch: an address of this computer would prove nothing,
because Windows lets such traffic pass inside.
"""
import argparse
import contextlib
import ctypes
import json
import os
import re
import subprocess
import sys
import time
import traceback
import xml.etree.ElementTree as ET
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import common  # noqa: E402 - needs the path above
from common import PORT, WEB4, WEB6, Failed, Report, Watchdog, check, difference, until  # noqa: E402

SERVICE = "CaveVPNAgent"
PROGRAMS = Path(os.environ.get("ProgramFiles", r"C:\Program Files")) / "Cave VPN"
DATA = Path(os.environ.get("ProgramData", r"C:\ProgramData")) / "Cave VPN"
CAVEVPN = PROGRAMS / "cavevpn.exe"
NAMES = r"HKLM\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig"
INSIDE4, INSIDE6 = "10.77.201.2", "fd77:0:201::2"
DRIVER = "signed-wireguard-driver"

PICTURE = r"""
$ErrorActionPreference = 'SilentlyContinue'
@{
  'routes'       = @(Get-NetRoute | ForEach-Object { "$($_.DestinationPrefix) $($_.NextHop) $($_.InterfaceAlias) $($_.RouteMetric)" })
  'addresses'    = @(Get-NetIPAddress | ForEach-Object { "$($_.IPAddress)/$($_.PrefixLength) $($_.InterfaceAlias)" })
  'cards'        = @(Get-NetIPInterface | ForEach-Object { "$($_.InterfaceAlias) $($_.AddressFamily) $($_.NlMtu) $($_.InterfaceMetric)" })
  'name servers' = @(Get-DnsClientServerAddress | ForEach-Object { "$($_.InterfaceAlias) $($_.AddressFamily) $($_.ServerAddresses -join ',')" })
  'name rules'   = @(Get-DnsClientNrptRule | ForEach-Object { "$($_.Namespace) $($_.NameServers -join ',')" })
  'firewall'     = @(Get-NetFirewallProfile | ForEach-Object { "$($_.Name) $($_.Enabled) $($_.DefaultOutboundAction)" })
} | ConvertTo-Json -Depth 4 -Compress
"""


class Refused(Failed):
    def __init__(self, text):
        super().__init__(text)
        try:
            self.error = json.loads(text)
        except ValueError:
            self.error = {}


def our_filters(xml):
    """The names of our entries in what "netsh wfp show state" writes: filters, sublayer and provider."""
    return sorted(x for x in re.findall(r"<name>([^<]*)</name>", xml) if re.match(r"cavevpn( boot)?: |Cave VPN$", x))


def read_text(raw):
    return raw.decode("utf-16" if raw[:2] in (b"\xff\xfe", b"\xfe\xff") else "utf-8", errors="replace")


def items(xml):
    """Every <item> in what netsh writes. A list that was cut off has none."""
    with contextlib.suppress(ET.ParseError):
        return [*ET.fromstring(re.sub(r"^\s*<\?xml[^>]*\?>", "", xml.lstrip("\ufeff"))).iter("item")]
    return []


def filter_names(xml):
    """Number and name of every filter in what "netsh wfp show state" writes. That list can hold signs that no XML may have."""
    return {n: name for name, n in re.findall(r"<filterKey>[^<]*</filterKey>(?:(?!<filterKey>).)*?<name>([^<]*)</name>(?:(?!<filterKey>).)*?<filterId>(\d+)</filterId>", xml, re.S)}


def drops(xml, names):
    """What Windows itself says it threw away, from "netsh wfp show netevents": time, protocol, where to, and which filter it was."""
    out = []
    for i in items(xml):
        head, drop = i.find("header"), i.find("classifyDrop")
        if head is None or drop is None:
            continue
        number = drop.findtext("filterId")
        out.append({"at": head.findtext("timeStamp") or "", "protocol": head.findtext("ipProtocol") or "",
                    "to": f"{head.findtext('remoteAddrV4') or head.findtext('remoteAddrV6') or '?'}:{head.findtext('remotePort') or '?'}",
                    "filter": names.get(number, f"unknown filter {number}")})
    return out


def datagrams(marks, packets):
    """Every datagram the test sent carries a number. Whether it left is what the network card saw, not what Windows answered."""
    return [{**{k: m[k] for k in ("text", "want", "said")}, "left": sum(m["id"].encode() in frame for _, frame in packets)} for m in marks if m["state"] == "datagram"]


def alive(pid):
    # os.kill(pid, 0) would send Ctrl+C here.
    k = ctypes.windll.kernel32
    h = k.OpenProcess(0x1000, False, pid)
    if not h:
        return False
    code = ctypes.c_ulong()
    ok = k.GetExitCodeProcess(h, ctypes.byref(code))
    k.CloseHandle(h)
    return bool(ok) and code.value == 259


def open_the_network():
    """What the watchdog does: without the service first, then with the test program that deletes the filters itself."""
    real = os.environ.get("CAVEVPN_REAL_PROGRAM", "")  # the scenario sets it before it starts the watchdog
    out = []
    for cmd in (["taskkill", "/f", "/im", "cavevpn-agent.exe"], ["sc", "stop", SERVICE], [real, "-test.run=^TestRealOpen$"], [str(CAVEVPN), "recover", "--yes"]):
        with contextlib.suppress(Exception):
            r = subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, errors="replace", timeout=40, env={**os.environ, "CAVEVPN_REAL_SYSTEM": "1", "CAVEVPN_REAL_OPEN": "1"})
            out.append(f"{cmd[0]}: {r.returncode}")
    return "\n".join(out)


class Computer:
    def __init__(self, args):
        self.args = args
        self.report = Report(args.out)
        self.work = Path(args.work)
        self.work.mkdir(parents=True, exist_ok=True)
        self.package, self.tools = Path(args.package), Path(args.tools)
        os.environ["CAVEVPN_REAL_PROGRAM"] = str(self.tools / "real.exe")
        self.dog = Watchdog(Path(__file__).resolve(), self.report.folder)
        self.driver = (self.package / "wireguard.dll").exists()
        self.exit_at = (common.EXIT, PORT)
        self.captures = 0
        way = json.loads(self.shell("Get-NetRoute -DestinationPrefix 0.0.0.0/0 | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1 "
                                    "NextHop, InterfaceIndex, InterfaceAlias | ConvertTo-Json -Compress"))
        self.router, self.card, self.card_name = way["NextHop"], str(way["InterfaceIndex"]), way["InterfaceAlias"]
        self.macs = self.addresses_of_cards()

    # ----------------------------------------------------------------- tools

    def sh(self, *cmd, ok=True, timeout=60, secret=False, env=None):
        cmd = [str(x) for x in cmd]
        try:
            r = subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=timeout,
                               env={**os.environ, **(env or {})})
        except subprocess.TimeoutExpired:
            raise Failed(f"{Path(cmd[0]).name} did not end within {timeout} s") from None
        with open(self.report.folder / "commands.txt", "a", encoding="utf-8") as f:
            f.write(f"{time.strftime('%H:%M:%S')} [{r.returncode}] {'...' if secret else ' '.join(cmd)[:300]}\n")
        if ok and r.returncode != 0:
            raise Failed(f"{'the command' if secret else ' '.join(cmd)[:200]} ended with {r.returncode}: {(r.stdout + r.stderr)[-600:]}")
        return r

    def shell(self, text, ok=True, timeout=60):
        return self.sh("powershell", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; " + text, ok=ok, timeout=timeout).stdout.strip()

    def addresses_of_cards(self):
        """The hardware addresses of every way out: the ordinary card and, if there is one, the switch of the containers."""
        out = json.loads(self.shell("ConvertTo-Json -Compress @(Get-NetAdapter -IncludeHidden | Where-Object { $_.MacAddress -and ($_.ifIndex -eq " + self.card +
                                    " -or $_.Name -like 'vEthernet*') } | ForEach-Object { $_.MacAddress })"))
        macs = [bytes.fromhex(x.replace("-", "")) for x in out]
        check(macs, "the network card has no hardware address")
        return macs

    def picture(self, keep=None):
        out = {k: sorted(v) for k, v in json.loads(self.shell(PICTURE)).items()}
        file = self.work / "wfp.xml"
        self.sh("netsh", "wfp", "show", "state", f"file={file}", timeout=90)
        out["our filters"] = our_filters(read_text(file.read_bytes()))
        out["our key for names"] = ["there"] if "CAFE00000001" in self.sh("reg", "query", NAMES, ok=False).stdout.upper() else []
        if keep:
            self.report.keep(f"{keep}.json", out)
        return out

    def same_as(self, before, seconds=20):
        last = []

        def same():
            last[:] = difference(before, self.picture())
            return not last
        try:
            until("the old state", same, seconds, 1)
        except Failed:
            raise Failed(f"{len(last)} differences to the time before: " + "; ".join(last[:12])) from None
        return sum(map(len, before.values()))

    @contextlib.contextmanager
    def counting(self):
        """pktmon looks at the network cards, below the filtering platform. What it saw is in the list afterwards."""
        self.captures += 1
        etl, png = self.work / f"{self.captures}.etl", self.work / f"{self.captures}.pcapng"
        packets = []
        self.sh("pktmon", "stop", ok=False)
        self.sh("pktmon", "start", "--capture", "--comp", "nics", "--pkt-size", "200", "--file-name", etl)
        try:
            time.sleep(0.5)
            yield packets
            time.sleep(0.5)
        finally:
            self.sh("pktmon", "stop")
        self.sh("pktmon", "etl2pcap", etl, "--out", png, timeout=90)
        packets += common.read_pcapng(png.read_bytes())

    def tally(self, packets, start=0.0, end=float("inf")):
        """The same packet can be seen at more than one place of a card. That changes a count, but never one of zero."""
        all_ = [common.tally(packets, mac, start, end, self.exit_at) for mac in self.macs]
        kinds = {}
        for t in all_:
            for k, n in t["kinds"].items():
                kinds[k] = kinds.get(k, 0) + n
        goodbye = kinds.get("goodbye4", 0) + kinds.get("goodbye6", 0)
        return {"kinds": kinds, "leaks": sum(t["leaks"] for t in all_) - goodbye, "goodbye": goodbye, "samples": [s for t in all_ for s in t["samples"]]}

    def lines(self, packets, start, end, zero):
        """Every packet that may be a leak, with its time after the moment zero and its length. The report keeps them all."""
        return [x for mac in self.macs for x in common.lines(packets, mac, start, end, zero, self.exit_at)]

    def traffic(self, seconds=2.0):
        r = self.sh(sys.executable, Path(common.__file__), "traffic", "--seconds", seconds, "--card", self.card, "--router", self.router, timeout=seconds + 40)
        return json.loads(r.stdout)

    def web(self, url="http://github.com/", *more):
        """The status code or the text of a page. None when nothing came."""
        r = self.sh("curl.exe", "-s", "-m", "5", "--noproxy", "*", *more, url, ok=False)
        return r.stdout.strip() if r.returncode == 0 else None

    def open_now(self):
        return self.web("http://github.com/", "-o", "NUL", "-w", "%{http_code}") not in (None, "000")

    # ----------------------------------------------------------------- the product

    def ask(self, *args, timeout=130):
        r = self.sh(self.tools / "ask.exe", *(a if isinstance(a, str) else json.dumps(a) for a in args), ok=False, timeout=timeout, secret=args[0] == "exits.inspect")
        if r.returncode != 0:
            raise Refused(r.stderr.strip())
        return json.loads(r.stdout)

    def answers(self):
        try:
            self.ask("core.snapshot")
            return True
        except Refused:
            return False

    def state(self):
        s = self.ask("core.snapshot")
        return " ".join(filter(None, (s["state"], s["reasonCode"])))

    def pid(self):
        m = re.search(r"PID\s*:\s*(\d+)", self.sh("sc", "queryex", SERVICE, ok=False).stdout)
        return int(m[1]) if m else 0

    def add_profile(self, name, failure):
        self.ask("profiles.save", {"profile": {
            "profileId": name, "displayName": name, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": failure, "preferredExitId": None,
            "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0,
            "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}}})

    def setup(self, what):
        return self.sh(self.package / "cavevpn-setup.exe", what, ok=False, timeout=120)

    def real(self, test, timeout=170, env=None):
        """One of the tests that use the code of the product on the real system, internal/platform/windows/real_windows_test.go."""
        return self.sh(self.tools / "real.exe", f"-test.run=^{test}$", "-test.v", "-test.timeout=150s", ok=False, timeout=timeout,
                       env={"CAVEVPN_REAL_SYSTEM": "1", "CAVEVPN_REAL_LOG": str(self.marks), **(env or {})})

    @property
    def marks(self):
        return self.work / "marks.jsonl"

    def marked(self):
        return [json.loads(x) for x in self.marks.read_text().splitlines()] if self.marks.exists() else []

    def diagnose(self, name):
        for title, cmd in (("service", ["sc", "queryex", SERVICE]), ("settings", ["sc", "qc", SERVICE]), ("doctor", [CAVEVPN, "doctor", "--lang", "en"]),
                           ("status", [CAVEVPN, "status", "--json"]), ("rights", ["icacls", PROGRAMS]), ("rights of the data", ["icacls", DATA]),
                           ("rights of the disk", ["icacls", "C:\\"]), ("routes", ["route", "print"]), ("names", ["ipconfig", "/all"]),
                           ("events", ["powershell", "-NoProfile", "-Command", "Get-WinEvent -FilterHashtable @{LogName='System','Application'; StartTime=(Get-Date).AddMinutes(-10)} "
                                       "-ErrorAction SilentlyContinue | Where-Object { $_.Message -match 'Cave' } | Format-List TimeCreated, ProviderName, Id, Message"])):
            with contextlib.suppress(Exception):
                r = subprocess.run([str(x) for x in cmd], stdin=subprocess.DEVNULL, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=40)
                with open(self.report.folder / f"failed-{name}.txt", "a", encoding="utf-8") as f:
                    f.write(f"### {title} [{r.returncode}]\n{r.stdout}{r.stderr}\n")
        with contextlib.suppress(Exception):
            self.picture(keep=f"failed-{name}")

    def dropped(self, seconds):
        """What Windows threw away in that time. The names come from the lists that the test kept while its filters were there."""
        file, names = self.work / "events.xml", {}
        if (self.work / "wfp.xml").exists():
            state = read_text((self.work / "wfp.xml").read_bytes())
            names = filter_names(state)
            at = max(state.find("<name>cavevpn"), 0)
            self.report.keep("state-sample.txt", f"{len(names)} names were found\n" + state[max(at - 500, 0):at + 3000])
        for f in sorted(self.work.glob("filters-*.json")):
            names |= json.loads(f.read_text(encoding="utf-8"))
        self.sh("netsh", "wfp", "show", "netevents", f"file={file}", f"timewindow={int(seconds)}", ok=False, timeout=90)
        raw = read_text(file.read_bytes()) if file.exists() else ""
        out = drops(raw, names)
        if not out:
            self.report.keep("events.txt", self.sh("netsh", "wfp", "show", "options", "optionsfor=netevents", ok=False).stdout + "\n" + raw[:100_000])
        return out

    def settled(self, seconds=15):
        """After a start the service looks for what was left. It has to come to OFF by itself, and to say nothing else on the way."""
        began, said = time.monotonic(), []
        while True:
            s = self.state()
            if said[-1:] != [s]:
                said.append(s)
            if s.startswith("OFF"):
                return f"{' then '.join(said)} in {time.monotonic() - began:.1f} s"
            check(s.startswith("RECOVERING"), f"after its start it says {' then '.join(said)}")
            check(time.monotonic() - began < seconds, f"it still says {s} after {seconds} s")
            time.sleep(0.1)

    def back_to_off(self):
        self.sh("pktmon", "stop", ok=False)
        with contextlib.suppress(Exception):
            self.ask("run", "connection.disconnect", {})
        if not self.open_now():
            self.report.note("the network was still closed: " + open_the_network())
        if CAVEVPN.exists() and not self.pid():
            self.sh("sc", "start", SERVICE, ok=False)


PHASES = []


def phase(what, limit, needs=(), driver=False):
    def add(f):
        PHASES.append((f.__name__, what, limit, needs, driver, f))
        return f
    return add


@phase("Does the setup install, and does the service run?", 200)
def install(m):
    check(not PROGRAMS.exists() and not DATA.exists() and not m.pid(), "Cave VPN is here already")
    m.usual = m.picture(keep="before")
    empty = [part for part in ("routes", "addresses", "cards", "name servers") if not m.usual.get(part)]
    check(not empty, f"the pictures of the system are empty, so comparing them proves nothing: {empty}")
    r = m.setup("install")
    m.report.keep("install.txt", r.stdout + r.stderr)
    check(r.returncode == 0 and "done" in r.stdout, f"the setup ends with {r.returncode}: {r.stdout}{r.stderr}")
    line = m.sh("sc", "qc", SERVICE).stdout
    check(str(PROGRAMS / "cavevpn-agent.exe").lower() in line.lower() and "LocalSystem" in line, f"the service is registered as {line}")
    who = "the person at the screen may use it"
    if not m.answers():
        check("allow ID" in r.stdout, f"the service does not answer: {m.sh('sc', 'queryex', SERVICE, ok=False).stdout}")
        who = "nobody was at the screen, so the setup named the command and it was used"
        me = m.shell("[Security.Principal.WindowsIdentity]::GetCurrent().User.Value")
        m.sh(PROGRAMS / "cavevpn-agent.exe", "allow", me)
        m.shell(f"Restart-Service {SERVICE}")
        until("the service for this person", m.answers, 30, 0.5)
    m.settled()
    can = {i["name"]: i for i in m.ask("capabilities.get")["items"]}
    m.report.keep("capabilities.json", can)
    check(can["firewall-guard"]["supported"] and can["strict-killswitch"]["supported"], f"no guard on this Windows: {can}")
    check(can["wireguard"]["supported"] == m.driver and (m.driver or can["wireguard"]["requirements"] == [DRIVER]), f"about the driver it says {can['wireguard']}")
    d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
    m.report.keep("doctor.txt", d.stdout)
    check(d.returncode == 0 and "does not stop any traffic" in d.stdout, f"doctor ends with {d.returncode}: {d.stdout}")
    return f"version {m.sh(CAVEVPN, 'version').stdout.strip()}, {who}, wireguard: {'ready' if m.driver else 'names the missing driver'}"


@phase("Without a VPN: does the counter see ordinary traffic?", 120)
def baseline(m):
    with m.counting() as packets:
        check(m.open_now(), "this machine has no ordinary network")
        t = m.traffic(2)
    s = m.tally(packets)
    check({"tcp4", "udp4", "dns", "icmp"} <= {*s["kinds"]}, f"the counter misses traffic: {s}")
    m.report.keep("baseline.json", {"programs": t, "sent": s})
    return f"counted on {m.card_name}: {s['kinds']}"


@phase("Does the service take the file of an exit?", 280, ("install",))
def import_exit(m):
    keys = m.work / "keys"
    if m.driver:
        build = int(m.shell("[Environment]::OSVersion.Version.Build"))
        image = f"mcr.microsoft.com/windows/nanoserver:ltsc{2025 if build >= 26100 else 2022}"
        m.sh("docker", "run", "-d", "--name", "cavevpn-exit", "--user", "ContainerAdministrator", "-e", "GITHUB_ACTIONS=true", "-e", "RUNNER_ENVIRONMENT=github-hosted", "-v", f"{m.tools}:C:\\tools:ro",
             "-v", f"{keys}:C:\\keys", image, "C:\\tools\\exit.exe", "-plain", "-dir", "C:\\keys", timeout=240)
        at = m.sh("docker", "inspect", "-f", "{{.NetworkSettings.Networks.nat.IPAddress}}", "cavevpn-exit").stdout.strip()
        m.exit_at, m.macs = (at, PORT), m.addresses_of_cards()
    else:
        p = subprocess.Popen([str(m.tools / "exit.exe"), "-plain", "-dir", str(keys)], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        until("the file", (keys / "client.conf").exists, 30)
        time.sleep(1)
        conf = (keys / "client.conf").read_text().replace(f"{common.EXIT}:{PORT}", f"{m.exit_at[0]}:{PORT}")
    finally:
        if not m.driver:
            p.kill()
    d = m.ask("exits.inspect", {"format": "wireguard", "content": conf})
    check(not d["problems"], f"the file has problems: {d['problems']}")
    m.ask("exits.save", {"handle": d["handle"], "label": "Exit", "locationId": None, "locationKind": "unknown", "costNote": None})
    m.add_profile("manual", "manual")
    m.add_profile("strict", "strict")
    return f"{len(m.ask('exits.list')['items'])} exit at {m.exit_at[0]}, and its key is in the store of the service"


@phase("Without the driver: does it refuse with the true reason, and change nothing?", 120, ("import_exit",), driver=False)
def refused(m):
    before = m.picture()
    for profile in ("manual", "strict"):
        try:
            o = m.ask("run", "connection.connect", {"profileId": profile})
            raise Failed(f"{profile} was not refused: {o}")
        except Refused as e:
            check(e.error.get("reasonCode") == "PROFILE_UNSUPPORTED" and DRIVER in json.dumps(e.error), f"{profile} is refused with {e}")
    check(m.state().startswith("OFF"), f"it says {m.state()}")
    n = m.same_as(before)
    check(m.open_now(), "the network is closed")
    return f"manual and strict: PROFILE_UNSUPPORTED, {DRIVER}; {n} lines of system state are the same"


@phase("The guard in the real filtering platform: does it hold, for whom, and does it go?", 240, ("baseline",))
def guard(m):
    m.marks.unlink(missing_ok=True)
    began = time.time()
    with m.counting() as packets:
        r = m.real("TestRealGuard")
    m.report.keep("guard.txt", r.stdout + r.stderr)
    said, sent = m.marked(), []
    dropped = m.dropped(time.time() - began + 5)
    m.report.keep("dropped.json", [d for d in dropped if re.match(r"(192\.0\.2|198\.51\.100|203\.0\.113)\.", d["to"])] or dropped[-200:])
    sent = datagrams(said, packets)
    m.report.keep("datagrams.txt", "".join(f"{'LEFT' if d['left'] else 'gone'} {d['left']}x, wanted {d['want']}, Windows said {d['said']}: {d['text']}\n" for d in sent))
    marks = [x for x in said if x["state"] in ("open", "closed")]
    open_, closed, short, beside = 0, [], [], []
    for a, b in zip(marks, marks[1:]):
        # The first moments belong to packets that were on their way.
        t = m.tally(packets, a["at"] + (0.3 if a["state"] == "closed" else 0), b["at"])
        if a["state"] == "open":
            open_ += t["leaks"]
        else:
            closed.append((a["text"], t))
            beside += [f"{a['text']}: {x}" for x in m.lines(packets, a["at"], b["at"], a["at"])]
            if b["at"] - a["at"] < 1.5:
                short.append(f"{a['text']}: {b['at'] - a['at']:.1f} s")
    m.report.keep("guard.json", {"marks": marks, "closed": closed, "beside": beside, "open": open_, "frames": len(packets)})
    wrong = [f"LEAK, packets left although the guard was closed: {t['samples']} ({w})" for w, t in closed if t["leaks"]]
    wrong += [f"LEAK, it left: {d['text']}" for d in sent if d["want"] == "blocked" and d["left"]]
    wrong += [f"it did not leave: {d['text']} (Windows said {d['said']})" for d in sent if d["want"] == "sent" and not d["left"]]
    if short or not closed or open_ == 0 or not sent:
        wrong.append(f"this proves too little: {len(closed)} times closed, too short: {short}, {open_} packets while it was open, {len(sent)} datagrams")
    stopped = [d for d in sent if d["want"] == "blocked"]
    named = sum(d["protocol"] == "17" and d["filter"].startswith("cavevpn: ") for d in dropped)
    if named < len(stopped):
        wrong.append(f"{len(stopped)} datagrams were stopped, and Windows names a filter of ours only {named} times")
    if r.returncode:
        wrong.append("the filters do not do what they should: " + " / ".join(x.strip() for x in re.findall(r"^\s+real_windows_test\.go:\d+: (.*)$", r.stdout, re.M)[-14:]))
    r2 = m.real("TestRealNoList")  # after the list was read, because it may empty it
    m.report.keep("no-list.txt", r2.stdout + r2.stderr)
    if r2.returncode:
        wrong.append("without a list of drops: " + " / ".join(x.strip() for x in re.findall(r"^\s+real_windows_test\.go:\d+: (.*)$", r2.stdout, re.M)[-6:]))
    check(not wrong, " // ".join(wrong))
    goodbye = sum(t["goodbye"] for _, t in closed)
    filters = re.search(r"\d+ filters now.*", r.stdout)
    return (f"{len(closed)} times closed with 0 packets beside, {open_} while it was open; {len(stopped)} datagrams were stopped and {len(sent) - len(stopped)} left as they should; "
            f"for datagrams Windows names a filter of ours {named} times; the check of the service found every hole, and does not believe another firewall; {filters[0] if filters else ''}; "
            f"{goodbye} packets without data for older connections" + (" (they show the provider an address, nothing else)" if goodbye else ""))


@phase("The rule for names: does Windows really follow it?", 120)
def names(m):
    before = m.picture()
    r = m.real("TestRealNames")
    m.report.keep("names.txt", r.stdout + r.stderr)
    check(r.returncode == 0, "it does not: " + " / ".join(re.findall(r"^\s+real_windows_test\.go:\d+: (.*)$", r.stdout, re.M)))
    n = m.same_as(before)
    if "--- SKIP" in r.stdout:
        return "NOT PROVEN, " + r.stdout.split("NOT PROVEN: ")[-1].splitlines()[0]
    return f"every name went to the chosen server and none afterwards; {n} lines are the same"


@phase("Somebody ends the service by force. Does it come back?", 90, ("install",))
def service_killed(m):
    old = m.pid()
    began = time.time()
    m.sh("taskkill", "/f", "/pid", old)
    until("the next service", lambda: m.pid() not in (0, old), 30, 0.2)
    until("its channel", m.answers, 30, 0.3)
    there = time.time() - began
    return f"there again after {there:.1f} s: {m.settled()}"


@phase("The network stays closed after a violent end. Does cavevpn open it again?", 200, ("install", "baseline"))
def recover(m):
    before = m.picture()
    m.shell(f"Stop-Service {SERVICE}")
    m.marks.unlink(missing_ok=True)
    p = subprocess.Popen([str(m.tools / "real.exe"), "-test.run=^TestRealLeave$", "-test.v"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                         env={**os.environ, "CAVEVPN_REAL_SYSTEM": "1", "CAVEVPN_REAL_LEAVE": "1", "CAVEVPN_REAL_LOG": str(m.marks)})
    try:
        until("the guard", lambda: m.marked() or p.poll() is not None, 30)
        check(p.poll() is None and m.marked(), "the guard was not set, see the phase guard")
    finally:
        p.kill()
        p.wait(10)
    # The same capture goes on until the network is open again. If it saw nothing then, it was blind before as well.
    with m.counting() as packets:
        began = time.time()
        programs = m.traffic(2)
        check(not m.open_now(), "the network is open after the process was ended by force")
        end = time.time()
        check(m.picture()["our filters"], "the picture of the system does not show the filters, so comparing it proves nothing")
        d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
        m.report.keep("doctor-after-crash.txt", d.stdout)
        check(d.returncode == 1 and "is not running" in d.stdout and "stops traffic" in d.stdout, f"doctor ends with {d.returncode}: {d.stdout}")
        r = m.sh(CAVEVPN, "recover", "--yes", "--lang", "en", ok=False, timeout=70)
        m.report.keep("recover.txt", r.stdout + r.stderr)
        check(r.returncode == 0, f"recover ends with {r.returncode}: {r.stdout}{r.stderr}")
        until("the network", m.open_now, 15, 1)
        again = time.time()
        m.traffic(1)
    s, after = m.tally(packets, began, end), m.tally(packets, again)
    beside = m.lines(packets, began, end, m.marked()[0]["at"])
    m.report.keep("closed.json", {"programs": programs, "closed": s, "beside, after the guard was there": beside, "open again": after, "dropped": m.dropped(time.time() - began + 5)[-200:]})
    check(s["leaks"] == 0, f"packets left: {beside} {s}")
    check({"tcp4", "udp4", "dns"} <= {*after["kinds"]}, f"the counter was blind, so its 0 proves nothing: {after}")
    n = m.same_as(before)
    m.shell(f"Start-Service {SERVICE}")
    until("the service", m.answers, 30, 0.5)
    return (f"closed without any process: 0 packets left, and the same counter saw {after['leaks']} after it was open again; doctor names it, recover opened it; "
            f"{n} lines are the same as before; the next start: {m.settled()}")


@phase("Connected through the real driver.", 200, ("import_exit", "baseline"), driver=True)
def connected(m):
    before = m.picture()
    with m.counting() as packets:
        o = m.ask("run", "connection.connect", {"profileId": "manual"})
        check(o["result"] == "ok", f"connecting ended with {o['result']} {o.get('reasonCode')}: {m.ask('core.snapshot')['evidence']}")
        s = m.ask("until", "EXIT_ACTIVE")
        began = time.time()
        got = {"IPv4": m.web(f"http://{WEB4}/"), "IPv6": m.web(f"http://[{WEB6}]/")}
        check(got == {"IPv4": f"inside {INSIDE4}", "IPv6": f"inside {INSIDE6}"}, f"the web servers saw {got}")
        name = m.shell("(Resolve-DnsName -Type A -Name n1.where.test -DnsOnly).IPAddress", ok=False)
        check(WEB4 in name, f"names do not go through the tunnel: {name}")
        m.traffic(3)
        end = time.time()
    t = m.tally(packets, began, end)
    check(t["leaks"] == 0 and t["kinds"].get("transport"), f"beside the tunnel: {t}")
    check({*s["checks"].values()} == {"pass"}, f"connected, and the checks say {s['evidence']}")
    m.ask("run", "connection.disconnect", {})
    m.ask("until", "OFF")
    n = m.same_as(before)
    return f"both families and names through the tunnel, {t['kinds']['transport']} encrypted packets, 0 beside them; {n} lines are the same afterwards"


@phase("Strict mode: the exit dies.", 240, ("connected",), driver=True)
def strict_holds(m):
    before = m.picture()
    check(m.ask("run", "connection.connect", {"profileId": "strict"})["result"] == "ok", "it does not connect")
    m.ask("until", "EXIT_ACTIVE")
    with m.counting() as packets:
        began = time.time()
        m.sh("docker", "stop", "-t", "1", "cavevpn-exit")
        m.traffic(3)
        check(not m.open_now(), "something still gets out")
        end = time.time()
    t = m.tally(packets, began, end)
    check(t["leaks"] == 0, f"beside the tunnel: {t}")
    said = m.state()
    m.ask("run", "connection.disconnect", {})
    m.ask("until", "OFF")
    n = m.same_as(before)
    return f"0 packets left after the exit was gone, it said {said}; {n} lines are the same after disconnecting"


@phase("The setup runs again over the installed version, as for an update.", 120, ("install",))
def install_again(m):
    old = m.pid()
    r = m.setup("install")
    check(r.returncode == 0, f"it ends with {r.returncode}: {r.stdout}{r.stderr}")
    until("the new service", lambda: m.pid() not in (0, old) and m.answers(), 40, 0.5)
    rest = [x.name for x in PROGRAMS.iterdir() if x.suffix in (".old", ".new")]
    check(not rest, f"left from the update: {rest}")
    m.settled()
    return f"a new service with the same people and {len(m.ask('exits.list')['items'])} exit"


@phase("After removal: is anything left besides the profiles?", 150, ("install",))
def uninstall(m):
    r = m.setup("uninstall")
    m.report.keep("uninstall.txt", r.stdout + r.stderr)
    check(r.returncode == 0, f"it ends with {r.returncode}: {r.stdout}{r.stderr}")
    check(not PROGRAMS.exists(), f"the programs are still there: {[x.name for x in PROGRAMS.iterdir()] if PROGRAMS.exists() else ''}")
    check(m.sh("sc", "query", SERVICE, ok=False).returncode == 1060, "the service is still registered")
    n = m.same_as(m.usual)
    check(m.open_now(), "the network is closed")
    return f"no program, service, filter or rule is left, and {n} lines of system state are the same as before the installation; the profiles stay in {DATA}, as the setup says"


def run(args):
    m = Computer(args)
    m.report.note(f"{m.shell('(Get-CimInstance Win32_OperatingSystem).Caption + [char]32 + [Environment]::OSVersion.Version')}, card {m.card_name}, "
                  f"driver {'there' if m.driver else 'not there'}, commit {os.environ.get('GITHUB_SHA', '?')}")
    done, started = set(), time.monotonic()
    try:
        for name, what, limit, needs, driver, f in PHASES:
            began = time.monotonic()
            if driver and not m.driver or name == "refused" and m.driver:
                m.report.add(name, what, "SKIP", "for machines with the driver, which is not in the package" if driver else "the driver is there", 0)
                continue
            if began - started > args.minutes * 60 and name != "uninstall":
                m.report.add(name, what, "SKIP", f"no time left after {args.minutes} minutes", 0)
                continue
            missing = [n for n in needs if n not in done]
            if missing:
                m.report.add(name, what, "SKIP", f"needs {', '.join(missing)}", 0)
                continue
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
                with contextlib.suppress(Exception), m.dog.within(200):
                    m.diagnose(name)
                    m.back_to_off()
                m.dog.fired.unlink(missing_ok=True)
    finally:
        with contextlib.suppress(Exception):
            m.sh("pktmon", "stop", ok=False)
            if m.picture()["our filters"]:
                m.report.note("at the end: " + open_the_network())
        m.dog.stop()
    return 1 if m.report.failed() or not m.report.phases else 0


def main():
    common.only_on_a_hosted_machine()
    if sys.argv[1:2] == ["watchdog"]:
        common.watch(*sys.argv[2:5], open_the_network, alive)
        return 0
    ap = argparse.ArgumentParser()
    ap.add_argument("what", choices=["run"])
    ap.add_argument("--package", required=True, help="the unpacked package")
    ap.add_argument("--tools", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--work", required=True)
    ap.add_argument("--minutes", type=float, default=13, help="after this no new phase begins, besides the removal")
    return run(ap.parse_args())


if __name__ == "__main__":
    sys.exit(main())
