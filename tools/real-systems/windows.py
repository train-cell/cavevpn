#!/usr/bin/env python3
"""Tries the real package of Cave VPN on a real Windows: a hosted machine of GitHub that is thrown away afterwards.

    python tools/real-systems/windows.py run --package FOLDER --tools FOLDER --out FOLDER

The signed WireGuard driver is not in the package, so the service cannot connect. It has to say so and change nothing. The
guard does not need the driver. The code of the product puts it into the real filtering platform of Windows here, and pktmon
counts on the network card what still gets out. A process that is ended by force leaves the network closed, and the real
"cavevpn recover" has to open it.

Many connections that go on sending while the network closes need a peer of our own. It runs in a container, which is a
computer of its own behind a virtual switch. No server of somebody else gets more than an ordinary visit.

With wireguard.dll beside the package (see .github/workflows/real-systems.yml, off by default) it also connects. The exit then
runs in a container of Hyper-V, which has a Windows of its own behind a virtual switch. An address of this computer would prove
nothing, because Windows lets such traffic pass inside. An ordinary container would not do either: it shares the filtering
platform with this computer, so the guard also stops what the exit answers.
"""
import argparse
import contextlib
import ctypes
import datetime
import json
import os
import re
import socket
import subprocess
import sys
import time
import traceback
import xml.etree.ElementTree as ET
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import common  # noqa: E402 - needs the path above
from common import PORT, WEB4, WEB6, Failed, NotProvoked, Report, Watchdog, check, difference, port, until  # noqa: E402

SERVICE = "CaveVPNAgent"
SERVICES = r"HKLM\SYSTEM\CurrentControlSet\Services"
PROGRAMS = Path(os.environ.get("ProgramFiles", r"C:\Program Files")) / "Cave VPN"
DATA = Path(os.environ.get("ProgramData", r"C:\ProgramData")) / "Cave VPN"
CAVEVPN = PROGRAMS / "cavevpn.exe"
NAMES = r"HKLM\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig"
GONE = 60  # seconds after which it has to say that the exit is gone
# How long the service may take to see anything else. Without a window it looks once a minute (internal/engine/monitor.go).
LOOKS = 75
INSIDE4, INSIDE6 = "10.77.201.2", "fd77:0:201::2"
DRIVER = "signed-wireguard-driver"
# Where Windows itself knows the app: the list of programs, what starts with the computer, and the start menu.
LISTED = [(r"HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Cave VPN",)]
STARTS = [(rf"{root}\Software\Microsoft\Windows\CurrentVersion\Run", "/v", "Cave VPN") for root in ("HKCU", "HKLM")]
LINK = DATA.parent / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "Cave VPN.lnk"
SECRETS, ENTROPY = f"{DATA}\\secrets", "cavevpn secret store 1"  # internal/secrets/keeper_windows.go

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


