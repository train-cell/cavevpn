"""Machines and networks of the gateway lab.

Everything runs in disposable containers whose networks have no way to the
real Internet. The product is installed from its own package with its own
commands. The lab only plays the other parts: the home, its Internet provider
and the Internet.

    client ── lan ── gateway ── wan ── isp ── core ── internet
                        │                      └───── exit server
                        └── mgmt ── admin (separate way to manage the gateway)
"""
from __future__ import annotations

import contextlib
import json
import os
import pathlib
import re
import shlex
import signal
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Iterator

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(ROOT / "tests" / "lab"))
import host_guard  # noqa: E402
IMAGE = "cvgw-lab:dev"
PREFIX = "cvgw-"
NETS = {"lan": 10, "wan": 20, "core": 30, "mgmt": 40}

HOME4, HOME6 = "203.0.113.77", "2001:db8:77::2"  # what websites see of the house
EXIT4, EXIT6 = "203.0.113.9", "2001:db8:9::9"
WEB4, WEB6, DNS4, DNS6 = "198.51.100.10", "2001:db8:100::10", "198.51.100.53", "2001:db8:100::53"

# Boot scripts stand for the network settings of each machine. They run at
# every start, so a restarted machine gets its addresses back.
BOOT = {
    "isp": f"""
ip addr add 192.0.2.1/30 dev wan0; ip -6 addr add 2001:db8:77::1/64 dev wan0 nodad
ip addr add 203.0.113.1/24 dev core0; ip addr add 198.51.100.1/24 dev core0
ip -6 addr add 2001:db8:9::1/64 dev core0 nodad; ip -6 addr add 2001:db8:100::1/64 dev core0 nodad
ip addr add {HOME4}/32 dev core0
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
nft -f - <<X
table ip isp {{ chain post {{ type nat hook postrouting priority 100; ip saddr {{ 192.0.2.2, 10.83.20.0/24 }} oifname core0 snat to {HOME4}; }}; }}
X
""",
    "gw": """
ip addr add 192.0.2.2/30 dev wan0; ip -6 addr add 2001:db8:77::2/64 dev wan0 nodad
ip route replace default via 192.0.2.1 dev wan0; ip -6 route replace default via 2001:db8:77::1 dev wan0
""",
    "internet": f"""
ip addr add {WEB4}/24 dev core0; ip addr add {DNS4}/24 dev core0
ip -6 addr add {WEB6}/64 dev core0 nodad; ip -6 addr add {DNS6}/64 dev core0 nodad
ip route replace default via 198.51.100.1; ip -6 route replace default via 2001:db8:100::1
""",
    "exit": f"""
ip addr add {EXIT4}/24 dev core0; ip -6 addr add {EXIT6}/64 dev core0 nodad
ip route replace default via 203.0.113.1 src {EXIT4}; ip -6 route replace default via 2001:db8:9::1 src {EXIT6}
""",
    "admin": """
ip addr add 203.0.113.50/24 dev core0; ip route replace 198.51.100.0/24 via 203.0.113.1; ip -6 addr add 2001:db8:9::50/64 dev core0 nodad
""",
}
MACHINES = {
    "isp": {"wan": 1, "core": 1}, "internet": {"core": 10}, "exit": {"core": 9}, "gw": {"lan": 2, "wan": 2, "mgmt": 2},
    "c1": {"lan": 11}, "c2": {"lan": 12}, "tv": {"lan": 13}, "neighbour": {"lan": 50}, "admin": {"mgmt": 50, "core": 50},
}


class Failed(Exception):
    pass


def docker(*args: str, check: bool = True, input: bytes | None = None, timeout: int = 180) -> subprocess.CompletedProcess:
    r = subprocess.run(["docker", *args], capture_output=True, input=input, timeout=timeout)
    if check and r.returncode:
        raise Failed(f"docker {' '.join(args)[:300]}: {(r.stderr or r.stdout).decode(errors='replace')[-1500:]}")
    return r


