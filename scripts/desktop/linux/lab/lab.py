#!/usr/bin/env python3
"""Installs the Linux packages on plain computers in a disposable lab.

    lab.py up PACKAGES           build and start, PACKAGES is what build.sh made
    lab.py test [-k TEXT] [ubuntu|fedora|computer]
    lab.py down                  remove everything

The provider that counts leaks and the exits come from tools/lab, and most
helpers from tools/lab-engine. Names and addresses differ, so all three labs can
run at the same time. Every network in it is internal.

The computers have systemd as their first process and nothing of Cave VPN. The
packages are installed with apt and dnf, which find what is missing in their
caches. A second package with a higher number serves the upgrade. It differs
from the first one in that number and in the DNS root it trusts, because the
real one cannot be reached from here.

"ubuntu" and "fedora" are containers and share the kernel of this computer.
"computer" is Ubuntu with its own kernel, emulated, for what a container cannot
show: AppArmor. SELinux is not covered.
"""
import argparse
import difflib
import io
import json
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import types
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
VERSION = json.loads((ROOT / "package.json").read_text())["version"]
NEXT = "{}.{}.{}".format(*VERSION.split(".")[:2], int(VERSION.split(".")[2]) + 1)
sys.path.insert(0, str(ROOT / "tools"))
import release_check  # noqa: E402 - needs the path above


def engines_lab():
    """The lab of the service under our names and addresses."""
    file = ROOT / "tools/lab-engine/agent_lab.py"
    text = file.read_text().replace("cveng", "cvshl").replace("10.81.", "10.84.").replace("fd81:", "fd84:")
    module = types.ModuleType("engines_lab")
    module.__file__ = str(file)
    exec(compile(text, str(file), "exec"), module.__dict__)
    return module


lab = engines_lab()
check, WORK = lab.check, lab.WORK
patience = 1  # more for the emulated computer


def sh(box, cmd, ok=True, user=None, timeout=90, run=lab.sh):
    return run(box, cmd, ok, user, timeout * patience)


def until(what, f, seconds=30.0, wait=lab.until):
    return wait(what, f, seconds * patience)


lab.sh, lab.until = sh, until
COMPOSE = ["docker", "compose", "-f", str(WORK / "docker-compose.yml"), "-f", str(WORK / "computers.yml")]


class Ubuntu:
    name, box, number = "ubuntu", "cvshl-pc-ubuntu", 1
    kind = "deb"
    # Everything it needs is in the cache. With --no-download apt loses the path of a local file.
    install = "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends {file}"
    remove = "DEBIAN_FRONTEND=noninteractive apt-get remove -y cave-vpn"
    present = "dpkg -s cave-vpn 2>/dev/null | grep -q '^Status: install ok installed'"
    only_files, finish = "dpkg --unpack {file}", "dpkg --configure -a"
    back = install.replace("install -y", "install -y --allow-downgrades")
    files = "dpkg -L cave-vpn"
    # Settings go with a purge, which a person asks for.
    forget = "DEBIAN_FRONTEND=noninteractive apt-get purge -y cave-vpn"


class Fedora:
    name, box, number = "fedora", "cvshl-pc-fedora", 4
    kind = "rpm"
    install = "dnf -C install -y --setopt=install_weak_deps=False {file}"
    remove = "dnf -C remove -y --no-autoremove cave-vpn"
    present = "rpm -q cave-vpn >/dev/null"
    only_files, finish = "rpm -U --noscripts {file}", "dnf -C reinstall -y {file}"
    back = "dnf -C downgrade -y {file}"
    files = "rpm -ql cave-vpn"
    forget = "dnf -C remove -y --no-autoremove cave-vpn; rm -r /var/lib/cavevpn"


class Computer(Ubuntu):
    """Ubuntu with its own kernel and AppArmor, emulated and therefore slow."""

    name, box, number = "computer", "cvshl-pc-computer", 5


SYSTEMS = (Ubuntu, Fedora, Computer)


def file_of(pc, version):
    return next(iter(sh(pc.box, f"ls /packages/*{version}*.{pc.kind}").stdout.split()))


# ------------------------------------------------------------------ the lab


def second_package(packages, arch):
    """The same programs with a higher number and the DNS root of the lab."""
    replace = json.loads((WORK / "overlay.json").read_text())["Replace"]
    inside = {k.replace(str(ROOT), "/src"): v.replace(str(WORK), "/lab") for k, v in replace.items()}
    (WORK / "overlay.inside.json").write_text(json.dumps({"Replace": inside}))
    deb = next(packages.glob(f"cave-vpn_*_{arch}.deb"))
    cache = os.environ.get("CAVEVPN_LINUX_CACHE", str(ROOT / f"target/linux-{arch}"))
    subprocess.run(["docker", "run", "--rm", "--name", "cvshl-package", "-v", f"{ROOT}:/src:ro", "-v", f"{WORK}:/lab", "-v", f"{deb}:/first.deb:ro",
                    "-v", f"{cache}:/cache", "-e", "GOPATH=/cache/go", "-e", "GOCACHE=/cache/go-build", "-w", "/src",
                    "-e", "GOFLAGS=-buildvcs=false -overlay=/lab/overlay.inside.json", "-e", "PYTHONDONTWRITEBYTECODE=1", f"cavevpn-linux-build:{arch}",
                    "bash", "-ec", "dpkg-deb -x /first.deb /first; python3 scripts/desktop/linux/package.py --out /lab/next "
                    f"--app /first/usr/bin/cave-vpn --unbound /first/usr/libexec/cavevpn/unbound --version {NEXT} --deb --rpm; "
                    f"chown -R {os.getuid()}:{os.getgid()} /lab/next"], check=True)


def up(packages):
    down()
    subprocess.run(["docker", "build", "-q", "-t", "cvshl-go:dev", str(ROOT / "tools/lab-engine")], check=True, stdout=subprocess.DEVNULL)
    lab.build()
    arch = subprocess.run(["docker", "version", "--format", "{{.Server.Arch}}"], capture_output=True, text=True, check=True).stdout.strip()
    second_package(packages, arch)
    pc = WORK / "pc"
    shutil.copytree(WORK / "images/client", pc / "client")
    shutil.copy(HERE / "Dockerfile", pc)
    for kind in ("deb", "rpm"):
        (pc / kind).mkdir()
        for folder in (packages, WORK / "next"):
            for file in folder.glob(f"*.{kind}"):
                if arch in file.name or {"arm64": "aarch64", "amd64": "x86_64"}[arch] in file.name:
                    shutil.copy(file, pc / kind)
    for file in ("desktop.sh", "window.py"):
        shutil.copy(HERE / file, WORK / "images")
    shutil.copy(ROOT / "apps/desktop/src-tauri/tests/desktop_services.py", WORK / "images")
    # Those for another kind of processor, if they were built as well.
    (WORK / "images/other").mkdir()
    for file in (f for kind in ("deb", "rpm") for f in packages.glob(f"cave-vpn*.{kind}") if not (pc / kind / f.name).exists()):
        shutil.copy(file, WORK / "images/other")
    for folder in ("bin", "images"):
        shutil.copytree(WORK / folder, pc / folder)
    for file in ("Dockerfile.vm", "vm.py"):
        shutil.copy(HERE / file, pc)
    services = {
        f"pc-{s.name}": {
            "image": s.box + ("" if s is Computer else "${CVSHL_PC--ready}"), "container_name": s.box,
            "privileged": True, "cgroup": "private", "tmpfs": ["/run", "/run/lock", "/tmp"], "stop_signal": "SIGRTMIN+3",
            "stop_grace_period": "5s", "volumes": [f"{WORK}/bin:/opt/cvlab:ro", f"{WORK}/images:/opt/images:ro"],
            "networks": {"lan": {"interface_name": "eth0", "mac_address": f"02:84:10:00:00:0{s.number}"},
                         "lan2": {"interface_name": "eth1", "mac_address": f"02:84:11:00:00:0{s.number}"}},
        }
        for s in SYSTEMS
    }
    services["pc-computer"].update(privileged=False, cap_add=["NET_ADMIN"], tmpfs=[], volumes=[], stop_signal="SIGTERM")
    (WORK / "computers.yml").write_text(json.dumps({"services": services}))
    for s in SYSTEMS:
        for target in ("",) if s is Computer else ("", "-ready"):
            how = ["-f", str(pc / "Dockerfile.vm")] if s is Computer else ["--target", s.name + target]
            subprocess.run(["docker", "build", "-q", "-t", s.box + target, "--build-arg", f"VERSION={VERSION}", *how, str(pc)], check=True, stdout=subprocess.DEVNULL)
    subprocess.run([*COMPOSE, "up", "-d", "--build", "inet", "isp", "exit1", "exit2", "pc-ubuntu"], check=True)
    online(Ubuntu)
    lab.PC = Ubuntu.box
    lab.start_provider()