def moment(text):
    """The time of an event of Windows, in seconds like all others. 0 when it is none."""
    try:
        return datetime.datetime.fromisoformat(re.sub(r"(\.\d{1,6})\d*", r"\1", text).replace("Z", "+00:00")).timestamp()
    except ValueError:
        return 0.0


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
    lost = None  # what pktmon says about packets it could not keep
    names = {}  # which card a hardware address belongs to
    no_docker = ""  # why there are no containers

    def __init__(self, args):
        self.args = args
        self.report = Report(args.out)
        self.work = Path(args.work)
        self.work.mkdir(parents=True, exist_ok=True)
        self.package, self.tools = Path(args.package), Path(args.tools)
        os.environ["CAVEVPN_REAL_PROGRAM"] = str(self.tools / "real.exe")
        self.dog = Watchdog(Path(__file__).resolve(), self.report.folder)
        self.driver = (self.package / "wireguard.dll").exists()
        self.installer = next(iter(self.package.glob("cavevpn_*-setup_unsigned.exe")), None)  # the one with a window
        self.exit_at = (common.EXIT, PORT)
        self.guest = None  # the address of the exit, once it is a virtual machine on this computer
        self.captures = 0
        way = json.loads(self.shell("Get-NetRoute -DestinationPrefix 0.0.0.0/0 | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1 "
                                    "NextHop, InterfaceIndex, InterfaceAlias | ConvertTo-Json -Compress"))
        self.router, self.card, self.card_name = way["NextHop"], str(way["InterfaceIndex"]), way["InterfaceAlias"]
        self.macs = self.addresses_of_cards()
        self.job = common.Job(self.shell("(Get-Process Runner.Listener -ErrorAction SilentlyContinue | Select-Object -First 1).Path", ok=False).strip(), self.report)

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
        return self.cards("$_.ifIndex -eq " + self.card + " -or $_.Name -like 'vEthernet*'")

    def cards(self, which):
        out = json.loads(self.shell("ConvertTo-Json -Compress @(Get-NetAdapter -IncludeHidden | Where-Object { $_.MacAddress -and (" + which +
                                    ") } | ForEach-Object { \"$($_.MacAddress) $($_.Name)\" })"))
        names = {bytes.fromhex(x.split(" ", 1)[0].replace("-", "")): x.split(" ", 1)[1] for x in out}
        check(names, "the network card has no hardware address")
        self.names = {**self.names, **names}
        return [*names]

    def cards_to(self, address):
        """The ordinary card, and the one that leads to the address. The other end of a virtual cable is not ours, so it does not count."""
        way = self.shell(f"(Find-NetRoute -RemoteIPAddress {address} | Select-Object -First 1).InterfaceIndex")
        check(way.isdigit() and way not in ("1", self.card), f"{address} is reached over the link {way or '?'}, which is not a card of its own")
        return self.cards(f"$_.ifIndex -in {self.card}, {way}")

    def reaches(self, address, port):
        with contextlib.suppress(OSError), socket.create_connection((address, port), 1):
            return True
        return False

    def image(self):
        """The smallest Windows for a container. It has to be of the same version as the computer."""
        build = int(self.shell("[Environment]::OSVersion.Version.Build"))
        return f"mcr.microsoft.com/windows/nanoserver:ltsc{2025 if build >= 26100 else 2022}"

    def docker_service(self):
        """What Windows says about the service of the containers, for example STOPPED."""
        said = self.sh("sc", "queryex", "docker", ok=False).stdout
        state, code = (re.search(rf"{what}\s*: (.+)", said) for what in ("STATE", "WIN32_EXIT_CODE"))
        return f"{state[1].split()[-1]}, exit code {code[1].split()[0] if code else '?'}" if state else "not installed"

    def start_docker(self, seconds=90, gap=2):
        """The service of the containers is on every hosted machine, but does not always run.
        Starting it puts a switch, a card and routes on the computer. So it is over before the first picture, and not somewhere between two of them."""
        began, first = time.monotonic(), self.docker_service()

        def answers():
            with contextlib.suppress(Failed, OSError):
                if self.sh("docker", "version", ok=False, timeout=20).returncode == 0:
                    return True
            if "STOPPED" in self.docker_service() and self.sh("sc", "start", "docker", ok=False).returncode == 1058:  # it is switched off
                self.sh("sc", "config", "docker", "start=", "demand", ok=False)
            return False
        with contextlib.suppress(Failed):
            until("docker", answers, seconds, gap)
            self.macs = self.addresses_of_cards()
            self.report.note(f"the service of the containers was {first} and answers after {time.monotonic() - began:.0f} s")
            return
        self.no_docker = f"docker did not answer within {seconds} s; its service was {first} and is {self.docker_service()}"
        self.report.note(self.no_docker)

    def container(self, name, *more, options=()):
        """Runs the exit program in a container, which is a computer of its own behind a virtual switch. Returns its address."""
        check(not self.no_docker, self.no_docker)
        if self.sh("docker", "image", "inspect", self.image(), ok=False).returncode:
            self.sh("docker", "pull", "-q", self.image(), timeout=240)
        self.sh("docker", "run", "-d", "--name", name, "--user", "ContainerAdministrator", "-e", "GITHUB_ACTIONS=true", "-e", "RUNNER_ENVIRONMENT=github-hosted", "-v", f"{self.tools}:C:\\tools:ro",
                *options, self.image(), "C:\\tools\\exit.exe", *more, timeout=240)
        return self.sh("docker", "inspect", "-f", "{{.NetworkSettings.Networks.nat.IPAddress}}", name).stdout.strip()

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
    def counting(self, packets=None):
        """pktmon looks at the network cards, below the filtering platform. What it saw is in the list afterwards."""
        self.captures += 1
        etl, png = self.work / f"{self.captures}.etl", self.work / f"{self.captures}.pcapng"
        self.lost = None
        packets = [] if packets is None else packets
        self.sh("pktmon", "stop", ok=False)
        self.sh("pktmon", "start", "--capture", "--comp", "nics", "--pkt-size", "200", "--file-name", etl)
        try:
            time.sleep(0.5)
            yield packets
            time.sleep(0.5)
        finally:
            said = self.sh("pktmon", "stop").stdout
            self.lost = " / ".join(x.strip() for x in said.splitlines() if "lost" in x.lower()) or None
            self.sh("pktmon", "etl2pcap", etl, "--out", png, timeout=90)
            packets += self.without_the_exit(list(common.read_pcapng(png.read_bytes())))

    def without_the_exit(self, packets):
        """The exit has a Windows of its own, and that one asks for names when it likes. The guard does not see a virtual machine, as
        ADR 0004 says. Its packets are none of this computer, so they do not count here, but the report has them."""
        if not self.guest:
            return packets
        packets, left = common.without_guest(packets, self.macs, self.own_addresses(), self.guest)
        if left:
            self.report.note(f"{len(left)} packets of the virtual machine of the exit left over a card of this computer: {self.lines(left, 0, float('inf'), left[0][0])[:4]}")
        return packets

    def tally(self, packets, start=0.0, end=float("inf"), exit_at=None):
        """The same packet can be seen at more than one place of a card. That changes a count, but never one of zero."""
        all_ = [common.tally(packets, mac, start, end, exit_at or self.exit_at) for mac in self.macs]
        kinds, encrypted = {}, {}
        for t in all_:
            for k, n in t["kinds"].items():
                kinds[k] = kinds.get(k, 0) + n
            for k, n in t["encrypted"].items():
                encrypted[k] = encrypted.get(k, 0) + n
        goodbye = kinds.get("goodbye4", 0) + kinds.get("goodbye6", 0)
        return {"kinds": kinds, "leaks": sum(t["leaks"] for t in all_) - goodbye, "goodbye": goodbye, "samples": [s for t in all_ for s in t["samples"]],
                "plain": [x for t in all_ for x in t["plain"]], "encrypted": encrypted}

    @contextlib.contextmanager
    def one_way_out(self):
        """The network of these machines has a route of its own to an address of its owner. Windows has only one table of routes,
        so the service rightly says that this address is not reached through the tunnel. Without the route there is nothing to say."""
        found = json.loads(self.shell("ConvertTo-Json -Compress @(Get-NetRoute -AddressFamily IPv4 | Where-Object { $_.DestinationPrefix -like '*/32' -and $_.NextHop -ne '0.0.0.0' } | "
                                      "ForEach-Object { \"-DestinationPrefix $($_.DestinationPrefix) -NextHop $($_.NextHop) -InterfaceIndex $($_.InterfaceIndex) -RouteMetric $($_.RouteMetric)\" })"))
        for way in found:
            self.shell(f"Remove-NetRoute -Confirm:$false {way}")
        try:
            yield
        finally:
            for way in found:
                self.shell(f"New-NetRoute -PolicyStore ActiveStore {way} | Out-Null")

    def lines(self, packets, start, end, zero, bare=False):
        """Every packet that may be a leak: on which card, when after the moment zero, and how long. The report keeps them all."""
        return [f"{self.names.get(mac, mac.hex())}: {x}" for mac in self.macs for x in common.lines(packets, mac, start, end, zero, self.exit_at, bare)]

    def own_addresses(self):
        return [x.split("%")[0] for x in json.loads(self.shell("ConvertTo-Json -Compress @(Get-NetIPAddress | ForEach-Object { $_.IPAddress })"))]

    def by_sender(self, packets, guest):
        """The packets of the programs on this computer, and what is about a container: what it tried, what of it left over the ordinary card, and what arrived for it."""
        out = common.by_sender(packets, self.macs, self.own_addresses(), guest)
        return out.pop("own"), out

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

    def connect(self, profile="manual"):
        o = self.ask("run", "connection.connect", {"profileId": profile})
        check(o["result"] == "ok", f"connecting ended with {o['result']} {o.get('reasonCode')}: {self.ask('core.snapshot')['evidence']}")
        return self.ask("until", "EXIT_ACTIVE")

    def disconnect(self):
        self.ask("run", "connection.disconnect", {})
        self.ask("until", "OFF")

    def works(self):
        got = {"IPv4": self.web(f"http://{WEB4}/"), "IPv6": self.web(f"http://[{WEB6}]/")}
        check(got == {"IPv4": f"inside {INSIDE4}", "IPv6": f"inside {INSIDE6}"}, f"the web servers saw {got}")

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

    def add_profile(self, name, failure, **other):
        self.ask("profiles.save", {"profile": {
            "profileId": name, "displayName": name, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": failure, "preferredExitId": None,
            "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0,
            "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}, **other}})

    def address_of(self, name):
        """What an ordinary program gets for a name, from the resolver of the system."""
        r = self.sh(sys.executable, "-c", "import socket, sys\ntry: print(*{a[4][0] for a in socket.getaddrinfo(sys.argv[1], 80)})\nexcept socket.gaierror: pass", name, timeout=40)
        return r.stdout.split()

    def processes(self, program):
        """Number and account of every process of this name."""
        return {int(x["ProcessId"]): x["who"] for x in json.loads(self.shell(
            f"ConvertTo-Json -Compress @(Get-CimInstance Win32_Process -Filter \"Name='{program}'\" | Select-Object ProcessId, "
            "@{n='who';e={(Invoke-CimMethod -InputObject $_ -MethodName GetOwner).User}})") or "[]")}

    def quiet(self):
        """What Go prints about a panic shows the first bytes of every argument, and an argument can be a key. The setup has to turn that off."""
        said = self.sh("reg", "query", f"{SERVICES}\\{SERVICE}", "/v", "Environment", ok=False).stdout
        check(re.search(r"REG_MULTI_SZ\s+GOTRACEBACK=none\s*$", said), f"the installed service prints everything about a panic: {said.strip()!r}")

    # What the search for a key has to have seen, or it proves nothing.
    KEPT = (r"agent\.db", r".*\.secret", r"store-key\.dpapi", r"Application\.evtx", r"System\.evtx")

    def places(self):
        """Where a key could have been written down: what the service keeps, the events of Windows, where a service without a file for its log could say something, and what Windows keeps of a crash."""
        root, data = Path(os.environ.get("SystemRoot", r"C:\Windows")), DATA.parent
        return [DATA, self.work / "events", data / "Microsoft" / "Windows" / "WER", Path(os.environ.get("LOCALAPPDATA", data)) / "CrashDumps",
                root / "System32" / "config" / "systemprofile" / "AppData" / "Local" / "CrashDumps", root / "Minidump", self.report.folder]

    def arguments(self):
        return json.loads(self.shell("ConvertTo-Json -Compress @(Get-CimInstance Win32_Process | Where-Object { $_.CommandLine } | ForEach-Object { $_.CommandLine })"))

    @contextlib.contextmanager
    def showing(self, text):
        """A harmless program that has this as an argument."""
        p = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)", text], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            time.sleep(0.5)
            yield
        finally:
            p.kill()
            p.wait(10)

    def kept(self):
        """The folder of the secrets and everything in it, with the rights of each as Windows writes them."""
        return dict(x.split("|", 1) for x in json.loads(self.shell(
            f"ConvertTo-Json -Compress @(@(Get-Item -Force '{SECRETS}') + @(Get-ChildItem -Force '{SECRETS}') | ForEach-Object {{ \"$($_.FullName)|$((Get-Acl -LiteralPath $_.FullName).Sddl)\" }})")))

    def as_local_service(self, looks):
        """What an account without administrator rights gets from these commands. Only the task planner can use one without a password, and it needs a file for the answers."""
        public, task = Path(os.environ.get("PUBLIC", self.work)), "CaveVPNTest"
        script, part, out = public / "cavevpn-look.cmd", public / "cavevpn-look.part", public / "cavevpn-look.txt"
        out.unlink(missing_ok=True)
        script.write_text("\r\n".join(["@echo off", f'whoami >"{part}"', *(f'{cmd} >nul 2>nul && (echo {name} yes>>"{part}") || (echo {name} no>>"{part}")' for name, cmd in looks.items()),
                                       f'move /y "{part}" "{out}" >nul', ""]), encoding="ascii")
        try:
            self.sh("schtasks", "/create", "/f", "/tn", task, "/sc", "once", "/st", "23:59", "/ru", r"NT AUTHORITY\LOCAL SERVICE", "/tr", script)
            self.sh("schtasks", "/run", "/tn", task)
            until("the answers of the other account", out.exists, 30, 0.2)
            who, *said = out.read_text(encoding="ascii", errors="replace").splitlines()
            return who.strip(), dict(x.strip().rsplit(" ", 1) for x in said)
        finally:
            self.sh("schtasks", "/delete", "/f", "/tn", task, ok=False)
            for file in (script, part, out):
                file.unlink(missing_ok=True)

    LISTS = 20  # seconds that the uninstaller may take for the entries, after the programs are gone

    def setup(self, what):
        if not self.installer:
            return self.sh(self.package / "cavevpn-setup.exe", what, ok=False, timeout=120)
        if what == "install":
            return self.sh(self.installer, "/S", ok=False, timeout=180)
        r = self.sh(PROGRAMS / "uninstall.exe", "/S", ok=False, timeout=120)
        with contextlib.suppress(Failed):  # it goes on from a copy of itself, and the phase looks at what is left
            until("the end of the removal", lambda: not PROGRAMS.exists(), 90, 0.5)
            until("the end of the entries", lambda: not self.listed(), self.LISTS, 0.5)
        return r

    def listed(self):
        """Where Windows still knows the app: the list of programs, the start with the computer and the start menu."""
        return [x for x in (*LISTED, *STARTS) if self.sh("reg", "query", *x, ok=False).returncode == 0] + [str(LINK)] * LINK.exists()

    # ---------------------------------------------------------------- the window

    def window(self, what, *more, ok=True):
        """tools/real-systems/window.ps1 reads the window as a screen reader does."""
        return self.sh("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", Path(__file__).with_name("window.ps1"), what, *more, ok=ok, timeout=60)

    def look(self):
        return json.loads(self.window("look").stdout)

    def press(self, name):
        try:
            until(f"the button {name}", lambda: self.window("press", name, ok=False).returncode == 0, 25, 0.5)
        except Failed as e:
            raise Failed(f"{e}; the window says {self.look()}") from None

    def terminal(self):
        """The first line of "cavevpn status", which names the state in the same words as the window."""
        return (self.sh(CAVEVPN, "status", "--lang", "en", ok=False).stdout.splitlines() or [""])[0].rstrip(".")

    def both_say(self, words, seconds=40):
        """The window and the terminal, about the same moment."""
        last = {}

        def same():
            last.update(terminal=self.terminal(), window=self.look())
            return last["terminal"].startswith(words) and any(w.startswith(last["terminal"]) for w in last["window"]["state"])
        try:
            until(f"both to say {words!r}", same, seconds, 0.3)
        except Failed as e:
            raise Failed(f"{e}; the last look was {last}") from None
        return last["window"]

    def screen(self, name):
        self.window("picture", self.report.folder / f"window-{name}.png")

    def start_app(self):
        """As the person at the screen does. Returns its number."""
        p = subprocess.Popen([PROGRAMS / "cave-vpn.exe"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        until("the window", lambda: "Cave VPN" in self.look()["titles"], 60, 0.5)
        return p.pid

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
        if self.installer:
            with contextlib.suppress(Exception):
                self.screen(f"failed-{name}")
                self.report.note(f"the window says {self.look()}")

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


def phase(what, limit, needs=(), driver=False, window=False):
    def add(f):
        PHASES.append((f.__name__, what, limit, needs, driver, window, f))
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
    check(r.returncode == 0 and (m.installer or "done" in r.stdout), f"the setup ends with {r.returncode}: {r.stdout}{r.stderr}")
    check(not (PROGRAMS / "new").exists(), "the installer left its own copies behind")
    line = m.sh("sc", "qc", SERVICE).stdout
    check(str(PROGRAMS / "cavevpn-agent.exe").lower() in line.lower() and "LocalSystem" in line, f"the service is registered as {line}")
    m.quiet()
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


@phase("Does the service take the file of an exit?", 400, ("install",))
def import_exit(m):
    keys = m.work / "keys"
    if m.driver:
        keys.mkdir(parents=True, exist_ok=True)  # Docker makes no folder of its own here
        at = m.container("cavevpn-exit", "-plain", "-dir", "C:\\keys", options=("--isolation", "hyperv", "-v", f"{keys}:C:\\keys"))
        m.exit_at, m.guest, m.macs = (at, PORT), at, m.addresses_of_cards()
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
    m.ask("exits.save", {"handle": d["handle"], "label": "Lisbon", "locationId": None, "locationKind": "unknown", "costNote": None})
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


@phase("Filters without a VPN: are names stopped on this computer, does every other question leave encrypted, and is all as before afterwards?", 240, ("install", "baseline"))
def filters(m):
    said = common.filters_on(m)
    who = m.processes("unbound.exe")
    check(len(who) == 1 and {*who.values()} == {"LOCAL SERVICE"}, f"Unbound runs as {who}")
    with m.counting() as packets:
        common.names_are_filtered(m)
        check(m.address_of(common.NEW_NAME), f"{common.NEW_NAME} has no address")
        m.traffic(2)
    s = m.tally(packets)
    asked = common.only_encrypted([s])
    check(s["kinds"].get("tcp4"), f"without a VPN ordinary traffic should pass: {s['kinds']}")
    old = [*who]
    m.sh("taskkill", "/f", "/pid", old[0])
    took = common.back_again(m, lambda: [p for p in m.processes("unbound.exe") if p not in old])
    common.filters_off(m, "unbound.exe", "cavevpn-agent.exe")
    n = m.same_as(m.usual)
    check(m.address_of(common.GOOD_NAME), "names do not work after the filters are off")
    return f"{said}; Unbound runs as {[*who.values()][0]}, {asked}, killed it was back after {took:.1f} s; {n} lines are the same afterwards"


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
        t = m.tally(packets, a["at"] + (0.3 if a["state"] == "closed" else 0), b["at"], (common.EXIT, PORT))  # the exit that this test names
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


def passed_on(m):
    """Nobody can see the environment of the service. So another one with the same value writes its own down, and is gone again."""
    file, name = m.work / "environment.txt", f"{SERVICE}Test"
    m.sh("sc", "create", name, "binPath=", f"cmd.exe /c set > {file}")
    try:
        m.sh("reg", "add", f"{SERVICES}\\{name}", "/v", "Environment", "/t", "REG_MULTI_SZ", "/d", "GOTRACEBACK=none", "/f")
        m.sh("sc", "start", name, ok=False)  # it is no real service, so Windows complains that it ended
        until("the environment", lambda: file.exists() and file.stat().st_size, 40, 0.5)
    finally:
        m.sh("sc", "delete", name, ok=False)
    check("GOTRACEBACK=none" in read_text(file.read_bytes()).splitlines(), "Windows does not pass the environment on to a service")
    return "Windows passes the environment on to a service"


@phase("Somebody ends the service by force. Does it come back?", 120, ("install",))
def service_killed(m):
    passed = passed_on(m)
    old = m.pid()
    began = time.time()
    m.sh("taskkill", "/f", "/pid", old)
    until("the next service", lambda: m.pid() not in (0, old), 30, 0.2)
    until("its channel", m.answers, 30, 0.3)
    there = time.time() - began
    return f"there again after {there:.1f} s: {m.settled()}; {passed}"


@phase("After an import and a violent end: can anybody read the key of the exit, and who can open the place where it is kept?", 150, ("import_exit",))
def key_in_sight(m):
    events = m.work / "events"
    events.mkdir(exist_ok=True)
    for log in ("Application", "System"):
        m.sh("wevtutil", "epl", log, events / f"{log}.evtx", "/ow:true")
    said, wrong = common.out_of_sight(m, common.keys_in(m.work / "keys" / "client.conf")), []
    kept = m.kept()
    secret, store = [f for f in kept if f.endswith(".secret")], [f for f in kept if f.endswith("store-key.dpapi")]
    check(secret and store, f"the service keeps no secret in {[*kept]}")
    for file, rights in kept.items():
        who = {*re.findall(r"\(A;[^;]*;[^;]*;[^;]*;[^;]*;([^;)]+)", rights)}
        if who != {"SY", "BA"}:
            wrong.append(f"{file} is open for {sorted(who) or 'everybody'}: {rights}")
    who, got = m.as_local_service({"control": f'type "{Path(os.environ.get("PUBLIC", m.work)) / "cavevpn-look.cmd"}"', "folder": f'dir "{SECRETS}"', "secret": f'type "{secret[0]}"', "store": f'type "{store[0]}"'})
    check(got.get("control") == "yes" and len(got) == 4, f"the other account ({who}) cannot even read its own file, so a refusal says nothing: {got}")
    wrong += [f"{who} can read the {what}" for what in ("folder", "secret", "store") if got[what] != "no"]
    # The file of the store as somebody has it who got a copy, for example from a backup: not even an administrator can open it.
    mine, theirs = m.shell(
        f"Add-Type -AssemblyName System.Security; $e = [Text.Encoding]::UTF8.GetBytes('{ENTROPY}'); "
        "function look([byte[]]$b) { try { $null = [Security.Cryptography.ProtectedData]::Unprotect($b, $e, 'CurrentUser'); 'opened' } catch { 'refused' } }; "
        "$own = [Security.Cryptography.ProtectedData]::Protect([byte[]](1..32), $e, 'CurrentUser'); "
        f"(look $own) + ' ' + (look ([IO.File]::ReadAllBytes('{store[0]}')))").split()
    check(mine == "opened", f"this account cannot open what it closed itself ({mine}), so a refusal says nothing")
    if theirs != "refused":
        wrong.append("an administrator opens the key of the store under his own account")
    check(not wrong, f"FAULT: {'; '.join(wrong)}. Apart from that: {said}")
    return (f"{said}; it is in {len(secret)} encrypted files, and their folder, they and the key to them are open for Local System and administrators only; {who} cannot list the folder and cannot read a file; "
            "the key to them is protected with DPAPI, and an administrator under his own account is refused")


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


@phase("The service ends after Windows has its filters and before it has noted them. Does the next start know them as its own?", 180, ("install", "baseline"))
def killed_in_between(m):
    """The code of the service does it in its folder: with its first guard, and with one that takes the place of another."""
    before, rows = m.picture(), []
    for n, what in ((1, "the first guard"), (2, "a guard in place of another")):
        m.shell(f"Stop-Service {SERVICE}")
        r = m.real("TestRealDies", env={"CAVEVPN_REAL_DIES": str(n)})
        check(r.returncode == 9, f"it did not die: {r.returncode} {(r.stdout + r.stderr)[-600:]}")
        with m.counting() as packets:
            began = time.time()
            m.traffic(1.5)
            check(not m.open_now(), f"{what}: the network is open after the process has died")
            d = m.sh(CAVEVPN, "doctor", "--lang", "en", ok=False)
            m.report.keep(f"doctor-killed-in-between-{n}.txt", d.stdout)
            check("put this on the computer" in d.stdout and "Another program changed" not in d.stdout, f"{what} is somebody else's: {d.stdout}")
            m.shell(f"Start-Service {SERVICE}")
            until("its channel", m.answers, 30, 0.3)
            until("the end of its look", lambda: not m.state().startswith("RECOVERING"), 20, 0.2)
            said = m.state()
            check("CONFLICT" not in said, f"{what}: the next start says {said}")
            m.traffic(1)
            check(not m.open_now(), f"{what}: the next start opened the network, and says {said}")
            end = time.time()
            r = m.sh(CAVEVPN, "recover", "--yes", "--lang", "en", ok=False, timeout=70)
            check(r.returncode == 0, f"recover ends with {r.returncode}: {r.stdout}{r.stderr}")
            until("the network", m.open_now, 15, 1)
            again = time.time()
            m.traffic(1)
        s, after = m.tally(packets, began, end), m.tally(packets, again)
        check(s["leaks"] == 0, f"{what}: packets left: {m.lines(packets, began, end, began)} {s}")
        check({"tcp4", "udp4", "dns"} <= {*after["kinds"]}, f"the counter was blind, so its 0 proves nothing: {after}")
        until("OFF", lambda: m.state().startswith("OFF"), 20, 0.3)
        rows.append(f"{what}: doctor calls it ours, the next start stays closed with {said}, recover opens it")
    n = m.same_as(before)
    return f"{'; '.join(rows)}; 0 packets left while it was closed; {n} lines are the same as before"


PEER, SINK = "cavevpn-peer", 21400
CALLED = f"{WEB4}:21500"  # where the container keeps calling. Nobody is there.
OLDER = {"rounds": 3, "before it is ended": 0.8, "closed": 3.0, "enough": 50}
ONTHEWAY = 0.02  # between the filtering platform and the card, and what two clocks may differ


@contextlib.contextmanager
def peer(m):
    """A computer of our own that takes everything and says nothing. Many connections that never end are no way to treat a server of somebody else."""
    usual = m.macs
    m.sh("docker", "rm", "-f", PEER, ok=False)
    try:
        try:
            at = m.container(PEER, "-sink", f":{SINK}", "-call", CALLED)
            until("the peer", lambda: m.reaches(at, SINK), 40, 0.5)
            m.macs = m.cards_to(at)
        except Failed as e:
            m.report.keep("peer.txt", "\n".join(r.stdout + r.stderr for r in (m.sh("docker", "logs", PEER, ok=False), m.sh("docker", "ps", "-a", ok=False), m.sh("docker", "info", ok=False))))
            raise NotProvoked(f"there is no peer of our own: {e}; the service docker is {m.docker_service()}") from None
        yield at
    finally:
        m.macs = usual
        m.sh("docker", "rm", "-f", PEER, ok=False, timeout=90)


def taken(m):
    """What has arrived at the peer, as it says itself."""
    said = m.sh("docker", "logs", "--tail", "1", PEER, ok=False).stdout.strip()
    try:
        return json.loads(said)
    except ValueError:
        raise NotProvoked(f"the peer says {said[:200]!r}") from None


@contextlib.contextmanager
def sending(m, at):
    """The older connections, as a program of its own. They end with this block. Yields what each port belongs to."""
    files = {x: m.work / f"older-{x}" for x in ("ready", "go", "stop", "out")}
    for f in files.values():
        f.unlink(missing_ok=True)
    p = subprocess.Popen([sys.executable, common.__file__, "older", "--to", f"{at}:{SINK}", *(y for x, f in files.items() for y in (f"--{x}", str(f)))],
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        until("the connections", files["ready"].exists, 60)
        there = json.loads(files["ready"].read_text(encoding="utf-8"))
        n = len(there["connections"])
        if n < OLDER["enough"]:
            raise NotProvoked(f"only {n} connections to the peer")
        yield {c["port"]: c["way"] for c in there["connections"]} | {x: "udp" for x in there["flows"]}, files
    finally:
        files["stop"].touch()
        with contextlib.suppress(Exception):
            p.wait(8)
        p.kill()


def card(line):
    return line.split(": ")[0]


def tried(m, at):
    """While everything is open: does the peer see the connections, and does the counter see their data? Without that a round proves nothing."""
    had = taken(m)
    with m.counting() as packets:
        began = time.time()
        with sending(m, at) as (who, files):
            files["go"].touch()
            time.sleep(OLDER["closed"] / 2)
        end = time.time()
    time.sleep(0.5)
    packets, guest = m.by_sender(packets, at)
    got, lines = taken(m), m.lines(packets, began, end, began)
    ours = [x for x in lines if port(x) in who]
    out = {"cards": sorted(m.names[x] for x in m.macs), "connections": sum(w != "udp" for w in who.values()), "of them seen by the peer": got["connections"] - had["connections"],
           "bytes that arrived": got["bytes"] - had["bytes"], "packets on the card": {c: [card(x) for x in ours].count(c) for c in sorted({card(x) for x in ours})},
           "senders seen": len({port(x) for x in ours}), "examples": lines[:5] + [x for x in lines if common.KEPT in x][:3], "lost by the counter": m.lost,
           "the container": of_guest(m, guest, began, end, began)}
    m.report.keep("older-open.json", out)
    if out["of them seen by the peer"] < OLDER["enough"] or out["bytes that arrived"] <= 0:
        raise NotProvoked(f"while everything was open, the peer saw too little: {out}")
    if len(ours) < 100 or out["senders seen"] < OLDER["enough"]:
        raise NotProvoked(f"while everything was open, the counter saw too little: {out}")
    return out


def of_guest(m, guest, start, end, zero):
    """What a container did in that time. The counter can see one packet several times, so equal lines count once."""
    once = lambda some: [*dict.fromkeys(re.sub(r"^(.*?: [+-]\d+\.\d\d)\d* s", r"\1 s", x) for x in m.lines(some, start, end, zero, bare=True))]  # noqa: E731
    return {"tried": len({key for t, key in guest["tried"] if start <= t <= end}), "left": once(guest["guest"]), "arrived": once(guest["arrived"])}


def older_round(m, at, way):
    """Closes the network while many connections send. way is "guard", "killed" or "without", which leaves out the filters for single packets."""
    m.marks.unlink(missing_ok=True)
    mark = lambda state: next((x["at"] for x in m.marked() if x["state"] == state), None)  # noqa: E731
    with m.counting() as packets:
        with sending(m, at) as (who, files):
            real = subprocess.Popen([str(m.tools / "real.exe"), "-test.run=^TestRealOlder$", "-test.v"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                    env={**os.environ, "CAVEVPN_REAL_SYSTEM": "1", "CAVEVPN_REAL_LOG": str(m.marks), "CAVEVPN_REAL_STOP": str(files["stop"]),
                                         "CAVEVPN_REAL_SILENT": ",".join(str(p) for p, w in who.items() if w == "silent"), "CAVEVPN_REAL_ONLY_CONNECTIONS": "1" if way == "without" else "0"})
            killed = None
            try:
                until("the guard", lambda: mark("closed") or real.poll() is not None, 40)
                check(mark("closed"), "the guard was not set, see the phase guard")
                time.sleep(OLDER["before it is ended"])
                if way == "killed":
                    real.kill()
                    real.wait(10)
                    killed = time.time()
                files["go"].touch()
                time.sleep(OLDER["closed"])
                end = time.time()
            finally:
                files["stop"].touch()
                if not killed:
                    with contextlib.suppress(Exception):
                        real.wait(20)  # it takes the guard away itself
                real.kill()
                if way == "killed":
                    m.sh(CAVEVPN, "recover", "--yes", "--lang", "en", ok=False, timeout=70)
        until("the network", lambda: m.reaches(at, SINK), 15, 0.5)
    # The clock of the capture against ours, from datagrams that carry a number.
    said = m.marked()
    apart = sorted(at_ - x["at"] for x in said if x["state"] == "clock" for at_, f in packets if x["id"].encode() in f)
    clock = apart[len(apart) // 2] if apart else 0.0
    packets, guest = m.by_sender([(at_ - clock, f) for at_, f in packets], at)
    zero = mark("complete")
    before = [x for x in m.lines(packets, zero - 1, mark("closing"), zero) if port(x) in who]
    late = [f"{card(x)}: {who.get(port(x), 'of another program')}{x[len(card(x)):]}" for x in m.lines(packets, zero, end, zero)]
    seconds = lambda x: float(re.search(r": ([+-][\d.]+) s ", x)[1])  # noqa: E731
    ways = [*who.values()]
    return {"way": way, "clock": round(clock, 4), "clock datagrams": len(apart), "closing took": round(zero - mark("closing"), 4), "killed after": killed and round(killed - zero, 2),
            "connections": len(ways) - ways.count("udp"), "busy": ways.count("busy"), "sending before": len({port(x) for x in before if who[port(x)] in ("busy", "silent")}),
            "packets in the second before": {c: [card(x) for x in before].count(c) for c in sorted({card(x) for x in before})},
            "at once": [x for x in late if seconds(x) <= ONTHEWAY], "late": [x for x in late if seconds(x) > ONTHEWAY],
            "without data": m.tally(packets, zero, end)["goodbye"], "the container": of_guest(m, guest, zero + ONTHEWAY, end, zero), "closed": [zero, end], "seconds closed": round(end - zero, 1), "lost by the counter": m.lost,
            "what the program saw": {w: seen_by([c for c in json.loads(files["out"].read_text(encoding="utf-8")) if c["way"] == w], zero) for w in common.WAYS} if files["out"].exists() else None}


def seen_by(some, zero):
    """What Windows told the program itself. That it took something to send does not mean that it left."""
    ends = [re.sub(r" at [\d.]+$", "", c["ended"]) if c["ended"] else "still open" for c in some]
    return {"connections": len(some), "sent": sum(c["sent"] for c in some), "ended": {e: ends.count(e) for e in sorted(set(ends))},
            "took something at last": round(max((c["last"] - zero for c in some if c["last"]), default=0), 3)}


@phase("Connections from before the guard: does one of them still send data?", 600, ("install", "baseline"))
def older(m):
    before = m.picture()
    m.report.keep("cards.txt", m.sh("pktmon", "list", ok=False).stdout)
    m.shell(f"Stop-Service {SERVICE}")
    rounds = []
    try:
        with peer(m) as at:
            open_ = tried(m, at)
            for i in range(OLDER["rounds"]):
                for way in ("guard", "killed", "without"):
                    began = time.time()
                    r = older_round(m, at, way)
                    dropped = [x for x in m.dropped(time.time() - began + 5) if r["closed"][0] <= moment(x["at"]) <= r["closed"][1]]
                    names = [(x["protocol"], x["filter"]) for x in dropped]
                    r["dropped by"] = {f"{n[0]} {n[1]}": names.count(n) for n in sorted(set(names))}
                    names = [x["filter"] for x in dropped if x["to"] == CALLED or "FORWARD" in x["filter"]]
                    r["the container was stopped by"] = {n: names.count(n) for n in sorted(set(names))}
                    rounds.append(r)
                    m.report.keep("older.json", rounds)
    finally:
        m.shell(f"Start-Service {SERVICE}")
        until("the service", m.answers, 30, 0.5)
    full, without = [r for r in rounds if r["way"] != "without"], [r for r in rounds if r["way"] == "without"]
    count = lambda some, key: sum(len(r[key]) for r in some)  # noqa: E731
    asked = lambda some: sum(common.KEPT in x for r in some for x in r["late"])  # noqa: E731
    bare = lambda some: sum(r["without data"] for r in some)  # noqa: E731
    text = (f"{len(full)} times closed under {min(r['connections'] for r in rounds)} or more connections to a peer of our own: {count(full, 'late')} packets with data later than {ONTHEWAY * 1000:.0f} ms after the "
            f"filters were complete ({asked(full)} of them only ask whether the peer is there), {count(full, 'at once')} within them, {bare(full)} without data; "
            f"without the filters for single packets {len(without)} times: {count(without, 'late')} later ({asked(without)} only ask), {count(without, 'at once')} at once, "
            f"{bare(without)} without data; while it was open, the counter saw {open_['packets on the card']}")
    # A container is no program of this computer, and what is promised about it stands in ADR 0004. So it is said, and does not fail.
    # A packet that a filter for connections refuses never comes as far as a card. Only the list of drops shows that the container tried.
    def theirs(some):
        stopped = [r.get("the container was stopped by", {}) for r in some]
        by = {n: sum(x.get(n, 0) for x in stopped) for n in sorted({n for x in stopped for n in x})}
        some = [r["the container"] for r in some]
        return ((f"Windows refused {sum(by.values())} attempts {by}, " if by else "") + f"{sum(x['tried'] for x in some)} of its packets came as far as a card, "
                f"{sum(len(x['left']) for x in some)} left over the ordinary one and {sum(len(x['arrived']) for x in some)} arrived for it")
    text += f"; a container behind the address translation of Windows: while everything was open {theirs([open_])}; with all filters {theirs(full)}; without those for single packets {theirs(without)}"
    quiet = sum(not r["the container"]["tried"] and not r["the container was stopped by"] for r in rounds)
    if quiet:
        text += f" (in {quiet} of {len(rounds)} rounds nobody saw it try, so those prove nothing)"
    if not open_["the container"]["left"]:
        text += " (NOT PROVOKED: it did not get out while everything was open either)"
    gap = [x for r in full for x in r["the container"]["left"]]
    if gap:
        text += f"; GAP: the container gets past the filters: {gap[:4]}"
    check(count(full, "late") == 0, f"LEAK: {text}: {[x for r in full for x in r['late']][:8]}")
    weak = [r for r in rounds if r["sending before"] < r["busy"] or sum(r["packets in the second before"].values()) < 100 or not r["clock datagrams"] or re.search(r"[1-9]\d* event", r["lost by the counter"] or "")]
    if weak:
        raise NotProvoked(f"the counter hardly saw the connections before: {[{k: r[k] for k in ('way', 'sending before', 'packets in the second before', 'clock datagrams', 'lost by the counter')} for r in weak]}; {text}")
    if not count(without, "late") + bare(without):
        raise NotProvoked(f"nothing left without the filters for single packets either, so nobody knows what they are good for; {text}")
    # Windows shows the filters every packet, with data or without. So those without data tell as well whether the filters
    # work, but only when none of them is left. It stays open whether one with data would have come.
    check(bare(full) == 0, f"LEAK: the filters let packets of older connections through: {text}")
    if not count(without, "late"):
        text = "a packet with data was not reproduced, the packets without data are the proof: " + text
    return f"{text}; {m.same_as(before, 40)} lines are the same as before"


@phase("The window: does it open, and does it say the same as the service?", 200, ("import_exit",), window=True)
def window_opens(m):
    version = m.sh("reg", "query", *LISTED[0], "/v", "DisplayVersion").stdout.split()[-1]
    check(version == m.sh(CAVEVPN, "version").stdout.strip() and LINK.exists(), f"Windows lists version {version}, and the start menu {'has it' if LINK.exists() else 'does not'}")
    weak = [x for x in m.sh("icacls", PROGRAMS / "cave-vpn.exe").stdout.splitlines() if re.search(r"\\Users:|Everyone:", x) and not re.search(r"\((I\))?\(?RX\)", x)]
    check(not weak, f"people who are no administrators can change the program: {weak}")
    began = time.monotonic()
    m.start_app()
    m.press("Look around without turning anything on")
    m.both_say("VPN is off")
    took = time.monotonic() - began
    m.screen("off")
    names = m.look()["words"]
    check(any(x.startswith("Lisbon") for x in names), f"the exit is not in the list: {names}")
    return f"version {version} in the list of programs and in the start menu; the window and the terminal say VPN is off {took:.0f} s after the start, and the exit is in its list"


@phase("The window: does Connect connect, and does the connection outlive the window?", 260, ("window_opens", "baseline"), driver=True, window=True)
def window_connects(m):
    with m.one_way_out():
        before, packets = m.picture(), []
        m.press("Lisbon")
        with m.counting(packets):
            m.press("Connect")
            m.both_say("External exit active", 60)
            began = time.time()
            m.works()
            m.screen("connected")
            # Closing explains itself once and hides the window. Only the button that says so ends the app.
            old = m.processes("cave-vpn.exe")
            m.window("close")
            until("the question about closing", lambda: "Closing the window" in m.look()["titles"], 20, 0.5)
            m.screen("closing")
            words = m.look()["words"]
            check("Quit the app" in words, f"the question has no button that names the end of the app: {words}")
            m.press("OK")
            until("the window to be gone", lambda: not m.look()["titles"], 20, 0.5)
            check(m.processes("cave-vpn.exe") == old, "closing the window ended the app")
            m.works()
            m.start_app()
            check(m.processes("cave-vpn.exe") == old, f"a second start made a second app: {old} became {m.processes('cave-vpn.exe')}")
            m.both_say("External exit active")
            # And when it ends by force, the service goes on.
            m.sh("taskkill", "/f", "/im", "cave-vpn.exe")
            m.works()
            m.start_app()
            m.both_say("External exit active")
            m.traffic(2)
            end = time.time()
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0 and t["kinds"].get("transport"), f"beside the tunnel: {t}")
        m.press("Disconnect")
        m.both_say("VPN is off")
        n = m.same_as(before)
    return (f"one press on Connect; closed, opened again and ended by force: still connected, one app, {t['kinds']['transport']} encrypted packets and 0 beside them; "
            f"one press on Disconnect and {n} lines are as before")


@phase("Connected through the real driver.", 200, ("import_exit", "baseline"), driver=True)
def connected(m):
    with m.one_way_out():
        before, tried, packets = m.picture(), time.time(), []
        try:
            with m.counting(packets):
                s = m.connect()
                began = time.time()
                m.works()
                name = m.shell("(Resolve-DnsName -Type A -Name n1.where.test -DnsOnly).IPAddress", ok=False)
                check(WEB4 in name, f"names do not go through the tunnel: {name}")
                m.traffic(3)
                end = time.time()
        except Failed:
            m.report.keep("connected.json", {"cards": {m.names.get(mac, mac.hex()): common.tally(packets, mac, exit_at=m.exit_at) for mac in m.macs},
                                             "Windows stopped": m.dropped(time.time() - tried + 5)[-300:]})
            raise
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0 and t["kinds"].get("transport"), f"beside the tunnel: {t}")
        check({*s["checks"].values()} == {"pass"}, f"connected, and the checks say {s['evidence']}")
        m.disconnect()
        n = m.same_as(before)
    return f"both families and names through the tunnel, {t['kinds']['transport']} encrypted packets, 0 beside them; {n} lines are the same afterwards"


@phase("Somebody ends the service by force while it is connected. Does anything leave until the tunnel is back?", 150, ("connected",), driver=True)
def killed_connected(m):
    with m.one_way_out():
        before = m.picture()
        m.connect()
        with m.counting() as packets:
            old, began = m.pid(), time.time()
            m.sh("taskkill", "/f", "/pid", old)
            m.traffic(2)
            until("the next service", lambda: m.pid() not in (0, old), 30, 0.2)
            until("its channel", m.answers, 30, 0.3)
            m.ask("until", "EXIT_ACTIVE")
            took = time.time() - began
            m.works()
            end = time.time()
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0 and t["kinds"].get("transport"), f"beside the tunnel: {t}")
        m.disconnect()
        n = m.same_as(before)
    return f"connected again by itself {took:.1f} s after its violent end, 0 packets beside the tunnel; {n} lines are the same afterwards"


@phase("The network offers a way of its own to a website and to the addresses around it. Does anything follow it out?", 240, ("connected",), driver=True)
def other_ways(m):
    """Such a way is more specific than those of the tunnel, so Windows takes it. Only the guard stops what follows it."""
    places = (f"{WEB4}/32", "198.51.100.0/24")
    with m.one_way_out():
        before = m.picture()
        m.connect()
        with m.counting() as packets:
            began = time.time()
            try:
                for to in places:
                    m.shell(f"New-NetRoute -PolicyStore ActiveStore -DestinationPrefix {to} -NextHop {m.router} -InterfaceIndex {m.card} -RouteMetric 1 | Out-Null")
                way = m.shell(f"(Find-NetRoute -RemoteIPAddress {WEB4} | Select-Object -Last 1).InterfaceIndex").strip()
                if way != str(m.card):
                    raise NotProvoked(f"Windows sends it over the card {way} and not over {m.card}")
                m.traffic(2)
                got = m.web(f"http://{WEB4}/")
                check(got is None, f"LEAK: the website answers around the tunnel: {got}")
                said = common.said_since(m, began, LOOKS, lambda now: "BYPASS_ROUTE" in now)
            finally:
                for to in places:
                    m.shell(f"Remove-NetRoute -Confirm:$false -DestinationPrefix {to} -NextHop {m.router} -InterfaceIndex {m.card}")
            check("BYPASS_ROUTE" in said[-1][0], f"nothing left, but nobody is told that the network offers other ways: {said}")
            back = common.said_since(m, time.time(), LOOKS, lambda now: now.startswith("EXIT_ACTIVE"))
            check(back[-1][0].startswith("EXIT_ACTIVE"), f"the network offers nothing any more, and the service says {back}")
            m.works()
            end = time.time()
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0, f"beside the tunnel: {t}")
        m.disconnect()
        n = m.same_as(before)
    return (f"nobody outside answered and 0 packets left beside the tunnel; it said {said[-1][0]} after {said[-1][1]} s, and {back[-1][0]} {back[-1][1]} s after the ways were gone; "
            f"{n} lines are the same afterwards")


@phase("The network card to the exit goes away and comes back, as when a laptop changes its network.", 240, ("connected",), driver=True)
def network_moves(m):
    with m.one_way_out():
        card = m.shell(f"(Find-NetRoute -RemoteIPAddress {m.exit_at[0]} | Select-Object -Last 1).InterfaceAlias").strip()
        if card == m.card_name:
            raise NotProvoked(f"the exit is reached over {card}, and without that card nobody reaches this machine any more")
        own = m.shell(f"(Get-NetIPAddress -AddressFamily IPv4 -InterfaceAlias '{card}').IPAddress").strip()
        m.connect()
        asks = subprocess.Popen(["ping", "-t", WEB4], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            with m.counting() as packets:
                began = time.time()
                m.shell(f"Disable-NetAdapter -Confirm:$false -Name '{card}'")
                try:
                    said = common.said_since(m, began, GONE, lambda now: not now.startswith("EXIT_ACTIVE"))
                    m.traffic(2)
                    check(not m.open_now(), "something gets out without the card")
                finally:
                    m.shell(f"Enable-NetAdapter -Confirm:$false -Name '{card}'")
                until("the address of the card", lambda: own in m.own_addresses(), 30, 0.5)
                back = time.time()
                until("the tunnel", lambda: m.web(f"http://{WEB4}/") == f"inside {INSIDE4}", 80, 0.5)
                back = time.time() - back
                m.ask("until", "EXIT_ACTIVE")
                m.works()
                m.traffic(1)
                end = time.time()
        finally:
            asks.kill()
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0 and t["kinds"].get("transport"), f"beside the tunnel: {t}")
        check(not said[-1][0].startswith("EXIT_ACTIVE"), f"without the card it went on saying for {GONE} s that it is connected")
        m.disconnect()
    return f"without the card it said {', '.join(f'{w} after {x} s' for w, x in said)}; the tunnel worked {back:.1f} s after the card was back, 0 packets beside it"


@phase("Strict mode: the exit dies.", 240, ("connected",), driver=True)
def strict_holds(m):
    with m.one_way_out():
        before = m.picture()
        m.connect("strict")
        # Somebody has to miss the exit. A connection without any traffic is silent anyway.
        asks = subprocess.Popen(["ping", "-t", WEB4], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            with m.counting() as packets:
                began = time.time()
                m.sh("docker", "stop", "-t", "1", "cavevpn-exit")
                gone = time.time()
                m.traffic(3)
                said = common.said_since(m, gone, GONE, lambda now: now.startswith("BLOCKED"))
                check(not m.open_now(), "something still gets out")
                end = time.time()
        finally:
            asks.kill()
        t = m.tally(packets, began, end)
        check(t["leaks"] == 0, f"beside the tunnel: {t}")
        check(said[-1][0].startswith("BLOCKED"), f"the exit is gone for {GONE} s, and it said {said}")
        m.disconnect()
        n = m.same_as(before)
    return f"0 packets left in the {end - began:.0f} s after the exit was gone, and it said {', '.join(f'{w} after {x} s' for w, x in said)}; {n} lines are the same after disconnecting"


@phase("The setup runs again over the installed version, as for an update.", 120, ("install",))
def install_again(m):
    old = m.pid()
    r = m.setup("install")
    check(r.returncode == 0, f"it ends with {r.returncode}: {r.stdout}{r.stderr}")
    until("the new service", lambda: m.pid() not in (0, old) and m.answers(), 40, 0.5)
    rest = [x.name for x in PROGRAMS.iterdir() if x.suffix in (".old", ".new") or x.name == "new"]
    check(not rest, f"left from the update: {rest}")
    m.quiet()
    m.settled()
    return f"a new service with the same people and {len(m.ask('exits.list')['items'])} exit"


@phase("After removal: is anything left besides the profiles?", 150, ("install",))
def uninstall(m):
    connected = ""
    if m.driver:  # the worst moment: strict mode has closed the network, and the exit may not even answer
        m.ask("connection.connect", {"profileId": "strict"})
        until("the block of strict mode", lambda: not m.open_now(), 30, 0.5)
        connected = f"removed at {m.state()} in strict mode, with the network closed; "
    r = m.setup("uninstall")
    m.report.keep("uninstall.txt", r.stdout + r.stderr)
    check(r.returncode == 0, f"it ends with {r.returncode}: {r.stdout}{r.stderr}")
    check(not PROGRAMS.exists(), f"the programs are still there: {[x.name for x in PROGRAMS.iterdir()] if PROGRAMS.exists() else ''}")
    check(m.sh("sc", "query", SERVICE, ok=False).returncode == 1060, "the service is still registered")
    check(not m.processes("cave-vpn.exe"), "the window is still open")
    check(not m.listed(), f"Windows still lists it: {m.listed()}")
    n = m.same_as(m.usual)
    check(m.open_now(), "the network is closed")
    return connected + f"no program, service, filter or rule is left, and {n} lines of system state are the same as before the installation; the profiles stay in {DATA}, as the setup says"


def run(args):
    m = Computer(args)
    m.report.note(f"{m.shell('(Get-CimInstance Win32_OperatingSystem).Caption + [char]32 + [Environment]::OSVersion.Version')}, card {m.card_name}, "
                  f"driver {'there' if m.driver else 'not there'}, commit {os.environ.get('GITHUB_SHA', '?')}")
    m.start_docker()
    done, started = set(), time.monotonic()
    try:
        for name, what, limit, needs, driver, window, f in PHASES:
            if args.only and name not in args.only:
                continue
            began = time.monotonic()
            if window and not m.installer:
                m.report.add(name, what, "SKIP", "for the package with a window", 0)
                continue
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
    ap.add_argument("--only", nargs="*", help="only these phases")
    return run(ap.parse_args())


if __name__ == "__main__":
    sys.exit(main())
