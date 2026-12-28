#!/usr/bin/env python3
"""The real app on this computer, with the real service in a disposable lab.

    python3 tools/task.py dev              start, and stop with Ctrl+C
    python3 tools/task.py dev --keep       leave the lab running for the next start
    python3 tools/task.py dev --down       only remove the lab

The service runs inside a container on networks that lead nowhere. It connects,
blocks and changes DNS there, never on this computer. The window talks to it over
a socket in a temporary folder, and keeps its settings in a folder of its own, so
it does not touch an app that is installed. Pages reload when their source changes.

Needs Docker, and macOS or Linux. On Windows use "demo".
"""
import argparse
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import types
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "target" / "dev-home"
PAGES = "http://127.0.0.1:1420"  # the only address that a development window opens

# Runs in the container, once for each connection of the window.
RELAY = """
import os, socket, threading
s = socket.socket(socket.AF_UNIX); s.connect("/run/cavevpn/agent.sock")
def back():
    while (b := s.recv(65536)):
        while b: b = b[os.write(1, b):]
    os._exit(0)
threading.Thread(target=back, daemon=True).start()
while (b := os.read(0, 65536)): s.sendall(b)
"""


def service_lab():
    """The lab of tools/lab-engine under names and addresses of its own."""
    file = ROOT / "tools/lab-engine/agent_lab.py"
    text = file.read_text().replace("cveng", "cvdev").replace("10.81.", "10.86.").replace("fd81:", "fd86:")
    module = types.ModuleType("dev_lab")
    module.__file__ = str(file)
    exec(compile(text, str(file), "exec"), module.__dict__)
    return module


def pump(read, write):
    try:
        while chunk := read():
            write(chunk)
    except (OSError, ValueError):
        pass  # one of the two is gone, which ends the connection


def relay(box, window):
    """One connection of the window, as the person with the number 1000 in the lab."""
    with window:
        there = subprocess.Popen(["docker", "exec", "-i", "-u", "1000", box, "python3", "-c", RELAY], stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0,
                                 stderr=subprocess.DEVNULL, start_new_session=True)

        def back():
            pump(lambda: there.stdout.read(65536), window.sendall)
            try:
                window.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

        threading.Thread(target=back, daemon=True).start()
        pump(lambda: window.recv(65536), there.stdin.write)
        there.terminate()
        there.wait()


def listen(path, box):
    server = socket.socket(socket.AF_UNIX)
    server.bind(str(path))
    os.chmod(path, 0o600)
    server.listen()

    def accept():
        while True:
            try:
                window, _ = server.accept()
            except OSError:
                return
            threading.Thread(target=relay, args=(box, window), daemon=True).start()

    threading.Thread(target=accept, daemon=True).start()
    return server


def wait_for_pages(process):
    for _ in range(300):
        if process.poll() is not None:
            sys.exit("The development server ended. Is another program on port 1420?")
        try:
            urllib.request.urlopen(PAGES, timeout=1).close()
            return
        except OSError:
            time.sleep(0.1)
    sys.exit("The development server does not answer.")


def main(args=None):
    parser = argparse.ArgumentParser(prog="task.py dev", description=__doc__.split("\n\n")[0])
    parser.add_argument("--keep", action="store_true", help="leave the lab running afterwards")
    parser.add_argument("--down", action="store_true", help="only remove the lab")
    options = parser.parse_args(args)
    if os.name == "nt":
        sys.exit('This needs macOS or Linux. Use "demo" on Windows.')
    if subprocess.run(["docker", "info"], capture_output=True).returncode != 0:
        sys.exit("Docker does not run. Start it, or use \"demo\", which needs nothing.")
    lab = service_lab()
    if options.down:
        lab.down()
        return 0

    folder = Path(tempfile.mkdtemp(prefix="cvdev-"))
    pages = app = server = None
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    try:
        # The program first: a mistake in the source shows before the lab is built.
        env = {**os.environ, "TAURI_CONFIG": '{"build":{"devUrl":"%s"}}' % PAGES}
        subprocess.run(["cargo", "build", "-p", "cavevpn-desktop-shell", "--no-default-features", "--features", "dev-agent"], cwd=ROOT, env=env, check=True)
        target = Path(os.environ.get("CARGO_TARGET_DIR", ROOT / "target"))
        if lab.sh(lab.PC, "true", ok=False).returncode != 0:
            print("Starting the lab. The first time takes some minutes.", flush=True)
            subprocess.run(["docker", "build", "-q", "-t", "cvdev-go:dev", str(ROOT / "tools/lab-engine")], check=True, stdout=subprocess.DEVNULL)
            lab.up()
            lab.prepare()
        server = listen(folder / "agent.sock", lab.PC)
        pages = subprocess.Popen(["pnpm", "--filter", "@cavevpn/desktop", "run", "dev"], cwd=ROOT, start_new_session=True)
        wait_for_pages(pages)
        for name in (".config", "Library/Application Support"):
            (DATA / name).mkdir(parents=True, exist_ok=True)
        print("The service in the lab is ready. The window shows the computer in the lab: nothing here changes or protects this one.", flush=True)
        app = subprocess.Popen([str(target / "debug" / "cave-vpn")], cwd=folder, start_new_session=True,
                               env={**os.environ, "CAVEVPN_AGENT_SOCKET": str(folder / "agent.sock"), "HOME": str(DATA), "XDG_CONFIG_HOME": str(DATA / ".config")})
        return app.wait()
    except KeyboardInterrupt:
        return 0
    except subprocess.CalledProcessError as e:
        return e.returncode
    finally:
        for process in (app, pages):
            if process and process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                process.wait()
        if server:
            server.close()
        shutil.rmtree(folder, ignore_errors=True)
        if not options.keep:
            lab.down()


if __name__ == "__main__":
    sys.exit(main())