def online(pc):
    if pc is Computer:
        until("the computer", lambda: sh(pc.box, "systemctl is-active -q multi-user.target && ip -4 route show default | grep -q .", ok=False).returncode == 0, 90)
        # The emulated board has no clock, and certificates are not valid in the past.
        sh(pc.box, f"date -s @{int(time.time())}")
        return
    until(f"the network of {pc.name}", lambda: sh(pc.box, "ip -4 route show default | grep -q . && ip -6 route show default | grep -q .", ok=False).returncode == 0, 90)


def down():
    if (WORK / "computers.yml").exists():
        subprocess.run([*COMPOSE, "down", "-v", "--remove-orphans", "-t", "2"], check=True)
    shutil.rmtree(WORK, ignore_errors=True)


def fresh(pc, bare=False):
    """The computer as it was before our package. A bare one lacks also the
    libraries that the package brings along."""
    global patience
    patience = 8 if pc is Computer else 1
    subprocess.run([*COMPOSE, "up", "-d", "--force-recreate", "--no-deps", f"pc-{pc.name}"], check=True, capture_output=True,
                   env={**os.environ, "CVSHL_PC": "" if bare else "-ready"})
    online(pc)
    lab.PC = pc.box
    if not bare or pc is Computer:
        trust(pc)
    line = lab.Line()
    line.reset()
    return line


def trust(pc):
    """Adds the lab's authority to the ones the computer trusts already."""
    if pc.kind == "deb":
        sh(pc.box, "cp /opt/images/dns/cert.pem /usr/local/share/ca-certificates/lab.crt && update-ca-certificates")
    else:
        sh(pc.box, "cp /opt/images/dns/cert.pem /etc/pki/ca-trust/source/anchors/lab.pem && update-ca-trust")


# --------------------------------------------------------------- the person


def install(pc, version=VERSION, person="1000", ok=True):
    env = f"SUDO_UID={person} " if person else ""
    # sudo sets this for whoever types it. A shell of the administrator has none.
    return sh(pc.box, "export " + env + "; " + pc.install.format(file=file_of(pc, version)) if env else pc.install.format(file=file_of(pc, version)), ok=ok, timeout=300)


def remove(pc, ok=True, how=None):
    # A unit of the lab names the guard, and systemd lists every name it reads.
    # That it reads the units again is up to the package.
    sh(pc.box, "sed -i 's/cavevpn-guard.service //' /etc/systemd/system/cvlab-reset.service", ok=pc is not Computer)
    return sh(pc.box, how or pc.remove, ok=ok, timeout=200)


def installed(pc):
    return sh(pc.box, pc.present, ok=False).returncode == 0


def refused(user):
    """What the service answers to this user, or None if it lets them in."""
    try:
        lab.ask("service.status", user=user)
    except lab.Refused as e:
        return e.error.get("reasonCode", str(e))
    return None


def dns_of_the_system(pc):
    """Everything a person would notice if the package touched their DNS."""
    return sh(pc.box, "readlink /etc/resolv.conf; cat /etc/resolv.conf; resolvectl dns; resolvectl domain; "
                      "ss -Hlntu 'sport = :53' | awk '{print $1, $5}' | sort").stdout


def units(pc):
    out = sh(pc.box, "for u in cavevpn-guard cavevpn-agent; do echo $u $(systemctl is-active $u) $(systemctl is-enabled $u); done", ok=False).stdout
    return out.strip().split("\n")


WORKING = ["cavevpn-guard active enabled", "cavevpn-agent active enabled"]


def anything_left(pc, but_settings=False):
    """Programs, services, settings of the network, folders and the account."""
    places = "/usr/bin/cave-vpn /usr/bin/cavevpn /usr/libexec/cavevpn /usr/lib/sysusers.d/cavevpn-desktop.conf /usr/share/applications/cave-vpn.desktop /run/cavevpn /run/cavevpn-guard"
    if not but_settings:
        places += " /var/lib/cavevpn"
    # Debian remembers until a purge which services were switched on. A link to
    # a service that is gone starts nothing, but systemd still lists its name.
    remembers = but_settings and pc.kind == "deb"
    return sh(pc.box, f"ls -d {places} 2>/dev/null; find /etc/systemd /usr/lib/systemd /usr/share/icons /usr/share/doc /usr/share/licenses /usr/share/metainfo "
                      f"\\( -name 'cavevpn-*' -o -name '*cave-vpn*' \\) {'! -path *.wants/*' if remembers else ''}; "
                      f"systemctl list-units --all --plain --no-legend 'cavevpn*'{' | grep -v not-found' if remembers else ''}; pgrep -ax 'unbound|cavevpn.*|cave-vpn'; "
                      "command -v nft >/dev/null && nft list tables | grep cavevpn; ip link show cavevpn0 2>/dev/null; ip rule | grep 17238; true", ok=False).stdout.strip()


def connected(pc, line, version=VERSION, profile="strict"):
    """Installed, two exits saved, and all traffic through the first one."""
    install(pc, version)
    lab.prepare()
    lab.connect(profile)
    check(lab.seen_as() == "203.0.113.1", f"seen as {lab.seen_as()}")
    line.reset(1)


def open_network(pc):
    """Ordinary programs reach the Internet without the VPN, by name and address."""
    until("the Internet without the VPN", lambda: lab.seen_as() not in (None, "203.0.113.1", "203.0.113.2"), 20)