class Machine:
    def __init__(self, name: str) -> None:
        self.name, self.id = name, PREFIX + name

    def run(self, cmd: str, check: bool = True, timeout: int = 180, input: str | None = None) -> str:
        args = ["exec", *(["-i"] if input is not None else []), self.id, "sh", "-c", cmd]
        r = docker(*args, check=False, timeout=timeout, input=input.encode() if input is not None else None)
        out = (r.stdout + r.stderr).decode(errors="replace")
        if check and r.returncode:
            raise Failed(f"{self.name}: {cmd[:200]} -> {r.returncode}\n{out[-1500:]}")
        return out

    def ok(self, cmd: str, timeout: int = 60) -> bool:
        return docker("exec", self.id, "sh", "-c", cmd, check=False, timeout=timeout).returncode == 0

    def write(self, path: str, text: str | bytes, mode: str = "644") -> None:
        raw = text.encode() if isinstance(text, str) else text
        docker("exec", "-i", self.id, "sh", "-c", f"umask 022; mkdir -p $(dirname {path}) && cat > {path} && chmod {mode} {path}", input=raw)

    def spawn(self, cmd: str) -> subprocess.Popen:
        return subprocess.Popen(["docker", "exec", "-i", self.id, "sh", "-c", cmd], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def wait_boot(self) -> None:
        for _ in range(150):
            if self.ok("systemctl is-active -q multi-user.target"):
                return
            time.sleep(0.2)
        raise Failed(f"{self.name} does not start: {self.run('systemctl list-jobs; systemctl --failed', check=False)}")

    def restart(self) -> None:
        docker("restart", "-t", "20", self.id)
        self.wait_boot()

    def power_loss(self) -> None:
        docker("kill", "-s", "KILL", self.id)

    def power_on(self) -> None:
        docker("start", self.id)
        self.wait_boot()


class Computer(Machine):
    """An emulated computer with the distribution's own kernel. Everything goes
    through its SSH server, as with a computer that stands somewhere else."""

    def __init__(self, base: str) -> None:
        system = base.split(":")[0]
        super().__init__("vm-" + system)
        image = PREFIX + "vm:" + base.replace(":", "-")
        if docker("image", "inspect", image, check=False).returncode:
            docker("build", "-t", image, "--build-arg", f"BASE={base}", "-f", str(HERE / "Dockerfile.vm"), str(HERE), timeout=1800)
        docker("rm", "-f", self.id, check=False)
        docker("run", "-d", "--name", self.id, "--cap-add", "NET_ADMIN", "--network", PREFIX + "wan", "--ip", f"10.83.{NETS['wan']}.{ {'ubuntu': 5, 'debian': 6}[system]}", image, "sleep", "infinity")
        self.host("unzstd -q --sparse /disk.zst; ip route replace default via 10.83.20.1; ssh-keygen -q -t ed25519 -N '' -f /key")
        self.host("""ssh-keygen -q -t ed25519 -N '' -f /hostkey
for f in 'key.pub /root/.ssh/authorized_keys' 'hostkey /etc/ssh/ssh_host_ed25519_key' 'hostkey.pub /etc/ssh/ssh_host_ed25519_key.pub'; do set -- $f; debugfs -w -R "rm $2" /disk; debugfs -w -R "write /$1 $2" /disk; done
debugfs -w -R 'set_inode_field /root/.ssh/authorized_keys mode 0100600' /disk; debugfs -w -R 'set_inode_field /etc/ssh/ssh_host_ed25519_key mode 0100600' /disk
debugfs -w -R 'rm /etc/resolv.conf' /disk""")
        if base.startswith("ubuntu"):
            self.host("debugfs -w -R 'symlink /etc/resolv.conf ../run/systemd/resolve/stub-resolv.conf' /disk")

    def host(self, cmd: str, check: bool = True) -> str:
        """In the container around the computer."""
        return super().run(cmd, check)

    def boot(self) -> None:
        """A new computer. Nothing of an earlier one is on its disk."""
        self.host("pkill qemu-system; true")
        machine = 'case $(uname -m) in aarch64) echo "qemu-system-aarch64 -M virt -cpu max,pauth-impdef=on" tty=ttyAMA0;; *) echo "qemu-system-x86_64 -M q35 -cpu max" tty=ttyS0;; esac'
        program, tty = self.host(machine).strip().rsplit(" tty=", 1)
        docker("exec", "-d", self.id, "sh", "-c", f"exec {program} -smp 2 -m 1280 -snapshot -kernel /kernel $(test -e /initrd && echo -initrd /initrd) -append 'root=/dev/vda rw console={tty} quiet apparmor=1 security=apparmor' -drive file=/disk,if=virtio,format=raw -nic user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:2222-:22 -nographic > /console 2>&1 < /dev/null")
        self.wait_boot()

    def shell(self, cmd: str) -> list[str]:
        return ["exec", "-i", self.id, "ssh", "-T", "-q", "-i", "/key", "-p", "2222", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20", "-o", "StrictHostKeyChecking=accept-new", "root@127.0.0.1", cmd]

    def run(self, cmd: str, check: bool = True, timeout: int = 300, input: str | None = None) -> str:
        r = docker(*self.shell(cmd), check=False, timeout=timeout, input=input.encode() if input is not None else b"")
        out = (r.stdout + r.stderr).decode(errors="replace")
        if check and r.returncode:
            raise Failed(f"{self.name}: {cmd[:200]} -> {r.returncode}\n{out[-1500:]}")
        return out

    def ok(self, cmd: str, timeout: int = 120) -> bool:
        return docker(*self.shell(cmd), check=False, timeout=timeout, input=b"").returncode == 0

    def write(self, path: str, text: str | bytes, mode: str = "644") -> None:
        raw = text.encode() if isinstance(text, str) else text
        docker(*self.shell(f"umask 022; mkdir -p $(dirname {path}) && cat > {path} && chmod {mode} {path}"), input=raw)

    def wait_boot(self) -> None:
        begin = time.monotonic()
        while time.monotonic() - begin < 600:
            if self.ok("systemctl is-system-running --wait >/dev/null 2>&1; systemctl is-active -q multi-user.target"):
                # The emulated board has no clock this kernel can read, and a
                # certificate of today is not valid yet in the past.
                self.run(f"date -s @{int(time.time())}")
                return
            time.sleep(1)
        raise Failed(f"the computer does not start: {self.host('tail -c 3000 /console', check=False)}")


def start(name: str, places: dict[str, int], boot: str, image: str = "") -> Machine:
    """One machine with systemd, an SSH server that is off, and its network."""
    m = Machine(name)

    def card(net: str, host: int) -> str:
        # Docker gives a machine another network card at every start and announces it,
        # and its neighbours believe in the old one for a while. A real one keeps it.
        n = NETS[net]
        return f"name={PREFIX}{net},ip=10.83.{n}.{host},ip6=fd83:{n}::{host:x},mac-address=02:cf:00:00:{n:02x}:{host:02x}"

    docker("create", "--name", m.id, "--hostname", name, "--privileged", "--cgroupns", "private", "--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp",
           "--sysctl", "net.ipv6.conf.all.disable_ipv6=0", "--sysctl", "net.ipv6.conf.default.disable_ipv6=0", *(x for place in places.items() for x in ("--network", card(*place))), image or IMAGE)
    names = "\n".join(f"""i=$(ip -o -4 addr show | awk '$4 ~ /^10\\.83\\.{NETS[net]}\\./ {{print $2; exit}}'); [ "$i" = {net}0 ] || {{ ip link set $i down; ip link set $i name {net}0; ip link set {net}0 up; }}
ip -6 addr replace fd83:{NETS[net]}::{host:x}/64 dev {net}0 nodad""" for net, host in places.items())
    # The bridge of the container system is no router of this story.
    script = f"#!/bin/sh\nsleep 0.2\n{names}\nip route del default 2>/dev/null; ip -6 route del default 2>/dev/null\n{boot}\nexit 0\n"
    unit = "[Unit]\nDescription=network of the lab\nBefore=network-online.target sshd.service ssh.service\nWants=network-online.target\n[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=/lab/net.sh\n[Install]\nWantedBy=multi-user.target network-online.target\n"
    copy(m, {"/lab/net.sh": (script, 0o755), "/etc/systemd/system/lab-net.service": (unit, 0o644)})
    docker("start", m.id)
    for _ in range(100):
        if m.ok("systemctl list-units >/dev/null 2>&1"):
            break
        time.sleep(0.2)
    m.run("systemctl enable -q --now lab-net.service && systemctl is-active lab-net.service")
    return m


def copy(m: Machine, files: dict[str, tuple[str | bytes, int]]) -> None:
    """Puts files into a machine that may be off."""
    import io
    import tarfile
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w") as tar:
        for path, (data, mode) in files.items():
            b = data.encode() if isinstance(data, str) else data
            i = tarfile.TarInfo(path.lstrip("/"))
            i.size, i.mode = len(b), mode
            tar.addfile(i, io.BytesIO(b))
    docker("cp", "-", f"{m.id}:/", input=raw.getvalue())


class Desktop(Machine):
    """A computer with the desktop's service as its package installs it, and an
    ordinary person who uses it. The app is replaced by a small program that
    speaks the same protocol."""

    HOME = "/home/ann"

    def __init__(self, anchor: str) -> None:
        image = PREFIX + "pc:dev"
        if docker("image", "inspect", image, check=False).returncode:
            docker("build", "-t", image, "-f", str(HERE / "Dockerfile.pc"), str(HERE), timeout=900)
        start("pc", {"lan": 14}, "ip route replace default via 10.83.10.1 dev lan0; umount /etc/resolv.conf 2>/dev/null; ln -sf ../run/systemd/resolve/stub-resolv.conf /etc/resolv.conf", image)
        super().__init__("pc")
        root = HERE.parents[1]
        with tempfile.TemporaryDirectory() as tmp:
            # The one difference to the product: whose DNS root is trusted.
            source = root / "internal/resolver/config.go"
            text, n = re.subn(r"var rootKeys = \[\]string\{.*?\n\}", "var rootKeys = []string{\n\t" + json.dumps(anchor) + ",\n}", source.read_text(), flags=re.S)
            if n != 1:
                raise Failed("the trust anchors are somewhere else now")
            (pathlib.Path(tmp) / "config.go").write_text(text)
            (pathlib.Path(tmp) / "overlay.json").write_text(json.dumps({"Replace": {str(source): tmp + "/config.go"}}))
            arch = docker("version", "--format", "{{.Server.Arch}}").stdout.decode().strip()
            for package, place in (("cmd/cavevpn-agent", "/usr/libexec/cavevpn/cavevpn-agent"), ("native/linux/cavevpn-guard", "/usr/libexec/cavevpn/cavevpn-guard"), ("tools/lab-engine/ask", "/lab/ask")):
                subprocess.run(["go", "build", "-trimpath", "-overlay", tmp + "/overlay.json", "-o", tmp + "/program", "./" + package], cwd=root, check=True, env={**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"})
                self.write(place, (pathlib.Path(tmp) / "program").read_bytes(), "755")
        self.write("/usr/lib/sysusers.d/cavevpn.conf", (root / "native/linux/cavevpn.sysusers").read_text())
        for unit in ("native/linux/cavevpn-guard.service", "cmd/cavevpn-agent/cavevpn-agent.service"):
            self.write("/usr/lib/systemd/system/" + unit.rsplit("/", 1)[1], (root / unit).read_text())
        self.run(f"systemd-sysusers cavevpn.conf; userdel -r ubuntu 2>/dev/null; useradd -m -d {self.HOME} -u 1000 ann; systemctl daemon-reload; /usr/libexec/cavevpn/cavevpn-agent allow 1000; systemctl enable -q cavevpn-guard cavevpn-agent; systemctl start cavevpn-guard cavevpn-agent")

    def person(self, cmd: str, check: bool = True) -> str:
        return self.run(f"runuser -u ann -- sh -c {shlex.quote(cmd)}", check)

    def ask(self, *args: object) -> dict:
        for _ in range(8):
            r = docker("exec", "-u", "1000", self.id, "/lab/ask", *(a if isinstance(a, str) else json.dumps(a) for a in args), check=False)
            if r.returncode == 0:
                return json.loads(r.stdout)
            said = r.stderr.decode(errors="replace").strip()
            # A busy disk makes the answer late, and the first question may still
            # be in work when the second one comes. The app asks again, too.
            if "deadline exceeded" not in said and '"reason":"GATEWAY_BUSY"' not in said:
                break
            time.sleep(2)
        raise Failed(said)

    def refuses(self, *args: object) -> str:
        """The reason of a refusal, or nothing when it was accepted."""
        try:
            self.ask(*args)
        except Failed as e:
            return str(e)
        return ""


def ssh_server(m: Machine, key: str, port: int = 22) -> None:
    m.run(f"""ssh-keygen -A >/dev/null; id owner 2>/dev/null >&2 || useradd -m -d /srv/owner -s /bin/bash owner
echo 'owner ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/owner; chmod 440 /etc/sudoers.d/owner
mkdir -p /srv/owner/.ssh /run/sshd; printf '%s\\n' {shlex.quote(key)} > /srv/owner/.ssh/authorized_keys; chown -R owner /srv/owner/.ssh; chmod 700 /srv/owner/.ssh; chmod 600 /srv/owner/.ssh/authorized_keys
printf 'Port {port}\\nPasswordAuthentication no\\n' > /etc/ssh/sshd_config.d/lab.conf
systemctl enable -q ssh.service; systemctl restart ssh.service""")


def free_tools(m: Machine) -> None:
    """The kernel applies the AppArmor rules of the computer that runs the lab to
    programs in here as well. A tool that is held by them fails somewhere in the
    middle, or sees nothing where there is something."""
    held = m.run("""me=$(cat /proc/self/attr/current 2>/dev/null)
look() { p=$1; shift; "$@" < /run/lab-wait > /dev/null 2>&1 & sleep 0.3; is=$(cat /proc/$!/attr/current 2>/dev/null); [ "$is" = "$me" ] || echo "$p ($is)"; kill $! 2>/dev/null; }
mkfifo /run/lab-wait; sleep 5 > /run/lab-wait & w=$!
look wg wg pubkey; look dig dig +time=3 +tries=1 @127.0.0.99 -f -; look nc nc -l -p 9; look tcpdump tcpdump -i lo
kill $w; rm /run/lab-wait""").split("\n")
    held = [x for x in held if x]
    if held:
        raise Failed(f"this computer applies its own AppArmor rules to the tools of the lab, so nothing they say counts: {', '.join(held)}")


def refusals(m: Machine, seconds: float) -> list[str]:
    """What AppArmor refused in the last seconds, on the whole computer."""
    up = float(m.run("cut -d' ' -f1 /proc/uptime"))
    found = re.findall(r"^\[\s*([\d.]+)\] .*?(apparmor=\"DENIED\".*)$", m.run("dmesg 2>/dev/null; true"), re.M)
    return [what for at, what in found if float(at) > up - seconds]


class Lab:
    def __init__(self) -> None:
        for n in MACHINES:
            setattr(self, n, Machine(n))

    def up(self) -> None:
        self.down()
        if not docker("image", "inspect", IMAGE, check=False).returncode == 0:
            docker("build", "-t", IMAGE, str(HERE), timeout=900)
        for net, n in NETS.items():
            docker("network", "create", "--internal", "--ipv6", "--subnet", f"10.83.{n}.0/24", "--gateway", f"10.83.{n}.254", "--subnet", f"fd83:{n}::/64", "--gateway", f"fd83:{n}::fe", PREFIX + net)
        for name, places in MACHINES.items():
            start(name, places, BOOT.get(name, ""))
        free_tools(self.admin)
        self.internet.write("/lab/internet.py", (HERE / "internet.py").read_text(), "755")
        self.internet.run("systemd-run -q --unit=lab-internet python3 /lab/internet.py")
        for _ in range(100):
            if self.internet.ok("test -e /lab/ready"):
                break
            time.sleep(0.2)
        else:
            raise Failed("the simulated Internet does not start\n" + self.internet.run("systemctl status lab-internet --no-pager -l", check=False))
        self.admin.run("mkdir -p /root/.ssh && ssh-keygen -q -t ed25519 -N '' -f /root/.ssh/id_ed25519")
        key = self.admin.run("cat /root/.ssh/id_ed25519.pub").strip()
        for m in (self.gw, self.exit):
            ssh_server(m, key)
        self.neighbour.run("systemd-run -q --unit=printer sh -c 'while :; do echo printer | nc -l -N -p 9100; done'; systemd-run -q --unit=other sh -c 'while :; do echo other | nc -l -N -p 8080; done'")

    def down(self) -> None:
        ids = docker("ps", "-aq", "--filter", f"name=^{PREFIX}").stdout.decode().split()
        if ids:
            docker("rm", "-f", *ids)
        for net in NETS:
            docker("network", "rm", PREFIX + net, check=False)

    def left(self) -> list[str]:
        """What is still there after that."""
        return [x for what in (("ps", "-a", "--format", "{{.Names}}"), ("network", "ls", "--format", "{{.Name}}"))
                for x in docker(*what, "--filter", f"name=^{PREFIX}").stdout.decode().split()]


@contextlib.contextmanager
def borrowed(lab: Lab, keep: Callable[[], object], patience: float = 20) -> Iterator[dict[str, list[str]]]:
    """The computer on which the lab runs. It gets everything back, also when
    somebody stops the lab in the middle. Afterwards the answer holds what is
    different."""
    def stop(number: int, _: object) -> None:
        raise KeyboardInterrupt(signal.Signals(number).name)

    lab.down()  # an earlier one is not how this computer looks
    before, different = host_guard.state(), {}
    signals = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)
    was = {n: signal.getsignal(n) for n in signals}
    for n in signals:
        signal.signal(n, stop)
    try:
        yield different
    finally:
        # A second signal would leave half of the lab behind.
        for n in signals:
            signal.signal(n, signal.SIG_IGN)
        try:
            if not keep():
                lab.down()
                begin = time.monotonic()
                while True:
                    different.clear()
                    different.update(host_guard.changes(before, host_guard.state()))
                    if left := lab.left():
                        different["the lab"] = left
                    # A network needs a moment to disappear.
                    if not different or time.monotonic() - begin > patience:
                        break
                    time.sleep(0.5)
        finally:
            for n in signals:
                signal.signal(n, was[n])


class Capture:
    """Packets at the provider's router: nothing leaves the house unseen."""

    def __init__(self, m: Machine, link: str, expression: str) -> None:
        self.m, self.file = m, f"/lab/cap-{time.monotonic_ns()}.pcap"
        # Without the first option the kernel hands packets over once a second, and
        # those of the last second are lost.
        self.p = m.spawn(f"exec tcpdump --immediate-mode -i {link} -nn -U -w {self.file} {shlex.quote(expression)} 2>&1")
        assert self.p.stdout
        line = b""
        while b"listening on" not in line:
            line = self.p.stdout.readline()
            if not line:
                raise Failed("tcpdump did not start")

    def stop(self, show: int = 20) -> list[str]:
        time.sleep(0.3)
        self.m.run(f"pkill -INT -f {self.file}", check=False)
        self.p.wait(timeout=20)
        # A recording that cannot be read is no proof that nothing was there, and
        # an error message is no packet.
        text = self.m.run(f"tcpdump -nn -r {self.file} > {self.file}.txt 2> {self.file}.err || {{ cat {self.file}.err; exit 1; }}; head -{show} {self.file}.txt")
        return [x for x in text.splitlines() if x]


class Panel:
    """The admin panel's requests, made on the gateway itself."""

    def __init__(self, m: Machine) -> None:
        self.m = m
        m.write("/lab/bridge.py", (HERE / "bridge.py").read_text())
        self.p = subprocess.Popen(["docker", "exec", "-i", m.id, "python3", "-u", "/lab/bridge.py"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)

    def raw(self, method: str, path: str, body: object = None, **more: object) -> dict:
        assert self.p.stdin and self.p.stdout
        self.p.stdin.write(json.dumps({"method": method, "path": path, "body": body, **more}).encode() + b"\n")
        self.p.stdin.flush()
        line = self.p.stdout.readline()
        if not line:
            raise Failed("the browser on the gateway ended")
        return json.loads(line)

    def ask(self, method: str, path: str, body: object = None, want: int | None = None, **more: object) -> dict:
        r = self.raw(method, path, body, **more)
        if want is None and not 200 <= r["status"] < 300 or want is not None and r["status"] != want:
            raise Failed(f"{method} {path}: {r['status']} {json.dumps(r['body'])[:600]}")
        return r["body"]

    def preview(self, request: dict) -> dict:
        rev = self.ask("GET", "/v1/policy")["revision"]
        return self.ask("POST", "/v1/changes/preview", request, head={"If-Match": str(rev)})

    def change(self, request: dict) -> dict:
        p = self.preview(request)
        s = self.ask("POST", f"/v1/changes/{p['changeId']}/apply")
        if s["stage"] == "waiting":
            s = self.ask("POST", f"/v1/changes/{p['changeId']}/confirm")
        if s["stage"] != "confirmed":
            raise Failed(json.dumps(s))
        return s
