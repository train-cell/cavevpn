#!/usr/bin/python3 -I
"""Starts the emulated computer, or passes a command on to it as the same user.

Commands go over a serial line to a helper inside. The network is no way in:
strict protection closes it, which is what the lab wants to see.
"""
import base64
import json
import os
import platform
import socket
import sys
import time

LINE = "/run/vm.sock"
HOMES = {0: "root", 1000: "ada", 1001: "bob"}


def boot():
    if platform.machine() == "aarch64":
        machine, tty = ["qemu-system-aarch64", "-M", "virt", "-cpu", "max,pauth-impdef=on"], "ttyAMA0"
    else:
        machine, tty = ["qemu-system-x86_64", "-M", "q35", "-cpu", "max"], "ttyS0"
    # The network of the lab, not the one of the container system.
    os.spawnlp(os.P_WAIT, "ip", "ip", "route", "replace", "default", "via", "10.84.10.254")
    # The provider knows the computer by the address of this container's card.
    card = open("/sys/class/net/eth0/address").read().strip()
    initrd = ["-initrd", "/initrd"] if os.path.exists("/initrd") else []
    os.umask(0)  # Every user of the lab may use the line.
    # A new computer every time: nothing is written to its disk.
    os.execvp(machine[0], [
        *machine, "-smp", "2", "-m", "1536", "-snapshot", "-kernel", "/kernel", *initrd,
        "-append", f"root=/dev/vda rw console={tty} quiet net.ifnames=0 apparmor=1 security=apparmor",
        "-drive", "file=/disk,if=virtio,format=raw", "-device", "virtio-rng-pci",
        "-nic", f"user,model=virtio-net-pci,mac={card}",
        "-chardev", f"socket,id=line,path={LINE},server=on,wait=off", "-device", "virtio-serial-pci",
        "-device", "virtserialport,chardev=line,name=org.qemu.guest_agent.0", "-nographic"])


def order(name, **arguments):
    """One question to the helper. The line takes one caller at a time."""
    with socket.socket(socket.AF_UNIX) as s:
        s.settimeout(60)
        s.connect(LINE)
        mark = int.from_bytes(os.urandom(4), "big")
        s.sendall(json.dumps({"execute": "guest-sync", "arguments": {"id": mark}}).encode() + b"\n")
        lines = s.makefile("rb")
        # Something can be left over from a caller that went away.
        while json.loads(lines.readline()).get("return") != mark:
            pass
        s.sendall(json.dumps({"execute": name, "arguments": arguments}).encode() + b"\n")
        answer = json.loads(lines.readline())
        if "error" in answer:
            sys.exit(f"the computer refuses: {answer['error']}")
        return answer["return"]


def run(command):
    who = HOMES[os.getuid()]
    home = "/root" if who == "root" else f"/home/{who}"
    pid = order("guest-exec", path="/usr/sbin/runuser", arg=["-u", who, "--", *command], **{"capture-output": True},
                env=["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", f"HOME={home}", "LANG=C.UTF-8"])["pid"]
    pause = 0.05
    while not (state := order("guest-exec-status", pid=pid))["exited"]:
        time.sleep(pause)
        pause = min(pause * 1.5, 1)
    sys.stdout.buffer.write(base64.b64decode(state.get("out-data", "")))
    sys.stderr.buffer.write(base64.b64decode(state.get("err-data", "")))
    return state.get("exitcode", 128 + state.get("signal", 0))


if __name__ == "__main__":
    name = os.path.basename(sys.argv[0])
    if name == "vm":
        boot()
    try:
        sys.exit(run(["/bin/bash" if name == "bash" else sys.argv[0], *sys.argv[1:]]))
    except (OSError, ValueError) as e:
        sys.exit(f"the computer does not answer: {e}")