class Desktop:
    """The installed app on the screen of one person."""

    def __init__(self, pc, user="1000", bare=False):
        self.box, self.user, self.folder = pc.box, user, f"/tmp/desktop-{user}"
        home = {"HOME": f"/home/{'ada' if user == '1000' else 'bob'}", "LANG": "C.UTF-8", "DISPLAY": f":{user}", "XDG_RUNTIME_DIR": self.folder,
                "DBUS_SESSION_BUS_ADDRESS": f"unix:path={self.folder}/bus"}
        self.person = ["-u", user, *(x for k, v in home.items() for x in ("-e", f"{k}={v}")), pc.box]
        subprocess.run(["docker", "exec", "-d", *self.person, "/opt/images/desktop.sh", *(["bare"] if bare else [])], check=True)
        until("the screen", lambda: sh(self.box, f"ls {self.folder}/ready", ok=False).returncode == 0, 30)
        self.open()

    def open(self):
        """Somebody chooses Cave VPN in the menu of programs."""
        subprocess.run(["docker", "exec", "-d", *self.person, "sh", "-c", f"exec cave-vpn >> {self.folder}/app.log 2>&1"], check=True)
        until("the window", lambda: self.x("search --onlyvisible --name '^Cave VPN$'", ok=False).stdout.strip(), 30)

    def runs(self):
        return sh(self.box, "pgrep -x cave-vpn", ok=False).stdout.split()

    def close(self):
        """The cross in the corner of the window."""
        at = dict(x.split("=") for x in self.x("search --onlyvisible --name '^Cave VPN$' windowactivate --sync getwindowgeometry --shell").stdout.split())
        # From the window upwards. The older xdotool of Ubuntu counts the frame twice.
        self.x(f"search --onlyvisible --name '^Cave VPN$' mousemove --window %1 {int(at['WIDTH']) - 11} 0 mousemove_relative -- 0 -11 click 1")

    def crash(self):
        """The app is gone from one moment to the next, with its window and its tray."""
        sh(self.box, f"kill -KILL {' '.join(self.runs())}")
        until("the app to be gone", lambda: not self.runs(), 5)

    def finds(self, words):
        """Something in the window says these words."""
        return subprocess.run(["docker", "exec", *self.person, "python3", "/opt/images/window.py", "find", words], capture_output=True).returncode == 0

    def press(self, name):
        """A button by the name that a screen reader says. Behind a dialog there is none."""
        def pressed():
            r = subprocess.run(["docker", "exec", *self.person, "python3", "/opt/images/window.py", "press", name], capture_output=True, text=True)
            trouble[:] = [r.stderr[-600:]]
            return r.returncode == 0

        trouble = []
        try:
            until("", pressed, 20)
        except lab.Failed:
            raise lab.Failed(f"no button {name!r}: {self.look()['window']} {trouble}") from None

    def look(self):
        """What the window, the tray and the terminal say now."""
        r = subprocess.run(["docker", "exec", *self.person, "python3", "/opt/images/window.py", "look"], capture_output=True, text=True, timeout=60)
        check(r.returncode == 0, f"looking failed: {r.stderr[-600:]}")
        return json.loads(r.stdout)

    def all_say(self, words=None, seconds=20.0):
        """Waits until every place there is says this, about the same moment.
        Without words they only have to say the same."""
        last = []

        def agreed():
            last[:] = [self.look()]
            now = last[0]
            places = [now["terminal"][0].rstrip("."), (now["window"] or {}).get("state") or "", *((now["tray"] or [""])[:1] if self.has_tray() else [])]
            return now if now["same"] and all(p.startswith(words or places[0]) for p in places) else None

        try:
            return until("", agreed, seconds)
        except lab.Failed as e:
            raise lab.Failed(f"not every place says {words or 'the same'!r}: {last or e}") from None

    def has_tray(self):
        return sh(self.box, f"ls {self.folder}/tray.log", ok=False).returncode == 0

    def watch(self):
        subprocess.run(["docker", "exec", "-d", *self.person, "sh", "-c", f"exec python3 /opt/images/window.py watch > {self.folder}/looks.log 2>&1"], check=True)

    def seen(self):
        """All looks since then. The last line can be half written."""
        lines = sh(self.box, f"cat {self.folder}/looks.log").stdout.splitlines()
        check(len(lines) > 5, f"nobody was watching: {lines}")
        return [json.loads(x) for x in lines[:-1]]

    def x(self, order, ok=True):
        return sh(self.box, f"DISPLAY=:{self.user} xdotool {order}", ok=ok, user=self.user)

    def tray(self):
        """Every look of the tray so far: its menu and its words."""
        lines = sh(self.box, f"cat {self.folder}/tray.log", user=self.user).stdout.splitlines()
        return [json.loads(x)["followed"] for x in lines if '"followed"' in x]

    def says(self, text, seconds=20.0):
        try:
            return until("", lambda: next((t for t in self.tray()[-1:] if text in str(t)), None), seconds)
        except lab.Failed:
            raise lab.Failed(f"the tray does not say {text!r}. It said {self.tray()[-4:]}") from None

    def choose(self, label):
        sh(self.box, f"echo 'click {label}' > {self.folder}/orders", user=self.user)

    def click(self, x, y):
        """A point in the window, counted from its corner."""
        self.x(f"search --onlyvisible --name '^Cave VPN$' windowactivate --sync mousemove --window %1 {x} {y} click 1")

    def picture(self, name):
        shot = subprocess.run(["docker", "exec", "-u", self.user, "-e", f"DISPLAY=:{self.user}", self.box, "import", "-window", "root", "png:-"],
                              capture_output=True, check=True).stdout
        folder = WORK / "pictures"
        folder.mkdir(exist_ok=True)
        (folder / f"{name}.png").write_bytes(shot)


# ---------------------------------------------------------------- scenarios


def honest_computer(pc, line):
    """Nothing in the lab hides what the package does by itself."""
    text = sh(pc.box, "ls /usr/sbin/policy-rc.d 2>/dev/null; systemctl list-unit-files --state=masked --no-legend | grep -E 'unbound|nftables|resolved|cavevpn'; "
                      "systemctl show -p SystemState --value; ps -o comm= -p 1", ok=False).stdout.split()
    check(text[-1:] == ["systemd"] and not any("policy" in t or "unbound" in t or "nft" in t for t in text), f"{text}")
    return "systemd is the first process, no policy-rc.d, nothing masked"


def first_installation(pc, line):
    before = dns_of_the_system(pc)
    r = install(pc)
    check(units(pc) == WORKING, f"{units(pc)}\n{r.stdout[-1500:]}")
    check(refused("1000") is None, "the person who installed it is not let in")
    check(refused("1001") == "PERMISSION_DENIED", "somebody else is let in")
    after = dns_of_the_system(pc)
    check(after == before, f"the DNS of the system changed:\n{before}\n---\n{after}")
    check(sh(pc.box, "command -v unbound", ok=False).stdout == "", "the Unbound of the system was installed")
    ours = sh(pc.box, "/usr/libexec/cavevpn/unbound -V | awk 'NR==1 {print $2}'").stdout.strip()
    program = lab.ask("service.status")["service"]["resolverProgram"]
    check(program["origin"] == "bundled" and program["version"] == ours, f"it says {program}, the program {ours}")
    check(f"Unbound {ours}" in sh(pc.box, "cavevpn doctor --lang en", ok=False).stdout, "doctor does not name the resolver")
    failed = sh(pc.box, "systemctl --failed --no-legend --plain | grep -i cave", ok=False).stdout
    check(failed == "", failed)
    return f"service and guard run, only the person who installed is let in, DNS untouched, Unbound {ours}"


def nobody_known(pc, line):
    """A graphical installer does not say who sits there. Then nobody is let in."""
    install(pc, person=None)
    check(units(pc) == WORKING, f"{units(pc)}")
    check((refused("1000"), refused("1001")) == ("PERMISSION_DENIED",) * 2, "somebody is let in")
    sh(pc.box, "/usr/libexec/cavevpn/cavevpn-agent allow 1000 && systemctl restart cavevpn-agent")
    check((refused("1000"), refused("1001")) == (None, "PERMISSION_DENIED"), "the line of the app does not work")
    return "nobody is let in, and the line that the app shows helps exactly one person"


def upgrade_while_connected(pc, line):
    """Nothing leaves beside the tunnel, and it works again by itself."""
    connected(pc, line)
    before, guard = lab.pid(), sh(pc.box, "systemctl show -p ActiveEnterTimestampMonotonic --value cavevpn-guard").stdout
    # Somebody downloads all the time and notes when nothing came.
    sh(pc.box, "rm -f /tmp/tries; (while [ ! -e /tmp/stop ]; do s=$(date +%s%N); curl -s -4 -m 1 -o /dev/null http://198.51.100.10/ && r=1 || r=0; "
               "echo $r $s >> /tmp/tries; sleep 0.05; done) >/dev/null 2>&1 &", user="1000")
    time.sleep(1)
    r = install(pc, NEXT)
    s = until("the connection after the upgrade", lambda: (lambda x: x if x["state"] == "EXIT_ACTIVE" else None)(lab.ask("core.snapshot", {})), 60)
    time.sleep(1)
    sh(pc.box, "touch /tmp/stop")
    tries = [line.split() for line in sh(pc.box, "cat /tmp/tries").stdout.splitlines()]
    good = [int(t) for ok, t in tries if ok == "1"]
    gap = max(b - a for a, b in zip(good, good[1:])) / 1e9
    leaks = line.no_leak()
    check(lab.pid() != before, "the old service is still running")
    check(sh(pc.box, "cavevpn version").stdout.strip() == NEXT, "cavevpn has the old version")
    check(lab.ask("service.status")["service"]["agentVersion"] == NEXT, "the service has the old version")
    check(sh(pc.box, "systemctl show -p ActiveEnterTimestampMonotonic --value cavevpn-guard").stdout == guard, "the guard was started again")
    check(units(pc) == WORKING, f"{units(pc)}\n{r.stdout[-1500:]}")
    check(lab.seen_as() == "203.0.113.1", f"seen as {lab.seen_as()}")
    return f"0 of {leaks['Frames']} frames leaked, longest pause {gap:.2f} s, connected again without anybody ({s['state']})"


def active_again(seconds=90):
    """The connection comes back without anybody."""
    until("the connection", lambda: try_snapshot()["state"] == "EXIT_ACTIVE", seconds)
    check(lab.seen_as() == "203.0.113.1", f"seen as {lab.seen_as()}")
    check(len(lab.ask("exits.list")["items"]) == 2, "the exits are gone")


def upgrade_that_was_cut_off(pc, line):
    """The power goes when the new files are there and nothing has run yet."""
    connected(pc, line)
    sh(pc.box, pc.only_files.format(file=file_of(pc, NEXT)), timeout=200)
    subprocess.run(["docker", "kill", "-s", "KILL", pc.box], check=True, capture_output=True)
    subprocess.run(["docker", "start", pc.box], check=True, capture_output=True)
    active_again()
    check(lab.ask("service.status")["service"]["agentVersion"] == NEXT, "the old version runs from the new files")
    sh(pc.box, pc.finish.format(file=file_of(pc, NEXT)), timeout=200)
    active_again()
    check(installed(pc) and units(pc) == WORKING, f"{units(pc)}")
    r = line.no_leak()
    return f"0 of {r['Frames']} frames leaked, connected again after the start, and the package manager could finish"


def the_version_before_again(pc, line):
    """Somebody goes back, with the settings that the newer one has written."""
    connected(pc, line)
    install(pc, NEXT)
    active_again()
    sh(pc.box, pc.back.format(file=file_of(pc, VERSION)), timeout=200)
    active_again()
    check(lab.ask("service.status")["service"]["agentVersion"] == VERSION, "the newer version is still running")
    check(units(pc) == WORKING, f"{units(pc)}")
    r = line.no_leak()
    return f"0 of {r['Frames']} frames leaked, both exits still there, connected again without anybody"


SETTINGS = "/var/lib/cavevpn/agent/agent.db"


def what_does_not_fit(pc, line):
    """A package for another processor, and settings that a later version wrote."""
    connected(pc, line)
    before = lab.ask("service.status")["service"]
    other = sh(pc.box, f"ls /opt/images/other/*.{pc.kind}", ok=False).stdout.split()
    for file in other:
        r = sh(pc.box, pc.install.format(file=file), ok=False, timeout=200)
        check(r.returncode != 0, f"{file} was installed")
    check(lab.ask("service.status")["service"] == before and units(pc) == WORKING, "the refused package changed something")
    check(lab.seen_as() == "203.0.113.1", "the refused package ended the connection")

    def format_of(version):
        sh(pc.box, "systemctl stop cavevpn-agent")
        old = sh(pc.box, f"""python3 -c "
import sqlite3
db = sqlite3.connect('file:{SETTINGS}?mode=rw', uri=True)
print(db.execute('PRAGMA user_version').fetchone()[0])
db.execute('PRAGMA user_version = {version}')
db.commit()
db.execute('PRAGMA wal_checkpoint(TRUNCATE)')" """).stdout.strip()
        return int(old), sh(pc.box, f"sha256sum {SETTINGS}").stdout

    known, written = format_of(999)
    sh(pc.box, "systemctl start cavevpn-agent")
    until("the service", lambda: refused("1000") is None)
    lab.traffic()
    now = lab.ask("core.snapshot")
    check(now["state"] == "BLOCKED" and now["reasonCode"] == "DATABASE_DAMAGED", f"{now}")
    try:
        lab.ask("preferences.patch", {"onboardingDone": True})
        check(False, "a change was accepted that cannot be saved")
    except lab.Refused as e:
        check("DATABASE_DAMAGED" in str(e), f"refused with {e}")
    check(sh(pc.box, f"sha256sum {SETTINGS}").stdout == written, "the settings of the later version were changed")
    # The version that knows them comes back, and with it everything in them.
    check(format_of(known)[0] == 999, "the format was written over")
    sh(pc.box, "systemctl start cavevpn-agent")
    active_again()
    r = line.no_leak()
    return (f"{'a package for another processor is refused' if other else 'no package for another processor was here to try'}, with settings of a later version "
            f"the network stays closed, nobody writes to them, and they work again afterwards. 0 of {r['Frames']} frames leaked")


def what_the_administrator_chose_stays(pc, line):
    """An upgrade does not switch on what somebody switched off."""
    install(pc)
    sh(pc.box, "systemctl disable --now cavevpn-agent")
    install(pc, NEXT, person="1001")
    check(units(pc) == ["cavevpn-guard active enabled", "cavevpn-agent inactive disabled"], f"{units(pc)}")
    sh(pc.box, "systemctl enable --now cavevpn-agent")
    check((refused("1000"), refused("1001")) == (None, "PERMISSION_DENIED"), "an upgrade put somebody on the list")
    return "a service that was switched off stays off, and nobody new is on the list"


def another_server(pc, line):
    """The website sees the computer, the first server, the second, the first again, and the computer. Each server knows it by another key."""
    install(pc)
    lab.prepare()
    alone, took = lab.seen_as(), []
    check(alone not in (None, "203.0.113.1", "203.0.113.2"), f"seen as {alone} without the VPN")
    ids = {x["label"]: x["exitId"] for x in lab.ask("exits.list")["items"]}
    seen = [alone]
    for n, (command, more) in zip((1, 2, 1), (("connect", {"profileId": "strict"}), ("switch", {}), ("switch", {}))):
        line.reset(1, 2)
        began = time.monotonic()
        o = lab.ask("run", f"connection.{command}", {**more, "exitId": ids[f"Exit {n}"]})
        took.append(time.monotonic() - began)
        check(o["result"] == "ok", f"{command} to Exit {n} ended with {o}")
        # Programs of the person send all the time. Until the first connection
        # they do that without the VPN, and from then on never again.
        if command == "switch":
            line.no_leak()
        line.reset(n)
        lab.traffic()
        seen.append(lab.seen_as())
        check(seen[-1] == f"203.0.113.{n}", f"asked for Exit {n}, seen as {seen[-1]}")
        line.no_leak()
    lab.disconnect()
    seen.append(until("the Internet without the VPN", lab.seen_as, 20))
    check(seen[-1] == alone, f"seen as {seen[-1]} afterwards")
    return f"a website sees {' > '.join(seen)}, a change takes {max(took[1:]):.1f} s, and no frame went anywhere else"


def restart_of_the_computer(pc, line):
    """With strict protection nothing leaves before the tunnel, also at the start."""
    connected(pc, line)
    subprocess.run(["docker", "restart", "-t", "10", pc.box], check=True, capture_output=True)
    until("the service after the restart", lambda: units(pc) == WORKING, 60)
    s = until("the connection after the restart", lambda: (lambda x: x if x["state"] == "EXIT_ACTIVE" else None)(try_snapshot()), 90)
    r = line.no_leak()
    check(lab.seen_as() == "203.0.113.1", f"seen as {lab.seen_as()}")
    return f"0 of {r['Frames']} frames leaked from switching off to {s['state']}"


def try_snapshot():
    try:
        return lab.ask("core.snapshot", {})
    except lab.Failed:
        return {"state": None}


def removed_while_connected(pc, line):
    """It says so, opens the network, and leaves only the settings."""
    connected(pc, line)
    r = remove(pc)
    said = r.stdout + r.stderr
    check("This will be undone" in said and "without the VPN" in said, f"it did not say that a connection was active:\n{said[-1500:]}")
    check(not installed(pc), "it is still installed")
    open_network(pc)
    left = anything_left(pc, but_settings=True)
    check(left == "", f"left behind: {left}")
    check(sh(pc.box, "ls /var/lib/cavevpn/agent").stdout != "", "the settings are gone")
    return "says that traffic goes out without the VPN now, network open, only /var/lib/cavevpn is left"


def removed_during_a_change(pc, line):
    """The exit does not answer, so the service is in the middle of connecting and the network is closed already."""
    install(pc)
    lab.prepare()
    exit_answers(1, False)
    try:
        operation = lab.ask("connection.connect", {"profileId": "strict", "exitId": lab.exit_id(1)})["operationId"]
        until("the middle of the change", lambda: lab.ask("core.snapshot")["state"] == "CONNECTING" and lab.seen_as() is None)
        now = lab.ask("operations.get", {"operationId": operation})
        check(now["result"] == "pending", f"the change was over before the removal: {now}")
        remove(pc)
    finally:
        exit_answers(1, True)
    check(not installed(pc), "it is still installed")
    open_network(pc)
    left = anything_left(pc, but_settings=True)
    check(left == "", f"left behind: {left}")
    return f"removed at the step {now['stage']}, network open, nothing left"


def back_after_a_removal(pc, line):
    """The exits are still there, and the services start again."""
    connected(pc, line)
    remove(pc)
    install(pc, person=None)
    check(units(pc) == WORKING, f"{units(pc)}")
    check(refused("1000") is None, "the person from before is not let in")
    check(lab.ask("core.snapshot", {})["state"] == "OFF", "it connected by itself after recover")
    check(len(lab.ask("exits.list")["items"]) == 2, "the exits are gone")
    lab.connect()
    check(lab.seen_as() == "203.0.113.1", f"seen as {lab.seen_as()}")
    line.reset(1)
    lab.traffic()
    line.no_leak()
    return "services on, two exits still there, off until somebody connects, then through the exit without a leak"


def removed_after_a_crash(pc, line):
    """No service, no tunnel, and a closed guard: the worst moment to remove it."""
    connected(pc, line)
    sh(pc.box, "systemctl kill -s KILL cavevpn-agent; systemctl stop cavevpn-agent")
    check(lab.seen_as() == "203.0.113.1", "the tunnel of the kernel ends with the service")
    sh(pc.box, "ip link delete cavevpn0")
    check(lab.seen_as() is None, "the guard let something through without the service")
    lab.traffic()
    line.no_leak()
    remove(pc)
    open_network(pc)
    left = anything_left(pc, but_settings=True)
    check(left == "", f"left behind: {left}")
    return "network open, nothing left"


def removed_while_the_service_hangs(pc, line):
    connected(pc, line)
    sh(pc.box, "systemctl kill -s STOP cavevpn-agent")
    began = time.monotonic()
    remove(pc)
    took = time.monotonic() - began
    open_network(pc)
    left = anything_left(pc, but_settings=True)
    check(left == "", f"left behind: {left}")
    return f"network open after {took:.0f} s, nothing left"


def removal_that_cannot_undo(pc, line):
    """Without the network settings undone, the programs that can do it stay."""
    connected(pc, line)
    # As after an error of the disk: the records cannot be written, not even by
    # root. A service that runs already would keep its own view of the files.
    sh(pc.box, "systemctl stop cavevpn-agent; mkdir /tmp/ro && cp -a /var/lib/cavevpn /tmp/ro && mount --bind /tmp/ro/cavevpn /var/lib/cavevpn && mount -o remount,bind,ro /var/lib/cavevpn")
    r = remove(pc, ok=False)
    check(r.returncode != 0, "the removal claims to have worked")
    check("Cave VPN was not removed" in r.stdout + r.stderr, f"it does not say why:\n{(r.stdout + r.stderr)[-1500:]}")
    check(installed(pc) and sh(pc.box, "command -v cavevpn", ok=False).returncode == 0, "the tool to repair it is gone")
    sh(pc.box, "umount /var/lib/cavevpn; systemctl restart cavevpn-agent")
    remove(pc)
    open_network(pc)
    left = anything_left(pc, but_settings=True)
    check(left == "", f"left behind: {left}")
    return "it stops, says so and keeps the programs. Once the disk works again, the removal does too"


def nothing_stays_when_asked(pc, line):
    connected(pc, line)
    remove(pc, how=pc.forget)
    open_network(pc)
    left = anything_left(pc)
    check(left == "", f"left behind: {left}")
    account = sh(pc.box, "getent passwd cavevpn-dns; getent group cavevpn-dns", ok=False).stdout
    # Fedora never deletes accounts, because files of theirs could be left.
    check(account == "" or pc is Fedora, f"the account is still there: {account}")
    return "no file, service, rule" + ("" if pc is Fedora else " or account") + " is left"


def foreign(pc):
    """The network settings of the computer that are not ours."""
    return sh(pc.box, "ip -o link show wg-other | cut -d' ' -f2-; ip -o addr show wg-other; ip rule; ip -6 rule; ip route show table all | grep wg-other; "
                      "nft list ruleset; resolvectl dns wg-other; resolvectl domain wg-other; cat /etc/resolv.conf; nmcli -t -f NAME,TYPE con show").stdout


def others_stay_as_they_are(pc, line):
    """Another VPN, a firewall and its DNS are there, and the removal runs twice."""
    sh(pc.box, "ip link add wg-other type wireguard && ip addr add 10.99.0.1/24 dev wg-other && ip link set wg-other up && "
               "ip rule add fwmark 0x99 lookup 99 priority 4999 && ip route add 10.98.0.0/24 dev wg-other table 99 && "
               "nft 'add table inet other; add chain inet other input { type filter hook input priority 0; }; add rule inet other input tcp dport 9 drop' && "
               "resolvectl dns wg-other 10.99.0.53 && resolvectl domain wg-other '~other.invalid'")
    time.sleep(2)
    before = foreign(pc)
    for thing in ("wg-other", "0x99", "table inet other", "10.99.0.53"):
        check(thing in before, f"the lab did not set up {thing}:\n{before}")

    def same(when):
        now = foreign(pc)
        check(now == before, f"different {when}:\n" + "\n".join(x for x in difflib.unified_diff(before.split("\n"), now.split("\n"), lineterm="", n=0)))

    connected(pc, line)
    now = foreign(pc)
    check("table inet cavevpn" in now and "table inet other" in now and "0x99" in now, f"while connected:\n{now}")
    for _ in range(2):
        sh(pc.box, "cavevpn recover --yes")
        same("after recover")
    lab.connect("strict")
    remove(pc)
    same("after the removal")
    remove(pc, ok=False)
    same("after the second removal")
    open_network(pc)
    return "another WireGuard, its rule, route and DNS, and a firewall table are the same after recover and removal, each of them twice"


def nothing_from_the_workshop(pc, line):
    """What is installed holds no key, no test program and no folder of the builder."""
    sys.dont_write_bytecode = True
    sys.path.insert(0, str(ROOT / "scripts/desktop"))
    from check_release import FORBIDDEN, HOMES
    install(pc)
    # Images of containers leave most documentation out.
    names = sh(pc.box, pc.files + ''' | while read -r f; do [ ! -f "$f" ] || echo "$f"; done''').stdout.split()
    check(any(n.endswith(("/copyright", "/LICENSE")) for n in names), "no licence is installed")
    raw = subprocess.run(["docker", "exec", pc.box, "tar", "-c", "-P", *names], capture_output=True, check=True).stdout
    bad, read = [], 0
    with tarfile.open(fileobj=io.BytesIO(raw)) as tar:
        for member in tar:
            if member.isfile():
                content = tar.extractfile(member).read()
                read += len(content)
                bad += [f"{member.name}: {what}" for mark, what in FORBIDDEN.items() if mark in content]
                bad += [f"{member.name}: {m.group().decode()}" for m in HOMES.finditer(content)]
    check(not bad, "\n".join(bad))
    check(read > 30_000_000, f"only {read} bytes were read")
    return f"{read} bytes in {len(names)} files are clean"


def account_of_somebody_else(pc, line):
    """The gateway has an account of the same name."""
    if pc is Fedora:
        return "does not apply: packages of Fedora never delete accounts"
    line_of_theirs = "u cavevpn-dns - \"Another package\" - -"
    sh(pc.box, f"echo '{line_of_theirs}' > /usr/lib/sysusers.d/cavevpn-gateway.conf; systemd-sysusers cavevpn-gateway.conf")
    install(pc)
    sh(pc.box, pc.forget)
    check(sh(pc.box, "getent passwd cavevpn-dns", ok=False).returncode == 0, "it deleted an account that was there before")
    # And the other way round: ours first, then somebody else needs it too.
    sh(pc.box, "rm /usr/lib/sysusers.d/cavevpn-gateway.conf; userdel cavevpn-dns")
    install(pc)
    sh(pc.box, f"echo '{line_of_theirs}' > /usr/lib/sysusers.d/cavevpn-gateway.conf")
    sh(pc.box, pc.forget)
    check(sh(pc.box, "getent passwd cavevpn-dns", ok=False).returncode == 0, "it deleted an account that another package declares")
    return "stays when it was there before and when another package declares it"


def own_resolver(pc, line):
    """Names are looked up and filtered by our Unbound, over TLS."""
    install(pc, NEXT)
    lab.prepare()
    lab.filters_on()
    lab.names_are_filtered()
    runs = sh(pc.box, "for p in $(pgrep -x unbound); do readlink /proc/$p/exe; cat /proc/$p/attr/current 2>/dev/null; echo; done").stdout.split()
    check(runs[:1] == ["/usr/libexec/cavevpn/unbound"], f"another program answers: {runs}")
    lab.disconnect()
    return f"answered and filtered by {' '.join(runs)}"


def unbound_of_ubuntu(pc, line):
    """Why the package does not simply depend on the Unbound of the system."""
    check(sh(pc.box, "cat /sys/module/apparmor/parameters/enabled").stdout.strip() == "Y", "AppArmor is off")
    install(pc, NEXT)
    sh(pc.box, "DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends --no-download unbound && systemctl stop unbound", timeout=900)
    # Where the service keeps the file of its resolver, with the least in it.
    sh(pc.box, "mkdir -p /run/cavevpn/try && printf 'server:\\n  directory: \"/run/cavevpn/try\"\\n  interface: 127.0.0.9@5300\\n  chroot: \"\"\\n  username: \"\"\\n  pidfile: \"\"\\n"
               "  do-daemonize: no\\n  use-syslog: no\\n' > /run/cavevpn/try/unbound.conf")

    def runs(program):
        return sh(pc.box, f"timeout 5 {program} -d -c /run/cavevpn/try/unbound.conf", ok=False).returncode == 124

    check(runs("/usr/libexec/cavevpn/unbound"), "ours does not run")
    if runs("/usr/sbin/unbound"):
        return "both run with a file in our folder"
    refused_by = sh(pc.box, "journalctl -k --no-pager | grep 'apparmor=\"DENIED\"' | grep -o 'profile=\"[^\"]*\" name=\"/run/cavevpn[^\"]*\"' | sort -u", ok=False).stdout.strip()
    check(refused_by, "the one of Ubuntu does not run, and not because of AppArmor")
    return f"ours runs, the one of Ubuntu may not read our folder: {refused_by}"


def somebody_without_access(pc, line):
    """The app says what to do, and opens by itself once that is done."""
    install(pc, person=None)
    d = Desktop(pc)
    d.says("You may not use Cave VPN yet")
    time.sleep(2)
    d.picture(f"{pc.name}-denied")
    # The words of the line are in the program. Here an administrator types them.
    agent, restart = "/usr/libexec/cavevpn/cavevpn-agent", "systemctl restart cavevpn-agent"
    sh(pc.box, f"grep -qF '{agent}' /usr/bin/cave-vpn && grep -qF '{restart}' /usr/bin/cave-vpn && {agent} allow 1000 && {restart}")
    began = time.monotonic()
    d.says("VPN is off")
    return f"the tray says it, and {time.monotonic() - began:.1f} s after the line the app is in"


def app_connects(pc, line):
    """The packaged app, the packaged service, a click, and everything through the exit."""
    install(pc)
    lab.prepare()
    d = Desktop(pc)
    # Only the window offers this. The shell alone does not know the exits.
    d.says("Choose exit")
    time.sleep(3)
    d.click(*SKIP_THE_GUIDE)
    time.sleep(3)
    d.click(*FIRST_EXIT)
    time.sleep(1)
    d.picture(f"{pc.name}-chosen")
    d.click(*CONNECT)
    d.says("External exit active", 40)
    # From the moment the app says so, nothing may leave beside the tunnel.
    line.reset(1)
    until("the exit", lambda: lab.seen_as() == "203.0.113.1", 20)
    d.picture(f"{pc.name}-connected")
    lab.traffic()
    r = line.no_leak()
    looks = [t["tray"][0] for t in d.tray()]
    d.choose("Disconnect")
    d.says("VPN is off")
    open_network(pc)
    return f"0 of {r['Frames']} frames leaked once the app said it is connected. The tray: {' > '.join(dict.fromkeys(looks))}"


def a_new_person(pc, line):
    """From the installation to a connection, with nothing but the window. No
    test prepares a profile or an exit here, because nobody does for a person."""
    install(pc)
    for things in ("profiles.list", "exits.list"):
        check(lab.ask(things)["items"] == [], f"{things} is not empty after the installation")
    # Through a pipe, because the file holds a key.
    subprocess.run(["docker", "exec", "-i", "-u", "1000", pc.box, "sh", "-c", "umask 077; cat > /tmp/Zurich.conf"], input=lab.exit_file(1), text=True, check=True)
    d = Desktop(pc)
    d.press("Continue")
    d.press("I have a WireGuard connection")
    d.press("Continue")
    d.press("Continue")
    d.press("Add exit")
    d.press("Choose file")
    dialog = lambda: d.x("search --onlyvisible --name '^Add an exit from a file$'", ok=False).stdout.strip()
    until("the dialog for the file", dialog, 20)

    def summary():
        # A busy computer loses a key now and then. Then the dialog is still there.
        if dialog():
            d.x("key ctrl+l")
            time.sleep(1)
            d.x("key ctrl+a type --delay 15 /tmp/Zurich.conf")
            time.sleep(0.5)
            d.x("key Return")
            time.sleep(2)
        return d.finds("This is what the file holds")

    until("the summary of the file", summary, 30)
    d.press("Continue")
    d.press("Save")
    until("the exit", lambda: lab.ask("exits.list")["items"], 20)
    d.picture(f"{pc.name}-new-ready")
    d.press("Connect")
    d.says("External exit active", 40)
    # The guide shows the state in a place of its own.
    until("the guide to say it", lambda: d.finds("External exit active"), 20)
    line.reset(1)
    until("the exit", lambda: lab.seen_as() == "203.0.113.1", 20)
    d.picture(f"{pc.name}-new-connected")
    lab.traffic()
    r = line.no_leak()
    d.press("Open the map")
    d.all_say("External exit active")
    d.picture(f"{pc.name}-new-map")
    d.press("Disconnect")
    d.all_say("VPN is off")
    open_network(pc)
    made = [p["profileId"] for p in lab.ask("profiles.list")["items"]]
    check(sorted(made) == ["local-filters", "vpn"], f"the window made {made}")
    # A second start finds them and makes no others.
    d.crash()
    d.open()
    d.press("Connect")
    d.all_say("External exit active", 40)
    d.press("Disconnect")
    d.all_say("VPN is off")
    check([p["profileId"] for p in lab.ask("profiles.list")["items"]] == made, "the second start changed the profiles")
    return f"guide, file, Connect, seen as 203.0.113.1 with 0 of {r['Frames']} frames leaked, Disconnect. After a second start one press on Connect is enough"


LOOK_AROUND = "Look around without turning anything on"
UNSURE = "I cannot confirm the current protection"
# The words of the window for the steps of an operation.
STEPS = {"PREFLIGHT": "Checking before the change", "PREPARING": "Preparing settings", "GUARDED": "Turning the leak block on",
         "TUNNELING": "Opening the tunnel", "VERIFYING": "Checking the exit and DNS", "COMMITTING": "Finishing",
         "MONITORING": "Watching", "DISCONNECTING": "Closing the tunnel"}


def exit_answers(n, yes):
    sh(lab.EXITS[n], "sysctl -qw net.ipv6.conf.wg0.keep_addr_on_down=1; ip link set wg0 " + ("up" if yes else "down"))


def contradictions(looks, patience=0.5):
    """Looks in which the window or the tray claims something else than the
    service, although that has not changed for so long. Not to know is fine.
    Also says how many looks had something to compare."""
    bad, compared, since, before = [], 0, 0, None
    for now in looks:
        operation = now["operation"] or {}
        about = (now["code"], now["state"], operation.get("operationId"), operation.get("stage"), operation.get("result"))
        if about != before or not now["same"]:
            since, before = now["at"] + now["took"], about if now["same"] else None
            continue
        if now["at"] - since < patience:
            continue
        said = now["terminal"][0].rstrip(".")
        window = now["window"] or {}
        compared += bool(window.get("state") and now["tray"])
        for place, words in (("window", window.get("state")), ("tray", (now["tray"] or [None])[0])):
            if words and not words.startswith((said, UNSURE, "Waiting for the service", "Last known")):
                bad.append(f"the {place} says {words!r} and the service {said!r}")
        if operation.get("result") == "pending" and (window.get("state") or "").startswith(said) and STEPS[operation["stage"]] not in window["panel"]:
            bad.append(f"the step is {operation['stage']} and the window shows {window['panel']}")
    return compared, bad


def planted(looks):
    """The comparison has to notice when one of the places lies. If this list is
    not empty, "no contradictions" means nothing."""
    missed = []
    lies = {
        "a tray that claims a connection": (lambda n: n["tray"].__setitem__(0, "External exit active"), lambda n: n["state"] in ("CHECKING", "CONNECTING")),
        "a window that claims a connection": (lambda n: n["window"].__setitem__("state", "External exit active"), lambda n: n["code"] == 1),
        "a window with another step": (lambda n: n["window"].__setitem__("panel", ["Finishing"]), lambda n: (n["operation"] or {}).get("result") == "pending"),
    }
    for name, (lie, where) in lies.items():
        copy = json.loads(json.dumps(looks))
        for n in copy:
            if n["tray"] and (n["window"] or {}).get("state") and where(n):
                lie(n)
        if not contradictions(copy)[1]:
            missed.append(name)
    return missed


def three_places_say_the_same(pc, line):
    """Window, tray and terminal, while connecting, when active, when the exit
    dies and without the service. And a window that dies in the middle."""
    install(pc)
    lab.prepare()
    d = Desktop(pc)
    d.press(LOOK_AROUND)
    # Only once. After every end the app offers the exit that was used last.
    d.press("Exit 1")
    d.watch()

    def connecting():
        exit_answers(1, False)
        d.press("Connect")
        until("the attempt", lambda: lab.ask("core.snapshot")["state"] in ("CONNECTING", "CHECKING"))
        now = d.all_say()
        check(now["operation"]["result"] == "pending" and now["operation"]["type"] == "connect", str(now))
        check(STEPS[now["operation"]["stage"]] in now["window"]["panel"], str(now))
        return now["operation"]["operationId"]

    def ended(operation, result, seconds):
        return until(f"{operation} to end with {result}", lambda: lab.ask("operations.get", {"operationId": operation})["result"] == result, seconds)

    try:
        # What the tray cancels is the operation that the window shows.
        first = connecting()
        d.picture(f"{pc.name}-same-connecting")
        time.sleep(8 * patience)  # the service starts over in this time
        d.choose("Cancel")
        ended(first, "cancelled", 10)
        d.all_say("VPN is off")
        # The window dies, the service finishes.
        second = connecting()
        check(second != first, "the same operation again")
        d.crash()
        exit_answers(1, True)
        ended(second, "ok", 60)
        d.open()
        now = d.all_say("External exit active")
        check(now["operation"]["operationId"] == second, str(now))
        d.picture(f"{pc.name}-same-active")
        # Without the service nobody claims anything.
        line.reset(1)
        sh(pc.box, "systemctl stop cavevpn-agent")
        now = d.all_say(UNSURE)
        check(now["code"] == 1 and now["state"] is None, str(now))
        time.sleep(2 * patience)
        sh(pc.box, "systemctl start cavevpn-agent")
        d.all_say("External exit active", 60)
        # The exit dies.
        exit_answers(1, False)
        sh(pc.box, "(for i in $(seq 1 300); do curl -s -m 1 http://198.51.100.10/ >/dev/null; sleep 0.2; done) >/dev/null 2>&1 &", user="1000")
        until("the service to notice", lambda: lab.ask("core.snapshot")["state"] != "EXIT_ACTIVE", 90)
        dead = d.all_say(None, 60)
        d.picture(f"{pc.name}-same-dead")
        time.sleep(15 * patience)
        dead = d.all_say(None, 60)
        exit_answers(1, True)
        d.all_say("External exit active", 90)
        r = line.no_leak()
        d.press("Disconnect")
        d.all_say("VPN is off")
        # The window dies, and the service has to undo.
        third = connecting()
        d.crash()
        ended(third, "error", 180)
        d.open()
        undone = d.all_say(None, 60)
        check(undone["operation"]["operationId"] == third, str(undone))
        d.picture(f"{pc.name}-same-undone")
    finally:
        exit_answers(1, True)
    stranger = sh(pc.box, "cavevpn status --lang en", ok=False, user="1001")
    check(stranger.returncode == 3 and stranger.stdout.startswith(UNSURE), f"{stranger.returncode}: {stranger.stdout}")
    looks = d.seen()
    compared, bad = contradictions(looks)
    check(not bad, f"{len(bad)} of {compared} looks: {bad[:4]}")
    check(not planted(looks), f"the comparison does not notice {planted(looks)}")
    note = (f"0 contradictions in {compared} looks at all three, 0 of {r['Frames']} frames leaked. Exit dead: {dead['terminal'][0]!r} ({dead['reasonCode']}). "
            f"Given up: {undone['terminal'][0]!r} ({undone['reasonCode']}). Somebody without access gets code 3")
    # Nothing was connected, and nothing tries again by itself.
    check(undone["reasonCode"] == undone["operation"].get("reasonCode", "NO_HANDSHAKE") == "NO_HANDSHAKE", f"only the reason after giving up is wrong. The rest: {note}")
    return note


def without_a_tray(pc, line):
    """A session with nothing but windows: close, open again, and only one service."""
    install(pc)
    lab.prepare()
    d = Desktop(pc, bare=True)
    d.press(LOOK_AROUND)
    d.press("Exit 1")
    d.press("Connect")
    before = d.all_say("External exit active", 40)
    service = "systemctl show cavevpn-agent -p MainPID -p NRestarts; pgrep -x cavevpn-agent"
    one = sh(pc.box, service).stdout
    line.reset(1)
    d.close()
    # It says once that the connection stays.
    d.press("OK")
    until("the app to be gone", lambda: not d.runs(), 10)
    lab.traffic()
    check(lab.seen_as() == "203.0.113.1", "closing the window ended the connection")
    d.open()
    after = d.all_say("External exit active")
    check(after["operation"]["operationId"] == before["operation"]["operationId"], f"{before} {after}")
    app = d.runs()
    d.open()
    time.sleep(2)
    check(d.runs() == app and len(app) == 1, f"{app} became {d.runs()}")
    check(sh(pc.box, service).stdout == one and one.count("\n") == 3, f"{one} became {sh(pc.box, service).stdout}")
    r = line.no_leak()
    d.press("Disconnect")
    d.all_say("VPN is off")
    open_network(pc)
    return f"closed and opened again with 0 of {r['Frames']} frames leaked, the same connection, one app and one service"


# Where the window has them, counted from its corner. The pictures show it.
SKIP_THE_GUIDE, FIRST_EXIT, CONNECT = (559, 758), (180, 248), (1128, 665)

SCENARIOS = [honest_computer, first_installation, nobody_known, nothing_from_the_workshop, upgrade_while_connected,
             upgrade_that_was_cut_off, the_version_before_again, what_does_not_fit, what_the_administrator_chose_stays,
             restart_of_the_computer, removed_while_connected, removed_during_a_change, back_after_a_removal, removed_after_a_crash,
             removed_while_the_service_hangs, removal_that_cannot_undo, nothing_stays_when_asked, others_stay_as_they_are, account_of_somebody_else,
             own_resolver, unbound_of_ubuntu, somebody_without_access, another_server, a_new_person, app_connects, three_places_say_the_same, without_a_tray]
# With a kernel of its own. The rest says nothing new there, or needs a screen.
ON_THE_COMPUTER = {honest_computer, first_installation, own_resolver, unbound_of_ubuntu, removed_while_connected, back_after_a_removal, nothing_stays_when_asked}


def test(only, systems, record=None):
    bad = 0
    for pc in systems:
        good, before = 0, bad
        for scenario in SCENARIOS:
            name = f"{pc.name}: {scenario.__name__.replace('_', ' ')}"
            if only not in name or (scenario not in ON_THE_COMPUTER if pc is Computer else scenario is unbound_of_ubuntu):
                continue
            began = time.monotonic()
            try:
                note = scenario(pc, fresh(pc, bare=scenario is first_installation))
                good += 1
                print(f"ok    {name} ({time.monotonic() - began:.0f} s): {note}", flush=True)
            except (lab.Failed, subprocess.SubprocessError, KeyError, IndexError, StopIteration) as e:
                bad += 1
                print(f"FAIL  {name}: {type(e).__name__} {e}", flush=True)
        if record and not only:  # a part of the scenarios is no trial of the package
            digest = sh(pc.box, f"sha256sum {file_of(pc, VERSION)}").stdout.split()[0]
            release_check.record(record, digest, "ubuntu" if pc is Computer else pc.name, "lab", good, bad - before)
    print(f"{bad} failed")
    return bad


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    actions = parser.add_subparsers(dest="action", required=True)
    actions.add_parser("up").add_argument("packages", type=Path)
    run = actions.add_parser("test")
    run.add_argument("-k", default="")
    run.add_argument("--record", type=Path, help="adds the result to a file for tools/release_check.py")
    run.add_argument("system", nargs="?", choices=[s.name for s in SYSTEMS])
    actions.add_parser("down")
    options = parser.parse_args()
    if options.action == "up":
        up(options.packages.resolve())
    elif options.action == "down":
        down()
    else:
        record = options.record and options.record.resolve()
        sys.exit(1 if test(options.k, [s for s in SYSTEMS if options.system in (None, s.name)], record) else 0)


if __name__ == "__main__":
    main()
